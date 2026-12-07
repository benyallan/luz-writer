package preflight

import (
	"cmp"
	"slices"
	"strings"
	"unicode/utf8"
)

// DocumentBoundaryRule is PF-DOC-006: an injectable (custom) preamble must
// not contain document boundaries or shell escapes.
//
// It reads the source only through LexRaw (D-20), which hides nothing, so
// matches inside `%` comments and verbatim bodies are reported on purpose:
// false positives are accepted, misses are not. Every finding is an error.
//
// Where TeX's reading depends on whether a `%` starts a comment, the rule
// checks both readings: with every `%` as an ordinary character (as LexRaw
// emits it) and with every `%` as a comment that swallows the rest of its
// line, its line break and the leading spaces of the next line. Findings
// of both readings are merged.
//
// Reported constructs:
//   - `\documentclass`, `\documentstyle`, `\document` and `\enddocument`;
//   - a `{...}` group whose text is `document` or `enddocument` once
//     spaces and control sequences are dropped, which covers
//     `\begin{document}`, `\end{document}` and `\begin{docu^^6dent}`;
//     a group right after an environment hook (`\AtBeginEnvironment`, ...)
//     is not reported;
//   - `\write` whose stream is a literal number equal to 18 in any TeX
//     notation (`18`, `018`, `--18`, `'22`, `"12`, a backquote followed by
//     the character 18), also when written `\csname write\endcsname`;
//     `\immediate\write18` is one finding;
//   - `\csname write18\endcsname` and `\csname` names of the other
//     reported commands;
//   - `\ShellEscape` and `\DelayedShellEscape` (package shellesc);
//   - a pipe filename: `|` as the first character after a control
//     sequence, `{`, `=`, `,` or a digit (spaces and `"` skipped), as in
//     `\input|"cmd"`, `\input{|"cmd"}` and `\openin3=|cmd`;
//   - Lua process calls (`os.execute`, `io.popen`, `os.spawn`, `os.exec`
//     and aliases) anywhere in the source, ignoring spaces, quotes,
//     brackets, dots, braces and control sequences.
//
// Catcode changes and control-sequence indirection, which no lexer can
// follow, are warnings added by LW-118.
type DocumentBoundaryRule struct{}

// docRuleCode is the code of DocumentBoundaryRule.
const docRuleCode = "PF-DOC-006"

// Code returns "PF-DOC-006".
func (DocumentBoundaryRule) Code() string { return docRuleCode }

// Check reports every forbidden construct of in.Source as an error. The
// diagnostics are ordered by position and the result is nil when the
// source is clean.
func (DocumentBoundaryRule) Check(in Input) []PreFlightDiagnostic {
	a := newDocAnalysis(in.Source)
	a.check()
	if len(a.found) == 0 {
		return nil
	}
	out := make([]PreFlightDiagnostic, 0, len(a.found))
	for _, f := range a.found {
		out = append(out, PreFlightDiagnostic{
			RuleCode:   docRuleCode,
			Severity:   SeverityError,
			FilePath:   in.FilePath,
			Line:       f.line,
			Column:     f.col,
			Message:    f.message,
			Suggestion: f.suggestion,
		})
	}
	return out
}

// unitKind classifies a docUnit.
type unitKind uint8

const (
	uChar  unitKind = iota // one decoded character of a Text token
	uCmd                   // a Command token
	uBegin                 // a BeginGroup token
	uEnd                   // an EndGroup token
)

// docUnit is one character or token of the LexRaw stream, with `^^`
// notation decoded and its D-19 position.
type docUnit struct {
	kind unitKind
	r    rune   // the character (uChar)
	cmd  string // the decoded control sequence, with its backslash (uCmd)
	// rawBreak is set when the source of the unit is, or for a control
	// symbol ends in, an undecoded line break: only those end a comment.
	rawBreak  bool
	line, col int
}

// docFinding is one diagnostic before it gets the rule code and file path.
type docFinding struct {
	line, col           int
	message, suggestion string
}

