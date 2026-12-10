package preflight

import (
	"reflect"
	"strings"
	"sync"
	"testing"
)

func checkEng(engine, src string) []PreFlightDiagnostic {
	return EngineCompatRule{}.Check(Input{EngineID: engine, FilePath: "preambles/custom.tex", Source: src})
}

type engHit struct {
	line, col int
	msgPart   string
}

func assertEng(t *testing.T, got []PreFlightDiagnostic, want []engHit) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d diagnostics, want %d: %+v", len(got), len(want), got)
	}
	for i, w := range want {
		g := got[i]
		if g.RuleCode != "PF-ENG-001" || g.Severity != SeverityError || g.FilePath != "preambles/custom.tex" {
			t.Errorf("[%d] header = %q %q %q", i, g.RuleCode, g.Severity, g.FilePath)
		}
		if g.Line != w.line || g.Column != w.col {
			t.Errorf("[%d] position = %d:%d, want %d:%d (%s)", i, g.Line, g.Column, w.line, w.col, g.Message)
		}
		if !strings.Contains(g.Message, w.msgPart) {
			t.Errorf("[%d] message %q does not contain %q", i, g.Message, w.msgPart)
		}
	}
}

func TestEngineCompatRule_Code(t *testing.T) {
	var r Rule = EngineCompatRule{}
	if r.Code() != "PF-ENG-001" {
		t.Fatalf("Code() = %q", r.Code())
	}
}

// fontspecPreamble is the acceptance fixture: fontspec, \setmainfont and
// \directlua.
const fontspecPreamble = "\\documentclass{book}\n" +
	"\\usepackage{fontspec}\n" +
	"\\setmainfont{TeX Gyre Pagella}\n" +
	"  \\setsansfont{Inter}\\setmonofont{Fira Mono}\n" +
	"\\directlua{tex.print('x')}\n" +
	"\\usepackage[final]{luacode}\n" +
	"\\RequirePackage{xcolor,fontspec}\n"

func TestEngineCompatRule_PDFLaTeX_FontspecFamily(t *testing.T) {
	t.Parallel()
	got := checkEng("pdflatex", fontspecPreamble)
	assertEng(t, got, []engHit{
		{2, 1, "fontspec"},
		{3, 1, `\setmainfont`},
		{4, 3, `\setsansfont`},
		{4, 22, `\setmonofont`},
		{5, 1, `\directlua`},
		{6, 1, "luacode"},
		{7, 1, "fontspec"},
	})
	for _, d := range got {
		if d.Suggestion == "" {
			t.Errorf("missing suggestion: %+v", d)
		}
	}
}

func TestEngineCompatRule_UnicodeEngines_AcceptFontspec(t *testing.T) {
	t.Parallel()
	for _, eng := range []string{"lualatex", "xelatex", ""} {
		if got := checkEng(eng, fontspecPreamble); got != nil {
			t.Errorf("%q: got %+v, want nil", eng, got)
		}
	}
}

func TestEngineCompatRule_UnicodeEngines_Encodings(t *testing.T) {
	t.Parallel()
	src := "\\documentclass{book}\n" +
		"\\usepackage[utf8]{inputenc}\n" +
		"\\usepackage[T1]{fontenc}\n" +
		"\\usepackage{fontenc}\n" +
		"\\usepackage[TU]{fontenc}\n" +
		"\\usepackage [LGR, T1] % note\n {fontenc}\n" +
		"\\usepackage{inputenc}\n"
	for _, eng := range []string{"lualatex", "xelatex"} {
		got := checkEng(eng, src)
		assertEng(t, got, []engHit{
			{2, 1, "inputenc"},
			{3, 1, "fontenc"},
			{4, 1, "fontenc"},
			{6, 1, "fontenc"},
			{8, 1, "inputenc"},
		})
		for _, d := range got {
			if d.Suggestion != "remove: fontspec handles encoding" {
				t.Errorf("%s: suggestion = %q", eng, d.Suggestion)
			}
		}
	}
	if got := checkEng("pdflatex", src); got != nil {
		t.Errorf("pdflatex: got %+v, want nil", got)
	}
}

func TestEngineCompatRule_CommentsIgnored(t *testing.T) {
	t.Parallel()
	src := "% \\usepackage[utf8]{inputenc}\n" +
		"\\documentclass{book} % \\usepackage[T1]{fontenc}\n" +
		"%\\usepackage{fontspec}\\setmainfont{X}\\directlua{}\n" +
		"% 中文 😀\n" +
		"\\usepackage{xcolor} % \\RequirePackage{inputenc}\n"
	for _, eng := range []string{"pdflatex", "lualatex", "xelatex"} {
		if got := checkEng(eng, src); got != nil {
			t.Errorf("%s: got %+v, want nil", eng, got)
		}
	}
}

