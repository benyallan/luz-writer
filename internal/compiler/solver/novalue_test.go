package solver

import (
	"reflect"
	"strings"
	"testing"

	"github.com/benyallan/luz-writer/internal/compiler/engines"
)

// nvOpt is a "core.<name>" option of control with a template that takes the value.
func nvOpt(name, control string, def any, requires ...string) PreambleOption {
	o := s2Opt(name, def, requires...)
	o.Control = control
	o.EmitByEngine = map[string]string{EmitFallbackEngine: "% " + name + "={{.Value}}"}
	if control == ControlSelect {
		o.Choices = []OptionChoice{{Value: "x", Label: "X"}}
	}
	return o
}

func nvSolve(t *testing.T, opts []PreambleOption, user map[string]any) SolveResult {
	t.Helper()
	cat := NewCatalog()
	if err := cat.Register(opts...); err != nil {
		t.Fatal(err)
	}
	res, err := NewSolver(cat, nil).Solve(SolveInput{EngineID: engines.EngineXeLaTeX, UserValues: user})
	if err != nil {
		t.Fatalf("Solve: %v", err)
	}
	return res
}

func nvIssue(id, root string) ValidationIssue {
	return ValidationIssue{
		Severity: SeverityWarning, Code: IssueRequirementNoValue,
		Message: `option "` + id + `" switched off: it requires "` + root + `", which has no value`,
		OptionA: id, OptionB: root,
	}
}

func TestSolver_Solve_RequiredOptionWithNoValue(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		control string
		def     any
		value   any
	}{
		"toggle nil":      {ControlToggle, nil, true},
		"select nil":      {ControlSelect, nil, "x"},
		"text nil":        {ControlText, nil, "v"},
		"font nil":        {ControlFontPicker, nil, "F"},
		"number nil":      {ControlNumber, nil, 2},
		"number empty":    {ControlNumber, "", 2},
		"dimension nil":   {ControlDimension, nil, "2pt"},
		"dimension empty": {ControlDimension, "", "2pt"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			opts := []PreambleOption{s2Opt("a", false, "dep"), nvOpt("dep", tc.control, tc.def), s2Opt("other", true)}

			res := nvSolve(t, opts, map[string]any{"core.a": true})
			if want := []ValidationIssue{nvIssue("core.a", "core.dep")}; !reflect.DeepEqual(res.Issues, want) {
				t.Errorf("issues:\n got  %+v\n want %+v", res.Issues, want)
			}
			if want := []string{"core.other"}; !reflect.DeepEqual(res.OrderedIDs, want) {
				t.Errorf("OrderedIDs = %v, want %v", res.OrderedIDs, want)
			}
			// The author's choice stays, and the option can still be changed.
			if got, want := svState(t, res, "core.a"), (OptionState{ID: "core.a", Value: true}); !reflect.DeepEqual(got, want) {
				t.Errorf("state = %+v, want %+v", got, want)
			}

			res = nvSolve(t, opts, map[string]any{"core.a": true, "core.dep": tc.value})
			if len(res.Issues) != 0 || !svState(t, res, "core.a").Active || !strings.Contains(res.PreambleTex, "% dep=") {
				t.Errorf("with a value: issues %+v, preamble %q", res.Issues, res.PreambleTex)
			}
			if res = nvSolve(t, opts, nil); len(res.Issues) != 0 {
				t.Errorf("nothing requires it: issues %+v", res.Issues)
			}
		})
	}
}

func TestSolver_Solve_NoValueReachesEveryRequirer(t *testing.T) {
	t.Parallel()
	res := nvSolve(t, []PreambleOption{
		s2Opt("a", true, "b"),
		s2Opt("b", false, "z", "free"),
		s2Opt("c", true, "a", "c2"),
		s2Opt("c2", false, "c"),
		s2Opt("free", false),
		nvOpt("z", ControlDimension, ""),
	}, nil)
	if want := []ValidationIssue{nvIssue("core.a", "core.z"), nvIssue("core.c", "core.z")}; !reflect.DeepEqual(res.Issues, want) {
		t.Errorf("issues:\n got  %+v\n want %+v", res.Issues, want)
	}
	if len(res.OrderedIDs) != 0 {
		t.Errorf("OrderedIDs = %v, want none", res.OrderedIDs)
	}
}

// What already worked with such a default goes on working.
func TestSolver_Solve_NoValueThatIsNotNeeded(t *testing.T) {
	t.Parallel()
	fixed := nvOpt("dep", ControlDimension, "")
	fixed.EmitByEngine = map[string]string{EmitFallbackEngine: "% {{.Value}}", engines.EngineXeLaTeX: "% fixed"}
	nothing := nvOpt("dep", ControlDimension, "")
	nothing.EmitByEngine = map[string]string{engines.EnginePDFLaTeX: "% {{.Value}}"}
	for name, dep := range map[string]PreambleOption{
		"template without the value on this engine": fixed,
		"no template on this engine":                nothing,
		"empty text":                                nvOpt("dep", ControlText, ""),
		"toggle off":                                nvOpt("dep", ControlToggle, false),
	} {
		res := nvSolve(t, []PreambleOption{s2Opt("a", true, "dep"), dep}, nil)
		if len(res.Issues) != 0 || !svState(t, res, "core.a").Active || svState(t, res, "core.dep").AutoActivatedBy != "core.a" {
			t.Errorf("%s: %+v", name, res)
		}
	}
}
