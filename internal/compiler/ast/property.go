package ast

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/benyallan/luz-writer/internal/domain/workspace"
)

// ErrInvalidDescriptor is wrapped by every error ValidateDescriptor returns.
var ErrInvalidDescriptor = errors.New("ast: invalid property descriptor")

// NamespaceCore is the namespace of Core properties. Core values are stored in attrs[key];
// plugin values (any other, reverse-DNS namespace) in attrs.pluginData[namespace][key].
const NamespaceCore = "core"

// Property targets: a block node or a semanticSpan mark.
const (
	TargetBlock = "block"
	TargetSpan  = "span"
)

// Property control kinds (PropertyControlKind in references/02 §PropertyDescriptor).
const (
	ControlToggle       = "toggle"
	ControlText         = "text"
	ControlSelect       = "select"
	ControlColor        = "color"
	ControlNumber       = "number"
	ControlAnchorPicker = "anchor-picker"
	ControlURL          = "url"
)

// Inspector groups used by Core (English labels; i18n comes later).
const (
	GroupStructure  = "Structure"
	GroupAppearance = "Appearance"
	GroupLinks      = "Links"
)

// PropertyOption is one choice of a select control.
type PropertyOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// VisibleWhen shows a property only while the property Key (same target and namespace) equals
// Equals.
type VisibleWhen struct {
	Key    string `json:"key"`
	Equals any    `json:"equals"`
}

// PropertyDescriptor declares one Inspector property (Godot-style). Its JSON mirrors the TS
// PropertyDescriptor interface 1:1.
type PropertyDescriptor struct {
	Key          string           `json:"key"`
	Namespace    string           `json:"namespace"`
	Target       string           `json:"target"` // block|span
	Group        string           `json:"group"`
	Label        string           `json:"label"`
	Description  string           `json:"description,omitempty"`
	Control      string           `json:"control"` // toggle|text|select|color|number|anchor-picker|url
	DefaultValue any              `json:"defaultValue"`
	Options      []PropertyOption `json:"options,omitempty"`
	VisibleWhen  *VisibleWhen     `json:"visibleWhen,omitempty"`
}

// ValidateDescriptor checks the shape of d. Every failure wraps ErrInvalidDescriptor.
//
// Rules:
//   - key is an identifier [A-Za-z][A-Za-z0-9_]* and is not "pluginData" (D-28);
//   - namespace is "core" or reverse-DNS: two or more dot-separated segments of [a-z0-9-]+,
//     lowercase only (D-25); a "core" key must be a core attr of its target;
//   - target is block or span; control is one of the PropertyControlKind values;
//   - group and label are non-empty;
//   - select has at least one option; options have non-empty, unique values and non-empty
//     labels; only select may have options (D-28);
//   - visibleWhen, when set, names another valid key, meaning another property of the same
//     target and namespace (D-28);
//   - defaultValue fits the control (checkDefault).
//
// Plugin namespace ownership (a plugin may only use its own id) and the existence of the
// visibleWhen key are checked by LW-070.
func ValidateDescriptor(d PropertyDescriptor) error {
	if !validPropertyKey(d.Key) {
		return invalidDescriptor("key %q must match [A-Za-z][A-Za-z0-9_]*", d.Key)
	}
	if d.Key == AttrPluginData {
		return invalidDescriptor("key %q is reserved", d.Key)
	}
	switch d.Target {
	case TargetBlock, TargetSpan:
	default:
		return invalidDescriptor("key %q: target %q must be %q or %q", d.Key, d.Target, TargetBlock, TargetSpan)
	}
	if d.Namespace == NamespaceCore {
		if !isCoreKey(d.Target, d.Key) {
			return invalidDescriptor("key %q is not a core %s attr", d.Key, d.Target)
		}
	} else if !validReverseDNS(d.Namespace) {
		return invalidDescriptor("key %q: namespace %q must be %q or reverse-DNS", d.Key, d.Namespace, NamespaceCore)
	}
	if !validControl(d.Control) {
		return invalidDescriptor("key %q: unknown control %q", d.Key, d.Control)
	}
	if strings.TrimSpace(d.Group) == "" {
		return invalidDescriptor("key %q: group is empty", d.Key)
	}
	if strings.TrimSpace(d.Label) == "" {
		return invalidDescriptor("key %q: label is empty", d.Key)
	}
	if d.Control == ControlSelect && len(d.Options) == 0 {
		return invalidDescriptor("key %q: select control needs at least one option", d.Key)
	}
	if d.Control != ControlSelect && len(d.Options) > 0 {
		return invalidDescriptor("key %q: only a select control may have options", d.Key)
	}
	seen := make(map[string]bool, len(d.Options))
	for i, o := range d.Options {
		if o.Value == "" {
			return invalidDescriptor("key %q: options[%d] has an empty value", d.Key, i)
		}
		if strings.TrimSpace(o.Label) == "" {
			return invalidDescriptor("key %q: options[%d] has an empty label", d.Key, i)
		}
		if seen[o.Value] {
			return invalidDescriptor("key %q: duplicate option value %q", d.Key, o.Value)
		}
		seen[o.Value] = true
	}
	if w := d.VisibleWhen; w != nil {
		if !validPropertyKey(w.Key) || w.Key == d.Key {
			return invalidDescriptor("key %q: visibleWhen.key %q must name another property", d.Key, w.Key)
		}
	}
	return checkDefault(d)
}

