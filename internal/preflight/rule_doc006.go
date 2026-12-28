package preflight

import (
	"cmp"
	"slices"
	"strings"
	"unicode/utf8"
)

// DocumentBoundaryRule is PF-DOC-006: an injectable (custom) preamble must
// not contain document boundaries, shell escapes, pipe filenames, Lua or
// PDF file embedding.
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
//   - `\import{folder}{file}` and the other commands of the import package
//     (importCommands) whose folder or file is not such a `{text}`; the
//     folder may be empty;
//   - `\usepackage`, `\RequirePackage`, `\LoadClass` (and the
//     `\RequirePackageWithOptions` and `\LoadClassWithOptions` variants)
//     whose optional `[options]` or `{names}` argument is not literal: the
//     same characters as a filename, plus `,`, `=` and white space. The
//     options also accept `!:;'()` (`linkcolor=red!50!black`), nested
//     braces (`[pdftitle={A: B}]`) and a `%` line continuation whose
//     comment holds no brace and no `]`, so that the comment and the
//     character readings of `%` end the options at the same `]`. The names
//     accept the same continuation (`{amsmath,%` then `amssymb}`). Non-ASCII
//     stays an error: it is active under pdflatex with inputenc;
//   - `\csname` (or `\begincsname`) whose literal name is a guarded
//     command, such as `\csname write18\endcsname`;
//   - outside the arguments checked above, a `|` that starts a word: the
//     unit before it (spaces and `"` skipped) is not an ASCII letter, a
//     digit, another `|` or a delimiter command such as `\left`, which
//     covers pipe filenames given to other commands (`\includegraphics{|cmd}`).
//     A rule in a literal column specification is not one (markColumns), and
//     the text of a comment before the `|` does not count;
//   - an encoded `^^M`, or `^^A`, as a character outside comments, after
//     which TeX can skip the rest of the line (`\^^M`, a control symbol, is
//     not one);
//   - PDF file embedding (LW-159), which `openin_any=p` does not stop:
//     `\pdfobj` and `\pdfextension obj` unless followed by literal
//     keywords other than `file` and then `{`; `\pdfximage`,
//     `\pdfextension ximage`, `\saveimageresource`, `\XeTeXpicfile` and
//     `\XeTeXpdffile` unless their keywords are literal and their filename
//     is a literal project-relative path (no leading `/`, no segment
//     starting with `.`, no `^^` notation, no space); `\pdffiledump`,
//     `\pdffilesize`, `\pdffilemoddate`, `\filedump`, `\filesize`,
//     `\filemoddate` anywhere, and `\pdfmdfivesum`/`\mdfivesum` unless
//     followed by `{`; `\special` whose literal head is `pdf:` fstream,
//     image, img, epdf, obj or object, `psfile=` or `ps: plotfile`, or
//     whose key or operation is not literal (a `#` parameter included);
//     `\special` whose key (a word before `:` or `=`) is not one of
//     specialKeys, such as xdvipdfmx `html:`; `\pdfextension` with any
//     keyword outside pdfExtensionSafe (LuaTeX matches by prefix, so
//     `objfile` is `obj file`); expl3 `\pdf_object_write*` and
//     `\pdffile_embed_file*`; the packages in embedPackages, whether
//     loaded by `\usepackage` or by an input command
//     (`\input{embedfile.sty}`); and a literal alias or definition of an
//     embedding command: `\let`, `\futurelet`, `\LetLtxMacro`,
//     `\NewCommandCopy` and the expl3 `\cs_*_eq` functions naming one, and
//     `\def`/`\edef`/`\gdef`/`\xdef` whose target or body names one;
//     the pdftexcmds file reads (`\pdf@filedump`, `\pdf@filesize`,
//     `\pdf@filemoddate`, `\pdf@filemdfivesum`) and the expl3 ones
//     (`\file_get_hex_dump`, `\file_mdfive_hash`, `\file_size`,
//     `\file_timestamp` and their variants); LaTeX's internal package
//     loaders (`\@onefilewithoptions`, `\@fileswithoptions`, ...); expl3
//     `\file_input:n` and its variants unless given a literal braced
//     filename that loads none of embedPackages;
//   - a dangerous name (groupOf: an embedding or file-read command, a
//     LaTeX package loader such as `\load@onefilewithoptions`, or an
//     aliasing command such as `\let`, `\def`, `\global` or
//     `\cs_set_eq:NN`) in any position: a package loader used directly;
//     a literal `\csname...\endcsname` or expl3 `c` argument naming one;
//     an argument of an alias command naming one, in N or braced form; a
//     definition body (`\def`, `\newcommand`, `\cs_set:Npn`, ...) naming
//     an embedding command or a loader, or an aliasing command without all
//     its arguments (`\def\L{\let}`, `\def\L#1#2{\let#1#2}`).
//
// `\immediate` before `\write`, `\openin` or `\openout` is part of the
// construct, so `\immediate\write18` is one error, reported at
// `\immediate`.
//
// Warnings (LW-118), for what no lexer can follow; at most one per command
// and none where an error stands:
//   - `\catcode`, `\catcodetable`, `\scantokens`, `\scantextokens` and the
//     expl3 `\char_set_catcode*`, `\cctab_*` and `\tl_*rescan` functions;
//     `\lccode` with `\lowercase` in the source, and `\uccode` with
//     `\uppercase`, which change characters;
//   - `\csname`, `\begincsname`, `\@nameuse`, `\UseName`, `\csuse`, `\use:c`,
//     `\cs:w` and csArgs (`\letcs`, `\csdef`, ...) with any name,
//     `\ExpandArgs` with a `c` type, and another expl3 `c` argument whose name has
//     a control sequence in it;
//   - an alias or definition command (aliasCommands and the expl3 ones)
//     whose arguments or body name `\write`, `\immediate`, `\openout`,
//     `\openin` or `\input` (ioNames);
//   - expansionCommands, such as `\the`, `\number` and the primitive
//     conditionals, outside the arguments that an error rejects;
//   - `\write` whose text has a control sequence, and the expl3 file
//     writers and inputs (`\iow_open:Nn`, `\iow_now:Nn`, `\file_input:n`);
//   - `\PassOptionsToPackage`, `\PassOptionsToClass` and the date argument
//     of `\usepackage` when they are not literal;
//   - a dangerous name or one of ioNames kept for later in `\toks`,
//     `\aftergroup`, `\afterassignment` or an expl3 list;
//   - one of them left without its arguments at the end of the code given
//     to hookCommands, such as `\AtBeginDocument{\let}` or
//     `\everypar{\input}`.
type DocumentBoundaryRule struct{}

// docRuleCode is the code of DocumentBoundaryRule.
const docRuleCode = "PF-DOC-006"

// Code returns "PF-DOC-006".
func (DocumentBoundaryRule) Code() string { return docRuleCode }

