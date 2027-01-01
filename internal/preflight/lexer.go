package preflight

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

// TokenKind classifies a lexer token.
type TokenKind int

// Token kinds produced by Lex and LexRaw.
const (
	// Command is a control word (`\section`) or control symbol (`\%`, `\\`).
	// Value includes the leading backslash.
	Command TokenKind = iota
	// BeginGroup is an opening brace `{`.
	BeginGroup
	// EndGroup is a closing brace `}`.
	EndGroup
	// Text is any run of other characters, including whitespace and line
	// breaks. Under Lex, a whole `\verb<d>..<d>` and the body of a
	// verbatim environment are each a single Text token; LexRaw has no
	// verbatim.
	Text
	// Comment is a `%` comment up to, but excluding, the line break.
	// LexRaw produces none.
	Comment
)

// String returns the kind name, for test output and debugging.
func (k TokenKind) String() string {
	switch k {
	case Command:
		return "Command"
	case BeginGroup:
		return "BeginGroup"
	case EndGroup:
		return "EndGroup"
	case Text:
		return "Text"
	case Comment:
		return "Comment"
	}
	return "TokenKind(" + strconv.Itoa(int(k)) + ")"
}

// Token is one lexeme of TeX source. Line and Column are 1-based and point
// at the first character of the token in the source. Columns count UTF-16
// code units, as JavaScript strings and the editor do (D-19): a character
// outside the Basic Multilingual Plane, such as an emoji, counts as two and
// an invalid UTF-8 byte counts as one. "\r\n", "\n" and a lone "\r" each
// end a line.
//
// Value is the source text of the token, with one exception: a Command
// written with `^^` notation holds its decoded name (`\^^77rite` has the
// Value `\write`), so rules can match it like any other command.
type Token struct {
	Kind         TokenKind
	Value        string
	Line, Column int
}

// maxEnvNameLen bounds the `\begin{name}` lookahead.
const maxEnvNameLen = 64

// Lex splits src into tokens using LaTeX's default category codes. It runs
// in time linear in len(src) and follows TeX where the preflight rules rely
// on it:
//   - `^^xx` (two lowercase hex digits), `^^^^xxxx`, `^^^^^^xxxxxx` and `^^c`
//     (c below 128) are decoded before a character is classified, so `^^5c`,
//     `^^7b`, `^^7d` and `^^25` act as `\`, `{`, `}` and `%`, and may appear
//     inside a control word. `^^` at the end of a line, also before the spaces
//     that end it, is `M`, and the name ends there. Verbatim material is not
//     decoded, as in TeX;
//   - control words are ASCII letters; `@` is a letter too between
//     `\makeatletter` and `\makeatother`;
//   - `\%` is an escaped percent (a Command), not a comment;
//   - `\verb<d>..<d>` and `\verb*<d>..<d>` become one Text token, read as
//     LaTeX does: only tabs may come between `\verb` and `*` (in
//     `\verb *|x|*` the `*` is the delimiter); after `\verb*` spaces and
//     tabs are skipped; after `\verb` tabs and then spaces are skipped, and
//     a tab after a space is the delimiter. An unterminated one runs to the
//     end of its line. Other inline verbatim commands (`\lstinline`,
//     `\Verb`, `\mintinline`, `\url`, `\path`, `\nolinkurl`) are ordinary
//     commands: their arguments are lexed as TeX source, but `%` is Text
//     there and nothing is verbatim, so this can only add Commands, never
//     hide one (see inlineArgs);
//   - after `\begin{verbatim}`, `verbatim*`, `comment`, `Verbatim`,
//     `lstlisting` or `minted`, everything up to the matching `\end{<env>}`
//     is one Text token; an unterminated body runs to the end of src.
//     Spaces and at most one line break may separate `\begin` from `{`, and
//     the name must close within 64 characters on that line. The optional
//     `[...]` of `Verbatim`, `lstlisting` and `minted`, and the `{language}`
//     of `minted`, are executed by TeX, so they are lexed as ordinary
//     tokens and the body starts after them. The body of these three is
//     lexed as ordinary tokens instead of Text when their arguments do not
//     close within maxEnvArgsLen bytes (or a blank line, a stray `}` or the
//     end of src comes first), when the arguments name a key that lets TeX
//     run parts of the body (escapeinside, commandchars, literate, texcl,
//     ...; see escapeKeys), or after a global configuration command
//     (`\lstset`, `\fvset`, `\setminted`, ...) appeared earlier in src.
//     listings runs the rest of the `\begin{lstlisting}` line (and the next
//     line when that one ends in a comment) as TeX, so it is lexed as
//     ordinary tokens and the lstlisting body starts at the line break;
//   - `\verb` and verbatim environments are verbatim only outside every
//     `{...}` group: inside one, which may be a macro argument, TeX has
//     already tokenized their contents and runs them. The same holds for the
//     optional `[...]` of a command or of `\begin{env}` (see lexOptional).
//
// Lex never panics and is deterministic. The tokens cover src in order,
// with no gaps or overlaps: each token's source span runs from its position
// to the next token's (or to the end of src). Every Value equals its span
// byte for byte, except a Command whose span contains `^^` notation, whose
// Value is the decoded control sequence instead (`\^^77rite` gives
// `\write`, `^^5c^^25` gives `\%`). So concatenating the Values
// reproduces src exactly when no Command uses `^^` notation.
func Lex(src string) []Token {
	return lex(src, false)
}

