package solver

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"text/template"
	"time"

	"github.com/benyallan/luz-writer/internal/compiler/engines"
	"github.com/benyallan/luz-writer/internal/compiler/texgen"
)

// coreBPartAIDs are the option IDs that CoreOptionsA declares (LW-035 card
// contract). LW-035 is not on main yet, so the collision check runs against
// this literal list; LW-038 tests the merged catalog.
var coreBPartAIDs = []string{
	"core.document_class",
	"core.geometry",
	"core.legacy_encoding",
	"core.fontspec",
	"core.main_font",
	"core.babel",
	"core.csquotes",
}

// coreBBand is a weight band of specs/03 §3.1, both ends inclusive.
type coreBBand struct{ lo, hi int }

var (
	coreBBandTypography = coreBBand{250, 399}
	coreBBandInfra      = coreBBand{400, 499}
	coreBBandDomain     = coreBBand{500, 699}
	coreBBandHeadings   = coreBBand{700, 899}
	coreBBandPostLoad   = coreBBand{900, 999}
)

// coreBWant is the expected band and visibility of every part-B option.
var coreBWant = map[string]struct {
	band   coreBBand
	hidden bool
}{
	CoreMicrotype:      {coreBBandTypography, false},
	CoreSetspace:       {coreBBandTypography, false},
	CoreParagraphStyle: {coreBBandTypography, false},
	CoreXcolor:         {coreBBandInfra, true},
	CoreGraphicx:       {coreBBandInfra, true},
	CoreBooktabs:       {coreBBandInfra, true},
	CoreTabularx:       {coreBBandInfra, true},
	CoreUlem:           {coreBBandInfra, true},
	CoreLuzMacros:      {coreBBandDomain, true},
	CoreEndnotes:       {coreBBandDomain, true},
	CoreMarginnotes:    {coreBBandDomain, true},
	CoreFancyhdr:       {coreBBandHeadings, false},
	CoreTitlesec:       {coreBBandHeadings, false},
	CoreTitlePage:      {coreBBandHeadings, false},
	CoreTocdepth:       {coreBBandHeadings, false},
	CoreHyperref:       {coreBBandPostLoad, true},
	CoreBookmark:       {coreBBandPostLoad, false},
}

// coreBDimension matches a TeX dimension such as "12pt", "-1.5mm" or ".5em".
var coreBDimension = regexp.MustCompile(`^-?(\d+(\.\d*)?|\.\d+)(pt|mm|cm|in|bp|pc|dd|cc|sp|em|ex)$`)

// coreBNormalizeForTest applies the D-33 normalisation of a value by control:
// toggle→bool, select→a choice value, text/font-picker→EscapeTeX'd string,
// number→finite float64, dimension→validated TeX dimension string.
func coreBNormalizeForTest(o PreambleOption, value any) (any, error) {
	switch o.Control {
	case ControlToggle:
		b, ok := value.(bool)
		if !ok {
			return nil, fmt.Errorf("%s: toggle value %#v is not a bool", o.ID, value)
		}
		return b, nil
	case ControlSelect:
		s, ok := value.(string)
		if !ok || !slices.ContainsFunc(o.Choices, func(c OptionChoice) bool { return c.Value == s }) {
			return nil, fmt.Errorf("%s: %#v is not a choice", o.ID, value)
		}
		return s, nil
	case ControlText, ControlFontPicker:
		s, ok := value.(string)
		if !ok {
			return nil, fmt.Errorf("%s: %#v is not a string", o.ID, value)
		}
		if o.Control == ControlFontPicker {
			return s, nil // a font name reaches fontspec as is (D-33, LW-199)
		}
		return texgen.EscapeTeX(s), nil
	case ControlNumber:
		var f float64
		switch n := value.(type) {
		case int:
			f = float64(n)
		case float64:
			f = n
		default:
			return nil, fmt.Errorf("%s: %#v is not a number", o.ID, value)
		}
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return nil, fmt.Errorf("%s: %v is not finite", o.ID, f)
		}
		return f, nil
	case ControlDimension:
		s, ok := value.(string)
		if !ok || !coreBDimension.MatchString(s) {
			return nil, fmt.Errorf("%s: %#v is not a TeX dimension", o.ID, value)
		}
		return s, nil
	}
	return nil, fmt.Errorf("%s: unknown control %q", o.ID, o.Control)
}

