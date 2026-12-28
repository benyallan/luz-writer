package solver

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"regexp"
	"slices"
	"strings"
	"testing"
	"text/template"

	"github.com/benyallan/luz-writer/internal/compiler/engines"
	"github.com/benyallan/luz-writer/internal/compiler/texgen"
	"github.com/benyallan/luz-writer/internal/domain/workspace"
)

// coreARenderForTest renders option o on engineID for value as the LW-038
// renderer does under D-33: pick EmitByEngine[engineID] else "*", normalise
// Value by control (toggle=>bool, select=>a choice value, text|font-picker
// =>EscapeTeX'd string) and execute the template with data {Value},
// missingkey=error and no FuncMap. ok is false when o emits nothing on
// engineID.
func coreARenderForTest(o PreambleOption, engineID string, value any) (out string, ok bool, err error) {
	tmpl, ok := o.EmitByEngine[engineID]
	if !ok {
		tmpl, ok = o.EmitByEngine[EmitFallbackEngine]
	}
	if !ok {
		return "", false, nil
	}

	var v any
	switch o.Control {
	case ControlToggle:
		b, isBool := value.(bool)
		if !isBool {
			return "", true, fmt.Errorf("%s: toggle value %#v is not a bool", o.ID, value)
		}
		v = b
	case ControlSelect:
		s, isString := value.(string)
		if !isString || !slices.ContainsFunc(o.Choices, func(c OptionChoice) bool { return c.Value == s }) {
			return "", true, fmt.Errorf("%s: select value %#v is not a choice", o.ID, value)
		}
		v = s
	case ControlText, ControlFontPicker:
		s, isString := value.(string)
		if !isString {
			return "", true, fmt.Errorf("%s: text value %#v is not a string", o.ID, value)
		}
		v = texgen.EscapeTeX(s)
		if o.Control == ControlFontPicker {
			v = s // a font name reaches fontspec as is (D-33, LW-199)
		}
	default:
		return "", true, fmt.Errorf("%s: control %s not used by core part A", o.ID, o.Control)
	}

	t, err := template.New(o.ID).Option("missingkey=error").Parse(tmpl)
	if err != nil {
		return "", true, err
	}
	var b strings.Builder
	if err := t.Execute(&b, map[string]any{"Value": v}); err != nil {
		return "", true, err
	}
	return b.String(), true, nil
}

// coreADefaultGeometry is the geometry of the default PDF profile (LW-009):
// 148x210 mm trim, no bleed, margins 20/25/22/18 mm, mirrored.
func coreADefaultGeometry() workspace.PageGeometry {
	return workspace.NewDefaultPDFProfile("P", "PDF", "pdf", "C").PageGeometry
}

// coreAUserWithGeometry returns user plus the core.geometry value for g, as
// the exporter supplies it.
func coreAUserWithGeometry(t *testing.T, user map[string]any, g workspace.PageGeometry) map[string]any {
	t.Helper()
	gv, err := CoreAGeometryValue(g)
	if err != nil {
		t.Fatalf("CoreAGeometryValue: %v", err)
	}
	out := map[string]any{CoreGeometryID: gv}
	for k, v := range user {
		out[k] = v
	}
	return out
}

// coreARender runs stages 1-4 over opts for engineID and user values and
// joins the rendered templates of the ordered active options with "\n", plus
// a trailing newline (the LW-038 render rule).
func coreARender(t *testing.T, opts []PreambleOption, engineID string, user map[string]any) string {
	t.Helper()
	eng, err := engines.DefaultRegistry().Get(engineID)
	if err != nil {
		t.Fatalf("engine %q: %v", engineID, err)
	}
	st := filterByEngine(eng, opts, user)
	cat := make(map[string]PreambleOption, len(opts))
	for _, o := range opts {
		cat[o.ID] = o
	}
	for _, is := range resolveRequires(engines.EngineXeLaTeX, cat, st) {
		if is.Severity == SeverityError {
			t.Fatalf("stage 2 error issue: %+v", is)
		}
	}
	if issues := detectConflicts(cat, st); len(issues) > 0 {
		t.Fatalf("unexpected conflicts: %+v", issues)
	}
	var active []PreambleOption
	for _, o := range opts {
		if st[o.ID].Active {
			active = append(active, o)
		}
	}
	order, err := topoOrder(active)
	if err != nil {
		t.Fatalf("topoOrder: %v", err)
	}
	var b strings.Builder
	for _, id := range order {
		tex, ok, err := coreARenderForTest(cat[id], engineID, st[id].Value)
		if err != nil || !ok {
			t.Fatalf("render %s: ok=%v err=%v", id, ok, err)
		}
		b.WriteString(tex)
		b.WriteString("\n")
	}
	return b.String()
}