// LexRaw splits src into tokens like Lex, but hides nothing (D-20):
//   - nothing is verbatim: `\verb` and the verbatim, verbatim*, comment,
//     Verbatim, lstlisting and minted environments are lexed as ordinary
//     TeX source;
//   - `%` is not a comment: it is a one-character Text token and the rest
//     of the line is lexed as source, because the `%` may be verbatim text
//     (`\verb|%|`, `\url{50%}`, a verbatim body) after which TeX runs the
//     line. LexRaw never produces a Comment; `\%` is still a Command;
//   - `@` is never a letter: `\makeatletter` may not run (in a group, a
//     definition, a verbatim body), so `\p@x` is `\p`, then Text;
//   - `^^` notation is decoded exactly as TeX does outside verbatim, for
//     every character: `\writ^^%` is `\write` (`^^%` is `e`), `^^\\pa` is
//     character 28 then `\pa`, and `\^^{` is the control symbol `\;`.
//     The other reading, where the carets are verbatim text (`\verb^x^`
//     followed by `^\pa`), is not followed: there TeX runs the command
//     only after an error, which the pipeline's -halt-on-error stops;
//     decoding as TeX does hides nothing without an error;
//   - the forms with more than two carets are read for every engine, although
//     each engine has its own: LuaTeX has 4 and 6 carets, with as many digits,
//     XeTeX has 3 to 6, and pdfTeX none. An engine without the form reads
//     `^^^`, character 30, which LaTeX makes invalid, or reports the form as
//     malformed: both are errors, so nothing after them runs (LW-119).
//
// So every control sequence TeX can read from src is a Command, at the cost
// of false positives in comments and verbatim material. LexRaw keeps `^^`
// decoding, D-19 columns, linear time and the span guarantee of Lex.
// Control sequences built by catcode changes or `\csname` are out of its
// reach; the rules handle those.
//
// Security rules (PF-DOC-006 `\write18`) must use LexRaw. Structural rules
// (PF-SYN-003) use Lex.
func LexRaw(src string) []Token {
	return lex(src, true)
}

func lex(src string, raw bool) []Token {
	l := &lexer{src: src, line: 1, col: 1, raw: raw}
	l.run(len(src))
	return l.toks
}

// run lexes from l.pos until it reaches end. The last token may go past it.
func (l *lexer) run(end int) {
	for l.pos < end {
		c, next, _ := l.char(l.pos)
		l.trackOptional(c)
		switch c {
		case '\\':
			l.flushText()
			l.lexBackslash(next)
		case '{':
			l.flushText()
			if l.argDepth == 0 && l.isArgument() {
				l.argDepth = l.depth + 1
			}
			l.emit(BeginGroup, next-l.pos)
			l.depth++
		case '}':
			l.flushText()
			l.emit(EndGroup, next-l.pos)
			if l.argDepth == l.depth {
				l.argDepth = 0
			}
			l.depth = max(l.depth-1, 0)
		case '%':
			l.flushText()
			if l.raw || l.noComments || l.inInline() {
				// The `%` may be verbatim text (in \verb|%|, \url{50%}, a
				// verbatim body) that TeX does not read as a comment, so
				// LexRaw lexes the rest of the line as source.
				l.emit(Text, next-l.pos)
			} else {
				l.emit(Comment, l.lineEnd(l.pos)-l.pos)
			}
		default:
			l.startText()
			l.advance(next - l.pos)
		}
	}
	l.flushText()
}