// coreBRenderForTest renders the TeX of o for engine with value as D-33
// specifies for the LW-038 renderer: EmitByEngine[engine], else the "*"
// fallback; a string without "{{" verbatim; otherwise a text/template with
// missingkey=error, no FuncMap, executed with {Value: <normalised value>}.
func coreBRenderForTest(o PreambleOption, engine string, value any) (string, error) {
	src, ok := o.EmitByEngine[engine]
	if !ok {
		src, ok = o.EmitByEngine[EmitFallbackEngine]
	}
	if !ok {
		return "", fmt.Errorf("%s: no emission for %s", o.ID, engine)
	}
	if !strings.Contains(src, "{{") {
		return src, nil
	}
	v, err := coreBNormalizeForTest(o, value)
	if err != nil {
		return "", err
	}
	value = v
	tpl, err := template.New(o.ID).Option("missingkey=error").Parse(src)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	if err := tpl.Execute(&b, struct{ Value any }{value}); err != nil {
		return "", err
	}
	return b.String(), nil
}

// coreBPreamble renders every part-B option that is available on engine, in
// stage 4 order, with values[id] or else the option's DefaultValue. Options
// not in only (when only is non-nil) are left out.
func coreBPreamble(t *testing.T, engine string, values map[string]any, only []string) string {
	t.Helper()
	eng, err := engines.DefaultRegistry().Get(engine)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]PreambleOption{}
	var active []PreambleOption
	for _, o := range CoreOptionsB() {
		if only != nil && !slices.Contains(only, o.ID) {
			continue
		}
		if _, disabled := engineDisableReason(eng, o); disabled {
			continue
		}
		byID[o.ID] = o
		active = append(active, o)
	}
	order, err := topoOrder(active)
	if err != nil {
		t.Fatal(err)
	}
	parts := make([]string, 0, len(order))
	for _, id := range order {
		v, ok := values[id]
		if !ok {
			v = byID[id].DefaultValue
		}
		tex, err := coreBRenderForTest(byID[id], engine, v)
		if err != nil {
			t.Fatalf("render %s: %v", id, err)
		}
		parts = append(parts, tex)
	}
	return strings.Join(parts, "\n") + "\n"
}

func TestCoreOptionsB_ValidAndInBand(t *testing.T) {
	t.Parallel()
	opts := CoreOptionsB()
	if len(opts) != len(coreBWant) {
		t.Fatalf("CoreOptionsB has %d options, want %d", len(opts), len(coreBWant))
	}
	for _, o := range opts {
		if err := ValidateOption(o); err != nil {
			t.Errorf("ValidateOption(%s): %v", o.ID, err)
		}
		want, ok := coreBWant[o.ID]
		if !ok {
			t.Errorf("unexpected option %s", o.ID)
			continue
		}
		if o.Weight < want.band.lo || o.Weight > want.band.hi {
			t.Errorf("%s weight %d outside band %d..%d", o.ID, o.Weight, want.band.lo, want.band.hi)
		}
		if o.Hidden != want.hidden {
			t.Errorf("%s Hidden=%v, want %v", o.ID, o.Hidden, want.hidden)
		}
		if o.Namespace != "core" {
			t.Errorf("%s namespace %q, want core", o.ID, o.Namespace)
		}
		if o.Label == "" || o.Category == "" {
			t.Errorf("%s needs a label and a category", o.ID)
		}
		if o.Control == ControlSelect && !slices.ContainsFunc(o.Choices, func(c OptionChoice) bool { return c.Value == o.DefaultValue }) {
			t.Errorf("%s default %v is not a choice", o.ID, o.DefaultValue)
		}
	}
}

