package solver

import (
	"cmp"
	"fmt"
	"reflect"
	"slices"
	"strings"
)

// ValidationIssue is a diagnostic produced by the solver stages and returned
// in SolveResult.issues (D-06).
type ValidationIssue struct {
	Severity string `json:"severity"` // "conflict" | "error" | "warning"
	Code     string `json:"code"`
	Message  string `json:"message"`
	OptionA  string `json:"optionA,omitempty"`
	OptionB  string `json:"optionB,omitempty"`
}

// ValidationIssue severities.
const (
	SeverityConflict = "conflict"
	SeverityError    = "error"
	SeverityWarning  = "warning"
)

// ValidationIssue codes raised by stage 2.
const (
	// IssueUnknownRequirement: an active option requires an ID that is not
	// in the catalog. OptionA is the requirer, OptionB the unknown ID.
	IssueUnknownRequirement = "UNKNOWN_REQUIREMENT"
	// IssueRequirementUnavailable: an active option was disabled because a
	// (possibly transitive) requirement is disabled by the engine. OptionA is
	// the disabled option, OptionB the unavailable requirement.
	IssueRequirementUnavailable = "REQUIREMENT_UNAVAILABLE"
	// IssueRequirementNoValue: an active option was switched off because a
	// (possibly transitive) requirement has no value and no default to take.
	// OptionA is the option switched off, OptionB the one with no value.
	IssueRequirementNoValue = "REQUIREMENT_NO_VALUE"
)

// resolveRequires is solver stage 2 (specs/03 §4). It updates st in place:
//
//  1. Cascade: an option that requires an option disabled by the engine is
//     disabled too (DisabledByEngine=true, Active=false, DisabledReason
//     "requires <D> (unavailable)"). This repeats until nothing changes, so
//     it is transitive. When the cascaded option was active, a warning issue
//     IssueRequirementUnavailable is reported.
//  2. No value: an option is switched off (Active=false) when it requires,
//     directly or not, an inactive option that has nothing to render on
//     engineID until the author gives it a value (needsValue). A warning
//     issue IssueRequirementNoValue is reported. The option is not
//     DisabledByEngine and keeps its value: it is on again once the other
//     option has one.
//  3. Activation: starting from the active options, every inactive,
//     available requirement D is activated with Active=true, Value=a copy of
//     D's DefaultValue and AutoActivatedBy=the requirer. Requirements are
//     walked breadth-first, so AutoActivatedBy names the requirer closest to
//     a user-active option; among requirers at the same depth the lowest ID
//     wins. Each option is activated at most once, so cyclic Requires
//     terminate (stage 4 reports the cycle).
//  4. Unknown requirements: every requirement of a final active option that
//     is not in cat (or has no state) yields an error issue
//     IssueUnknownRequirement. Unknown IDs are otherwise ignored.
//
// Options are visited in sorted ID order and the returned issues are sorted
// by (OptionA, Code, OptionB), so the result depends only on the inputs.
// Options in st that are missing from cat are treated as requiring nothing.
func resolveRequires(engineID string, cat map[string]PreambleOption, st map[string]*OptionState) []ValidationIssue {
	ids := make([]string, 0, len(st))
	for id := range st {
		ids = append(ids, id)
	}
	slices.Sort(ids)

	// known reports whether id has both a catalog entry and a state.
	known := func(id string) bool {
		_, inCat := cat[id]
		_, inState := st[id]
		return inCat && inState
	}

	var issues []ValidationIssue

	// 1. Cascade engine-disabled requirements to their dependents.
	for changed := true; changed; {
		changed = false
		for _, id := range ids {
			s := st[id]
			if s.DisabledByEngine {
				continue
			}
			for _, dep := range cat[id].Requires {
				if !known(dep) || !st[dep].DisabledByEngine {
					continue
				}
				if s.Active {
					issues = append(issues, ValidationIssue{
						Severity: SeverityWarning,
						Code:     IssueRequirementUnavailable,
						Message:  fmt.Sprintf("option %q disabled: requires %q (unavailable)", id, dep),
						OptionA:  id,
						OptionB:  dep,
					})
				}
				s.DisabledByEngine = true
				s.Active = false
				s.DisabledReason = "requires " + dep + " (unavailable)"
				changed = true
				break
			}
		}
	}

	// 2. Switch off the options that need a value nobody gave.
	missing := make(map[string]string) // option that cannot be on -> the option with no value
	for _, id := range ids {
		if s := st[id]; known(id) && !s.Active && !s.DisabledByEngine && needsValue(cat[id], engineID) {
			missing[id] = id
		}
	}
	for changed := len(missing) > 0; changed; {
		changed = false
		for _, id := range ids {
			if missing[id] != "" {
				continue
			}
			for _, dep := range cat[id].Requires {
				root := missing[dep]
				if root == "" {
					continue
				}
				if st[id].Active {
					st[id].Active = false
					issues = append(issues, ValidationIssue{
						Severity: SeverityWarning,
						Code:     IssueRequirementNoValue,
						Message:  fmt.Sprintf("option %q switched off: it requires %q, which has no value", id, root),
						OptionA:  id,
						OptionB:  root,
					})
				}
				missing[id] = root
				changed = true
				break
			}
		}
	}

	// 3. Activate requirements breadth-first from the active options.
	var frontier []string
	for _, id := range ids {
		if st[id].Active && !st[id].DisabledByEngine {
			frontier = append(frontier, id)
		}
	}
	for len(frontier) > 0 {
		next := make(map[string]string) // dependency -> requirer
		for _, req := range frontier {  // sorted: the lowest requirer wins
			for _, dep := range cat[req].Requires {
				if !known(dep) {
					continue
				}
				d := st[dep]
				if d.Active || d.DisabledByEngine {
					continue
				}
				if _, claimed := next[dep]; !claimed {
					next[dep] = req
				}
			}
		}
		frontier = frontier[:0]
		for dep, req := range next {
			d := st[dep]
			d.Active = true
			d.Value = copyValue(cat[dep].DefaultValue)
			d.AutoActivatedBy = req
			frontier = append(frontier, dep)
		}
		slices.Sort(frontier)
	}

	// 4. Report unknown requirements of the final active options.
	for _, id := range ids {
		if !st[id].Active {
			continue
		}
		for _, dep := range cat[id].Requires {
			if known(dep) {
				continue
			}
			issues = append(issues, ValidationIssue{
				Severity: SeverityError,
				Code:     IssueUnknownRequirement,
				Message:  fmt.Sprintf("option %q requires unknown option %q", id, dep),
				OptionA:  id,
				OptionB:  dep,
			})
		}
	}

	slices.SortStableFunc(issues, func(a, b ValidationIssue) int {
		return cmp.Or(
			cmp.Compare(a.OptionA, b.OptionA),
			cmp.Compare(a.Code, b.Code),
			cmp.Compare(a.OptionB, b.OptionB),
		)
	})
	return issues
}

