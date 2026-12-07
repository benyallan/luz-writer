package preflight

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
)

type docPos struct{ line, col int }

func checkDoc(src string) []PreFlightDiagnostic {
	return DocumentBoundaryRule{}.Check(Input{EngineID: "lualatex", FilePath: "preambles/custom.tex", Source: src})
}

func positions(d []PreFlightDiagnostic) []docPos {
	var p []docPos
	for _, x := range d {
		p = append(p, docPos{x.Line, x.Column})
	}
	return p
}

func TestDocumentBoundaryRule_Code(t *testing.T) {
	var r Rule = DocumentBoundaryRule{}
	if r.Code() != "PF-DOC-006" {
		t.Fatalf("Code() = %q", r.Code())
	}
}

// TestDocumentBoundaryRule_Forbidden covers each construct of the card and
// of the reviewer's scope note: each one is exactly one error at the given
// position (1-based line, UTF-16 column).
func TestDocumentBoundaryRule_Forbidden(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		src  string
		want []docPos
		msg  string // substring of the message
	}{
		{"begin document", `\begin{document}`, []docPos{{1, 1}}, "`\\begin{document}`"},
		{"end document", "x\n  \\end{document}", []docPos{{2, 3}}, "`\\end{document}`"},
		{"begin document spaced", `\begin  {document}`, []docPos{{1, 1}}, "`\\begin{document}`"},
		{"document env name with spaces", `\begin{ document }`, []docPos{{1, 1}}, "document boundary"},
		{"documentclass", `\documentclass[a4paper]{article}`, []docPos{{1, 1}}, "`\\documentclass`"},
		{"documentstyle", `\documentstyle{article}`, []docPos{{1, 1}}, "`\\documentstyle`"},
		{"bare document macro", `\usepackage{x}\document`, []docPos{{1, 15}}, "`\\document`"},
		{"bare enddocument macro", `\enddocument`, []docPos{{1, 1}}, "`\\enddocument`"},
		{"begin enddocument", `\begin{enddocument}`, []docPos{{1, 1}}, "enddocument"},
		{"write18", `\write18{rm -rf x}`, []docPos{{1, 1}}, "`\\write18`"},
		{"immediate write18 is one error", `\immediate\write18{ls}`, []docPos{{1, 1}}, "`\\immediate``\\write18`"},
		{"immediate spaced write18", "\\immediate \\write 18 {ls}", []docPos{{1, 1}}, "immediate"},
		{"ShellEscape", `\ShellEscape{ls}`, []docPos{{1, 1}}, "`\\ShellEscape`"},
		{"DelayedShellEscape", `\DelayedShellEscape{ls}`, []docPos{{1, 1}}, "`\\DelayedShellEscape`"},
		{"directlua os.execute", `\directlua{os.execute("ls")}`, []docPos{{1, 12}}, "`osexecute`"},
		{"luacode io.popen", "\\begin{luacode}\nlocal f = io.popen('ls')\n\\end{luacode}", []docPos{{2, 11}}, "`iopopen`"},
		{"lua bracket form", `\directlua{os [ "execute" ] ("ls")}`, []docPos{{1, 12}}, "osexecute"},
		{"lua alias", `\directlua{local o = os; o.execute("ls")}`, []docPos{{1, 28}}, "`execute`"},
		{"lua os.spawn", `\directlua{os.spawn("ls")}`, []docPos{{1, 12}}, "osspawn"},
		{"csname write18", `\csname write18\endcsname{ls}`, []docPos{{1, 1}}, "`\\csname write18\\endcsname`"},
		{"csname write then 18", `\immediate\csname write\endcsname18{ls}`, []docPos{{1, 1}}, "`\\immediate``\\csname write\\endcsname18`"},
		{"csname documentclass", `\csname documentclass\endcsname{article}`, []docPos{{1, 1}}, "documentclass"},
		{"csname ShellEscape", `\csname ShellEscape\endcsname{ls}`, []docPos{{1, 1}}, "ShellEscape"},
		{"input pipe", `\input|"ls"`, []docPos{{1, 7}}, "`|`"},
		{"input braced pipe", `\input{|"ls"}`, []docPos{{1, 8}}, "`|`"},
		{"input quoted pipe", `\input"|ls"`, []docPos{{1, 8}}, "`|`"},
		{"openin pipe", `\immediate\openin3=|"ls"`, []docPos{{1, 20}}, "`|`"},
		{"openin pipe no equals", `\openin3 |ls`, []docPos{{1, 10}}, "`|`"},
		{"openout pipe", `\immediate\openout5=|"cat > x"`, []docPos{{1, 21}}, "`|`"},
		{"usepackage list pipe", `\usepackage{a,|ls}`, []docPos{{1, 15}}, "`|`"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := checkDoc(tc.src)
			if fmt.Sprint(positions(got)) != fmt.Sprint(tc.want) {
				t.Fatalf("positions = %v, want %v\n%+v", positions(got), tc.want, got)
			}
			for _, d := range got {
				if d.RuleCode != "PF-DOC-006" || d.Severity != SeverityError || d.FilePath != "preambles/custom.tex" || d.Suggestion == "" {
					t.Errorf("bad diagnostic %+v", d)
				}
				if !strings.Contains(d.Message, tc.msg) {
					t.Errorf("message %q does not contain %q", d.Message, tc.msg)
				}
			}
		})
	}
}

