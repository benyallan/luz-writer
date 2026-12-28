package ast_test

import (
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
)

// LW-136: the default of a property is a value its control can show.
func TestValidateDescriptor_Default(t *testing.T) {
	t.Parallel()
	const maxSafe = 1<<53 - 1 // D-47
	object, list := map[string]any{"a": 1}, []any{"a"}
	cases := []struct {
		control   string
		good, bad []any
	}{
		{ast.ControlToggle, []any{true, false}, []any{nil, "yes", "true", 1, json.Number("1"), object}},
		{ast.ControlSelect, []any{nil, "a", "2", 2, 2.0, json.Number("2"), json.Number("2.0"), 1.5, maxSafe, "9007199254740992"},
			[]any{"", "b", 3, 2.5, json.Number("x"), true, object, list, maxSafe + 1, json.Number("9007199254740992")}},
		{ast.ControlColor, []any{nil, "#a0B1c2"}, []any{"", "red", "#fff", "#12345g", "a0b1c2", 123456, object}},
		{ast.ControlNumber, []any{nil, 0, -1.5, json.Number("12"), maxSafe, -maxSafe, float64(maxSafe), json.Number("9007199254740991"), json.Number("-9007199254740991")},
			[]any{"", "1", true, math.NaN(), math.Inf(1), json.Number("x"), list,
				maxSafe + 1, -maxSafe - 1, float64(maxSafe + 1), json.Number("9007199254740992"), json.Number("-9007199254740993"), json.Number("1e300")}},
		{ast.ControlText, []any{nil, "", "a b"}, []any{1, json.Number("1"), true, object, list}},
		{ast.ControlURL, []any{nil, "", "https://example.com"}, []any{1, false, list}},
		{ast.ControlAnchorPicker, []any{nil, "ch1", "Sec.1:a_b-c"}, []any{"", "a b", "é", "-a", "a}b", strings.Repeat("a", 5000), 1, object}},
	}
	for _, c := range cases {
		d := pluginDescriptor()
		d.Control, d.Options = c.control, nil
		if c.control == ast.ControlSelect {
			d.Options = []ast.PropertyOption{{Value: "a", Label: "A"}, {Value: "2", Label: "Two"}, {Value: "1.5", Label: "Half"},
				{Value: "9007199254740991", Label: "Last"}, {Value: "9007199254740992", Label: "Past"}}
		}
		for _, v := range c.good {
			if d.DefaultValue = v; ast.ValidateDescriptor(d) != nil {
				t.Errorf("%s: default %#v refused: %v", c.control, v, ast.ValidateDescriptor(d))
			}
		}
		for _, v := range c.bad {
			if d.DefaultValue = v; !errors.Is(ast.ValidateDescriptor(d), ast.ErrInvalidDescriptor) {
				t.Errorf("%s: default %#v accepted", c.control, v)
			}
		}
	}
}
