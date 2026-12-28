package preflight

import (
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/benyallan/luz-writer/internal/compiler/engines"
	"github.com/benyallan/luz-writer/internal/compiler/solver"
	"github.com/benyallan/luz-writer/internal/domain/workspace"
)

func checkOrd(src string) []PreFlightDiagnostic {
	return PackageOrderRule{}.Check(Input{EngineID: "lualatex", FilePath: "preambles/custom.tex", Source: src})
}

type ordHit struct {
	sev       DiagnosticSeverity
	line, col int
	msgPart   string
	sugg      string
}

func assertOrd(t *testing.T, got []PreFlightDiagnostic, want []ordHit) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d diagnostics, want %d: %+v", len(got), len(want), got)
	}
	for i, w := range want {
		g := got[i]
		if g.RuleCode != "PF-ORD-002" || g.FilePath != "preambles/custom.tex" {
			t.Errorf("[%d] header = %q %q", i, g.RuleCode, g.FilePath)
		}
		if g.Severity != w.sev {
			t.Errorf("[%d] severity = %q, want %q", i, g.Severity, w.sev)
		}
		if g.Line != w.line || g.Column != w.col {
			t.Errorf("[%d] position = %d:%d, want %d:%d (%s)", i, g.Line, g.Column, w.line, w.col, g.Message)
		}
		if !strings.Contains(g.Message, w.msgPart) {
			t.Errorf("[%d] message %q does not contain %q", i, g.Message, w.msgPart)
		}
		if g.Suggestion != w.sugg {
			t.Errorf("[%d] suggestion = %q, want %q", i, g.Suggestion, w.sugg)
		}
	}
}

func TestPackageOrderRule_Code(t *testing.T) {
	var r Rule = PackageOrderRule{}
	if r.Code() != "PF-ORD-002" {
		t.Fatalf("Code() = %q", r.Code())
	}
}

func TestPackageOrderRule_HyperrefBeforeLaterPackages(t *testing.T) {
	t.Parallel()
	for _, pkg := range []string{"float", "geometry", "setspace", "titlesec"} {
		t.Run(pkg, func(t *testing.T) {
			t.Parallel()
			src := "\\usepackage{hyperref}\n\\usepackage{" + pkg + "}\n"
			assertOrd(t, checkOrd(src), []ordHit{
				{SeverityWarning, 2, 1, "package " + pkg + " is loaded after hyperref", "load " + pkg + " before hyperref"},
			})
		})
	}
}

func TestPackageOrderRule_CleverefBeforeHyperref(t *testing.T) {
	t.Parallel()
	src := "\\usepackage{cleveref}\n  \\usepackage[hidelinks]{hyperref}\n"
	assertOrd(t, checkOrd(src), []ordHit{
		{SeverityError, 2, 3, "loaded after cleveref", "load cleveref after hyperref"},
	})
}

func TestPackageOrderRule_UlemWithoutNormalem(t *testing.T) {
	t.Parallel()
	assertOrd(t, checkOrd(`\usepackage{ulem}`), []ordHit{
		{SeverityWarning, 1, 1, "without the normalem option", `\usepackage[normalem]{ulem}`},
	})
	assertOrd(t, checkOrd(`\usepackage[normalemx]{ulem}`), []ordHit{
		{SeverityWarning, 1, 1, "normalem", `\usepackage[normalem]{ulem}`},
	})
	for _, ok := range []string{
		`\usepackage[normalem]{ulem}`,
		`\usepackage[ normalem , other ]{ulem}`,
		`\RequirePackage[normalem]{ulem}`,
		"\\usepackage%\n[normalem]{ulem}",
	} {
		if got := checkOrd(ok); got != nil {
			t.Errorf("%q: got %+v, want nil", ok, got)
		}
	}
}

