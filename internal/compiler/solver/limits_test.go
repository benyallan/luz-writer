package solver

import (
	"errors"
	"strconv"
	"strings"
	"testing"
)

func TestValidateOption_TemplateLength(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		src  string
		want string // "" = accepted
	}{
		"longest":       {strings.Repeat("x", maxTemplateSource), ""},
		"one byte more": {strings.Repeat("x", maxTemplateSource+1), "template of 131073 bytes, more than the 131072 allowed"},
		// The parser of text/template ends the whole process on this one (LW-309).
		"nested 500,000 times": {strings.Repeat("{{if 1}}", 500_000) + strings.Repeat("{{end}}", 500_000), "bytes, more than"},
	} {
		o := budgetOption("% short")
		o.EmitByEngine["xelatex"] = tc.src
		err := ValidateOption(o)
		if tc.want == "" {
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
			continue
		}
		if !errors.Is(err, ErrInvalidOption) || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), `emitByEngine["xelatex"]`) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
}

func TestValidateOption_NumberOfChoices(t *testing.T) {
	t.Parallel()
	o := budgetOption("% {{.Value}}")
	o.Control, o.DefaultValue = ControlSelect, "1"
	for i := range maxChoices {
		o.Choices = append(o.Choices, OptionChoice{Value: strconv.Itoa(i), Label: "x"})
	}
	if err := ValidateOption(o); err != nil {
		t.Errorf("%d choices: %v", maxChoices, err)
	}
	o.Choices = append(o.Choices, OptionChoice{Value: "more", Label: "x"})
	if err := ValidateOption(o); !errors.Is(err, ErrInvalidOption) || !strings.Contains(err.Error(), "501 choices, more than the 500 allowed") {
		t.Errorf("%d choices: %v", maxChoices+1, err)
	}
}
