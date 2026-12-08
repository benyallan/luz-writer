package solver

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/benyallan/luz-writer/internal/compiler/engines"
	"github.com/benyallan/luz-writer/internal/compiler/texgen"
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

// Placeholders used in the EmitByEngine templates of CoreOptionsA. They are
// replaced by EmitCoreOptionA; a template without placeholders is emitted as
// is.
const (
	// CoreAPlaceholderValue is the option value: a select choice (validated
	// against Choices) or free text (passed through texgen.EscapeTeX).
	CoreAPlaceholderValue = "{{value}}"
	// CoreAPlaceholderOptions is the \documentclass option list, derived from
	// the page geometry (twoside when margins are mirrored, else oneside).
	CoreAPlaceholderOptions = "{{options}}"
	// CoreAPlaceholderGeometry is the geometry package key list, derived from
	// the page geometry (paper size, layout for bleed, margins).
	CoreAPlaceholderGeometry = "{{geometry}}"
)

const coreANamespace = "core"

// CoreOptionsA returns the core preamble options for document class, page
// geometry, encoding, fonts and language (specs/03 §2.2, §3.1 bands
// 100-249). Each call returns fresh values that the caller may modify.
//
// EmitByEngine entries are templates: they may hold the CoreAPlaceholder*
// placeholders, which EmitCoreOptionA expands for a given value and page
// geometry.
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
			Description:  "LaTeX class of the document. Two-sided layout follows the mirrored margins of the export profile.",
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
				EmitFallbackEngine: `\documentclass[` + CoreAPlaceholderOptions + `]{` + CoreAPlaceholderValue + `}`,
			},
		},
		{
			ID:           CoreGeometryID,
			Namespace:    coreANamespace,
			Category:     "page",
			Label:        "Page geometry",
			Description:  "Sets paper size, trim, bleed and margins from the export profile page geometry.",
			Control:      ControlToggle,
			DefaultValue: true,
			Weight:       150,
			EmitByEngine: map[string]string{
				EmitFallbackEngine: `\usepackage[` + CoreAPlaceholderGeometry + `]{geometry}`,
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
				EmitFallbackEngine: `\setmainfont{` + CoreAPlaceholderValue + `}`,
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
				{Value: "german", Label: "German"},
				{Value: "italian", Label: "Italian"},
			},
			Weight: 230,
			EmitByEngine: map[string]string{
				EmitFallbackEngine: `\usepackage[` + CoreAPlaceholderValue + `]{babel}`,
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

// EmitCoreOptionA returns the TeX that option o (one of CoreOptionsA) emits on
// engineID for value and page geometry g. It picks EmitByEngine[engineID],
// else the "*" fallback, and expands the CoreAPlaceholder* placeholders:
//   - select values must be one of o.Choices;
//   - free-text values (main font) are trimmed and passed through
//     texgen.EscapeTeX (invariant I-03);
//   - {{options}} and {{geometry}} come from g, which must pass
//     g.Validate().
//
// Errors wrap ErrInvalidOption (bad option, engine or value) or
// workspace.ErrInvalidPageGeometry. Callers only emit active, enabled options.
func EmitCoreOptionA(o PreambleOption, engineID string, value any, g workspace.PageGeometry) (string, error) {
	tmpl, ok := o.EmitByEngine[engineID]
	if !ok {
		tmpl, ok = o.EmitByEngine[EmitFallbackEngine]
	}
	if !ok {
		return "", fmt.Errorf("solver: %w %q: no emission for engine %q", ErrInvalidOption, o.ID, engineID)
	}

	var pairs []string
	switch o.ID {
	case CoreDocumentClassID:
		v, err := coreAChoiceValue(o, value)
		if err != nil {
			return "", err
		}
		if err := g.Validate(); err != nil {
			return "", fmt.Errorf("solver: %s: %w", o.ID, err)
		}
		pairs = []string{CoreAPlaceholderValue, v, CoreAPlaceholderOptions, coreAClassOptions(g)}
	case CoreGeometryID:
		if err := g.Validate(); err != nil {
			return "", fmt.Errorf("solver: %s: %w", o.ID, err)
		}
		pairs = []string{CoreAPlaceholderGeometry, coreAGeometryKeys(g)}
	case CoreMainFontID:
		s, ok := value.(string)
		if !ok || strings.TrimSpace(s) == "" {
			return "", fmt.Errorf("solver: %w %q: value must be a non-empty font name, got %#v", ErrInvalidOption, o.ID, value)
		}
		pairs = []string{CoreAPlaceholderValue, texgen.EscapeTeX(strings.TrimSpace(s))}
	case CoreBabelID:
		v, err := coreAChoiceValue(o, value)
		if err != nil {
			return "", err
		}
		pairs = []string{CoreAPlaceholderValue, v}
	case CoreLegacyEncodingID, CoreFontspecID, CoreCsquotesID:
		// Fixed emission, no placeholders.
	default:
		return "", fmt.Errorf("solver: %w %q: not a core part A option", ErrInvalidOption, o.ID)
	}
	if len(pairs) == 0 {
		return tmpl, nil
	}
	return strings.NewReplacer(pairs...).Replace(tmpl), nil
}

// coreAChoiceValue returns value as a string if it is one of o.Choices (D-26:
// select values are strings).
func coreAChoiceValue(o PreambleOption, value any) (string, error) {
	s, ok := value.(string)
	if ok && slices.ContainsFunc(o.Choices, func(c OptionChoice) bool { return c.Value == s }) {
		return s, nil
	}
	return "", fmt.Errorf("solver: %w %q: value %#v is not one of its choices", ErrInvalidOption, o.ID, value)
}

// coreAClassOptions returns the \documentclass options derived from g.
func coreAClassOptions(g workspace.PageGeometry) string {
	if g.MirrorMargins {
		return "twoside"
	}
	return "oneside"
}

// coreAGeometryKeys returns the geometry package keys for g, in a fixed order.
// The paper is the trim plus bleed on every side; with bleed the trimmed page
// is the layout, centred on the paper, and margins are measured from the
// layout (trim) edges. Mirrored margins use inner/outer, otherwise left/right.
func coreAGeometryKeys(g workspace.PageGeometry) string {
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
		keys = append(keys, "inner="+coreAMm(g.MarginInnerMm), "outer="+coreAMm(g.MarginOuterMm))
	} else {
		keys = append(keys, "left="+coreAMm(g.MarginInnerMm), "right="+coreAMm(g.MarginOuterMm))
	}
	return strings.Join(keys, ",")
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