func TestPackageOrderRule_CorrectOrder(t *testing.T) {
	t.Parallel()
	src := `\documentclass{book}
\usepackage{float}
\usepackage[a5paper]{geometry}
\usepackage{setspace}
\usepackage{titlesec}
\usepackage[normalem]{ulem}
\usepackage[hidelinks]{hyperref}
\usepackage{cleveref}
`
	if got := checkOrd(src); got != nil {
		t.Fatalf("got %+v, want nil", got)
	}
	if got := checkOrd(""); got != nil {
		t.Fatalf("empty source: got %+v", got)
	}
	// cleveref without hyperref, and the later packages without hyperref,
	// are not ordering mistakes.
	if got := checkOrd(`\usepackage{cleveref}\usepackage{geometry}`); got != nil {
		t.Fatalf("no hyperref: got %+v", got)
	}
}

func TestPackageOrderRule_CommaSeparatedLists(t *testing.T) {
	t.Parallel()
	// Correct order inside one list.
	if got := checkOrd(`\usepackage{geometry,hyperref}`); got != nil {
		t.Fatalf("geometry,hyperref: got %+v", got)
	}
	// Wrong order inside one list: reported at the command.
	assertOrd(t, checkOrd(`\usepackage{hyperref, geometry}`), []ordHit{
		{SeverityWarning, 1, 1, "package geometry is loaded after hyperref", "load geometry before hyperref"},
	})
	// Lists across lines, with options, mixed with ulem and cleveref.
	src := "\\usepackage[x]{cleveref,\n  ulem}\n\\RequirePackage{setspace,hyperref,titlesec}\n"
	assertOrd(t, checkOrd(src), []ordHit{
		{SeverityWarning, 1, 1, "package ulem", `\usepackage[normalem]{ulem}`},
		{SeverityWarning, 3, 1, "package titlesec is loaded after hyperref", "load titlesec before hyperref"},
		{SeverityError, 3, 1, "loaded after cleveref", "load cleveref after hyperref"},
	})
}

func TestPackageOrderRule_RequirePackageCountsAsLoad(t *testing.T) {
	t.Parallel()
	assertOrd(t, checkOrd("\\RequirePackage{hyperref}\n\\usepackage{geometry}"), []ordHit{
		{SeverityWarning, 2, 1, "geometry", "load geometry before hyperref"},
	})
	assertOrd(t, checkOrd("\\usepackage{hyperref}\n\\RequirePackage{float}"), []ordHit{
		{SeverityWarning, 2, 1, "float", "load float before hyperref"},
	})
}

func TestPackageOrderRule_FirstLoadWins(t *testing.T) {
	t.Parallel()
	// geometry is loaded before hyperref; its later reload is a no-op.
	src := "\\usepackage{geometry}\n\\usepackage{hyperref}\n\\usepackage{geometry}\n"
	if got := checkOrd(src); got != nil {
		t.Fatalf("got %+v, want nil", got)
	}
	// The first ulem load decides.
	if got := checkOrd("\\usepackage[normalem]{ulem}\n\\usepackage{ulem}"); got != nil {
		t.Fatalf("ulem reload: got %+v", got)
	}
}

func TestPackageOrderRule_CommentsAndVerbatimIgnored(t *testing.T) {
	t.Parallel()
	for name, src := range map[string]string{
		"percent comment": "% \\usepackage{hyperref}\n\\usepackage{geometry}\n%\\usepackage{ulem}\n",
		"verbatim":        "\\begin{verbatim}\n\\usepackage{hyperref}\n\\end{verbatim}\n\\usepackage{geometry}\n",
		"comment env":     "\\begin{comment}\n\\usepackage{cleveref}\n\\usepackage{ulem}\n\\end{comment}\n\\usepackage{hyperref}\n",
	} {
		if got := checkOrd(src); got != nil {
			t.Errorf("%s: got %+v, want nil", name, got)
		}
	}
}

func TestPackageOrderRule_NotMatched(t *testing.T) {
	t.Parallel()
	for _, src := range []string{
		`\usepackage{hyperref}\usepackage{geometryx}`,             // different package
		`\usepackage{hyperref}\usepackage{\pkg}`,                  // non-literal list
		`\usepackage{hyperref}\usepackagex{geometry}`,             // different command
		`\usepackage{hyperref}\PassOptionsToPackage{a}{geometry}`, // not a load
		`\usepackage{ulemx}`,
	} {
		if got := checkOrd(src); got != nil {
			t.Errorf("%q: got %+v, want nil", src, got)
		}
	}
}

