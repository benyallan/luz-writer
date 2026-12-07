package preflight

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

// TokenKind classifies a lexer token.
type TokenKind int

// Token kinds produced by Lex.
const (
	// Command is a control word (`\section`) or control symbol (`\%`, `\\`).
	// Value includes the leading backslash.
	Command TokenKind = iota
	// BeginGroup is an opening brace `{`.
	BeginGroup
	// EndGroup is a closing brace `}`.
	EndGroup
	// Text is any run of other characters, including whitespace and line
	// breaks. A whole inline verbatim (`\verb<d>..<d>`, `\lstinline`, ...)
	// and the body of a verbatim-like environment are each a single Text
	// token.
	Text
	// Comment is a `%` comment up to, but excluding, the line break.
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
//   - `^^xx` (two lowercase hex digits), `^^^^xxxx` and `^^c` (c below 128)
//     are decoded before a character is classified, so `^^5c`, `^^7b`,
//     `^^7d` and `^^25` act as `\`, `{`, `}` and `%`, and may appear inside
//     a control word. Verbatim material is not decoded, as in TeX;
//   - control words are ASCII letters; `@` is a letter too between
//     `\makeatletter` and `\makeatother`;
//   - `\%` is an escaped percent (a Command), not a comment;
//   - `\verb<d>..<d>` and `\verb*<d>..<d>` become one Text token, read as
//     LaTeX does: only tabs may come between `\verb` and `*` (in
//     `\verb *|x|*` the `*` is the delimiter); after `\verb*` spaces and
//     tabs are skipped; after `\verb` tabs and then spaces are skipped, and
//     a tab after a space is the delimiter. An unterminated one runs to the
//     end of its line. `\Verb`, `\lstinline` and `\mintinline` (with their
//     optional `[...]`, the `{language}` of `\mintinline`, and a delimiter
//     or a `{...}` body) are lexed the same way;
//   - after `\begin{verbatim}`, `verbatim*`, `Verbatim`, `Verbatim*`,
//     `lstlisting`, `minted` or `comment`, everything up to the matching
//     `\end{<env>}` is one Text token; an unterminated body runs to the end
//     of src. Spaces and at most one line break may separate `\begin` from
//     `{`, and the name must close within 64 characters on that line.
//
// Lex never panics and is deterministic. The tokens cover src in order,
// with no gaps or overlaps: each token's source span runs from its position
// to the next token's (or to the end of src). Every Value equals its span
// byte for byte, except a Command whose span contains `^^` notation, whose
// Value is the decoded control sequence instead (`\^^77rite` gives
// `\write`, `^^5c^^25` gives `\%`). So concatenating the Values
// reproduces src exactly when no Command uses `^^` notation.
func Lex(src string) []Token {
	l := &lexer{src: src, line: 1, col: 1}
	for l.pos < len(src) {
		c, next, _ := l.char(l.pos)
		switch c {
		case '\\':
			l.flushText()
			l.lexBackslash(next)
		case '{':
			l.flushText()
			l.emit(BeginGroup, next-l.pos)
		case '}':
			l.flushText()
			l.emit(EndGroup, next-l.pos)
		case '%':
			l.flushText()
			l.emit(Comment, l.lineEnd(l.pos)-l.pos)
		default:
			l.startText()
			l.advance(next - l.pos)
		}
	}
	l.flushText()
	return l.toks
}

type lexer struct {
	src       string
	pos       int
	line, col int
	prevCR    bool // last consumed rune was '\r' (so a following '\n' is the same break)
	toks      []Token
	atLetter  bool   // between \makeatletter and \makeatother
	name      []byte // scratch buffer for decoded names

	inText            bool
	textPos           int
	textLine, textCol int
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
// raw characters that follow it. Line breaks are never decoded or produced
// from a raw line break, so line counting stays on the source.
func (l *lexer) char(p int) (rune, int, bool) {
	s := l.src
	c, next := rune(s[p]), p+1
	if c >= utf8.RuneSelf {
		var size int
		c, size = utf8.DecodeRuneInString(s[p:])
		next = p + size
	}
	enc := false
	for c == '^' && next+1 < len(s) && s[next] == '^' {
		switch {
		case next+6 < len(s) && s[next+1] == '^' && s[next+2] == '^' &&
			isHex(s[next+3]) && isHex(s[next+4]) && isHex(s[next+5]) && isHex(s[next+6]):
			c, next = hexVal(s[next+3:next+7]), next+7
		case next+2 < len(s) && isHex(s[next+1]) && isHex(s[next+2]):
			c, next = hexVal(s[next+1:next+3]), next+3
		case s[next+1] < utf8.RuneSelf && s[next+1] != '\n' && s[next+1] != '\r':
			if d := rune(s[next+1]); d < 64 {
				c = d + 64
			} else {
				c = d - 64
			}
			next += 2
		default:
			return c, next, enc
		}
		enc = true
	}
	return c, next, enc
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
	return ('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z') || (c == '@' && l.atLetter)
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
	switch string(l.name[1:]) {
	case "verb":
		if l.lexInline(i, verbSpec) {
			return
		}
	case "Verb":
		if l.lexInline(i, fancyVerbSpec) {
			return
		}
	case "lstinline":
		if l.lexInline(i, lstinlineSpec) {
			return
		}
	case "mintinline":
		if l.lexInline(i, mintinlineSpec) {
			return
		}
	case "begin":
		l.emitCommand(i-start, enc, l.name)
		l.lexVerbatimEnv()
		return
	case "makeatletter":
		l.atLetter = true
	case "makeatother":
		l.atLetter = false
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

// inlineSpec describes how an inline verbatim command reads its arguments.
type inlineSpec struct {
	starSkip  string // characters that may precede `*`; "" means no star form
	afterStar string // characters skipped after `*` before the rest
	noStar    string // characters skipped when there is no star
	opts      bool   // optional `[...]`
	lang      bool   // required `{language}`
	braces    bool   // the body may be a balanced `{...}`
}

// Inline verbatim forms, as measured with pdflatex and lualatex (LaTeX2e
// 2023-11-01, fancyvrb 4.5). `\verb` changes catcodes before `\@ifstar`
// looks for the star, so TeX's tokenizer skips only tabs there; a space
// stops the search and `\verb *|x|*` has `*` as its delimiter. With the
// star, `\@sverb` skips spaces and tabs before the delimiter (in
// `\verb* a b\write18{c}a` it is `a`). Without it, `\@verb` first makes
// the space and the tab active, so `\@sverb` skips spaces only and a tab
// is the delimiter. fancyvrb's `\Verb` looks for its star while a space is
// still a space, then skips spaces and tabs.
var (
	verbSpec       = inlineSpec{starSkip: "\t", afterStar: " \t", noStar: " "}
	fancyVerbSpec  = inlineSpec{starSkip: " \t", afterStar: " \t", noStar: " \t", opts: true, braces: true}
	lstinlineSpec  = inlineSpec{noStar: " \t", opts: true, braces: true}
	mintinlineSpec = inlineSpec{noStar: " \t", opts: true, lang: true, braces: true}
)

// lexInline lexes an inline verbatim command starting at l.pos; i is the
// byte index just after its name. First comes an optional `*`, which only
// the characters in sp.starSkip may precede. Then the characters in
// sp.afterStar (with a star) or sp.noStar (without one) are skipped. Next
// come an optional `[...]`, a required `{language}` and the body: a
// delimiter character up to its next occurrence or a balanced `{...}`, as
// sp allows. All of it becomes one Text token. The body is raw: no `^^`
// decoding, as TeX makes those characters inert.
//
// Every scan stops at the end of the line, and anything it scans is
// consumed, so lexing stays linear. lexInline reports false, consuming
// nothing, when the line or src ends before anything but skipped characters
// and a star.
func (l *lexer) lexInline(i int, sp inlineSpec) bool {
	s := l.src
	skip := func(p int, set string) int {
		for p < len(s) && strings.IndexByte(set, s[p]) >= 0 {
			p++
		}
		return p
	}
	j := skip(i, sp.noStar)
	if sp.starSkip != "" {
		if k := skip(i, sp.starSkip); k < len(s) && s[k] == '*' {
			j = skip(k+1, sp.afterStar)
		} else {
			j = skip(k, sp.noStar)
		}
	}
	opts, lang, braces := sp.opts, sp.lang, sp.braces
	consumed := false
	if opts && j < len(s) && s[j] == '[' {
		j, consumed = l.scanTo(j+1, ']'), true
		if j >= len(s) || s[j] != ']' {
			l.emit(Text, j-l.pos) // unterminated: the rest of the line
			return true
		}
		j++
	}
	if lang && j < len(s) && s[j] == '{' {
		j, consumed = l.scanTo(j+1, '}'), true
		if j >= len(s) || s[j] != '}' {
			l.emit(Text, j-l.pos)
			return true
		}
		j++
	}
	if j >= len(s) || isLineBreak(s[j]) {
		if !consumed {
			return false
		}
		l.emit(Text, j-l.pos)
		return true
	}
	var end int
	if braces && s[j] == '{' {
		end = l.scanBraces(j + 1)
	} else {
		delim, dsize := utf8.DecodeRuneInString(s[j:])
		end = l.scanTo(j+dsize, delim)
		if end < len(s) && !isLineBreak(s[end]) {
			_, msize := utf8.DecodeRuneInString(s[end:])
			end += msize
		}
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

// scanBraces returns the index just after the `}` that balances an already
// opened `{`, or the end of the line when it is unterminated.
func (l *lexer) scanBraces(p int) int {
	s := l.src
	depth := 1
	for ; p < len(s) && !isLineBreak(s[p]); p++ {
		switch s[p] {
		case '{':
			depth++
		case '}':
			if depth--; depth == 0 {
				return p + 1
			}
		}
	}
	return p
}

func isEnvNameChar(c rune) bool {
	return ('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z') || c == '*'
}

func isVerbatimEnv(name string) bool {
	switch name {
	case "verbatim", "verbatim*", "Verbatim", "Verbatim*", "lstlisting", "minted", "comment":
		return true
	}
	return false
}

// lexVerbatimEnv runs right after a `\begin` token. When it is followed by
// `{<verbatim env>}`, it emits the separating space, the group and the raw
// body as one Text token, leaving the closing `\end{<env>}` to the main
// loop. The lookahead reads at most one line break and maxEnvNameLen
// characters past the spaces, and consumes nothing on a mismatch.
func (l *lexer) lexVerbatimEnv() {
	s := l.src
	p := l.skipSpaces(l.pos)
	if p < len(s) && isLineBreak(s[p]) {
		if s[p] == '\r' && p+1 < len(s) && s[p+1] == '\n' {
			p++
		}
		p = l.skipSpaces(p + 1)
	}
	if p >= len(s) {
		return
	}
	if c, q, _ := l.char(p); c == '{' {
		l.lexEnvName(p, q)
	}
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
			if !isVerbatimEnv(string(l.name)) {
				return
			}
			name := string(l.name)
			if open > l.pos {
				l.emit(Text, open-l.pos)
			}
			l.emit(BeginGroup, nameStart-open)
			if k > nameStart {
				l.emit(Text, k-nameStart)
			}
			l.emit(EndGroup, next-k)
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
