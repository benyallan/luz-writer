package solver

import (
	"errors"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/benyallan/luz-writer/internal/compiler/engines"
	"github.com/benyallan/luz-writer/internal/domain/workspace"
)

// coreADefaultGeometry is the geometry of the default PDF profile (LW-009):
// 148x210 mm trim, no bleed, margins 20/25/22/18 mm, mirrored.
func coreADefaultGeometry() workspace.PageGeometry {
	return workspace.NewDefaultPDFProfile("P", "PDF", "pdf", "C").PageGeometry
}

// coreARender runs stages 1-4 over opts for engineID and user values and
// joins the emissions of the ordered active options with "\n", plus a
// trailing newline (the LW-038 render rule).
func coreARender(t *testing.T, opts []PreambleOption, engineID string, user map[string]any, g workspace.PageGeometry) string {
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
	for _, is := range resolveRequires(cat, st) {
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
		tex, err := EmitCoreOptionA(cat[id], engineID, st[id].Value, g)
		if err != nil {
			t.Fatalf("emit %s: %v", id, err)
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

const (
	coreAGoldenPDFLaTeX = `\documentclass[twoside]{book}
\usepackage[paperwidth=148mm,paperheight=210mm,top=20mm,bottom=25mm,inner=22mm,outer=18mm]{geometry}
\usepackage[utf8]{inputenc}
\usepackage[T1]{fontenc}
\usepackage[brazilian]{babel}
\usepackage{csquotes}
`
	coreAGoldenFontspec = `\documentclass[twoside]{book}
\usepackage[paperwidth=148mm,paperheight=210mm,top=20mm,bottom=25mm,inner=22mm,outer=18mm]{geometry}
\usepackage{fontspec}
\usepackage[brazilian]{babel}
\usepackage{csquotes}
`
	coreAGoldenFontspecMainFont = `\documentclass[twoside]{book}
\usepackage[paperwidth=148mm,paperheight=210mm,top=20mm,bottom=25mm,inner=22mm,outer=18mm]{geometry}
\usepackage{fontspec}
\setmainfont{TeX Gyre Pagella}
\usepackage[english]{babel}
\usepackage{csquotes}
`
	coreAGoldenPDFLaTeXUserValues = `\documentclass[twoside]{memoir}
\usepackage[paperwidth=148mm,paperheight=210mm,top=20mm,bottom=25mm,inner=22mm,outer=18mm]{geometry}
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
			got := coreARender(t, CoreOptionsA(), tc.engine, tc.user, coreADefaultGeometry())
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

// The emission depends only on the option set, not on its order.
func TestSolver_CoreOptionsA_ShuffledOrderGivesIdenticalEmission(t *testing.T) {
	t.Parallel()
	user := map[string]any{CoreMainFontID: "TeX Gyre Pagella"}
	want := coreARender(t, CoreOptionsA(), engines.EngineLuaLaTeX, user, coreADefaultGeometry())
	r := rand.New(rand.NewPCG(35, 35))
	for range 20 {
		opts := CoreOptionsA()
		r.Shuffle(len(opts), func(i, j int) { opts[i], opts[j] = opts[j], opts[i] })
		if got := coreARender(t, opts, engines.EngineLuaLaTeX, user, coreADefaultGeometry()); got != want {
			t.Fatalf("shuffled emission differs\n%s\nvs\n%s", got, want)
		}
	}
}

func TestSolver_CoreOptionsA_GeometryFromPageGeometry(t *testing.T) {
	t.Parallel()
	geom := coreAByID(t, CoreGeometryID)
	class := coreAByID(t, CoreDocumentClassID)
	cases := []struct {
		name      string
		g         workspace.PageGeometry
		wantGeom  string
		wantClass string
	}{
		{
			name:      "mirrored no bleed",
			g:         coreADefaultGeometry(),
			wantGeom:  `\usepackage[paperwidth=148mm,paperheight=210mm,top=20mm,bottom=25mm,inner=22mm,outer=18mm]{geometry}`,
			wantClass: `\documentclass[twoside]{book}`,
		},
		{
			name: "mirrored with bleed",
			g: workspace.PageGeometry{TrimWidthMm: 152.4, TrimHeightMm: 228.6, BleedMm: 3.175,
				MarginTopMm: 20, MarginBottomMm: 25, MarginInnerMm: 22, MarginOuterMm: 18, MirrorMargins: true},
			wantGeom: `\usepackage[paperwidth=158.75mm,paperheight=234.95mm,` +
				`layoutwidth=152.4mm,layoutheight=228.6mm,layouthoffset=3.175mm,layoutvoffset=3.175mm,` +
				`top=20mm,bottom=25mm,inner=22mm,outer=18mm]{geometry}`,
			wantClass: `\documentclass[twoside]{book}`,
		},
		{
			name: "not mirrored",
			g: workspace.PageGeometry{TrimWidthMm: 210, TrimHeightMm: 297,
				MarginTopMm: 30, MarginBottomMm: 20, MarginInnerMm: 30, MarginOuterMm: 20},
			wantGeom:  `\usepackage[paperwidth=210mm,paperheight=297mm,top=30mm,bottom=20mm,left=30mm,right=20mm]{geometry}`,
			wantClass: `\documentclass[oneside]{book}`,
		},
		{
			name: "fractions rounded to 0.001mm",
			g: workspace.PageGeometry{TrimWidthMm: 0.1 + 0.2 + 100, TrimHeightMm: 200, BleedMm: 0.0004,
				MarginTopMm: 10.12345, MarginBottomMm: 0, MarginInnerMm: 10, MarginOuterMm: 10},
			wantGeom: `\usepackage[paperwidth=100.301mm,paperheight=200.001mm,` +
				`layoutwidth=100.3mm,layoutheight=200mm,layouthoffset=0mm,layoutvoffset=0mm,` +
				`top=10.123mm,bottom=0mm,left=10mm,right=10mm]{geometry}`,
			wantClass: `\documentclass[oneside]{book}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, eng := range []string{engines.EngineLuaLaTeX, engines.EngineXeLaTeX, engines.EnginePDFLaTeX} {
				got, err := EmitCoreOptionA(geom, eng, true, tc.g)
				if err != nil || got != tc.wantGeom {
					t.Errorf("%s geometry = %q, %v; want %q", eng, got, err, tc.wantGeom)
				}
				got, err = EmitCoreOptionA(class, eng, "book", tc.g)
				if err != nil || got != tc.wantClass {
					t.Errorf("%s class = %q, %v; want %q", eng, got, err, tc.wantClass)
				}
			}
		})
	}
}

