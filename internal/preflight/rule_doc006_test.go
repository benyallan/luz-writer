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

// TestDocumentBoundaryRule_Forbidden covers each construct outside the
// D-21 allowlist: each one is exactly one error at the given position
// (1-based line, UTF-16 column).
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
		{"begin enddocument", `\begin{enddocument}`, []docPos{{1, 1}}, "enddocument"},
		{"env name with spaces", `\begin{ document }`, []docPos{{1, 1}}, "literal environment name"},
		{"env name not braced", `\def\x{document}\begin\x`, []docPos{{1, 17}}, "literal environment name"},
		{"env name with command", `\begin{docu\empty ment}`, []docPos{{1, 1}}, "literal environment name"},
		{"env name with comment", "\\begin{docu%\nment}", []docPos{{1, 1}}, "literal environment name"},
		{"env name hidden brace", "\\begin{docu%}\nment}", []docPos{{1, 1}}, "literal environment name"},
		{"documentclass", `\documentclass[a4paper]{article}`, []docPos{{1, 1}}, "`\\documentclass`"},
		{"documentstyle", `\documentstyle{article}`, []docPos{{1, 1}}, "`\\documentstyle`"},
		{"bare document macro", `\usepackage{x}\document`, []docPos{{1, 15}}, "`\\document`"},
		{"bare enddocument macro", `\enddocument`, []docPos{{1, 1}}, "`\\enddocument`"},
		{"write18", `\write18{rm -rf x}`, []docPos{{1, 1}}, "`\\write` stream"},
		{"immediate write18 is one error", `\immediate\write18{ls}`, []docPos{{1, 1}}, "`\\immediate``\\write` stream"},
		{"immediate spaced write18", "\\immediate \\write 18 {ls}", []docPos{{1, 1}}, "immediate"},
		{"write named stream", `\newwrite\myfile \immediate\write\myfile{x}`, []docPos{{1, 18}}, "`\\write` stream"},
		{"write stream 16", `\write16{x}`, []docPos{{1, 1}}, "`\\write` stream"},
		{"write without brace", `\write3 x`, []docPos{{1, 1}}, "`\\write` stream"},
		{"ShellEscape", `\ShellEscape{ls}`, []docPos{{1, 1}}, "`\\ShellEscape`"},
		{"DelayedShellEscape", `\DelayedShellEscape{ls}`, []docPos{{1, 1}}, "`\\DelayedShellEscape`"},
		{"directlua harmless", `\directlua{texio.write_nl("hi")}`, []docPos{{1, 1}}, "`\\directlua` runs Lua"},
		{"latelua", `\latelua{x()}`, []docPos{{1, 1}}, "Lua"},
		{"luaexec", `\luaexec{x()}`, []docPos{{1, 1}}, "Lua"},
		{"luadirect", `\luadirect{x()}`, []docPos{{1, 1}}, "Lua"},
		{"luacode env", "\\begin{luacode}\nlocal f = 1\n\\end{luacode}", []docPos{{1, 1}}, "`\\begin{luacode}` runs Lua"},
		{"luacode star env", "\\begin{luacode*}\nx()\n\\end{luacode*}", []docPos{{1, 1}}, "luacode*"},
		{"csname write18", `\csname write18\endcsname{ls}`, []docPos{{1, 1}}, "`\\csname write18\\endcsname`"},
		{"csname write then 18", `\csname write\endcsname18{ls}`, []docPos{{1, 1}}, "`\\csname write\\endcsname`"},
		{"csname documentclass", `\csname documentclass\endcsname{article}`, []docPos{{1, 1}}, "documentclass"},
		{"csname directlua", `\csname directlua\endcsname{x()}`, []docPos{{1, 1}}, "directlua"},
		{"input pipe", `\input|"ls"`, []docPos{{1, 1}}, "`\\input` must name a literal file"},
		{"input braced pipe", `\input{|"ls"}`, []docPos{{1, 1}}, "literal file"},
		{"input quoted pipe", `\input"|ls"`, []docPos{{1, 1}}, "literal file"},
		{"input macro", `\input{\jobname-x}`, []docPos{{1, 1}}, "literal file"},
		{"at-at-input pipe", `\makeatletter\@@input|"ls"`, []docPos{{1, 14}}, "`\\@@input`"},
		{"include pipe", `\include{|ls}`, []docPos{{1, 1}}, "`\\include`"},
		{"InputIfFileExists pipe", `\InputIfFileExists{|ls}{}{}`, []docPos{{1, 1}}, "InputIfFileExists"},
		{"IfFileExists pipe", `\IfFileExists{|ls}{}{}`, []docPos{{1, 1}}, "IfFileExists"},
		{"openin pipe", `\immediate\openin3=|"ls"`, []docPos{{1, 1}}, "`\\immediate``\\openin`"},
		{"openin pipe no equals", `\openin3 |ls`, []docPos{{1, 1}}, "`\\openin`"},
		{"openout pipe", `\immediate\openout5=|"cat > x"`, []docPos{{1, 1}}, "`\\openout`"},
		{"usepackage pipe", `\usepackage{a,|ls}`, []docPos{{1, 15}}, "`|`"},
		{"pipe after active char", `\newcommand\x{~|ls}`, []docPos{{1, 16}}, "`|`"},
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