// Check reports every construct of in.Source outside the allowlist as an
// error, and what the allowlist cannot follow as a warning. The diagnostics
// are ordered by position and the result is nil when the source is clean.
func (DocumentBoundaryRule) Check(in Input) []PreFlightDiagnostic {
	a := newDocAnalysis(in.Source)
	a.check()
	a.warn()
	a.sortFound()
	if len(a.found) == 0 {
		return nil
	}
	out := make([]PreFlightDiagnostic, 0, len(a.found))
	for _, f := range a.found {
		severity := SeverityError
		if f.warning {
			severity = SeverityWarning
		}
		out = append(out, PreFlightDiagnostic{
			RuleCode:   docRuleCode,
			Severity:   severity,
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
	rawBreak bool
	// enc is set when the character (uChar) was written in `^^` notation.
	enc       bool
	line, col int
}

// docFinding is one diagnostic before it gets the rule code and file path.
type docFinding struct {
	line, col           int
	message, suggestion string
	warning             bool
}

type docAnalysis struct {
	us []docUnit
	// nextLine[i] is the index just after the first raw line break at or
	// after i (a "\r\n" pair counts once), or len(us).
	nextLine []int
	// covered marks units inside the arguments of guarded commands, which
	// their own check reports.
	covered []bool
	// aliased marks embedding commands already reported as the source of
	// an alias (`\let\x\pdfobj`), so they are not reported twice.
	aliased []bool
	// column marks each `|` that is a rule in a column specification.
	column []bool
	// hidden marks each unit that TeX may skip: a comment character stands
	// before it on its source line.
	hidden []bool
	// match[i] is the index of the `}` that closes the `{` at unit i, or
	// -1 when it is unclosed; computed once so that skipGroup is O(1).
	match []int
	found []docFinding
	seen  map[docFinding]bool
	// warning is set while warn runs: report then adds warnings, and none
	// at a position of errorAt.
	warning bool
	errorAt map[[2]int]bool
}

func newDocAnalysis(src string) *docAnalysis {
	a := &docAnalysis{us: docUnits(src), seen: map[docFinding]bool{}}
	n := len(a.us)
	a.covered = make([]bool, n)
	a.aliased = make([]bool, n)
	a.column = make([]bool, n)
	a.hidden = make([]bool, n)
	hides := false
	for i, u := range a.us {
		a.hidden[i] = hides
		hides = (hides || isChar(u, '%')) && !u.rawBreak
	}
	a.match = make([]int, n)
	var open []int
	for i, u := range a.us {
		a.match[i] = -1
		switch u.kind {
		case uBegin:
			open = append(open, i)
		case uEnd:
			if len(open) > 0 {
				a.match[open[len(open)-1]] = i
				open = open[:len(open)-1]
			}
		}
	}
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
					us = append(us, docUnit{kind: uChar, r: c, rawBreak: !enc && (c == '\n' || c == '\r'), enc: enc, line: w.line, col: w.col})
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

// hidesLine reports whether u is a character after which TeX skips the rest
// of the source line: an encoded end of line (`^^M`), or `^^A`, encoded or
// not, which the doc package makes a comment character.
func hidesLine(u docUnit) bool { return (isChar(u, '\r') && u.enc) || isChar(u, '\x01') }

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
	suggestHidden   = "Remove the `^^M` or `^^A`; use a real line break to end a line."
	suggestPipe     = "Remove the `|`: a filename starting with `|` runs a shell command."
	suggestOpenout  = "Remove it: an injectable preamble must not write files."
	suggestEmbed    = "Remove it: an injectable preamble must not embed or read files outside the project into the PDF."
	suggestImage    = "Use \\includegraphics with a project asset, or give a literal relative path such as `{assets/logo.pdf}`: ASCII letters, digits and ./-_+ only, no leading `/`, no segment starting with `.`."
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
		(strings.HasPrefix(name, "tex_") && strings.HasSuffix(name, ":D")) ||
		strings.HasPrefix(name, "pdf_object_write") || strings.HasPrefix(name, "pdffile_embed_file") ||
		isExpl3FileRead(name)
}

// expl3FileReads are the expl3 functions that read a file's bytes or
// metadata (Lua io under LuaTeX, so openin_any does not apply), as
// prefixes of their names without leading `_`.
var expl3FileReads = []string{
	"file_get_hex_dump", "file_hex_dump", "file_get_mdfive_hash", "file_mdfive_hash",
	"file_get_size", "file_size", "file_get_timestamp", "file_timestamp", "file_compare_timestamp",
}

func isExpl3FileRead(name string) bool {
	for _, p := range expl3FileReads {
		if strings.HasPrefix(name, p+":") || strings.HasPrefix(name, p+"_") {
			return true
		}
	}
	return false
}

// guardedNames are names that \csname must not build: they are checked
// only when written literally.
var guardedNames = map[string]bool{
	"begin": true, "end": true, "input": true, "include": true, "InputIfFileExists": true,
	"IfFileExists": true, "openin": true, "openout": true, "immediate": true,
	"@@input": true, "@input": true, "@iinput": true, "@input@": true,
	"usepackage": true, "RequirePackage": true, "LoadClass": true,
	"RequirePackageWithOptions": true, "LoadClassWithOptions": true,
	// LW-159: PDF file embedding.
	"pdfobj": true, "pdfextension": true, "pdfximage": true, "saveimageresource": true,
	"XeTeXpicfile": true, "XeTeXpdffile": true, "special": true,
}

func isGuardedName(name string) bool {
	_, forbidden := forbiddenCommands[`\`+name]
	_, reads := fileReadCommands[`\`+name]
	return forbidden || reads || guardedNames[name] || isWriteName(name) || isLuaName(name) ||
		isExpl3Forbidden(name) || groupOf(`\`+name) != groupNone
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
	f := docFinding{line: u.line, col: u.col, message: message, suggestion: suggestion, warning: a.warning}
	if a.seen[f] || (a.warning && a.errorAt[[2]int{u.line, u.col}]) {
		return
	}
	a.seen[f] = true
	a.found = append(a.found, f)
}

func (a *docAnalysis) check() {
	for i := 0; i < len(a.us); i++ {
		if a.us[i].kind != uCmd || a.aliased[i] {
			continue
		}
		name, next := a.commandName(i)
		if f, ok := forbiddenCommands[name]; ok {
			a.report(a.us[i], f[0], f[1])
		}
		expl, isExpl := a.expl3Name(i)
		names, _ := a.readings(i)
		for _, at := range names {
			if at != name && fileReadCommands[at] == "-" {
				a.reportAt(i, "`"+at+"` reads a file outside the TeX input checks", suggestEmbed)
				break
			}
		}
		if loader, g := dangerousIn(names); g == groupLoader {
			a.report(a.us[i], "`"+loader+"` is an internal LaTeX package loader: it loads packages without the `\\usepackage` checks", suggestPackage)
		}
		explSpec, isExplAlias := explAliasSpec(expl)
		switch spec, ok := aliasCommands[name]; {
		case ok:
			a.checkAlias(i, next, name, spec)
		case isExplAlias:
			a.checkAlias(i, a.explNext(i, expl), `\`+expl, explSpec)
		case isExplInput(expl):
			a.checkExplInput(i, a.explNext(i, expl), expl)
		case strings.Contains(expl, ":"):
			a.checkExplCArgs(i, a.explNext(i, expl), expl)
		case nameWrappers[name]:
			a.checkCArg(i, a.skipSpace(next), name)
		case csArgs[name] != "":
			a.checkCArgs(i, next, name, csArgs[name])
		case name == `\ExpandArgs`:
			if sig, args := a.expandArgs(next); args < len(a.us) {
				a.checkCArgs(i, args, name, sig)
			}
		}
		switch {
		case isLuaName(name):
			a.report(a.us[i], "`"+name+"` runs Lua code", suggestLua)
		case isExpl:
			a.report(a.us[i], "`\\"+expl+"` is an expl3 Lua, shell, TeX-primitive, file-reading or PDF file-embedding command", expl3Suggestion(expl))
		case name == `\write`:
			a.checkWrite(i, next)
		case name == `\openin`:
			a.checkOpen(i, next, name)
		case name == `\openout`:
			a.checkOpenout(i, next)
		case packageCommands[name]:
			a.checkPackage(i, next, name)
		case name == `\pdfobj`:
			a.checkPdfObj(i, next, name)
		case name == `\pdfextension`:
			a.checkPdfExtension(i, next)
		case name == `\pdfximage` || name == `\saveimageresource`:
			a.checkImage(i, next, name)
		case name == `\XeTeXpicfile` || name == `\XeTeXpdffile`:
			a.checkXeTeXImage(i, next, name)
		case name == `\special`:
			a.checkSpecial(i, next)
		case fileReadCommands[name] != "":
			a.checkFileRead(i, next, name)
		case name == `\begin` || name == `\end`:
			a.checkEnv(i, next, name)
		case name == `\csname` || name == `\begincsname`:
			a.checkCsname(i, next)
		case name == `\newcolumntype` || name == `\multicolumn`:
			a.markColumns(i, next, 1)
		default:
			if _, ok := importCommands[name]; ok {
				a.checkImport(i, next, name)
			}
			if bare, ok := fileCommands[name]; ok {
				if end, good := a.fileArg(next, bare); !good {
					a.cover(i, end)
					a.coverContinuation(end)
					a.report(a.us[i], "`"+name+"` must name a literal file", suggestFile)
				} else {
					a.checkEmbedInput(i, next, end, name)
				}
			}
		}
	}
	for i, u := range a.us {
		if hidesLine(u) && !a.covered[i] && !a.hidden[i] {
			a.report(u, "`^^M` or `^^A` can make TeX skip the rest of the line, which hides code from these checks", suggestHidden)
		}
		if isChar(u, '|') && !a.covered[i] && !a.column[i] && a.startsWord(i) {
			a.report(u, "a `|` that starts a filename (as in `\\input|\"cmd\"`) runs a shell command", suggestPipe)
		}
	}
}

// sortFound orders the findings by position.
func (a *docAnalysis) sortFound() {
	slices.SortStableFunc(a.found, func(x, y docFinding) int {
		return cmp.Or(cmp.Compare(x.line, y.line), cmp.Compare(x.col, y.col), cmp.Compare(x.message, y.message))
	})
}

// checkImport checks both arguments of one of importCommands like the one of `\input`. Without a
// brace group after it the name is not a use of the command, as in `\newcommand{\import}`.
func (a *docAnalysis) checkImport(i, next int, name string) {
	at := a.importStart(next)
	if at >= len(a.us) || a.us[at].kind != uBegin {
		return
	}
	file, ok := a.importFolder(at)
	end := file
	if ok {
		end, ok = a.fileArg(file, false)
	}
	if !ok {
		a.cover(i, end)
		a.coverContinuation(end)
		a.report(a.us[i], "`"+name+"` must name a literal folder and file", suggestFile)
		return
	}
	a.checkEmbedInput(i, file, end, name)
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
	case strings.HasPrefix(name, "pdf_object_write"), strings.HasPrefix(name, "pdffile_embed_file"), isExpl3FileRead(name):
		return suggestEmbed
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

// continuationLimit bounds the lines coverContinuation follows.
const continuationLimit = 32

// coverContinuation marks covered the lines on which a rejected argument
// goes on after a `%` at unit j, as in `\openout1%` then `5=|x`. A line that
// holds only a stream number, `=` or nothing before its own `%` goes on too.
func (a *docAnalysis) coverContinuation(j int) {
	for k := 0; k < continuationLimit && j < len(a.us) && isChar(a.us[j], '%'); k++ {
		j = a.nextLine[j]
		a.cover(j, j)
		for end := j + coverLimit; j < min(end, len(a.us)); j++ {
			if u := a.us[j]; !isSpaceUnit(u) && !isChar(u, '=') && (u.kind != uChar || u.r < '0' || u.r > '9') {
				break
			}
		}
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
	a.coverContinuation(j)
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
	a.coverContinuation(j)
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
			j, good = a.packageNames(j + 1)
		}
	}
	if good {
		a.checkEmbedPackages(i, next, j, name)
		return
	}
	a.cover(i, j+1)
	a.coverToGroupEnd(j + 1)
	a.report(a.us[i], "`"+name+"` must name literal packages with literal options", suggestPackage)
}

// packageNames reads the name list from unit i (just after `{`) up to its
// `}`, accepting literal characters and `%` comments. The text of a comment
// is still checked, as in optionArg. It returns the index of the `}`, or of
// the first offending unit, and whether the list is literal and names a
// package outside its comments.
func (a *docAnalysis) packageNames(i int) (int, bool) {
	comment, named := false, false
	for ; i < len(a.us); i++ {
		u := a.us[i]
		if u.rawBreak {
			comment = false
		}
		switch {
		case u.kind == uEnd:
			return i, named && !comment
		case isChar(u, '%'):
			comment = true
		case comment && u.kind == uChar && strings.ContainsRune("!:;'()", u.r):
		case u.kind != uChar || !isPackageChar(u.r):
			return i, false
		case !comment && isASCIIAlnum(u.r):
			named = true
		}
	}
	return i, false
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
	case cmd == `\begin`:
		if args, ok := columnEnvs[name]; ok {
			a.markColumns(i, k+1, args)
		}
	}
}