func TestCoreOptionsB_UniqueIDsAndRegister(t *testing.T) {
	t.Parallel()
	seen := map[string]bool{}
	for _, o := range CoreOptionsB() {
		if seen[o.ID] {
			t.Errorf("duplicate ID %s", o.ID)
		}
		seen[o.ID] = true
	}
	if err := NewCatalog().Register(CoreOptionsB()...); err != nil {
		t.Fatalf("Register(CoreOptionsB): %v", err)
	}
}

func TestCoreOptionsB_NoCollisionWithPartA(t *testing.T) {
	t.Parallel()
	for _, o := range CoreOptionsB() {
		if slices.Contains(coreBPartAIDs, o.ID) {
			t.Errorf("%s collides with a CoreOptionsA ID", o.ID)
		}
	}
	// A catalog holding both parts registers without ErrDuplicateOption.
	cat := NewCatalog()
	for _, id := range coreBPartAIDs {
		stub := PreambleOption{
			ID: id, Namespace: "core", Category: "stub", Label: id, Control: ControlToggle,
			DefaultValue: false, Weight: 100, EmitByEngine: map[string]string{EmitFallbackEngine: "%"},
		}
		if err := cat.Register(stub); err != nil {
			t.Fatal(err)
		}
	}
	if err := cat.Register(CoreOptionsB()...); err != nil {
		t.Fatalf("Register part B after part A: %v", err)
	}
}

func TestCoreOptionsB_PostLoadAndInfra(t *testing.T) {
	t.Parallel()
	byID := map[string]PreambleOption{}
	for _, o := range CoreOptionsB() {
		byID[o.ID] = o
	}
	h := byID[CoreHyperref]
	if h.Weight != 910 || !h.Hidden {
		t.Errorf("hyperref weight=%d hidden=%v, want 910 true", h.Weight, h.Hidden)
	}
	b := byID[CoreBookmark]
	if b.Weight != 920 || !slices.Equal(b.Requires, []string{CoreHyperref}) {
		t.Errorf("bookmark weight=%d requires=%v, want 920 [%s]", b.Weight, b.Requires, CoreHyperref)
	}
	literal := map[string]string{
		CoreXcolor:      `\usepackage[HTML]{xcolor}`,
		CoreGraphicx:    `\usepackage{graphicx}`,
		CoreBooktabs:    `\usepackage{booktabs}`,
		CoreTabularx:    `\usepackage{tabularx}`,
		CoreUlem:        `\usepackage[normalem]{ulem}`,
		CoreHyperref:    `\usepackage[hidelinks]{hyperref}`,
		CoreBookmark:    `\usepackage{bookmark}`,
		CoreEndnotes:    `\usepackage{endnotes}`,
		CoreMarginnotes: `\usepackage{marginnote}`,
	}
	for id, want := range literal {
		o := byID[id]
		if got := o.EmitByEngine[EmitFallbackEngine]; got != want || len(o.EmitByEngine) != 1 {
			t.Errorf("%s emits %v, want only * = %q", id, o.EmitByEngine, want)
		}
		// Hidden infrastructure stays off until the detector or Requires
		// turns it on.
		if o.Hidden && o.DefaultValue != false {
			t.Errorf("%s hidden with default %v, want false", id, o.DefaultValue)
		}
	}
	if l := byID[CoreLuzMacros]; l.DefaultValue != true || !l.Hidden {
		t.Errorf("luz_macros default=%v hidden=%v, want true true", l.DefaultValue, l.Hidden)
	}
}

