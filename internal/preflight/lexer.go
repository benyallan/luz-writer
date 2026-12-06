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
	// breaks. A whole `\verb<d>..<d>` and the body of a verbatim-like
	// environment are each a single Text token.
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
// at the first character of Value. Columns count Unicode code points (an
// invalid UTF-8 byte counts as one). "\r\n", "\n" and a lone "\r" each end
// a line.
type Token struct {
	Kind         TokenKind
	Value        string
	Line, Column int
}

// Lex splits src into tokens using LaTeX's default category codes (control
// words are ASCII letters only; `@` is not a letter). It is comment- and
// verbatim-aware:
//   - `\%` is an escaped percent (a Command), not a comment;
//   - `\verb<d>..<d>` and `\verb*<d>..<d>` become one Text token; an
//     unterminated one runs to the end of its line;
//   - after `\begin{verbatim}`, `\begin{verbatim*}`, `\begin{Verbatim}` or
//     `\begin{lstlisting}`, everything up to the matching `\end{<env>}` is one
//     Text token; an unterminated body runs to the end of src.
//
// Lex never panics and is deterministic. Concatenating the Values of the
// result reproduces src exactly.
func Lex(src string) []Token {
	l := &lexer{src: src, line: 1, col: 1}
	for l.pos < len(src) {
		switch src[l.pos] {
		case '\\':
			l.flushText()
			l.lexBackslash()
		case '{':
			l.flushText()
			l.emit(BeginGroup, 1)
		case '}':
			l.flushText()
			l.emit(EndGroup, 1)
		case '%':
			l.flushText()
			l.emit(Comment, l.lineEnd(l.pos)-l.pos)
		default:
			l.startText()
			_, size := utf8.DecodeRuneInString(src[l.pos:])
			l.advance(size)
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

	inText            bool
	textPos           int
	textLine, textCol int
}

// advance consumes n bytes, updating the line/column position.
func (l *lexer) advance(n int) {
	end := l.pos + n
	for l.pos < end {
		r, size := utf8.DecodeRuneInString(l.src[l.pos:end])
		switch r {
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
		l.pos += size
	}
}

// emit appends a token of n bytes starting at the current position and
// consumes it.
func (l *lexer) emit(kind TokenKind, n int) {
	l.toks = append(l.toks, Token{Kind: kind, Value: l.src[l.pos : l.pos+n], Line: l.line, Column: l.col})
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

func isLetter(c byte) bool { return ('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z') }

// lexBackslash lexes a control sequence starting at l.pos (a '\').
func (l *lexer) lexBackslash() {
	start := l.pos
	i := start + 1
	if i >= len(l.src) {
		l.emit(Command, 1) // lone trailing backslash
		return
	}
	if !isLetter(l.src[i]) {
		_, size := utf8.DecodeRuneInString(l.src[i:])
		l.emit(Command, 1+size) // control symbol: \% \{ \\ ...
		return
	}
	for i < len(l.src) && isLetter(l.src[i]) {
		i++
	}
	switch l.src[start+1 : i] {
	case "verb":
		if l.lexVerb(i) {
			return
		}
	case "begin":
		l.emit(Command, i-start)
		l.lexVerbatimEnv()
		return
	}
	l.emit(Command, i-start)
}

// lexVerb lexes `\verb<d>..<d>` (or `\verb*`) starting at l.pos; i is the
// byte index just after "verb". It reports false, consuming nothing, when no
// delimiter follows on the same line.
func (l *lexer) lexVerb(i int) bool {
	j := i
	if j < len(l.src) && l.src[j] == '*' {
		j++
	}
	if j >= len(l.src) || l.src[j] == '\n' || l.src[j] == '\r' {
		return false
	}
	delim, dsize := utf8.DecodeRuneInString(l.src[j:])
	bodyStart := j + dsize
	eol := l.lineEnd(bodyStart)
	end := eol // unterminated: the rest of the line
	if k := strings.IndexRune(l.src[bodyStart:eol], delim); k >= 0 {
		_, msize := utf8.DecodeRuneInString(l.src[bodyStart+k:])
		end = bodyStart + k + msize
	}
	l.emit(Text, end-l.pos)
	return true
}

func isVerbatimEnv(name string) bool {
	switch name {
	case "verbatim", "verbatim*", "Verbatim", "lstlisting":
		return true
	}
	return false
}

// lexVerbatimEnv runs right after a `\begin` token. When it is followed by
// `{<verbatim env>}`, it emits the group and the raw body as one Text token,
// leaving the closing `\end{<env>}` to the main loop.
func (l *lexer) lexVerbatimEnv() {
	p := l.pos
	for p < len(l.src) && (l.src[p] == ' ' || l.src[p] == '\t') {
		p++
	}
	if p >= len(l.src) || l.src[p] != '{' {
		return
	}
	closeIdx := strings.IndexByte(l.src[p+1:], '}')
	if closeIdx < 0 {
		return
	}
	name := l.src[p+1 : p+1+closeIdx]
	if !isVerbatimEnv(name) {
		return
	}
	if p > l.pos {
		l.emit(Text, p-l.pos)
	}
	l.emit(BeginGroup, 1)
	l.emit(Text, len(name))
	l.emit(EndGroup, 1)

	body := len(l.src) - l.pos // unterminated: the rest of src
	if k := strings.Index(l.src[l.pos:], `\end{`+name+`}`); k >= 0 {
		body = k
	}
	if body > 0 {
		l.emit(Text, body)
	}
}
