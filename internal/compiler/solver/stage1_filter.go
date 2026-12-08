package solver

import (
	"reflect"
	"slices"

	"github.com/benyallan/luz-writer/internal/compiler/engines"
)

// Reason prefixes used when an option has no EngineNotes entry for the engine.
const (
	reasonMissingCapability = "missing capability: "
	reasonExcludedEngine    = "excluded engine: "
)

// filterByEngine is solver stage 1 (specs/03 §4). It builds the initial state
// of every option in opts for engine eng:
//   - Value is user[id] when the key is present, otherwise DefaultValue;
//   - Active is isActiveValue(Value);
//   - if eng.ID is in ExcludedEngines or eng lacks one of
//     RequiredCapabilities, the option is DisabledByEngine with Active=false
//     whatever its value, and DisabledReason is EngineNotes[eng.ID] when set,
//     otherwise "excluded engine: <id>" or "missing capability: <cap>" (first
//     missing capability in declaration order).
//
// Engine-exclusive options (e.g. a pdflatex-only legacy encoding with
// DefaultValue true) therefore come out active only on their engine. User
// values for IDs not in opts are ignored. Disabled options never emit TeX.
func filterByEngine(eng engines.Engine, opts []PreambleOption, user map[string]any) map[string]*OptionState {
	states := make(map[string]*OptionState, len(opts))
	for _, o := range opts {
		value, ok := user[o.ID]
		if !ok {
			value = o.DefaultValue
		}
		st := &OptionState{ID: o.ID, Value: value, Active: isActiveValue(value)}

		if reason, disabled := engineDisableReason(eng, o); disabled {
			st.DisabledByEngine = true
			st.Active = false
			st.DisabledReason = reason
		}
		states[o.ID] = st
	}
	return states
}

// engineDisableReason reports whether o is unavailable on eng and why.
func engineDisableReason(eng engines.Engine, o PreambleOption) (string, bool) {
	var fallback string
	switch {
	case slices.Contains(o.ExcludedEngines, eng.ID):
		fallback = reasonExcludedEngine + eng.ID
	default:
		for _, c := range o.RequiredCapabilities {
			if !eng.Has(engines.Capability(c)) {
				fallback = reasonMissingCapability + c
				break
			}
		}
		if fallback == "" {
			return "", false
		}
	}
	if note := o.EngineNotes[eng.ID]; note != "" {
		return note, true
	}
	return fallback, true
}

// isActiveValue reports whether an option value turns the option on: a bool
// must be true; any other value must be non-nil and, for strings, slices,
// arrays and maps, non-empty. Numbers (including zero) are active.
func isActiveValue(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Slice, reflect.Map:
		return !rv.IsNil() && rv.Len() > 0
	case reflect.Array, reflect.String:
		return rv.Len() > 0
	case reflect.Pointer, reflect.Interface:
		return !rv.IsNil()
	}
	return true
}
