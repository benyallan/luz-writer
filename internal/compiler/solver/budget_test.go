package solver

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"text/template"
	"time"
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
		"long body in an if":  `{{range 100}}{{if 1}}` + strings.Repeat("{{$x := 0}}", 300) + `{{end}}{{end}}`,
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
		strings.Repeat("{{range 1}}", 50) + "x" + strings.Repeat("{{end}}", 50):              "x",
		`{{range 2000}}{{end}}` + strings.Repeat("x", 40_000):                                strings.Repeat("x", 40_000),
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
	if _, err := b.build(3, 0, []any{"ab", 1, "cd"}, func() string { t.Error("built"); return "" }); !errors.Is(err, errRenderWork) {
		t.Errorf("build = %v, want %v", err, errRenderWork)
	}
	if _, err := b.build(1, 11, nil, func() string { t.Error("built"); return "" }); !errors.Is(err, errRenderWork) {
		t.Errorf("build with padding = %v, want %v", err, errRenderWork)
	}
	if _, err := b.build(3, 0, []any{renderData{Value: "abcd"}}, func() string { t.Error("built"); return "" }); !errors.Is(err, errRenderWork) {
		t.Errorf("build with the data = %v, want %v", err, errRenderWork)
	}
	if s, err := b.build(2, 6, []any{"ab", 1, "cd"}, func() string { return "abcd" }); err != nil || s != "abcd" || b.left != 6 {
		t.Errorf("build = %q, %v with %d left, want 6 left", s, err, b.left)
	}
}

func TestPadding(t *testing.T) {
	t.Parallel()
	over := maxRenderWork + 1
	for _, tc := range []struct {
		format string
		args   []any
		want   int
	}{
		{"no verb 123456", nil, 0},
		{"\\foo{2026} %s %d%% 77", nil, 0},
		{"%5d and %-12.3f 99", nil, 20},
		{"%+08d%05s", nil, 13},
		{"%*d", []any{40, "x"}, 40},
		{"%-*.*f", []any{-7, 3}, 14},
		{"%[1]d", nil, 1},
		{"%99999999999999999999d%9d", nil, over},
		{"%99999d%99999d", nil, over},
		{"%", nil, 0},
		{"%12", nil, 12},
	} {
		if got := padding(tc.format, tc.args); got != tc.want {
			t.Errorf("padding(%q, %v) = %d, want %d", tc.format, tc.args, got, tc.want)
		}
	}
}

// Small templates that are slow or large without many steps (found in the review of LW-306).
// Not parallel: it measures time and memory.
func TestRenderOption_SmallTemplatesStaySmall(t *testing.T) {
	long := `{{$a := .Value}}` + strings.Repeat("{{$a = print $a $a}}", 11)
	for name, src := range map[string]string{
		"comparisons":  long + `{{$b := print $a}}{{range 3800}}` + strings.Repeat("{{if eq $a $b}}{{end}}", 1200) + `{{end}}`,
		"long body":    `{{range 1000000}}` + strings.Repeat("{{if 0}}{{end}}", 10_000) + `{{end}}`,
		"in an if":     `{{range 1000000}}{{if 1}}` + strings.Repeat("{{if 0}}{{end}}", 5000) + `{{end}}{{end}}`,
		"long define":  `{{define "a"}}` + strings.Repeat("{{if 0}}{{end}}", 5000) + `{{end}}{{range 1000000}}{{template "a"}}{{end}}`,
		"wide printf":  `{{printf "` + strings.Repeat("%999999[1]d", 1000) + `" 1}}`,
		"star printf":  `{{printf "` + strings.Repeat("%[2]*[1]d", 1000) + `" 1 999999}}`,
		"precise":      `{{printf "` + strings.Repeat("%.999999[1]d", 1000) + `" 1}}`,
		"deep ranges":  strings.Repeat("{{range 1}}", 3000) + strings.Repeat("{{end}}", 3000),
		"deep in else": strings.Repeat("{{range 0}}{{else}}", 3000) + `{{range 1000000}}{{end}}` + strings.Repeat("{{end}}", 3000),
		"many compare": long + `{{range 1000000}}{{eq $a` + strings.Repeat(" $a", 1000) + `}}{{end}}`,
	} {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		start := time.Now()
		_, _, err := RenderOption(budgetOption(src), "xelatex", strings.Repeat("x", 20))
		d := time.Since(start)
		runtime.ReadMemStats(&after)
		mb := (after.TotalAlloc - before.TotalAlloc) >> 20
		t.Logf("%s: %d KB of source, %v, %d MB", name, len(src)>>10, d, mb)
		if err == nil || !strings.Contains(err.Error(), errRenderWork.Error()) {
			t.Errorf("%s: %.200v, want %v", name, err, errRenderWork)
		}
		if d > 10*time.Second || mb > 200 {
			t.Errorf("%s took %v and %d MB", name, d, mb)
		}
	}
}

// The work of a turn is the length of the source of its body, counted once at any depth.
func TestCountSteps(t *testing.T) {
	t.Parallel()
	tmpl := template.Must(template.New("a").Parse(`ab{{range 2}}{{range 3}}cde{{end}}{{end}}`))
	n, err := countSteps(tmpl.Root)
	inner := len("{{if }}{{end}}3cde")
	if want := len("ab{{if }}{{end}}2") + inner; err != nil || n != want {
		t.Fatalf("countSteps = %d, %v, want %d", n, err, want)
	}
	if got, want := tmpl.Root.String(), fmt.Sprintf(`ab{{range 2}}{{luzStep %d}}{{range 3}}{{luzStep %d}}cde{{end}}{{end}}`, stepWork+inner, stepWork+3); got != want {
		t.Errorf("tree = %s, want %s", got, want)
	}
}