func TestCoreOptionsB_MicrotypeGolden(t *testing.T) {
	t.Parallel()
	var mt PreambleOption
	for _, o := range CoreOptionsB() {
		if o.ID == CoreMicrotype {
			mt = o
		}
	}
	for engine, want := range map[string]string{
		engines.EngineLuaLaTeX: `\usepackage[protrusion=true,expansion=true]{microtype}`,
		engines.EnginePDFLaTeX: `\usepackage[protrusion=true,expansion=true]{microtype}`,
		engines.EngineXeLaTeX:  `\usepackage[protrusion=true,expansion=false]{microtype}`,
		"unknown-engine":       `\usepackage[protrusion=true,expansion=false]{microtype}`,
	} {
		got, err := coreBRenderForTest(mt, engine, true)
		if err != nil || got != want {
			t.Errorf("microtype on %s = %q, %v; want %q", engine, got, err, want)
		}
	}
	if mt.EngineNotes[engines.EngineXeLaTeX] == "" {
		t.Error("microtype needs an xelatex engine note about expansion=false")
	}
	// Every built-in engine has margin_protrusion, so microtype is never
	// disabled by stage 1.
	for _, eng := range engines.DefaultRegistry().All() {
		if reason, off := engineDisableReason(eng, mt); off {
			t.Errorf("microtype disabled on %s: %s", eng.ID, reason)
		}
	}
}

// coreBGoldenPreamble is the expected all-options-on preamble for each
// engine; the token LUZMACROS stands for the luz_macros block (checked by
// TestCoreOptionsB_LuzMacrosDefinesTexgenNames).
var coreBGoldenPreamble = map[string]string{
	engines.EngineLuaLaTeX: `\usepackage[protrusion=true,expansion=true]{microtype}
\usepackage{setspace}
\ifdefined\SingleSpacing\SingleSpacing\else\singlespacing\fi
\usepackage{indentfirst}
\usepackage[HTML]{xcolor}
\usepackage{graphicx}
\usepackage{booktabs}
\usepackage{tabularx}
\usepackage[normalem]{ulem}
LUZMACROS
\usepackage{endnotes}
\usepackage{marginnote}
\usepackage{fancyhdr}
\pagestyle{fancy}
\usepackage{titlesec}
\newcommand{\luzmaketitle}{\maketitle}
\setcounter{tocdepth}{2}
\usepackage[hidelinks]{hyperref}
\usepackage{bookmark}
`,
	engines.EngineXeLaTeX: `\usepackage[protrusion=true,expansion=false]{microtype}
\usepackage{setspace}
\ifdefined\SingleSpacing\SingleSpacing\else\singlespacing\fi
\usepackage{indentfirst}
\usepackage[HTML]{xcolor}
\usepackage{graphicx}
\usepackage{booktabs}
\usepackage{tabularx}
\usepackage[normalem]{ulem}
LUZMACROS
\usepackage{endnotes}
\usepackage{marginnote}
\usepackage{fancyhdr}
\pagestyle{fancy}
\usepackage{titlesec}
\newcommand{\luzmaketitle}{\maketitle}
\setcounter{tocdepth}{2}
\usepackage[hidelinks]{hyperref}
\usepackage{bookmark}
`,
	engines.EnginePDFLaTeX: `\usepackage[protrusion=true,expansion=true]{microtype}
\usepackage{setspace}
\ifdefined\SingleSpacing\SingleSpacing\else\singlespacing\fi
\usepackage{indentfirst}
\usepackage[HTML]{xcolor}
\usepackage{graphicx}
\usepackage{booktabs}
\usepackage{tabularx}
\usepackage[normalem]{ulem}
LUZMACROS
\usepackage{endnotes}
\usepackage{marginnote}
\usepackage{fancyhdr}
\pagestyle{fancy}
\usepackage{titlesec}
\newcommand{\luzmaketitle}{\maketitle}
\setcounter{tocdepth}{2}
\usepackage[hidelinks]{hyperref}
\usepackage{bookmark}
`,
}