// expectOneError asserts that src yields exactly one PF-DOC-006 error.
func expectOneError(t *testing.T, src string) {
	t.Helper()
	if got := checkDoc(src); len(got) != 1 {
		t.Errorf("%q: %d findings, want 1: %+v", src, len(got), got)
	}
}

// TestDocumentBoundaryRule_ReviewF1 covers finding F1 of review 1 (PR #17):
// NUL and DEL, which TeX drops, must not separate characters.
func TestDocumentBoundaryRule_ReviewF1(t *testing.T) {
	t.Parallel()
	for _, src := range []string{
		"\\immediate\\write1^^@8{x}", "\\immediate\\write^^@18{x}", "\\immediate\\write1^^?8{x}",
		"\\immediate\\write`^^@^^R{x}", "\\immediate\\write1\x008{x}", "\\immediate\\write1\x7f8{x}",
		"\\input^^@|x", "\\input\"^^@|x\"", "\\input{^^@|x}", "\\input^^?|x", "\\input\x00|x",
		"\\openin3=^^@|x", "\\openin3 ^^@|x", "\\openin3^^@|x", "\\immediate\\openout5=^^@|x",
		"\\begin{docu^^@ment}", "\\begin{^^@document}", "\\begin{document^^@}", "\\begin{docu^^?ment}",
		"\\begin{docu\x00ment}", "\\begin^^@{document}",
	} {
		expectOneError(t, src)
	}
	// NUL and DEL inside an allowed construct are dropped, not rejected.
	for _, src := range []string{"\\write3^^@{x}", "\\begin{cen^^@ter}", "\\input{chap^^?ters/x}"} {
		if got := checkDoc(src); got != nil {
			t.Errorf("%q: unexpected findings %+v", src, got)
		}
	}
}

// TestDocumentBoundaryRule_ReviewF2 covers F2: a pipe after a hex or
// alphabetic-constant stream number.
func TestDocumentBoundaryRule_ReviewF2(t *testing.T) {
	t.Parallel()
	for _, src := range []string{
		`\immediate\openout"A|x`, "\\immediate\\openout`^^E|x", "\\immediate\\openout`^^@^^E|x",
		`\openin"A|x`, `\openin"F|x`, "\\openin`^^C|x", "\\openin`A|x", "\\openin`a|x", "\\openin`\\a|x",
		`\openin'7|x`, `\immediate\openout"B ^^@|x`, "\\immediate\\openout`\\^^E|x",
	} {
		expectOneError(t, src)
	}
}

// TestDocumentBoundaryRule_ReviewF3 covers F3: control sequences around a
// literal 18 in a \write stream.
func TestDocumentBoundaryRule_ReviewF3(t *testing.T) {
	t.Parallel()
	for _, src := range []string{
		`\write\empty18{x}`, `\write1\empty8{x}`, `\write\expandafter18{x}`, `\write\noexpand18{x}`,
		`\write\string18{x}`, `\write\number18{x}`, `\write\romannumeral0 18{x}`, `\write\iftrue18\fi{x}`,
		`\write1\iftrue8\fi{x}`, `\write"1\empty2{x}`, `\write'2\empty2{x}`, "\\write\\string`^^R{x}",
		`\expandafter\immediate\expandafter\write\expandafter1\string8{x}`, `\write\numexpr18\relax{x}`,
		`\write\the\numexpr18\relax{x}`, `\write\ifnum1=1 18\fi{x}`, `\write\unexpanded{18}{x}`,
		`\write\detokenize{18}{x}`, `\write\numexpr 9+9\relax{x}`, `\chardef\s=18 \write\s{x}`,
		"\\write1%\n8{x}", `\write+18{x}`, `\write"12{x}`, `\write'22{x}`, "\\write`^^R{x}",
	} {
		expectOneError(t, src)
	}
}