type lexer struct {
	src       string
	pos       int
	line, col int
	prevCR    bool // last consumed rune was '\r' (so a following '\n' is the same break)
	toks      []Token
	atLetter  bool   // between \makeatletter and \makeatother
	name      []byte // scratch buffer for decoded names
	// inArgs is set on the sub-lexer of an environment's arguments and of
	// the rest of its \begin line: TeX reads them as ordinary tokens, so
	// nothing is verbatim there, which also keeps lookaheads from nesting.
	inArgs bool
	// depth counts the open `{` groups (never below 0). Inside a group,
	// which may be a macro argument such as \textbf{...}, TeX has already
	// tokenized the text when \verb or a verbatim environment would start,
	// so their contents run (before "\verb illegal in argument" is raised,
	// even with -halt-on-error); they are only verbatim at depth 0.
	depth int
	// noComments makes `%` a one-character Text token, as in LexRaw.
	noComments bool
	// inlineFrom and inlineTo bound the inline verbatim form that the lexer is
	// in or has passed: `%` is Text there, and no other form starts there.
	inlineFrom, inlineTo int
	// argDepth is the depth of the outermost open group that is the argument
	// of one of the argCommands, or 0.
	argDepth int
	// opt tracks the optional argument at depth 0 (see trackOptional).
	opt optional
	// mayClose is the first `]` or `^^` that mayCloseBefore found.
	mayClose int
	// noOptional is set on the lexer that follows the plain reading of a `[`.
	noOptional bool
	// verbConfig is set once a command that can configure verbatim
	// environments globally (\lstset, \fvset, \setminted, ...) was seen.
	verbConfig bool
	// raw is set by LexRaw: nothing is verbatim.
	raw bool
	// eightBit is set to decode as pdflatex does (see decodeCarets).
	eightBit bool

	inText            bool
	textPos           int
	textLine, textCol int
}

// optional is the state of the `[...]` argument that the lexer may be in.
type optional struct {
	ready  bool // a `[` here starts an optional argument
	begin  bool // the next group is the name of a \begin
	open   bool // after such a `[`, before its `]`
	long   bool // the argument may hold a blank line
	breaks int  // line breaks since the last character that is not blank
}

// trackOptional updates l.opt for the character c at l.pos. An optional
// argument follows a command, its star, another optional argument or
// `\begin{env}`, after spaces and comments. As TeX does, it ends at the first
// `]` outside braces; a blank line ends it too, except in \twocolumn.
func (l *lexer) trackOptional(c rune) {
	o := &l.opt
	switch {
	case c == '\n' && l.prevCR:
		return // the second half of a line break
	case c == '\n' || c == '\r':
		if o.breaks++; o.breaks > 1 {
			o.ready, o.begin, o.open = false, false, o.open && o.long
		}
		return
	case c == ' ' || c == '\t':
		return
	}
	o.breaks = 0
	switch {
	case c == '\\' || c == '%': // lexBackslash sets the state after a command
	case c == '{':
		o.ready = false
	case c == '}':
		if l.depth == 0 {
			o.open = false
		}
		o.ready = l.depth == 1 && o.begin
		o.begin = o.begin && l.depth > 1
	case l.depth > 0:
	case c == '[' && o.ready:
		o.ready, o.open = false, true
	case c == ']' && o.open:
		o.ready, o.open = true, false
	case c != '*':
		o.ready = false
	}
}

func isHex(c byte) bool { return ('0' <= c && c <= '9') || ('a' <= c && c <= 'f') }

func hexVal(s string) rune {
	var v rune
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c <= '9' {
			v = v<<4 | rune(c-'0')
		} else {
			v = v<<4 | rune(c-'a'+10)
		}
	}
	return v
}

// char decodes the character at byte p, applying TeX's `^^` notation. It
// returns the character, the byte index after it and whether `^^` was
// used. As in TeX, a decoded `^` may start another `^^` sequence with the
// raw characters that follow it. `^^` at the end of a line is `M`, because TeX
// drops the spaces there and ends the line with character 13. The spaces and
// the line break stay unread, so line counting stays on the source.
func (l *lexer) char(p int) (rune, int, bool) {
	s := l.src
	c, next := rune(s[p]), p+1
	if c >= utf8.RuneSelf {
		var size int
		c, size = utf8.DecodeRuneInString(s[p:])
		next = p + size
	}
	enc := false
	for c == '^' && next < len(s) && s[next] == '^' {
		rest := s[next+1:]
		if v, n := longCarets(rest); n > 0 && !l.eightBit {
			c, next = v, next+1+n
		} else if len(rest) >= 2 && isHex(rest[0]) && isHex(rest[1]) {
			c, next = hexVal(rest[:2]), next+3
		} else if endsLine(rest) {
			c, next = 'M', next+1
		} else if rest[0] < utf8.RuneSelf {
			c, next = rune(rest[0]^64), next+2
		} else {
			return c, next, enc
		}
		enc = true
	}
	return c, next, enc
}

// longCarets reads the end of a `^^` form with 3 to 6 carets and as many hex
// digits, such as `^^^^0065`, from s, the text after its first two carets. It
// returns the character and the number of bytes read, 0 for any other text.
func longCarets(s string) (rune, int) {
	more := 0
	for more < 4 && more < len(s) && s[more] == '^' {
		more++
	}
	n := more + more + 2 // the other carets and the digits
	if more == 0 || n > len(s) {
		return 0, 0
	}
	for i := more; i < n; i++ {
		if !isHex(s[i]) {
			return 0, 0
		}
	}
	return hexVal(s[more:n]), n
}

