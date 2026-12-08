package solver

import (
	"encoding/json"
	"math/rand/v2"
	"reflect"
	"testing"

	"github.com/benyallan/luz-writer/internal/compiler/engines"
)

// s1Engine returns a built-in engine from the default registry.
func s1Engine(t *testing.T, id string) engines.Engine {
	t.Helper()
	e, err := engines.DefaultRegistry().Get(id)
	if err != nil {
		t.Fatalf("engine %q: %v", id, err)
	}
	return e
}

// s1Fixture is a small catalog covering the stage 1 rules.
func s1Fixture() []PreambleOption {
	emit := map[string]string{EmitFallbackEngine: "%"}
	return []PreambleOption{
		{
			ID: "core.fontspec", Namespace: "core", Control: ControlToggle, DefaultValue: true, Weight: 210,
			RequiredCapabilities: []string{string(engines.CapOpenTypeFonts)},
			EngineNotes:          map[string]string{engines.EnginePDFLaTeX: "pdflatex cannot load system fonts"},
			EmitByEngine:         emit,
		},
		{
			ID: "core.legacy_encoding", Namespace: "core", Control: ControlToggle, DefaultValue: true, Weight: 200,
			ExcludedEngines: []string{engines.EngineLuaLaTeX, engines.EngineXeLaTeX},
			EmitByEngine:    emit,
		},
		{
			ID: "core.font_expansion", Namespace: "core", Control: ControlToggle, DefaultValue: false, Weight: 260,
			RequiredCapabilities: []string{string(engines.CapMarginProtrusion), string(engines.CapFontExpansion)},
			EmitByEngine:         emit,
		},
		{
			ID: "core.main_font", Namespace: "core", Control: ControlFontPicker, DefaultValue: "", Weight: 220,
			EmitByEngine: emit,
		},
	}
}

func TestSolver_Stage1_EngineMatrix(t *testing.T) {
	t.Parallel()
	type want struct {
		active, disabled bool
		reason           string
	}
	tests := []struct {
		engine string
		want   map[string]want
	}{
		{engines.EngineLuaLaTeX, map[string]want{
			"core.fontspec":        {active: true},
			"core.legacy_encoding": {disabled: true, reason: "excluded engine: lualatex"},
			"core.font_expansion":  {},
			"core.main_font":       {},
		}},
		{engines.EngineXeLaTeX, map[string]want{
			"core.fontspec":        {active: true},
			"core.legacy_encoding": {disabled: true, reason: "excluded engine: xelatex"},
			"core.font_expansion":  {disabled: true, reason: "missing capability: font_expansion"},
			"core.main_font":       {},
		}},
		{engines.EnginePDFLaTeX, map[string]want{
			"core.fontspec":        {disabled: true, reason: "pdflatex cannot load system fonts"},
			"core.legacy_encoding": {active: true},
			"core.font_expansion":  {},
			"core.main_font":       {},
		}},
	}
	for _, tc := range tests {
		t.Run(tc.engine, func(t *testing.T) {
			t.Parallel()
			got := filterByEngine(s1Engine(t, tc.engine), s1Fixture(), nil)
			if len(got) != len(tc.want) {
				t.Fatalf("got %d states, want %d", len(got), len(tc.want))
			}
			for id, w := range tc.want {
				st := got[id]
				if st == nil {
					t.Fatalf("%s: missing state", id)
				}
				if st.ID != id || st.Active != w.active || st.DisabledByEngine != w.disabled || st.DisabledReason != w.reason {
					t.Errorf("%s: got %+v, want %+v", id, *st, w)
				}
				if st.AutoActivatedBy != "" {
					t.Errorf("%s: stage 1 must not set AutoActivatedBy", id)
				}
			}
		})
	}
}