func coreAByID(t *testing.T, id string) PreambleOption {
	t.Helper()
	for _, o := range CoreOptionsA() {
		if o.ID == id {
			return o
		}
	}
	t.Fatalf("option %q not in CoreOptionsA", id)
	return PreambleOption{}
}

func TestSolver_CoreOptionsA_ValidAndInsideWeightBands(t *testing.T) {
	t.Parallel()
	// specs/03 §3.1: 100-149 class, 150-199 geometry, 200-249 encoding/fonts/lang.
	bands := map[string][2]int{
		CoreDocumentClassID:  {100, 149},
		CoreGeometryID:       {150, 199},
		CoreLegacyEncodingID: {200, 249},
		CoreFontspecID:       {200, 249},
		CoreMainFontID:       {200, 249},
		CoreBabelID:          {200, 249},
		CoreCsquotesID:       {200, 249},
	}
	wantWeight := map[string]int{
		CoreDocumentClassID: 100, CoreGeometryID: 150, CoreLegacyEncodingID: 200,
		CoreFontspecID: 210, CoreMainFontID: 220, CoreBabelID: 230, CoreCsquotesID: 240,
	}
	opts := CoreOptionsA()
	if len(opts) != len(bands) {
		t.Fatalf("got %d options, want %d", len(opts), len(bands))
	}
	for _, o := range opts {
		if err := ValidateOption(o); err != nil {
			t.Errorf("ValidateOption(%s): %v", o.ID, err)
		}
		band, ok := bands[o.ID]
		if !ok {
			t.Errorf("unexpected option %s", o.ID)
			continue
		}
		if o.Weight < band[0] || o.Weight > band[1] {
			t.Errorf("%s weight %d outside band %d..%d", o.ID, o.Weight, band[0], band[1])
		}
		if o.Weight != wantWeight[o.ID] {
			t.Errorf("%s weight %d, want %d", o.ID, o.Weight, wantWeight[o.ID])
		}
		if o.Namespace != "core" {
			t.Errorf("%s namespace %q, want core", o.ID, o.Namespace)
		}
		if len(o.EmitByEngine) == 0 {
			t.Errorf("%s has no EmitByEngine entry", o.ID)
		}
		if o.Label == "" || o.Category == "" {
			t.Errorf("%s needs a label and a category", o.ID)
		}
	}
	if err := NewCatalog().Register(opts...); err != nil {
		t.Fatalf("Register(CoreOptionsA()...): %v", err)
	}
}

func TestSolver_CoreOptionsA_UniqueIDs(t *testing.T) {
	t.Parallel()
	seen := map[string]bool{}
	for _, o := range CoreOptionsA() {
		if seen[o.ID] {
			t.Errorf("duplicate id %s", o.ID)
		}
		seen[o.ID] = true
	}
}

// Select choices are strings (D-26), unique, and contain the default
// (the stricter LW-130 validation).
func TestSolver_CoreOptionsA_SelectChoices(t *testing.T) {
	t.Parallel()
	for _, o := range CoreOptionsA() {
		if o.Control != ControlSelect {
			if len(o.Choices) != 0 {
				t.Errorf("%s: choices on non-select control %s", o.ID, o.Control)
			}
			continue
		}
		values := map[string]bool{}
		for _, c := range o.Choices {
			if c.Value == "" || c.Label == "" {
				t.Errorf("%s: empty choice %+v", o.ID, c)
			}
			if values[c.Value] {
				t.Errorf("%s: duplicate choice value %q", o.ID, c.Value)
			}
			values[c.Value] = true
		}
		def, ok := o.DefaultValue.(string)
		if !ok || !values[def] {
			t.Errorf("%s: default %#v is not a string choice", o.ID, o.DefaultValue)
		}
	}
	class := coreAByID(t, CoreDocumentClassID)
	var got []string
	for _, c := range class.Choices {
		got = append(got, c.Value)
	}
	if want := []string{"book", "article", "report", "memoir"}; !slices.Equal(got, want) {
		t.Errorf("document class choices %v, want %v", got, want)
	}
}

