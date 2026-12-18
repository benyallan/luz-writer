package texgen_test

import (
	"flag"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/benyallan/luz-writer/internal/compiler/texgen"
)

func TestEscapeTeX(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   string
		want string
	}{
		// Each of the 10 reserved characters on its own.
		{"backslash", `\`, `\textbackslash{}`},
		{"open brace", `{`, `\{`},
		{"close brace", `}`, `\}`},
		{"dollar", `$`, `\$`},
		{"ampersand", `&`, `\&`},
		{"hash", `#`, `\#`},
		{"caret", `^`, `\textasciicircum{}`},
		{"underscore", `_`, `\_`},
		{"percent", `%`, `\%`},
		{"tilde", `~`, `\textasciitilde{}`},
		{"all reserved in a row", `\{}$&#^_%~`,
			`\textbackslash{}\{\}\$\&\#\textasciicircum{}\_\%\textasciitilde{}`},

		// Plain and mixed text.
		{"empty", ``, ``},
		{"plain ascii untouched", `Hello, world! (1+1=2) [ok] <a>`, `Hello, world! (1+1=2) [ok] <a>`},
		{"mixed sentence", `Save 50% & pay $10 for item #3_a`, `Save 50\% \& pay \$10 for item \#3\_a`},
		{"math looking text", `x^2 + y_1 = {z}`, `x\textasciicircum{}2 + y\_1 = \{z\}`},
		{"unicode untouched", `Ação — “citação” 日本語 🙂 ç`, `Ação — “citação” 日本語 🙂 ç`},
		{"unicode next to reserved", `ä&ö`, `ä\&ö`},

		// Injection attempts become harmless literals.
		{"input injection", `\input{/etc/passwd}`, `\textbackslash{}input\{/etc/passwd\}`},
		{"write18 injection", `\immediate\write18{rm -rf /}`,
			`\textbackslash{}immediate\textbackslash{}write18\{rm -rf /\}`},
		{"group breakout", `}\end{document}`, `\}\textbackslash{}end\{document\}`},
		{"comment injection", `text% rest`, `text\% rest`},
		{"catcode hex notation", `^^5cinput`, `\textasciicircum{}\textasciicircum{}5cinput`},
		{"math mode breakout", `$\def\x{}$`, `\$\textbackslash{}def\textbackslash{}x\{\}\$`},

		// Single pass: escape sequences in the input are escaped literally, once.
		{"already escaped hash", `\#`, `\textbackslash{}\#`},
		{"textbackslash literal", `\textbackslash{}`, `\textbackslash{}textbackslash\{\}`},
		{"double backslash", `\\`, `\textbackslash{}\textbackslash{}`},

		// Control characters.
		{"LF becomes space", "a\nb", "a b"},
		{"CRLF becomes one space", "a\r\nb", "a b"},
		{"lone CR becomes space", "a\rb", "a b"},
		{"CR CR LF", "a\r\r\nb", "a  b"},
		{"trailing CR", "a\r", "a "},
		{"blank line cannot force par", "a\n\nb", "a  b"},
		{"tab becomes space", "a\tb", "a b"},
		{"form feed becomes space", "a\fb", "a b"},
		{"vertical tab becomes space", "a\vb", "a b"},
		{"NUL stripped", "a\x00b", "ab"},
		{"other C0 stripped", "a\x01\x07\x1b\x1fb", "ab"},
		{"DEL stripped", "a\x7fb", "ab"},
		{"only controls", "\x00\x01\x02", ""},

		// D-18: ASCII quotes become literal glyph commands (no babel shorthand,
		// no '' or `` ligature).
		{"double quote", `"`, `\textquotedbl{}`},
		{"single quote", `'`, `\textquotesingle{}`},
		{"backtick", "`", `\textasciigrave{}`},
		{"quoted word", `"quote" 'x'`, `\textquotedbl{}quote\textquotedbl{} \textquotesingle{}x\textquotesingle{}`},
		{"TeX style quotes", "``a''", `\textasciigrave{}\textasciigrave{}a\textquotesingle{}\textquotesingle{}`},
		{"babel brazilian shorthand", `"-x`, `\textquotedbl{}-x`},

		// D-18 (amended): ligature pairs are broken with \kern0pt.
		{"en dash ligature", `1--2`, `1\mbox{-\kern0pt{}-}2`},
		{"single hyphen stays bare", `a-b -`, `a-b -`},
		{"run at both ends", `--x--`, `\mbox{-\kern0pt{}-}x\mbox{-\kern0pt{}-}`},
		{"spaced hyphens are no run", "- -\n-", `- - -`},
		{"four hyphens one box", `----`, `\mbox{-\kern0pt{}-\kern0pt{}-\kern0pt{}-}`},
		{"removed control inside a run", "-\x01-\x7f-", `\mbox{-\kern0pt{}-\kern0pt{}-}`},
		{"em dash ligature", `a---b`, `a\mbox{-\kern0pt{}-\kern0pt{}-}b`},
		{"single hyphen untouched", `well-known`, `well-known`},
		{"guillemet open", `<<x`, `<\kern0pt<x`},
		{"guillemet close", `x>>`, `x>\kern0pt>`},
		{"triple angle", `<<<`, `<\kern0pt<\kern0pt<`},
		{"low quote ligature", `a,,b`, `a,\kern0pt,b`},
		{"spanish exclamation", "!`", `!\kern0pt\textasciigrave{}`},
		{"spanish question", "?`", `?\kern0pt\textasciigrave{}`},
		{"mixed pair not a ligature", `-<>,`, `-<>,`},
		{"pair split by space", `- -`, `- -`},
		{"pair joined by stripped control", "-\x00-", `\mbox{-\kern0pt{}-}`},
		{"pair split by line break", "-\n-", `- -`},
		{"unicode dashes and quotes untouched", `– — “ ” ‘ ’ « »`, `– — “ ” ‘ ’ « »`},

		// Invalid UTF-8 is replaced, never passed through.
		{"invalid utf8 byte", "a\xffb", "a�b"},
		{"truncated utf8", "a\xc3", "a�"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := texgen.EscapeTeX(tt.in); got != tt.want {
				t.Errorf("EscapeTeX(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestEscapeTeX_ReservedCharactersNeverSurviveRaw(t *testing.T) {
	t.Parallel()
	const reserved = `\{}$&#^_%~`
	for _, c := range reserved {
		in := "a" + string(c) + "b"
		got := texgen.EscapeTeX(in)
		if err := checkTeXSafe(got); err != nil {
			t.Errorf("EscapeTeX(%q) = %q: %v", in, got, err)
		}
	}
}

func TestEscapeURL(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"empty", ``, ``},
		{"plain url untouched", `https://example.com/path/to/page.html`, `https://example.com/path/to/page.html`},
		{"query keeps & = _ and $", `https://e.com/?a=1&b_c=$2`, `https://e.com/?a=1&b_c=$2`},
		{"fragment hash escaped", `https://e.com/page#sec-2`, `https://e.com/page\#sec-2`},
		{"existing percent-encoding kept", `https://e.com/a%20b`, `https://e.com/a\%20b`},
		{"space percent-encoded", `https://e.com/a b`, `https://e.com/a\%20b`},
		{"tilde percent-encoded", `https://e.com/~user`, `https://e.com/\%7Euser`},
		{"backslash percent-encoded", `https://e.com/a\b`, `https://e.com/a\%5Cb`},
		{"braces percent-encoded", `https://e.com/{x}`, `https://e.com/\%7Bx\%7D`},
		{"caret percent-encoded", `https://e.com/^^5c`, `https://e.com/\%5E\%5E5c`},
		{"rfc3986 disallowed", "\"<>`|", `\%22\%3C\%3E\%60\%7C`},
		{"control bytes encoded", "a\nb\tc\x00d\x7f", `a\%0Ab\%09c\%00d\%7F`},
		{"non-ascii utf8 bytes encoded", `https://e.com/ação`, `https://e.com/a\%C3\%A7\%C3\%A3o`},
		{"invalid utf8 byte encoded", "a\xffb", `a\%FFb`},
		{"injection attempt", `https://e.com/}\input{/etc/passwd}%`,
			`https://e.com/\%7D\%5Cinput\%7B/etc/passwd\%7D\%`},
		{"single pass: escaped hash input", `\#`, `\%5C\#`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := texgen.EscapeURL(tt.in); got != tt.want {
				t.Errorf("EscapeURL(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestEscapeLabel(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"empty", ``, ``},
		{"ulid untouched", `01HZY3K8Q4X0V5N6M7P8R9S0TA`, `01HZY3K8Q4X0V5N6M7P8R9S0TA`},
		{"all allowed punctuation", `sec:intro.part_1-a`, `sec:intro.part_1-a`},
		{"space replaced", `my anchor`, `my-anchor`},
		{"reserved replaced", `a\b{c}#d%e`, `a-b-c--d-e`},
		{"injection attempt", `x}\input{/etc/passwd`, `x--input--etc-passwd`},
		{"comma and equals replaced", `a,b=c`, `a-b-c`},
		{"unicode rune is one dash", `ação`, `a--o`},
		{"emoji is one dash", `a🙂b`, `a-b`},
		{"invalid utf8 byte is one dash", "a\xffb", `a-b`},
		{"control chars replaced", "a\nb\x00c", `a-b-c`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := texgen.EscapeLabel(tt.in); got != tt.want {
				t.Errorf("EscapeLabel(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestEscape_Deterministic(t *testing.T) {
	t.Parallel()
	in := strings.Repeat("a\\{}$&#^_%~ é\r\n\x00", 50)
	first := [3]string{texgen.EscapeTeX(in), texgen.EscapeURL(in), texgen.EscapeLabel(in)}
	for range 20 {
		got := [3]string{texgen.EscapeTeX(in), texgen.EscapeURL(in), texgen.EscapeLabel(in)}
		if got != first {
			t.Fatalf("escape output is not deterministic")
		}
	}
}

// ligatureGoldenInputs are author strings for the D-18 golden file: TeX input
// ligatures, babel shorthands and the Unicode punctuation that must survive.
var ligatureGoldenInputs = []string{
	`Páginas 10--20 e 1990---2000.`,
	`Ele disse: "sim" -- e 'não'.`,
	"``citação à moda TeX''",
	`"-, "=, "~, "| e "" (atalhos do babel brazilian)`,
	`<<guillemets>> e ,,aspas baixas`,
	"¡Hola! !`Qué? ?`Por qué?",
	`Já tipografado: “aspas”, ‘simples’, – e —, «assim».`,
	"-\x00- e -\n-",
	`\{}$&#^_%~ com "aspas" e --`,
}

// TestEscapeTeX_LigaturesGolden pins EscapeTeX output for D-18 inputs in
// testdata/escape/ligatures.golden (one "in"/"out" pair per input). Rewrite it
// with go test -run LigaturesGolden -update and review the diff.
func TestEscapeTeX_LigaturesGolden(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	for _, in := range ligatureGoldenInputs {
		out := texgen.EscapeTeX(in)
		if err := checkTeXSafe(out); err != nil {
			t.Errorf("EscapeTeX(%q) = %q: %v", in, out, err)
		}
		b.WriteString("in:  " + strconv.Quote(in) + "\n")
		b.WriteString("out: " + out + "\n\n")
	}
	got := b.String()
	path := filepath.Join("testdata", "escape", "ligatures.golden")
	if f := flag.Lookup("update"); f != nil && f.Value.String() == "true" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden (run with -update to create): %v", err)
	}
	if got != string(want) {
		t.Errorf("output differs from %s\n got: %q\nwant: %q", path, got, want)
	}
}