func TestPackageOrderRule_StableOrderAndColumns(t *testing.T) {
	t.Parallel()
	src := "\\usepackage{ulem}\\usepackage{hyperref}\n\\usepackage{titlesec,setspace} \\usepackage{float,geometry}\n\\usepackage{cleveref}\n"
	want := []ordHit{
		{SeverityWarning, 1, 1, "ulem", `\usepackage[normalem]{ulem}`},
		{SeverityWarning, 2, 1, "package setspace", "load setspace before hyperref"},
		{SeverityWarning, 2, 1, "package titlesec", "load titlesec before hyperref"},
		{SeverityWarning, 2, 32, "package float", "load float before hyperref"},
		{SeverityWarning, 2, 32, "package geometry", "load geometry before hyperref"},
	}
	first := checkOrd(src)
	assertOrd(t, first, want)
	for range 20 {
		if got := checkOrd(src); !reflect.DeepEqual(got, first) {
			t.Fatalf("non-deterministic output:\n%+v\n%+v", got, first)
		}
	}
}

func TestPackageOrderRule_ConcurrentUse(t *testing.T) {
	t.Parallel()
	src := "\\usepackage{cleveref,hyperref,geometry,ulem}\n"
	want := checkOrd(src)
	var wg sync.WaitGroup
	for range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if got := checkOrd(src); !reflect.DeepEqual(got, want) {
				t.Errorf("concurrent result differs: %+v", got)
			}
		}()
	}
	wg.Wait()
}

// TestPackageOrderRule_SolverOutputIsClean runs the rule over the preamble
// the solver generates for every engine, with every AST feature forced and
// the optional packages turned on: the solver's own order must never trip
// PF-ORD-002.
func TestPackageOrderRule_SolverOutputIsClean(t *testing.T) {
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
			if !strings.Contains(res.PreambleTex, "{geometry}") {
				t.Fatalf("%s/%s: preamble does not load geometry:\n%s", eng.ID, name, res.PreambleTex)
			}
			if name == "full" {
				for _, pkg := range []string{"setspace", "titlesec", "ulem", "hyperref"} {
					if !strings.Contains(res.PreambleTex, "{"+pkg+"}") {
						t.Fatalf("%s/%s: preamble does not load %s:\n%s", eng.ID, name, pkg, res.PreambleTex)
					}
				}
			}
			got := PackageOrderRule{}.Check(Input{EngineID: eng.ID, FilePath: "preamble.generated.tex", Source: res.PreambleTex})
			if got != nil {
				t.Errorf("%s/%s: PF-ORD-002 diagnostics on solver output: %+v\n%s", eng.ID, name, got, res.PreambleTex)
			}
		}
	}
}

// LW-156: names and options in `^^` notation.
func TestPackageOrderRule_EncodedNames(t *testing.T) {
	assertOrd(t, checkOrd("\\usepackage{hyper^^72ef}\n\\usepackage{geo^^6detry}\n\\usepackage[normal^^65m]{ulem}"), []ordHit{
		{SeverityWarning, 2, 1, "package geometry is loaded after hyperref", "load geometry before hyperref"},
	})
	assertOrd(t, checkOrd("\\usepackage{hyperref}\n\\usepackage{geo^^zmetry}\n\\usepackage{geometr^^}"), nil)
	// Only pdflatex does not read ^^^^xxxx.
	src := "\\usepackage{hyperref}\n\\usepackage{geo^^^^006detry}"
	assertOrd(t, checkOrd(src), []ordHit{
		{SeverityWarning, 2, 1, "package geometry is loaded after hyperref", "load geometry before hyperref"},
	})
	assertOrd(t, PackageOrderRule{}.Check(Input{EngineID: "pdflatex", FilePath: "preambles/custom.tex", Source: src}), nil)
}