// Every engine that disables an option has an English note explaining why.
func TestSolver_CoreOptionsA_EngineNotesForDisabledEngines(t *testing.T) {
	t.Parallel()
	for _, eng := range engines.DefaultRegistry().All() {
		for _, o := range CoreOptionsA() {
			if _, disabled := engineDisableReason(eng, o); !disabled {
				continue
			}
			if note := o.EngineNotes[eng.ID]; strings.TrimSpace(note) == "" {
				t.Errorf("%s disabled on %s without an EngineNotes entry", o.ID, eng.ID)
			}
		}
	}
	enc := coreAByID(t, CoreLegacyEncodingID)
	if !slices.Equal(enc.ExcludedEngines, []string{engines.EngineLuaLaTeX, engines.EngineXeLaTeX}) {
		t.Errorf("legacy encoding excluded engines %v", enc.ExcludedEngines)
	}
	if _, ok := enc.EmitByEngine[engines.EnginePDFLaTeX]; !ok {
		t.Errorf("legacy encoding must emit for pdflatex")
	}
	fs := coreAByID(t, CoreFontspecID)
	if !slices.Equal(fs.RequiredCapabilities, []string{string(engines.CapOpenTypeFonts)}) {
		t.Errorf("fontspec required capabilities %v", fs.RequiredCapabilities)
	}
	if mf := coreAByID(t, CoreMainFontID); mf.Control != ControlFontPicker || !slices.Equal(mf.Requires, []string{CoreFontspecID}) {
		t.Errorf("main font control %q requires %v", mf.Control, mf.Requires)
	}
	if cq := coreAByID(t, CoreCsquotesID); !slices.Equal(cq.Requires, []string{CoreBabelID}) {
		t.Errorf("csquotes requires %v", cq.Requires)
	}
	if g := coreAByID(t, CoreGeometryID); !g.Hidden || g.Control != ControlText || g.DefaultValue != "" {
		t.Errorf("geometry must be a hidden text option with empty default, got hidden=%v control=%s default=%#v",
			g.Hidden, g.Control, g.DefaultValue)
	}
}

func TestSolver_CoreOptionsA_ReturnsFreshValues(t *testing.T) {
	t.Parallel()
	a := CoreOptionsA()
	a[0].EmitByEngine[EmitFallbackEngine] = "changed"
	a[0].Choices[0].Value = "changed"
	b := CoreOptionsA()
	if b[0].EmitByEngine[EmitFallbackEngine] == "changed" || b[0].Choices[0].Value == "changed" {
		t.Fatal("CoreOptionsA shares memory between calls")
	}
}

// D-33: every template parses and renders for DefaultValue and for every
// choice, on every engine it applies to; a string without "{{" renders
// verbatim.
func TestSolver_CoreOptionsA_TemplatesRenderForDefaultAndEveryChoice(t *testing.T) {
	t.Parallel()
	for _, o := range CoreOptionsA() {
		for key, tmpl := range o.EmitByEngine {
			if _, err := template.New(o.ID).Option("missingkey=error").Parse(tmpl); err != nil {
				t.Errorf("%s[%s]: template does not parse: %v", o.ID, key, err)
			}
		}
		values := []any{o.DefaultValue}
		for _, c := range o.Choices {
			values = append(values, c.Value)
		}
		rendered := 0
		for _, eng := range engines.DefaultRegistry().All() {
			for _, v := range values {
				got, ok, err := coreARenderForTest(o, eng.ID, v)
				if err != nil {
					t.Errorf("%s on %s with %#v: %v", o.ID, eng.ID, v, err)
					continue
				}
				if !ok {
					continue
				}
				rendered++
				if strings.Contains(got, "{{") || strings.Contains(got, "<no value>") {
					t.Errorf("%s on %s with %#v left template syntax: %q", o.ID, eng.ID, v, got)
				}
				if s, isString := v.(string); isString && s != "" && !strings.Contains(got, s) {
					t.Errorf("%s on %s: %q does not contain value %q", o.ID, eng.ID, got, s)
				}
				tmpl := o.EmitByEngine[eng.ID]
				if tmpl == "" {
					tmpl = o.EmitByEngine[EmitFallbackEngine]
				}
				if !strings.Contains(tmpl, "{{") && got != tmpl {
					t.Errorf("%s on %s: verbatim template rendered as %q", o.ID, eng.ID, got)
				}
			}
		}
		if rendered == 0 {
			t.Errorf("%s renders on no engine", o.ID)
		}
	}
}

