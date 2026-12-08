package solver

import (
	"errors"
	"fmt"
	"maps"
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
// DefaultValue is copied as is: catalog values are scalars by convention.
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

// ValidateOption checks the structural rules of a PreambleOption:
//   - ID is "<namespace>.<name>", its prefix equals Namespace and name has no dot;
//   - Control is one of toggle|select|text|number|dimension|font-picker;
//   - a select control has at least one choice;
//   - Weight is within 100..999;
//   - EmitByEngine has at least one entry;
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
	return nil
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
