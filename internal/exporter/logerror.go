package exporter

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// TeX breaks its log lines at this many characters (max_print_line), also in the middle of a
// word or a path. LuaTeX writes one more on some lines, and up to three bytes fewer rather than
// split a character.
const (
	texLogLine    = 79
	texLogLineMax = 80
	texLogLineMin = texLogLine - (utf8.UTFMax - 1)
)

const (
	// maxLogError is the most characters of an engine error that a message shows.
	maxLogError = 300
	undefinedCS = "Undefined control sequence."
)

var (
	// moreErrorRE matches the next line of an error of a package: "(fontspec)      cannot be found."
	moreErrorRE = regexp.MustCompile(`^\([\w.-]+\)(?:\s+(.*))?$`)
	// lastCommandRE matches the command at the end of the context line of an error, where TeX stopped.
	lastCommandRE = regexp.MustCompile(`\\(?:[\p{L}@:_]+|\S)\s*$`)
)

// firstLogError returns the first error of an engine log on one line, without the "!" that starts
// it, or "" when there is none. The engine stops at the first error, so it is the cause (LW-296).
func firstLogError(log string) string {
	lines := JoinLogLines(strings.Split(strings.ReplaceAll(log, "\r\n", "\n"), "\n"))
	for i, line := range lines {
		msg, ok := strings.CutPrefix(line, "!")
		if msg = strings.TrimSpace(msg); !ok || strings.Trim(msg, "!") == "" {
			continue
		}
		rest := lines[i+1:]
		for len(rest) > 0 {
			m := moreErrorRE.FindStringSubmatch(rest[0])
			if m == nil {
				break
			}
			msg, rest = msg+" "+m[1], rest[1:]
		}
		if msg == undefinedCS && len(rest) > 0 {
			if cs := lastCommandRE.FindString(rest[0]); cs != "" {
				msg = strings.TrimSuffix(msg, ".") + ": " + cs
			}
		}
		msg = strings.Join(strings.Fields(msg), " ")
		if r := []rune(msg); len(r) > maxLogError {
			msg = string(r[:maxLogError]) + "…"
		}
		return msg
	}
	return ""
}

// JoinLogLines joins every line of a TeX log that is as long as TeX makes them with the next one.
func JoinLogLines(lines []string) []string {
	var out []string
	var b strings.Builder
	for i, l := range lines {
		b.WriteString(l)
		if i+1 < len(lines) && brokenLogLine(l, lines[i+1]) {
			continue
		}
		out = append(out, b.String())
		b.Reset()
	}
	return out
}

// brokenLogLine reports whether TeX may have broken l before next. pdfTeX and LuaTeX count bytes
// and XeTeX characters; LuaTeX breaks early before a character that would not fit whole.
func brokenLogLine(l, next string) bool {
	full := func(n int) bool { return n >= texLogLine && n <= texLogLineMax }
	return full(len(l)) || full(utf8.RuneCountInString(l)) ||
		len(l) >= texLogLineMin && len(l) < texLogLine && next != "" && next[0] >= utf8.RuneSelf
}
