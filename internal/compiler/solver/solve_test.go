package solver

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"math"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	"github.com/benyallan/luz-writer/internal/compiler/engines"
	"github.com/benyallan/luz-writer/internal/compiler/texgen"
	"github.com/benyallan/luz-writer/internal/domain/workspace"
)

var svUpdate = flag.Bool("update", false, "rewrite testdata/*.golden from the current output")

var svEngines = []string{engines.EngineLuaLaTeX, engines.EngineXeLaTeX, engines.EnginePDFLaTeX}

// svCoreOptions is the merged core catalog (part A + part B).
func svCoreOptions() []PreambleOption {
	return append(CoreOptionsA(), CoreOptionsB()...)
}

// svCatalog registers opts one by one in the given order.
func svCatalog(t *testing.T, opts []PreambleOption) *Catalog {
	t.Helper()
	c := NewCatalog()
	for _, o := range opts {
		if err := c.Register(o); err != nil {
			t.Fatalf("Register %s: %v", o.ID, err)
		}
	}
	return c
}

func svCoreSolver(t *testing.T) *Solver {
	t.Helper()
	return NewSolver(svCatalog(t, svCoreOptions()), engines.DefaultRegistry())
}

// svOpt is a minimal valid toggle option for synthetic catalogs.
func svOpt(id string, weight int, tex string) PreambleOption {
	return PreambleOption{
		ID:           id,
		Namespace:    "t.x",
		Category:     "test",
		Label:        id,
		Control:      ControlToggle,
		DefaultValue: false,
		Weight:       weight,
		EmitByEngine: map[string]string{EmitFallbackEngine: tex},
	}
}

func svGeometry() workspace.PageGeometry {
	return workspace.NewDefaultPDFProfile("P", "PDF", "pdf", "C").PageGeometry
}

// svFullInput is a configuration that touches most of the catalog: every
// detector feature forced, non-default visible values and a font.
func svFullInput(engineID string) SolveInput {
	return SolveInput{
		EngineID: engineID,
		UserValues: map[string]any{
			CoreDocumentClassID: "report",
			CoreBabelID:         "english",
			CoreMainFontID:      "TeX Gyre Pagella",
			CoreSetspace:        "onehalf",
			CoreParagraphStyle:  "parskip",
			CoreFancyhdr:        true,
			CoreTitlesec:        true,
			CoreTocdepth:        float64(1), // JSON numbers decode as float64
			CoreBookmark:        true,
		},
		Forced: map[string]bool{
			detectXcolor: true, detectUlem: true, detectGraphicx: true, detectBooktabs: true,
			detectTabularx: true, detectHyperref: true, detectLuzMacros: true,
		},
		Mode: Batch,
	}
}

func svGolden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name+".golden")
	if *svUpdate {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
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
		t.Errorf("%s mismatch\n--- got ---\n%s\n--- want ---\n%s", path, got, want)
	}
}

// TestSolver_Solve_GoldenPreambles checks the rendered preamble of the merged
// core catalog for every engine, with default values and with the full
// configuration plus the default export profile geometry.
func TestSolver_Solve_GoldenPreambles(t *testing.T) {
	t.Parallel()
	s := svCoreSolver(t)
	for _, eng := range svEngines {
		res, err := s.Solve(SolveInput{EngineID: eng, Mode: Batch})
		if err != nil {
			t.Fatalf("%s defaults: %v", eng, err)
		}
		if len(res.Issues) != 0 {
			t.Errorf("%s defaults: unexpected issues %+v", eng, res.Issues)
		}
		svGolden(t, "preamble_"+eng+"_defaults", res.PreambleTex)

		res, err = s.SolveWithPageGeometry(svFullInput(eng), svGeometry())
		if err != nil {
			t.Fatalf("%s full: %v", eng, err)
		}
		svGolden(t, "preamble_"+eng+"_full", res.PreambleTex)
	}
}

// TestSolver_Solve_Deterministic shuffles the catalog registration order and
// the UserValues/Forced insertion order: the whole result, PreambleTex
// included, must be byte-identical.
func TestSolver_Solve_Deterministic(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewPCG(38, 38))
	for _, eng := range svEngines {
		base := svFullInput(eng)
		ref, err := svCoreSolver(t).SolveWithPageGeometry(base, svGeometry())
		if err != nil {
			t.Fatal(err)
		}
		refJSON, _ := json.Marshal(ref)
		for i := range 25 {
			opts := svCoreOptions()
			rng.Shuffle(len(opts), func(a, b int) { opts[a], opts[b] = opts[b], opts[a] })
			in := SolveInput{EngineID: eng, Mode: base.Mode,
				UserValues: map[string]any{}, Forced: map[string]bool{}}
			keys := slices.Collect(func(yield func(string) bool) {
				for k := range base.UserValues {
					if !yield(k) {
						return
					}
				}
			})
			slices.Sort(keys)
			rng.Shuffle(len(keys), func(a, b int) { keys[a], keys[b] = keys[b], keys[a] })
			for _, k := range keys {
				in.UserValues[k] = base.UserValues[k]
			}
			for k, v := range base.Forced {
				in.Forced[k] = v
			}
			got, err := NewSolver(svCatalog(t, opts), engines.DefaultRegistry()).SolveWithPageGeometry(in, svGeometry())
			if err != nil {
				t.Fatal(err)
			}
			if got.PreambleTex != ref.PreambleTex {
				t.Fatalf("%s run %d: PreambleTex differs\n%s\nvs\n%s", eng, i, got.PreambleTex, ref.PreambleTex)
			}
			gotJSON, _ := json.Marshal(got)
			if string(gotJSON) != string(refJSON) {
				t.Fatalf("%s run %d: result JSON differs", eng, i)
			}
		}
	}
}

