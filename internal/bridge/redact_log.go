package bridge

import (
	"os"
	"regexp"
	"strings"
	"unicode/utf8"
)

// TeX breaks its log lines at this many characters (max_print_line), also in the middle of a
// path. LuaTeX writes one more on some lines.
const (
	texLogWidth    = 79
	texLogWidthMax = 80
)

var (
	// logPathStart matches the start of an absolute path in a log line, as absPathStart does for
	// messages: also after "{", "<", ">" and "|", which TeX prints around file names. A UNC path
	// needs its host and a separator, so that the "\\" of a TeX line break is not one.
	logPathStart = regexp.MustCompile("(^|[\\s\"'`(\\[{<>|=:,;])((?:/|[A-Za-z]:[\\\\/]|\\\\\\\\[\\w.\\-]+[\\\\/])[^\\s\"')\\]},;:])")

	// logPathStop matches what a bare path does not run over: a quote, the start of another path,
	// the ": " or ":12" that follows a file name, and "; ".
	logPathStop = regexp.MustCompile("\"|`|[\\s(\\[{<>|=,](?:/|[A-Za-z]:[\\\\/])[^\\s]|:\\s|:\\d+(?:[:\\s]|$)|;\\s")

	// logFileEnd matches the end of a file name TeX reads or writes.
	logFileEnd = regexp.MustCompile(`(?i)\.(?:tex|ltx|sty|cls|clo|cfg|def|ldf|fd|lua|luc|aux|log|toc|out|lof|lot|bbl|bib|bst|idx|ind|map|enc|tfm|vf|pfb|pfa|otf|ttf|ttc|afm|pdf|png|jpe?g|eps|svg|dat|txt|ini|fmt|cnf|mkii|code|gz)(?:[^\w.\-]|\.?$|[.\-][^\w])`)

	// logPathGoesOn matches text that still holds part of the same path: plain words and then a
	// separator inside a word.
	logPathGoesOn = regexp.MustCompile(`^[^()\[\]{}<>\\/]*[^\s()\[\]{}<>\\/][\\/]`)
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
		if n := len(lines); i+1 < n && brokenLine(l) {
			continue
		}
		out = append(out, b.String())
		b.Reset()
	}
	return out
}

// brokenLine reports whether TeX may have broken l. pdfTeX counts bytes, the others characters.
func brokenLine(l string) bool {
	full := func(n int) bool { return n >= texLogWidth && n <= texLogWidthMax }
	return full(len(l)) || full(utf8.RuneCountInString(l))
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
		end, limit := -1, len(line)
		if start > 0 {
			switch opener := line[start-1]; opener {
			case '"', '\'', '`':
				closer := opener
				if opener == '`' {
					closer = '\'' // `file'
				}
				if !unclosed[closer] {
					end = quoteEnd(line, from, closer)
					unclosed[closer] = end < 0
				}
			case '(', '[':
				if brackets == nil {
					brackets = bracketPairs(line)
				}
				if e, ok := brackets[start-1]; ok && e >= from {
					limit = e
				}
			}
		}
		if end < from {
			end = barePathEndInLog(line, from, limit)
		}
		pos = end
	}
}

// barePathEndInLog returns where the unquoted path whose first characters end at from ends, at
// most limit.
func barePathEndInLog(line string, from, limit int) int {
	if loc := logPathStop.FindStringIndex(line[from:limit]); loc != nil {
		limit = from + loc[0]
	}
	for at := from; ; {
		loc := logFileEnd.FindStringIndex(line[at:limit])
		if loc == nil {
			return limit
		}
		// The match may hold what follows the extension: step back over it.
		end := at + loc[0] + 1
		for end < limit && isWordByte(line[end]) {
			end++
		}
		more := logPathGoesOn.FindStringIndex(line[end:limit])
		if more == nil {
			return end
		}
		at = end + more[1]
	}
}