func TestSolver_Stage1_UserValueTrueOnDisabledOptionStaysInactive(t *testing.T) {
	t.Parallel()
	user := map[string]any{"core.fontspec": true, "core.legacy_encoding": true}
	got := filterByEngine(s1Engine(t, engines.EnginePDFLaTeX), s1Fixture(), user)
	if st := got["core.fontspec"]; st.Active || !st.DisabledByEngine || st.Value != true {
		t.Errorf("fontspec on pdflatex: got %+v, want inactive, disabled, value kept", *st)
	}
	got = filterByEngine(s1Engine(t, engines.EngineXeLaTeX), s1Fixture(), user)
	if st := got["core.legacy_encoding"]; st.Active || !st.DisabledByEngine {
		t.Errorf("legacy_encoding on xelatex: got %+v, want inactive and disabled", *st)
	}
}

func TestSolver_Stage1_EngineNoteOverridesExclusionReason(t *testing.T) {
	t.Parallel()
	o := s1Fixture()[1]
	o.EngineNotes = map[string]string{engines.EngineXeLaTeX: "use fontspec instead"}
	got := filterByEngine(s1Engine(t, engines.EngineXeLaTeX), []PreambleOption{o}, nil)
	if r := got[o.ID].DisabledReason; r != "use fontspec instead" {
		t.Errorf("reason = %q", r)
	}
	// A note for another engine does not apply.
	got = filterByEngine(s1Engine(t, engines.EngineLuaLaTeX), []PreambleOption{o}, nil)
	if r := got[o.ID].DisabledReason; r != "excluded engine: lualatex" {
		t.Errorf("reason = %q", r)
	}
}

func TestSolver_Stage1_ReasonNamesFirstMissingCapability(t *testing.T) {
	t.Parallel()
	o := PreambleOption{
		ID: "core.rtl_lua", Namespace: "core", Control: ControlToggle, DefaultValue: true, Weight: 230,
		RequiredCapabilities: []string{string(engines.CapMarginProtrusion), string(engines.CapBidiRTL), string(engines.CapLuaScripting)},
		EmitByEngine:         map[string]string{EmitFallbackEngine: "%"},
	}
	cases := map[string]string{
		engines.EngineLuaLaTeX: "",
		engines.EngineXeLaTeX:  "missing capability: lua_scripting",
		engines.EnginePDFLaTeX: "missing capability: bidi_rtl",
	}
	for eng, want := range cases {
		got := filterByEngine(s1Engine(t, eng), []PreambleOption{o}, nil)[o.ID]
		if got.DisabledReason != want || got.DisabledByEngine != (want != "") || got.Active != (want == "") {
			t.Errorf("%s: got %+v, want reason %q", eng, *got, want)
		}
	}
}

func TestSolver_Stage1_ValueResolution(t *testing.T) {
	t.Parallel()
	eng := s1Engine(t, engines.EngineLuaLaTeX)
	opts := s1Fixture()
	tests := []struct {
		name   string
		user   map[string]any
		id     string
		value  any
		active bool
	}{
		{"default used when key absent", nil, "core.fontspec", true, true},
		{"user false overrides default true", map[string]any{"core.fontspec": false}, "core.fontspec", false, false},
		{"user true overrides default false", map[string]any{"core.font_expansion": true}, "core.font_expansion", true, true},
		{"explicit nil user value wins", map[string]any{"core.fontspec": nil}, "core.fontspec", nil, false},
		{"empty string default inactive", nil, "core.main_font", "", false},
		{"non-empty string active", map[string]any{"core.main_font": "EB Garamond"}, "core.main_font", "EB Garamond", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			st := filterByEngine(eng, opts, tc.user)[tc.id]
			if st.Value != tc.value || st.Active != tc.active {
				t.Errorf("got value=%v active=%v, want value=%v active=%v", st.Value, st.Active, tc.value, tc.active)
			}
		})
	}
}

func TestSolver_Stage1_UnknownUserValuesIgnored(t *testing.T) {
	t.Parallel()
	got := filterByEngine(s1Engine(t, engines.EngineLuaLaTeX), s1Fixture(), map[string]any{"plugin.x.unknown": true})
	if _, ok := got["plugin.x.unknown"]; ok || len(got) != len(s1Fixture()) {
		t.Errorf("unknown user key produced state; got %d states", len(got))
	}
}