// columnEnvs are the environments with a column specification, and the
// number of braced arguments before it.
var columnEnvs = map[string]int{
	"tabular": 0, "array": 0, "longtable": 0, "supertabular": 0,
	"tabular*": 1, "tabularx": 1, "tabulary": 1, "xltabular": 1,
}

// markColumns finds the column specification that follows args braced
// arguments and any `[...]` from unit i, for the command at unit cmd, and
// marks its rules in column. It marks nothing unless this is plainly a
// specification: no comment that could hide the command or a brace from
// TeX, and no `"`. Only a `|` directly in the specification, or in the
// group of a `*{n}{...}`, is a rule, and only before any command there,
// which could take it as an argument; `@{...}`, `>{...}` and other groups
// hold ordinary TeX.
func (a *docAnalysis) markColumns(cmd, i, args int) {
	for ; ; args-- {
		if i = a.skipSpace(i); i < len(a.us) && isChar(a.us[i], '[') {
			end := i + 1
			for end < len(a.us) && end-i < coverLimit && a.us[end].kind == uChar && a.us[end].r != ']' {
				end++
			}
			if end >= len(a.us) || !isChar(a.us[end], ']') {
				return
			}
			i = a.skipSpace(end + 1)
		}
		if args == 0 {
			break
		}
		next, ok := a.skipGroup(i)
		if !ok {
			return
		}
		i = next
	}
	end, ok := a.skipGroup(i)
	if !ok {
		return
	}
	if a.hidden[cmd] || slices.ContainsFunc(a.us[cmd:end], func(u docUnit) bool { return isChar(u, '%') }) ||
		slices.ContainsFunc(a.us[i:end], func(u docUnit) bool { return isChar(u, '"') }) {
		return
	}
	for j := i + 1; j < end-1; j++ {
		switch u := a.us[j]; {
		case u.kind == uCmd:
			return
		case u.kind == uBegin:
			next, _ := a.skipGroup(j)
			j = next - 1
		case isChar(u, '|'):
			a.column[j] = true
		case isChar(u, '*'):
			if next, ok := a.skipGroup(a.skipSpace(j + 1)); ok {
				if g := a.skipSpace(next); g < end && a.us[g].kind == uBegin {
					j = g // read the group's units here; its `}` is skipped
				}
			}
		}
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
	// linear; longer names are left to the \csname warning.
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
// another `|`, or a delimiter command such as `\left`. For a `|` outside
// comments, the unit before it is looked for with comments read as text and
// with comments skipped, as TeX does; either reading is enough.
func (a *docAnalysis) startsWord(i int) bool {
	return a.startsWordAfter(i, false) || (!a.hidden[i] && a.startsWordAfter(i, true))
}

func (a *docAnalysis) startsWordAfter(i int, skipComments bool) bool {
	p := i - 1
	for p >= 0 && (isSpaceUnit(a.us[p]) || isChar(a.us[p], '"') || (skipComments && (a.hidden[p] || isChar(a.us[p], '%')))) {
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

// LW-159: PDF file embedding. `openin_any=p` does not stop an engine from
// copying a readable file into the PDF (D-21: anything not plainly safe is
// an error), so the embedding forms below are errors before the TeX run.

// fileReadCommands read a file's bytes or metadata into tokens. The value
// is the keyword-free form that stays allowed (`\pdfmdfivesum{text}`
// hashes text, not a file), or "-" when every use is an error.
var fileReadCommands = map[string]string{
	`\pdffiledump`: "-", `\pdffilesize`: "-", `\pdffilemoddate`: "-",
	`\filedump`: "-", `\filesize`: "-", `\filemoddate`: "-",
	`\pdfmdfivesum`: "{", `\mdfivesum`: "{",
	// pdftexcmds wrappers (Lua io under LuaTeX, so openin_any does not
	// apply); LexRaw splits them at `@`, atName joins them back.
	`\pdf@filedump`: "-", `\pdf@filesize`: "-", `\pdf@filemoddate`: "-", `\pdf@filemdfivesum`: "-",
}

// embedPackages embed or attach files to the PDF.
var embedPackages = map[string]bool{
	"embedfile": true, "embedall": true, "attachfile": true, "attachfile2": true, "navigator": true,
	"pdfbase": true, "media9": true, "movie15": true,
}

// embedPackageName returns the package a file name loads, for
// embedPackages: its base name, without spaces, in lower case and
// without a `.sty` extension.
func embedPackageName(name string) string {
	name = strings.ToLower(name)
	if k := strings.LastIndexByte(name, '/'); k >= 0 {
		name = name[k+1:]
	}
	return strings.TrimSuffix(name, ".sty")
}

// embedSpecialOps are the xdvipdfmx `pdf:` operations that read a file
// (fstream; image and its aliases img and epdf) or write raw PDF objects
// (obj, object).
var embedSpecialOps = map[string]bool{"fstream": true, "image": true, "img": true, "epdf": true, "obj": true, "object": true}

// groupLimit bounds the units skipped for a braced keyword argument, such
// as `attr {...}`; a longer group is an error, which keeps the scan linear.
const groupLimit = 4096

// skipGroup returns the index after the balanced group whose `{` is unit
// i, and whether it closed within groupLimit.
func (a *docAnalysis) skipGroup(i int) (int, bool) {
	if i < len(a.match) && a.us[i].kind == uBegin {
		if m := a.match[i]; m >= 0 && m-i < groupLimit {
			return m + 1, true
		}
	}
	return i, false
}

// keyword reads a TeX keyword (ASCII letters, matched case-insensitively
// as scan_keyword does) at unit i after spaces, and returns it in lower
// case with the index after it; "" when no letter is there.
func (a *docAnalysis) keyword(i int) (string, int) {
	i = a.skipSpace(i)
	var b strings.Builder
	for ; i < len(a.us) && a.us[i].kind == uChar && isASCIILetter(a.us[i].r) && b.Len() < 32; i++ {
		b.WriteRune(a.us[i].r)
	}
	return strings.ToLower(b.String()), i
}

// digits skips a literal decimal number at unit i after spaces.
func (a *docAnalysis) digits(i int) (int, bool) {
	i = a.skipSpace(i)
	j := i
	for j < len(a.us) && a.us[j].kind == uChar && '0' <= a.us[j].r && a.us[j].r <= '9' {
		j++
	}
	return j, j > i
}

// checkPdfObj accepts `\pdfobj` (and `\pdfextension obj`) followed by
// literal keywords other than `file` and then `{`: reserveobjnum,
// useobjnum <n>, stream and attr {...}. `file` embeds a file, and any
// other spelling (a control sequence, an unknown word) may expand to it.
func (a *docAnalysis) checkPdfObj(i, next int, name string) {
	j := next
	for {
		k := a.skipSpace(j)
		if k < len(a.us) && a.us[k].kind == uBegin {
			return
		}
		word, after := a.keyword(k)
		ok := true
		switch word {
		case "reserveobjnum":
			return
		case "useobjnum":
			after, ok = a.digits(after)
		case "stream":
		case "attr":
			if g := a.skipSpace(after); g < len(a.us) && a.us[g].kind == uBegin {
				after, ok = a.skipGroup(g)
			} else {
				ok = false
			}
		case "file":
			a.cover(i, after)
			a.reportAt(i, "`"+name+" file` embeds a file in the PDF (`openin_any` does not apply)", suggestEmbed)
			return
		default:
			ok = false
		}
		if !ok {
			a.cover(i, after+1)
			a.reportAt(i, "`"+name+"` must be followed by literal keywords and `{`: a non-literal keyword can expand to `file`, which embeds a file in the PDF", suggestEmbed)
			return
		}
		j = after
	}
}

// checkPdfExtension reads the LuaTeX `\pdfextension` keyword: obj and
// ximage are checked like `\pdfobj` and `\pdfximage`; a keyword that is
// not literal is an error.
func (a *docAnalysis) checkPdfExtension(i, next int) {
	word, after := a.keyword(next)
	switch word {
	case "":
		a.cover(i, after+1)
		a.reportAt(i, "`\\pdfextension` must be followed by a literal keyword: one built by expansion can be `obj file`, which embeds a file in the PDF", suggestEmbed)
	case "obj":
		a.checkPdfObj(i, after, `\pdfextension obj`)
	case "ximage":
		a.checkImage(i, after, `\pdfextension ximage`)
	default:
		if !pdfExtensionSafe[word] {
			a.cover(i, after+1)
			a.reportAt(i, "`\\pdfextension "+word+"` is not a known safe keyword: LuaTeX matches keywords by prefix (`objfile` reads as `obj file`, which embeds a file in the PDF)", suggestEmbed)
		}
	}
}

// pdfExtensionSafe are the LuaTeX `\pdfextension` keywords that neither
// read a file nor start an object (D-21 allowlist). The word must match
// exactly: LuaTeX's scan_keyword matches a prefix and reads the rest of
// the letters as the next keyword, so `objfile` is `obj file`. mapfile
// and mapline are left out: they name font files by path.
var pdfExtensionSafe = map[string]bool{
	"literal": true, "dest": true, "annot": true, "save": true, "restore": true, "setmatrix": true,
	"refobj": true, "refximage": true, "colorstack": true, "startlink": true, "endlink": true,
	"startthread": true, "endthread": true, "thread": true, "outline": true, "glyphtounicode": true,
	"catalog": true, "info": true, "names": true, "trailer": true, "trailerid": true, "linkstate": true,
}

// checkImage accepts `\pdfximage` (and `\saveimageresource`,
// `\pdfextension ximage`) whose keywords are literal and whose filename
// is a literal project-relative path (see relativeName).
func (a *docAnalysis) checkImage(i, next int, name string) {
	j := next
	for {
		k := a.skipSpace(j)
		if k < len(a.us) && a.us[k].kind == uBegin {
			end, ok := a.relativeName(k)
			if !ok {
				a.cover(i, end+1)
				a.reportAt(i, "`"+name+"` must name a literal file inside the project: an absolute, parent (`..`) or hidden path embeds a file from outside it", suggestImage)
			}
			return
		}
		word, after := a.keyword(k)
		ok := true
		switch word {
		case "width", "height", "depth":
			after, ok = a.dimension(after)
		case "attr", "named":
			if g := a.skipSpace(after); g < len(a.us) && a.us[g].kind == uBegin {
				after, ok = a.skipGroup(g)
			} else {
				ok = false
			}
		case "page", "colorspace", "pagebox":
			after, ok = a.digits(after)
		case "mediabox", "cropbox", "bleedbox", "trimbox", "artbox", "immediate":
		default:
			ok = false
		}
		if !ok {
			a.cover(i, after+1)
			a.reportAt(i, "`"+name+"` must use literal keywords and a literal filename: a non-literal one can name a file outside the project", suggestImage)
			return
		}
		j = after
	}
}

// dimension skips a literal dimension such as `-1.5 cm` or `2truept`.
func (a *docAnalysis) dimension(i int) (int, bool) {
	i = a.skipSpace(i)
	j := i
	for j < len(a.us) && a.us[j].kind == uChar && strings.ContainsRune("0123456789.,+-", a.us[j].r) {
		j++
	}
	if j == i {
		return j, false
	}
	unit, after := a.keyword(j)
	if unit == "true" { // `2 true cm`
		unit, after = a.keyword(after)
	}
	unit = strings.TrimPrefix(unit, "true") // `2truecm`
	return after, len(unit) == 2
}

// relativeName checks the filename group whose `{` is unit i: ASCII
// letters, digits and ./-_+ written plainly (not in `^^` notation), no
// space, no leading `/` and no path segment that starts with `.` (which
// rules out `..` and hidden files). Drive letters, UNC paths and
// backslashes are excluded by the character set. It returns the index
// after `}`, or of the first offending unit, and whether the name passes.
func (a *docAnalysis) relativeName(i int) (int, bool) {
	segStart := true
	chars := 0
	for j := i + 1; j < len(a.us); j++ {
		u := a.us[j]
		switch {
		case u.kind == uEnd:
			return j + 1, chars > 0 && !segStart
		case u.kind != uChar || u.enc || !isFileChar(u.r):
			return j, false
		case u.r == '/':
			if segStart {
				return j, false // a leading `/` or an empty segment
			}
			segStart = true
		case segStart && u.r == '.':
			return j, false
		default:
			segStart = false
			chars++
		}
	}
	return len(a.us), false
}

// checkXeTeXImage accepts `\XeTeXpicfile` and `\XeTeXpdffile` whose
// filename, braced, quoted or bare, is a literal project-relative path.
func (a *docAnalysis) checkXeTeXImage(i, next int, name string) {
	n := len(a.us)
	k := a.skipSpace(next)
	end, ok := k, false
	switch {
	case k < n && a.us[k].kind == uBegin:
		end, ok = a.relativeName(k)
	case k < n && isChar(a.us[k], '"'):
		end, ok = a.relativeRun(k+1, func(u docUnit) bool { return isChar(u, '"') })
	default:
		end, ok = a.relativeRun(k, func(u docUnit) bool { return isSpaceUnit(u) })
	}
	if !ok {
		a.cover(i, end+1)
		a.reportAt(i, "`"+name+"` must name a literal file inside the project: an absolute, parent (`..`) or hidden path embeds a file from outside it", suggestImage)
	}
}

// relativeRun checks an unbraced filename from unit i up to a unit that
// stop accepts (or the end of the source), with the rules of relativeName.
func (a *docAnalysis) relativeRun(i int, stop func(docUnit) bool) (int, bool) {
	segStart := true
	chars := 0
	j := i
	for ; j < len(a.us) && !stop(a.us[j]); j++ {
		u := a.us[j]
		switch {
		case u.kind != uChar || u.enc || !isFileChar(u.r):
			return j, false
		case u.r == '/':
			if segStart {
				return j, false
			}
			segStart = true
		case segStart && u.r == '.':
			return j, false
		default:
			segStart = false
			chars++
		}
	}
	return j + 1, chars > 0 && !segStart
}

// checkFileRead reports the primitives that read a file into tokens.
// `\pdfmdfivesum{text}` hashes text and stays allowed; any other form,
// such as `\pdfmdfivesum file {...}` or a keyword built by expansion, is
// an error.
func (a *docAnalysis) checkFileRead(i, next int, name string) {
	if fileReadCommands[name] == "{" {
		if k := a.skipSpace(next); k < len(a.us) && a.us[k].kind == uBegin {
			return
		}
	}
	a.reportAt(i, "`"+name+"` reads a file outside the TeX input checks", suggestEmbed)
}

// specialHeadLimit bounds the non-space characters read from a `\special`
// argument.
const specialHeadLimit = 64

// checkSpecial reads the literal head of `\special{...}`: up to its first
// control sequence, brace, `%` or specialHeadLimit characters, and reports
// the driver commands that embed files: `pdf:` fstream, image, img, epdf,
// obj and object (any space after `pdf:`, as xdvipdfmx skips it),
// `psfile=` and `ps: plotfile`, matched case-insensitively. A head that
// ends before its key (`\special{\x}`) or its `pdf:`/`ps:` operation is
// not literal, and is an error too: it can expand to one of them.
func (a *docAnalysis) checkSpecial(i, next int) {
	n := len(a.us)
	k := a.skipSpace(next)
	if k >= n || a.us[k].kind != uBegin {
		a.cover(i, k+1)
		a.report(a.us[i], "`\\special` must be followed by `{`", suggestEmbed)
		return
	}
	var b strings.Builder
	literal := true
	j := k + 1
	// White space does not count toward the limit, so padding cannot push
	// the key or the operation out of the head.
	for chars := 0; j < n && chars < specialHeadLimit; j++ {
		u := a.us[j]
		if u.kind == uEnd {
			break
		}
		// A macro parameter (`\def\x#1{\special{#1}}`) is filled in later.
		if u.kind != uChar || u.r == '%' || u.r == '#' {
			literal = false
			break
		}
		if !isSpaceUnit(u) {
			chars++
		}
		b.WriteRune(u.r)
	}
	head := strings.ToLower(strings.TrimLeft(b.String(), " \t\r\n\f"))
	if msg := specialVerdict(head, literal); msg != "" {
		a.cover(i, j+1)
		a.report(a.us[i], msg, suggestEmbed)
	}
}

// specialVerdict returns the error for a `\special` head (lower case, no
// leading space), or "" when it is allowed. literal is false when the
// head was cut by a control sequence, a brace or `%`.
func specialVerdict(head string, literal bool) string {
	cut := strings.IndexAny(head, ":=")
	if cut < 0 {
		if !literal {
			return "`\\special` must start with a literal driver keyword: one built by expansion can embed a file in the PDF"
		}
		return ""
	}
	key := strings.TrimRight(head[:cut], " \t\r\n\f")
	rest := strings.TrimLeft(head[cut+1:], " \t\r\n\f")
	if isSpecialKey(key) && !specialKeys[key] {
		return "`\\special{" + key + head[cut:cut+1] + "...}` uses a driver key outside the allowlist of keys that read no file (xdvipdfmx embeds the file of `html:<img src=...>`)"
	}
	switch {
	case head[cut] == '=' && key == "psfile":
		return "`\\special{psfile=...}` embeds a file in the PDF (`openin_any` does not apply)"
	case head[cut] == ':' && key == "pdf":
		op := leadingLetters(rest)
		if embedSpecialOps[op] {
			return "`\\special{pdf:" + op + "}` embeds a file or raw object in the PDF (`openin_any` does not apply)"
		}
		if op == "" && !literal {
			return "`\\special{pdf:...}` must name a literal operation: one built by expansion can embed a file in the PDF"
		}
	case head[cut] == ':' && key == "ps":
		rest = strings.TrimLeft(strings.TrimPrefix(rest, ":"), " \t\r\n\f")
		if strings.HasPrefix(rest, "plotfile") {
			return "`\\special{ps: plotfile ...}` embeds a file in the PDF (`openin_any` does not apply)"
		}
		if rest == "" && !literal {
			return "`\\special{ps:...}` must name a literal operation: one built by expansion can embed a file in the PDF"
		}
	}
	return ""
}

// specialKeys are the driver keys a `\special` may start with, before a
// `:` or `=` (D-21 allowlist): xdvipdfmx `pdf:` (whose file operations
// are checked above), `x:` and `dvipdfmx:`, dvips `ps:`/`pst:`/`header=`,
// and `papersize=`, `color`, `background`, `landscape`, `em:` and `src:`,
// none of which reads a user file. `html:` is left out on purpose:
// xdvipdfmx embeds the file named by `<img src=...>`.
var specialKeys = map[string]bool{
	"pdf": true, "x": true, "dvipdfmx": true, "ps": true, "pst": true, "header": true,
	"papersize": true, "color": true, "background": true, "landscape": true, "em": true, "src": true,
	"psfile": true, // reported by specialVerdict itself
}

// isSpecialKey reports whether key is a single word that a driver would
// read as a command name (ASCII letters and digits). Raw PostScript such
// as `" 1 0 0 setrgbcolor a=b` is not a key and is left alone.
func isSpecialKey(key string) bool {
	if key == "" {
		return false
	}
	for _, r := range key {
		if !isASCIIAlnum(r) {
			return false
		}
	}
	return true
}

func leadingLetters(s string) string {
	end := 0
	for end < len(s) && isASCIILetter(rune(s[end])) {
		end++
	}
	return s[:end]
}

// checkEmbedPackages reports the packages that embed or attach files in a
// literal name list whose `}` is unit end. LaTeX drops the spaces of a
// name, and a case-insensitive file system loads `EmbedFile.sty` as
// embedfile, so names are compared without spaces and in lower case. A `%`
// comment joins its lines (`embed%` then `file`), so names are read both
// without the comments and with their text.
func (a *docAnalysis) checkEmbedPackages(i, next, end int, cmd string) {
	start := end - 1
	for start >= next && a.us[start].kind != uBegin {
		start--
	}
	var names, all strings.Builder
	comment := false
	for k := start + 1; k < end; k++ {
		u := a.us[k]
		if u.rawBreak {
			comment = false
		}
		switch {
		case isSpaceUnit(u):
		case isChar(u, '%'):
			comment = true
		default:
			all.WriteRune(u.r)
			if !comment {
				names.WriteRune(u.r)
			}
		}
	}
	for _, pkg := range strings.Split(names.String()+","+all.String(), ",") {
		if pkg = embedPackageName(pkg); embedPackages[pkg] {
			a.report(a.us[i], "`"+cmd+"` loads `"+pkg+"`, which embeds files in the PDF", suggestEmbed)
		}
	}
}

// checkEmbedInput reports a literal filename given to an input command
// (`\input{embedfile.sty}`) that loads one of embedPackages: input
// commands load a package as well as `\usepackage` does. The units from
// next to end hold the filename, braced or bare.
func (a *docAnalysis) checkEmbedInput(i, next, end int, cmd string) {
	var b strings.Builder
	for k := next; k < end && k < len(a.us); k++ {
		if u := a.us[k]; u.kind == uChar && !isSpaceUnit(u) {
			b.WriteRune(u.r)
		}
	}
	if pkg := embedPackageName(b.String()); embedPackages[pkg] {
		a.report(a.us[i], "`"+cmd+"` loads `"+pkg+"`, which embeds files in the PDF", suggestEmbed)
	}
}

// Dangerous names (LW-159, review 3 of PR #67). One set, in three groups,
// is checked at every position where a control-sequence name can appear:
// the command itself, a literal `\csname...\endcsname` (and an expl3 `c`
// argument), each argument of an alias command (`\let`, `\cs_set_eq:Nc`,
// `\NewCommandCopy`, ...) in its N or braced form, and the body of a
// definition (`\def`, `\newcommand`, `\cs_set:Npn`, ...). Names are
// normalised once: `^^` is decoded by docUnits, and readings joins the
// `@`, `_` and `:` that LexRaw splits off (`\pdf@filedump`,
// `\cs_set_eq:NN`).

// nameGroup classifies a dangerous control-sequence name.
type nameGroup uint8

const (
	groupNone   nameGroup = iota
	groupEmbed            // embeds or reads files in the PDF
	groupLoader           // an internal LaTeX package loader
	groupAlias            // copies or defines control sequences
)

// embedNames are the primitives that embed or read files in the PDF; the
// file-read primitives (fileReadCommands) and the expl3 embedding and
// file-read functions belong to the same group.
var embedNames = map[string]bool{
	`\pdfobj`: true, `\pdfextension`: true, `\pdfximage`: true, `\saveimageresource`: true,
	`\XeTeXpicfile`: true, `\XeTeXpdffile`: true, `\special`: true,
}

// expl3EmbedPrefixes are expl3 functions, by name prefix without leading
// `_`, that embed a file in the PDF.
var expl3EmbedPrefixes = []string{"pdf_object_write", "pdffile_embed_file"}

// aliasSpec describes an alias command: how many arguments after it may
// name a control sequence, and whether a definition body follows them.
type aliasSpec struct {
	args int
	def  bool
	// specs is the number of groups between the parameter text and the
	// body: 1 for the argument specification of `\NewDocumentCommand`.
	specs int
}

// aliasCommands copy or define control sequences: the target and source
// of `\let` (an optional `=` between them is skipped), the two tokens
// after the target of `\futurelet`, and the target of the definition
// commands, whose body (after the parameter text) is checked too.
var aliasCommands = map[string]aliasSpec{
	`\let`: {2, false, 0}, `\futurelet`: {3, false, 0}, `\LetLtxMacro`: {2, false, 0},
	`\NewCommandCopy`: {2, false, 0}, `\RenewCommandCopy`: {2, false, 0}, `\DeclareCommandCopy`: {2, false, 0},
	`\def`: {1, true, 0}, `\edef`: {1, true, 0}, `\gdef`: {1, true, 0}, `\xdef`: {1, true, 0},
	`\newcommand`: {1, true, 0}, `\renewcommand`: {1, true, 0}, `\providecommand`: {1, true, 0},
	`\DeclareRobustCommand`: {1, true, 0},
	// etoolbox definers, like \newcommand.
	`\newrobustcmd`: {1, true, 0}, `\renewrobustcmd`: {1, true, 0}, `\providerobustcmd`: {1, true, 0},
	// Kernel document-command definers: the body follows the argument
	// specification group (`\NewDocumentCommand\x{m}{body}`).
	`\NewDocumentCommand`: {1, true, 1}, `\RenewDocumentCommand`: {1, true, 1},
	`\ProvideDocumentCommand`: {1, true, 1}, `\DeclareDocumentCommand`: {1, true, 1},
	`\NewExpandableDocumentCommand`: {1, true, 1}, `\RenewExpandableDocumentCommand`: {1, true, 1},
	`\ProvideExpandableDocumentCommand`: {1, true, 1}, `\DeclareExpandableDocumentCommand`: {1, true, 1},
}

// nameWrappers build a control sequence from the name in their braced
// argument, as an expl3 `c` argument does (`\UseName{pdfobj}`).
var nameWrappers = map[string]bool{`\UseName`: true, `\@nameuse`: true, `\csuse`: true}

// csArgs are the etoolbox commands that copy or define a control sequence
// given by name, with the types of their arguments as in an expl3 signature
// (`c`: a name in braces).
var csArgs = map[string]string{
	`\letcs`: "Nc", `\csletcs`: "cc", `\cslet`: "cN",
	`\csdef`: "c", `\csgdef`: "c", `\csedef`: "c", `\csxdef`: "c",
}

// expandArgs reads the `{types}` of the kernel's `\ExpandArgs`, which start
// at unit i, and the command after them. It returns the types and the index
// of the first argument they describe, or len(us) when the types are not
// literal letters.
func (a *docAnalysis) expandArgs(i int) (string, int) {
	i = a.skipSpace(i)
	end, ok := a.skipGroup(i)
	if !ok || end-i > maxNameLen {
		return "", len(a.us)
	}
	var sig strings.Builder
	for _, u := range a.us[i+1 : end-1] {
		if u.kind != uChar || !isASCIILetter(u.r) {
			return "", len(a.us)
		}
		sig.WriteRune(u.r)
	}
	if end = a.skipSpace(end); end >= len(a.us) {
		return "", len(a.us)
	}
	_, args, _ := a.readArg(end)
	return sig.String(), args
}

// explAliasSpec returns the aliasSpec of an expl3 copy function
// (`\cs_set_eq:NN`, `\cs_new_eq:Nc`, ...) or definition function
// (`\cs_set:Npn`, `\cs_gset_protected:cpx`, ...).
func explAliasSpec(expl string) (aliasSpec, bool) {
	name := strings.TrimLeft(expl, "_")
	for _, p := range []string{"cs_new_eq:", "cs_set_eq:", "cs_gset_eq:"} {
		if strings.HasPrefix(name, p) {
			return aliasSpec{2, false, 0}, true
		}
	}
	base, sig, ok := strings.Cut(name, ":")
	if !ok || len(sig) < 2 || sig[1] != 'p' || (sig[0] != 'N' && sig[0] != 'c') {
		return aliasSpec{}, false
	}
	base = strings.TrimSuffix(strings.TrimSuffix(base, "_nopar"), "_protected")
	if base == "cs_new" || base == "cs_set" || base == "cs_gset" {
		return aliasSpec{1, true, 0}, true
	}
	return aliasSpec{}, false
}

// isLoaderName reports whether name is one of LaTeX's internal package
// loaders, which `\usepackage` calls after its own checks:
// `\@onefilewithoptions`, its kernel implementation
// `\load@onefilewithoptions`, `\@fileswithoptions`, `\@fileswith@ptions`,
// `\@fileswith@pti@ns`, `\@@fileswith@pti@ns`, `\@loadwithoptions` and
// the other `@` names of that family.
func isLoaderName(name string) bool {
	return strings.Contains(name, "@") && (strings.Contains(name, "withoptions") ||
		strings.Contains(name, "with@ptions") || strings.Contains(name, "with@pti@ns"))
}

// groupOf classifies name, a control-sequence name with its backslash.
func groupOf(name string) nameGroup {
	bare := strings.TrimPrefix(name, `\`)
	_, reads := fileReadCommands[name]
	switch {
	case embedNames[name] || reads || isExpl3FileRead(strings.TrimLeft(bare, "_")) || hasAnyPrefix(strings.TrimLeft(bare, "_"), expl3EmbedPrefixes):
		return groupEmbed
	case isLoaderName(name):
		return groupLoader
	}
	if _, ok := aliasCommands[name]; ok || name == `\global` {
		return groupAlias
	}
	if _, ok := explAliasSpec(bare); ok {
		return groupAlias
	}
	return groupNone
}

func hasAnyPrefix(s string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

// dangerousIn returns the first of names that is dangerous, and its group.
func dangerousIn(names []string) (string, nameGroup) {
	for _, n := range names {
		if g := groupOf(n); g != groupNone {
			return n, g
		}
	}
	return "", groupNone
}

// readings returns the names the control sequence at unit j can have, and
// the index after the longest: as lexed, joined with the letters and `@`
// after it (as under `\makeatletter`), and joined with the expl3 letters
// after it (as under `\ExplSyntaxOn`). A `\csname...\endcsname` has no
// reading of its own (checkCsname checks the name it builds).
func (a *docAnalysis) readings(j int) ([]string, int) {
	u := a.us[j]
	if u.cmd == `\csname` || u.cmd == `\begincsname` {
		for k := j + 1; k < len(a.us) && k-j < csnameLimit; k++ {
			if a.us[k].kind == uCmd && a.us[k].cmd == `\endcsname` {
				return nil, k + 1
			}
		}
		return nil, j + 1
	}
	name, next := a.commandName(j)
	at, atEnd := a.letterRun(j, func(r rune) bool { return isASCIILetter(r) || r == '@' })
	ex, exEnd := a.letterRun(j, isExpl3Letter)
	return []string{name, at, ex}, max(next, atEnd, exEnd)
}

// argCand is one control sequence of an argument, with its readings.
type argCand struct {
	at    int
	names []string
}

// readArg reads one argument at unit j (after spaces): a control sequence,
// a `\csname...\endcsname`, a braced group or one character. It returns
// the control sequences it holds, with their readings (a group adds the
// name its literal text spells, as in an expl3 `c` argument, at -1), the
// index after it, and false when an `}` ends the enclosing group first.
func (a *docAnalysis) readArg(j int) ([]argCand, int, bool) {
	switch u := a.us[j]; u.kind {
	case uCmd:
		names, next := a.readings(j)
		return []argCand{{j, names}}, next, true
	case uBegin:
		end, ok := a.skipGroup(j)
		if !ok {
			return nil, j + 1, false
		}
		var cands []argCand
		var b strings.Builder
		for k := j + 1; k < end-1; k++ {
			switch v := a.us[k]; {
			case v.kind == uCmd:
				names, _ := a.readings(k)
				cands = append(cands, argCand{k, names})
			case v.kind == uChar && !isSpaceUnit(v):
				b.WriteRune(v.r)
			}
		}
		if b.Len() > 0 {
			cands = append(cands, argCand{-1, []string{`\` + b.String()}})
		}
		return cands, end, true
	case uEnd:
		return nil, j, false
	}
	if isChar(a.us[j], '#') && j+1 < len(a.us) {
		return nil, j + 2, true // a macro parameter `#1` is one token
	}
	return nil, j + 1, true
}

// isParamArg reports whether the argument at unit j is a macro parameter
// (`#1`), which the call site fills in.
func (a *docAnalysis) isParamArg(j int) bool {
	return j+1 < len(a.us) && isChar(a.us[j], '#') && a.us[j+1].kind == uChar && '1' <= a.us[j+1].r && a.us[j+1].r <= '9'
}

// skipArgSep skips spaces, `=` (`\let\x=\y`) and `*` (`\newcommand*`).
func (a *docAnalysis) skipArgSep(j int) int {
	for j < len(a.us) && (isSpaceUnit(a.us[j]) || isChar(a.us[j], '=') || isChar(a.us[j], '*')) {
		j++
	}
	return j
}

// specOf returns the aliasSpec of the alias command named by one of names.
func specOf(names []string) (aliasSpec, bool) {
	for _, n := range names {
		if s, ok := aliasCommands[n]; ok {
			return s, true
		}
		if s, ok := explAliasSpec(strings.TrimPrefix(n, `\`)); ok {
			return s, true
		}
	}
	return aliasSpec{}, false
}

// checkAlias reads the arguments of the alias command cmd at unit i, from
// unit next, and reports cmd when one of them names a dangerous control
// sequence; for a definition it then checks the body.
func (a *docAnalysis) checkAlias(i, next int, cmd string, spec aliasSpec) {
	j := next
	for range spec.args {
		if j = a.skipArgSep(j); j >= len(a.us) {
			return
		}
		cands, nxt, ok := a.readArg(j)
		for _, c := range cands {
			if name, g := dangerousIn(c.names); g != groupNone {
				a.aliasHit(i, c.at, cmd, name, g)
				return
			}
		}
		if !ok {
			return
		}
		j = nxt
	}
	if spec.def {
		a.checkDefBody(i, j, cmd, spec.specs)
	}
}

// atHint explains a match on a name that LexRaw cut at `@`: under
// `\makeatletter`, `\let@orig` is one name, but PF-DOC-006 reads `@` as
// under `\makeatother`, where it is `\let` then `@orig` (a false
// positive D-20 accepts).
func atHint(name string, names []string) string {
	for _, n := range names {
		if len(n) > len(name) && strings.HasPrefix(n, name+"@") {
			return " (if `" + n + "` is one name under `\\makeatletter`, rename it: this check reads `@` as under `\\makeatother`)"
		}
	}
	return ""
}

// bodyStart returns the index of the `{` that opens a definition body:
// after the parameter text that starts at unit j (at most defParamLimit
// units), and after specs more groups; false when it is not found before
// unit limit.
func (a *docAnalysis) bodyStart(j, limit, specs int) (int, bool) {
	for k := 0; j < limit && a.us[j].kind != uBegin; j, k = j+1, k+1 {
		if k >= defParamLimit || a.us[j].kind == uEnd {
			return j, false
		}
	}
	for range specs {
		if j >= limit {
			return j, false
		}
		end, ok := a.skipGroup(j)
		if !ok {
			return j, false
		}
		if j = a.skipSpace(end); j >= limit || a.us[j].kind != uBegin {
			return j, false
		}
	}
	return j, j < limit
}

func (a *docAnalysis) aliasHit(i, src int, cmd, name string, g nameGroup) {
	hint := ""
	if src >= 0 {
		a.aliased[src] = true
		names, _ := a.readings(src)
		hint = atHint(name, names)
	}
	var msg string
	switch g {
	case groupEmbed:
		msg = "`" + cmd + "` copies or redefines `" + name + "`, which embeds or reads files in the PDF: the checks follow only the literal name"
	case groupLoader:
		msg = "`" + cmd + "` copies or redefines the package loader `" + name + "`: the checks follow only the literal name"
	default:
		msg = "`" + cmd + "` copies or redefines the aliasing command `" + name + "`: the alias checks follow only the literal name"
	}
	a.report(a.us[i], msg+hint, suggestEmbed)
}

// defParamLimit bounds the parameter text read before a definition body.
const defParamLimit = 64

// checkDefBody checks the body of the definition cmd at unit i: the group
// after the parameter text that starts at unit j. A dangerous name in it
// is an error: an embedding command or a package loader always (the
// coordinator ruling on review B5), and an aliasing command when its
// arguments run past the end of the body (`\def\L{\let}`), so that the
// macro is an alias of it; a complete `\let\a\b` inside a body is the
// ordinary pattern, checked like any other `\let`.
func (a *docAnalysis) checkDefBody(i, j int, cmd string, specs int) {
	j, found := a.bodyStart(j, len(a.us), specs)
	if !found {
		return
	}
	end, ok := a.skipGroup(j)
	if !ok {
		return
	}
	for k := j + 1; k < end-1; k++ {
		if a.us[k].kind != uCmd || a.aliased[k] {
			continue
		}
		names, next := a.readings(k)
		name, g := dangerousIn(names)
		var msg string
		switch {
		case g == groupEmbed:
			msg = "`" + cmd + "` defines a macro that uses `" + name + "`, which embeds or reads files in the PDF: the checks follow only the literal use"
		case g == groupLoader:
			msg = "`" + cmd + "` defines a macro that uses the package loader `" + name + "`"
		case g == groupAlias && !a.argsComplete(names, next, end-1):
			msg = "`" + cmd + "` defines a macro that uses the aliasing command `" + name + "` without all its arguments, so the macro is an alias of it"
		default:
			continue
		}
		a.aliased[k] = true
		a.report(a.us[i], msg+atHint(name, names), suggestEmbed)
	}
}

// argsComplete reports whether the aliasing command with the given
// readings, whose arguments start at unit next, gets all of them (and its
// body, for a definition) before unit limit. `\global` needs a command
// after it. A macro parameter as the source of a copy (`\let#1#2`) counts
// as missing: the call site supplies it (`\L\x\pdfobj`), where no check
// sees it as an alias.
func (a *docAnalysis) argsComplete(names []string, next, limit int) bool {
	spec, ok := specOf(names)
	if !ok { // \global
		j := a.skipArgSep(next)
		return j < limit && a.us[j].kind == uCmd
	}
	j := next
	for n := range spec.args {
		if j = a.skipArgSep(j); j >= limit {
			return false
		}
		if n > 0 && !spec.def && a.isParamArg(j) {
			return false
		}
		_, nxt, ok := a.readArg(j)
		if !ok || nxt > limit {
			return false
		}
		j = nxt
	}
	if !spec.def {
		return true
	}
	j, found := a.bodyStart(j, limit, spec.specs)
	if !found {
		return false
	}
	end, ok := a.skipGroup(j)
	return ok && end <= limit
}

// checkExplCArgs reads the arguments of an expl3 function by its
// signature and reports a `c` argument whose literal text names a guarded
// or dangerous control sequence, as a literal `\csname` does
// (`\use:c{pdfobj}`, `\exp_args:Nc\x{file_get_hex_dump:nnnN}`).
func (a *docAnalysis) checkExplCArgs(i, next int, expl string) {
	_, sig, _ := strings.Cut(expl, ":")
	a.checkCArgs(i, next, `\`+expl, sig)
}

// checkCArgs is checkExplCArgs for the command cmd, whose arguments have
// the types sig.
func (a *docAnalysis) checkCArgs(i, next int, cmd, sig string) {
	j := next
	for _, s := range sig {
		if !strings.ContainsRune("NncVvoxefTF", s) {
			return // p, w, D: the rest is not a sequence of arguments
		}
		if j = a.skipSpace(j); j >= len(a.us) {
			return
		}
		if s == 'c' && a.checkCArg(i, j, cmd) {
			return
		}
		_, nxt, ok := a.readArg(j)
		if !ok {
			return
		}
		j = nxt
	}
}

// checkCArg reports cmd at unit i when the braced argument at unit j is a
// literal name of a guarded or dangerous control sequence, as a literal
// `\csname` is (an expl3 `c` argument, `\UseName{...}`, `\@nameuse{...}`).
// A name with a control sequence in it is not literal: buildsCArg warns.
func (a *docAnalysis) checkCArg(i, j int, cmd string) bool {
	if j >= len(a.us) || a.us[j].kind != uBegin {
		return false
	}
	end, ok := a.skipGroup(j)
	if !ok {
		return false
	}
	var b strings.Builder
	for k := j + 1; k < end-1; k++ {
		switch v := a.us[k]; {
		case v.kind == uChar && !isSpaceUnit(v):
			b.WriteRune(v.r)
		case v.kind != uChar:
			return false
		}
	}
	if name := b.String(); isGuardedName(name) {
		a.report(a.us[i], "`"+cmd+"` builds the guarded command `\\"+name+"` from a literal name", suggestEmbed)
		return true
	}
	return false
}

// letterRun returns the control word at unit j joined with the characters
// after it that ok accepts, and the index after them. A control symbol,
// other than `\@`, is returned alone.
func (a *docAnalysis) letterRun(j int, ok func(rune) bool) (string, int) {
	cmd := a.us[j].cmd
	if len(cmd) < 2 || !(isASCIILetter(rune(cmd[1])) || cmd == `\@`) {
		return cmd, j + 1
	}
	var b strings.Builder
	b.WriteString(cmd)
	k := j + 1
	for ; k < len(a.us) && a.us[k].kind == uChar && ok(a.us[k].r) && b.Len() < 64; k++ {
		b.WriteRune(a.us[k].r)
	}
	return b.String(), k
}

// explNext returns the index after the expl3 name expl read at unit i.
func (a *docAnalysis) explNext(i int, expl string) int {
	return i + 1 + utf8.RuneCountInString(expl) - utf8.RuneCountInString(a.us[i].cmd[1:])
}

// isExplInput reports whether expl (an expl3 name) inputs a file:
// `\file_input:n`, `\file_input_raw:n`, `\file_if_exist_input:n(TF)`.
func isExplInput(expl string) bool {
	expl = strings.TrimLeft(expl, "_")
	return strings.HasPrefix(expl, "file_input:") || strings.HasPrefix(expl, "file_input_raw:") ||
		strings.HasPrefix(expl, "file_if_exist_input:")
}

// checkExplInput checks an expl3 input function like `\input`: an `n`
// argument must be a literal braced filename, and must not load one of
// embedPackages; any other argument type is filled by expansion and is
// an error.
func (a *docAnalysis) checkExplInput(i, next int, expl string) {
	cmd := `\` + expl
	if _, sig, _ := strings.Cut(expl, ":"); strings.HasPrefix(sig, "n") {
		if end, good := a.fileArg(next, false); good {
			a.checkEmbedInput(i, next, end, cmd)
			return
		}
	}
	a.report(a.us[i], "`"+cmd+"` must name a literal file in braces", suggestFile)
}
