package texgen

import (
	"errors"
	"fmt"
	"maps"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
)

// maxHeadingOffset is the largest BaseHeadingOffset: it moves a chapter
// (level 1) down to subparagraph (level 6).
const maxHeadingOffset = 5

// ErrInvalidOptions: EmitOptions holds a value EmitDocument cannot apply.
var ErrInvalidOptions = errors.New("texgen: invalid emit options")

// EmitOptions tunes EmitDocument.
type EmitOptions struct {
	// AnnotationModes maps an annotation layer id to its export mode
	// (omit|footnote|endnote|margin, ExportProfile.annotationLayers). A layer
	// missing from the map is omit; any other value is ErrInvalidOptions.
	AnnotationModes map[string]string
	// BaseHeadingOffset moves every sectioning command down by this many
	// levels (0..5), for a node emitted below a parent unit: with offset 1 a
	// chapter becomes \section, a section \subsection, and so on. Levels past
	// subparagraph stay at subparagraph. Starring, short titles, anchors and
	// tocTitle are unchanged. tocLevel of body blocks with includeInToc is
	// not shifted.
	BaseHeadingOffset int
}

// EmitDocument returns the LaTeX body of one node document (no preamble, no
// \begin{document}) and the features it uses.
//
// Every block of doc.content goes through EmitBlock, with the inline hook of
// this package installed: footnotes become \footnote{…} and each
// annotationAnchor emits the annotations of doc.Annotations anchored to it,
// per the mode of their layer in opts.AnnotationModes (annotations.go,
// LW-027): nothing for omit or a missing layer, \footnote, \endnote or
// \marginnote otherwise. Resolved annotations and plugin suggestions are
// never emitted. sceneBreak, bookImage, lists and tables are emitted by
// nodes_extra.go. Blocks are separated by one blank line and the body ends
// with a newline (it is empty when nothing is emitted).
//
// The input is not modified. Errors are *BlockError values whose Path starts
// at the doc node ("content[2].content[0]").
func EmitDocument(doc ast.NodeDocument, opts EmitOptions) (body string, features FeatureSet, err error) {
	if opts.BaseHeadingOffset < 0 || opts.BaseHeadingOffset > maxHeadingOffset {
		return "", nil, fmt.Errorf("%w: BaseHeadingOffset must be in 0..%d, got %d", ErrInvalidOptions, maxHeadingOffset, opts.BaseHeadingOffset)
	}
	if err := validateAnnotationModes(opts.AnnotationModes); err != nil {
		return "", nil, err
	}
	root := doc.Doc
	if root.Type != ast.NodeDoc {
		return "", nil, &BlockError{NodeType: root.Type, Detail: "document root is not a doc node", Err: ErrUnsupportedBlock}
	}
	var e Emitter
	installHooks(&e, opts, doc.Annotations)
	for i, n := range root.Content {
		if opts.BaseHeadingOffset > 0 {
			n = shiftHeadings(n, opts.BaseHeadingOffset)
		}
		if err := e.EmitBlock(n); err != nil {
			var be *BlockError
			if errors.As(err, &be) {
				moved := *be
				moved.Path = joinPath("", i)
				if be.Path != "" {
					moved.Path += "." + be.Path
				}
				return "", nil, &moved
			}
			return "", nil, err
		}
	}
	fs := e.Features()
	if fs == nil {
		fs = FeatureSet{}
	}
	return e.String(), fs, nil
}

// sectionLevelByRole is the heading level of a sectioning role.
var sectionLevelByRole = map[string]int{ast.RoleChapter: 1, ast.RoleSection: 2, ast.RoleSubsection: 3}

// shiftHeadings returns a copy of n in which every sectioning block is moved
// down by offset levels. A sectioning paragraph or heading (role chapter,
// section or subsection, or a heading with role none) becomes a heading with
// role none and level min(base+offset, 6); the block emitter renders both
// forms the same way. Nodes that change are copied (attrs included), so the
// caller's document is never modified. Malformed attrs are left as they are
// for the block emitter to report.
func shiftHeadings(n ast.Node, offset int) ast.Node {
	if n.Type == ast.NodeParagraph || n.Type == ast.NodeHeading {
		role := ast.RoleNone
		if v, ok := n.Attrs[ast.AttrRole]; ok && v != nil {
			s, isString := v.(string)
			if !isString {
				return n
			}
			if s != "" {
				role = s
			}
		}
		base, sectioning := sectionLevelByRole[role]
		if !sectioning && role == ast.RoleNone && n.Type == ast.NodeHeading {
			base, sectioning = 1, true
			if v, ok := n.Attrs["level"]; ok && v != nil {
				lvl, valid := intValue(v)
				if !valid || lvl < 1 || lvl > 6 {
					return n
				}
				base = lvl
			}
		}
		if !sectioning {
			return n
		}
		out := n
		out.Type = ast.NodeHeading
		out.Attrs = maps.Clone(n.Attrs)
		if out.Attrs == nil {
			out.Attrs = map[string]any{}
		}
		out.Attrs[ast.AttrRole] = ast.RoleNone
		out.Attrs["level"] = min(base+offset, 6)
		return out
	}
	if len(n.Content) == 0 {
		return n
	}
	out := n
	out.Content = make([]ast.Node, len(n.Content))
	for i, c := range n.Content {
		out.Content[i] = shiftHeadings(c, offset)
	}
	return out
}
