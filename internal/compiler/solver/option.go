package solver

import (
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/benyallan/luz-writer/internal/compiler/engines"
)

// Control kinds a PreambleOption can be edited with (specs/03 §3).
const (
	ControlToggle     = "toggle"
	ControlSelect     = "select"
	ControlText       = "text"
	ControlNumber     = "number"
	ControlDimension  = "dimension"
	ControlFontPicker = "font-picker"
)

// validControls lists every accepted PreambleOption.Control value.
var validControls = [...]string{
	ControlToggle,
	ControlSelect,
	ControlText,
	ControlNumber,
	ControlDimension,
	ControlFontPicker,
}

// Weight bounds of the preamble weight bands (specs/03 §3.1).
const (
	MinWeight = 100
	MaxWeight = 999
)

// EmitFallbackEngine is the EmitByEngine key used when an engine has no
// entry of its own.
const EmitFallbackEngine = "*"

// ErrInvalidOption is returned when a PreambleOption fails validation.
var ErrInvalidOption = errors.New("invalid preamble option")

// OptionChoice is one value of a select control.
type OptionChoice struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// PreambleOption is one declarative preamble setting contributed by the Core
// or by a plugin (specs/03 §3). The solver decides from these declarations
// whether the option is available, active and where its TeX is emitted.
type PreambleOption struct {
	ID                   string            `json:"id"`
	Namespace            string            `json:"namespace"`
	Category             string            `json:"category"`
	Label                string            `json:"label"`
	Description          string            `json:"description,omitempty"`
	Control              string            `json:"control"` // toggle|select|text|number|dimension|font-picker
	DefaultValue         any               `json:"defaultValue"`
	Choices              []OptionChoice    `json:"choices,omitempty"`
	Hidden               bool              `json:"hidden,omitempty"`
	RequiredCapabilities []string          `json:"requiredCapabilities,omitempty"`
	ExcludedEngines      []string          `json:"excludedEngines,omitempty"`
	EngineNotes          map[string]string `json:"engineNotes,omitempty"`
	Weight               int               `json:"weight"`
	Requires             []string          `json:"requires,omitempty"`
	ConflictsWith        []string          `json:"conflictsWith,omitempty"`
	Before               []string          `json:"before,omitempty"`
	After                []string          `json:"after,omitempty"`
	EmitByEngine         map[string]string `json:"emitByEngine"` // engine ID or "*" fallback
}

// clone returns a copy of o whose slices and maps share no memory with o.
// DefaultValue is copied as is: ValidateOption accepts scalars only.
func (o PreambleOption) clone() PreambleOption {
	o.Choices = slices.Clone(o.Choices)
	o.RequiredCapabilities = slices.Clone(o.RequiredCapabilities)
	o.ExcludedEngines = slices.Clone(o.ExcludedEngines)
	o.EngineNotes = maps.Clone(o.EngineNotes)
	o.Requires = slices.Clone(o.Requires)
	o.ConflictsWith = slices.Clone(o.ConflictsWith)
	o.Before = slices.Clone(o.Before)
	o.After = slices.Clone(o.After)
	o.EmitByEngine = maps.Clone(o.EmitByEngine)
	return o
}

// Limits of what a plugin may declare in one option (LW-309).
const (
	// maxTemplateSource is the length in bytes of one EmitByEngine entry. The parser of
	// text/template calls itself for each nested block, and Go ends the process when a few MB of
	// them use up the stack. It is maxRenderWork, as a longer template could not run.
	maxTemplateSource = maxRenderWork
	// maxChoices is the number of choices of a select: each is rendered when it is registered.
	maxChoices = 500
)