// endsLine reports whether s, the text after `^^`, starts with the end of a
// line, which TeX finds after dropping spaces (but not tabs). The end of the
// source counts only without spaces: s may be a part of a line.
func endsLine(s string) bool {
	if s == "" {
		return true
	}
	s = strings.TrimLeft(s, " ")
	return s != "" && isLineBreak(s[0])
}

// advance consumes n bytes, updating the line/column position.
func (l *lexer) advance(n int) {
	end := l.pos + n
	for l.pos < end {
		c := l.src[l.pos]
		if c < utf8.RuneSelf {
			switch c {
			case '\n':
				if !l.prevCR {
					l.line++
					l.col = 1
				}
				l.prevCR = false
			case '\r':
				l.line++
				l.col = 1
				l.prevCR = true
			default:
				l.col++
				l.prevCR = false
			}
			l.pos++
			continue
		}
		r, size := utf8.DecodeRuneInString(l.src[l.pos:end])
		if r > 0xFFFF {
			l.col += 2 // UTF-16 surrogate pair
		} else {
			l.col++
		}
		l.prevCR = false
		l.pos += size
	}
}

// emit appends a token of n source bytes starting at the current position
// and consumes it.
func (l *lexer) emit(kind TokenKind, n int) {
	l.emitValue(kind, n, l.src[l.pos:l.pos+n])
}

// emitValue is emit with an explicit Value.
func (l *lexer) emitValue(kind TokenKind, n int, value string) {
	l.toks = append(l.toks, Token{Kind: kind, Value: value, Line: l.line, Column: l.col})
	l.advance(n)
}

func (l *lexer) startText() {
	if !l.inText {
		l.inText = true
		l.textPos, l.textLine, l.textCol = l.pos, l.line, l.col
	}
}

func (l *lexer) flushText() {
	if l.inText {
		l.toks = append(l.toks, Token{Kind: Text, Value: l.src[l.textPos:l.pos], Line: l.textLine, Column: l.textCol})
		l.inText = false
	}
}

// lineEnd returns the index of the first line break at or after from, or
// len(src).
func (l *lexer) lineEnd(from int) int {
	if i := strings.IndexAny(l.src[from:], "\r\n"); i >= 0 {
		return from + i
	}
	return len(l.src)
}

func isLineBreak(c byte) bool { return c == '\n' || c == '\r' }

// skipSpaces returns the index of the first byte at or after p that is not
// a space or a tab.
func (l *lexer) skipSpaces(p int) int {
	for p < len(l.src) && (l.src[p] == ' ' || l.src[p] == '\t') {
		p++
	}
	return p
}

func (l *lexer) isLetter(c rune) bool {
	return ('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z') || (c == '@' && l.atLetter && !l.raw)
}

// lexBackslash lexes a control sequence starting at l.pos (a `\`, possibly
// written as `^^5c`); i is the byte index just after the backslash.
func (l *lexer) lexBackslash(i int) {
	start := l.pos
	enc := l.src[start] != '\\'
	if i >= len(l.src) {
		l.emitCommand(i-start, enc, []byte{'\\'}) // lone trailing backslash
		return
	}
	c, j, e := l.char(i)
	if !l.isLetter(c) {
		// Control symbol: \% \{ \\ ...
		l.name = append(append(l.name[:0], '\\'), string(c)...)
		l.opt.ready = c == '\\' && l.depth == 0
		l.emitCommand(j-start, enc || e, l.name)
		return
	}
	l.name = append(l.name[:0], '\\')
	for i < len(l.src) {
		c, j, e := l.char(i)
		if !l.isLetter(c) {
			break
		}
		l.name = append(l.name, byte(c))
		enc = enc || e
		i = j
	}
	if l.depth == 0 {
		l.opt.ready, l.opt.begin = true, false
		if !l.opt.open {
			l.opt.long = string(l.name[1:]) == "twocolumn"
		}
	}
	switch string(l.name[1:]) {
	case "verb":
		if l.verbatimHere() {
			if l.lexOptional((*lexer).lexBackslashAt) {
				return
			}
			if l.lexVerb(i) {
				l.opt.ready = false
				return
			}
		}
		l.markInline(i)
	case "lstinline", "Verb", "url", "path", "nolinkurl", "mintinline":
		// In an optional argument TeX may have dropped the text after the `%`,
		// and the `]` in it.
		if l.markInline(i) && l.verbatimHere() && l.lexOptional((*lexer).lexBackslashAt) {
			return
		}
	case "begin":
		if l.depth == 0 {
			l.opt.ready, l.opt.begin = false, true
		}
		l.emitCommand(i-start, enc, l.name)
		if l.verbatimHere() {
			l.lexVerbatimEnv()
		}
		return
	case "makeatletter":
		l.atLetter = true
	case "makeatother":
		l.atLetter = false
	case "lstset", "lstdefinestyle", "lstdefinelanguage", "fvset", "setminted",
		"RecustomVerbatimEnvironment", "CustomVerbatimEnvironment":
		l.verbConfig = true
	}
	l.emitCommand(i-start, enc, l.name)
}

