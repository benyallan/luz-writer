package solver

import (
	"errors"
	"slices"
	"testing"

	"github.com/benyallan/luz-writer/internal/compiler/engines"
)

func TestSolver_SolveClassBand_CoreCatalog(t *testing.T) {
	t.Parallel()
	s := svCoreSolver(t)
	cases := []struct {
		name string
		user map[string]any
		want string
	}{
		{"default", nil, "\\documentclass{book}\n"},
		{"chosen", map[string]any{CoreDocumentClassID: "memoir"}, "\\documentclass{memoir}\n"},
		{"switched off", map[string]any{CoreDocumentClassID: nil}, ""},
		{"invalid falls back", map[string]any{CoreDocumentClassID: "beamer"}, "\\documentclass{book}\n"},
		// Values of other categories are ignored, even ones that would render.
		{"other bands ignored", map[string]any{CoreMainFontID: "Libertinus Serif", CoreBabelID: "english"}, "\\documentclass{book}\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			for _, eng := range svEngines {
				res, err := s.SolveClassBand(eng, c.user)
				if err != nil {
					t.Fatalf("%s: %v", eng, err)
				}
				if res.PreambleTex != c.want {
					t.Errorf("%s: PreambleTex = %q, want %q", eng, res.PreambleTex, c.want)
				}
				for _, o := range res.Options {
					if o.ID != CoreDocumentClassID {
						t.Errorf("%s: option %s outside the class band in result", eng, o.ID)
					}
				}
			}
		})
	}
}

func TestSolver_SolveClassBand_RequiresOutsideBandIgnored(t *testing.T) {
	t.Parallel()
	cls := svOpt("t.x.cls", 100, `\documentclass{book}`)
	cls.DefaultValue = true
	cls.Requires = []string{"t.x.pkg", "t.x.nowhere", "t.x.pass"}
	pass := svOpt("t.x.pass", 149, `\PassOptionsToPackage{x}{y}`)
	pkg := svOpt("t.x.pkg", 150, `\usepackage{pkg}`)
	pkg.DefaultValue = true
	s := NewSolver(svCatalog(t, []PreambleOption{cls, pass, pkg}), nil)
	res, err := s.SolveClassBand(engines.EngineLuaLaTeX, nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := "\\PassOptionsToPackage{x}{y}\n\\documentclass{book}\n"; res.PreambleTex != want {
		t.Errorf("PreambleTex = %q, want %q", res.PreambleTex, want)
	}
	// t.pass, in the band, is activated and comes first now; t.pkg is not missed.
	if !slices.Equal(res.OrderedIDs, []string{"t.x.pass", "t.x.cls"}) {
		t.Errorf("OrderedIDs = %v", res.OrderedIDs)
	}
	if len(res.Issues) != 1 || res.Issues[0].Code != IssueUnknownRequirement || res.Issues[0].OptionB != "t.x.nowhere" {
		t.Errorf("Issues = %+v, want only the unknown t.nowhere", res.Issues)
	}
	// The catalog keeps the requirement.
	if o, _ := s.cat.Get("t.x.cls"); !slices.Contains(o.Requires, "t.x.pkg") {
		t.Errorf("Requires of the catalog = %v", o.Requires)
	}
}

func TestSolver_SolveClassBand_Errors(t *testing.T) {
	t.Parallel()
	a := svOpt("t.x.a", 110, `\a`)
	a.ConflictsWith = []string{"t.x.b"}
	b := svOpt("t.x.b", 120, `\b`)
	s := NewSolver(svCatalog(t, []PreambleOption{a, b}), nil)
	if _, err := s.SolveClassBand(engines.EngineLuaLaTeX, map[string]any{"t.x.a": true, "t.x.b": true}); !errors.Is(err, ErrPreambleConflict) {
		t.Errorf("conflict: err = %v, want ErrPreambleConflict", err)
	}
	if _, err := s.SolveClassBand("nope", nil); !errors.Is(err, engines.ErrEngineNotFound) {
		t.Errorf("engine: err = %v, want ErrEngineNotFound", err)
	}
}
