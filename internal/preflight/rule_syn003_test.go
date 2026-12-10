package preflight

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/benyallan/luz-writer/internal/compiler/engines"
	"github.com/benyallan/luz-writer/internal/compiler/solver"
	"github.com/benyallan/luz-writer/internal/domain/workspace"
)

func checkSyn(src string) []PreFlightDiagnostic {
	return SyntaxRule{}.Check(Input{EngineID: "lualatex", FilePath: "preambles/custom.tex", Source: src})
}

type synHit struct {
	line, col int
	msgPart   string
	sugg      string
}

func assertSyn(t *testing.T, got []PreFlightDiagnostic, want []synHit) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d diagnostics, want %d: %+v", len(got), len(want), got)
	}
	for i, w := range want {
		g := got[i]
		if g.RuleCode != "PF-SYN-003" || g.FilePath != "preambles/custom.tex" || g.Severity != SeverityError {
			t.Errorf("[%d] header = %q %q %q", i, g.RuleCode, g.FilePath, g.Severity)
		}
		if g.Line != w.line || g.Column != w.col {
			t.Errorf("[%d] position = %d:%d, want %d:%d (%s)", i, g.Line, g.Column, w.line, w.col, g.Message)
		}
		if !strings.Contains(g.Message, w.msgPart) {
			t.Errorf("[%d] message %q does not contain %q", i, g.Message, w.msgPart)
		}
		if w.sugg != "" && g.Suggestion != w.sugg {
			t.Errorf("[%d] suggestion = %q, want %q", i, g.Suggestion, w.sugg)
		}
	}
}

func TestSyntaxRule_Code(t *testing.T) {
	t.Parallel()
	var r Rule = SyntaxRule{}
	if r.Code() != "PF-SYN-003" {
		t.Fatalf("Code() = %q", r.Code())
	}
}

// TestSyntaxRule_AcceptanceCases covers the four card cases: each gives
// exactly one error at the exact line and column.
func TestSyntaxRule_AcceptanceCases(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		src  string
		want synHit
	}{
		{"extra }", "\\title{A}\n\\author{B}}\n", synHit{2, 11, "unmatched }", `remove the }, or write \} for a literal brace`}},
		{"missing }", "\\title{A}\n  \\author{B\n\\date{C}\n", synHit{2, 10, "unclosed {", `add the matching }, or write \{ for a literal brace`}},
		{"begin a end b", "x\n  \\begin{a}\n  body\n    \\end{b}\n", synHit{4, 5, `\begin{a} (line 2, column 3) is ended by \end{b}`, `\end{a}`}},
		{"unclosed begin", "\\begin{center}\n\\begin{itemize}\\item x\\end{itemize}\n", synHit{1, 1, `\begin{center} is never ended`, `add \end{center}`}},
		{"end without begin", "text\n \\end{quote}\n", synHit{2, 2, `\end{quote} has no matching \begin{quote}`, `remove \end{quote}, or add \begin{quote} before it`}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			assertSyn(t, checkSyn(c.src), []synHit{c.want})
		})
	}
}

func TestSyntaxRule_Balanced(t *testing.T) {
	t.Parallel()
	for name, src := range map[string]string{
		"empty":              "",
		"plain":              "\\documentclass{book}\n\\usepackage[a4paper]{geometry}\n",
		"nested":             "{{{a}{b}}}\\begin{a}\\begin{b}{x}\\end{b}\\end{a}",
		"env in macro args":  "\\newenvironment{x}{\\begin{center}}{\\end{center}}\n",
		"param names":        "\\newenvironment{w}[1]{\\begin{#1}}{\\end{#1}}\n",
		"star env":           "\\begin{align*}a\\end{align*}",
		"space before arg":   "\\begin {a}\n\\end\n{a}",
		"comment before arg": "\\begin%c\n{a}\\end{a}",
		"tabular args":       "\\begin{tabular}[t]{ll}a&b\\end{tabular}",
		"crlf":               "\\begin{a}\r\n{x}\r\n\\end{a}\r\n",
		"unicode":            "\\textbf{çã 🎉}\\begin{ü}\\end{ü}",
	} {
		if got := checkSyn(src); got != nil {
			t.Errorf("%s: got %+v, want nil", name, got)
		}
	}
}

func TestSyntaxRule_EscapedBraces(t *testing.T) {
	t.Parallel()
	for _, src := range []string{
		`\{`, `\}`, `\}\}\{`, `\left\{ x \right.`, `\newcommand{\lb}{\{}`,
		"^^5c{", "^^5c}", // `\{` and `\}` written with ^^ notation
	} {
		if got := checkSyn(src); got != nil {
			t.Errorf("%q: got %+v, want nil", src, got)
		}
	}
}

