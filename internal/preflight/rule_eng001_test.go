package preflight

import (
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/benyallan/luz-writer/internal/compiler/engines"
	"github.com/benyallan/luz-writer/internal/compiler/solver"
	"github.com/benyallan/luz-writer/internal/domain/workspace"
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
	for _, eng := range []string{"lualatex", ""} {
		if got := checkEng(eng, fontspecPreamble); got != nil {
			t.Errorf("%q: got %+v, want nil", eng, got)
		}
	}
	// xelatex loads the fonts but has no Lua.
	assertEng(t, checkEng("xelatex", fontspecPreamble), []engHit{{5, 1, `\directlua`}, {6, 1, "luacode"}})
}

// D-34: each construct is an error only on the engines that lack what it needs, and the suggestion
// names only engines that have it.
func TestEngineCompatRule_MissingCapability(t *testing.T) {
	t.Parallel()
	const fonts, lua = "use lualatex or xelatex, or remove ", "use lualatex, or remove "
	cases := []struct{ src, what, suggestion string }{
		{`\usepackage{fontspec}`, "fontspec", fonts},
		{`\usepackage{unicode-math}`, "unicode-math", fonts},
		{`\RequirePackage[math-style=ISO]{unicode-math}`, "unicode-math", fonts},
		{`\usepackage{xcolor, polyglossia}`, "polyglossia", fonts},
		{`\fontspec{Inter}`, `\fontspec`, fonts},
		{`\newfontfamily\greek{GFS Didot}`, `\newfontfamily`, fonts},
		{`\setmainfont{Inter}`, `\setmainfont`, fonts},
		{`\usepackage{luacode}`, "luacode", lua},
		{`\directlua{x()}`, `\directlua`, lua},
		{"\\begin{luacode}\nx()\n\\end{luacode}", `\begin{luacode}`, lua},
		{"\\begin{luacode*}\nx()\n\\end{luacode*}", `\begin{luacode*}`, lua},
	}
	for _, c := range cases {
		for _, eng := range []string{"pdflatex", "xelatex", "lualatex"} {
			got := checkEng(eng, c.src)
			if eng == "lualatex" || eng == "xelatex" && c.suggestion == fonts {
				if got != nil {
					t.Errorf("%s / %q: got %+v, want nil", eng, c.src, got)
				}
				continue
			}
			assertEng(t, got, []engHit{{1, 1, c.what + " needs"}})
			if len(got) == 1 && (got[0].Suggestion != c.suggestion+c.what || !strings.Contains(got[0].Message, eng)) {
				t.Errorf("%s / %q: got %+v", eng, c.src, got[0])
			}
		}
		hidden := "% " + strings.ReplaceAll(c.src, "\n", "\n% ") +
			"\n\\begin{verbatim}\n" + c.src + "\n\\end{verbatim}\n" +
			"\\begin{comment}\n" + c.src + "\n\\end{comment}\n"
		if !strings.Contains(c.src, "\n") {
			hidden += `\verb|` + c.src + `|`
		}
		for _, eng := range []string{"pdflatex", "xelatex"} {
			if got := checkEng(eng, hidden); got != nil {
				t.Errorf("%s: %q is not run, got %+v", eng, hidden, got)
			}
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

// cjkutf8Doc and newunicodecharDoc compile with
// `pdflatex -no-shell-escape -halt-on-error` (review F1 on PR #56).
const cjkutf8Doc = "\\documentclass{article}\\usepackage{CJKutf8}\n" +
	"\\begin{document}\\begin{CJK}{UTF8}{gbsn}中文\\end{CJK}\\end{document}\n"

const newunicodecharDoc = "\\documentclass{article}\\usepackage{pifont,newunicodechar}\n" +
	"\\newunicodechar{★}{\\ding{72}}\n" +
	"\\DeclareUnicodeCharacter{2764}{\\ding{164}}\n" +
	"\\begin{document}\n★ and ❤ ok 〈b〉\n\\end{document}\n"

func TestEngineCompatRule_PDFLaTeX_CJKPackagesSkipCharacterCheck(t *testing.T) {
	t.Parallel()
	for _, src := range []string{
		cjkutf8Doc,
		strings.Replace(cjkutf8Doc, "{CJKutf8}", "{CJK}", 1),
		strings.Replace(cjkutf8Doc, `\usepackage{CJKutf8}`, `\RequirePackage[ ]{xcolor, CJKutf8}`, 1),
	} {
		if got := checkEng("pdflatex", src); got != nil {
			t.Errorf("got %+v, want nil for %q", got, src)
		}
	}
	// The package skips the check even outside a CJK environment; without
	// it, or with the load commented out, the text is flagged.
	bare := "\\begin{document}中文\\end{document}\n"
	if got := checkEng("pdflatex", "\\usepackage{CJKutf8}\n"+bare); got != nil {
		t.Errorf("with package: got %+v", got)
	}
	assertEng(t, checkEng("pdflatex", bare), []engHit{{1, 17, "U+4E2D"}})
	assertEng(t, checkEng("pdflatex", "% \\usepackage{CJKutf8}\n"+bare), []engHit{{2, 17, "U+4E2D"}})
}

// TestEngineCompatRule_PDFLaTeX_CJKEnvironmentBodyExempt covers a body file
// checked on its own: the CJK environment is exempt even when the package
// is loaded elsewhere (the preamble), and only its body is.
func TestEngineCompatRule_PDFLaTeX_CJKEnvironmentBodyExempt(t *testing.T) {
	t.Parallel()
	src := "\\begin{CJK}{UTF8}{gbsn}中文\n\\begin{CJK*}{UTF8}{gbsn}日本\\end{CJK*}\nれ\\end{CJK}\n" +
		"\\end{CJK} after 中\n" // a stray \end does not go negative
	assertEng(t, checkEng("pdflatex", src), []engHit{{4, 17, "U+4E2D"}})
}

func TestEngineCompatRule_PDFLaTeX_DeclaredCharactersExempt(t *testing.T) {
	t.Parallel()
	if got := checkEng("pdflatex", newunicodecharDoc); got != nil {
		t.Fatalf("got %+v, want nil", got)
	}
	// Only the declared characters are exempt.
	src := newunicodecharDoc + "★ ⭐\n"
	assertEng(t, checkEng("pdflatex", src), []engHit{{7, 3, "U+2B50"}})
	// A declaration after the use still exempts it.
	late := "★\n\\newunicodechar{★}{x}\n"
	if got := checkEng("pdflatex", late); got != nil {
		t.Errorf("late declaration: got %+v", got)
	}
	// Malformed declarations exempt nothing.
	for _, bad := range []string{
		"\\DeclareUnicodeCharacter{zz}{x} ❤\n",
		"\\DeclareUnicodeCharacter{\\x}{x} ❤\n",
		"\\newunicodechar\\x{y} ❤\n",
	} {
		if got := checkEng("pdflatex", bad); len(got) != 1 {
			t.Errorf("%q: got %+v, want one diagnostic", bad, got)
		}
	}
}

func TestEngineCompatRule_PDFLaTeX_KernelAngleBrackets(t *testing.T) {
	t.Parallel()
	if got := checkEng("pdflatex", "a 〈b〉 c\n"); got != nil {
		t.Errorf("got %+v, want nil", got)
	}
	assertEng(t, checkEng("pdflatex", "〈「b」〉\n"), []engHit{{1, 2, "U+300C"}})
}

func TestEngineCompatRule_PDFLaTeX_CommentEnvironmentIgnored(t *testing.T) {
	t.Parallel()
	src := "\\begin{comment}\n中文 😀\n\\end{comment}\n" +
		"\\begin {comment} 中\\end{comment}\n" +
		"after 中\n"
	assertEng(t, checkEng("pdflatex", src), []engHit{{5, 7, "U+4E2D"}})
}

// The preamble that the solver writes for an engine never uses what that engine lacks.
func TestEngineCompatRule_SolverOutputIsClean(t *testing.T) {
	t.Parallel()
	cat := solver.NewCatalog()
	if err := cat.Register(append(solver.CoreOptionsA(), solver.CoreOptionsB()...)...); err != nil {
		t.Fatal(err)
	}
	reg := engines.DefaultRegistry()
	forced := map[string]bool{}
	for _, id := range []string{
		solver.CoreXcolor, solver.CoreUlem, solver.CoreGraphicx, solver.CoreBooktabs,
		solver.CoreTabularx, solver.CoreHyperref, solver.CoreLuzMacros,
	} {
		forced[id] = true
	}
	for _, eng := range reg.All() {
		values := map[string]any{solver.CoreMicrotype: true, solver.CoreBabelID: "english"}
		if eng.Has(engines.CapOpenTypeFonts) {
			values[solver.CoreMainFontID] = "TeX Gyre Pagella"
		}
		res, err := solver.NewSolver(cat, reg).SolveWithPageGeometry(
			solver.SolveInput{EngineID: eng.ID, UserValues: values, Forced: forced, Mode: solver.Batch},
			workspace.NewDefaultPDFProfile("P", "PDF", "pdf", "C").PageGeometry)
		if err != nil {
			t.Fatalf("%s: %v", eng.ID, err)
		}
		if eng.Has(engines.CapOpenTypeFonts) != strings.Contains(res.PreambleTex, `\setmainfont`) {
			t.Fatalf("%s: fonts not as expected:\n%s", eng.ID, res.PreambleTex)
		}
		if got := checkEng(eng.ID, res.PreambleTex); got != nil {
			t.Errorf("%s: %+v\n%s", eng.ID, got, res.PreambleTex)
		}
	}
}

// LW-314: a preamble for several engines is judged by the branch that the engine runs.
func TestEngineCompatRule_EngineConditionals(t *testing.T) {
	t.Parallel()
	const uni, enc = `\usepackage{unicode-math}`, `\usepackage[utf8]{inputenc}`
	all := []string{"pdflatex", "xelatex", "lualatex"}
	cases := []struct {
		name, src string
		want      []string // the engines with one diagnostic; the others have none
	}{
		{"tutex", `\iftutex` + uni + `\fi`, nil},
		{"TUTeX with else", `\ifTUTeX` + uni + `\else` + enc + `\fi`, nil},
		{"wrong way round", `\iftutex` + enc + `\fi`, []string{"xelatex", "lualatex"}},
		{"wrong else", `\iftutex\else` + uni + `\fi`, []string{"pdflatex"}},
		{"pdftex", `\ifpdftex ` + enc + ` \else ` + uni + ` \fi`, nil},
		{"PDFTeX wrong", `\ifPDFTeX` + uni + `\fi`, []string{"pdflatex"}},
		{"xetex", `\ifxetex` + uni + `\fi\ifXeTeX` + uni + `\fi`, nil},
		{"luatex", `\ifluatex\directlua{x()}\fi\ifLuaTeX\usepackage{luacode}\fi`, nil},
		{"luatex else", `\ifluatex\else\directlua{x()}\fi`, []string{"pdflatex", "xelatex"}},
		{"unless", `\unless\ifpdftex` + uni + `\else` + enc + `\fi`, nil},
		{"after the end", `\iftutex\fi` + uni, []string{"pdflatex"}},
		{"nested", `\iftutex\ifnum1=1 a\else b\fi` + uni + `\fi`, nil},
		{"nested engines", `\ifpdftex` + enc + `\else\ifxetex` + uni + `\else\directlua{x()}\fi\fi`, nil},
		{"inside an undecided one", "\\ifdefined\\x\n\\iftutex" + uni + `\fi\fi`, nil},
		{"undecided", `\ifdefined\x` + uni + `\fi`, []string{"pdflatex"}},
		{"newif", "\\newif\\ifdraft\n\\iftutex\\ifdraft\\else\\fi" + uni + `\fi`, nil},
		{"newif of an engine name", `\newif \iftutex\iftutex` + uni + `\fi`, []string{"pdflatex"}},
		{"compared", `\ifx\iftutex\undefined` + uni + `\fi`, []string{"pdflatex"}},
		{"compared second", `\ifx\undefined\iftutex` + uni + `\fi`, []string{"pdflatex"}},
		{"defined", `\ifdefined\iftutex` + uni + `\fi`, []string{"pdflatex"}},
		{"let", `\let\ifx\iftutex\let\iftutex\x` + uni + `\fi`, []string{"pdflatex"}},
		{"let to it", `\let\x\iftutex` + uni + `\fi`, []string{"pdflatex"}},
		{"let to it with =", `\let\x = \iftutex` + uni + `\fi`, []string{"pdflatex"}},
		{"unknown \\if command", `\iftutex\ifdef{\x}{a}{b}` + uni + `\fi`, []string{"pdflatex"}},
		{"no end", `\iftutex` + uni, []string{"pdflatex"}},
		{"end in a comment", `\iftutex` + uni + "% \\fi", []string{"pdflatex"}},
		{"stray", `\else\fi` + uni, []string{"pdflatex"}},
		{"characters", `\iftutex 中\fi`, nil},
		{"characters that run", `\ifpdftex 中\fi`, []string{"pdflatex"}},
		{"CJK package in the other branch", `\iftutex\usepackage{CJKutf8}\fi 中`, []string{"pdflatex"}},
		{"after a check that it exists", `\ifx\iftutex\undefined\usepackage{iftex}\fi\iftutex` + uni + `\fi`, nil},
		{"in a macro", `\newcommand\x{\iftutex` + uni + `\fi}`, nil},
		{"class conditional before", `\makeatletter\if@twoside a\fi\iftutex` + uni + `\fi`, nil},
		{"loop", `\iftutex\loop\ifnum1=2 \repeat` + uni + `\fi`, nil},
		{"right after another", `\ifpdftex\iftutex` + uni + `\fi\fi`, nil},
		{"unknown \\if command in a macro", `\newcommand\y{\ifdef{\x}{a}{b}}\iftutex` + uni + `\fi`, nil},
		{"copy closed before", "\\let\\a\\iftrue\\a b\\fi\n\\iftutex" + uni + `\fi`, nil},
		// The meaning of the conditional is not certain.
		{"let to true", `\let\iftutex\iftrue \iftutex` + uni + `\fi`, []string{"pdflatex"}},
		{"def", `\def\iftutex{\iftrue}\iftutex` + uni + `\fi`, []string{"pdflatex"}},
		{"renewcommand", `\renewcommand{\iftutex}{\iftrue}\iftutex` + uni + `\fi`, []string{"pdflatex"}},
		{"renewcommand*", `\renewcommand*\iftutex{\relax}\iftutex` + uni + `\fi`, []string{"pdflatex"}},
		{"redefined later", `\iftutex` + uni + `\fi\let\iftutex\iftrue`, []string{"pdflatex"}},
		{"csname", `\expandafter\let\csname iftutex\endcsname\iftrue \iftutex` + uni + `\fi`, []string{"pdflatex"}},
		{"argument", `\foo\iftutex` + uni + `\fi`, []string{"pdflatex"}},
		{"second operand", `\expandafter\ifx\csname z\endcsname\iftutex` + uni + `\fi`, []string{"pdflatex"}},
		{"second operand, next line", "\\expandafter\\ifx\\csname z\\endcsname\n\\iftutex" + uni + `\fi`, []string{"pdflatex"}},
		{"second operand after a character", `\ifx a\iftutex` + uni + `\fi`, []string{"pdflatex"}},
		// Nor is its end.
		{"halves in two macros", `\newcommand{\a}{\iftutex}` + uni + `\newcommand{\b}{\fi}`, []string{"pdflatex"}},
		{"halves in two longer macros", `\newcommand\a{x\iftutex y}` + uni + `\newcommand\b{x\fi}`, []string{"pdflatex"}},
		{"else in a macro", `\ifpdftex\def\a{x\else y}` + uni + `\fi`, []string{"pdflatex"}},
		{"macro that opens", `\def\a{x\iffalse y}\ifpdftex\a z\else` + uni + `\fi\else\fi`, []string{"pdflatex"}},
		{"end in a macro", `\iftutex\def\a{x\fi}` + uni + `\fi`, []string{"pdflatex"}},
		{"unknown \\if command that has an end", `\iftutex\ifdef{\x}{a}{b}\fi` + uni + `\fi`, []string{"pdflatex"}},
		{"named inside", `\iftutex\let\a\ifx\fi` + uni + `\fi`, []string{"pdflatex"}},
		{"end named inside", `\iftutex\let\a\fi` + uni + `\fi`, []string{"pdflatex"}},
		{"copy", `\let\a\iffalse\ifpdftex\a z\else` + uni + `\fi\else\fi`, []string{"pdflatex"}},
		{"copy of a copy", "\\let\\a=\\fi\\let\\b=\\a\n\\iftutex\\b" + uni + `\fi`, []string{"pdflatex"}},
		{"verbatim inside", "\\iftutex\\begin{verbatim}\n\\fi\n\\end{verbatim}" + uni + `\fi`, []string{"pdflatex"}},
		{"comment inside", `\ifpdftex\begin{comment}\else\end{comment}` + uni + `\fi`, []string{"pdflatex"}},
		{"stray brace", `}\iftutex` + uni + `\fi`, []string{"pdflatex"}},
		{"argument split by a branch", `\usepackage\iftutex{fontspec}\else{unicode-math}\fi`, nil},
	}
	for _, c := range cases {
		for _, eng := range all {
			want := 0
			if slices.Contains(c.want, eng) {
				want = 1
			}
			if got := checkEng(eng, c.src); len(got) != want {
				t.Errorf("%s / %s: %d diagnostics, want %d: %+v", c.name, eng, len(got), want, got)
			}
		}
	}
}

// \directlua in a luacode environment is one problem, not two.
func TestEngineCompatRule_LuaInLuacode(t *testing.T) {
	t.Parallel()
	src := "\\begin{luacode}\n\\directlua{x()}\n\\end{luacode}\n\\directlua{y()}\n"
	assertEng(t, checkEng("xelatex", src), []engHit{{1, 1, "luacode"}, {4, 1, `\directlua`}})
}

// LW-156: `^^` notation in the arguments of \usepackage is read as TeX reads it. The expected names
// were checked with the three engines.
func TestPackageArgs_CaretNotation(t *testing.T) {
	const pdf, uni = "pdflatex", "lualatex"
	cases := []struct {
		src, engine string
		opts        string
		names       []string // nil: not literal
	}{
		{`{fonts^^70ec}`, pdf, "", []string{"fontspec"}},
		{`{^^66ontspec}`, uni, "", []string{"fontspec"}},
		{`{luz^^0}`, pdf, "", []string{"luzp"}},
		{`{luz^^5e^70}`, uni, "", []string{"luzp"}},
		{`{luz^^^^0070}`, uni, "", []string{"luzp"}},
		{`{luz^^^^0070}`, "xelatex", "", []string{"luzp"}},
		{`{luz^^^^0070}`, "", "", []string{"luzp"}},
		{`{luz^^^^0070}`, pdf, "", []string{"luz\x1e^0070"}},
		{`{a^^2cb}`, pdf, "", []string{"a", "b"}},
		{`{^^20a^^20,^^Ib}`, pdf, "", []string{"a", "b"}},
		{`^^20{a}`, pdf, "", []string{"a"}},
		{`^^5bT^^31^^5d^^20{fontenc}`, uni, "T1", []string{"fontenc"}},
		{`[{^^5d}]{a}`, uni, "{]}", []string{"a"}},
		{`{^^e9}`, uni, "", []string{"é"}},
		{`{^^c3^^a9}`, pdf, "", []string{"é"}},
		{`{^^c3^^a9}`, uni, "", []string{"Ã©"}},
		// An encoded line break is not the end of a line.
		{`{a^^J}`, uni, "", []string{"a\uFFFD"}},
		{`^^J{a}`, uni, "", nil},
		// Malformed or cut short.
		{`{luz^^}p}`, uni, "", []string{"luz=p"}},
		{`{luz^^zz}`, uni, "", []string{"luz:z"}},
		{`{luz^^7}`, uni, "", []string{"luzw"}},
		{"{luz^^\n}", uni, "", []string{"luz^^"}},
		{`{luz^^é}`, uni, "", []string{"luz^^é"}},
		{`{luz^p}`, uni, "", []string{"luz^p"}},
		{`{luz^^`, uni, "", nil},
		{`^^`, uni, "", nil},
	}
	for _, c := range cases {
		opts, names, ok := packageArgs(Lex(`\usepackage`+c.src), 1, c.engine)
		if ok != (c.names != nil) || opts != c.opts || !slices.Equal(names, c.names) {
			t.Errorf("%s on %q: got %q %q %v, want %q %q", c.src, c.engine, opts, names, ok, c.opts, c.names)
		}
	}
}

func TestEngineCompatRule_EncodedPackageNames(t *testing.T) {
	src := "\\usepackage{fonts^^70ec}\n\\usepackage{luaco^^64e}\n\\usepackage[T^^31]{font^^65nc}"
	assertEng(t, EngineCompatRule{}.Check(Input{EngineID: "pdflatex", FilePath: "preambles/custom.tex", Source: src}), []engHit{
		{1, 1, "fontspec needs OpenType fonts"},
		{2, 1, "luacode needs Lua"},
	})
	assertEng(t, EngineCompatRule{}.Check(Input{EngineID: "lualatex", FilePath: "preambles/custom.tex", Source: src}), []engHit{
		{3, 1, "fontenc with T1 encoding"},
	})
	// The bytes of 中 in a declaration, and an encoded CJK package.
	for _, src := range []string{"\\newunicodechar{^^e4^^b8^^ad}{x}\n中", "\\usepackage{CJ^^4butf8}\n中"} {
		assertEng(t, EngineCompatRule{}.Check(Input{EngineID: "pdflatex", FilePath: "preambles/custom.tex", Source: src}), nil)
	}
}
