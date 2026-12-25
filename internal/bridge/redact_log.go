package bridge

import (
	"os"
	"regexp"
	"strings"
	"unicode/utf8"
)

// TeX breaks its log lines at this many characters (max_print_line), also in the middle of a
// path. LuaTeX writes one more on some lines, and up to three bytes fewer rather than split a
// character.
const (
	texLogWidth    = 79
	texLogWidthMax = 80
	texLogWidthMin = texLogWidth - (utf8.UTFMax - 1)
)

var (
	// logPathStart matches the start of an absolute path in a log line, as absPathStart does for
	// messages: also after "{", "<", ">" and "|", which TeX prints around file names. A UNC path
	// needs its host and a separator, so that the "\\" of a TeX line break is not one.
	logPathStart = regexp.MustCompile("(^|[\\s\"'`(\\[{<>|=:,;])((?:/|[A-Za-z]:[\\\\/]|\\\\\\\\[\\w.\\-]+[\\\\/])[^\\s\"')\\]},;:])")

	// logPathStop matches what a bare path does not run over: a quote, the start of another path,
	// the ": " or ":12" that follows a file name, and "; ". It must match before every
	// logPathStart, or the search for the end of each path could read the whole line again.
	logPathStop = regexp.MustCompile("\"|`|[\\s'(\\[{<>|=:,;](?:/|[A-Za-z]:[\\\\/]|\\\\\\\\[\\w.\\-]+[\\\\/])[^\\s]|:\\s|:\\d+(?:[:\\s]|$)|;\\s")

	// logFileEnd matches the end of a file name TeX reads or writes. Before a separator it is the
	// name of a folder.
	logFileEnd = regexp.MustCompile(`(?i)\.(?:tex|ltx|sty|cls|clo|cfg|def|ldf|fd|lua|luc|aux|log|toc|out|lof|lot|bbl|bib|bst|idx|ind|map|enc|tfm|vf|pfb|pfa|otf|ttf|ttc|afm|pdf|png|jpe?g|eps|svg|dat|txt|ini|fmt|cnf|mkii|code|gz)(?:[^\w.\-\\/\x{80}-\x{10FFFF}]|\.?$|[.\-][^\w\\/\x{80}-\x{10FFFF}])`)

	// logPathGoesOn matches text that still holds part of the same path: plain words and closed
	// brackets, and then a separator with no space before it.
	logPathGoesOn = regexp.MustCompile(`^(?:[^()\[\]{}<>\\/]|[(\[][^()\[\]{}<>\\/]*[)\]])*(?:[^\s()\[\]{}<>\\/]|[(\[][^()\[\]{}<>\\/]*[)\]])[\\/]`)
)