// TestSyntaxRule_CaretBraces checks that `^^7b` and `^^7d` are braces, as
// the lexer and TeX read them.
func TestSyntaxRule_CaretBraces(t *testing.T) {
	t.Parallel()
	if got := checkSyn(`\textbf^^7bx^^7d`); got != nil {
		t.Errorf("balanced ^^ braces: got %+v", got)
	}
	if got := checkSyn(`\textbf{x^^7d`); got != nil {
		t.Errorf("{ closed by ^^7d: got %+v", got)
	}
	assertSyn(t, checkSyn("ab^^7d"), []synHit{{1, 3, "unmatched }", ""}})
	assertSyn(t, checkSyn("a^^7b"), []synHit{{1, 2, "unclosed {", ""}})
	// Raw `^^7b` inside \verb is verbatim and not decoded.
	if got := checkSyn(`\verb|^^7b|`); got != nil {
		t.Errorf("^^7b in \\verb: got %+v", got)
	}
}

func TestSyntaxRule_CommentsAndVerbatimIgnored(t *testing.T) {
	t.Parallel()
	for name, src := range map[string]string{
		"percent comment":   "a % { \\begin{x} }}\nb\n",
		"escaped percent":   "50\\% {x}\n",
		"verb {":            `\verb|{| and \verb+}}+ and \verb*|\begin{x}|`,
		"verbatim body":     "\\begin{verbatim}\n{ \\end{x} }}\n\\begin{y}\n\\end{verbatim}\n",
		"verbatim* body":    "\\begin{verbatim*}\n{{\n\\end{verbatim*}",
		"lstlisting body":   "\\begin{lstlisting}\nint f() { return 0; \n\\end{lstlisting}\n",
		"Verbatim body":     "\\begin{Verbatim}[frame=single]\n}}}\n\\end{Verbatim}\n",
		"minted body":       "\\begin{minted}{go}\nfunc f() {\n\\end{minted}\n",
		"comment env body":  "\\begin{comment}\n{ \\begin{a}\n\\end{comment}\n",
		"comment then verb": "% \\verb|\n{x}",
	} {
		if got := checkSyn(src); got != nil {
			t.Errorf("%s: got %+v, want nil", name, got)
		}
	}
}

func TestSyntaxRule_UnterminatedVerbatimIsUnclosed(t *testing.T) {
	t.Parallel()
	assertSyn(t, checkSyn("x\n\\begin{verbatim}\n{\n"), []synHit{{2, 1, `\begin{verbatim} is never ended`, ""}})
}

func TestSyntaxRule_MismatchRecovery(t *testing.T) {
	t.Parallel()
	// The outer environment is open further out: the inner ones are closed
	// with it, the innermost gets the mismatch, the one between is unclosed.
	src := "\\begin{a}\n\\begin{b}\n\\begin{c}\n\\end{a}\n"
	assertSyn(t, checkSyn(src), []synHit{
		{2, 1, `\begin{b} is never ended`, ""},
		{4, 1, `\begin{c} (line 3, column 1) is ended by \end{a}`, `\end{c}`},
	})
	// A typo closes only the innermost environment.
	src = "\\begin{a}\\begin{b}\\end{bb}\\end{a}"
	assertSyn(t, checkSyn(src), []synHit{{1, 19, `\begin{b} (line 1, column 10) is ended by \end{bb}`, ""}})
	// Swapped ends: two mismatches.
	src = "\\begin{a}\\begin{b}\\end{a}\\end{b}"
	assertSyn(t, checkSyn(src), []synHit{
		{1, 19, `\begin{b} (line 1, column 10) is ended by \end{a}`, ""},
		{1, 26, `\end{b} has no matching \begin{b}`, ""},
	})
}

func TestSyntaxRule_EnvNamesAreLiteral(t *testing.T) {
	t.Parallel()
	// Names are compared byte for byte.
	assertSyn(t, checkSyn(`\begin{a}\end{a }`), []synHit{{1, 10, `is ended by \end{a }`, ""}})
	assertSyn(t, checkSyn(`\begin{\x}\end{\y}`), []synHit{{1, 11, `\begin{\x} (line 1, column 1) is ended by \end{\y}`, ""}})
	// Names that cannot be matched are skipped; their braces still count.
	for _, src := range []string{
		`\begin{{a}}`,
		`\begin{a%` + "\n" + `}`,
		`\begin{` + strings.Repeat("a", 65) + `}`,
		`\begin x`,
		`\let\b\begin \def\e{\end}`,
		"\\begin\n\n{a}", // a blank line ends the argument search
	} {
		if got := checkSyn(src); got != nil {
			t.Errorf("%q: got %+v, want nil", src, got)
		}
	}
	// A 64-byte name is still matched.
	n := strings.Repeat("a", 64)
	assertSyn(t, checkSyn(`\begin{`+n+`}`), []synHit{{1, 1, "never ended", ""}})
	// ^^ notation in the command name is decoded by the lexer.
	assertSyn(t, checkSyn(`\b^^65gin{x}`), []synHit{{1, 1, `\begin{x} is never ended`, ""}})
}

