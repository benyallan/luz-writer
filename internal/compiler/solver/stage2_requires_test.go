package solver

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/benyallan/luz-writer/internal/compiler/engines"
)

// s2Opt builds a minimal toggle option "core.<name>" with the given default
// and requirements (each also "core.<name>").
func s2Opt(name string, def any, requires ...string) PreambleOption {
	reqs := make([]string, len(requires))
	for i, r := range requires {
		reqs[i] = "core." + r
	}
	return PreambleOption{
		ID: "core." + name, Namespace: "core", Control: ControlToggle,
		DefaultValue: def, Weight: 500, Requires: reqs,
		EmitByEngine: map[string]string{EmitFallbackEngine: "%"},
	}
}

// s2Setup indexes opts by ID and builds states as stage 1 would for an
// engine that disables nothing, with user values keyed by short name.
func s2Setup(opts []PreambleOption, user map[string]any) (map[string]PreambleOption, map[string]*OptionState) {
	cat := make(map[string]PreambleOption, len(opts))
	st := make(map[string]*OptionState, len(opts))
	for _, o := range opts {
		cat[o.ID] = o
		v, ok := user[o.ID[len("core."):]]
		if !ok {
			v = o.DefaultValue
		}
		st[o.ID] = &OptionState{ID: o.ID, Value: v, Active: isActiveValue(v)}
	}
	return cat, st
}

// s2Disable marks st[id] as disabled by the engine, as stage 1 would.
func s2Disable(st map[string]*OptionState, id string) {
	st[id].DisabledByEngine = true
	st[id].Active = false
	st[id].DisabledReason = reasonExcludedEngine + "test"
}

func s2Want(t *testing.T, st map[string]*OptionState, id string, want OptionState) {
	t.Helper()
	want.ID = id
	if got := *st[id]; !reflect.DeepEqual(got, want) {
		t.Errorf("state %s:\n got  %+v\n want %+v", id, got, want)
	}
}

func TestSolver_Stage2_ChainActivatesTransitively(t *testing.T) {
	t.Parallel()
	cat, st := s2Setup([]PreambleOption{
		s2Opt("a", false, "b"),
		s2Opt("b", false, "c"),
		s2Opt("c", "x"),
	}, map[string]any{"a": true, "c": ""})

	if issues := resolveRequires(engines.EngineXeLaTeX, cat, st); len(issues) != 0 {
		t.Fatalf("issues = %+v, want none", issues)
	}
	s2Want(t, st, "core.a", OptionState{Active: true, Value: true})
	s2Want(t, st, "core.b", OptionState{Active: true, Value: false, AutoActivatedBy: "core.a"})
	s2Want(t, st, "core.c", OptionState{Active: true, Value: "x", AutoActivatedBy: "core.b"})
}

func TestSolver_Stage2_TwoRequirersLowestIDWins(t *testing.T) {
	t.Parallel()
	cat, st := s2Setup([]PreambleOption{
		s2Opt("zeta", true, "dep"),
		s2Opt("alpha", true, "dep"),
		s2Opt("mid", true, "dep"),
		s2Opt("dep", false),
	}, nil)

	resolveRequires(engines.EngineXeLaTeX, cat, st)
	if got := st["core.dep"].AutoActivatedBy; got != "core.alpha" {
		t.Fatalf("AutoActivatedBy = %q, want core.alpha", got)
	}
}

func TestSolver_Stage2_AttributionIsClosestToActiveRoot(t *testing.T) {
	t.Parallel()
	// root -> dep and root -> b -> dep: dep is attributed to root (depth 1),
	// and the attribution never forms a loop through a cycle b <-> dep.
	cat, st := s2Setup([]PreambleOption{
		s2Opt("root", true, "b", "dep"),
		s2Opt("b", false, "dep"),
		s2Opt("dep", false, "b"),
	}, nil)

	resolveRequires(engines.EngineXeLaTeX, cat, st)
	s2Want(t, st, "core.b", OptionState{Active: true, Value: false, AutoActivatedBy: "core.root"})
	s2Want(t, st, "core.dep", OptionState{Active: true, Value: false, AutoActivatedBy: "core.root"})
}