// emitCommand emits a Command of n source bytes. When the source used `^^`
// notation, its Value is the decoded name.
func (l *lexer) emitCommand(n int, enc bool, name []byte) {
	if enc {
		l.emitValue(Command, n, string(name))
		return
	}
	l.emit(Command, n)
}

// argCommands are common commands that read their argument before it is set.
// For any other command the lexer takes a group as set at once, which shows
// too much at worst.
var argCommands = map[string]bool{
	`\textbf`: true, `\textit`: true, `\textsl`: true, `\textsc`: true, `\textsf`: true, `\textrm`: true, `\texttt`: true,
	`\emph`: true, `\underline`: true, `\mbox`: true, `\footnote`: true, `\footnotetext`: true, `\caption`: true,
	`\part`: true, `\chapter`: true, `\section`: true, `\subsection`: true, `\subsubsection`: true, `\paragraph`: true,
	`\title`: true, `\author`: true, `\thanks`: true, `\textcolor`: true,
}

// isArgument reports whether a `{` at l.pos starts the argument of one of the
// argCommands, also after its star, or the text of a `\textcolor{name}`.
func (l *lexer) isArgument() bool {
	color := false
	for i := len(l.toks) - 1; i >= 0; i-- {
		switch t := l.toks[i]; t.Kind {
		case Command:
			return argCommands[t.Value] && (!color || t.Value == `\textcolor`)
		case Text:
			if v := strings.Trim(t.Value, " \t\r\n"); v != "" && v != "*" {
				return false
			}
		case EndGroup:
			if color || i < 2 || l.toks[i-1].Kind != Text || l.toks[i-2].Kind != BeginGroup {
				return false
			}
			color = true
			i -= 2
		case BeginGroup:
			return false
		}
	}
	return false
}

// inInline reports whether l.pos is in an inline verbatim form.
func (l *lexer) inInline() bool { return l.inlineFrom <= l.pos && l.pos < l.inlineTo }

// markInline sets inlineFrom and inlineTo for an inline verbatim command whose name ends at
// i. In the argument of one of the argCommands TeX has already dropped what
// follows a `%`, so it is a comment there, and PF-SYN-003 finds the argument
// that it leaves open, as in `\footnote{\url{a%20b}}`. markInline reports
// whether it did and there is a `%` before inlineTo.
func (l *lexer) markInline(i int) bool {
	if l.raw || l.argDepth > 0 || l.pos < l.inlineTo {
		return false
	}
	l.inlineFrom, l.inlineTo = l.inlineArgs(i, string(l.name[1:]))
	return strings.Contains(l.src[i:l.inlineTo], "%")
}

// inlineArgs bounds the arguments of the inline verbatim command `\name`,
// which ends at i: a star, `[...]`, for `\mintinline` a `{language}`, and then
// `{...}` or `<d>...<d>`. Each ends on its line at the latest, and the lexer
// scans no form inside another, so lexing stays linear.
//
// `\lstinline` looks for its delimiter, and `\mintinline` for its language,
// while a `%` still starts a comment. Then from is after the comments. For the
// other commands such a `%` is the delimiter (measured with pdflatex).
func (l *lexer) inlineArgs(i int, name string) (from, to int) {
	s := l.src
	from = i
	skip := l.skipBlank
	comments := name == "lstinline" || name == "mintinline"
	if comments {
		skip = func(p int) int {
			q := l.skipComments(p)
			if q != l.skipBlank(p) {
				from = q
			}
			return q
		}
	}
	p := skip(i)
	if p < len(s) && s[p] == '*' {
		p = skip(p + 1)
	}
	if p < len(s) && s[p] == '[' {
		end := min(l.scanTo(p, ']')+1, len(s))
		if comments && strings.Contains(s[p:end], "%") { // the `]` may be in a comment
			if limit := min(len(s), p+maxInlineOptsLen); l.mayCloseBefore(limit) {
				if q, ok := l.scanArg(p+1, limit, ']', false); ok {
					from, end = q, q
				}
			}
		}
		p = skip(end)
	}
	if name == "mintinline" && p < len(s) && s[p] == '{' {
		p = l.skipBlank(min(l.scanTo(p, '}')+1, len(s)))
	}
	return from, l.inlineEnd(p)
}

// skipComments is skipBlank that also skips comments, each with its line break
// and the spaces after it.
func (l *lexer) skipComments(p int) int {
	p = l.skipBlank(p)
	for p < len(l.src) && l.src[p] == '%' {
		p = l.skipBlank(l.lineEnd(p))
	}
	return p
}