// TestDocumentBoundaryRule_ReviewF6 covers F6: an active `~` before a pipe.
func TestDocumentBoundaryRule_ReviewF6(t *testing.T) {
	t.Parallel()
	for _, src := range []string{`\openin3 =~|x`, `\input~|x`, `\input{~|x}`, `\IfFileExists{~|x}{}{}`} {
		expectOneError(t, src)
	}
}

// reviewHarnessCases are every preamble of the review 1 harness
// (adv.py), with its kind: sh (\write18), pin (\input pipe), poi
// (\openin pipe), pout (\openout pipe), doc (document boundary) and lua.
// Each one is outside the D-21 allowlist, whether or not TeX ran it.
var reviewHarnessCases = []struct{ kind, src string }{
	{"sh", "\\immediate\\write18{echo HIT}"},
	{"sh", "\\immediate\\write\\empty18{echo HIT}"},
	{"sh", "\\immediate\\write1\\empty8{echo HIT}"},
	{"sh", "\\immediate\\write\\expandafter18{echo HIT}"},
	{"sh", "\\immediate\\write\\number18{echo HIT}"},
	{"sh", "\\immediate\\write\\romannumeral0 18{echo HIT}"},
	{"sh", "\\immediate\\write\\string18{echo HIT}"},
	{"sh", "\\immediate\\write\\noexpand18{echo HIT}"},
	{"sh", "\\immediate\\write1\\relax8{echo HIT}"},
	{"sh", "\\immediate\\write{18}{echo HIT}"},
	{"sh", "\\immediate\\write\\numexpr18\\relax{echo HIT}"},
	{"sh", "\\immediate\\write 1 8{echo HIT}"},
	{"sh", "\\immediate\\write\"0012{echo HIT}"},
	{"sh", "\\immediate\\write\"1\\empty2{echo HIT}"},
	{"sh", "\\immediate\\write'2\\empty2{echo HIT}"},
	{"sh", "\\immediate\\write+-+-18{echo HIT}"},
	{"sh", "\\immediate\\write1^^@8{echo HIT}"},
	{"sh", "\\immediate\\write1\u00008{echo HIT}"},
	{"sh", "\\immediate\\write^^@18{echo HIT}"},
	{"sh", "\\immediate\\write1^^?8{echo HIT}"},
	{"sh", "\\immediate\\write1\u007f8{echo HIT}"},
	{"sh", "\\immediate\\write^^M\n18{echo HIT}"},
	{"sh", "\\immediate\\write^^I18{echo HIT}"},
	{"sh", "\\immediate\\write`^^@^^R{echo HIT}"},
	{"sh", "\\immediate\\write`\\^^R{echo HIT}"},
	{"sh", "\\immediate\\write\\the\\numexpr18\\relax{echo HIT}"},
	{"sh", "\\immediate\\write\\ifnum1=1 18\\fi{echo HIT}"},
	{"sh", "\\immediate\\write\\iftrue18\\fi{echo HIT}"},
	{"sh", "\\immediate\\write1\\iftrue8\\fi{echo HIT}"},
	{"sh", "\\immediate\\write\\csname\\endcsname18{echo HIT}"},
	{"sh", "\\immediate\\write\\unexpanded{18}{echo HIT}"},
	{"sh", "\\immediate\\write\\detokenize{18}{echo HIT}"},
	{"sh", "\\expandafter\\immediate\\expandafter\\write\\expandafter1\\string8{echo HIT}"},
	{"sh", "\\immediate\\write^^^^0031^^^^0038{echo HIT}"},
	{"sh", "\\immediate\\write^^^^^^00003118{echo HIT}"},
	{"sh", "\\immediate\\write\\string`^^R{echo HIT}"},
	{"sh", "\\immediate\\write`^^R{echo HIT}"},
	{"sh", "\\immediate\\write ` ^^R{echo HIT}"},
	{"sh", "\\directlua{tex.sprint(\"\\\\immediate\\\\write18{echo HIT}\")}{echo HIT}"},
	{"pin", "\\input|x"},
	{"pin", "\\input^^@|x"},
	{"pin", "\\input\u0000|x"},
	{"pin", "\\input\"^^@|x\""},
	{"pin", "\\input{^^@|x}"},
	{"pin", "\\input{ |x}"},
	{"pin", "\\input\"\"|x"},
	{"pin", "\\InputIfFileExists{|x}{}{}"},
	{"pin", "\\expandafter\\input\\string|x"},
	{"pin", "\\input\\empty|x"},
	{"pin", "\\input\"\" |x"},
	{"pin", "\\input^^?|x"},
	{"poi", "\\openin3=|x"},
	{"poi", "\\openin\"A|x"},
	{"poi", "\\openin\"F|x"},
	{"poi", "\\openin`^^C|x"},
	{"poi", "\\openin`A|x"},
	{"poi", "\\openin`a|x"},
	{"poi", "\\openin3=^^@|x"},
	{"poi", "\\openin3 ^^@|x"},
	{"poi", "\\openin`\\a|x"},
	{"poi", "\\openin'7|x"},
	{"poi", "\\openin3^^@|x"},
	{"poi", "\\openin\\numexpr3\\relax|x"},
	{"poi", "\\openin3 =~|x"},
	{"pout", "\\immediate\\openout5=|x"},
	{"pout", "\\immediate\\openout\"A|x"},
	{"pout", "\\immediate\\openout`^^E|x"},
	{"pout", "\\immediate\\openout`\\^^E|x"},
	{"pout", "\\immediate\\openout5=^^@|x"},
	{"pout", "\\immediate\\openout\"B ^^@|x"},
	{"pout", "\\immediate\\openout`^^@^^E|x"},
	{"doc", "\\begin{document}"},
	{"doc", "\\begin{\\romannumeral0 document}"},
	{"doc", "\\begin{^^@document}"},
	{"doc", "\\begin{docu^^@ment}"},
	{"doc", "\\begin{docu\u0000ment}"},
	{"doc", "\\begin{docu^^?ment}"},
	{"doc", "\\begin{\\ifnum1=1 document\\fi}"},
	{"doc", "\\begin{documen\\string t}"},
	{"doc", "\\expandafter\\begin\\expandafter{\\romannumeral-`0document}"},
	{"doc", "\\begin{\\romannumeral-`0document}"},
	{"doc", "\\begin{document^^@}"},
	{"doc", "\\begin^^@{document}"},
	{"doc", "\\begin{\\iffalse x\\fi document}"},
	{"doc", "\\begin{\\ifcase0 document\\fi}"},
	{"doc", "\\begin{\\ifcat aa document\\fi}"},
	{"doc", "\\begin{\\if dd ocument\\fi}"},
	{"doc", "\\begin{\\if dddocument\\fi}"},
	{"lua", "\\directlua{texio.write_nl(\"PL=\" .. type(package.loadlib) .. \"/\" .. type(ffi) .. \"/\" .. type(os.kpsepopen) .. \"/\" .. tostring(status.shell_escape))}"},
}