// TestDocumentBoundaryRule_Write18Notations covers every TeX <number>
// notation that makes the stream 18, each proven with pdflatex (see
// TestDocumentBoundaryRule_TeXProof), and the `%` readings.
func TestDocumentBoundaryRule_Write18Notations(t *testing.T) {
	t.Parallel()
	flagged := []string{
		`\write18{x}`,
		`\write 18{x}`,
		"\\write\n18{x}",
		"\\write 18\n{x}",
		`\write0018{x}`,
		`\write+18{x}`,
		`\write--18{x}`,
		`\write - + - 18{x}`,
		`\write'22{x}`,
		`\write"12{x}`,
		`\write"12a{x}`, // lowercase is not a TeX hex digit
		"\\write`^^R{x}",
		"\\write`\\^^R{x}",
		"\\write`^^12{x}",
		`\^^77rite18{x}`,
		`\wri^^74e18{x}`,
		`^^5cwrite18{x}`,
		`\write^^318{x}`,
		"\\write1%\n8{x}",      // comment joins the digits
		"\\write1%\n   8{x}",   // leading spaces of the next line are skipped
		"\\write% c\n18{x}",    // comment before the number
		"\\write1%\\\n8{x}",    // comment ending in a backslash
		"\\write1%\r\n8{x}",    // CRLF line ends
		"\\write'2%\n2{x}",     // octal digits joined by a comment
		"\\write`%\n^^R{x}",    // backquote reads the next token after a comment
		"% \\write18{x}",       // after % : accepted false positive
		"\\verb|\\write18{x}|", // verbatim: accepted false positive
		"\\begin{verbatim}\n\\write18{x}\n\\end{verbatim}",
	}
	for _, src := range flagged {
		t.Run(src, func(t *testing.T) {
			t.Parallel()
			got := checkDoc(src)
			n := 0
			for _, d := range got {
				if strings.Contains(d.Message, "write") {
					n++
				}
			}
			if n != 1 {
				t.Fatalf("%q: %d write18 findings, want 1: %+v", src, n, got)
			}
		})
	}
	clean := []string{
		`\write1{x}`,
		`\write180{x}`,
		`\write-18{x}`,
		`\write 1 8{x}`,
		`\write"1A{x}`,
		`\write"1{x}`,
		`\write'2{x}`,
		"\\write`a{x}",
		"\\write`\\a{x}",
		`\newwrite\myfile \immediate\write\myfile{x}`,
		`\immediate\write\@auxout{x}`,
		"\\write1\n\n8{x}", // a blank line ends the number
		"\\write1 %\n8{x}", // the space ends the number before the comment
	}
	for _, src := range clean {
		t.Run("clean "+src, func(t *testing.T) {
			t.Parallel()
			if got := checkDoc(src); got != nil {
				t.Fatalf("%q: unexpected findings %+v", src, got)
			}
		})
	}
}

