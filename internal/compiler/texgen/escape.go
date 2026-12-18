package texgen

import (
	"strings"
	"unicode/utf8"
)

// EscapeTeX makes author text safe to embed in generated TeX source.
//
// It is the single sanitisation boundary between author text and TeX
// (invariant I-03): every AST text node must pass through EscapeTeX before
// it is wrapped in any macro. The ten TeX reserved characters are replaced
// in a single pass, so the backslashes and braces introduced by a
// replacement are never escaped again:
//
//	\ -> \textbackslash{}   { -> \{   } -> \}   $ -> \$   & -> \&
//	# -> \#   ^ -> \textasciicircum{}   _ -> \_   % -> \%   ~ -> \textasciitilde{}
//
// Control characters are normalised as well:
//   - line breaks (CRLF, CR, LF) and the whitespace controls TAB, VT and FF
//     become a single space. TeX already reads a lone line break as a space,
//     and this stops author text from forcing a paragraph break (a blank line,
//     or FF, which LaTeX defines as \par) inside a macro argument; hard breaks
//     are AST nodes, not text;
//   - NUL, every other C0 control and DEL are removed.
//
// Author text prints exactly as typed (D-18), so in the same pass EscapeTeX
// also neutralises TeX input ligatures and babel shorthands:
//
//	" -> \textquotedbl{}   ' -> \textquotesingle{}   ` -> \textasciigrave{}
//
// and breaks the ligature pairs <<, >>, ,, !` and ?` by writing \kern0pt
// between the two characters. A zero kern separates the glyph nodes, so it
// also stops the OpenType ligatures of lualatex with fontspec, where an empty
// group {} does not (D-18, amended). It adds no line-break point: a kern is a
// breakpoint only when glue follows it.
//
// A run of two or more hyphens is written as one \mbox with \kern0pt{}
// between the hyphens ("---" becomes "\mbox{-\kern0pt{}-\kern0pt{}-}", D-18
// second amendment, LW-199). Each hyphen is an explicit hyphen, after which TeX
// may break the line, so the box keeps the run on one line. In a PDF string
// (hyperref bookmarks of a heading) the kern is dropped, the {} stays, and the
// bookmark shows the hyphens instead of an en or em dash.
// A pair is broken also when a removed control character stood between its
// two halves, since removing it would otherwise join them. Typographic Unicode
// quotes and dashes (“ ” ‘ ’ – —) are not ligatures and pass through untouched.
//
// All other Unicode text passes through untouched (lualatex and xelatex read
// UTF-8 natively; pdflatex gets inputenc). Invalid UTF-8 bytes are replaced
// by U+FFFD so the generated file is always valid UTF-8.
func EscapeTeX(s string) string {
	var b strings.Builder
	b.Grow(len(s) + len(s)/8)
	// prev is the last input rune written to b (as itself or escaped); a
	// stripped control character does not change it.
	var prev rune
	inDashRun := false
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		if r == '-' {
			if prev == '-' {
				b.WriteString(dashBreak)
			} else if nextVisible(s, i) == '-' {
				b.WriteString(`\mbox{`)
				inDashRun = true
			}
			b.WriteByte('-')
			if inDashRun && nextVisible(s, i) != '-' {
				b.WriteByte('}')
				inDashRun = false
			}
			prev = r
			continue
		}
		if r >= 0x20 && r != 0x7f && breaksLigature(prev, r) {
			b.WriteString(ligatureBreak)
		}
		if r == '\r' || r == '\n' || r == '\t' || r == '\v' || r == '\f' {
			prev = ' '
		} else if r >= 0x20 && r != 0x7f {
			prev = r
		}
		switch r {
		case '\\':
			b.WriteString(`\textbackslash{}`)
		case '{':
			b.WriteString(`\{`)
		case '}':
			b.WriteString(`\}`)
		case '$':
			b.WriteString(`\$`)
		case '&':
			b.WriteString(`\&`)
		case '#':
			b.WriteString(`\#`)
		case '^':
			b.WriteString(`\textasciicircum{}`)
		case '_':
			b.WriteString(`\_`)
		case '%':
			b.WriteString(`\%`)
		case '~':
			b.WriteString(`\textasciitilde{}`)
		case '"':
			b.WriteString(`\textquotedbl{}`)
		case '\'':
			b.WriteString(`\textquotesingle{}`)
		case '`':
			b.WriteString(`\textasciigrave{}`)
		case '\r':
			// CRLF is one line break, not two.
			if i < len(s) && s[i] == '\n' {
				i++
			}
			b.WriteByte(' ')
		case '\n', '\t', '\v', '\f':
			b.WriteByte(' ')
		default:
			if r < 0x20 || r == 0x7f {
				continue // strip NUL, other C0 controls and DEL
			}
			// For invalid UTF-8, r is utf8.RuneError and is written as U+FFFD.
			b.WriteRune(r)
		}
	}
	return b.String()
}

