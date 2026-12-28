package solver

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"text/template"
	"unicode"
	"unicode/utf8"

	"github.com/benyallan/luz-writer/internal/compiler/texgen"
)

// ErrInvalidOptionValue is returned when a value does not fit the control of
// its PreambleOption (D-33 normalisation).
var ErrInvalidOptionValue = errors.New("invalid preamble option value")

// ErrRenderOption is returned when an option's emitByEngine template does not
// parse or fails to execute.
var ErrRenderOption = errors.New("preamble option render failed")

// texDimension matches a TeX dimension such as "12pt", "-1.5mm" or ".5em".
var texDimension = regexp.MustCompile(`^-?(\d+(\.\d*)?|\.\d+)(pt|mm|cm|in|bp|pc|dd|cc|sp|em|ex)$`)

// NormalizeValue converts v into the value an emitByEngine template of o
// receives as {{.Value}} (D-33):
//   - toggle: a bool;
//   - select: the chosen choice value, a string that must equal one of
//     o.Choices; a number is accepted when its decimal string is a choice
//     (D-26: numeric defaults with "1".."4" choices);
//   - text: a string, returned escaped with texgen.EscapeTeX;
//   - font-picker: a font name or file name, returned as is: it reaches
//     fontspec, which reads it as a name and never typesets it, so EscapeTeX's
//     quote and ligature mappings would change the name ("My_Font.otf" would
//     become "My\_Font.otf"). A value holding a TeX special character
//     (\ { } % # $ & ^ ~), a control character, a Unicode format character
//     (such as U+200B) or invalid UTF-8 is refused instead (D-33, amended by
//     LW-199);
//   - number: a finite number (int, float or json.Number), returned as float64;
//   - dimension: a TeX dimension string such as "12pt" or "-1.5mm".
//
// Any other value returns an error wrapping ErrInvalidOptionValue. It is
// pure: ValidateOption uses it for a dry render.
func NormalizeValue(o PreambleOption, v any) (any, error) {
	invalid := func(what string) error {
		return fmt.Errorf("solver: %w %q: %#v %s", ErrInvalidOptionValue, o.ID, v, what)
	}
	switch o.Control {
	case ControlToggle:
		b, ok := v.(bool)
		if !ok {
			return nil, invalid("is not a bool")
		}
		return b, nil
	case ControlSelect:
		s, ok := selectString(v)
		if !ok || !slices.ContainsFunc(o.Choices, func(c OptionChoice) bool { return c.Value == s }) {
			return nil, invalid("is not one of the choices")
		}
		return s, nil
	case ControlText:
		s, ok := v.(string)
		if !ok {
			return nil, invalid("is not a string")
		}
		return texgen.EscapeTeX(s), nil
	case ControlFontPicker:
		s, ok := v.(string)
		if !ok {
			return nil, invalid("is not a string")
		}
		if !utf8.ValidString(s) {
			return nil, invalid("is not valid UTF-8")
		}
		if i := strings.IndexFunc(s, notFontNameRune); i >= 0 {
			return nil, invalid(fmt.Sprintf("has %q, which a font name cannot hold", []rune(s[i:])[0]))
		}
		return s, nil
	case ControlNumber:
		f, ok := toFloat(v)
		if !ok {
			return nil, invalid("is not a finite number")
		}
		return f, nil
	case ControlDimension:
		s, ok := v.(string)
		if !ok || !texDimension.MatchString(s) {
			return nil, invalid("is not a TeX dimension")
		}
		return s, nil
	}
	return nil, invalid(fmt.Sprintf("has unknown control %q", o.Control))
}

// selectString returns the choice value a select value names: a string as is,
// or a number formatted as its shortest decimal string.
func selectString(v any) (string, bool) {
	if s, ok := v.(string); ok {
		return s, true
	}
	if f, ok := toFloat(v); ok {
		return strconv.FormatFloat(f, 'f', -1, 64), true
	}
	return "", false
}