// inlineEnd returns the end of the `{...}`, before its `}`, or of the
// `<d>...<d>` at p.
func (l *lexer) inlineEnd(p int) int {
	s := l.src
	if p >= len(s) || isLineBreak(s[p]) {
		return p
	}
	if s[p] != '{' {
		delim, size := utf8.DecodeRuneInString(s[p:])
		if p = l.scanTo(p+size, delim); p < len(s) && !isLineBreak(s[p]) {
			p += size // through the delimiter, which may be a `%`
		}
		return p
	}
	for depth := 0; p < len(s) && !isLineBreak(s[p]); p++ {
		switch s[p] {
		case '{':
			depth++
		case '}':
			if depth--; depth == 0 {
				return p
			}
		}
	}
	return p
}

// lexBackslashAt lexes the control sequence at l.pos.
func (l *lexer) lexBackslashAt() {
	_, next, _ := l.char(l.pos)
	l.lexBackslash(next)
}

// mayCloseBefore reports whether there is a `]`, or a `^^` which may be one,
// from l.pos to limit. It is cheap also for many forms without one.
func (l *lexer) mayCloseBefore(limit int) bool {
	if l.mayClose < l.pos {
		l.mayClose = len(l.src)
		for _, mark := range []string{"]", "^^"} {
			if i := strings.Index(l.src[l.pos:l.mayClose], mark); i >= 0 {
				l.mayClose = l.pos + i
			}
		}
	}
	return l.mayClose < limit
}

// lexOptional handles a verbatim form at l.pos inside an optional argument,
// which TeX has already tokenized, so the form hides nothing. It lexes from
// l.pos through the closing `]` and reports true. It consumes nothing when no
// open argument closes within maxEnvArgsLen bytes.
//
// Lex does not know whether the command takes an argument. In `\LaTeX
// [\verb|%|] \pa` the `[` is plain text, and the `%` no comment. So nothing
// is hidden that TeX runs in either reading: `%` is Text, and when the plain
// reading has a verbatim form across the `]`, the part lexed here ends with
// that form. form lexes the form at l.pos as the plain reading does.
func (l *lexer) lexOptional(form func(*lexer)) bool {
	if !l.opt.open || l.noOptional {
		return false
	}
	l.opt.open = false
	limit := min(len(l.src), l.pos+maxEnvArgsLen)
	if !l.mayCloseBefore(limit) {
		return false
	}
	closing, ok := l.scanArg(l.pos, limit, ']', l.opt.long)
	if !ok {
		return false
	}
	plain := *l
	plain.toks, plain.name, plain.noOptional = nil, nil, true
	form(&plain)
	plain.run(closing)
	atLetter, depth, argDepth := l.atLetter, l.depth, l.argDepth
	l.noComments = true
	l.lexOrdinary(max(closing, plain.pos))
	l.noComments = false
	l.atLetter, l.depth, l.argDepth = atLetter, depth, argDepth
	l.opt = optional{ready: plain.pos <= closing}
	return true
}

// lexVerb lexes `\verb<d>..<d>` or `\verb*<d>..<d>` starting at l.pos; i
// is the byte index just after "verb". The rules were measured with
// pdflatex and lualatex (LaTeX2e 2023-11-01). `\verb` changes catcodes
// before `\@ifstar` looks for the star, so TeX's tokenizer skips only tabs
// there; a space stops the search and in `\verb *|x|*` the `*` is the
// delimiter. With the star, `\@sverb` skips spaces and tabs before the
// delimiter (in `\verb* a b\write18{c}a` it is `a`). Without it, `\@verb`
// first makes the space and the tab active, so `\@sverb` skips spaces only
// and a tab is the delimiter.
//
// The body is raw (no `^^` decoding, as in TeX) and the whole command is
// one Text token. It stops at the end of the line, so lexing stays linear.
// lexVerb reports false, consuming nothing, when the line or src ends
// before a delimiter.
func (l *lexer) lexVerb(i int) bool {
	s := l.src
	skip := func(p int, set string) int {
		for p < len(s) && strings.IndexByte(set, s[p]) >= 0 {
			p++
		}
		return p
	}
	k := skip(i, "\t")
	j := skip(k, " ")
	if k < len(s) && s[k] == '*' {
		j = skip(k+1, " \t")
	}
	if j >= len(s) || isLineBreak(s[j]) {
		return false
	}
	delim, dsize := utf8.DecodeRuneInString(s[j:])
	end := l.scanTo(j+dsize, delim)
	if end < len(s) && !isLineBreak(s[end]) {
		_, msize := utf8.DecodeRuneInString(s[end:])
		end += msize
	}
	l.emit(Text, end-l.pos)
	return true
}