func TestSolver_CoreOptionsA_InvalidGeometryRejected(t *testing.T) {
	t.Parallel()
	bad := coreADefaultGeometry()
	bad.MarginInnerMm = 200
	for _, id := range []string{CoreGeometryID, CoreDocumentClassID} {
		o := coreAByID(t, id)
		_, err := EmitCoreOptionA(o, engines.EngineLuaLaTeX, o.DefaultValue, bad)
		if !errors.Is(err, workspace.ErrInvalidPageGeometry) {
			t.Errorf("%s: err = %v, want ErrInvalidPageGeometry", id, err)
		}
	}
}

// Free-text font names cannot inject TeX (invariant I-03).
func TestSolver_CoreOptionsA_MainFontEscaped(t *testing.T) {
	t.Parallel()
	mf := coreAByID(t, CoreMainFontID)
	cases := []struct{ in, want string }{
		{"TeX Gyre Pagella", `\setmainfont{TeX Gyre Pagella}`},
		{"  Linux Libertine O  ", `\setmainfont{Linux Libertine O}`},
		{`Evil\input{/etc/passwd}`, `\setmainfont{Evil\textbackslash{}input\{/etc/passwd\}}`},
		{`Font}\usepackage{x`, `\setmainfont{Font\}\textbackslash{}usepackage\{x}`},
		{"Font % comment", `\setmainfont{Font \% comment}`},
		{"A&B#C$D^E_F~G", `\setmainfont{A\&B\#C\$D\textasciicircum{}E\_F\textasciitilde{}G}`},
		{"Line\nBreak", `\setmainfont{Line Break}`},
	}
	for _, tc := range cases {
		got, err := EmitCoreOptionA(mf, engines.EngineLuaLaTeX, tc.in, coreADefaultGeometry())
		if err != nil || got != tc.want {
			t.Errorf("main font %q = %q, %v; want %q", tc.in, got, err, tc.want)
		}
	}
}

func TestSolver_CoreOptionsA_EmitRejectsBadInput(t *testing.T) {
	t.Parallel()
	g := coreADefaultGeometry()
	cases := []struct {
		name   string
		o      PreambleOption
		engine string
		value  any
	}{
		{"class not a choice", coreAByID(t, CoreDocumentClassID), engines.EngineLuaLaTeX, "beamer"},
		{"class injection", coreAByID(t, CoreDocumentClassID), engines.EngineLuaLaTeX, `book}\input{x`},
		{"class not a string", coreAByID(t, CoreDocumentClassID), engines.EngineLuaLaTeX, 1},
		{"babel not a choice", coreAByID(t, CoreBabelID), engines.EngineLuaLaTeX, "klingon"},
		{"babel nil", coreAByID(t, CoreBabelID), engines.EngineLuaLaTeX, nil},
		{"main font empty", coreAByID(t, CoreMainFontID), engines.EngineLuaLaTeX, "   "},
		{"main font not a string", coreAByID(t, CoreMainFontID), engines.EngineLuaLaTeX, true},
		{"legacy encoding on lualatex", coreAByID(t, CoreLegacyEncodingID), engines.EngineLuaLaTeX, true},
		{"unknown option", PreambleOption{ID: "core.other", EmitByEngine: map[string]string{"*": "x"}}, engines.EngineLuaLaTeX, true},
	}
	for _, tc := range cases {
		if got, err := EmitCoreOptionA(tc.o, tc.engine, tc.value, g); !errors.Is(err, ErrInvalidOption) {
			t.Errorf("%s: got %q, %v; want ErrInvalidOption", tc.name, got, err)
		}
	}
}
