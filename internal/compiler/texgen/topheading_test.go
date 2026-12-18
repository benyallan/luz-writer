package texgen

import (
	"testing"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
)

func TestTopHeadingLevel(t *testing.T) {
	t.Parallel()
	para := func(role string) ast.Node {
		return ast.Node{Type: ast.NodeParagraph, Attrs: map[string]any{ast.AttrRole: role}}
	}
	heading := func(level any) ast.Node {
		attrs := map[string]any{}
		if level != nil {
			attrs["level"] = level
		}
		return ast.Node{Type: ast.NodeHeading, Attrs: attrs}
	}
	doc := func(blocks ...ast.Node) ast.NodeDocument {
		d := ast.NewEmptyDocument("01J00000000000000000000001")
		d.Doc.Content = blocks
		return d
	}
	cases := []struct {
		name  string
		doc   ast.NodeDocument
		level int
		ok    bool
	}{
		{"empty", doc(), 0, false},
		{"plain paragraphs", doc(ast.Node{Type: ast.NodeParagraph}), 0, false},
		{"chapter", doc(para(ast.RoleChapter)), 1, true},
		{"section then chapter", doc(para(ast.RoleSection), para(ast.RoleChapter)), 1, true},
		{"subsection only", doc(para(ast.RoleSubsection)), 3, true},
		{"heading level 4", doc(heading(4)), 4, true},
		{"heading without level is a chapter", doc(heading(nil)), 1, true},
		{"heading with a bad level is ignored", doc(heading(9), para(ast.RoleSection)), 2, true},
		{"inside a blockquote", doc(ast.Node{Type: ast.NodeBlockquote, Content: []ast.Node{para(ast.RoleSection)}}), 2, true},
		{"non-sectioning role", doc(para("epigraph")), 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			level, ok := TopHeadingLevel(tc.doc)
			if level != tc.level || ok != tc.ok {
				t.Errorf("TopHeadingLevel = (%d, %v), want (%d, %v)", level, ok, tc.level, tc.ok)
			}
		})
	}
}