const (
	coreAGoldenPDFLaTeX = `\documentclass{book}
\usepackage[paperwidth=148mm,paperheight=210mm,top=20mm,bottom=25mm,inner=22mm,outer=18mm,twoside]{geometry}
\usepackage[utf8]{inputenc}
\usepackage[T1]{fontenc}
\usepackage[brazilian]{babel}
\usepackage{csquotes}
`
	coreAGoldenFontspec = `\documentclass{book}
\usepackage[paperwidth=148mm,paperheight=210mm,top=20mm,bottom=25mm,inner=22mm,outer=18mm,twoside]{geometry}
\usepackage{fontspec}
\usepackage[brazilian]{babel}
\usepackage{csquotes}
`
	coreAGoldenFontspecMainFont = `\documentclass{book}
\usepackage[paperwidth=148mm,paperheight=210mm,top=20mm,bottom=25mm,inner=22mm,outer=18mm,twoside]{geometry}
\usepackage{fontspec}
\setmainfont{TeX Gyre Pagella}
\usepackage[english]{babel}
\usepackage{csquotes}
`
	coreAGoldenPDFLaTeXUserValues = `\documentclass{memoir}
\usepackage[paperwidth=148mm,paperheight=210mm,top=20mm,bottom=25mm,inner=22mm,outer=18mm,twoside]{geometry}
\usepackage[utf8]{inputenc}
\usepackage[T1]{fontenc}
\usepackage[english]{babel}
\usepackage{csquotes}
`
)

func TestSolver_CoreOptionsA_GoldenEmissionPerEngine(t *testing.T) {
	t.Parallel()
	mainFont := map[string]any{CoreMainFontID: "TeX Gyre Pagella", CoreBabelID: "english"}
	cases := []struct {
		name, engine string
		user         map[string]any
		want         string
	}{
		{"pdflatex defaults", engines.EnginePDFLaTeX, nil, coreAGoldenPDFLaTeX},
		{"lualatex defaults", engines.EngineLuaLaTeX, nil, coreAGoldenFontspec},
		{"xelatex defaults", engines.EngineXeLaTeX, nil, coreAGoldenFontspec},
		{"lualatex main font", engines.EngineLuaLaTeX, mainFont, coreAGoldenFontspecMainFont},
		{"xelatex main font", engines.EngineXeLaTeX, mainFont, coreAGoldenFontspecMainFont},
		// fontspec and the main font are disabled on pdflatex whatever the user asks.
		{"pdflatex ignores fonts", engines.EnginePDFLaTeX,
			map[string]any{CoreMainFontID: "TeX Gyre Pagella", CoreFontspecID: true, CoreBabelID: "english", CoreDocumentClassID: "memoir"},
			coreAGoldenPDFLaTeXUserValues},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			user := coreAUserWithGeometry(t, tc.user, coreADefaultGeometry())
			got := coreARender(t, CoreOptionsA(), tc.engine, user)
			if got != tc.want {
				t.Fatalf("emission mismatch\n--- got ---\n%s--- want ---\n%s", got, tc.want)
			}
			hasFontspec := strings.Contains(got, `{fontspec}`)
			hasInputenc := strings.Contains(got, `{inputenc}`) || strings.Contains(got, `{fontenc}`)
			if tc.engine == engines.EnginePDFLaTeX && (hasFontspec || !hasInputenc) {
				t.Errorf("pdflatex must get inputenc/fontenc and no fontspec")
			}
			if tc.engine != engines.EnginePDFLaTeX && (!hasFontspec || hasInputenc) {
				t.Errorf("%s must get fontspec and no inputenc/fontenc", tc.engine)
			}
		})
	}
}

// core.geometry stays inactive until the exporter supplies its value.
func TestSolver_CoreOptionsA_GeometryInactiveWithoutValue(t *testing.T) {
	t.Parallel()
	got := coreARender(t, CoreOptionsA(), engines.EngineLuaLaTeX, nil)
	if strings.Contains(got, "geometry") {
		t.Fatalf("geometry emitted without a value:\n%s", got)
	}
	if !strings.HasPrefix(got, `\documentclass{book}`+"\n"+`\usepackage{fontspec}`) {
		t.Fatalf("unexpected emission:\n%s", got)
	}
}