func TestCoreOptionsB_PerEngineGolden(t *testing.T) {
	t.Parallel()
	for _, eng := range engines.DefaultRegistry().All() {
		want, ok := coreBGoldenPreamble[eng.ID]
		if !ok {
			t.Fatalf("no golden for engine %s", eng.ID)
		}
		want = strings.Replace(want, "LUZMACROS", coreBLuzMacros, 1)
		if got := coreBPreamble(t, eng.ID, nil, nil); got != want {
			t.Errorf("%s preamble:\n--- got\n%s\n--- want\n%s", eng.ID, got, want)
		}
	}
}

func TestCoreOptionsB_StageOrderIsWeightOrder(t *testing.T) {
	t.Parallel()
	opts := CoreOptionsB()
	order, err := topoOrder(opts)
	if err != nil {
		t.Fatal(err)
	}
	byWeight := slices.Clone(opts)
	slices.SortFunc(byWeight, func(a, b PreambleOption) int {
		return cmp.Or(cmp.Compare(a.Weight, b.Weight), cmp.Compare(a.ID, b.ID))
	})
	want := make([]string, len(byWeight))
	for i, o := range byWeight {
		want[i] = o.ID
	}
	if !slices.Equal(order, want) {
		t.Errorf("topo order %v, want weight order %v", order, want)
	}
}

func TestCoreOptionsB_BookmarkAutoActivatesHyperref(t *testing.T) {
	t.Parallel()
	opts := CoreOptionsB()
	cat := map[string]PreambleOption{}
	for _, o := range opts {
		cat[o.ID] = o
	}
	eng, _ := engines.DefaultRegistry().Get(engines.EngineLuaLaTeX)
	st := filterByEngine(eng, opts, map[string]any{CoreBookmark: true})
	if st[CoreHyperref].Active {
		t.Fatal("hyperref active before stage 2")
	}
	if issues := resolveRequires(engines.EngineXeLaTeX, cat, st); len(issues) != 0 {
		t.Fatalf("issues: %v", issues)
	}
	if h := st[CoreHyperref]; !h.Active || h.AutoActivatedBy != CoreBookmark {
		t.Errorf("hyperref state %+v, want active, autoActivatedBy %s", *h, CoreBookmark)
	}
	// Default values: only the visible defaults and luz_macros are on.
	st = filterByEngine(eng, opts, nil)
	var on []string
	for _, o := range opts {
		if st[o.ID].Active {
			on = append(on, o.ID)
		}
	}
	slices.Sort(on)
	want := []string{CoreLuzMacros, CoreMicrotype, CoreParagraphStyle, CoreSetspace, CoreTitlePage, CoreTocdepth}
	if !slices.Equal(on, want) {
		t.Errorf("active by default %v, want %v", on, want)
	}
}

func TestCoreOptionsB_ValueTemplates(t *testing.T) {
	t.Parallel()
	byID := map[string]PreambleOption{}
	for _, o := range CoreOptionsB() {
		byID[o.ID] = o
	}
	cases := []struct {
		id    string
		value any
		want  string
	}{
		{CoreSetspace, "single", "\\usepackage{setspace}\n\\ifdefined\\SingleSpacing\\SingleSpacing\\else\\singlespacing\\fi"},
		{CoreSetspace, "onehalf", "\\usepackage{setspace}\n\\ifdefined\\OnehalfSpacing\\OnehalfSpacing\\else\\onehalfspacing\\fi"},
		{CoreSetspace, "double", "\\usepackage{setspace}\n\\ifdefined\\DoubleSpacing\\DoubleSpacing\\else\\doublespacing\\fi"},
		{CoreParagraphStyle, "indent", `\usepackage{indentfirst}`},
		{CoreParagraphStyle, "parskip", `\usepackage{parskip}`},
		{CoreTocdepth, "-1", `\setcounter{tocdepth}{-1}`},
		{CoreTocdepth, "0", `\setcounter{tocdepth}{0}`},
		{CoreTocdepth, "2", `\setcounter{tocdepth}{2}`},
		{CoreTocdepth, "5", `\setcounter{tocdepth}{5}`},
	}
	for _, c := range cases {
		got, err := coreBRenderForTest(byID[c.id], engines.EngineLuaLaTeX, c.value)
		if err != nil || got != c.want {
			t.Errorf("%s(%v) = %q, %v; want %q", c.id, c.value, got, err, c.want)
		}
	}
	// Every select choice renders, and each one differently.
	for _, o := range CoreOptionsB() {
		if o.Control != ControlSelect {
			continue
		}
		seen := map[string]string{}
		for _, ch := range o.Choices {
			got, err := coreBRenderForTest(o, engines.EngineLuaLaTeX, ch.Value)
			if err != nil {
				t.Errorf("%s choice %s: %v", o.ID, ch.Value, err)
			}
			if prev, dup := seen[got]; dup {
				t.Errorf("%s choices %s and %s render the same TeX", o.ID, prev, ch.Value)
			}
			seen[got] = ch.Value
		}
	}
	// Options without a value have no template action and render verbatim.
	for _, o := range CoreOptionsB() {
		if o.ID == CoreSetspace || o.ID == CoreParagraphStyle || o.ID == CoreTocdepth {
			continue
		}
		for engine, src := range o.EmitByEngine {
			if strings.Contains(src, "{{") {
				t.Errorf("%s/%s has a template action but no value", o.ID, engine)
			}
		}
	}
}