func TestSolver_Stage2_AlreadyActiveDependencyUntouched(t *testing.T) {
	t.Parallel()
	cat, st := s2Setup([]PreambleOption{
		s2Opt("a", true, "b"),
		s2Opt("b", "default"),
	}, map[string]any{"b": "user"})

	resolveRequires(engines.EngineXeLaTeX, cat, st)
	s2Want(t, st, "core.b", OptionState{Active: true, Value: "user"})
}

func TestSolver_Stage2_InactiveUserValueReplacedByDefault(t *testing.T) {
	t.Parallel()
	cat, st := s2Setup([]PreambleOption{
		s2Opt("a", true, "b"),
		s2Opt("b", true),
	}, map[string]any{"b": false})

	resolveRequires(engines.EngineXeLaTeX, cat, st)
	s2Want(t, st, "core.b", OptionState{Active: true, Value: true, AutoActivatedBy: "core.a"})
}

func TestSolver_Stage2_InactiveOptionsActivateNothing(t *testing.T) {
	t.Parallel()
	cat, st := s2Setup([]PreambleOption{
		s2Opt("a", false, "b"),
		s2Opt("b", false),
	}, nil)

	if issues := resolveRequires(engines.EngineXeLaTeX, cat, st); len(issues) != 0 {
		t.Fatalf("issues = %+v, want none", issues)
	}
	s2Want(t, st, "core.b", OptionState{Active: false, Value: false})
}

func TestSolver_Stage2_AutoActivatedValueIsACopyOfDefault(t *testing.T) {
	t.Parallel()
	b := s2Opt("b", nil)
	b.DefaultValue = []any{"x", map[string]any{"k": []any{"v"}}}
	cat, st := s2Setup([]PreambleOption{s2Opt("a", true, "b"), b}, map[string]any{"b": nil})

	resolveRequires(engines.EngineXeLaTeX, cat, st)
	got, ok := st["core.b"].Value.([]any)
	if !ok || !reflect.DeepEqual(got, cat["core.b"].DefaultValue) {
		t.Fatalf("Value = %#v, want copy of %#v", st["core.b"].Value, cat["core.b"].DefaultValue)
	}
	got[0] = "changed"
	got[1].(map[string]any)["k"].([]any)[0] = "changed"
	want := []any{"x", map[string]any{"k": []any{"v"}}}
	if !reflect.DeepEqual(cat["core.b"].DefaultValue, want) {
		t.Fatalf("catalog default mutated through state: %#v", cat["core.b"].DefaultValue)
	}
}

func TestSolver_Stage2_CopyValue(t *testing.T) {
	t.Parallel()
	type pair struct{ A, B int }
	cases := []any{
		nil, true, 0, 1.5, "s",
		[]string{"a", "b"},
		[]string(nil),
		map[string]int{"a": 1},
		[2]any{[]int{1}, "x"},
		pair{1, 2},
	}
	for _, in := range cases {
		if got := copyValue(in); !reflect.DeepEqual(got, in) {
			t.Errorf("copyValue(%#v) = %#v", in, got)
		}
	}
	src := map[string][]int{"k": {1}}
	cp := copyValue(src).(map[string][]int)
	cp["k"][0] = 9
	if src["k"][0] != 1 {
		t.Fatal("copyValue shares nested slice with its source")
	}
}

