package solver

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/benyallan/luz-writer/internal/compiler/engines"
	"github.com/benyallan/luz-writer/internal/domain/workspace"
)

// IDs of the core options declared by CoreOptionsA (specs/03 §3.1, bands
// 100-249).
const (
	CoreDocumentClassID  = "core.document_class"
	CoreGeometryID       = "core.geometry"
	CoreLegacyEncodingID = "core.legacy_encoding"
	CoreFontspecID       = "core.fontspec"
	CoreMainFontID       = "core.main_font"
	CoreBabelID          = "core.babel"
	CoreCsquotesID       = "core.csquotes"
)

const coreANamespace = "core"

// CoreOptionsA returns the core preamble options for document class, page
// geometry, encoding, fonts and language (specs/03 §2.2, §3.1 bands
// 100-249). Each call returns fresh values that the caller may modify.
//
// EmitByEngine values are Go text/template templates over {Value} (D-33);
// the renderer (LW-038) normalises Value by control before executing them.
//
// core.geometry is a hidden text option whose value is not edited by the
// user: the exporter (or LW-038) sets UserValues[CoreGeometryID] to
// CoreAGeometryValue(profile.PageGeometry). Its empty DefaultValue keeps it
// inactive until that value is supplied. Two-sided layout comes from the
// geometry keys (twoside / twoside=false), not from \documentclass options.
func CoreOptionsA() []PreambleOption {
	pdfOnlyNote := "Not needed on %s: it reads UTF-8 natively and loads fonts with fontspec. " +
		"inputenc/fontenc are only emitted for pdflatex."
	noFontspecNote := "Not available on pdflatex: it cannot load OpenType or system fonts (no fontspec). " +
		"The default Type 1 fonts are used; switch to lualatex or xelatex to choose a font."

	return []PreambleOption{
		{
			ID:           CoreDocumentClassID,
			Namespace:    coreANamespace,
			Category:     "document",
			Label:        "Document class",
			Description:  "LaTeX class of the document.",
			Control:      ControlSelect,
			DefaultValue: "book",
			Choices: []OptionChoice{
				{Value: "book", Label: "Book"},
				{Value: "article", Label: "Article"},
				{Value: "report", Label: "Report"},
				{Value: "memoir", Label: "Memoir"},
			},
			Weight: 100,
			EmitByEngine: map[string]string{
				EmitFallbackEngine: `\documentclass{ {{- .Value -}} }`,
			},
		},
		{
			ID:           CoreGeometryID,
			Namespace:    coreANamespace,
			Category:     "page",
			Label:        "Page geometry",
			Description:  "Paper size, trim, bleed and margins, taken from the export profile page geometry.",
			Control:      ControlText,
			DefaultValue: "",
			Hidden:       true,
			Weight:       150,
			EmitByEngine: map[string]string{
				EmitFallbackEngine: `\usepackage[{{.Value}}]{geometry}`,
			},
		},
		{
			ID:              CoreLegacyEncodingID,
			Namespace:       coreANamespace,
			Category:        "fonts",
			Label:           "Legacy input/font encoding",
			Description:     "UTF-8 input and T1 font encoding for pdflatex.",
			Control:         ControlToggle,
			DefaultValue:    true,
			ExcludedEngines: []string{engines.EngineLuaLaTeX, engines.EngineXeLaTeX},
			EngineNotes: map[string]string{
				engines.EngineLuaLaTeX: fmt.Sprintf(pdfOnlyNote, engines.EngineLuaLaTeX),
				engines.EngineXeLaTeX:  fmt.Sprintf(pdfOnlyNote, engines.EngineXeLaTeX),
			},
			Weight: 200,
			EmitByEngine: map[string]string{
				engines.EnginePDFLaTeX: `\usepackage[utf8]{inputenc}` + "\n" + `\usepackage[T1]{fontenc}`,
			},
		},
		{
			ID:                   CoreFontspecID,
			Namespace:            coreANamespace,
			Category:             "fonts",
			Label:                "OpenType fonts (fontspec)",
			Description:          "Loads fontspec so system and OpenType fonts can be used.",
			Control:              ControlToggle,
			DefaultValue:         true,
			RequiredCapabilities: []string{string(engines.CapOpenTypeFonts)},
			EngineNotes:          map[string]string{engines.EnginePDFLaTeX: noFontspecNote},
			Weight:               210,
			EmitByEngine: map[string]string{
				EmitFallbackEngine: `\usepackage{fontspec}`,
			},
		},
		{
			ID:                   CoreMainFontID,
			Namespace:            coreANamespace,
			Category:             "fonts",
			Label:                "Main font",
			Description:          "Font family of the body text. Empty keeps the engine default (Latin Modern).",
			Control:              ControlFontPicker,
			DefaultValue:         "",
			RequiredCapabilities: []string{string(engines.CapOpenTypeFonts)},
			EngineNotes:          map[string]string{engines.EnginePDFLaTeX: noFontspecNote},
			Weight:               220,
			Requires:             []string{CoreFontspecID},
			EmitByEngine: map[string]string{
				EmitFallbackEngine: `\setmainfont{ {{- .Value -}} }`,
			},
		},
		{
			ID:           CoreBabelID,
			Namespace:    coreANamespace,
			Category:     "language",
			Label:        "Document language",
			Description:  "Hyphenation, captions and typographic rules of the main language (babel).",
			Control:      ControlSelect,
			DefaultValue: "brazilian",
			Choices: []OptionChoice{
				{Value: "brazilian", Label: "Portuguese (Brazil)"},
				{Value: "portuguese", Label: "Portuguese (Portugal)"},
				{Value: "english", Label: "English"},
				{Value: "spanish", Label: "Spanish"},
				{Value: "french", Label: "French"},
				{Value: "ngerman", Label: "German"},
				{Value: "german", Label: "German (pre-1996 spelling)"},
				{Value: "italian", Label: "Italian"},
			},
			Weight: 230,
			EmitByEngine: map[string]string{
				EmitFallbackEngine: `\usepackage[{{.Value}}]{babel}`,
			},
		},
		{
			ID:           CoreCsquotesID,
			Namespace:    coreANamespace,
			Category:     "language",
			Label:        "Language-aware quotes",
			Description:  "Quotation marks that follow the document language (csquotes).",
			Control:      ControlToggle,
			DefaultValue: true,
			Weight:       240,
			Requires:     []string{CoreBabelID},
			EmitByEngine: map[string]string{
				EmitFallbackEngine: `\usepackage{csquotes}`,
			},
		},
	}
}