// scanTo returns the index of the first r at or after p on the same line,
// or of the line break (or len(src)) that ends the line first.
func (l *lexer) scanTo(p int, r rune) int {
	s := l.src
	for p < len(s) {
		c := rune(s[p])
		size := 1
		if c >= utf8.RuneSelf {
			c, size = utf8.DecodeRuneInString(s[p:])
		}
		if c == r || isLineBreak(s[p]) {
			return p
		}
		p += size
	}
	return p
}

func isEnvNameChar(c rune) bool {
	return ('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z') || c == '*'
}

// envArgs is what a verbatim environment reads before its body.
type envArgs struct {
	opts, lang bool // optional `[...]`; required `{language}`
	// restRuns: TeX runs the rest of the \begin line before the body
	// (measured: lstlisting does; verbatim, Verbatim and minted do not).
	restRuns bool
}

// verbatimEnvs lists the environments whose body is verbatim.
var verbatimEnvs = map[string]envArgs{
	"verbatim":   {},
	"verbatim*":  {},
	"comment":    {},
	"Verbatim":   {opts: true},
	"lstlisting": {opts: true, restRuns: true},
	"minted":     {opts: true, lang: true},
}

// maxEnvArgsLen bounds the lookahead over a verbatim environment's
// `[...]` and `{language}`.
const maxEnvArgsLen = 4096

// maxInlineOptsLen bounds the lookahead over the `[...]` of \lstinline and
// \mintinline when it holds a comment.
const maxInlineOptsLen = 512

// lexVerbatimEnv runs right after a `\begin` token. When it is followed by
// `{<verbatim env>}`, it emits the separating space and the group, lexes
// the environment's arguments as ordinary tokens, and emits the raw body as
// one Text token, leaving the closing `\end{<env>}` to the main loop. The
// name lookahead reads at most one line break and maxEnvNameLen characters
// past the spaces, and consumes nothing on a mismatch.
func (l *lexer) lexVerbatimEnv() {
	s := l.src
	p := l.skipBlank(l.pos)
	if p >= len(s) {
		return
	}
	if c, q, _ := l.char(p); c == '{' {
		l.lexEnvName(p, q)
	}
}

// skipBlank skips spaces and tabs, at most one line break, and the spaces
// and tabs after it: what TeX skips while looking for an argument.
func (l *lexer) skipBlank(p int) int {
	s := l.src
	p = l.skipSpaces(p)
	if p < len(s) && isLineBreak(s[p]) {
		if s[p] == '\r' && p+1 < len(s) && s[p+1] == '\n' {
			p++
		}
		p = l.skipSpaces(p + 1)
	}
	return p
}

// lexEnvName continues lexVerbatimEnv: the `{` spans [open, nameStart).
func (l *lexer) lexEnvName(open, nameStart int) {
	s := l.src
	l.name = l.name[:0]
	k := nameStart
	for n := 0; ; n++ {
		if k >= len(s) || isLineBreak(s[k]) || n > maxEnvNameLen {
			return
		}
		c, next, _ := l.char(k)
		if c == '}' {
			args, ok := verbatimEnvs[string(l.name)]
			if !ok {
				return
			}
			if l.lexOptional(func(p *lexer) { p.lexEnvName(open, nameStart) }) {
				return
			}
			l.opt = optional{}
			name := string(l.name)
			if open > l.pos {
				l.emit(Text, open-l.pos)
			}
			l.emit(BeginGroup, nameStart-open)
			if k > nameStart {
				l.emit(Text, k-nameStart)
			}
			l.emit(EndGroup, next-k)
			end, ok := l.scanEnvArgs(args)
			if !ok {
				end = l.lineEnd(end)
			}
			escapes := ok && (args.opts || args.lang) && (l.verbConfig || hasEscapeKey(l.decode(l.pos, end)))
			l.lexOrdinary(end)
			if !ok || escapes {
				return // not verbatim: the main loop lexes the body
			}
			if args.restRuns {
				l.lexRestOfLine()
			}
			body := len(s) - l.pos // unterminated: the rest of src
			if i := strings.Index(s[l.pos:], `\end{`+name+`}`); i >= 0 {
				body = i
			}
			if body > 0 {
				l.emit(Text, body)
			}
			return
		}
		if !isEnvNameChar(c) {
			return // no verbatim environment has this character in its name
		}
		l.name = append(l.name, byte(c))
		k = next
	}
}

// scanEnvArgs finds the end of the arguments args describes, starting at
// l.pos. It reports false, with the index where it stopped, when they do
// not close within maxEnvArgsLen bytes, or a blank line, an unbalanced `}`
// or the end of src comes first; a missing `{language}` also fails.
func (l *lexer) scanEnvArgs(args envArgs) (int, bool) {
	limit := min(len(l.src), l.pos+maxEnvArgsLen)
	end := l.pos
	if args.opts {
		if p := l.skipBlank(end); p < limit {
			if c, q, _ := l.char(p); c == '[' {
				e, ok := l.scanArg(q, limit, ']', false)
				if !ok {
					return e, false
				}
				end = e
			}
		}
	}
	if args.lang {
		p := l.skipBlank(end)
		if p >= limit {
			return min(p, len(l.src)), false
		}
		c, q, _ := l.char(p)
		if c != '{' {
			return p, false
		}
		e, ok := l.scanArg(q, limit, '}', false)
		if !ok {
			return e, false
		}
		end = e
	}
	return end, true
}

