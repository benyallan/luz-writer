package solver

import "github.com/benyallan/luz-writer/internal/compiler/engines"

// Core option categories used by CoreOptionsB.
const (
	coreBCategoryTypography  = "typography"
	coreBCategoryInfra       = "infrastructure"
	coreBCategoryHeadings    = "headings"
	coreBCategoryLinks       = "links"
	coreBCategoryAnnotations = "annotations"
)

// IDs of the core options declared by CoreOptionsB.
const (
	CoreMicrotype      = "core.microtype"
	CoreSetspace       = "core.setspace"
	CoreParagraphStyle = "core.paragraph_style"
	CoreXcolor         = "core.xcolor"
	CoreGraphicx       = "core.graphicx"
	CoreBooktabs       = "core.booktabs"
	CoreTabularx       = "core.tabularx"
	CoreUlem           = "core.ulem"
	CoreLuzMacros      = "core.luz_macros"
	CoreEndnotes       = "core.endnotes"
	CoreMarginnotes    = "core.marginnotes"
	CoreFancyhdr       = "core.fancyhdr"
	CoreTitlesec       = "core.titlesec"
	CoreTitlePage      = "core.titlepage"
	CoreTocdepth       = "core.tocdepth"
	CoreHyperref       = "core.hyperref"
	CoreBookmark       = "core.bookmark"
)

// coreBLuzMacros defines every macro and environment that texgen emits in a
// document body, so that a body compiles whatever packages are active:
//
//   - \luzspan{role}{text} (semanticSpan role, LW-024) typesets text as is.
//     The role is a semantic hook: a plugin preset can \renewcommand it.
//   - luzepigraph (block role epigraph, LW-025): small italic text, flush right.
//   - luzverse (block role verse, LW-025): the class verse environment.
//   - luzblock{role} (plugin block roles, LW-025): a plain paragraph group.
//     The role argument is ignored here; a plugin preset can redefine it.
//   - \luzscenebreak{asterism|blank|line} (sceneBreak, LW-026): vertical space
//     around three asterisks, nothing, or a short centred rule. An unknown
//     ornament gives the space alone, since \csname of an undefined name is
//     \relax.
//
// Annotation modes (D-10, LW-027) call \endnote, \theendnotes and \marginnote.
// Their packages come from core.endnotes and core.marginnotes. The fallbacks
// below are defined only at \begin{document}, after every package has loaded,
// and only if a name is still free: an endnote falls back to a footnote, a
// margin note to \marginpar, and \theendnotes to nothing. The hyperref names
// texgen uses for anchors and headings (\phantomsection, \texorpdfstring) get
// no-op fallbacks the same way, for documents without core.hyperref.
//
// Every internal name has a "luz@" prefix built with \csname, so the block
// needs no \makeatletter and is valid in any preamble position.
const coreBLuzMacros = `\providecommand{\luzspan}[2]{#2}
\newenvironment{luzepigraph}{\par\begin{flushright}\small\itshape}{\end{flushright}\par}
\newenvironment{luzverse}{\begin{verse}}{\end{verse}}
\newenvironment{luzblock}[1]{\par}{\par}
\expandafter\newcommand\csname luz@sb@asterism\endcsname{\begingroup\centering *\quad*\quad*\par\endgroup}
\expandafter\newcommand\csname luz@sb@blank\endcsname{}
\expandafter\newcommand\csname luz@sb@line\endcsname{\begingroup\centering\rule{0.3\linewidth}{0.4pt}\par\endgroup}
\newcommand{\luzscenebreak}[1]{\par\bigskip\csname luz@sb@#1\endcsname\bigskip\par}
\AtBeginDocument{%
\ifdefined\endnote\else\def\endnote#1{\footnote{#1}}\fi%
\providecommand{\theendnotes}{}%
\providecommand{\marginnote}[1]{\marginpar{#1}}%
\providecommand{\phantomsection}{}%
\providecommand{\texorpdfstring}[2]{#1}%
}`