// redactLog replaces the project root, the home directory and every other absolute path in the
// tail of a TeX log, keeping its lines except that those TeX broke are joined again: half a path
// on the next line could not be recognised.
func redactLog(s string) string {
	root := currentProjectRoot()
	home, _ := os.UserHomeDir()
	lines := joinBrokenLines(strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n"))
	for i, l := range lines {
		l = redactRoot(l, root, projectPlaceholder)
		l = redactRoot(l, home, homePlaceholder)
		lines[i] = redactLogLine(l)
	}
	return strings.Join(lines, "\n")
}

// joinBrokenLines joins every line that is as long as TeX makes them with the next one.
func joinBrokenLines(lines []string) []string {
	var out []string
	var b strings.Builder
	for i, l := range lines {
		b.WriteString(l)
		if n := len(lines); i+1 < n && brokenLine(l, lines[i+1]) {
			continue
		}
		out = append(out, b.String())
		b.Reset()
	}
	return out
}

// brokenLine reports whether TeX may have broken l before next. pdfTeX and LuaTeX count bytes and
// XeTeX characters; LuaTeX breaks early before a character that would not fit whole.
func brokenLine(l, next string) bool {
	full := func(n int) bool { return n >= texLogWidth && n <= texLogWidthMax }
	return full(len(l)) || full(utf8.RuneCountInString(l)) ||
		len(l) >= texLogWidthMin && len(l) < texLogWidth && next != "" && next[0] >= utf8.RuneSelf
}

// redactLogLine replaces every absolute path in a log line with "<path>". TeX prints file names
// with spaces unquoted, next to other files and to text, so where a bare path ends is a guess:
// after a file extension TeX uses, when no part of a path follows. A path with no such end is
// redacted up to logPathStop or the end of the line, rather than leak a fragment.
//
// Its cost is linear in len(line): another path stops the search for the end of this one.
func redactLogLine(line string) string {
	var b strings.Builder
	var brackets map[int]int
	unclosed := map[byte]bool{}
	for pos := 0; ; {
		m := logPathStart.FindStringSubmatchIndex(line[pos:])
		if m == nil {
			b.WriteString(line[pos:])
			return b.String()
		}
		start, from := pos+m[4], pos+m[5]
		b.WriteString(line[pos:start])
		b.WriteString(pathPlaceholder)
		end, closer := -1, -1
		if start > 0 {
			switch opener := line[start-1]; opener {
			case '"', '\'', '`':
				quote := opener
				if opener == '`' {
					quote = '\'' // `file'
				}
				if !unclosed[quote] {
					end = quoteEnd(line, from, quote)
					unclosed[quote] = end < 0
				}
			case '(', '[':
				if brackets == nil {
					brackets = bracketPairs(line)
				}
				if e, ok := brackets[start-1]; ok && e >= from {
					closer = e
				}
			}
		}
		if end < from {
			end = barePathEndInLog(line, from, closer)
		}
		pos = end
	}
}

// barePathEndInLog returns where the unquoted path whose first characters end at from ends.
// closer is the index of the bracket that closes the one before the path, or -1. A folder name may
// hold ": ", "; " or that bracket, so the path runs over them when more of it follows.
func barePathEndInLog(line string, from, closer int) int {
	for {
		stop := logPathStopFrom(line, from)
		limit := stop
		if closer >= from {
			limit = min(limit, closer)
		}
		for {
			loc := logFileEnd.FindStringIndex(line[from:limit])
			if loc == nil {
				break
			}
			// The match may hold what follows the extension: step back over it.
			end := from + loc[0] + 1
			for end < limit && isWordByte(line[end]) {
				end++
			}
			more := logPathGoesOn.FindStringIndex(line[end:limit])
			if more == nil {
				return end
			}
			from = end + more[1]
		}
		if limit+1 >= len(line) || limit != closer && !softStop(line, limit) {
			return limit
		}
		next := limit + 1
		more := logPathGoesOn.FindStringIndex(line[next:])
		if more == nil || hardStopIn(line, next, next+more[1]) {
			return limit
		}
		from, closer = next+more[1], -1
	}
}

// logPathStopFrom returns the index of the first logPathStop at or after from, or len(line).
func logPathStopFrom(line string, from int) int {
	if loc := logPathStop.FindStringIndex(line[from:]); loc != nil {
		return from + loc[0]
	}
	return len(line)
}

// hardStopIn reports whether a logPathStop other than ": " and "; " starts in line[from:to].
func hardStopIn(line string, from, to int) bool {
	// A stop may need the character after its separator to match.
	window := line[:min(to+utf8.UTFMax, len(line))]
	for from < to {
		stop := logPathStopFrom(window, from)
		if stop >= to {
			return false
		}
		if stop+1 >= len(window) || !softStop(window, stop) {
			return true
		}
		from = stop + 1
	}
	return false
}

// softStop reports whether the logPathStop at i is ": " or "; ".
func softStop(line string, i int) bool {
	return (line[i] == ':' || line[i] == ';') && (line[i+1] == ' ' || line[i+1] == '\t')
}