// TestDocumentBoundaryRule_HiddenBoundaries covers obfuscated document
// boundaries: `^^` notation, comments inside the name and comments that
// hide the closing brace.
func TestDocumentBoundaryRule_HiddenBoundaries(t *testing.T) {
	t.Parallel()
	for _, src := range []string{
		`\begin{docu^^6dent}`,
		`\begin^^7bdocument^^7d`,
		`^^5cbegin{document}`,
		"\\begin{docu%\nment}",
		"\\begin{docu%}\nment}",
		"\\begin{docu% x } y\n  ment}",
		`\begin{docu\empty ment}`,
		`\begin{\detokenize{document}}`,
		`\def\x{document}\expandafter\begin\x`,
		"\\begin%\n{document}",
	} {
		t.Run(src, func(t *testing.T) {
			t.Parallel()
			got := checkDoc(src)
			if len(got) != 1 || !strings.Contains(got[0].Message, "document") {
				t.Fatalf("%q: got %+v, want one document finding", src, got)
			}
		})
	}
}

func TestDocumentBoundaryRule_LuaHidden(t *testing.T) {
	t.Parallel()
	for _, src := range []string{
		"\\directlua{os.ex%\necute('ls')}",
		`\directlua{os.exe^^63ute('ls')}`,
		`\directlua{os.exe\relax cute('ls')}`,
		`\luaexec{io.popen("ls")}`,
		"\\begin{luacode*}\nos.exec{'ls'}\n\\end{luacode*}",
	} {
		t.Run(src, func(t *testing.T) {
			t.Parallel()
			got := checkDoc(src)
			if len(got) != 1 || !strings.Contains(got[0].Message, "Lua call") {
				t.Fatalf("%q: got %+v, want one Lua finding", src, got)
			}
		})
	}
}

// TestDocumentBoundaryRule_Clean checks a realistic injectable preamble and
// near misses: none is reported.
func TestDocumentBoundaryRule_Clean(t *testing.T) {
	t.Parallel()
	for _, src := range []string{
		"",
		"\\usepackage{fontspec}\n\\setmainfont{TeX Gyre Pagella}\n\\usepackage[a5paper,margin=2cm]{geometry}\n" +
			"\\usepackage{setspace}\\onehalfspacing\n\\usepackage{titlesec}\n\\usepackage{hyperref}\n" +
			"\\hypersetup{pdftitle={A document about documents}}\n\\title{My document}\n" +
			"\\AtBeginDocument{\\raggedbottom}\n\\AtEndDocument{\\clearpage}\n\\newcommand{\\doc}{x}\n",
		`\AtBeginEnvironment{document}{\sloppy}`,
		`\AtEndEnvironment {document}{\clearpage}`,
		`\BeforeBeginEnvironment{document}{}\AfterEndEnvironment{document}{}`,
		`\newenvironment{documents}{}{}`,
		`\usepackage{shellesc}`,
		`\directlua{texio.write_nl(os.date("%Y"))}`,
		`\csname writer\endcsname`,
		`\csname write1\endcsname`,
		`\ExecuteOptions{final}`,
		`\input{chapters/intro}`,
		`\newcolumntype{L}{>{\raggedright}p{3cm}}`,
	} {
		t.Run(src, func(t *testing.T) {
			t.Parallel()
			if got := checkDoc(src); got != nil {
				t.Fatalf("unexpected findings %+v", got)
			}
		})
	}
}

// TestDocumentBoundaryRule_EachConstructOnce checks that a preamble with
// every construct reports each once, in source order, with D-19 columns
// (an emoji counts as two UTF-16 units).
func TestDocumentBoundaryRule_EachConstructOnce(t *testing.T) {
	t.Parallel()
	src := "\\documentclass{book}\r\n" +
		"😀 \\begin{document}\n" +
		"\\immediate\\write18{a}\n" +
		"\\ShellEscape{b}\n" +
		"\\directlua{os.execute('c')}\n" +
		"\\csname write18\\endcsname\n" +
		"\\input|\"d\"\n" +
		"\\end{document}\n"
	want := []docPos{{1, 1}, {2, 4}, {3, 1}, {4, 1}, {5, 12}, {6, 1}, {7, 7}, {8, 1}}
	got := checkDoc(src)
	if fmt.Sprint(positions(got)) != fmt.Sprint(want) {
		t.Fatalf("positions = %v, want %v\n%+v", positions(got), want, got)
	}
}

