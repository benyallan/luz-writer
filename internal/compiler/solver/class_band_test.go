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
	cls := svOpt("t.cls", 100, `\documentclass{book}`)
	cls.DefaultValue = true
	cls.Requires = []string{"t.pkg"}
	pass := svOpt("t.pass", 149, `\PassOptionsToPackage{x}{y}`)
	pkg := svOpt("t.pkg", 150, `\usepackage{pkg}`)
	pkg.DefaultValue = true
	s := NewSolver(svCatalog(t, []PreambleOption{cls, pass, pkg}), nil)
	res, err := s.SolveClassBand(engines.EngineLuaLaTeX, map[string]any{"t.pass": true})
	if err != nil {
		t.Fatal(err)
	}
	if want := "\\documentclass{book}\n\\PassOptionsToPackage{x}{y}\n"; res.PreambleTex != want {
		t.Errorf("PreambleTex = %q, want %q", res.PreambleTex, want)
	}
	if !slices.Equal(res.OrderedIDs, []string{"t.cls", "t.pass"}) {
		t.Errorf("OrderedIDs = %v", res.OrderedIDs)
	}
}

func TestSolver_SolveClassBand_Errors(t *testing.T) {
	t.Parallel()
	a := svOpt("t.a", 110, `\a`)
	a.ConflictsWith = []string{"t.b"}
	b := svOpt("t.b", 120, `\b`)
	s := NewSolver(svCatalog(t, []PreambleOption{a, b}), nil)
	if _, err := s.SolveClassBand(engines.EngineLuaLaTeX, map[string]any{"t.a": true, "t.b": true}); !errors.Is(err, ErrPreambleConflict) {
		t.Errorf("conflict: err = %v, want ErrPreambleConflict", err)
	}
	if _, err := s.SolveClassBand("nope", nil); !errors.Is(err, engines.ErrEngineNotFound) {
		t.Errorf("engine: err = %v, want ErrEngineNotFound", err)
	}
}
