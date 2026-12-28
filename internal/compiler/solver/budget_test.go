package solver

import (
	"errors"
	"strings"
	"testing"
)

func budgetOption(src string) PreambleOption {
	return PreambleOption{
		ID: "core.b", Namespace: "core", Control: ControlText, DefaultValue: "abc", Weight: 500,
		EmitByEngine: map[string]string{EmitFallbackEngine: src},
	}
}

// Without the budget these run until the test times out or the memory is full.
func TestRenderOption_StopsTemplatesThatDoTooMuch(t *testing.T) {
	t.Parallel()
	double := func(expr string) string {
		return `{{$x := "\\\\\\\\"}}` + strings.Repeat("{{$x = "+expr+"}}", 60)
	}
	for name, src := range map[string]string{
		"output":              `{{range 1000000000}}x{{end}}`,
		"long output":         `{{range 3000}}` + strings.Repeat("x", 1000) + `{{end}}`,
		"empty loop":          `{{range 1000000000000}}{{end}}`,
		"loop in if":          `{{if .Value}}{{range 1000000000000}}{{end}}{{end}}`,
		"loop in else":        `{{if not .Value}}{{else}}{{range 1000000000000}}{{end}}{{end}}`,
		"loop in with":        `{{with .Value}}{{range 1000000000000}}{{end}}{{end}}`,
		"loop in with else":   `{{with ""}}{{else}}{{range 1000000000000}}{{end}}{{end}}`,
		"loop in range else":  `{{range 0}}{{else}}{{range 1000000000000}}{{end}}{{end}}`,
		"loop with continue":  `{{range 1000000000000}}{{continue}}{{end}}`,
		"loop in a define":    `{{define "a"}}{{range 1000000000000}}{{end}}{{end}}{{template "a"}}`,
		"calls that branch":   `{{define "a"}}{{if lt (len .) 60}}{{template "a" (print . "x")}}{{template "a" (print . "x")}}{{end}}{{end}}{{template "a" ""}}`,
		"calls with slices":   `{{define "a"}}{{if .}}{{template "a" (slice . 1)}}{{template "a" (slice . 1)}}{{end}}{{end}}{{template "a" "` + strings.Repeat("x", 60) + `"}}`,
		"print doubles":       double(`print $x $x`),
		"println doubles":     double(`println $x $x`),
		"printf doubles":      double(`printf "%s%s" $x $x`),
		"printf same arg":     double(`printf "%[1]s%[1]s" $x`),
		"js doubles":          double(`js $x`),
		"html doubles":        double(`html $x $x`),
		"urlquery doubles":    double(`urlquery $x $x`),
		"wide printf in loop": `{{range 1000000}}{{$x := printf "%999999d" 1}}{{end}}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := budgetOption(src)
			_, _, err := RenderOption(o, "xelatex", "abc")
			if !errors.Is(err, ErrRenderOption) || !strings.Contains(err.Error(), errRenderWork.Error()) {
				t.Fatalf("RenderOption = %v, want %v", err, errRenderWork)
			}
			if err := ValidateOption(o); !errors.Is(err, ErrInvalidOption) {
				t.Errorf("ValidateOption = %v, want ErrInvalidOption", err)
			}
		})
	}
}

func TestRenderOption_BudgetKeepsTheTemplateLanguage(t *testing.T) {
	t.Parallel()
	for src, want := range map[string]string{
		`{{range $i := 3}}{{if eq $i 1}}{{continue}}{{end}}[{{$i}}]{{end}}`:                  "[0][2]",
		`{{define "a"}}<{{.}}>{{end}}{{template "a" .Value}}{{template "a" 2}}`:              "<abc><2>",
		`{{print "a" 1 2 "b"}}|{{printf "%s-%03d" .Value 7}}|{{println "x"}}`:                "a1 2b|abc-007|x\n",
		`{{html "<a>"}}|{{js "'"}}|{{urlquery "a b"}}|{{.Value | printf "%q"}}|{{len "ab"}}`: `&lt;a&gt;|\'|a+b|"abc"|2`,
		`{{range 2000}}{{end}}` + strings.Repeat("x", 200_000):                               strings.Repeat("x", 200_000),
	} {
		got, ok, err := RenderOption(budgetOption(src), "xelatex", "abc")
		if err != nil || !ok || got != want {
			t.Errorf("RenderOption(%.60s) = %.60q, %v, %v, want %.60q", src, got, ok, err, want)
		}
	}
	// The name of the counter is not part of the language.
	if _, _, err := RenderOption(budgetOption("{{luzStep}}"), "xelatex", "abc"); !errors.Is(err, ErrRenderOption) {
		t.Errorf("a template that calls the counter: %v, want ErrRenderOption", err)
	}
}

// Arguments that are too long for the budget are refused before the string is built.
func TestRenderBudget_BuildRefusesFirst(t *testing.T) {
	t.Parallel()
	b := renderBudget{left: 10}
	if _, err := b.build(3, []any{"ab", 1, "cd"}, func() string { t.Error("built"); return "" }); !errors.Is(err, errRenderWork) {
		t.Errorf("build = %v, want %v", err, errRenderWork)
	}
	if s, err := b.build(2, []any{"ab", 1, "cd"}, func() string { return "abcd" }); err != nil || s != "abcd" || b.left != 6 {
		t.Errorf("build = %q, %v with %d left, want 6 left", s, err, b.left)
	}
}
