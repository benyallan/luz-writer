package exporter

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/benyallan/luz-writer/internal/compiler/engines"
	"github.com/benyallan/luz-writer/internal/compiler/solver"
	"github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/preflight"
)

func preambleWarnings(rep preflight.Report) (msgs []string) {
	for _, d := range rep.Diagnostics {
		if d.RuleCode == preflight.PreambleCode {
			if d.Severity != preflight.SeverityWarning || d.FilePath != "project.luz.json" || d.Suggestion == "" {
				msgs = append(msgs, "unexpected: "+d.Message)
				continue
			}
			msgs = append(msgs, d.Message)
		}
	}
	return msgs
}

// warningSolver is the Core catalog and three options of a plugin that need what is not there.
func warningSolver(t *testing.T) *solver.Solver {
	t.Helper()
	opt := func(name string, weight int, control string, def any, requires ...string) solver.PreambleOption {
		return solver.PreambleOption{
			ID: "org.test." + name, Namespace: "org.test", Category: "page", Label: name, Control: control, DefaultValue: def,
			Weight: weight, Requires: requires, EmitByEngine: map[string]string{"*": "% " + name + " {{.Value}}"},
		}
	}
	cat := solver.NewCatalog()
	if err := cat.Register(append(append(solver.CoreOptionsA(), solver.CoreOptionsB()...),
		opt("needs", 500, solver.ControlToggle, true, "org.test.gap"),
		opt("gap", 499, solver.ControlDimension, ""),
		opt("ghost", 501, solver.ControlToggle, true, "org.test.nowhere"),
		opt("class", 120, solver.ControlToggle, true, "org.test.classgap"),
		opt("classgap", 119, solver.ControlDimension, ""))...); err != nil {
		t.Fatal(err)
	}
	return solver.NewSolver(cat, nil)
}

// The export goes on, and its report, like the check before it, holds what the solver had to say.
func TestExport_ReportsSolverWarnings(t *testing.T) {
	t.Parallel()
	const (
		class  = `preamble of profile "Print": option "org.test.class" switched off: it requires "org.test.classgap", which has no value`
		needs  = `preamble of profile "Print": option "org.test.needs" switched off: it requires "org.test.gap", which has no value`
		ghost  = `preamble of profile "Print": option "org.test.ghost" requires unknown option "org.test.nowhere"`
		values = `preamble of profile "Print": option "core.document_class": invalid value "nope" ignored, default used`
	)
	for name, tc := range map[string]struct {
		custom bool
		want   []string
	}{
		"solver":      {false, []string{values, class, ghost, needs}},
		"custom file": {true, []string{values, class}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, _ := plProject(t, map[string]string{"preambles/custom.tex": "\\usepackage{microtype}\n"})
			m, err := s.Active()
			if err != nil {
				t.Fatal(err)
			}
			p := plProfile(m.Compositions[0].ID)
			p.PreambleValues = map[string]any{"core.document_class": "nope"}
			if tc.custom {
				p = plCustom(p)
			}
			sv := warningSolver(t)

			check := func(what string, rep preflight.Report, err error) {
				t.Helper()
				if err != nil || rep.Blocked {
					t.Fatalf("%s: blocked %v, %v", what, rep.Blocked, err)
				}
				if got := preambleWarnings(rep); strings.Join(got, "\n") != strings.Join(tc.want, "\n") {
					t.Errorf("%s:\n got  %s\n want %s", what, strings.Join(got, "\n      "), strings.Join(tc.want, "\n      "))
				}
			}
			rep, err := NewProjectPreflight(s, nil, sv).Run(context.Background(), p)
			check("check", rep, err)

			pp := plPipeline(t, s, &fakeTex{}, 3)
			pp.deps.Solver = sv
			if !tc.custom { // a custom preamble needs the sandbox to run
				res := pp.Run(context.Background(), p, nil)
				check("pdf", res.Preflight, res.Err)
				if len(res.Artifacts) != 1 {
					t.Errorf("pdf: %d artifacts, want 1", len(res.Artifacts))
				}
			}
			p.TargetFormat, p.OutputPattern = workspace.FormatTexBundle, "exports/{projectSlug}-{profileSlug}.zip"
			res := NewTexBundlePipeline(TexBundleDeps{Workspace: s, Solver: sv}).Run(context.Background(), p, nil)
			check("tex-bundle", res.Preflight, res.Err)
		})
	}
}

// A profile as the app creates it gives no such warning, on any engine.
func TestExport_CoreOptionsGiveNoWarnings(t *testing.T) {
	t.Parallel()
	s, _ := plProject(t, nil)
	m, err := s.Active()
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []string{engines.EngineLuaLaTeX, engines.EngineXeLaTeX, engines.EnginePDFLaTeX} {
		p := plProfile(m.Compositions[0].ID)
		p.EngineID = e
		rep, err := NewProjectPreflight(s, nil, coreSolver(t)).Run(context.Background(), p)
		if err != nil {
			t.Fatal(err)
		}
		if got := preambleWarnings(rep); len(got) != 0 {
			b, _ := json.Marshal(got)
			t.Errorf("%s: %s", e, b)
		}
	}
}