// coreAMaxTeXMm is the largest dimension TeX accepts (\maxdimen,
// 16383.99999pt), in millimetres, rounded down.
const coreAMaxTeXMm = 5758

// coreAGeometryForbidden are the characters that would break the geometry
// key=value list or escape the \usepackage[...] argument.
const coreAGeometryForbidden = `[]{}\%#$&^_~"`

// CoreAGeometryValue returns the value of core.geometry for page geometry g:
// the geometry package key list, in a fixed order. The exporter (or LW-038)
// puts it into UserValues[CoreGeometryID]; the text normalisation of D-33
// (EscapeTeX) leaves it unchanged.
//
//   - paperwidth/paperheight are the trim plus bleed on every side;
//   - with bleed, layoutwidth/layoutheight are the trim and
//     layouthoffset/layoutvoffset the bleed, so margins are measured from
//     the trim edges;
//   - top/bottom, then inner/outer when margins are mirrored, else
//     left/right;
//   - twoside when margins are mirrored, else twoside=false (geometry has
//     no oneside key).
//
// Millimetres are rounded to 0.001 mm. g must pass g.Validate(), every
// dimension must fit in a TeX dimension and the trim must stay positive
// after rounding; failures wrap workspace.ErrInvalidPageGeometry.
func CoreAGeometryValue(g workspace.PageGeometry) (string, error) {
	if err := g.Validate(); err != nil {
		return "", fmt.Errorf("solver: %s: %w", CoreGeometryID, err)
	}
	dims := []struct {
		key string
		mm  float64
	}{
		{"paperwidth", g.PaperWidthMm()},
		{"paperheight", g.PaperHeightMm()},
		{"layoutwidth", g.TrimWidthMm},
		{"layoutheight", g.TrimHeightMm},
		{"bleed", g.BleedMm},
		{"top", g.MarginTopMm},
		{"bottom", g.MarginBottomMm},
		{"inner", g.MarginInnerMm},
		{"outer", g.MarginOuterMm},
	}
	for _, d := range dims {
		if d.mm > coreAMaxTeXMm {
			return "", fmt.Errorf("solver: %s: %w: %s %gmm exceeds the TeX maximum of %dmm",
				CoreGeometryID, workspace.ErrInvalidPageGeometry, d.key, d.mm, coreAMaxTeXMm)
		}
	}
	if coreAMm(g.TrimWidthMm) == "0mm" || coreAMm(g.TrimHeightMm) == "0mm" {
		return "", fmt.Errorf("solver: %s: %w: trim rounds to 0mm", CoreGeometryID, workspace.ErrInvalidPageGeometry)
	}

	keys := []string{
		"paperwidth=" + coreAMm(g.PaperWidthMm()),
		"paperheight=" + coreAMm(g.PaperHeightMm()),
	}
	if g.BleedMm > 0 {
		keys = append(keys,
			"layoutwidth="+coreAMm(g.TrimWidthMm),
			"layoutheight="+coreAMm(g.TrimHeightMm),
			"layouthoffset="+coreAMm(g.BleedMm),
			"layoutvoffset="+coreAMm(g.BleedMm),
		)
	}
	keys = append(keys,
		"top="+coreAMm(g.MarginTopMm),
		"bottom="+coreAMm(g.MarginBottomMm),
	)
	if g.MirrorMargins {
		keys = append(keys, "inner="+coreAMm(g.MarginInnerMm), "outer="+coreAMm(g.MarginOuterMm), "twoside")
	} else {
		keys = append(keys, "left="+coreAMm(g.MarginInnerMm), "right="+coreAMm(g.MarginOuterMm), "twoside=false")
	}
	v := strings.Join(keys, ",")
	// Defensive: formatted numbers never contain these, but the value is
	// spliced into \usepackage[...] and must not break out of it.
	if strings.ContainsAny(v, coreAGeometryForbidden) {
		return "", fmt.Errorf("solver: %s: %w: unsafe key list %q", CoreGeometryID, workspace.ErrInvalidPageGeometry, v)
	}
	return v, nil
}

// coreAMm formats millimetres as a TeX dimension rounded to 0.001 mm, without
// exponent or trailing zeros (e.g. 148mm, 3.175mm).
func coreAMm(v float64) string {
	r := math.Round(v*1000) / 1000
	if r == 0 {
		r = 0 // drop negative zero
	}
	return strconv.FormatFloat(r, 'f', -1, 64) + "mm"
}
