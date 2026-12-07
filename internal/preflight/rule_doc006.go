package preflight

import (
	"cmp"
	"slices"
	"strings"
	"unicode/utf8"
)

// DocumentBoundaryRule is PF-DOC-006: an injectable (custom) preamble must
// not contain document boundaries, shell escapes, pipe filenames or Lua.
//
// The rule is an allowlist (D-21): the guarded commands below are accepted
// only in a plainly literal form, and anything else is an error. It reads
// the source only through LexRaw (D-20), which hides nothing, so matches
// inside `%` comments and verbatim bodies are reported on purpose. Before
// matching, NUL and DEL characters (`^^@`, `^^?` and the raw bytes) are
// dropped, as TeX ignores or discards them while reading.
//
// Errors:
//   - `\documentclass`, `\documentstyle`, `\document`, `\enddocument`,
//     `\ShellEscape` and `\DelayedShellEscape`, anywhere;
//   - `\begin`/`\end` whose argument is not `{name}` with name made of
//     ASCII letters and an optional final `*`, or whose name is `document`
//     or `enddocument`; `\begin{luacode}` and `\begin{luacode*}`;
//   - any Lua entry point: a control sequence whose name contains
//     directlua, latelua, luaexec, luadirect, luafunction, luabytecode or
//     luacode;
//   - the expl3 Lua, shell and primitive forms: a control word whose expl3
//     name (letters, `_`, `:` and `@`, as under `\ExplSyntaxOn`), with any
//     leading `_` removed, starts with `lua_` or `sys_shell_`, or starts
//     with `tex_` and ends in `:D`, such as `\lua_now:n`, `\sys_shell_now:n`,
//     `\tex_write:D` or the internal `\__lua_now:n` and `\__sys_shell_now:e`;
//   - any `\openout`: a preamble that writes a file can `\input` it later
//     and run what every other check rejects;
//   - `\write` whose stream is not a literal decimal 0..15 followed, after
//     optional spaces, by `{`;
//   - `\openin` whose stream is not a literal decimal 0..15 (an optional
//     `=` may follow it), or whose filename is not literal;
//   - `\input` (also `\@@input`, `\@input`, `\@iinput`), `\include`,
//     `\InputIfFileExists`, `\@input@` and `\IfFileExists` whose filename
//     is not literal. A literal filename is `{text}`, or for `\input` and
//     `\openin` also a bare word, where text has only ASCII letters, digits
//     and `./-_+` (and spaces inside braces): no `|`, no control sequence,
//     no active character such as `~` or `"`, no `%`;
//   - `\usepackage`, `\RequirePackage`, `\LoadClass` (and the
//     `\RequirePackageWithOptions` and `\LoadClassWithOptions` variants)
//     whose optional `[options]` or `{names}` argument is not literal: the
//     same characters as a filename, plus `,`, `=` and white space. The
//     options also accept `!:;'()` (`linkcolor=red!50!black`), nested
//     braces (`[pdftitle={A: B}]`) and a `%` line continuation whose
//     comment holds no brace and no `]`, so that the comment and the
//     character readings of `%` end the options at the same `]`. Non-ASCII
//     stays an error: it is active under pdflatex with inputenc;
//   - `\csname` (or `\begincsname`) whose literal name is a guarded
//     command, such as `\csname write18\endcsname`;
//   - outside the arguments checked above, a `|` that starts a word: the
//     unit before it (spaces and `"` skipped) is not an ASCII letter, a
//     digit, another `|` or a delimiter command such as `\left`, which
//     covers pipe filenames given to other commands (`\usepackage{|cmd}`).
//
// `\immediate` before `\write`, `\openin` or `\openout` is part of the
// construct, so `\immediate\write18` is one error, reported at
// `\immediate`. Catcode changes and control-sequence indirection, which no
// lexer can follow, are warnings added by LW-118.
type DocumentBoundaryRule struct{}

// docRuleCode is the code of DocumentBoundaryRule.
const docRuleCode = "PF-DOC-006"

// Code returns "PF-DOC-006".
func (DocumentBoundaryRule) Code() string { return docRuleCode }

// Check reports every construct of in.Source outside the allowlist as an
// error. The diagnostics are ordered by position and the result is nil
// when the source is clean.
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