func TestDocumentBoundaryRule_ReviewHarness(t *testing.T) {
	t.Parallel()
	for _, tc := range reviewHarnessCases {
		if got := checkDoc(tc.src); len(got) == 0 {
			t.Errorf("%s %q: no finding", tc.kind, tc.src)
		}
	}
}

// TestDocumentBoundaryRule_Allowlisted checks a realistic injectable
// preamble and other allowlisted forms: none is reported.
func TestDocumentBoundaryRule_Allowlisted(t *testing.T) {
	t.Parallel()
	for _, src := range []string{
		"",
		"\\usepackage{fontspec}\n\\setmainfont{TeX Gyre Pagella}\n\\usepackage[a5paper,margin=2cm]{geometry}\n" +
			"\\usepackage{setspace}\\onehalfspacing\n\\usepackage{titlesec}\n\\usepackage[hidelinks]{hyperref}\n" +
			"\\hypersetup{pdftitle={A document about documents}}\n\\title{My document}\n" +
			"\\newcommand{\\abs}[1]{\\left|#1\\right|}\n\\newcommand{\\norm}[1]{\\big\\|#1\\big\\|}\n" +
			"\\renewcommand{\\chaptername}{Cap\\'itulo}\n\\newenvironment{note}{\\begin{center}\\itshape}{\\end{center}}\n" +
			"\\input{chapters/x}\n\\input{chapters/intro.tex}\n\\include{front-matter}\n" +
			"\\AtBeginDocument{\\raggedbottom}\n\\AtEndDocument{\\clearpage}\n",
		`\AtBeginEnvironment{document}{\sloppy}`,
		`\begin{filecontents*}{x}`,
		`\newwrite\log \immediate\openout3=notes.txt \immediate\write3{hello}\immediate\closeout3`,
		`\immediate\write 15 {x}`,
		`\openin3 = data/table.csv`,
		`\InputIfFileExists{local-setup.tex}{}{}`,
		`\IfFileExists{logo.pdf}{\def\haslogo{}}{}`,
		`\input chapters/a `,
		`\input{ my file }`,
		`\usepackage{shellesc}`,
		`\ExecuteOptions{final}`,
		`\newcolumntype{L}{>{\raggedright}p{3cm}}`,
		`\newcolumntype{Y}{c|c||c}`,
		`\csname writer\endcsname`,
	} {
		if got := checkDoc(src); got != nil {
			t.Errorf("%q: unexpected findings %+v", src, got)
		}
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
	want := []docPos{{1, 1}, {2, 4}, {3, 1}, {4, 1}, {5, 1}, {6, 1}, {7, 1}, {8, 1}}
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
// be quadratic without the scan bounds.
func TestDocumentBoundaryRule_LargeInputs(t *testing.T) {
	t.Parallel()
	const n = 50_000
	for _, src := range []string{
		strings.Repeat("{%", n) + "\n" + strings.Repeat(" ", n) + "}",
		strings.Repeat("\\csname", n) + strings.Repeat("\\relax", n),
		strings.Repeat("\\csname%", n),
		strings.Repeat("\\write", n) + strings.Repeat("0", n),
		strings.Repeat("\\input{", n) + strings.Repeat("a", n),
		strings.Repeat("\\input ", n) + strings.Repeat("a", n),
		strings.Repeat("\\begin{", n),
		strings.Repeat("\\write|", n),
		strings.Repeat(" |", n),
		strings.Repeat("^^", n),
	} {
		_ = checkDoc(src) // must finish quickly and not panic
	}
}

func FuzzDocumentBoundaryRule(f *testing.F) {
	for _, s := range []string{`\write18{x}`, "\\begin{docu%}\nment}", `\input|"x"`, "^^5c^^", "\\\r\n%", "\\csname write\\endcsname18", "\\openin`^^@|x"} {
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

// TestDocumentBoundaryRule_TeXProof runs repros through a real engine with
// -no-shell-escape and checks in the log that TeX reached the construct:
// "runsystem(...)" for \write18, a planted file named `|x.tex` read by
// \input, `\openoutN = "|x"` for \openout, `\ifeof` false for \openin,
// INDOC=Y for a document boundary, a Lua marker for Lua. Negative controls
// are allowlisted forms: TeX does not run them and the rule stays silent.
// It needs pdflatex and lualatex and runs only with LUZ_TEX_PROOF=1.
func TestDocumentBoundaryRule_TeXProof(t *testing.T) {
	if os.Getenv("LUZ_TEX_PROOF") != "1" {
		t.Skip("set LUZ_TEX_PROOF=1 to run the real-engine proof")
	}
	inDoc := `\makeatletter\typeout{INDOC=\ifx\@onlypreamble\@notprerr Y\else N\fi}\makeatother`
	eof3 := `\typeout{EOF=\ifeof3 Y\else N\fi}`
	eof10 := `\typeout{EOF=\ifeof10 Y\else N\fi}`
	const (
		sh   = `runsystem\(echo HIT\)`
		pin  = `PIPEHIT`
		pout = "\\\\openout\\d+ = `\"?\\|"
		poi  = `EOF=N`
		doc  = `INDOC=Y`
	)
	cases := []struct {
		engine, preamble, logRe string
		clean                   bool // negative control
	}{
		{"pdflatex", `\immediate\write18{echo HIT}`, sh, false},
		{"pdflatex", `\immediate\write'22{echo HIT}`, sh, false},
		{"pdflatex", `\immediate\write"12{echo HIT}`, sh, false},
		{"pdflatex", "\\immediate\\write`\\^^R{echo HIT}", sh, false},
		{"pdflatex", "\\immediate\\write1%\n8{echo HIT}", sh, false},
		{"pdflatex", `\immediate\csname write\endcsname18{echo HIT}`, sh, false},
		{"pdflatex", `\immediate\wri^^74e18{echo HIT}`, sh, false},
		// F1: NUL and DEL.
		{"pdflatex", "\\immediate\\write1^^@8{echo HIT}", sh, false},
		{"pdflatex", "\\immediate\\write1^^?8{echo HIT}", sh, false},
		{"pdflatex", "\\input^^@|x", pin, false},
		{"lualatex", "\\input{^^@|x}", pin, false},
		{"pdflatex", "\\openin3=^^@|x" + eof3, poi, false},
		{"pdflatex", "\\begin{docu^^@ment}" + inDoc, doc, false},
		{"lualatex", "\\begin{docu^^?ment}" + inDoc, doc, false},
		// F2: hex and alphabetic-constant streams.
		{"pdflatex", `\immediate\openout"A|x`, pout, false},
		{"pdflatex", "\\immediate\\openout`^^E|x", pout, false},
		{"lualatex", `\openin"A|x` + eof10, poi, false},
		// F3: control sequences around a literal 18.
		{"pdflatex", `\immediate\write\empty18{echo HIT}`, sh, false},
		{"pdflatex", `\immediate\write1\empty8{echo HIT}`, sh, false},
		{"pdflatex", `\immediate\write\number18{echo HIT}`, sh, false},
		{"pdflatex", `\immediate\write\string18{echo HIT}`, sh, false},
		{"pdflatex", `\immediate\write"1\empty2{echo HIT}`, sh, false},
		{"pdflatex", `\immediate\write\numexpr 9+9\relax{echo HIT}`, sh, false},
		// F6: active ~ before a pipe.
		{"pdflatex", `\openin3 =~|x` + eof3, poi, false},
		// Document boundaries and Lua.
		{"pdflatex", "\\begin{docu%}\nment}" + inDoc, doc, false},
		{"pdflatex", `\begin{docu\empty ment}` + inDoc, doc, false},
		{"pdflatex", `\begin{\romannumeral0 document}` + inDoc, doc, false},
		{"lualatex", `\directlua{texio.write_nl('LUA=' .. type(package.loadlib))}`, `LUA=function`, false},
		{"lualatex", "\\begin{luacode}\ntexio.write_nl('LUA=ran')\n\\end{luacode}", `LUA=ran`, false},
		// Negative controls: allowlisted, TeX runs nothing.
		{"pdflatex", `\immediate\write3{echo HIT}`, sh, true},
		{"pdflatex", `\immediate\write 15 {echo HIT}`, sh, true},
		{"pdflatex", `\input{chapters/x}`, pin, true},
		{"pdflatex", `\immediate\openout3=out.txt`, pout, true},
		{"pdflatex", `\AtBeginEnvironment{document}{}` + inDoc, doc, true},
		{"pdflatex", `\begin{center}\end{center}` + inDoc, doc, true},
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
			files := map[string]string{
				"|x.tex":         "\\typeout{PIPEHIT}\n",
				"|x":             "\\typeout{PIPEHIT}\n",
				"chapters/x.tex": "\\typeout{CHAPTER}\n",
				"main.tex":       "\\documentclass{article}\n\\usepackage{etoolbox}\n" + tc.preamble + "\n\\begin{document}x\\end{document}\n",
			}
			for name, body := range files {
				p := filepath.Join(dir, name)
				if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command(tc.engine, "-no-shell-escape", "-interaction=nonstopmode", "main.tex")
			cmd.Dir = dir
			_ = cmd.Run() // errors are expected for some repros; the log is what matters
			log, err := os.ReadFile(filepath.Join(dir, "main.log"))
			if err != nil {
				t.Fatal(err)
			}
			if regexp.MustCompile(tc.logRe).Match(log) == tc.clean {
				t.Fatalf("log match of %q = %v, want %v", tc.logRe, tc.clean, !tc.clean)
			}
		})
	}
}
