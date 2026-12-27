package exporter

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	// texLogLine and texLogLineMax are the lengths at which TeX breaks a log line.
	texLogLine, texLogLineMax = 79, 80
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
	lines := strings.Split(strings.ReplaceAll(log, "\r\n", "\n"), "\n")
	// next returns the line at i joined with the ones TeX broke off it, and the index after them.
	next := func(i int) (string, int) {
		s := lines[i]
		for cut := lines[i]; i+1 < len(lines) && brokenLogLine(cut); {
			i++
			cut = lines[i]
			s += cut
		}
		return s, i + 1
	}
	for i := 0; i < len(lines); {
		line, after := next(i)
		i = after
		msg, ok := strings.CutPrefix(line, "!")
		if msg = strings.TrimSpace(msg); !ok || strings.Trim(msg, "!") == "" {
			continue
		}
		for i < len(lines) {
			more, after := next(i)
			m := moreErrorRE.FindStringSubmatch(more)
			if m == nil {
				break
			}
			msg, i = msg+" "+m[1], after
		}
		if msg == undefinedCS && i < len(lines) {
			context, _ := next(i)
			if cs := lastCommandRE.FindString(context); cs != "" {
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

// brokenLogLine reports whether TeX may have broken l: pdfTeX and LuaTeX count bytes, XeTeX
// characters.
func brokenLogLine(l string) bool {
	full := func(n int) bool { return n >= texLogLine && n <= texLogLineMax }
	return full(len(l)) || full(utf8.RuneCountInString(l))
}