// Profiles saved while tocdepth was a number field hold JSON numbers: whole levels keep working,
// anything else is refused instead of reaching \setcounter (LW-149).
func TestCoreOptionsB_TocdepthAcceptsStoredNumbers(t *testing.T) {
	t.Parallel()
	for _, o := range CoreOptionsB() {
		if o.ID != CoreTocdepth {
			continue
		}
		for _, c := range []struct {
			in   any
			want any // nil: refused
		}{
			{float64(3), "3"}, {float64(-1), "-1"}, {json.Number("0"), "0"}, {"5", "5"},
			{2.5, nil}, {float64(99), nil}, {float64(-2), nil}, {"2.0", nil}, {true, nil},
		} {
			got, err := NormalizeValue(o, c.in)
			if got != c.want || (err == nil) != (c.want != nil) {
				t.Errorf("NormalizeValue(tocdepth, %#v) = %#v, %v; want %#v", c.in, got, err, c.want)
			}
		}
		return
	}
	t.Fatal("core.tocdepth not found")
}

func TestCoreOptionsB_LuzMacrosDefinesTexgenNames(t *testing.T) {
	t.Parallel()
	// Every name texgen emits in a body (LW-024, LW-025, LW-026, LW-027).
	for _, def := range []string{
		`\providecommand{\luzspan}[2]`,
		`\newenvironment{luzepigraph}`,
		`\newenvironment{luzverse}`,
		`\newenvironment{luzblock}[1]`,
		`\newcommand{\luzscenebreak}[1]`,
		`\csname luz@sb@asterism\endcsname`,
		`\csname luz@sb@blank\endcsname`,
		`\csname luz@sb@line\endcsname`,
		`\ifdefined\endnote\else\def\endnote#1{\footnote{#1}}\fi`,
		`\providecommand{\theendnotes}`,
		`\providecommand{\marginnote}[1]`,
		`\providecommand{\phantomsection}`,
		`\providecommand{\texorpdfstring}[2]`,
	} {
		if !strings.Contains(coreBLuzMacros, def) {
			t.Errorf("luz_macros lacks %s", def)
		}
	}
	// Package-owned names are only provided at \begin{document}, so the
	// packages loaded after luz_macros (510, 520, 910) can still define them.
	head, deferred, ok := strings.Cut(coreBLuzMacros, `\AtBeginDocument{`)
	if !ok {
		t.Fatal("luz_macros has no \\AtBeginDocument block")
	}
	for _, name := range []string{`\endnote`, `\marginnote`, `\phantomsection`, `\texorpdfstring`} {
		if strings.Contains(head, name) || !strings.Contains(deferred, name) {
			t.Errorf("%s must be provided only inside \\AtBeginDocument", name)
		}
	}
	if strings.Contains(coreBLuzMacros, `\makeatletter`) || strings.Contains(coreBLuzMacros, "{{") {
		t.Error("luz_macros must need no \\makeatletter and have no template action")
	}
}