func TestDocumentBoundaryRule_UsesLexRawNotLex(t *testing.T) {
	t.Parallel()
	// Lex hides both: the verbatim body is one Text token and `%` starts
	// a Comment. PF-DOC-006 must still see them (D-20).
	src := "\\begin{verbatim}\\write18{x}\\end{verbatim}\n%\\ShellEscape{y}"
	got := checkDoc(src)
	if fmt.Sprint(positions(got)) != fmt.Sprint([]docPos{{1, 17}, {2, 2}}) {
		t.Fatalf("got %+v", got)
	}
}

func TestDocumentBoundaryRule_JSONAndDeterminism(t *testing.T) {
	t.Parallel()
	src := "\\write18{x}\n\\begin{document}\n"
	a, _ := json.Marshal(checkDoc(src))
	for range 20 {
		b, _ := json.Marshal(checkDoc(src))
		if string(a) != string(b) {
			t.Fatalf("non-deterministic output:\n%s\n%s", a, b)
		}
	}
	if !strings.Contains(string(a), `"ruleCode":"PF-DOC-006","severity":"error","filePath":"preambles/custom.tex","line":1,"column":1`) {
		t.Fatalf("unexpected JSON %s", a)
	}
}

func TestDocumentBoundaryRule_Concurrent(t *testing.T) {
	t.Parallel()
	src := strings.Repeat("\\immediate\\write18{x}\\begin{document}\\input|\"y\"\n", 50)
	want := fmt.Sprint(checkDoc(src))
	var wg sync.WaitGroup
	for range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if got := fmt.Sprint(checkDoc(src)); got != want {
				t.Error("concurrent result differs")
			}
		}()
	}
	wg.Wait()
}

// TestDocumentBoundaryRule_LargeInputs runs pathological inputs that would
// be quadratic without the precomputed skip tables.
func TestDocumentBoundaryRule_LargeInputs(t *testing.T) {
	t.Parallel()
	const n = 200_000
	for _, src := range []string{
		strings.Repeat("{%", n) + "\n" + strings.Repeat(" ", n) + "}",
		strings.Repeat("{%\n", n),
		strings.Repeat("\\csname", n) + strings.Repeat("\\relax", n),
		strings.Repeat("\\write", n) + strings.Repeat("0", n),
		strings.Repeat("%\n", n),
		strings.Repeat("\\write1%\n", n),
		strings.Repeat("^^", n),
	} {
		_ = checkDoc(src) // must finish quickly and not panic
	}
}

func FuzzDocumentBoundaryRule(f *testing.F) {
	for _, s := range []string{`\write18{x}`, "\\begin{docu%}\nment}", `\input|"x"`, "^^5c^^", "\\\r\n%", "\\csname write\\endcsname18"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, src string) {
		for _, d := range checkDoc(src) {
			if d.Line < 1 || d.Column < 1 || d.Severity != SeverityError {
				t.Fatalf("bad diagnostic %+v", d)
			}
		}
	})
}