// docReading is the precomputed view of one way to read `%`.
type docReading struct {
	comments bool
	// skipSpace[i] is the first index >= i that is neither a space nor,
	// when comments is set, part of a comment.
	skipSpace []int
	// skipQuote is skipSpace that also skips `"`.
	skipQuote []int
	// skipContent is skipSpace that also skips control sequences other
	// than \endcsname (they may expand to nothing).
	skipContent []int
}

type docAnalysis struct {
	us []docUnit
	// nextLine[i] is the index just after the first raw line break at or
	// after i (a "\r\n" pair counts once), or len(us).
	nextLine []int
	readings [2]docReading
	found    []docFinding
	seen     map[docFinding]bool
}

func newDocAnalysis(src string) *docAnalysis {
	a := &docAnalysis{us: docUnits(src), seen: map[docFinding]bool{}}
	n := len(a.us)
	a.nextLine = make([]int, n+1)
	a.nextLine[n] = n
	for i := n - 1; i >= 0; i-- {
		switch {
		case !a.us[i].rawBreak:
			a.nextLine[i] = a.nextLine[i+1]
		case a.endsInCR(i) && i+1 < n && a.us[i+1].kind == uChar && a.us[i+1].r == '\n' && a.us[i+1].rawBreak:
			a.nextLine[i] = i + 2
		default:
			a.nextLine[i] = i + 1
		}
	}
	for k, comments := range []bool{false, true} {
		a.readings[k] = docReading{
			comments:    comments,
			skipSpace:   a.skipTable(comments, isSpaceUnit),
			skipQuote:   a.skipTable(comments, func(u docUnit) bool { return isSpaceUnit(u) || isChar(u, '"') }),
			skipContent: a.skipTable(comments, func(u docUnit) bool { return isSpaceUnit(u) || (u.kind == uCmd && u.cmd != `\endcsname`) }),
		}
	}
	return a
}

// docUnits splits src into units, following the LexRaw tokens. A Text
// token's Value is its source span, so its characters are decoded in place
// with the lexer's own `^^` decoder; a Command spans as many decoded
// characters as its Value has runes.
func docUnits(src string) []docUnit {
	toks := LexRaw(src)
	w := &lexer{src: src, line: 1, col: 1} // walks the source to track positions
	us := make([]docUnit, 0, len(toks)+len(src)/4)
	for _, t := range toks {
		switch t.Kind {
		case Command:
			u := docUnit{kind: uCmd, cmd: t.Value, line: t.Line, col: t.Column}
			for range utf8.RuneCountInString(t.Value) {
				if w.pos >= len(src) {
					break
				}
				_, next, enc := w.char(w.pos)
				u.rawBreak = !enc && isLineBreak(src[next-1])
				w.advance(next - w.pos)
			}
			us = append(us, u)
		case BeginGroup, EndGroup:
			kind := uBegin
			if t.Kind == EndGroup {
				kind = uEnd
			}
			us = append(us, docUnit{kind: kind, line: t.Line, col: t.Column})
			_, next, _ := w.char(w.pos)
			w.advance(next - w.pos)
		default: // Text (LexRaw emits no Comment)
			end := min(w.pos+len(t.Value), len(src))
			for w.pos < end {
				c, next, enc := w.char(w.pos)
				if next > end { // defensive: never read past the token
					c, next, enc = rune(src[w.pos]), w.pos+1, false
				}
				us = append(us, docUnit{kind: uChar, r: c, rawBreak: !enc && (c == '\n' || c == '\r'), line: w.line, col: w.col})
				w.advance(next - w.pos)
			}
		}
	}
	return us
}

func (a *docAnalysis) endsInCR(i int) bool {
	u := a.us[i]
	if u.kind == uChar {
		return u.r == '\r'
	}
	return strings.HasSuffix(u.cmd, "\r")
}