// ligatureBreak is written between the two characters of a TeX ligature pair
// (D-18). The character after it is never a digit, a letter or a space, so it
// cannot extend the dimension "0pt".
const ligatureBreak = `\kern0pt`

// dashBreak separates two hyphens of a run inside its \mbox: the kern breaks
// the ligature when typeset, the {} when hyperref builds a PDF string.
const dashBreak = `\kern0pt{}`

// nextVisible returns the rune at s[i:] that EscapeTeX writes next, skipping
// the control characters it removes; 0 at the end of s. A whitespace control
// is returned as ' ', since it becomes a space.
func nextVisible(s string, i int) rune {
	for i < len(s) {
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		switch {
		case r == '\r' || r == '\n' || r == '\t' || r == '\v' || r == '\f':
			return ' '
		case r < 0x20 || r == 0x7f:
			continue
		}
		return r
	}
	return 0
}

// breaksLigature reports whether a TeX input ligature forms when rune r
// follows rune prev, so EscapeTeX must separate them with ligatureBreak.
func breaksLigature(prev, r rune) bool {
	switch r {
	case '<', '>', ',':
		return prev == r
	case '`':
		return prev == '!' || prev == '?'
	}
	return false
}

// EscapeURL prepares a URL for the first argument of hyperref's \href so
// that hyperref receives a literal URL, also when \href itself sits inside
// another macro argument (for example \footnote).
//
// It works byte by byte in a single pass:
//   - '#' and '%' become \# and \% (hyperref turns them back into # and %);
//     this includes the '%' of every percent-encoding written by this function;
//   - '\', '{', '}', '~', '^', space, the characters RFC 3986 does not allow in
//     a URI (" < > ` |), all control bytes and every byte >= 0x80 (non-ASCII
//     text and invalid UTF-8) are percent-encoded as %XX with uppercase hex.
//     '~' is an active character in TeX and "^^" is TeX's character-code
//     notation, so neither may reach the TeX source literally;
//   - every other byte is copied unchanged.
//
// The result never contains a backslash other than those of \# and \%, so it
// cannot start a TeX command, and it never contains a brace, so it cannot
// unbalance the argument it is placed in.
func EscapeURL(u string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	b.Grow(len(u) + len(u)/4)
	for i := 0; i < len(u); i++ {
		c := u[i]
		switch {
		case c == '#':
			b.WriteString(`\#`)
		case c == '%':
			b.WriteString(`\%`)
		case urlMustEncode(c):
			b.WriteString(`\%`)
			b.WriteByte(hex[c>>4])
			b.WriteByte(hex[c&0x0f])
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// urlMustEncode reports whether EscapeURL percent-encodes byte c.
func urlMustEncode(c byte) bool {
	if c <= 0x20 || c >= 0x7f {
		return true // controls, space, DEL and non-ASCII bytes
	}
	switch c {
	case '\\', '{', '}', '~', '^', '"', '<', '>', '`', '|':
		return true
	}
	return false
}

// EscapeLabel turns an anchor id into a key that is safe for \label, \ref,
// \pageref, \nameref and \hyperref[...]. Every rune outside [A-Za-z0-9:._-]
// is replaced by a single '-', so the result always has as many runes as the
// input (an invalid UTF-8 byte counts as one rune). An empty id stays empty.
func EscapeLabel(id string) string {
	var b strings.Builder
	b.Grow(len(id))
	for _, r := range id {
		if labelAllowed(r) {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return b.String()
}

// labelAllowed reports whether r may appear unchanged in a label key.
func labelAllowed(r rune) bool {
	switch {
	case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		return true
	case r == ':', r == '.', r == '_', r == '-':
		return true
	}
	return false
}