func TestSyntaxRule_UnclosedArgInsideEnvName(t *testing.T) {
	t.Parallel()
	// `\begin{a` never closes: the `{` is reported, the begin is skipped.
	assertSyn(t, checkSyn("\\begin{a\n"), []synHit{{1, 7, "unclosed {", ""}})
}

func TestSyntaxRule_NestingDepth(t *testing.T) {
	t.Parallel()
	const n = 10000
	deep := strings.Repeat("{\\begin{e}", n) + strings.Repeat("\\end{e}}", n)
	if got := checkSyn(deep); got != nil {
		t.Fatalf("deep balanced nesting: %d diagnostics, first %+v", len(got), got[0])
	}
	// One brace short at the innermost level: the last `{` opened is the
	// one reported, since `}` closes the innermost group.
	got := checkSyn(strings.Repeat("{", n) + strings.Repeat("}", n-1))
	assertSyn(t, got, []synHit{{1, 1, "unclosed {", ""}})
}

func TestSyntaxRule_MultipleUnclosedOrdered(t *testing.T) {
	t.Parallel()
	src := "}\n{\\begin{a}\n  {\\begin{b}\n"
	assertSyn(t, checkSyn(src), []synHit{
		{1, 1, "unmatched }", ""},
		{2, 1, "unclosed {", ""},
		{2, 2, `\begin{a} is never ended`, ""},
		{3, 3, "unclosed {", ""},
		{3, 4, `\begin{b} is never ended`, ""},
	})
}

func TestSyntaxRule_UTF16Columns(t *testing.T) {
	t.Parallel()
	assertSyn(t, checkSyn("🎉é}"), []synHit{{1, 4, "unmatched }", ""}})
}

// TestSyntaxRule_LongInputs runs inputs that would take quadratic time in
// a naive matcher (an env-stack search per unmatched \end, long name
// lookaheads); with these sizes a quadratic pass would run for minutes and
// hit the test timeout. No wall clock is measured.
func TestSyntaxRule_LongInputs(t *testing.T) {
	t.Parallel()
	const n = 50000
	cases := []struct {
		name string
		src  string
		want int
	}{
		{"open begins then foreign ends", strings.Repeat(`\begin{a}`, n) + strings.Repeat(`\end{z}`, n), n},
		{"stray ends", strings.Repeat(`\end{z}`, n), n},
		{"unclosed name args", strings.Repeat(`\begin{`+strings.Repeat("x", 60), n), n},
		{"long text", "{" + strings.Repeat("a ", 1<<20) + "}", 0},
		{"long verbatim", "\\begin{verbatim}" + strings.Repeat("{", 1<<20) + "\\end{verbatim}", 0},
		{"long comment", "%" + strings.Repeat("{", 1<<20), 0},
		{"many lines", strings.Repeat("\\begin{a}{x}\\end{a}\n", n), 0},
	}
	for _, c := range cases {
		if got := checkSyn(c.src); len(got) != c.want {
			t.Errorf("%s: got %d diagnostics, want %d", c.name, len(got), c.want)
		}
	}
}

func TestSyntaxRule_StableAndConcurrent(t *testing.T) {
	t.Parallel()
	src := "}{\\begin{a}\\begin{b}\\end{c}\n\\end{d}{"
	want := checkSyn(src)
	if len(want) == 0 {
		t.Fatal("expected diagnostics")
	}
	var wg sync.WaitGroup
	for range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if got := checkSyn(src); !reflect.DeepEqual(got, want) {
				t.Errorf("result differs: %+v", got)
			}
		}()
	}
	wg.Wait()
}