func TestEngineCompatRule_NotMatched(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"escaped percent is not a comment start but text": `50\% \usepackage{xcolor}`,
		"package name not literal":                        `\usepackage{\pkg}`,
		"missing argument":                                `\usepackage`,
		"two line breaks end the argument search":         "\\usepackage\n\n{fontspec}",
		"similar names":                                   `\usepackage{fontspecx}\setmainfontx{}\directluax`,
		"unterminated options":                            `\usepackage[utf8`,
	}
	for name, src := range cases {
		for _, eng := range []string{"pdflatex", "lualatex"} {
			if got := checkEng(eng, src); got != nil {
				t.Errorf("%s / %s: got %+v, want nil", name, eng, got)
			}
		}
	}
}

func TestEngineCompatRule_OptionsWithBraces(t *testing.T) {
	t.Parallel()
	got := checkEng("pdflatex", `\usepackage[opt={a,b]}]{luacode}`)
	assertEng(t, got, []engHit{{1, 1, "luacode"}})
}

func TestEngineCompatRule_UnknownEngine(t *testing.T) {
	t.Parallel()
	for _, eng := range []string{"context", "LuaLaTeX", "pdftex"} {
		got := checkEng(eng, fontspecPreamble+"中")
		if len(got) != 1 {
			t.Fatalf("%q: got %d diagnostics, want 1: %+v", eng, len(got), got)
		}
		d := got[0]
		if d.RuleCode != "PF-ENG-001" || d.Severity != SeverityError || d.Line != 0 || d.Column != 0 ||
			!strings.HasPrefix(d.Message, "unknown engine") {
			t.Errorf("%q: got %+v", eng, d)
		}
	}
}

// TestEngineCompatRule_PDFLaTeX_UnsetCharacters covers the reviewer note on
// PR #7: EscapeTeX passes CJK and emoji through, and pdflatex stops on them
// with a fatal error, so PF-ENG-001 rejects them first.
func TestEngineCompatRule_PDFLaTeX_UnsetCharacters(t *testing.T) {
	t.Parallel()
	src := "Olá, ação — “aspas” €, ♪ and Ελληνικά are fine.\n" + // line 1: nothing
		"He said 你好 to 世界.\n" + // line 2: one diagnostic at 你
		"Party 😀🎉 time\n" + // line 3: one at 😀
		"\\textbf{😀} ok ❤️\n" + // line 4: 😀 at col 9
		"% 中文 in a comment\n" + // line 5: ignored
		"\\begin{verbatim}\nカタカナ\n\\end{verbatim}\n" + // line 7: verbatim is still typeset
		"x 😀 y ✓\n" // line 9: one per line; columns after an emoji count 2
	got := checkEng("pdflatex", src)
	assertEng(t, got, []engHit{
		{2, 9, "U+4F60"},
		{3, 7, "U+1F600"},
		{4, 9, "U+1F600"},
		{7, 1, "U+30AB"},
		{9, 3, "U+1F600"},
	})
	for _, d := range got {
		if !strings.Contains(d.Message, "pdflatex") || d.Suggestion == "" {
			t.Errorf("got %+v", d)
		}
	}
	for _, eng := range []string{"lualatex", "xelatex"} {
		if got := checkEng(eng, src); got != nil {
			t.Errorf("%s: got %+v, want nil", eng, got)
		}
	}
}

func TestEngineCompatRule_LineEndings(t *testing.T) {
	t.Parallel()
	src := "a\r\n\\usepackage{fontspec}\rb 中\n"
	assertEng(t, checkEng("pdflatex", src), []engHit{
		{2, 1, "fontspec"},
		{3, 3, "U+4E2D"},
	})
}

func TestEngineCompatRule_InvalidUTF8(t *testing.T) {
	t.Parallel()
	src := "\xff\xfe 中"
	assertEng(t, checkEng("pdflatex", src), []engHit{{1, 4, "U+4E2D"}})
}

func TestEngineCompatRule_CleanIsNil(t *testing.T) {
	t.Parallel()
	for _, eng := range []string{"pdflatex", "lualatex", "xelatex"} {
		if got := checkEng(eng, ""); got != nil {
			t.Errorf("%s empty: %+v", eng, got)
		}
		if got := checkEng(eng, "\\documentclass{book}\n\\usepackage{microtype}\n"); got != nil {
			t.Errorf("%s: %+v", eng, got)
		}
	}
}

func TestEngineCompatRule_DeterministicAndConcurrent(t *testing.T) {
	t.Parallel()
	src := fontspecPreamble + "\\usepackage[T1]{fontenc}\n中 😀\n"
	want := checkEng("pdflatex", src)
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			eng := []string{"pdflatex", "lualatex", "xelatex"}[i%3]
			got := checkEng(eng, src)
			if eng == "pdflatex" && !reflect.DeepEqual(got, want) {
				t.Errorf("run %d differs", i)
			}
		}(i)
	}
	wg.Wait()
}