func svConflictSolver(t *testing.T) *Solver {
	t.Helper()
	a := svOpt("t.x.a", 300, `\usepackage{a}`)
	a.ConflictsWith = []string{"t.x.b"}
	b := svOpt("t.x.b", 310, `\usepackage{b}`)
	return NewSolver(svCatalog(t, []PreambleOption{a, b}), nil)
}

func TestSolver_Solve_BatchConflictAborts(t *testing.T) {
	t.Parallel()
	res, err := svConflictSolver(t).Solve(SolveInput{
		EngineID:   engines.EngineLuaLaTeX,
		UserValues: map[string]any{"t.x.a": true, "t.x.b": true},
		Mode:       Batch,
	})
	if !errors.Is(err, ErrPreambleConflict) {
		t.Fatalf("err = %v, want ErrPreambleConflict", err)
	}
	if res.PreambleTex != "" {
		t.Errorf("PreambleTex = %q, want empty", res.PreambleTex)
	}
	if len(res.OrderedIDs) != 0 || res.OrderedIDs == nil {
		t.Errorf("OrderedIDs = %#v, want empty non-nil", res.OrderedIDs)
	}
	want := []ValidationIssue{{Severity: SeverityConflict, Code: IssueOptionConflict,
		Message: `option "t.x.a" conflicts with option "t.x.b"`, OptionA: "t.x.a", OptionB: "t.x.b"}}
	if !reflect.DeepEqual(res.Issues, want) {
		t.Errorf("Issues = %+v, want %+v", res.Issues, want)
	}
}

func TestSolver_Solve_InteractiveConflictRenders(t *testing.T) {
	t.Parallel()
	res, err := svConflictSolver(t).Solve(SolveInput{
		EngineID:   engines.EngineLuaLaTeX,
		UserValues: map[string]any{"t.x.a": true, "t.x.b": true},
		Mode:       Interactive,
	})
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if len(res.Issues) != 1 || res.Issues[0].Code != IssueOptionConflict {
		t.Fatalf("Issues = %+v, want one conflict", res.Issues)
	}
	if want := "\\usepackage{a}\n\\usepackage{b}\n"; res.PreambleTex != want {
		t.Errorf("PreambleTex = %q, want %q", res.PreambleTex, want)
	}
	if !reflect.DeepEqual(res.OrderedIDs, []string{"t.x.a", "t.x.b"}) {
		t.Errorf("OrderedIDs = %v", res.OrderedIDs)
	}
}

func TestSolver_Solve_CycleWrapped(t *testing.T) {
	t.Parallel()
	a := svOpt("t.x.a", 300, `A`)
	a.After = []string{"t.x.b"}
	b := svOpt("t.x.b", 310, `B`)
	b.After = []string{"t.x.a"}
	c := svOpt("t.x.c", 320, `C`)
	s := NewSolver(svCatalog(t, []PreambleOption{a, b, c}), nil)
	for _, mode := range []SolveMode{Interactive, Batch} {
		res, err := s.Solve(SolveInput{UserValues: map[string]any{"t.x.a": true, "t.x.b": true, "t.x.c": true}, Mode: mode})
		var cyc *ErrCyclicPreambleDependency
		if !errors.As(err, &cyc) {
			t.Fatalf("mode %d: err = %v, want *ErrCyclicPreambleDependency", mode, err)
		}
		if errors.Unwrap(err) != cyc {
			t.Errorf("mode %d: cycle error is not wrapped with %%w: %v", mode, err)
		}
		if !reflect.DeepEqual(cyc.Nodes, []string{"t.x.a", "t.x.b"}) {
			t.Errorf("Nodes = %v", cyc.Nodes)
		}
		if res.PreambleTex != "" || res.OrderedIDs == nil || len(res.OrderedIDs) != 0 {
			t.Errorf("mode %d: PreambleTex=%q OrderedIDs=%#v, want empty", mode, res.PreambleTex, res.OrderedIDs)
		}
		if len(res.Options) != 3 {
			t.Errorf("mode %d: Options = %+v", mode, res.Options)
		}
	}
}

// TestSolver_Solve_ForcedBeforeStage2 checks that a Forced option is active
// before stage 2, so its Requires are auto-activated with it as the requirer.
func TestSolver_Solve_ForcedBeforeStage2(t *testing.T) {
	t.Parallel()
	dep := svOpt("t.x.dep", 300, `DEP`)
	top := svOpt("t.x.top", 400, `TOP`)
	top.Hidden = true
	top.Requires = []string{"t.x.dep"}
	s := NewSolver(svCatalog(t, []PreambleOption{dep, top}), nil)

	res, err := s.Solve(SolveInput{Forced: map[string]bool{"t.x.top": true, "t.x.unknown": true, "t.x.dep": false}})
	if err != nil {
		t.Fatal(err)
	}
	want := []OptionState{
		{ID: "t.x.dep", Active: true, Value: false, AutoActivatedBy: "t.x.top"},
		{ID: "t.x.top", Active: true, Value: true},
	}
	if !reflect.DeepEqual(res.Options, want) {
		t.Errorf("Options = %+v, want %+v", res.Options, want)
	}
	if res.PreambleTex != "DEP\nTOP\n" {
		t.Errorf("PreambleTex = %q", res.PreambleTex)
	}
}