type docAnalysis struct {
	us []docUnit
	// nextLine[i] is the index just after the first raw line break at or
	// after i (a "\r\n" pair counts once), or len(us).
	nextLine []int
	// covered marks units inside the arguments of guarded commands, which
	// their own check reports.
	covered []bool
	found   []docFinding
	seen    map[docFinding]bool
}

func newDocAnalysis(src string) *docAnalysis {
	a := &docAnalysis{us: docUnits(src), seen: map[docFinding]bool{}}
	n := len(a.us)
	a.covered = make([]bool, n)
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
	return a
}

// docUnits splits src into units, following the LexRaw tokens. A Text
// token's Value is its source span, so its characters are decoded in place
// with the lexer's own `^^` decoder; a Command spans as many decoded
// characters as its Value has runes. NUL and DEL characters are dropped
// (D-21): LaTeX ignores NUL (catcode 9) and discards DEL (catcode 15)
// after an error, so neither separates the characters around it.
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
				if c != 0 && c != 0x7F {
					us = append(us, docUnit{kind: uChar, r: c, rawBreak: !enc && (c == '\n' || c == '\r'), line: w.line, col: w.col})
				}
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

func isASCIILetter(r rune) bool { return ('a' <= r && r <= 'z') || ('A' <= r && r <= 'Z') }

func isASCIIAlnum(r rune) bool { return isASCIILetter(r) || ('0' <= r && r <= '9') }

// isFileChar reports whether r may appear in a literal filename.
func isFileChar(r rune) bool { return isASCIIAlnum(r) || strings.ContainsRune("./-_+", r) }

const (
	suggestBoundary = "Remove it: the export writes the document class and the document environment around the preamble."
	suggestShell    = "Remove it: exports never run shell commands (TeX runs with -no-shell-escape)."
	suggestLua      = "Remove it: Lua code is not allowed in an injectable preamble."
	suggestWrite    = "Write to a literal stream 0-15 followed by `{`, as in `\\write3{...}`, or remove it."
	suggestFile     = "Use a literal filename such as `\\input{chapters/intro}`: ASCII letters, digits and ./-_+ only."
	suggestEnv      = "Use a literal environment name such as `\\begin{center}`."
	suggestPipe     = "Remove the `|`: a filename starting with `|` runs a shell command."
	suggestOpenout  = "Remove it: an injectable preamble must not write files."
	suggestPackage  = "Use literal names and options such as `\\usepackage[a5paper,margin=2cm]{geometry}`: ASCII letters, digits, spaces and ./-_+,= only."
)

// forbiddenCommands maps control sequences that are an error wherever they
// appear to their message and suggestion.
var forbiddenCommands = map[string][2]string{
	`\documentclass`:      {"`\\documentclass` does not belong in an injectable preamble: the document class is set by the export", suggestBoundary},
	`\documentstyle`:      {"`\\documentstyle` does not belong in an injectable preamble: the document class is set by the export", suggestBoundary},
	`\document`:           {"`\\document` starts the document body inside the injectable preamble", suggestBoundary},
	`\enddocument`:        {"`\\enddocument` ends the document inside the injectable preamble", suggestBoundary},
	`\ShellEscape`:        {"`\\ShellEscape` runs a shell command", suggestShell},
	`\DelayedShellEscape`: {"`\\DelayedShellEscape` runs a shell command", suggestShell},
}

// luaNames are substrings of control-sequence names that run Lua code.
var luaNames = []string{"directlua", "latelua", "luaexec", "luadirect", "luafunction", "luabytecode", "luacode"}

func isLuaName(name string) bool {
	for _, s := range luaNames {
		if strings.Contains(name, s) {
			return true
		}
	}
	return false
}

// fileCommands are the commands whose first argument is a filename; the
// value reports whether a bare (unbraced) filename is accepted.
var fileCommands = map[string]bool{
	`\input`: true, `\@@input`: true, `\@input`: true, `\@iinput`: true,
	`\include`: false, `\InputIfFileExists`: false, `\@input@`: false, `\IfFileExists`: false,
}

// packageCommands load a package or class: `[options]` (optional) then
// `{names}`, both of which must be literal.
var packageCommands = map[string]bool{
	`\usepackage`: true, `\RequirePackage`: true, `\LoadClass`: true,
	`\RequirePackageWithOptions`: true, `\LoadClassWithOptions`: true,
}