// skipTable builds a table t where t[i] is the first index >= i whose unit
// is not skipped: units matching skip are, and with comments a `%` skips
// to the next line.
func (a *docAnalysis) skipTable(comments bool, skip func(docUnit) bool) []int {
	n := len(a.us)
	t := make([]int, n+1)
	t[n] = n
	for i := n - 1; i >= 0; i-- {
		switch u := a.us[i]; {
		case comments && isChar(u, '%'):
			t[i] = t[a.nextLine[i]]
		case skip(u):
			t[i] = t[i+1]
		default:
			t[i] = i
		}
	}
	return t
}

func isChar(u docUnit, r rune) bool { return u.kind == uChar && u.r == r }

func isSpaceUnit(u docUnit) bool {
	if u.kind != uChar {
		return false
	}
	switch u.r {
	case ' ', '\t', '\n', '\r', '\f':
		return true
	}
	return false
}

func isDigitUnit(u docUnit) bool { return u.kind == uChar && '0' <= u.r && u.r <= '9' }

// forbiddenCommands maps control sequences that are an error wherever they
// appear to their message.
var forbiddenCommands = map[string]string{
	`\documentclass`:      "`\\documentclass` does not belong in an injectable preamble: the document class is set by the export",
	`\documentstyle`:      "`\\documentstyle` does not belong in an injectable preamble: the document class is set by the export",
	`\document`:           "`\\document` starts the document body inside the injectable preamble",
	`\enddocument`:        "`\\enddocument` ends the document inside the injectable preamble",
	`\ShellEscape`:        "`\\ShellEscape` runs a shell command",
	`\DelayedShellEscape`: "`\\DelayedShellEscape` runs a shell command",
}

// environmentHooks are commands that take an environment name without
// opening it, so `\AtBeginEnvironment{document}` is not a boundary.
var environmentHooks = map[string]bool{
	`\AtBeginEnvironment`:     true,
	`\AtEndEnvironment`:       true,
	`\BeforeBeginEnvironment`: true,
	`\AfterEndEnvironment`:    true,
}

// luaShellCalls are the Lua names that start a process, as they appear
// once spaces, quotes, brackets, dots, braces and control sequences are
// dropped (`os["execute"]` is "osexecute").
var luaShellCalls = []string{"execute", "popen", "spawn", "osexec", "iopopen", "osspawn"}

const (
	suggestRemoveBoundary = "Remove it: the export writes the document class and the document environment around the preamble."
	suggestRemoveShell    = "Remove it: exports never run shell commands (TeX runs with -no-shell-escape)."
)

func (a *docAnalysis) report(u docUnit, message, suggestion string) {
	f := docFinding{line: u.line, col: u.col, message: message, suggestion: suggestion}
	if a.seen[f] {
		return
	}
	a.seen[f] = true
	a.found = append(a.found, f)
}

func (a *docAnalysis) check() {
	for i, u := range a.us {
		switch u.kind {
		case uCmd:
			if msg, ok := forbiddenCommands[u.cmd]; ok {
				suggestion := suggestRemoveBoundary
				if strings.Contains(u.cmd, "Shell") {
					suggestion = suggestRemoveShell
				}
				a.report(u, msg, suggestion)
			}
			switch u.cmd {
			case `\write`:
				a.checkWrite(i, i+1, "`\\write18`")
			case `\csname`, `\begincsname`:
				a.checkCsname(i)
			}
		case uBegin:
			a.checkGroup(i)
		}
		if u.kind == uCmd || u.kind == uBegin || isDigitUnit(u) || isChar(u, '=') || isChar(u, ',') {
			a.checkPipe(i)
		}
	}
	a.checkLua()
	slices.SortStableFunc(a.found, func(x, y docFinding) int {
		return cmp.Or(cmp.Compare(x.line, y.line), cmp.Compare(x.col, y.col), cmp.Compare(x.message, y.message))
	})
}

// prevNonSpace returns the index of the last non-space unit before i, or -1.
func (a *docAnalysis) prevNonSpace(i int) int {
	for i--; i >= 0 && isSpaceUnit(a.us[i]); i-- {
	}
	return i
}