// TestDocumentBoundaryRule_TeXProof runs each flagged repro through a real
// engine with -no-shell-escape and checks in the log that TeX did reach the
// construct (for \write18, "runsystem(...)...disabled"). It needs pdflatex
// and lualatex and runs only with LUZ_TEX_PROOF=1.
func TestDocumentBoundaryRule_TeXProof(t *testing.T) {
	if os.Getenv("LUZ_TEX_PROOF") != "1" {
		t.Skip("set LUZ_TEX_PROOF=1 to run the real-engine proof")
	}
	inDoc := `\makeatletter\typeout{INDOC=\ifx\@onlypreamble\@notprerr Y\else N\fi}\makeatother`
	cases := []struct {
		engine, preamble, logRe string
		clean                   bool // negative control: TeX does not run it and the rule stays silent
	}{
		{"pdflatex", `\immediate\write18{echo P1}`, `runsystem\(echo P1\)`, false},
		{"pdflatex", `\immediate\write'22{echo P2}`, `runsystem\(echo P2\)`, false},
		{"pdflatex", `\immediate\write"12{echo P3}`, `runsystem\(echo P3\)`, false},
		{"pdflatex", "\\immediate\\write`^^R{echo P4}", `runsystem\(echo P4\)`, false},
		{"pdflatex", "\\immediate\\write`\\^^R{echo P5}", `runsystem\(echo P5\)`, false},
		{"pdflatex", `\immediate\write--18{echo P6}`, `runsystem\(echo P6\)`, false},
		{"pdflatex", "\\immediate\\write1%\n8{echo P7}", `runsystem\(echo P7\)`, false},
		{"pdflatex", `\immediate\csname write\endcsname18{echo P8}`, `runsystem\(echo P8\)`, false},
		{"pdflatex", `\immediate\wri^^74e18{echo P9}`, `runsystem\(echo P9\)`, false},
		{"pdflatex", "\\immediate\\write1%\\\n8{echo P10}", `runsystem\(echo P10\)`, false},
		{"pdflatex", "\\immediate\\write`%\n^^R{echo P11}", `runsystem\(echo P11\)`, false},
		{"pdflatex", "\\begin{docu%}\nment}" + inDoc, `INDOC=Y`, false},
		{"pdflatex", `\begin{docu^^6dent}` + inDoc, `INDOC=Y`, false},
		{"pdflatex", `\begin{docu\empty ment}` + inDoc, `INDOC=Y`, false},
		{"pdflatex", "\\begin%\n{document}" + inDoc, `INDOC=Y`, false},
		{"lualatex", "\\directlua{texio.write_nl('LUA=' .. type(os.ex%\necute))}", `LUA=function`, false},
		{"lualatex", `\directlua{texio.write_nl('LUA=' .. type(os.exe^^63ute))}`, `LUA=function`, false},
		// Negative controls for the clean cases of the notation test.
		{"pdflatex", "\\immediate\\write1 %\n8{echo N1}", `runsystem\(echo N1\)`, true},
		{"pdflatex", "\\immediate\\write1\n\n8{echo N2}", `runsystem\(echo N2\)`, true},
		{"pdflatex", `\immediate\write180{echo N3}`, `runsystem\(echo N3\)`, true},
		{"pdflatex", `\immediate\write-18{echo N4}`, `runsystem\(echo N4\)`, true},
		{"pdflatex", `\AtBeginEnvironment{document}{}` + inDoc, `INDOC=Y`, true},
		{"pdflatex", inDoc, `INDOC=Y`, true},
	}
	for i, tc := range cases {
		t.Run(fmt.Sprintf("%02d_%s", i, tc.engine), func(t *testing.T) {
			if _, err := exec.LookPath(tc.engine); err != nil {
				t.Skipf("%s not installed", tc.engine)
			}
			if got := checkDoc(tc.preamble); (len(got) == 0) != tc.clean {
				t.Fatalf("rule findings for %q: %+v (clean=%v)", tc.preamble, got, tc.clean)
			}
			dir := t.TempDir()
			doc := "\\documentclass{article}\n" + tc.preamble + "\n\\begin{document}x\\end{document}\n"
			if err := os.WriteFile(filepath.Join(dir, "main.tex"), []byte(doc), 0o600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(tc.engine, "-no-shell-escape", "-interaction=nonstopmode", "main.tex")
			cmd.Dir = dir
			_ = cmd.Run() // the doubled \begin{document} may fail; the log is what matters
			log, err := os.ReadFile(filepath.Join(dir, "main.log"))
			if err != nil {
				t.Fatal(err)
			}
			if regexp.MustCompile(tc.logRe).Match(log) == tc.clean {
				t.Fatalf("log match of %q = %v, want %v", tc.logRe, !tc.clean, tc.clean)
			}
		})
	}
}
