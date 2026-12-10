package texgen

import (
	"fmt"
	"slices"
	"strings"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
)

// Annotation layer modes of an export profile (references/04
// ExportProfile.annotationLayers: layerId -> mode). A layer missing from the
// map is ModeOmit.
const (
	ModeOmit     = "omit"
	ModeFootnote = "footnote"
	ModeEndnote  = "endnote"
	ModeMargin   = "margin"
)

// Feature names recorded by annotation layers (D-10), each naming the LaTeX
// package its macro needs:
//   - FeatureEndnotes: \endnote (endnote mode). The solver option is
//     core.endnotes; the assembler places \theendnotes (LW-049).
//   - FeatureMarginnote: \marginnote (margin mode). The solver option is
//     core.marginnotes.
const (
	FeatureEndnotes   = "endnotes"
	FeatureMarginnote = "marginnote"
)

var annotationModes = map[string]bool{ModeOmit: true, ModeFootnote: true, ModeEndnote: true, ModeMargin: true}

// validateAnnotationModes checks that every value of modes is a known mode.
// Layers are checked in sorted order, so the error is deterministic.
func validateAnnotationModes(modes map[string]string) error {
	layers := make([]string, 0, len(modes))
	for l := range modes {
		layers = append(layers, l)
	}
	slices.Sort(layers)
	for _, l := range layers {
		if !annotationModes[modes[l]] {
			return fmt.Errorf("%w: annotation layer %q has mode %q, want omit|footnote|endnote|margin", ErrInvalidOptions, l, modes[l])
		}
	}
	return nil
}

// annotationNote is one annotation an anchor emits: its mode and its
// escaped body.
type annotationNote struct {
	mode string
	body string // EscapeTeX(Annotation.Body)
}

// annotationIndex maps an annotationAnchor id to the notes it emits, in
// annotations array order. Only annotations that reach the output are
// indexed: unresolved, kind other than suggestion (plugin proposals, D-31,
// are never emitted), a layer whose mode is not omit, and a body with
// something other than white space.
type annotationIndex map[string][]annotationNote

func buildAnnotationIndex(anns []ast.Annotation, modes map[string]string) annotationIndex {
	idx := annotationIndex{}
	for _, a := range anns {
		if a.Resolved || a.Kind == ast.KindSuggestion || a.AnchorID == "" {
			continue
		}
		mode, ok := modes[a.Layer]
		if !ok || mode == ModeOmit {
			continue
		}
		body := EscapeTeX(a.Body)
		if strings.TrimSpace(body) == "" {
			continue
		}
		idx[a.AnchorID] = append(idx[a.AnchorID], annotationNote{mode: mode, body: body})
	}
	return idx
}

// anchorTeX renders the notes of the annotationAnchor n:
//
//	footnote => \footnote{<body>}
//	endnote  => \endnote{<body>}   + FeatureEndnotes
//	margin   => \marginnote{<body>} + FeatureMarginnote
//
// one after the other, in annotations array order. Inside a footnote
// (inFootnote), footnote and margin notes become " [<body>]": a footnote in a
// footnote is not allowed (LW-026) and \marginnote there is unreliable (the
// \marginpar fallback of core.luz_macros loses the float). Endnotes compile
// inside a footnote and are kept. An anchor without a string id, or with no
// note, emits nothing.
func (idx annotationIndex) anchorTeX(n ast.Node, inFootnote bool) (string, FeatureSet, error) {
	id, _ := n.Attrs["id"].(string)
	notes := idx[id]
	if id == "" || len(notes) == 0 {
		return "", nil, nil
	}
	var b strings.Builder
	var fs FeatureSet
	add := func(f string) {
		if fs == nil {
			fs = FeatureSet{}
		}
		fs[f] = true
	}
	for _, nt := range notes {
		switch {
		case inFootnote && nt.mode != ModeEndnote:
			b.WriteString(" [" + nt.body + "]")
		case nt.mode == ModeFootnote:
			b.WriteString(`\footnote{` + nt.body + `}`)
		case nt.mode == ModeEndnote:
			add(FeatureEndnotes)
			b.WriteString(`\endnote{` + nt.body + `}`)
		case nt.mode == ModeMargin:
			add(FeatureMarginnote)
			b.WriteString(`\marginnote{` + nt.body + `}`)
		}
	}
	return b.String(), fs, nil
}