// ValidateOption checks the structural rules of a PreambleOption:
//   - ID is "<namespace>.<name>", its prefix equals Namespace and name has no dot;
//   - Control is one of toggle|select|text|number|dimension|font-picker;
//   - DefaultValue is nil or a scalar (bool, string, number), so that a copy shares nothing;
//   - a select control has 1 to maxChoices choices, no two with the same value, and a DefaultValue
//     that is nil or names one of those values, as a string or a number;
//   - Requires, ConflictsWith, Before and After name no option twice and never o itself;
//   - Weight is within 100..999;
//   - EmitByEngine has at least one entry, none longer than maxTemplateSource;
//   - every EmitByEngine template parses, and renders for DefaultValue and for every choice
//     (D-33); a DefaultValue that means "no value" (nil, or "" where the control takes no empty
//     string) is not rendered, as the option is then off;
//   - every RequiredCapabilities entry is a known engine capability.
//
// Every failure wraps ErrInvalidOption. Plugin namespace ownership is not
// checked here (LW-070).
func ValidateOption(o PreambleOption) error {
	invalid := func(format string, args ...any) error {
		return fmt.Errorf("solver: %w %q: %s", ErrInvalidOption, o.ID, fmt.Sprintf(format, args...))
	}

	if !validNamespace(o.Namespace) {
		return invalid("namespace %q must be dot-separated segments of [A-Za-z0-9_-]", o.Namespace)
	}
	name, ok := strings.CutPrefix(o.ID, o.Namespace+".")
	if !ok || !validSegment(name) {
		return invalid("id must be %q followed by a name of [A-Za-z0-9_-]", o.Namespace+".")
	}
	if !slices.Contains(validControls[:], o.Control) {
		return invalid("unknown control %q", o.Control)
	}
	if o.Control == ControlSelect && len(o.Choices) == 0 {
		return invalid("select control needs at least one choice")
	}
	if len(o.Choices) > maxChoices {
		return invalid("%d choices, more than the %d allowed", len(o.Choices), maxChoices)
	}
	if !scalar(o.DefaultValue) {
		return invalid("default value of type %T is not a scalar", o.DefaultValue)
	}
	if o.Control == ControlSelect {
		values := make(map[string]bool, len(o.Choices))
		for _, c := range o.Choices {
			if values[c.Value] {
				return invalid("choice value %q is repeated", c.Value)
			}
			values[c.Value] = true
		}
		if o.DefaultValue != nil {
			// As in NormalizeValue: a number names the choice of its decimal string (D-26).
			if s, ok := selectString(o.DefaultValue); !ok || !values[s] {
				return invalid("default value %#v is not one of the choices", o.DefaultValue)
			}
		}
	}
	for _, l := range []struct {
		name string
		ids  []string
	}{{"requires", o.Requires}, {"conflictsWith", o.ConflictsWith}, {"before", o.Before}, {"after", o.After}} {
		seen := make(map[string]bool, len(l.ids))
		for _, id := range l.ids {
			if id == o.ID {
				return invalid("%s names the option itself, %q", l.name, id)
			}
			if seen[id] {
				return invalid("%s names %q twice", l.name, id)
			}
			seen[id] = true
		}
	}
	if o.Weight < MinWeight || o.Weight > MaxWeight {
		return invalid("weight %d outside %d..%d", o.Weight, MinWeight, MaxWeight)
	}
	if len(o.EmitByEngine) == 0 {
		return invalid("emitByEngine must not be empty")
	}
	for _, c := range o.RequiredCapabilities {
		if !engines.Capability(c).Valid() {
			return invalid("unknown required capability %q", c)
		}
	}
	if engine, err := checkTemplates(o); err != nil {
		return invalid("emitByEngine[%q]: %v", engine, err)
	}
	return nil
}

// checkTemplates parses every EmitByEngine template of o and renders it for the values the
// solver can give it without the author's choice: DefaultValue and each choice. It returns the
// first failure, in the order of the engine IDs, with its engine.
func checkTemplates(o PreambleOption) (engine string, err error) {
	var values []any
	if !noDefault(o) {
		values = append(values, o.DefaultValue)
	}
	if o.Control == ControlSelect {
		for _, c := range o.Choices {
			values = append(values, c.Value)
		}
	}
	for _, engine := range slices.Sorted(maps.Keys(o.EmitByEngine)) {
		if n := len(o.EmitByEngine[engine]); n > maxTemplateSource {
			return engine, fmt.Errorf("template of %d bytes, more than the %d allowed", n, maxTemplateSource)
		}
		if _, err := parseTemplate(o, o.EmitByEngine[engine]); err != nil {
			return engine, err
		}
		for _, v := range values {
			if _, _, err := RenderOption(o, engine, v); err != nil {
				return engine, err
			}
		}
	}
	return "", nil
}

// noDefault reports whether the DefaultValue of o means "no value": nil, or "" where the control
// takes no empty string. The option is then off until it is given one.
func noDefault(o PreambleOption) bool {
	_, err := NormalizeValue(o, o.DefaultValue)
	return err != nil && !isActiveValue(o.DefaultValue)
}

// scalar reports whether v is nil, a bool, a string (json.Number too) or a number.
func scalar(v any) bool {
	if v == nil {
		return true
	}
	switch reflect.TypeOf(v).Kind() {
	case reflect.Bool, reflect.String,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return true
	}
	return false
}

// ValidOptionID reports whether id has the form of an option ID, "<namespace>.<name>". It does
// not say that such an option exists.
func ValidOptionID(id string) bool {
	i := strings.LastIndexByte(id, '.')
	return i > 0 && validNamespace(id[:i]) && validSegment(id[i+1:])
}

// validNamespace reports whether ns is one or more dot-separated valid
// segments, e.g. "core" or "com.example.plugin".
func validNamespace(ns string) bool {
	if ns == "" {
		return false
	}
	for seg := range strings.SplitSeq(ns, ".") {
		if !validSegment(seg) {
			return false
		}
	}
	return true
}

// validSegment reports whether s is a non-empty run of [A-Za-z0-9_-].
func validSegment(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
		default:
			return false
		}
	}
	return true
}