// TestSolver_Solve_ForcedCoreFeatures forces every detector option and checks
// each is emitted on every engine.
func TestSolver_Solve_ForcedCoreFeatures(t *testing.T) {
	t.Parallel()
	s := svCoreSolver(t)
	forced := svFullInput("").Forced
	for _, eng := range svEngines {
		res, err := s.Solve(SolveInput{EngineID: eng, Forced: forced, Mode: Batch})
		if err != nil {
			t.Fatal(err)
		}
		for id := range forced {
			if !slices.Contains(res.OrderedIDs, id) {
				t.Errorf("%s: forced %s not in OrderedIDs %v", eng, id, res.OrderedIDs)
			}
		}
		for _, want := range []string{`\usepackage[HTML]{xcolor}`, `\usepackage[normalem]{ulem}`,
			`\usepackage{graphicx}`, `\usepackage{booktabs}`, `\usepackage{tabularx}`, `\usepackage[hidelinks]{hyperref}`} {
			if !strings.Contains(res.PreambleTex, want+"\n") {
				t.Errorf("%s: preamble lacks %s", eng, want)
			}
		}
	}
}

// TestSolver_Solve_ForcedDisabledByEngineStaysOff: Forced never overrides the
// engine filter.
func TestSolver_Solve_ForcedDisabledByEngineStaysOff(t *testing.T) {
	t.Parallel()
	res, err := svCoreSolver(t).Solve(SolveInput{EngineID: engines.EnginePDFLaTeX,
		Forced: map[string]bool{CoreFontspecID: true}})
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(res.OrderedIDs, CoreFontspecID) || strings.Contains(res.PreambleTex, "fontspec") {
		t.Errorf("fontspec emitted on pdflatex: %v", res.OrderedIDs)
	}
}

// TestSolver_Solve_HiddenUserValuesIgnored: persisted values of hidden options
// never reach the preamble, including an injected core.geometry key list.
func TestSolver_Solve_HiddenUserValuesIgnored(t *testing.T) {
	t.Parallel()
	injected := "a4paper],landscape,[x=1"
	user := map[string]any{
		CoreGeometryID:      injected,
		CoreXcolor:          true,
		CoreLuzMacros:       false,
		CoreHyperref:        true,
		CoreDocumentClassID: "article",
	}
	s := svCoreSolver(t)
	for _, eng := range svEngines {
		res, err := s.Solve(SolveInput{EngineID: eng, UserValues: user, Mode: Batch})
		if err != nil {
			t.Fatal(err)
		}
		for _, bad := range []string{"a4paper", "landscape", "x=1", "geometry", "xcolor", "hyperref"} {
			if strings.Contains(res.PreambleTex, bad) {
				t.Errorf("%s: %q reached the preamble:\n%s", eng, bad, res.PreambleTex)
			}
		}
		if !strings.Contains(res.PreambleTex, `\newcommand{\luzscenebreak}`) {
			t.Errorf("%s: luz macros switched off by a hidden user value", eng)
		}
		if !strings.HasPrefix(res.PreambleTex, `\documentclass{article}`+"\n") {
			t.Errorf("%s: visible user value not applied", eng)
		}
		st := svState(t, res, CoreGeometryID)
		if st.Active || st.Value != "" {
			t.Errorf("%s: geometry state = %+v, want inactive default", eng, st)
		}
	}
}

// TestSolver_SolveWithPageGeometry_ProfileWins: the profile geometry activates
// core.geometry and overrides any injected persisted value.
func TestSolver_SolveWithPageGeometry_ProfileWins(t *testing.T) {
	t.Parallel()
	want, err := CoreAGeometryValue(svGeometry())
	if err != nil {
		t.Fatal(err)
	}
	for _, injected := range []string{"a4paper]{geometry}\\usepackage{evil", "x=1,landscape", "]"} {
		res, err := svCoreSolver(t).SolveWithPageGeometry(SolveInput{
			EngineID:   engines.EngineLuaLaTeX,
			UserValues: map[string]any{CoreGeometryID: injected},
		}, svGeometry())
		if err != nil {
			t.Fatal(err)
		}
		line := `\usepackage[` + want + `]{geometry}`
		if strings.Count(res.PreambleTex, "geometry") != 1 || !strings.Contains(res.PreambleTex, line+"\n") {
			t.Errorf("injected %q: preamble:\n%s", injected, res.PreambleTex)
		}
		for _, bad := range []string{"a4paper", "evil", "landscape", "x=1"} {
			if strings.Contains(res.PreambleTex, bad) {
				t.Errorf("injected %q: %q reached the preamble", injected, bad)
			}
		}
		if st := svState(t, res, CoreGeometryID); !st.Active || st.Value != want {
			t.Errorf("geometry state = %+v", st)
		}
	}
}