// The emission depends only on the option set, not on its order.
func TestSolver_CoreOptionsA_ShuffledOrderGivesIdenticalEmission(t *testing.T) {
	t.Parallel()
	user := coreAUserWithGeometry(t, map[string]any{CoreMainFontID: "TeX Gyre Pagella"}, coreADefaultGeometry())
	want := coreARender(t, CoreOptionsA(), engines.EngineLuaLaTeX, user)
	r := rand.New(rand.NewPCG(35, 35))
	for range 20 {
		opts := CoreOptionsA()
		r.Shuffle(len(opts), func(i, j int) { opts[i], opts[j] = opts[j], opts[i] })
		if got := coreARender(t, opts, engines.EngineLuaLaTeX, user); got != want {
			t.Fatalf("shuffled emission differs\n%s\nvs\n%s", got, want)
		}
	}
}

func TestSolver_CoreAGeometryValue_FromPageGeometry(t *testing.T) {
	t.Parallel()
	geom := coreAByID(t, CoreGeometryID)
	cases := []struct {
		name string
		g    workspace.PageGeometry
		want string
	}{
		{
			name: "mirrored no bleed",
			g:    coreADefaultGeometry(),
			want: "paperwidth=148mm,paperheight=210mm,top=20mm,bottom=25mm,inner=22mm,outer=18mm,twoside",
		},
		{
			name: "mirrored with bleed",
			g: workspace.PageGeometry{TrimWidthMm: 152.4, TrimHeightMm: 228.6, BleedMm: 3.175,
				MarginTopMm: 20, MarginBottomMm: 25, MarginInnerMm: 22, MarginOuterMm: 18, MirrorMargins: true},
			want: "paperwidth=158.75mm,paperheight=234.95mm," +
				"layoutwidth=152.4mm,layoutheight=228.6mm,layouthoffset=3.175mm,layoutvoffset=3.175mm," +
				"top=20mm,bottom=25mm,inner=22mm,outer=18mm,twoside",
		},
		{
			name: "not mirrored",
			g: workspace.PageGeometry{TrimWidthMm: 210, TrimHeightMm: 297,
				MarginTopMm: 30, MarginBottomMm: 20, MarginInnerMm: 30, MarginOuterMm: 20},
			want: "paperwidth=210mm,paperheight=297mm,top=30mm,bottom=20mm,left=30mm,right=20mm,twoside=false",
		},
		{
			name: "fractions rounded to 0.001mm",
			g: workspace.PageGeometry{TrimWidthMm: 0.1 + 0.2 + 100, TrimHeightMm: 200, BleedMm: 0.0004,
				MarginTopMm: 10.12345, MarginBottomMm: 0, MarginInnerMm: 10, MarginOuterMm: 10},
			want: "paperwidth=100.301mm,paperheight=200.001mm," +
				"layoutwidth=100.3mm,layoutheight=200mm,layouthoffset=0mm,layoutvoffset=0mm," +
				"top=10.123mm,bottom=0mm,left=10mm,right=10mm,twoside=false",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := CoreAGeometryValue(tc.g)
			if err != nil || got != tc.want {
				t.Fatalf("CoreAGeometryValue = %q, %v; want %q", got, err, tc.want)
			}
			// The text normalisation of D-33 must leave the key list intact.
			if esc := texgen.EscapeTeX(got); esc != got {
				t.Fatalf("EscapeTeX changed the value: %q -> %q", got, esc)
			}
			for _, eng := range engines.DefaultRegistry().All() {
				tex, ok, err := coreARenderForTest(geom, eng.ID, got)
				if err != nil || !ok || tex != `\usepackage[`+tc.want+`]{geometry}` {
					t.Errorf("%s render = %q, %v, %v", eng.ID, tex, ok, err)
				}
			}
		})
	}
}

// coreAGeometryShape is the only shape a geometry value may have: plain
// decimal millimetre keys (no exponent, no sign) and a final side key.
var coreAGeometryShape = regexp.MustCompile(`^([a-z]+=[0-9]+(\.[0-9]+)?mm,)+twoside(=false)?$`)