// needsValue reports whether o renders on engineID only once the author gives it a value: its
// DefaultValue means "no value" and its template takes the value.
func needsValue(o PreambleOption, engineID string) bool {
	src, ok := emitTemplate(o, engineID)
	return ok && strings.Contains(src, "{{") && noDefault(o)
}

// copyValue returns a deep copy of an option value so an auto-activated
// option never shares a slice or map with its catalog DefaultValue. Scalars,
// and any kind other than slices and maps, are returned as is.
func copyValue(v any) any {
	if v == nil {
		return nil
	}
	return deepCopy(reflect.ValueOf(v)).Interface()
}

func deepCopy(v reflect.Value) reflect.Value {
	switch v.Kind() {
	case reflect.Interface:
		if v.IsNil() {
			return v
		}
		c := deepCopy(v.Elem())
		out := reflect.New(v.Type()).Elem()
		out.Set(c)
		return out
	case reflect.Slice:
		if v.IsNil() {
			return v
		}
		out := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		for i := range v.Len() {
			out.Index(i).Set(deepCopy(v.Index(i)))
		}
		return out
	case reflect.Map:
		if v.IsNil() {
			return v
		}
		out := reflect.MakeMapWithSize(v.Type(), v.Len())
		iter := v.MapRange()
		for iter.Next() {
			out.SetMapIndex(iter.Key(), deepCopy(iter.Value()))
		}
		return out
	case reflect.Array:
		out := reflect.New(v.Type()).Elem()
		for i := range v.Len() {
			out.Index(i).Set(deepCopy(v.Index(i)))
		}
		return out
	}
	return v
}