// CoreOptionsB returns part B of the core preamble catalog: typography
// (250-399), the hidden AST infrastructure (400-499), the Luz macros and
// annotation packages (500-699), headings and TOC (700-899) and the mandatory
// post-load packages (900-999). Part A (class, geometry, encoding, fonts,
// language) is CoreOptionsA (LW-035).
//
// Hidden options are never shown in the preamble form. They are turned on by
// the AST detector (LW-037) or through Requires. core.luz_macros is the
// exception: it defaults to true because every body may use its macros.
//
// EmitByEngine strings follow D-33. A string containing "{{" is a Go
// text/template (default delimiters, builtins only, missingkey=error), and
// the renderer (LW-038) executes it with {Value: <value normalised by
// control>}. Any other string renders verbatim. Because "{{" always starts an
// action, a literal TeX "{{" must not appear: write it as {{"{{"}} or avoid
// it (e.g. `{ {{- .Value -}} }`, or \begingroup...\endgroup instead of an
// extra brace group). Only core.setspace, core.paragraph_style and
// core.tocdepth are templates; every other option here renders verbatim.
//
// Each call returns fresh values, so callers may modify the result.
func CoreOptionsB() []PreambleOption {
	return []PreambleOption{
		// Typography, 250-399.
		{
			ID:                   CoreMicrotype,
			Namespace:            "core",
			Category:             coreBCategoryTypography,
			Label:                "Microtypography",
			Description:          "Margin protrusion and, where the engine supports it, font expansion.",
			Control:              ControlToggle,
			DefaultValue:         true,
			RequiredCapabilities: []string{string(engines.CapMarginProtrusion)},
			EngineNotes: map[string]string{
				engines.EngineXeLaTeX: "XeLaTeX has no font expansion: microtype runs with expansion=false.",
			},
			Weight: 260,
			EmitByEngine: map[string]string{
				engines.EngineLuaLaTeX: `\usepackage[protrusion=true,expansion=true]{microtype}`,
				engines.EnginePDFLaTeX: `\usepackage[protrusion=true,expansion=true]{microtype}`,
				engines.EngineXeLaTeX:  `\usepackage[protrusion=true,expansion=false]{microtype}`,
				EmitFallbackEngine:     `\usepackage[protrusion=true,expansion=false]{microtype}`,
			},
		},
		{
			ID:           CoreSetspace,
			Namespace:    "core",
			Category:     coreBCategoryTypography,
			Label:        "Line spacing",
			Control:      ControlSelect,
			DefaultValue: "single",
			Choices: []OptionChoice{
				{Value: "single", Label: "Single"},
				{Value: "onehalf", Label: "One and a half"},
				{Value: "double", Label: "Double"},
			},
			Weight: 270,
			// memoir emulates setspace: \usepackage{setspace} does nothing there and the
			// commands are \SingleSpacing, \OnehalfSpacing and \DoubleSpacing (LW-152).
			EmitByEngine: map[string]string{
				EmitFallbackEngine: `\usepackage{setspace}
{{if eq .Value "onehalf"}}\ifdefined\OnehalfSpacing\OnehalfSpacing\else\onehalfspacing\fi{{else if eq .Value "double"}}\ifdefined\DoubleSpacing\DoubleSpacing\else\doublespacing\fi{{else}}\ifdefined\SingleSpacing\SingleSpacing\else\singlespacing\fi{{end}}`,
			},
		},
		{
			ID:           CoreParagraphStyle,
			Namespace:    "core",
			Category:     coreBCategoryTypography,
			Label:        "Paragraph style",
			Description:  "Indent every paragraph (first one included) or separate paragraphs by space.",
			Control:      ControlSelect,
			DefaultValue: "indent",
			Choices: []OptionChoice{
				{Value: "indent", Label: "Indented"},
				{Value: "parskip", Label: "Spaced"},
			},
			Weight: 280,
			EmitByEngine: map[string]string{
				EmitFallbackEngine: `{{if eq .Value "parskip"}}\usepackage{parskip}{{else}}\usepackage{indentfirst}{{end}}`,
			},
		},

		// Hidden AST infrastructure, 400-499 (specs/03 §5).
		coreBInfra(CoreXcolor, "Text colour", 400, `\usepackage[HTML]{xcolor}`),
		coreBInfra(CoreGraphicx, "Images", 410, `\usepackage{graphicx}`),
		coreBInfra(CoreBooktabs, "Table rules", 420, `\usepackage{booktabs}`),
		coreBInfra(CoreTabularx, "Table widths", 430, `\usepackage{tabularx}`),
		coreBInfra(CoreUlem, "Underline and strike-through", 440, `\usepackage[normalem]{ulem}`),

		// Luz macros and annotation packages, 500-699 (D-10).
		{
			ID:           CoreLuzMacros,
			Namespace:    "core",
			Category:     coreBCategoryInfra,
			Label:        "Luz macros",
			Description:  "Macros and environments used by the Luz Writer body emitter.",
			Control:      ControlToggle,
			DefaultValue: true,
			Hidden:       true,
			Weight:       500,
			EmitByEngine: map[string]string{EmitFallbackEngine: coreBLuzMacros},
		},
		{
			ID:           CoreEndnotes,
			Namespace:    "core",
			Category:     coreBCategoryAnnotations,
			Label:        "Endnotes",
			Description:  "Annotation layers compiled as endnotes.",
			Control:      ControlToggle,
			DefaultValue: false,
			Hidden:       true,
			Weight:       510,
			EmitByEngine: map[string]string{EmitFallbackEngine: `\usepackage{endnotes}`},
		},
		{
			ID:           CoreMarginnotes,
			Namespace:    "core",
			Category:     coreBCategoryAnnotations,
			Label:        "Margin notes",
			Description:  "Annotation layers compiled as margin notes.",
			Control:      ControlToggle,
			DefaultValue: false,
			Hidden:       true,
			Weight:       520,
			EmitByEngine: map[string]string{EmitFallbackEngine: `\usepackage{marginnote}`},
		},

		// Headers, titles and TOC, 700-899.
		{
			ID:           CoreFancyhdr,
			Namespace:    "core",
			Category:     coreBCategoryHeadings,
			Label:        "Custom running heads",
			Control:      ControlToggle,
			DefaultValue: false,
			Weight:       700,
			EmitByEngine: map[string]string{EmitFallbackEngine: `\usepackage{fancyhdr}
\pagestyle{fancy}`},
		},
		{
			ID:           CoreTitlesec,
			Namespace:    "core",
			Category:     coreBCategoryHeadings,
			Label:        "Custom heading styles",
			Control:      ControlToggle,
			DefaultValue: false,
			Weight:       720,
			EmitByEngine: map[string]string{EmitFallbackEngine: `\usepackage{titlesec}`},
		},
		{
			// D-42 (LW-248): the exporter writes \title, \author and \date{} at the start
			// of the body and calls \luzmaketitle when it is defined; this option defines it.
			ID:           CoreTitlePage,
			Namespace:    "core",
			Category:     coreBCategoryHeadings,
			Label:        "Title page",
			Description:  "Opens the book with a title page showing the project title and authors.",
			Control:      ControlToggle,
			DefaultValue: true,
			Weight:       750,
			EmitByEngine: map[string]string{EmitFallbackEngine: `\newcommand{\luzmaketitle}{\maketitle}`},
		},
		{
			ID:           CoreTocdepth,
			Namespace:    "core",
			Category:     coreBCategoryHeadings,
			Label:        "Table of contents depth",
			Description:  "Deepest heading level listed in the table of contents.",
			Control:      ControlSelect,
			DefaultValue: "2",
			// The strings are LaTeX's tocdepth numbers (D-26). A profile saved while this
			// was a number field holds a JSON number, which NormalizeValue still accepts.
			Choices: []OptionChoice{
				{Value: "-1", Label: "Parts only"},
				{Value: "0", Label: "Chapters"},
				{Value: "1", Label: "Sections"},
				{Value: "2", Label: "Subsections"},
				{Value: "3", Label: "Subsubsections"},
				{Value: "4", Label: "Paragraphs"},
				{Value: "5", Label: "Subparagraphs"},
			},
			Weight:       800,
			EmitByEngine: map[string]string{EmitFallbackEngine: `\setcounter{tocdepth}{ {{- .Value -}} }`},
		},

		// Mandatory post-load, 900-999.
		{
			ID:           CoreHyperref,
			Namespace:    "core",
			Category:     coreBCategoryLinks,
			Label:        "Hyperlinks",
			Description:  "Links, cross-references and anchors; links are not boxed or coloured in print.",
			Control:      ControlToggle,
			DefaultValue: false,
			Hidden:       true,
			Weight:       910,
			EmitByEngine: map[string]string{EmitFallbackEngine: `\usepackage[hidelinks]{hyperref}`},
		},
		{
			ID:           CoreBookmark,
			Namespace:    "core",
			Category:     coreBCategoryLinks,
			Label:        "PDF bookmarks",
			Description:  "Outline of chapters and sections in the PDF viewer (loads hyperref).",
			Control:      ControlToggle,
			DefaultValue: false,
			Weight:       920,
			Requires:     []string{CoreHyperref},
			EmitByEngine: map[string]string{EmitFallbackEngine: `\usepackage{bookmark}`},
		},
	}
}

// coreBInfra returns a hidden, off-by-default infrastructure toggle that the
// AST detector (LW-037) turns on.
func coreBInfra(id, label string, weight int, tex string) PreambleOption {
	return PreambleOption{
		ID:           id,
		Namespace:    "core",
		Category:     coreBCategoryInfra,
		Label:        label,
		Control:      ControlToggle,
		DefaultValue: false,
		Hidden:       true,
		Weight:       weight,
		EmitByEngine: map[string]string{EmitFallbackEngine: tex},
	}
}