// Random valid geometries never produce characters that break the key list
// and always survive EscapeTeX unchanged.
func TestSolver_CoreAGeometryValue_AlwaysSafe(t *testing.T) {
	t.Parallel()
	r := rand.New(rand.NewPCG(1, 35))
	for range 2000 {
		g := workspace.PageGeometry{
			TrimWidthMm:    1 + r.Float64()*999,
			TrimHeightMm:   1 + r.Float64()*999,
			BleedMm:        r.Float64() * 10,
			MirrorMargins:  r.IntN(2) == 0,
			MarginTopMm:    r.Float64() * 0.4,
			MarginBottomMm: r.Float64() * 0.4,
			MarginInnerMm:  r.Float64() * 0.4,
			MarginOuterMm:  r.Float64() * 0.4,
		}
		v, err := CoreAGeometryValue(g)
		if err != nil {
			t.Fatalf("%+v: %v", g, err)
		}
		if strings.ContainsAny(v, coreAGeometryForbidden) || !coreAGeometryShape.MatchString(v) {
			t.Fatalf("unsafe value %q", v)
		}
		if texgen.EscapeTeX(v) != v {
			t.Fatalf("EscapeTeX changed %q", v)
		}
	}
}

func TestSolver_CoreAGeometryValue_RejectsInvalid(t *testing.T) {
	t.Parallel()
	mod := func(f func(*workspace.PageGeometry)) workspace.PageGeometry {
		g := coreADefaultGeometry()
		f(&g)
		return g
	}
	cases := map[string]workspace.PageGeometry{
		"margins wider than trim": mod(func(g *workspace.PageGeometry) { g.MarginInnerMm = 200 }),
		"zero trim":               mod(func(g *workspace.PageGeometry) { g.TrimWidthMm = 0 }),
		"negative bleed":          mod(func(g *workspace.PageGeometry) { g.BleedMm = -1 }),
		"trim rounds to zero": {TrimWidthMm: 0.0004, TrimHeightMm: 100,
			MarginTopMm: 0, MarginBottomMm: 0, MarginInnerMm: 0, MarginOuterMm: 0},
		"paper above TeX maxdimen": mod(func(g *workspace.PageGeometry) { g.TrimHeightMm = 5000; g.BleedMm = 500 }),
		"trim above TeX maxdimen":  mod(func(g *workspace.PageGeometry) { g.TrimWidthMm = 1e300 }),
	}
	for name, g := range cases {
		if v, err := CoreAGeometryValue(g); !errors.Is(err, workspace.ErrInvalidPageGeometry) {
			t.Errorf("%s: got %q, %v; want ErrInvalidPageGeometry", name, v, err)
		}
	}
}

// Free-text font names cannot inject TeX (invariant I-03): a font-picker value holding a TeX
// special or control character is refused before the template runs; any other name reaches
// fontspec as is, since EscapeTeX would change it (D-33, amended by LW-199).
func TestSolver_CoreOptionsA_MainFontSafe(t *testing.T) {
	t.Parallel()
	mf := coreAByID(t, CoreMainFontID)
	for in, want := range map[string]string{
		"TeX Gyre Pagella":        `\setmainfont{TeX Gyre Pagella}`,
		"My_Font--Bold's (x).otf": `\setmainfont{My_Font--Bold's (x).otf}`,
		"{{.Value}}x":             "", // braces: refused
	} {
		got, ok, err := RenderOption(mf, engines.EngineLuaLaTeX, in)
		if want == "" {
			if !errors.Is(err, ErrInvalidOptionValue) {
				t.Errorf("main font %q = %q, %v; want ErrInvalidOptionValue", in, got, err)
			}
			continue
		}
		if err != nil || !ok || got != want {
			t.Errorf("main font %q = %q, %v, %v; want %q", in, got, ok, err, want)
		}
	}
	for _, in := range []string{
		`Evil\input{/etc/passwd}`, `Font}\usepackage{x`, "Font % comment", "A&B", "A#B", "A$B", "A^B", "A~B",
		"Line\nBreak", "A\x00B", "A\u202eB",
	} {
		if got, _, err := RenderOption(mf, engines.EngineLuaLaTeX, in); !errors.Is(err, ErrInvalidOptionValue) {
			t.Errorf("main font %q = %q, %v; want ErrInvalidOptionValue", in, got, err)
		}
	}
}

// Select values outside Choices never reach a template.
func TestSolver_CoreOptionsA_SelectRejectsNonChoice(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		id    string
		value any
	}{
		{CoreDocumentClassID, "beamer"},
		{CoreDocumentClassID, `book}\input{x`},
		{CoreDocumentClassID, 1},
		{CoreBabelID, "klingon"},
		{CoreBabelID, nil},
	} {
		if got, _, err := coreARenderForTest(coreAByID(t, tc.id), engines.EngineLuaLaTeX, tc.value); err == nil {
			t.Errorf("%s with %#v rendered %q, want error", tc.id, tc.value, got)
		}
	}
}