func TestSolver_SolveWithPageGeometry_InvalidGeometry(t *testing.T) {
	t.Parallel()
	g := svGeometry()
	g.TrimWidthMm = -1
	res, err := svCoreSolver(t).SolveWithPageGeometry(SolveInput{}, g)
	if !errors.Is(err, workspace.ErrInvalidPageGeometry) {
		t.Fatalf("err = %v, want ErrInvalidPageGeometry", err)
	}
	if res.PreambleTex != "" || res.Options == nil || res.Issues == nil || res.OrderedIDs == nil {
		t.Errorf("result = %+v", res)
	}
}

// TestSolver_Solve_EmitsOnActiveNotValue: an auto-activated toggle keeps
// Value=false from its default but is Active, so it is emitted.
func TestSolver_Solve_EmitsOnActiveNotValue(t *testing.T) {
	t.Parallel()
	res, err := svCoreSolver(t).Solve(SolveInput{UserValues: map[string]any{CoreBookmark: true}})
	if err != nil {
		t.Fatal(err)
	}
	st := svState(t, res, CoreHyperref)
	if !st.Active || st.Value != false || st.AutoActivatedBy != CoreBookmark {
		t.Fatalf("hyperref state = %+v, want Active, Value=false, AutoActivatedBy bookmark", st)
	}
	if !strings.HasSuffix(res.PreambleTex, "\\usepackage[hidelinks]{hyperref}\n\\usepackage{bookmark}\n") {
		t.Errorf("preamble tail:\n%s", res.PreambleTex)
	}

	// And a disabled option is never emitted, even with a true value.
	res, err = svCoreSolver(t).Solve(SolveInput{EngineID: engines.EnginePDFLaTeX,
		UserValues: map[string]any{CoreFontspecID: true, CoreMainFontID: "Foo"}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(res.PreambleTex, "fontspec") || strings.Contains(res.PreambleTex, "setmainfont") {
		t.Errorf("disabled options emitted:\n%s", res.PreambleTex)
	}
}

func TestSolver_Solve_EmptySlicesEncodeAsArrays(t *testing.T) {
	t.Parallel()
	cases := map[string]func() (SolveResult, error){
		"empty catalog": func() (SolveResult, error) { return NewSolver(nil, nil).Solve(SolveInput{}) },
		"unknown engine": func() (SolveResult, error) {
			return svCoreSolver(t).Solve(SolveInput{EngineID: "luatex"})
		},
		"no issues": func() (SolveResult, error) { return svCoreSolver(t).Solve(SolveInput{}) },
	}
	for name, run := range cases {
		res, _ := run()
		b, err := json.Marshal(res)
		if err != nil {
			t.Fatal(err)
		}
		js := string(b)
		for _, key := range []string{`"options":[`, `"issues":[`, `"orderedIds":[`} {
			if !strings.Contains(js, key) {
				t.Errorf("%s: %s missing in %s", name, key, js)
			}
		}
		if strings.Contains(js, "null") {
			t.Errorf("%s: null in %s", name, js)
		}
	}
}

func TestSolver_Solve_EngineSelection(t *testing.T) {
	t.Parallel()
	s := svCoreSolver(t)
	res, err := s.Solve(SolveInput{})
	if err != nil || res.EngineID != engines.EngineLuaLaTeX {
		t.Errorf("default engine: id=%q err=%v", res.EngineID, err)
	}
	_, err = s.Solve(SolveInput{EngineID: "LuaLaTeX"})
	if !errors.Is(err, engines.ErrEngineNotFound) {
		t.Errorf("unknown engine err = %v", err)
	}
}

func TestSolver_Solve_InvalidUserValueFallsBack(t *testing.T) {
	t.Parallel()
	res, err := svCoreSolver(t).Solve(SolveInput{UserValues: map[string]any{
		CoreBabelID:     "klingon",
		CoreTocdepth:    2.5,
		CoreCsquotesID:  "yes",
		"plugin.absent": 1,
		CoreFancyhdr:    nil, // explicit nil: off, no issue
	}})
	if err != nil {
		t.Fatal(err)
	}
	var codes []string
	for _, is := range res.Issues {
		codes = append(codes, is.Code+":"+is.OptionA+":"+is.Severity)
	}
	want := []string{
		IssueInvalidValue + ":" + CoreBabelID + ":" + SeverityWarning,
		IssueInvalidValue + ":" + CoreCsquotesID + ":" + SeverityWarning,
		IssueInvalidValue + ":" + CoreTocdepth + ":" + SeverityWarning,
	}
	if !reflect.DeepEqual(codes, want) {
		t.Errorf("issues = %v, want %v", codes, want)
	}
	for _, w := range []string{`\usepackage[brazilian]{babel}`, `\usepackage{csquotes}`, `\setcounter{tocdepth}{2}`} {
		if !strings.Contains(res.PreambleTex, w) {
			t.Errorf("default %s not used:\n%s", w, res.PreambleTex)
		}
	}
}

func TestSolver_Solve_DoesNotMutateInput(t *testing.T) {
	t.Parallel()
	in := svFullInput(engines.EngineLuaLaTeX)
	in.UserValues[CoreXcolor] = true
	before, _ := json.Marshal(in.UserValues)
	beforeF, _ := json.Marshal(in.Forced)
	if _, err := svCoreSolver(t).Solve(in); err != nil {
		t.Fatal(err)
	}
	after, _ := json.Marshal(in.UserValues)
	afterF, _ := json.Marshal(in.Forced)
	if string(before) != string(after) || string(beforeF) != string(afterF) {
		t.Error("Solve mutated its input")
	}
}

func TestSolver_Solve_ConcurrentUse(t *testing.T) {
	t.Parallel()
	s := svCoreSolver(t)
	done := make(chan string, 8)
	for i := range 8 {
		go func() {
			res, err := s.SolveWithPageGeometry(svFullInput(svEngines[i%3]), svGeometry())
			if err != nil {
				done <- "ERR " + err.Error()
				return
			}
			done <- res.PreambleTex
		}()
	}
	for range 8 {
		if out := <-done; strings.HasPrefix(out, "ERR ") {
			t.Error(out)
		}
	}
}

func svState(t *testing.T, res SolveResult, id string) OptionState {
	t.Helper()
	for _, o := range res.Options {
		if o.ID == id {
			return o
		}
	}
	t.Fatalf("no state for %s", id)
	return OptionState{}
}

// --- D-33 normalisation and rendering ---

func TestSolver_NormalizeValue(t *testing.T) {
	t.Parallel()
	sel := PreambleOption{ID: "t.x.s", Control: ControlSelect,
		Choices: []OptionChoice{{Value: "a"}, {Value: "1"}, {Value: "2.5"}}}
	tests := []struct {
		name    string
		control string
		value   any
		want    any
		wantErr bool
	}{
		{"toggle true", ControlToggle, true, true, false},
		{"toggle false", ControlToggle, false, false, false},
		{"toggle string", ControlToggle, "true", nil, true},
		{"toggle nil", ControlToggle, nil, nil, true},
		{"select choice", ControlSelect, "a", "a", false},
		{"select not a choice", ControlSelect, "b", nil, true},
		{"select int choice", ControlSelect, 1, "1", false},
		{"select float choice", ControlSelect, 2.5, "2.5", false},
		{"select json.Number", ControlSelect, json.Number("1"), "1", false},
		{"select bool", ControlSelect, true, nil, true},
		{"text escaped", ControlText, `a]b{c}\d%`, `a]b\{c\}\textbackslash{}d\%`, false},
		{"text number", ControlText, 3, nil, true},
		{"font name as is", ControlFontPicker, "My_Font--Bold's (x).otf", "My_Font--Bold's (x).otf", false},
		{"font with &", ControlFontPicker, "A & B", nil, true},
		{"font with brace", ControlFontPicker, "A}", nil, true},
		{"font with backslash", ControlFontPicker, `A\input`, nil, true},
		{"font with percent", ControlFontPicker, "A%", nil, true},
		{"font with control", ControlFontPicker, "A\nB", nil, true},
		{"font with format char", ControlFontPicker, "A\u200bB", nil, true},
		{"font invalid utf8", ControlFontPicker, "A\xff", nil, true},
		{"number int", ControlNumber, 2, 2.0, false},
		{"number float", ControlNumber, 1.5, 1.5, false},
		{"number json", ControlNumber, json.Number("3"), 3.0, false},
		{"number bad json", ControlNumber, json.Number("x"), nil, true},
		{"number NaN", ControlNumber, math.NaN(), nil, true},
		{"number Inf", ControlNumber, math.Inf(1), nil, true},
		{"number string", ControlNumber, "2", nil, true},
		{"dimension pt", ControlDimension, "12pt", "12pt", false},
		{"dimension neg", ControlDimension, "-1.5mm", "-1.5mm", false},
		{"dimension dot", ControlDimension, ".5em", ".5em", false},
		{"dimension no unit", ControlDimension, "12", nil, true},
		{"dimension inject", ControlDimension, "12pt]", nil, true},
		{"dimension number", ControlDimension, 12, nil, true},
		{"unknown control", "slider", 1, nil, true},
	}
	for _, tc := range tests {
		o := sel
		o.Control = tc.control
		got, err := NormalizeValue(o, tc.value)
		if tc.wantErr {
			if !errors.Is(err, ErrInvalidOptionValue) {
				t.Errorf("%s: err = %v, want ErrInvalidOptionValue", tc.name, err)
			}
			continue
		}
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %#v, %v; want %#v", tc.name, got, err, tc.want)
		}
	}
}

func TestSolver_RenderOption(t *testing.T) {
	t.Parallel()
	o := PreambleOption{ID: "t.x.r", Control: ControlText, EmitByEngine: map[string]string{
		engines.EnginePDFLaTeX: `\pdf{ {{- .Value -}} }`,
		EmitFallbackEngine:     `\any{ {{- .Value -}} }`,
	}}
	if got, ok, err := RenderOption(o, engines.EnginePDFLaTeX, "x}y"); err != nil || !ok || got != `\pdf{x\}y}` {
		t.Errorf("engine template: %q %v %v", got, ok, err)
	}
	if got, ok, err := RenderOption(o, engines.EngineXeLaTeX, "z"); err != nil || !ok || got != `\any{z}` {
		t.Errorf("fallback template: %q %v %v", got, ok, err)
	}
	if _, _, err := RenderOption(o, engines.EngineXeLaTeX, 3); !errors.Is(err, ErrInvalidOptionValue) {
		t.Errorf("bad value err = %v", err)
	}

	only := PreambleOption{ID: "t.x.p", Control: ControlToggle, EmitByEngine: map[string]string{engines.EnginePDFLaTeX: "P"}}
	if got, ok, err := RenderOption(only, engines.EngineLuaLaTeX, true); ok || got != "" || err != nil {
		t.Errorf("no template: %q %v %v", got, ok, err)
	}

	// A string without "{{" renders verbatim and ignores the value.
	verb := PreambleOption{ID: "t.x.v", Control: ControlToggle, EmitByEngine: map[string]string{"*": `\x{a}`}}
	if got, ok, err := RenderOption(verb, "any", "not a bool"); err != nil || !ok || got != `\x{a}` {
		t.Errorf("verbatim: %q %v %v", got, ok, err)
	}

	for name, src := range map[string]string{
		"parse error":  `{{.Value`,
		"missing key":  `{{.Nope}}`,
		"unknown func": `{{upper .Value}}`,
	} {
		bad := PreambleOption{ID: "t.x.b", Control: ControlToggle, EmitByEngine: map[string]string{"*": src}}
		if _, _, err := RenderOption(bad, "any", true); !errors.Is(err, ErrRenderOption) {
			t.Errorf("%s: err = %v, want ErrRenderOption", name, err)
		}
	}
}

func TestSolver_Solve_RenderErrorReturned(t *testing.T) {
	t.Parallel()
	// Registration renders the default only (LW-147), so this one fails when it is switched on.
	bad := svOpt("t.x.bad", 300, `{{if .Value}}{{.Missing}}{{end}}`)
	bad.DefaultValue = false
	_, err := NewSolver(svCatalog(t, []PreambleOption{bad}), nil).Solve(SolveInput{UserValues: map[string]any{"t.x.bad": true}})
	if !errors.Is(err, ErrRenderOption) {
		t.Errorf("err = %v, want ErrRenderOption", err)
	}
}

// TestSolver_RenderOption_MatchesCatalogHelpers checks that RenderOption gives
// the same TeX as the LW-035/LW-036 test-only render helpers for every core
// option, engine and representative value, so their emitted output is
// unchanged.
func TestSolver_RenderOption_MatchesCatalogHelpers(t *testing.T) {
	t.Parallel()
	for _, o := range svCoreOptions() {
		for _, eng := range svEngines {
			for _, v := range svRenderValues(o) {
				got, ok, err := RenderOption(o, eng, v)
				if !ok {
					continue
				}
				if err != nil {
					t.Errorf("%s/%s/%#v: %v", o.ID, eng, v, err)
					continue
				}
				want, err := coreBRenderForTest(o, eng, v)
				if err != nil || got != want {
					t.Errorf("%s/%s/%#v: got %q, helper %q (%v)", o.ID, eng, v, got, want, err)
				}
			}
		}
	}
}

// svRenderValues returns the values D-33 requires every template to render
// for: the default and every choice (plus a sample for text/number).
func svRenderValues(o PreambleOption) []any {
	vals := []any{o.DefaultValue}
	for _, c := range o.Choices {
		vals = append(vals, c.Value)
	}
	switch o.Control {
	case ControlToggle:
		vals = append(vals, true, false)
	case ControlText:
		vals = append(vals, "Some Font & {Co}")
	case ControlFontPicker:
		vals = append(vals, "My_Font--Bold's (x).otf")
	case ControlNumber:
		vals = append(vals, 3)
	}
	return vals
}

// --- merged catalog consistency ---

func TestSolver_MergedCatalog_NoCollisionsAndDetectorIDs(t *testing.T) {
	t.Parallel()
	c := NewCatalog()
	if err := c.Register(svCoreOptions()...); err != nil {
		t.Fatalf("CoreOptionsA()+CoreOptionsB() do not register together: %v", err)
	}
	if got, want := len(c.All()), len(CoreOptionsA())+len(CoreOptionsB()); got != want {
		t.Fatalf("catalog has %d options, want %d", got, want)
	}
	for _, id := range []string{detectXcolor, detectUlem, detectGraphicx, detectBooktabs,
		detectTabularx, detectHyperref, detectLuzMacros} {
		o, ok := c.Get(id)
		if !ok {
			t.Errorf("detector option %s is not in the merged catalog", id)
			continue
		}
		if o.Control != ControlToggle {
			t.Errorf("detector option %s is %s, want toggle", id, o.Control)
		}
	}
}

// --- real TeX compilation ---

// svBodyDocs is a document exercising every feature texgen can emit today.
func svBodyDocs() []ast.Document {
	text := func(s string, marks ...ast.Mark) ast.Node { return ast.Node{Type: ast.NodeText, Text: s, Marks: marks} }
	para := func(attrs map[string]any, content ...ast.Node) ast.Node {
		return ast.Node{Type: ast.NodeParagraph, Attrs: attrs, Content: content}
	}
	mark := func(typ string, attrs map[string]any) ast.Mark { return ast.Mark{Type: typ, Attrs: attrs} }
	blocks := []ast.Node{
		para(map[string]any{ast.AttrRole: ast.RoleChapter, ast.AttrAnchorID: "cap-01", ast.AttrIncludeInToc: true},
			text("Capítulo I — O Princípio")),
		para(map[string]any{ast.AttrRole: ast.RoleEpigraph}, text("No princípio era o Verbo.")),
		para(map[string]any{ast.AttrTextColor: "#AA3300"},
			text("Era uma vez "),
			text("sublinhado", mark(ast.MarkUnderline, nil)),
			text(", "),
			text("riscado", mark(ast.MarkStrike, nil)),
			text(", "),
			text("um link", mark(ast.MarkExternalLink, map[string]any{"url": "https://example.com/a_b?c=1&d=%20", "title": nil})),
			text(", "),
			text("uma referência", mark(ast.MarkCrossRef, map[string]any{
				"targetNodeId": "01J00000000000000000000000", "targetAnchorId": "cap-01", "displayMode": "page-number"})),
			text(" e "),
			text("um span", mark(ast.MarkSemanticSpan, map[string]any{"role": "com.example.term", ast.AttrTextColor: "#336699"})),
			text(". Caracteres: \\ { } $ & # ^ _ % ~.")),
		para(map[string]any{ast.AttrRole: ast.RoleSection}, text("Uma seção")),
		para(map[string]any{ast.AttrRole: ast.RoleVerse}, text("Verso um")),
		{Type: ast.NodeSceneBreak, Attrs: map[string]any{"style": "asterism"}},
		{Type: ast.NodeTable, Content: []ast.Node{{Type: ast.NodeTableRow, Content: []ast.Node{
			{Type: ast.NodeTableHeader, Content: []ast.Node{para(nil, text("h"))}},
			{Type: ast.NodeTableCell, Content: []ast.Node{para(nil, text("c"))}},
		}}}},
	}
	return []ast.Document{{
		SchemaVersion: ast.SchemaVersion,
		NodeID:        "01J00000000000000000000000",
		Doc:           ast.Node{Type: ast.NodeDoc, Content: blocks},
		Annotations:   []ast.Annotation{},
	}}
}

// svEmitBody emits every block texgen supports; it returns the body and the
// IDs of the blocks it had to skip.
func svEmitBody(t *testing.T, docs []ast.Document) (string, []string) {
	t.Helper()
	var b strings.Builder
	var skipped []string
	for _, d := range docs {
		for _, block := range d.Doc.Content {
			var e texgen.Emitter
			err := e.EmitBlock(block)
			if errors.Is(err, texgen.ErrUnsupportedBlock) || errors.Is(err, texgen.ErrUnsupportedNode) {
				skipped = append(skipped, block.Type)
				continue
			}
			if err != nil {
				t.Fatalf("EmitBlock %s: %v", block.Type, err)
			}
			b.WriteString(e.String())
			b.WriteString("\n\n")
		}
	}
	return b.String(), skipped
}

// TestSolver_Solve_CompilesWithTeX compiles a document whose preamble is
// solved from the real merged catalog on lualatex, xelatex and pdflatex, for
// default values, the full configuration with page geometry, and the Forced
// features of a texgen-emitted body. It is skipped with -short, when
// LUZ_SKIP_TEX=1, or when an engine binary is not installed.
func TestSolver_Solve_CompilesWithTeX(t *testing.T) {
	if testing.Short() || os.Getenv("LUZ_SKIP_TEX") == "1" {
		t.Skip("TeX compilation skipped (-short or LUZ_SKIP_TEX=1)")
	}
	docs := svBodyDocs()
	body, skipped := svEmitBody(t, docs)
	if len(skipped) > 0 {
		t.Logf("blocks texgen cannot emit yet (skipped from the body): %v", skipped)
	}
	forced := DetectFeatures(docs)
	minimalBody := "Olá, mundo. \\today\n"

	configs := []struct {
		name string
		in   func(eng string) SolveInput
		geo  bool
		body string
	}{
		{"defaults", func(eng string) SolveInput { return SolveInput{EngineID: eng, Mode: Batch} }, false, minimalBody},
		{"defaults+geometry", func(eng string) SolveInput { return SolveInput{EngineID: eng, Mode: Batch} }, true, minimalBody},
		{"full", func(eng string) SolveInput {
			in := svFullInput(eng)
			delete(in.UserValues, CoreMainFontID) // a system font may be missing
			return in
		}, true, "\\tableofcontents\n" + body},
		{"texgen-body", func(eng string) SolveInput {
			return SolveInput{EngineID: eng, Forced: forced, Mode: Batch,
				UserValues: map[string]any{CoreSetspace: "double", CoreDocumentClassID: "report"}}
		}, true, body},
	}

	// memoir emulates setspace, so each spacing needs memoir's own command (LW-152).
	for _, spacing := range []string{"single", "onehalf", "double"} {
		configs = append(configs, struct {
			name string
			in   func(eng string) SolveInput
			geo  bool
			body string
		}{"memoir-" + spacing, func(eng string) SolveInput {
			return SolveInput{EngineID: eng, Mode: Batch,
				UserValues: map[string]any{CoreSetspace: spacing, CoreDocumentClassID: "memoir"}}
		}, true, minimalBody})
	}

	s := svCoreSolver(t)
	for _, eng := range svEngines {
		bin, err := exec.LookPath(eng)
		if err != nil {
			t.Logf("%s not installed: skipped", eng)
			continue
		}
		for _, cfg := range configs {
			t.Run(eng+"/"+cfg.name, func(t *testing.T) {
				t.Parallel()
				var res SolveResult
				var err error
				if cfg.geo {
					res, err = s.SolveWithPageGeometry(cfg.in(eng), svGeometry())
				} else {
					res, err = s.Solve(cfg.in(eng))
				}
				if err != nil {
					t.Fatalf("solve: %v", err)
				}
				doc := res.PreambleTex + "\\begin{document}\n" + cfg.body + "\\end{document}\n"
				dir := t.TempDir()
				if err := os.WriteFile(filepath.Join(dir, "main.tex"), []byte(doc), 0o644); err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
				defer cancel()
				cmd := exec.CommandContext(ctx, bin, "-no-shell-escape", "-interaction=nonstopmode", "-halt-on-error", "main.tex")
				cmd.Dir = dir
				// A fixed, always-present locale: lualatex aborts when the
				// user's locale (e.g. pt_BR.UTF-8) is not generated.
				cmd.Env = append(os.Environ(), "LC_ALL=C.UTF-8")
				out, err := cmd.CombinedOutput()
				if err != nil {
					tail := string(out)
					if len(tail) > 3000 {
						tail = tail[len(tail)-3000:]
					}
					t.Fatalf("%s exited with %v\n--- main.tex ---\n%s\n--- log tail ---\n%s", eng, err, doc, tail)
				}
				t.Logf("%s %s: exit 0 (%d preamble lines)", eng, cfg.name, strings.Count(res.PreambleTex, "\n"))
			})
		}
	}
}

// D-43: the project language sets the default of core.babel; an explicit value wins.
func TestSolver_Solve_ProjectLanguage(t *testing.T) {
	t.Parallel()
	cases := []struct {
		tag, want string
		unknown   bool
	}{
		{tag: "", want: "brazilian"},
		{tag: "  ", want: "brazilian"},
		{tag: "pt", want: "brazilian"},
		{tag: "pt-BR", want: "brazilian"},
		{tag: "pt-PT", want: "portuguese"},
		{tag: "PT-pt", want: "portuguese"},
		{tag: "pt_PT", want: "portuguese"},
		{tag: "pt-Latn-PT", want: "portuguese"},
		{tag: "pt-BR-x-pt", want: "brazilian"},
		{tag: "en", want: "english"},
		{tag: "en-GB", want: "english"},
		{tag: "es-419", want: "spanish"},
		{tag: "fr-CA", want: "french"},
		{tag: "de-AT", want: "ngerman"},
		{tag: "it", want: "italian"},
		{tag: "eng", want: "brazilian", unknown: true},
		{tag: "ja", want: "brazilian", unknown: true},
	}
	for _, c := range cases {
		t.Run(c.tag, func(t *testing.T) {
			t.Parallel()
			res, err := svCoreSolver(t).Solve(SolveInput{Language: c.tag})
			if err != nil {
				t.Fatal(err)
			}
			if w := `\usepackage[` + c.want + `]{babel}`; !strings.Contains(res.PreambleTex, w) {
				t.Errorf("no %s in:\n%s", w, res.PreambleTex)
			}
			warned := len(res.Issues) == 1 && res.Issues[0].Code == IssueUnknownLanguage &&
				res.Issues[0].Severity == SeverityWarning && res.Issues[0].OptionA == CoreBabelID
			if warned != c.unknown || (!c.unknown && len(res.Issues) != 0) {
				t.Errorf("issues = %+v, want a language warning: %v", res.Issues, c.unknown)
			}
		})
	}

	t.Run("explicit value wins, with no warning", func(t *testing.T) {
		t.Parallel()
		for _, tag := range []string{"en", "ja"} {
			res, err := svCoreSolver(t).Solve(SolveInput{Language: tag, UserValues: map[string]any{CoreBabelID: "french"}})
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(res.PreambleTex, `\usepackage[french]{babel}`) || len(res.Issues) != 0 {
				t.Errorf("%s: issues %+v, preamble:\n%s", tag, res.Issues, res.PreambleTex)
			}
		}
	})
	t.Run("switched off stays off", func(t *testing.T) {
		t.Parallel()
		res, err := svCoreSolver(t).Solve(SolveInput{Language: "en", UserValues: map[string]any{CoreBabelID: nil, CoreCsquotesID: false}})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(res.PreambleTex, "{babel}") {
			t.Errorf("babel rendered:\n%s", res.PreambleTex)
		}
	})
	t.Run("invalid value falls back to the project language", func(t *testing.T) {
		t.Parallel()
		res, err := svCoreSolver(t).Solve(SolveInput{Language: "en", UserValues: map[string]any{CoreBabelID: "klingon"}})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(res.PreambleTex, `\usepackage[english]{babel}`) {
			t.Errorf("preamble:\n%s", res.PreambleTex)
		}
	})
	t.Run("the catalog is not changed", func(t *testing.T) {
		t.Parallel()
		s := svCoreSolver(t)
		if _, err := s.Solve(SolveInput{Language: "en"}); err != nil {
			t.Fatal(err)
		}
		res, err := s.Solve(SolveInput{})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(res.PreambleTex, `[brazilian]{babel}`) {
			t.Errorf("a solve changed the shared catalog:\n%s", res.PreambleTex)
		}
	})
}
