package texgen_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/benyallan/luz-writer/internal/compiler/texgen"
)

// texEscapes are the only sequences that may start with a backslash in
// EscapeTeX output, mapped to the character each one stands for.
var texEscapes = []struct{ seq, lit string }{
	{`\textbackslash{}`, `\`},
	{`\textasciicircum{}`, `^`},
	{`\textasciitilde{}`, `~`},
	{`\textquotedbl{}`, `"`},
	{`\textquotesingle{}`, `'`},
	{`\textasciigrave{}`, "`"},
	{`\kern0pt`, ""}, // D-18 ligature break: no text
	{`\{`, `{`},
	{`\}`, `}`},
	{`\$`, `$`},
	{`\&`, `&`},
	{`\#`, `#`},
	{`\_`, `_`},
	{`\%`, `%`},
}

// ligaturePairs are the TeX input ligatures that must never appear in
// EscapeTeX output (D-18).
var ligaturePairs = []string{"--", "<<", ">>", ",,", "!`", "?`"}

// decodeTeX walks EscapeTeX output. It fails if a backslash starts anything
// other than a known escape sequence (\kern0pt, the ligature break, stands
// for no text), or if any reserved character, ASCII quote, brace or control
// character appears unescaped. The one group allowed is a hyphen run,
// \mbox{-\kern0pt{}-…}: two or more hyphens separated by \kern0pt{}, with no
// hyphen right before or after the box (D-18, LW-199); \kern0pt{} is an error
// anywhere else. On success it returns the literal text the output stands for.
func decodeTeX(out string) (string, error) {
	var lit strings.Builder
	for i := 0; i < len(out); {
		c := out[i]
		if strings.HasPrefix(out[i:], `\mbox{`) {
			if i > 0 && out[i-1] == '-' {
				return "", fmt.Errorf("hyphen right before a hyphen box at byte %d", i)
			}
			j := i + len(`\mbox{`)
			n := 0
			for {
				if j >= len(out) || out[j] != '-' {
					return "", fmt.Errorf("hyphen box at byte %d holds something other than hyphens", i)
				}
				n++
				j++
				if strings.HasPrefix(out[j:], `\kern0pt{}`) {
					j += len(`\kern0pt{}`)
					continue
				}
				break
			}
			if j >= len(out) || out[j] != '}' || n < 2 {
				return "", fmt.Errorf("hyphen box at byte %d is not a closed run of two or more hyphens", i)
			}
			j++
			if j < len(out) && out[j] == '-' {
				return "", fmt.Errorf("hyphen right after a hyphen box at byte %d", j)
			}
			lit.WriteString(strings.Repeat("-", n))
			i = j
			continue
		}
		if c == '\\' {
			matched := false
			for _, e := range texEscapes {
				if strings.HasPrefix(out[i:], e.seq) {
					lit.WriteString(e.lit)
					i += len(e.seq)
					matched = true
					break
				}
			}
			if !matched {
				return "", fmt.Errorf("unescaped command start at byte %d: %q", i, out[i:])
			}
			continue
		}
		switch {
		case strings.IndexByte("{}$&#^_%~\"'`", c) >= 0:
			return "", fmt.Errorf("unescaped reserved character %q at byte %d", c, i)
		case c < 0x20 || c == 0x7f:
			return "", fmt.Errorf("control byte %#x at byte %d", c, i)
		}
		lit.WriteByte(c)
		i++
	}
	return lit.String(), nil
}

func checkTeXSafe(out string) error {
	if !utf8.ValidString(out) {
		return errors.New("output is not valid UTF-8")
	}
	if _, err := decodeTeX(out); err != nil {
		return err
	}
	for _, p := range ligaturePairs {
		if strings.Contains(out, p) {
			return fmt.Errorf("ligature %q survives in output", p)
		}
	}
	return nil
}

// normaliseText is an independent reference for the text EscapeTeX must
// preserve: line breaks and whitespace controls become one space, other C0
// controls and DEL disappear, each invalid UTF-8 byte becomes U+FFFD.
func normaliseText(s string) string {
	// strings.Map decodes invalid bytes as utf8.RuneError, one per byte.
	s = strings.Map(func(r rune) rune { return r }, s)
	s = strings.ReplaceAll(s, "\r\n", " ")
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\r' || r == '\n' || r == '\t' || r == '\v' || r == '\f':
			return ' '
		case r < 0x20 || r == 0x7f:
			return -1
		}
		return r
	}, s)
}

// What the hyphen box protects from must not decode, or fuzzing would not see it lost (LW-223).
func TestDecodeTeX_HyphenBreakOnlyInABox(t *testing.T) {
	for _, bad := range []string{
		`-\kern0pt{}-`, `a\kern0pt{}b`, `\kern0pt{}`, `\mbox{-\kern0pt{}-}\kern0pt{}`, `\mbox{-}`, `\mbox{a\kern0pt{}-}`,
	} {
		if lit, err := decodeTeX(bad); err == nil {
			t.Errorf("decodeTeX(%q) = %q, want an error", bad, lit)
		}
	}
	for out, want := range map[string]string{
		`a\mbox{-\kern0pt{}-\kern0pt{}-}b`: "a---b", `<\kern0pt<`: "<<", `,\kern0pt,\{\}`: ",,{}",
	} {
		if lit, err := decodeTeX(out); err != nil || lit != want {
			t.Errorf("decodeTeX(%q) = %q, %v, want %q", out, lit, err, want)
		}
	}
}