func TestSolver_Stage2_DisabledDependencyCascades(t *testing.T) {
	t.Parallel()
	cat, st := s2Setup([]PreambleOption{
		s2Opt("a", true, "b"),
		s2Opt("b", false, "d"),
		s2Opt("d", true),
		s2Opt("idle", false, "d"),
		s2Opt("other", true, "free"),
		s2Opt("free", false),
	}, nil)
	s2Disable(st, "core.d")

	issues := resolveRequires(engines.EngineXeLaTeX, cat, st)

	want := []ValidationIssue{{
		Severity: SeverityWarning, Code: IssueRequirementUnavailable,
		Message: `option "core.a" disabled: requires "core.b" (unavailable)`,
		OptionA: "core.a", OptionB: "core.b",
	}}
	if !reflect.DeepEqual(issues, want) {
		t.Fatalf("issues:\n got  %+v\n want %+v", issues, want)
	}
	s2Want(t, st, "core.a", OptionState{Value: true, DisabledByEngine: true, DisabledReason: "requires core.b (unavailable)"})
	s2Want(t, st, "core.b", OptionState{Value: false, DisabledByEngine: true, DisabledReason: "requires core.d (unavailable)"})
	s2Want(t, st, "core.idle", OptionState{Value: false, DisabledByEngine: true, DisabledReason: "requires core.d (unavailable)"})
	s2Want(t, st, "core.free", OptionState{Active: true, Value: false, AutoActivatedBy: "core.other"})
}

func TestSolver_Stage2_DirectDisabledDependencyWarns(t *testing.T) {
	t.Parallel()
	cat, st := s2Setup([]PreambleOption{
		s2Opt("a", true, "ok", "d"),
		s2Opt("ok", false),
		s2Opt("d", false),
	}, nil)
	s2Disable(st, "core.d")

	issues := resolveRequires(engines.EngineXeLaTeX, cat, st)
	if len(issues) != 1 || issues[0].Severity != SeverityWarning || issues[0].OptionB != "core.d" {
		t.Fatalf("issues = %+v, want one warning about core.d", issues)
	}
	// a is disabled before activation, so its other requirement stays off.
	s2Want(t, st, "core.ok", OptionState{Value: false})
}

func TestSolver_Stage2_UnknownRequirement(t *testing.T) {
	t.Parallel()
	cat, st := s2Setup([]PreambleOption{
		s2Opt("a", true, "missing", "b"),
		s2Opt("b", false, "ghost"),
		s2Opt("idle", false, "nowhere"),
	}, nil)

	issues := resolveRequires(engines.EngineXeLaTeX, cat, st)
	want := []ValidationIssue{
		{Severity: SeverityError, Code: IssueUnknownRequirement, Message: `option "core.a" requires unknown option "core.missing"`, OptionA: "core.a", OptionB: "core.missing"},
		{Severity: SeverityError, Code: IssueUnknownRequirement, Message: `option "core.b" requires unknown option "core.ghost"`, OptionA: "core.b", OptionB: "core.ghost"},
	}
	if !reflect.DeepEqual(issues, want) {
		t.Fatalf("issues:\n got  %+v\n want %+v", issues, want)
	}
	s2Want(t, st, "core.a", OptionState{Active: true, Value: true})
	s2Want(t, st, "core.b", OptionState{Active: true, Value: false, AutoActivatedBy: "core.a"})
}

func TestSolver_Stage2_CyclicRequiresTerminate(t *testing.T) {
	t.Parallel()
	cat, st := s2Setup([]PreambleOption{
		s2Opt("a", true, "b"),
		s2Opt("b", false, "c"),
		s2Opt("c", false, "a"),
		s2Opt("self", true, "self"),
		s2Opt("x", false, "y"),
		s2Opt("y", false, "x", "d"),
		s2Opt("d", false),
	}, nil)
	s2Disable(st, "core.d")

	issues := resolveRequires(engines.EngineXeLaTeX, cat, st)
	if len(issues) != 0 {
		t.Fatalf("issues = %+v, want none (x, y were inactive)", issues)
	}
	s2Want(t, st, "core.a", OptionState{Active: true, Value: true})
	s2Want(t, st, "core.b", OptionState{Active: true, Value: false, AutoActivatedBy: "core.a"})
	s2Want(t, st, "core.c", OptionState{Active: true, Value: false, AutoActivatedBy: "core.b"})
	s2Want(t, st, "core.self", OptionState{Active: true, Value: true})
	s2Want(t, st, "core.x", OptionState{Value: false, DisabledByEngine: true, DisabledReason: "requires core.y (unavailable)"})
	s2Want(t, st, "core.y", OptionState{Value: false, DisabledByEngine: true, DisabledReason: "requires core.d (unavailable)"})
}

