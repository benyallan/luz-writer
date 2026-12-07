package ast

import "slices"

// Node types of the closed TipTap schema (references/02 §CLOSED_SCHEMA).
const (
	NodeDoc               = "doc"
	NodeParagraph         = "paragraph"
	NodeHeading           = "heading"
	NodeBlockquote        = "blockquote"
	NodeSemanticContainer = "semanticContainer"
	NodeSceneBreak        = "sceneBreak"
	NodeBookImage         = "bookImage"
	NodeBulletList        = "bulletList"
	NodeOrderedList       = "orderedList"
	NodeListItem          = "listItem"
	NodeTable             = "table"
	NodeTableRow          = "tableRow"
	NodeTableCell         = "tableCell"
	NodeTableHeader       = "tableHeader"
	NodeText              = "text"
	NodeHardBreak         = "hardBreak"
	NodeFootnote          = "footnote"
	NodeAnnotationAnchor  = "annotationAnchor"
)

// Mark types of the closed TipTap schema (references/02 §CLOSED_SCHEMA).
const (
	MarkBold         = "bold"
	MarkItalic       = "italic"
	MarkUnderline    = "underline"
	MarkStrike       = "strike"
	MarkCode         = "code"
	MarkSuperscript  = "superscript"
	MarkSubscript    = "subscript"
	MarkSemanticSpan = "semanticSpan"
	MarkExternalLink = "externalLink"
	MarkCrossRef     = "crossRef"
)

// nodeTypes and markTypes are the closed catalog in schema order. They are
// never mutated; accessors return copies.
var (
	nodeTypes = []string{
		NodeDoc, NodeParagraph, NodeHeading, NodeBlockquote, NodeSemanticContainer,
		NodeSceneBreak, NodeBookImage, NodeBulletList, NodeOrderedList, NodeListItem,
		NodeTable, NodeTableRow, NodeTableCell, NodeTableHeader, NodeText,
		NodeHardBreak, NodeFootnote, NodeAnnotationAnchor,
	}
	markTypes = []string{
		MarkBold, MarkItalic, MarkUnderline, MarkStrike, MarkCode,
		MarkSuperscript, MarkSubscript, MarkSemanticSpan, MarkExternalLink, MarkCrossRef,
	}
)

// NodeTypes returns every node type of the closed schema, in schema order.
func NodeTypes() []string { return slices.Clone(nodeTypes) }

// MarkTypes returns every mark type of the closed schema, in schema order.
func MarkTypes() []string { return slices.Clone(markTypes) }

// IsNodeType reports whether t is a node type of the closed schema.
func IsNodeType(t string) bool { return slices.Contains(nodeTypes, t) }

// IsMarkType reports whether t is a mark type of the closed schema.
func IsMarkType(t string) bool { return slices.Contains(markTypes, t) }

// Node is one TipTap JSON node. Attrs keeps every key as decoded, including
// keys unknown to Core and attrs.pluginData, so they survive a round trip.
type Node struct {
	Type    string         `json:"type"`
	Attrs   map[string]any `json:"attrs,omitempty"`
	Content []Node         `json:"content,omitempty"`
	Marks   []Mark         `json:"marks,omitempty"`
	Text    string         `json:"text,omitempty"`
}

// Mark is one TipTap JSON mark on a text node.
type Mark struct {
	Type  string         `json:"type"`
	Attrs map[string]any `json:"attrs,omitempty"`
}