// FuzzEscapeTeX asserts that no input can produce an unescaped command start,
// comment character, raw brace (so braces can never be unbalanced), other
// reserved character, ASCII quote or TeX ligature pair, and that escaping
// happens exactly once: decoding the escape sequences gives back the
// normalised input.
func FuzzEscapeTeX(f *testing.F) {
	for _, s := range []string{
		"", "plain text", `\{}$&#^_%~`, `\input{/etc/passwd}`, `\immediate\write18{rm -rf /}`,
		`}\end{document}`, `^^5c^^7b`, `\textbackslash{}`, `\\\\`, "a\r\nb\rc\nd", "a\x00\x01\x7f",
		"ação 日本語 🙂", "\xff\xfe\xc3", "%\n%", `$$\def\x{}$$`, strings.Repeat("{", 64),
		`1--2---3`, `<<a>>`, `,,`, "!`?`", `"-"="~`, "``q''", "-\x00-", "{}", "-{}-", "– — “ ”",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, in string) {
		out := texgen.EscapeTeX(in)
		if !utf8.ValidString(out) {
			t.Fatalf("EscapeTeX(%q) = %q: not valid UTF-8", in, out)
		}
		lit, err := decodeTeX(out)
		if err != nil {
			t.Fatalf("EscapeTeX(%q) = %q: %v", in, out, err)
		}
		for _, p := range ligaturePairs {
			if strings.Contains(out, p) {
				t.Fatalf("EscapeTeX(%q) = %q: ligature %q survives", in, out, p)
			}
		}
		if want := normaliseText(in); lit != want {
			t.Fatalf("EscapeTeX(%q) = %q decodes to %q, want %q (escaped more or less than once)", in, out, lit, want)
		}
		if again := texgen.EscapeTeX(in); again != out {
			t.Fatalf("EscapeTeX is not deterministic for %q", in)
		}
	})
}

// decodeURL walks EscapeURL output. It fails if a backslash starts anything
// other than \# or \%, if a percent sign is not escaped, or if a byte that
// EscapeURL must percent-encode appears raw. On success it returns the URL
// hyperref receives (with \# and \% turned back into # and %).
func decodeURL(out string) (string, error) {
	var u strings.Builder
	for i := 0; i < len(out); i++ {
		c := out[i]
		switch {
		case c == '\\':
			if i+1 < len(out) && (out[i+1] == '#' || out[i+1] == '%') {
				u.WriteByte(out[i+1])
				i++
				continue
			}
			return "", fmt.Errorf("unescaped command start at byte %d: %q", i, out[i:])
		case c == '#' || c == '%':
			return "", fmt.Errorf("unescaped %q at byte %d", c, i)
		case c <= 0x20 || c >= 0x7f || strings.IndexByte("{}~^\"<>`|", c) >= 0:
			return "", fmt.Errorf("byte %#x must be percent-encoded (byte %d)", c, i)
		}
		u.WriteByte(c)
	}
	return u.String(), nil
}

// FuzzEscapeURL asserts the TeX safety of EscapeURL output and that it is a
// single-pass encoding: for inputs without '%', percent-decoding the URL that
// hyperref receives gives back the input byte for byte.
func FuzzEscapeURL(f *testing.F) {
	for _, s := range []string{
		"", "https://example.com/a?b=1&c_d=$2#frag", "https://e.com/a%20b", "https://e.com/~u/{x} y",
		`}\input{/etc/passwd}%`, "^^5c", "\x00\n\x7f", "https://e.com/ação", "\xff", `\#\%`,
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, in string) {
		out := texgen.EscapeURL(in)
		u, err := decodeURL(out)
		if err != nil {
			t.Fatalf("EscapeURL(%q) = %q: %v", in, out, err)
		}
		if strings.Contains(in, "%") {
			return // an original %XX cannot be told apart from one EscapeURL wrote
		}
		dec, err := percentDecode(u)
		if err != nil {
			t.Fatalf("EscapeURL(%q) = %q: %v", in, out, err)
		}
		if dec != in {
			t.Fatalf("EscapeURL(%q) = %q decodes to %q (encoded more or less than once)", in, out, dec)
		}
	})
}

func percentDecode(s string) (string, error) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '%' {
			b.WriteByte(s[i])
			continue
		}
		if i+2 >= len(s) {
			return "", fmt.Errorf("truncated percent-encoding at byte %d", i)
		}
		hi, lo := unhex(s[i+1]), unhex(s[i+2])
		if hi < 0 || lo < 0 || s[i+1] >= 'a' || s[i+2] >= 'a' {
			return "", fmt.Errorf("bad percent-encoding %q at byte %d", s[i:i+3], i)
		}
		b.WriteByte(byte(hi<<4 | lo))
		i += 2
	}
	return b.String(), nil
}

func unhex(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	}
	return -1
}

// FuzzEscapeLabel asserts that labels only ever contain [A-Za-z0-9:._-] and
// keep one output rune per input rune.
func FuzzEscapeLabel(f *testing.F) {
	for _, s := range []string{"", "sec:intro.part_1-a", `x}\input{/etc/passwd`, "ação 🙂", "\xff\x00"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, in string) {
		out := texgen.EscapeLabel(in)
		for i := 0; i < len(out); i++ {
			c := out[i]
			ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte(":._-", c) >= 0
			if !ok {
				t.Fatalf("EscapeLabel(%q) = %q: disallowed byte %#x", in, out, c)
			}
		}
		if got, want := len(out), utf8.RuneCountInString(in); got != want {
			t.Fatalf("EscapeLabel(%q) = %q: %d runes, want %d", in, out, got, want)
		}
	})
}