// checkDefault checks that the defaultValue of d is one its control can show:
//   - toggle: a bool;
//   - select: null or the value of an option; a number names the option of its decimal string (D-26);
//   - color: null or #RRGGBB;
//   - number: null or a finite number;
//   - text and url: null or a string;
//   - anchor-picker: null or an anchor id as Validate accepts it (D-24).
//
// A number outside ±(2^53-1) is refused: a save would refuse it too (D-47).
func checkDefault(d PropertyDescriptor) error {
	v := d.DefaultValue
	bad := func(want string) error {
		return invalidDescriptor("key %q: the default of a %s control must be %s, got %s", d.Key, d.Control, want, show(v))
	}
	if d.Control == ControlToggle {
		if _, ok := v.(bool); !ok {
			return bad("true or false")
		}
		return nil
	}
	if v == nil {
		return nil
	}
	if _, n, found := workspace.FindUnsafeNumber(v); found {
		return invalidDescriptor("key %q: the default %s is outside ±(2^53-1)", d.Key, n)
	}
	s, isString := v.(string)
	switch d.Control {
	case ControlSelect:
		if n, ok := numberAttr(v); ok {
			s, isString = strconv.FormatFloat(n, 'f', -1, 64), true
		}
		if !isString || !slices.ContainsFunc(d.Options, func(o PropertyOption) bool { return o.Value == s }) {
			return bad("null or the value of an option")
		}
	case ControlColor:
		if !isString || !isHexColor(s) {
			return bad("null or #RRGGBB")
		}
	case ControlNumber:
		if _, ok := numberAttr(v); !ok {
			return bad("null or a number")
		}
	case ControlText, ControlURL:
		if !isString {
			return bad("null or a string")
		}
	case ControlAnchorPicker:
		if !isString || !isSafeAnchor(s) {
			return bad("null or an anchor id (A-Z, a-z, 0-9, ., _, :, -)")
		}
	}
	return nil
}

func invalidDescriptor(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidDescriptor, fmt.Sprintf(format, args...))
}

func validControl(c string) bool {
	switch c {
	case ControlToggle, ControlText, ControlSelect, ControlColor, ControlNumber, ControlAnchorPicker, ControlURL:
		return true
	}
	return false
}

// validPropertyKey reports whether k is an ASCII identifier [A-Za-z][A-Za-z0-9_]* (attr keys are
// camelCase JSON names).
func validPropertyKey(k string) bool {
	if k == "" {
		return false
	}
	for i, r := range k {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
		case i > 0 && (r >= '0' && r <= '9' || r == '_'):
		default:
			return false
		}
	}
	return true
}

// validReverseDNS reports whether ns is a reverse-DNS namespace per D-25: two or more
// dot-separated segments, each [a-z0-9-]+ (lowercase only), e.g. "com.example.my-plugin". "core"
// is the only single-segment namespace and is handled by the caller. This check is a deliberate
// duplicate of the solver's namespace rule (ast must not import solver); a follow-up card makes
// both packages share one validator.
func validReverseDNS(ns string) bool {
	segs := strings.Split(ns, ".")
	if len(segs) < 2 {
		return false
	}
	for _, s := range segs {
		if s == "" {
			return false
		}
		for _, r := range s {
			switch {
			case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-':
			default:
				return false
			}
		}
	}
	return true
}