// checkWrite reports a `\write` (at unit at) whose stream, starting at unit
// from, is 18 in either reading. `\immediate\write18` is reported once, at
// `\immediate`.
func (a *docAnalysis) checkWrite(at, from int, what string) {
	for k := range a.readings {
		if !a.streamIs18(&a.readings[k], from) {
			continue
		}
		u := a.us[at]
		if p := a.prevNonSpace(at); p >= 0 && a.us[p].kind == uCmd && a.us[p].cmd == `\immediate` {
			u, what = a.us[p], "`\\immediate`"+what
		}
		a.report(u, what+" runs a shell command", suggestRemoveShell)
		return
	}
}

// streamIs18 reports whether the TeX <number> starting at unit i is a
// literal equal to 18 under reading rd.
func (a *docAnalysis) streamIs18(rd *docReading, i int) bool {
	n := len(a.us)
	sign := 1
	i = rd.skipSpace[min(i, n)]
	for i < n && (isChar(a.us[i], '+') || isChar(a.us[i], '-')) {
		if a.us[i].r == '-' {
			sign = -sign
		}
		i = rd.skipSpace[i+1]
	}
	if i >= n {
		return false
	}
	radix := 10
	switch u := a.us[i]; {
	case isChar(u, '`'):
		j := a.nextToken(rd, i+1)
		if j >= n {
			return false
		}
		switch c := a.us[j]; c.kind {
		case uChar:
			return sign*int(c.r) == 18
		case uCmd:
			name := []rune(c.cmd)
			return len(name) == 2 && sign*int(name[1]) == 18
		}
		return false
	case isChar(u, '\''):
		radix, i = 8, rd.skipSpace[i+1]
	case isChar(u, '"'):
		radix, i = 16, rd.skipSpace[i+1]
	}
	val, digits := 0, 0
	for i < n {
		d := digitValue(a.us[i], radix)
		if d < 0 {
			break
		}
		val = min(val*radix+d, 1<<20) // saturate: only 18 matters
		digits++
		i = a.nextToken(rd, i+1)
	}
	return digits > 0 && sign*val == 18
}

// nextToken returns i, or under the comment reading the index after the
// comments starting at i and the spaces TeX skips at the start of a line.
func (a *docAnalysis) nextToken(rd *docReading, i int) int {
	n := len(a.us)
	for rd.comments && i < n && isChar(a.us[i], '%') {
		i = a.nextLine[i]
		for i < n && (isChar(a.us[i], ' ') || isChar(a.us[i], '\t')) {
			i++
		}
	}
	return i
}

func digitValue(u docUnit, radix int) int {
	if u.kind != uChar {
		return -1
	}
	d := -1
	switch r := u.r; {
	case '0' <= r && r <= '9':
		d = int(r - '0')
	case 'A' <= r && r <= 'F': // TeX hex digits are uppercase only
		d = int(r-'A') + 10
	}
	if d >= radix {
		return -1
	}
	return d
}

// maxNameLen bounds the names collected from groups and \csname: longer
// ones cannot be a reported name.
const maxNameLen = 24

// collectName reads the characters from unit i until the closing unit
// (`}` for a group, `\endcsname` for \csname), skipping spaces, comments
// (per rd) and control sequences. It returns the name and the index of the
// closing unit, or ok=false when a group starts or ends first, or the name
// grows past maxNameLen.
func (a *docAnalysis) collectName(rd *docReading, i int, csname bool) (name string, end int, ok bool) {
	var b strings.Builder
	n := len(a.us)
	for i = rd.skipContent[i]; i < n; i = rd.skipContent[i+1] {
		u := a.us[i]
		switch {
		case u.kind == uChar:
			if b.Len() >= maxNameLen {
				return "", 0, false
			}
			b.WriteRune(u.r)
		case u.kind == uEnd && !csname, u.kind == uCmd && csname: // uCmd here is \endcsname
			return b.String(), i, true
		default:
			return "", 0, false
		}
	}
	return "", 0, false
}