func TestCoreOptionsB_ReturnsFreshValues(t *testing.T) {
	t.Parallel()
	a := CoreOptionsB()
	a[0].EmitByEngine[engines.EngineLuaLaTeX] = "changed"
	a[len(a)-1].Requires[0] = "changed"
	b := CoreOptionsB()
	if b[0].EmitByEngine[engines.EngineLuaLaTeX] == "changed" || b[len(b)-1].Requires[0] == "changed" {
		t.Error("CoreOptionsB shares maps or slices between calls")
	}
}

// coreBSmokeBody uses every Luz macro and environment, every infra package
// and a long paragraph that microtype acts on.
const coreBSmokeBody = `\begin{document}
\tableofcontents
\chapter{One}
\phantomsection\label{one}\addcontentsline{toc}{section}{Extra entry}
\section{\texorpdfstring{A\\{}B}{A B}}
\begin{luzepigraph}An epigraph.\end{luzepigraph}
\begin{luzverse}First line\\
Second line\end{luzverse}
\begin{luzblock}{com.example.note}A plugin block.\end{luzblock}
Text \luzspan{com.example.role}{in a span}, \uline{under}, \sout{struck},
\textcolor[HTML]{AA3300}{coloured}, \href{https://example.com}{a link},
\hyperref[one]{a ref}, \nameref{one}, \pageref{one}, \ref{one}.
\luzscenebreak{asterism}
\luzscenebreak{blank}
\luzscenebreak{line}
\luzscenebreak{unknown}
An endnote\endnote{End.}, a margin note\marginnote{Margin.}, a footnote\footnote{Foot.}.
\begin{tabularx}{\linewidth}{XX}\toprule a & b\\\midrule c & d\\\bottomrule\end{tabularx}
\includegraphics[width=0.2\linewidth]{example-image}
` + coreBSmokeParagraph + `
\theendnotes
\end{document}
`

const coreBSmokeParagraph = `Typography is the craft of arranging type so that written language is
legible, readable and appealing when displayed. Margin protrusion lets
punctuation such as hyphens, commas, full stops and quotation marks hang
slightly into the margin, so that the edge of a justified block looks
straight to the eye; font expansion stretches or shrinks glyphs by a tiny
amount, so that the paragraph builder finds better line breaks and fewer
rivers of white space run through the text, which matters in narrow columns.`

// coreBMinimalBody uses only names that luz_macros must provide alone.
const coreBMinimalBody = `\begin{document}
\chapter{One}
\phantomsection\label{one}
\section{\texorpdfstring{A}{A}}
\begin{luzepigraph}E.\end{luzepigraph}
\begin{luzverse}V\end{luzverse}
\begin{luzblock}{r}B\end{luzblock}
\luzspan{r}{S} \luzscenebreak{asterism}\luzscenebreak{blank}\luzscenebreak{line}
N\endnote{e} M\marginnote{m}
\theendnotes
\end{document}
`