// isExpl3Forbidden reports whether name, an expl3 control-word name
// without its backslash, is a Lua, shell or TeX-primitive form.
func isExpl3Forbidden(name string) bool {
	// The internal names of the same modules start with `__`, such as
	// `\__lua_now:n`, which expl3 defines as `\tex_directlua:D`.
	name = strings.TrimLeft(name, "_")
	return strings.HasPrefix(name, "lua_") || strings.HasPrefix(name, "sys_shell_") ||
		(strings.HasPrefix(name, "tex_") && strings.HasSuffix(name, ":D"))
}

// guardedNames are names that \csname must not build: they are checked
// only when written literally.
var guardedNames = map[string]bool{
	"begin": true, "end": true, "input": true, "include": true, "InputIfFileExists": true,
	"IfFileExists": true, "openin": true, "openout": true, "immediate": true,
	"@@input": true, "@input": true, "@iinput": true, "@input@": true,
	"usepackage": true, "RequirePackage": true, "LoadClass": true,
	"RequirePackageWithOptions": true, "LoadClassWithOptions": true,
}

func isGuardedName(name string) bool {
	_, forbidden := forbiddenCommands[`\`+name]
	return forbidden || guardedNames[name] || isWriteName(name) || isLuaName(name) || isExpl3Forbidden(name)
}

// isWriteName reports whether name is "write" followed only by characters
// of a TeX number, as in `\csname write18\endcsname`.
func isWriteName(name string) bool {
	rest, ok := strings.CutPrefix(name, "write")
	return ok && strings.Trim(rest, "0123456789+-'\"`ABCDEF") == ""
}

// delimiterCommands may be followed by `|` as a math delimiter.
var delimiterCommands = map[string]bool{
	`\left`: true, `\right`: true, `\middle`: true,
	`\big`: true, `\Big`: true, `\bigg`: true, `\Bigg`: true,
	`\bigl`: true, `\Bigl`: true, `\biggl`: true, `\Biggl`: true,
	`\bigr`: true, `\Bigr`: true, `\biggr`: true, `\Biggr`: true,
	`\bigm`: true, `\Bigm`: true, `\biggm`: true, `\Biggm`: true,
}

func (a *docAnalysis) report(u docUnit, message, suggestion string) {
	f := docFinding{line: u.line, col: u.col, message: message, suggestion: suggestion}
	if a.seen[f] {
		return
	}
	a.seen[f] = true
	a.found = append(a.found, f)
}

func (a *docAnalysis) check() {
	for i := 0; i < len(a.us); i++ {
		if a.us[i].kind != uCmd {
			continue
		}
		name, next := a.commandName(i)
		if f, ok := forbiddenCommands[name]; ok {
			a.report(a.us[i], f[0], f[1])
		}
		switch expl, isExpl := a.expl3Name(i); {
		case isLuaName(name):
			a.report(a.us[i], "`"+name+"` runs Lua code", suggestLua)
		case isExpl:
			a.report(a.us[i], "`\\"+expl+"` is an expl3 Lua, shell or TeX-primitive command", expl3Suggestion(expl))
		case name == `\write`:
			a.checkWrite(i, next)
		case name == `\openin`:
			a.checkOpen(i, next, name)
		case name == `\openout`:
			a.checkOpenout(i, next)
		case packageCommands[name]:
			a.checkPackage(i, next, name)
		case name == `\begin` || name == `\end`:
			a.checkEnv(i, next, name)
		case name == `\csname` || name == `\begincsname`:
			a.checkCsname(i, next)
		default:
			if bare, ok := fileCommands[name]; ok {
				if end, good := a.fileArg(next, bare); !good {
					a.cover(i, end)
					a.report(a.us[i], "`"+name+"` must name a literal file", suggestFile)
				}
			}
		}
	}
	for i, u := range a.us {
		if isChar(u, '|') && !a.covered[i] && a.startsWord(i) {
			a.report(u, "a `|` that starts a filename (as in `\\input|\"cmd\"`) runs a shell command", suggestPipe)
		}
	}
	slices.SortStableFunc(a.found, func(x, y docFinding) int {
		return cmp.Or(cmp.Compare(x.line, y.line), cmp.Compare(x.col, y.col), cmp.Compare(x.message, y.message))
	})
}

// commandName returns the name of the command at unit i and the index of
// the unit after it. LexRaw never reads `@` as a letter, so `\@@input`
// arrives as `\@` followed by the characters `@input`; commandName joins
// them back, as `\makeatletter` would.
func (a *docAnalysis) commandName(i int) (string, int) {
	name := a.us[i].cmd
	if name != `\@` {
		return name, i + 1
	}
	j := i + 1
	var b strings.Builder
	b.WriteString(name)
	for ; j < len(a.us) && a.us[j].kind == uChar && (isASCIILetter(a.us[j].r) || a.us[j].r == '@') && b.Len() < 64; j++ {
		b.WriteRune(a.us[j].r)
	}
	return b.String(), j
}

// expl3Name reads the command at unit i as expl3 would under
// `\ExplSyntaxOn`, where `_` and `:` are letters: LexRaw ends a control
// word before them, so `\lua_now:n` arrives as `\lua` and the characters
// `_now:n`. It reports whether that name is a forbidden expl3 form, and
// returns the name without its backslash. The characters read belong to
// no other command, so the whole scan stays linear.
func (a *docAnalysis) expl3Name(i int) (string, bool) {
	cmd := a.us[i].cmd
	if len(cmd) < 2 || !isExpl3Letter(rune(cmd[1])) {
		return "", false // a control symbol, or a name with non-ASCII letters
	}
	var b strings.Builder
	b.WriteString(cmd[1:])
	for j := i + 1; j < len(a.us) && a.us[j].kind == uChar && isExpl3Letter(a.us[j].r); j++ {
		b.WriteRune(a.us[j].r)
	}
	name := b.String()
	return name, isExpl3Forbidden(name)
}

func isExpl3Letter(r rune) bool { return isASCIILetter(r) || r == '_' || r == ':' || r == '@' }

func expl3Suggestion(name string) string {
	name = strings.TrimLeft(name, "_")
	switch {
	case strings.HasPrefix(name, "lua_"):
		return suggestLua
	case strings.HasPrefix(name, "sys_shell_"):
		return suggestShell
	}
	return "Remove it: TeX primitives through expl3 names bypass the preamble checks."
}

// skipSpace returns the first index >= i that is not a space.
func (a *docAnalysis) skipSpace(i int) int {
	for i < len(a.us) && isSpaceUnit(a.us[i]) {
		i++
	}
	return i
}

// coverLimit bounds how far past a failure the argument is marked covered.
const coverLimit = 256

// cover marks the units from i to end (exclusive) covered, then the rest
// of the argument up to its closing `}` or the end of the line, within
// coverLimit, so a `|` in a rejected argument is not reported twice.
func (a *docAnalysis) cover(i, end int) {
	n := len(a.us)
	end = min(end, n)
	for ; i < end; i++ {
		a.covered[i] = true
	}
	for k := 0; i < n && k < coverLimit; i, k = i+1, k+1 {
		u := a.us[i]
		if u.kind == uEnd || isChar(u, '\n') || isChar(u, '\r') {
			break
		}
		a.covered[i] = true
	}
}

// coverToGroupEnd marks the units from i up to the next `}` covered,
// across line breaks, within coverLimit: a package list may span lines
// (`{a,%` then `|x}`), and its rejected rest is reported once.
func (a *docAnalysis) coverToGroupEnd(i int) {
	for k := 0; i < len(a.us) && k < coverLimit && a.us[i].kind != uEnd; i, k = i+1, k+1 {
		a.covered[i] = true
	}
}

// reportAt reports at the command at unit i, or at a directly preceding
// `\immediate`, which is part of the construct.
func (a *docAnalysis) reportAt(i int, message, suggestion string) {
	p := i - 1
	for p >= 0 && isSpaceUnit(a.us[p]) {
		p--
	}
	u := a.us[i]
	if p >= 0 && a.us[p].kind == uCmd && a.us[p].cmd == `\immediate` {
		u = a.us[p]
		message = "`\\immediate`" + message
	}
	a.report(u, message, suggestion)
}

// literalStream reads a decimal stream number 0..15 at unit i (after
// spaces) and returns the index after it.
func (a *docAnalysis) literalStream(i int) (int, bool) {
	i = a.skipSpace(i)
	val, digits := 0, 0
	for ; i < len(a.us) && a.us[i].kind == uChar && '0' <= a.us[i].r && a.us[i].r <= '9'; i++ {
		val = min(val*10+int(a.us[i].r-'0'), 1000)
		digits++
	}
	return i, digits > 0 && val <= 15
}

// checkWrite accepts `\write<0..15>{`.
func (a *docAnalysis) checkWrite(i, next int) {
	j, ok := a.literalStream(next)
	if j = a.skipSpace(j); ok && j < len(a.us) && a.us[j].kind == uBegin {
		return
	}
	a.cover(i, j+1)
	a.reportAt(i, "`\\write` stream must be a literal number 0-15 followed by `{` (`\\write18` runs a shell command)", suggestWrite)
}

// checkOpen accepts `\openin<0..15>[=]<literal file>` (and \openout).
func (a *docAnalysis) checkOpen(i, next int, name string) {
	j, ok := a.literalStream(next)
	if ok {
		if j = a.skipSpace(j); j < len(a.us) && isChar(a.us[j], '=') {
			j++
		}
		var good bool
		if j, good = a.fileArg(j, true); good {
			return
		}
	}
	a.cover(i, j+1)
	a.reportAt(i, "`"+name+"` must use a literal stream number 0-15 and a literal filename (a `|` filename runs a shell command)", suggestFile)
}

// checkOpenout reports any `\openout`. The stream and filename are still
// read so that the rest of the construct, such as a `|x` filename, is not
// reported a second time.
func (a *docAnalysis) checkOpenout(i, next int) {
	j, ok := a.literalStream(next)
	if ok {
		if j = a.skipSpace(j); j < len(a.us) && isChar(a.us[j], '=') {
			j++
		}
		j, _ = a.fileArg(j, true)
	}
	a.cover(i, j+1)
	if j < len(a.us) && isChar(a.us[j], '%') {
		// The stream or filename goes on after a comment, as in
		// `\openout1%` then `5=|x`: the next line is part of the construct.
		a.cover(a.nextLine[j], a.nextLine[j])
	}
	a.reportAt(i, "`\\openout` writes a file that a later `\\input` can run", suggestOpenout)
}

// isPackageChar reports whether r may appear in a literal package or class
// name list or option list.
func isPackageChar(r rune) bool {
	return isFileChar(r) || strings.ContainsRune(",= \t\n\r", r)
}

// checkPackage accepts `\usepackage[options]{names}` (and the other
// package commands) where options and names are literal.
func (a *docAnalysis) checkPackage(i, next int, name string) {
	n := len(a.us)
	j := a.skipSpace(next)
	good := true
	if j < n && isChar(a.us[j], '[') {
		j, good = a.optionArg(j + 1)
	}
	if good {
		j = a.skipSpace(j)
		if j >= n || a.us[j].kind != uBegin {
			good = false
		} else {
			chars := 0
			for j++; j < n; j++ {
				u := a.us[j]
				if u.kind == uEnd {
					break
				}
				if u.kind != uChar || !isPackageChar(u.r) {
					good = false
					break
				}
				if isASCIIAlnum(u.r) {
					chars++
				}
			}
			good = good && j < n && chars > 0
		}
	}
	if good {
		return
	}
	a.cover(i, j+1)
	a.coverToGroupEnd(j + 1)
	a.report(a.us[i], "`"+name+"` must name literal packages with literal options", suggestPackage)
}

// optionArg reads the option list from unit i (just after `[`) up to its
// `]`, accepting literal characters, `!:;'()`, balanced braces and `%`. The
// text after a `%` up to the line break is still checked, and must hold no
// brace and no `]`: TeX skips it as a comment, so either would close the
// list at a different place than this scan does. It returns the index
// after `]`, or of the first offending unit, and whether the list is
// literal.
func (a *docAnalysis) optionArg(i int) (int, bool) {
	depth := 0
	comment := false
	for ; i < len(a.us); i++ {
		u := a.us[i]
		if u.rawBreak {
			comment = false
		}
		switch {
		case comment && (u.kind == uBegin || u.kind == uEnd || isChar(u, ']')):
			return i, false
		case isChar(u, '%'):
			comment = true
		case u.kind == uChar && strings.ContainsRune("!:;'()", u.r):
		case u.kind == uBegin:
			depth++
		case u.kind == uEnd:
			if depth == 0 {
				return i, false
			}
			depth--
		case depth == 0 && isChar(u, ']'):
			return i + 1, true
		case u.kind != uChar || !isPackageChar(u.r):
			return i, false
		}
	}
	return i, false
}

// fileArg checks the filename starting at unit i (after spaces): `{text}`,
// or with bare a word of file characters ended by a space, a brace or the
// end of the source. It returns the index after the filename, or of the
// first offending unit, and whether the filename is literal.
func (a *docAnalysis) fileArg(i int, bare bool) (int, bool) {
	n := len(a.us)
	i = a.skipSpace(i)
	if i < n && a.us[i].kind == uBegin {
		chars := 0
		for j := i + 1; j < n; j++ {
			switch u := a.us[j]; {
			case u.kind == uEnd:
				return j + 1, chars > 0
			case isChar(u, ' '):
			case u.kind == uChar && isFileChar(u.r):
				chars++
			default:
				return j, false
			}
		}
		return n, false
	}
	if !bare {
		return i, false
	}
	j := i
	for j < n && a.us[j].kind == uChar && isFileChar(a.us[j].r) {
		j++
	}
	if j == i {
		return i, false
	}
	if j < n && a.us[j].kind != uBegin && a.us[j].kind != uEnd && !isSpaceUnit(a.us[j]) {
		return j, false
	}
	return j, true
}

// checkEnv accepts `\begin{name}` and `\end{name}` where name is ASCII
// letters with an optional final `*`, other than the document environment
// (and, for \begin, luacode).
func (a *docAnalysis) checkEnv(i, next int, cmd string) {
	n := len(a.us)
	j := a.skipSpace(next)
	if j >= n || a.us[j].kind != uBegin {
		a.cover(i, j+1)
		a.report(a.us[i], "`"+cmd+"` must be followed by a literal environment name in braces", suggestEnv)
		return
	}
	var b strings.Builder
	k := j + 1
	for ; k < n && a.us[k].kind == uChar && isASCIILetter(a.us[k].r) && b.Len() < 64; k++ {
		b.WriteRune(a.us[k].r)
	}
	if b.Len() > 0 && k < n && isChar(a.us[k], '*') {
		b.WriteRune('*')
		k++
	}
	name := b.String()
	if name == "" || k >= n || a.us[k].kind != uEnd {
		a.cover(i, k+1)
		a.report(a.us[i], "`"+cmd+"` must be followed by a literal environment name in braces", suggestEnv)
		return
	}
	switch {
	case name == "document" || name == "enddocument":
		a.report(a.us[i], "`"+cmd+"{"+name+"}` is a document boundary inside the injectable preamble", suggestBoundary)
	case cmd == `\begin` && (name == "luacode" || name == "luacode*"):
		a.report(a.us[i], "`\\begin{"+name+"}` runs Lua code", suggestLua)
	}
}

// checkCsname reports `\csname name\endcsname` whose name, with spaces,
// control sequences and (in one reading) `%` comments dropped, is a
// guarded command such as write18.
func (a *docAnalysis) checkCsname(i, next int) {
	for _, comments := range []bool{false, true} {
		name, ok := a.csnameName(next, comments)
		if ok && isGuardedName(name) {
			a.report(a.us[i], "`\\csname "+name+"\\endcsname` builds the guarded command `\\"+name+"`", suggestShell)
		}
	}
}

// maxNameLen bounds the names collected from \csname, and csnameLimit the
// units read for one name.
const (
	maxNameLen  = 32
	csnameLimit = 256
)

func (a *docAnalysis) csnameName(i int, comments bool) (string, bool) {
	var b strings.Builder
	// Units after csnameLimit are not read, which keeps nested \csname
	// linear; longer names are left to the LW-118 \csname warning.
	for n, limit := len(a.us), i+csnameLimit; i < n && i < limit; i++ {
		switch u := a.us[i]; {
		case comments && isChar(u, '%'):
			i = a.nextLine[i] - 1
		case isSpaceUnit(u):
		case u.kind == uCmd && u.cmd == `\endcsname`:
			return b.String(), true
		case u.kind == uCmd:
		case u.kind == uChar && b.Len() < maxNameLen:
			b.WriteRune(u.r)
		default:
			return "", false
		}
	}
	return "", false
}

// startsWord reports whether the `|` at unit i starts a word: the unit
// before it, skipping spaces and `"`, is not an ASCII letter or digit,
// another `|`, or a delimiter command such as `\left`.
func (a *docAnalysis) startsWord(i int) bool {
	p := i - 1
	for p >= 0 && (isSpaceUnit(a.us[p]) || isChar(a.us[p], '"')) {
		p--
	}
	if p < 0 {
		return true
	}
	switch u := a.us[p]; u.kind {
	case uCmd:
		return !delimiterCommands[u.cmd]
	case uChar:
		return !isASCIIAlnum(u.r) && u.r != '|'
	}
	return true
}