func TestSolver_Stage2_StateWithoutCatalogEntry(t *testing.T) {
	t.Parallel()
	cat, st := s2Setup([]PreambleOption{s2Opt("a", true, "orphan")}, nil)
	st["core.orphan"] = &OptionState{ID: "core.orphan", Value: true, Active: true}

	issues := resolveRequires(engines.EngineXeLaTeX, cat, st)
	if len(issues) != 1 || issues[0].Code != IssueUnknownRequirement || issues[0].OptionB != "core.orphan" {
		t.Fatalf("issues = %+v, want UNKNOWN_REQUIREMENT for core.orphan", issues)
	}
}

func TestSolver_Stage2_EmptyInputs(t *testing.T) {
	t.Parallel()
	if issues := resolveRequires("", nil, nil); issues != nil {
		t.Fatalf("issues = %+v, want nil", issues)
	}
	if issues := resolveRequires("", map[string]PreambleOption{}, map[string]*OptionState{}); issues != nil {
		t.Fatalf("issues = %+v, want nil", issues)
	}
}

func TestSolver_Stage2_Deterministic(t *testing.T) {
	t.Parallel()
	opts := []PreambleOption{
		s2Opt("a", true, "c", "u1"),
		s2Opt("b", true, "c", "e"),
		s2Opt("c", false, "d"),
		s2Opt("d", false, "c"),
		s2Opt("e", false, "dis"),
		s2Opt("f", true, "u2", "d"),
		s2Opt("dis", true),
	}
	run := func() ([]ValidationIssue, map[string]OptionState) {
		cat, st := s2Setup(opts, nil)
		s2Disable(st, "core.dis")
		issues := resolveRequires(engines.EngineXeLaTeX, cat, st)
		out := make(map[string]OptionState, len(st))
		for id, s := range st {
			out[id] = *s
		}
		return issues, out
	}
	wantIssues, wantStates := run()
	for range 50 {
		issues, states := run()
		if !reflect.DeepEqual(issues, wantIssues) || !reflect.DeepEqual(states, wantStates) {
			t.Fatalf("non-deterministic result:\n%+v\n%+v", issues, wantIssues)
		}
	}
}

func TestSolver_Stage2_WithStage1(t *testing.T) {
	t.Parallel()
	eng, err := engines.DefaultRegistry().Get(engines.EnginePDFLaTeX)
	if err != nil {
		t.Fatal(err)
	}
	fontspec := s2Opt("fontspec", false)
	fontspec.RequiredCapabilities = []string{string(engines.CapOpenTypeFonts)}
	opts := []PreambleOption{s2Opt("fonts", true, "fontspec"), fontspec}

	st := filterByEngine(eng, opts, nil)
	cat := map[string]PreambleOption{}
	for _, o := range opts {
		cat[o.ID] = o
	}
	issues := resolveRequires(engines.EngineXeLaTeX, cat, st)
	if len(issues) != 1 || issues[0].Code != IssueRequirementUnavailable {
		t.Fatalf("issues = %+v, want one REQUIREMENT_UNAVAILABLE", issues)
	}
	s2Want(t, st, "core.fonts", OptionState{Value: true, DisabledByEngine: true, DisabledReason: "requires core.fontspec (unavailable)"})
}

func TestValidationIssue_JSONTags_MatchContract(t *testing.T) {
	t.Parallel()
	b, err := json.Marshal(ValidationIssue{Severity: SeverityConflict, Code: "C", Message: "m", OptionA: "a", OptionB: "b"})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"severity":"conflict","code":"C","message":"m","optionA":"a","optionB":"b"}`; string(b) != want {
		t.Fatalf("json = %s, want %s", b, want)
	}
	b, _ = json.Marshal(ValidationIssue{Severity: SeverityError, Code: "C", Message: "m"})
	if want := `{"severity":"error","code":"C","message":"m"}`; string(b) != want {
		t.Fatalf("json = %s, want %s", b, want)
	}
}