// realWorldPreamble is a typical hand-written book preamble.
const realWorldPreamble = `\documentclass[11pt,twoside,openright]{book}
\usepackage{fontspec}
\setmainfont{EB Garamond}[Numbers={OldStyle,Proportional}]
\usepackage[paperwidth=152mm,paperheight=229mm,inner=22mm,outer=16mm]{geometry}
\usepackage{xcolor}
\definecolor{accent}{HTML}{8A1C1C}
\usepackage{titlesec}
\titleformat{\chapter}[display]
  {\normalfont\Large\filcenter}
  {\MakeUppercase{\chaptertitlename}~\thechapter}
  {1em}
  {\Huge\itshape}
\titlespacing*{\chapter}{0pt}{-20pt}{40pt}
\usepackage{fancyhdr}
\pagestyle{fancy}
\fancyhf{}
\fancyhead[LE]{\thepage\quad\leftmark}
\fancyhead[RO]{\rightmark\quad\thepage}
\renewcommand{\headrulewidth}{0pt}
\usepackage{listings}
\lstset{basicstyle=\ttfamily\small, breaklines=true}
\newcommand{\lbrace}{\{}
\newcommand{\pct}{50\%}
\makeatletter
\renewcommand\@makefntext[1]{\noindent\makebox[1.8em][r]{\@makefnmark}#1}
\makeatother
\newenvironment{epigraph}[1]
  {\begin{flushright}\small\itshape\def\epiauthor{#1}}
  {\par\upshape--- \epiauthor\end{flushright}}
\newenvironment{boxed}{\begin{center}\begin{minipage}{.8\linewidth}}{\end{minipage}\end{center}}
% A commented-out experiment: \begin{tikzpicture} {
\usepackage[normalem]{ulem}
\usepackage{hyperref}
\hypersetup{colorlinks=true, linkcolor={accent}, pdftitle={A Book}}
`

func TestSyntaxRule_RealWorldPreamble(t *testing.T) {
	t.Parallel()
	if got := checkSyn(realWorldPreamble); got != nil {
		t.Fatalf("real-world preamble: %+v", got)
	}
}

// TestSyntaxRule_SolverOutputIsClean runs the rule over the preamble the
// solver generates for every engine, with defaults and with every AST
// feature forced and the optional packages turned on.
func TestSyntaxRule_SolverOutputIsClean(t *testing.T) {
	t.Parallel()
	cat := solver.NewCatalog()
	if err := cat.Register(append(solver.CoreOptionsA(), solver.CoreOptionsB()...)...); err != nil {
		t.Fatalf("register core catalog: %v", err)
	}
	reg := engines.DefaultRegistry()
	s := solver.NewSolver(cat, reg)
	g := workspace.NewDefaultPDFProfile("P", "PDF", "pdf", "C").PageGeometry
	forced := map[string]bool{}
	for _, id := range []string{
		solver.CoreXcolor, solver.CoreUlem, solver.CoreGraphicx, solver.CoreBooktabs,
		solver.CoreTabularx, solver.CoreHyperref, solver.CoreLuzMacros,
	} {
		forced[id] = true
	}
	inputs := map[string]func(string) solver.SolveInput{
		"defaults": func(e string) solver.SolveInput {
			return solver.SolveInput{EngineID: e, Mode: solver.Batch}
		},
		"full": func(e string) solver.SolveInput {
			return solver.SolveInput{
				EngineID: e,
				UserValues: map[string]any{
					solver.CoreSetspace:  "onehalf",
					solver.CoreFancyhdr:  true,
					solver.CoreTitlesec:  true,
					solver.CoreBookmark:  true,
					solver.CoreTocdepth:  float64(1),
					solver.CoreBabelID:   "english",
					solver.CoreMicrotype: true,
				},
				Forced: forced,
				Mode:   solver.Batch,
			}
		},
	}
	for _, eng := range reg.All() {
		for name, mk := range inputs {
			res, err := s.SolveWithPageGeometry(mk(eng.ID), g)
			if err != nil {
				t.Fatalf("%s/%s: solve: %v", eng.ID, name, err)
			}
			if !strings.Contains(res.PreambleTex, "{") {
				t.Fatalf("%s/%s: empty preamble:\n%s", eng.ID, name, res.PreambleTex)
			}
			got := SyntaxRule{}.Check(Input{EngineID: eng.ID, FilePath: "preamble.generated.tex", Source: res.PreambleTex})
			if got != nil {
				t.Errorf("%s/%s: PF-SYN-003 diagnostics on solver output: %+v\n%s", eng.ID, name, got, res.PreambleTex)
			}
		}
	}
}

// TestSyntaxRule_AssemblerGoldensAreClean runs the rule over every file of
// the LW-049 assembler goldens (preamble and each body unit, read as data).
func TestSyntaxRule_AssemblerGoldensAreClean(t *testing.T) {
	t.Parallel()
	paths, err := filepath.Glob(filepath.Join("..", "exporter", "testdata", "assemble", "*.golden"))
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) == 0 {
		t.Fatal("no assembler goldens found")
	}
	files := 0
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		for _, part := range strings.Split("\n"+string(data), "\n=== ")[1:] {
			head, body, _ := strings.Cut(part, "\n")
			if strings.HasPrefix(head, "assets:") {
				continue
			}
			files++
			got := SyntaxRule{}.Check(Input{EngineID: "lualatex", FilePath: head, Source: body})
			if got != nil {
				t.Errorf("%s / %s: %+v", filepath.Base(p), head, got)
			}
		}
	}
	if files < len(paths)*2 {
		t.Fatalf("only %d files found in %d goldens", files, len(paths))
	}
}