// TestCoreOptionsB_TeXSmoke compiles part-B preambles with every installed
// engine. It runs only with LUZ_TEX_SMOKE=1, since it needs TeX Live, and
// skips an engine whose binary is not on PATH.
func TestCoreOptionsB_TeXSmoke(t *testing.T) {
	if os.Getenv("LUZ_TEX_SMOKE") != "1" {
		t.Skip("set LUZ_TEX_SMOKE=1 to compile with installed TeX engines")
	}
	variants := []struct {
		name   string
		values map[string]any
		only   []string
		body   string
	}{
		{"all-defaults", nil, nil, coreBSmokeBody},
		{"all-alternate-choices", map[string]any{CoreSetspace: "onehalf", CoreParagraphStyle: "parskip", CoreTocdepth: "1"}, nil, coreBSmokeBody},
		{"double-spacing", map[string]any{CoreSetspace: "double"}, nil, coreBSmokeBody},
		{"luz-macros-only", nil, []string{CoreLuzMacros}, coreBMinimalBody},
	}
	for _, eng := range engines.DefaultRegistry().All() {
		bin, err := exec.LookPath(eng.Binary)
		if err != nil {
			t.Logf("%s: binary %q not found, skipped", eng.ID, eng.Binary)
			continue
		}
		for _, v := range variants {
			t.Run(eng.ID+"/"+v.name, func(t *testing.T) {
				dir := t.TempDir()
				doc := "\\documentclass{book}\n" + coreBPreamble(t, eng.ID, v.values, v.only) + v.body
				if err := os.WriteFile(filepath.Join(dir, "main.tex"), []byte(doc), 0o600); err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
				defer cancel()
				cmd := exec.CommandContext(ctx, bin, "-interaction=nonstopmode", "-halt-on-error", "-no-shell-escape", "main.tex")
				cmd.Dir = dir
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("%s failed: %v\n%s", eng.Binary, err, out)
				}
				t.Logf("%s %s: exit 0", eng.Binary, v.name)
			})
		}
	}
}

// TestCoreOptionsB_TemplatesRenderPerEngine checks the D-33 rule: every
// template parses and renders for DefaultValue and for every choice, on every
// built-in engine and on an engine that only has the "*" fallback.
func TestCoreOptionsB_TemplatesRenderPerEngine(t *testing.T) {
	t.Parallel()
	targets := []string{"unknown-engine"}
	for _, eng := range engines.DefaultRegistry().All() {
		targets = append(targets, eng.ID)
	}
	for _, o := range CoreOptionsB() {
		values := []any{o.DefaultValue}
		for _, ch := range o.Choices {
			values = append(values, ch.Value)
		}
		for _, engine := range targets {
			for _, v := range values {
				got, err := coreBRenderForTest(o, engine, v)
				if err != nil {
					t.Errorf("%s on %s with %#v: %v", o.ID, engine, v, err)
					continue
				}
				if got == "" || strings.Contains(got, "{{") || strings.Contains(got, "<no value>") {
					t.Errorf("%s on %s with %#v rendered %q", o.ID, engine, v, got)
				}
			}
		}
	}
}

func TestCoreOptionsB_RenderRejectsValuesOutsideTheControl(t *testing.T) {
	t.Parallel()
	byID := map[string]PreambleOption{}
	for _, o := range CoreOptionsB() {
		byID[o.ID] = o
	}
	for _, c := range []struct {
		id    string
		value any
	}{
		{CoreSetspace, "triple"},
		{CoreSetspace, 1},
		{CoreParagraphStyle, nil},
		{CoreTocdepth, "2.5"},
		{CoreTocdepth, "6"},
		{CoreTocdepth, "-2"},
	} {
		if got, err := coreBRenderForTest(byID[c.id], engines.EngineLuaLaTeX, c.value); err == nil {
			t.Errorf("%s(%#v) = %q, want an error", c.id, c.value, got)
		}
	}
	// The helper's text and dimension normalisation, used by part A and
	// plugin options rendered through the same rule.
	text := PreambleOption{ID: "core.x", Control: ControlText}
	if v, err := coreBNormalizeForTest(text, `50% & $`); err != nil || v != `50\% \& \$` {
		t.Errorf("text normalisation = %#v, %v", v, err)
	}
	dim := PreambleOption{ID: "core.x", Control: ControlDimension}
	for s, ok := range map[string]bool{"12pt": true, "-1.5mm": true, ".5em": true, "12": false, "1pt}": false, `\relax`: false} {
		if _, err := coreBNormalizeForTest(dim, s); (err == nil) != ok {
			t.Errorf("dimension %q accepted=%v, want %v", s, err == nil, ok)
		}
	}
}