// scanArg scans an argument body from p, as TeX reads it: braces nest,
// `%` comments run to the end of the line, a backslash escapes the next
// character, and `^^` notation is decoded. It returns the index just after
// the closing character at depth 0 and true, or where it stopped and false.
// A blank line stops it, unless long is set.
func (l *lexer) scanArg(p, limit int, closing rune, long bool) (int, bool) {
	s := l.src
	depth := 0
	breaks := 0 // consecutive line breaks: two make a blank line (\par)
	for p < limit {
		if isLineBreak(s[p]) {
			if s[p] == '\r' && p+1 < len(s) && s[p+1] == '\n' {
				p++
			}
			if breaks++; breaks == 2 && !long {
				return p, false
			}
			p++
			continue
		}
		c, next, _ := l.char(p)
		if c != ' ' && c != '\t' {
			breaks = 0
		}
		switch {
		case c == '%':
			// Not past limit: callers scan the same line again and again.
			next = limit
			for _, br := range []byte("\r\n") { // faster than IndexAny
				if i := strings.IndexByte(s[p:next], br); i >= 0 {
					next = p + i
				}
			}
		case c == '\\':
			if next < limit && !isLineBreak(s[next]) {
				_, next, _ = l.char(next)
			}
		case c == '{':
			depth++
		case c == '}' && closing == '}' && depth == 0:
			return next, true
		case c == '}':
			if depth--; depth < 0 {
				return p, false
			}
		case c == closing && depth == 0:
			return next, true
		}
		p = next
	}
	return p, false
}

// lexOrdinary lexes [l.pos, end) as ordinary TeX source with a sub-lexer
// that cannot read past end and appends to the same token slice.
func (l *lexer) lexOrdinary(end int) {
	end = max(end, l.pos)
	if end == l.pos {
		return
	}
	sub := &lexer{src: l.src[:end], pos: l.pos, line: l.line, col: l.col, prevCR: l.prevCR, toks: l.toks,
		atLetter: l.atLetter, verbConfig: l.verbConfig, depth: l.depth, inArgs: true, noComments: l.noComments,
	}
	sub.run(end)
	l.toks = sub.toks
	l.pos, l.line, l.col, l.prevCR, l.atLetter = sub.pos, sub.line, sub.col, sub.prevCR, sub.atLetter
	l.verbConfig, l.depth = sub.verbConfig, sub.depth
	l.argDepth = sub.argDepth
}

// lexRestOfLine lexes the rest of the line after an lstlisting's
// arguments as ordinary tokens: listings runs it as TeX before the body
// starts. When that line ends in a `%` comment, the comment swallows the
// line break and TeX keeps reading the next line the same way, so it is
// lexed too.
func (l *lexer) lexRestOfLine() {
	s := l.src
	for {
		l.lexOrdinary(l.lineEnd(l.pos))
		last := len(l.toks) - 1
		if l.pos >= len(s) || last < 0 || l.toks[last].Kind != Comment {
			return
		}
		next := l.pos + 1 // through the line break
		if s[l.pos] == '\r' && next < len(s) && s[next] == '\n' {
			next++
		}
		l.lexOrdinary(l.lineEnd(next))
		if l.pos >= len(s) || l.toks[len(l.toks)-1].Kind != Comment {
			return
		}
	}
}

// verbatimHere reports whether \verb and verbatim environments may be
// verbatim at the current position (see the depth and inArgs fields). In an
// inline form they are its text, and the form may end inside them.
func (l *lexer) verbatimHere() bool { return !l.raw && l.depth == 0 && !l.inArgs && !l.inInline() }

// decode returns src[from:to] with `^^` notation decoded.
func (l *lexer) decode(from, to int) string {
	var b strings.Builder
	for p := from; p < to; {
		c, next, _ := l.char(p)
		if next > to {
			break
		}
		b.WriteRune(c)
		p = next
	}
	return b.String()
}

// escapeKeys are option keys of listings, fancyvrb and minted that make
// TeX execute parts of an environment's body (escape characters, literate
// replacements, command characters, TeX comments), or that select a style
// defined elsewhere which may do so.
var escapeKeys = []string{
	"escape", "texcl", "mathescape", "literate", "delim", "style",
	"commandchars", "codes", "defineactive", "texcomments",
}

func hasEscapeKey(opts string) bool {
	for _, k := range escapeKeys {
		if strings.Contains(opts, k) {
			return true
		}
	}
	return false
}
