package solver

import "github.com/benyallan/luz-writer/internal/compiler/ast"

// IDs of the hidden infra options the AST detector force-activates
// (references/03 §AST AUTO-ACTIVATION). They are declared by the core catalog
// (LW-036); LW-038 checks these constants against the merged catalog.
const (
	detectXcolor    = "core.xcolor"
	detectUlem      = "core.ulem"
	detectGraphicx  = "core.graphicx"
	detectBooktabs  = "core.booktabs"
	detectTabularx  = "core.tabularx"
	detectHyperref  = "core.hyperref"
	detectLuzMacros = "core.luz_macros"
)

// DetectFeatures walks the documents and returns the IDs of the hidden infra
// options their emitted TeX needs, each mapped to true. It is a pure function:
// the documents are only read, and the result depends on nothing else.
//
// The detection is a superset of the features the texgen emitter records
// while writing the same AST, so the generated preamble never misses a
// package the body uses:
//
//   - textColor on a block or a semanticSpan ⇒ core.xcolor (\textcolor,
//     \color).
//   - underline or strike mark ⇒ core.ulem (\uline, \sout).
//   - bookImage ⇒ core.graphicx (\includegraphics).
//   - table ⇒ core.booktabs + core.tabularx.
//   - externalLink or crossRef mark ⇒ core.hyperref (\href, \hyperref,
//     \nameref, \pageref, \ref targets).
//   - anchorId on a block, a bookImage or a semanticSpan ⇒ core.hyperref
//     (\phantomsection before \label).
//   - includeInToc on a block ⇒ core.hyperref (\phantomsection before
//     \addcontentsline).
//   - a sectioning block (heading, or paragraph/heading with role chapter,
//     section or subsection) holding a hardBreak or carrying textColor ⇒
//     core.hyperref (\texorpdfstring).
//   - semanticSpan role, block role other than none/chapter/section/
//     subsection (epigraph, verse, plugin roles) and sceneBreak ⇒
//     core.luz_macros (\luzspan, luzepigraph, luzverse, luzblock,
//     scene-break ornaments).
//   - annotationAnchor and NodeDocument.annotations never emit TeX (D-31) ⇒
//     nothing. footnote is plain \footnote ⇒ nothing by itself; its content
//     is walked. Annotation layer modes (endnote, margin) depend on the
//     export profile, not on the AST, and are not detected here.
//
// An attr whose value is absent or JSON null counts as unset, as in texgen.
// Nested content (lists, tables, footnotes, containers) is walked at any
// depth. A document with none of the above yields an empty, non-nil map.
func DetectFeatures(docs []ast.Document) map[string]bool {
	out := map[string]bool{}
	for i := range docs {
		detectNode(&docs[i].Doc, out)
	}
	return out
}

// detectNode records the features of n and of everything below it.
func detectNode(n *ast.Node, out map[string]bool) {
	switch n.Type {
	case ast.NodeParagraph, ast.NodeHeading, ast.NodeBlockquote, ast.NodeSemanticContainer:
		detectBlockAttrs(n, out)
	case ast.NodeBookImage:
		out[detectGraphicx] = true
		if detectSet(n.Attrs, ast.AttrAnchorID) {
			out[detectHyperref] = true
		}
	case ast.NodeTable:
		out[detectBooktabs] = true
		out[detectTabularx] = true
	case ast.NodeSceneBreak:
		out[detectLuzMacros] = true
	}
	for i := range n.Marks {
		detectMark(&n.Marks[i], out)
	}
	for i := range n.Content {
		detectNode(&n.Content[i], out)
	}
}

// detectBlockAttrs records the features of the core block attrs of a
// paragraph, heading, blockquote or semanticContainer.
func detectBlockAttrs(n *ast.Node, out map[string]bool) {
	role, _ := n.Attrs[ast.AttrRole].(string)
	sectioning := false
	switch role {
	case ast.RoleChapter, ast.RoleSection, ast.RoleSubsection:
		sectioning = true
	case "", ast.RoleNone:
		sectioning = n.Type == ast.NodeHeading
	default: // epigraph, verse or a plugin role
		out[detectLuzMacros] = true
	}

	color := detectSet(n.Attrs, ast.AttrTextColor)
	if color {
		out[detectXcolor] = true
	}
	if detectSet(n.Attrs, ast.AttrAnchorID) {
		out[detectHyperref] = true
	}
	if inToc, _ := n.Attrs[ast.AttrIncludeInToc].(bool); inToc {
		out[detectHyperref] = true
	}
	if sectioning {
		if color {
			out[detectHyperref] = true
		}
		for i := range n.Content {
			if n.Content[i].Type == ast.NodeHardBreak {
				out[detectHyperref] = true
				break
			}
		}
	}
}

// detectMark records the features of one inline mark.
func detectMark(m *ast.Mark, out map[string]bool) {
	switch m.Type {
	case ast.MarkUnderline, ast.MarkStrike:
		out[detectUlem] = true
	case ast.MarkExternalLink, ast.MarkCrossRef:
		out[detectHyperref] = true
	case ast.MarkSemanticSpan:
		if detectSet(m.Attrs, ast.AttrTextColor) {
			out[detectXcolor] = true
		}
		if detectSet(m.Attrs, ast.AttrAnchorID) {
			out[detectHyperref] = true
		}
		if role, _ := m.Attrs[ast.AttrRole].(string); role != "" {
			out[detectLuzMacros] = true
		}
	}
}

// detectSet reports whether attrs[key] is present and not JSON null.
func detectSet(attrs map[string]any, key string) bool {
	v, ok := attrs[key]
	return ok && v != nil
}