func TestSolver_Stage1_EmptyInputs(t *testing.T) {
	t.Parallel()
	got := filterByEngine(s1Engine(t, engines.EngineLuaLaTeX), nil, nil)
	if got == nil || len(got) != 0 {
		t.Errorf("got %v, want empty non-nil map", got)
	}
}

func TestSolver_Stage1_IsActiveValue(t *testing.T) {
	t.Parallel()
	var nilSlice []string
	var nilMap map[string]any
	var nilPtr *int
	zero := 0
	tests := []struct {
		name string
		v    any
		want bool
	}{
		{"nil", nil, false},
		{"false", false, false},
		{"true", true, true},
		{"empty string", "", false},
		{"string", "x", true},
		{"zero int", 0, true},
		{"zero float64", 0.0, true},
		{"json number", json.Number("1"), true},
		{"empty json number", json.Number(""), false},
		{"nil slice", nilSlice, false},
		{"empty slice", []any{}, false},
		{"slice", []any{"a"}, true},
		{"nil map", nilMap, false},
		{"empty map", map[string]any{}, false},
		{"map", map[string]any{"k": 1}, true},
		{"empty array", [0]int{}, false},
		{"nil pointer", nilPtr, false},
		{"pointer", &zero, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := isActiveValue(tc.v); got != tc.want {
				t.Errorf("isActiveValue(%#v) = %v, want %v", tc.v, got, tc.want)
			}
		})
	}
}

func TestSolver_Stage1_OrderIndependent(t *testing.T) {
	t.Parallel()
	eng := s1Engine(t, engines.EnginePDFLaTeX)
	user := map[string]any{"core.main_font": "Latin Modern"}
	want := filterByEngine(eng, s1Fixture(), user)
	r := rand.New(rand.NewPCG(31, 31))
	for range 20 {
		opts := s1Fixture()
		r.Shuffle(len(opts), func(i, j int) { opts[i], opts[j] = opts[j], opts[i] })
		if got := filterByEngine(eng, opts, user); !reflect.DeepEqual(got, want) {
			t.Fatalf("shuffled input changed result")
		}
	}
}

func TestSolver_Stage1_DoesNotMutateInputs(t *testing.T) {
	t.Parallel()
	opts := s1Fixture()
	before := s1Fixture()
	user := map[string]any{"core.fontspec": true}
	filterByEngine(s1Engine(t, engines.EnginePDFLaTeX), opts, user)
	if !reflect.DeepEqual(opts, before) || len(user) != 1 || user["core.fontspec"] != true {
		t.Errorf("inputs were mutated")
	}
}

func TestOptionState_JSONTags_MatchContract(t *testing.T) {
	t.Parallel()
	b, err := json.Marshal(OptionState{ID: "core.a", Value: nil})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(b), `{"id":"core.a","active":false,"value":null,"disabledByEngine":false}`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	b, _ = json.Marshal(OptionState{ID: "core.a", Active: true, Value: "x", DisabledByEngine: true, DisabledReason: "r", AutoActivatedBy: "core.b"})
	if got, want := string(b), `{"id":"core.a","active":true,"value":"x","disabledByEngine":true,"disabledReason":"r","autoActivatedBy":"core.b"}`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

func TestSolver_Stage1_ConcurrentUse(t *testing.T) {
	t.Parallel()
	opts := s1Fixture()
	user := map[string]any{"core.fontspec": true}
	done := make(chan struct{})
	for _, id := range []string{engines.EngineLuaLaTeX, engines.EngineXeLaTeX, engines.EnginePDFLaTeX} {
		eng := s1Engine(t, id)
		for range 10 {
			go func() {
				defer func() { done <- struct{}{} }()
				filterByEngine(eng, opts, user)
			}()
		}
	}
	for range 30 {
		<-done
	}
}