// toFloat converts a finite Go or JSON number to float64.
func toFloat(v any) (float64, bool) {
	var f float64
	switch n := v.(type) {
	case int:
		f = float64(n)
	case int8:
		f = float64(n)
	case int16:
		f = float64(n)
	case int32:
		f = float64(n)
	case int64:
		f = float64(n)
	case uint:
		f = float64(n)
	case uint8:
		f = float64(n)
	case uint16:
		f = float64(n)
	case uint32:
		f = float64(n)
	case uint64:
		f = float64(n)
	case float32:
		f = float64(n)
	case float64:
		f = n
	case json.Number:
		p, err := n.Float64()
		if err != nil {
			return 0, false
		}
		f = p
	default:
		return 0, false
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

// emitTemplate returns the emitByEngine entry of o for engineID, else the "*"
// fallback. ok is false when o emits nothing on engineID.
func emitTemplate(o PreambleOption, engineID string) (string, bool) {
	if src, ok := o.EmitByEngine[engineID]; ok {
		return src, true
	}
	src, ok := o.EmitByEngine[EmitFallbackEngine]
	return src, ok
}

// renderData is the data an emitByEngine template is executed with.
type renderData struct {
	Value any
}

// parseTemplate parses src, an emitByEngine template of o. The error wraps ErrRenderOption.
func parseTemplate(o PreambleOption, src string) (*template.Template, error) {
	t, err := template.New(o.ID).Option("missingkey=error").Parse(src)
	if err != nil {
		return nil, fmt.Errorf("solver: %w %q: %v", ErrRenderOption, o.ID, err)
	}
	return t, nil
}

// RenderOption renders the TeX of o on engineID for value (D-33):
// emitByEngine[engineID], else the "*" fallback, is executed as a Go
// text/template with data {Value}, Option("missingkey=error") and no FuncMap,
// after value has been normalised with NormalizeValue. A template without
// "{{" is returned verbatim and value is not inspected. ok is false when o
// has no template for engineID.
//
// Errors wrap ErrInvalidOptionValue (value does not fit the control) or
// ErrRenderOption (the template does not parse, fails to execute or does more
// work than maxRenderWork).
func RenderOption(o PreambleOption, engineID string, value any) (tex string, ok bool, err error) {
	src, ok := emitTemplate(o, engineID)
	if !ok {
		return "", false, nil
	}
	if !strings.Contains(src, "{{") {
		return src, true, nil
	}
	v, err := NormalizeValue(o, value)
	if err != nil {
		return "", true, err
	}
	t, err := parseTemplate(o, src)
	if err != nil {
		return "", true, err
	}
	b := renderBudget{left: maxRenderWork}
	if err := b.execute(t, renderData{Value: v}); err != nil {
		return "", true, fmt.Errorf("solver: %w %q: %v", ErrRenderOption, o.ID, err)
	}
	return b.out.String(), true, nil
}

// renderPreamble renders the options named by order (stage 4 output) on
// engineID: each option's TeX, joined by "\n", with a trailing newline.
// Options with no template for the engine, or whose TeX is empty, add
// nothing. An empty order renders "".
func renderPreamble(cat map[string]PreambleOption, st map[string]*OptionState, order []string, engineID string) (string, error) {
	var b strings.Builder
	for _, id := range order {
		tex, ok, err := RenderOption(cat[id], engineID, st[id].Value)
		if err != nil {
			return "", err
		}
		if !ok || tex == "" {
			continue
		}
		b.WriteString(tex)
		b.WriteByte('\n')
	}
	return b.String(), nil
}

// notFontNameRune reports a rune a font-picker value may not hold: a TeX special character,
// which would end or escape the fontspec argument, or a control character (including the
// Unicode format characters, which a font name never needs).
func notFontNameRune(r rune) bool {
	return strings.ContainsRune(`\{}%#$&^~`, r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
}