// checkGroup reports a `{` group (at unit i) that names the document
// environment.
func (a *docAnalysis) checkGroup(i int) {
	p := a.prevNonSpace(i)
	if p >= 0 && a.us[p].kind == uCmd && environmentHooks[a.us[p].cmd] {
		return
	}
	for k := range a.readings {
		name, _, ok := a.collectName(&a.readings[k], i+1, false)
		if !ok || (name != "document" && name != "enddocument") {
			continue
		}
		if p >= 0 && a.us[p].kind == uCmd && (a.us[p].cmd == `\begin` || a.us[p].cmd == `\end`) {
			a.report(a.us[p], "`"+a.us[p].cmd+"{"+name+"}` is a document boundary inside the injectable preamble", suggestRemoveBoundary)
		} else {
			a.report(a.us[i], "`{"+name+"}` may open or close the document environment inside the injectable preamble", suggestRemoveBoundary)
		}
	}
}

// checkCsname reports a `\csname ...\endcsname` (at unit i) that builds a
// reported command.
func (a *docAnalysis) checkCsname(i int) {
	for k := range a.readings {
		rd := &a.readings[k]
		name, end, ok := a.collectName(rd, i+1, true)
		if !ok {
			continue
		}
		switch {
		case name == "write":
			a.checkWrite(i, end+1, "`\\csname write\\endcsname18`")
		case strings.HasPrefix(name, "write") && isDecimal18(name[len("write"):]):
			a.report(a.us[i], "`\\csname "+name+"\\endcsname` names `\\write18`, which runs a shell command", suggestRemoveShell)
		default:
			if msg, found := forbiddenCommands[`\`+name]; found {
				a.report(a.us[i], "`\\csname "+name+"\\endcsname`: "+msg, suggestRemoveBoundary)
			}
		}
	}
}

// isDecimal18 reports whether s is a run of decimal digits whose value is 18.
func isDecimal18(s string) bool {
	s = strings.TrimLeft(s, "0")
	return s == "18"
}

// checkPipe reports a `|` that starts a filename after unit i.
func (a *docAnalysis) checkPipe(i int) {
	n := len(a.us)
	for k := range a.readings {
		if j := a.readings[k].skipQuote[i+1]; j < n && isChar(a.us[j], '|') {
			a.report(a.us[j], "a filename starting with `|` (as in `\\input|\"cmd\"` or `\\openin`/`\\openout`) runs a shell command", suggestRemoveShell)
		}
	}
}

// checkLua reports Lua process calls in either reading.
func (a *docAnalysis) checkLua() {
	n := len(a.us)
	for k := range a.readings {
		rd := &a.readings[k]
		var b strings.Builder
		var at []int // unit index of each byte of b
		for i := 0; i < n; i++ {
			if rd.comments && isChar(a.us[i], '%') {
				i = a.nextLine[i] - 1
				continue
			}
			u := a.us[i]
			if u.kind != uChar || isSpaceUnit(u) || strings.ContainsRune("\"'[].", u.r) {
				continue
			}
			size, _ := b.WriteRune(u.r)
			for range size {
				at = append(at, i)
			}
		}
		text := b.String()
		type span struct{ start, end int }
		var spans []span
		for _, call := range luaShellCalls {
			for off := 0; ; {
				j := strings.Index(text[off:], call)
				if j < 0 {
					break
				}
				spans = append(spans, span{off + j, off + j + len(call)})
				off += j + 1
			}
		}
		slices.SortFunc(spans, func(x, y span) int { return cmp.Compare(x.start, y.start) })
		for s := 0; s < len(spans); {
			start, end := spans[s].start, spans[s].end
			for s++; s < len(spans) && spans[s].start < end; s++ {
				end = max(end, spans[s].end)
			}
			a.report(a.us[at[start]], "Lua call `"+text[start:end]+"` can run a shell command", suggestRemoveShell)
		}
	}
}
