package solver_test

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	"github.com/benyallan/luz-writer/internal/compiler/solver"
	"github.com/benyallan/luz-writer/internal/compiler/texgen"
)

// The detector's option IDs, spelled out so a rename in detect.go fails here.
const (
	dtXcolor    = "core.xcolor"
	dtUlem      = "core.ulem"
	dtGraphicx  = "core.graphicx"
	dtBooktabs  = "core.booktabs"
	dtTabularx  = "core.tabularx"
	dtHyperref  = "core.hyperref"
	dtLuzMacros = "core.luz_macros"
)

// dtTexgenToOption maps every texgen feature name to the hidden option that
// provides it. A texgen feature missing here fails the consistency test.
var dtTexgenToOption = map[string]string{
	texgen.FeatureXcolor:    dtXcolor,
	texgen.FeatureUlem:      dtUlem,
	texgen.FeatureHyperref:  dtHyperref,
	texgen.FeatureGraphicx:  dtGraphicx,
	texgen.FeatureBooktabs:  dtBooktabs,
	texgen.FeatureTabularx:  dtTabularx,
	texgen.FeatureLuzMacros: dtLuzMacros,
}

type dtAttrs = map[string]any

func dtText(s string, marks ...ast.Mark) ast.Node {
	return ast.Node{Type: ast.NodeText, Text: s, Marks: marks}
}

func dtMark(typ string, attrs dtAttrs) ast.Mark { return ast.Mark{Type: typ, Attrs: attrs} }

func dtNode(typ string, attrs dtAttrs, content ...ast.Node) ast.Node {
	return ast.Node{Type: typ, Attrs: attrs, Content: content}
}

func dtPara(content ...ast.Node) ast.Node { return dtNode(ast.NodeParagraph, nil, content...) }

func dtDoc(blocks ...ast.Node) ast.Document {
	return ast.Document{
		SchemaVersion: ast.SchemaVersion,
		NodeID:        "01J00000000000000000000000",
		Doc:           dtNode(ast.NodeDoc, nil, blocks...),
		Annotations:   []ast.Annotation{},
	}
}

func dtLink() ast.Mark {
	return dtMark(ast.MarkExternalLink, dtAttrs{"url": "https://example.com", "title": nil})
}

func dtRef(mode string) ast.Mark {
	return dtMark(ast.MarkCrossRef, dtAttrs{"targetNodeId": "N", "targetAnchorId": "a1", "displayMode": mode})
}

func dtSpan(attrs dtAttrs) ast.Mark { return dtMark(ast.MarkSemanticSpan, attrs) }

func dtFootnote(content ...ast.Node) ast.Node {
	return dtNode(ast.NodeFootnote, dtAttrs{"id": "01J00000000000000000000001"}, content...)
}

func dtTable(cell ...ast.Node) ast.Node {
	return dtNode(ast.NodeTable, nil,
		dtNode(ast.NodeTableRow, nil,
			dtNode(ast.NodeTableHeader, nil, dtPara(dtText("h"))),
			dtNode(ast.NodeTableCell, nil, cell...)))
}

func dtList(typ string, item ...ast.Node) ast.Node {
	return dtNode(typ, nil, dtNode(ast.NodeListItem, nil, item...))
}

func dtSet(ids ...string) map[string]bool {
	m := map[string]bool{}
	for _, id := range ids {
		m[id] = true
	}
	return m
}

type dtCase struct {
	name string
	// build returns a fresh document each call, so the mutation check can
	// compare the input against an untouched copy.
	build func() ast.Document
	want  map[string]bool
}

func dtCases() []dtCase {
	return []dtCase{
		// Plain content.
		{"plain text", func() ast.Document { return dtDoc(dtPara(dtText("hello"))) }, dtSet()},
		{"empty document", func() ast.Document { return dtDoc() }, dtSet()},
		{"bold italic code sup sub", func() ast.Document {
			return dtDoc(dtPara(dtText("x", dtMark(ast.MarkBold, nil), dtMark(ast.MarkItalic, nil),
				dtMark(ast.MarkCode, nil), dtMark(ast.MarkSuperscript, nil)), dtText("y", dtMark(ast.MarkSubscript, nil))))
		}, dtSet()},
		{"plain heading", func() ast.Document {
			return dtDoc(dtNode(ast.NodeHeading, dtAttrs{"level": 2}, dtText("Title")))
		}, dtSet()},
		{"chapter role without toc", func() ast.Document {
			return dtDoc(dtNode(ast.NodeParagraph, dtAttrs{ast.AttrRole: ast.RoleChapter}, dtText("One")))
		}, dtSet()},
		{"blockquote role none", func() ast.Document {
			return dtDoc(dtNode(ast.NodeBlockquote, nil, dtPara(dtText("q"))))
		}, dtSet()},
		{"null attrs count as unset", func() ast.Document {
			return dtDoc(dtNode(ast.NodeParagraph, dtAttrs{ast.AttrTextColor: nil, ast.AttrAnchorID: nil,
				ast.AttrRole: ast.RoleNone, ast.AttrIncludeInToc: false},
				dtText("x", dtSpan(dtAttrs{ast.AttrTextColor: nil, ast.AttrAnchorID: nil, ast.AttrRole: nil}))))
		}, dtSet()},
		{"hardBreak in body paragraph", func() ast.Document {
			return dtDoc(dtPara(dtText("a"), dtNode(ast.NodeHardBreak, nil), dtText("b")))
		}, dtSet()},
		{"annotationAnchor and annotations emit nothing", func() ast.Document {
			d := dtDoc(dtPara(dtNode(ast.NodeAnnotationAnchor, dtAttrs{"id": "an1"}), dtText("x")))
			d.Annotations = []ast.Annotation{{ID: "01J00000000000000000000002", AnchorID: "an1", Kind: "comment", Body: "b"}}
			return d
		}, dtSet()},
		{"plain list", func() ast.Document {
			return dtDoc(dtList(ast.NodeBulletList, dtPara(dtText("i"))), dtList(ast.NodeOrderedList, dtPara(dtText("j"))))
		}, dtSet()},
		{"plain footnote", func() ast.Document { return dtDoc(dtPara(dtText("x"), dtFootnote(dtText("n")))) }, dtSet()},

		// xcolor.
		{"block textColor", func() ast.Document {
			return dtDoc(dtNode(ast.NodeParagraph, dtAttrs{ast.AttrTextColor: "#ff0000"}, dtText("x")))
		}, dtSet(dtXcolor)},
		{"container textColor", func() ast.Document {
			return dtDoc(dtNode(ast.NodeSemanticContainer, dtAttrs{ast.AttrTextColor: "#00ff00"}, dtPara(dtText("x"))))
		}, dtSet(dtXcolor)},
		{"span textColor", func() ast.Document {
			return dtDoc(dtPara(dtText("x", dtSpan(dtAttrs{ast.AttrTextColor: "#0000ff"}))))
		}, dtSet(dtXcolor)},
		{"heading textColor needs texorpdfstring", func() ast.Document {
			return dtDoc(dtNode(ast.NodeHeading, dtAttrs{ast.AttrTextColor: "#123456"}, dtText("T")))
		}, dtSet(dtXcolor, dtHyperref)},

		// ulem.
		{"underline", func() ast.Document { return dtDoc(dtPara(dtText("x", dtMark(ast.MarkUnderline, nil)))) }, dtSet(dtUlem)},
		{"strike", func() ast.Document { return dtDoc(dtPara(dtText("x", dtMark(ast.MarkStrike, nil)))) }, dtSet(dtUlem)},

		// graphicx.
		{"bookImage", func() ast.Document {
			return dtDoc(dtNode(ast.NodeBookImage, dtAttrs{"assetPath": "assets/a.png", "caption": "c", "widthPercent": 50, "anchorId": nil}))
		}, dtSet(dtGraphicx)},
		{"bookImage with anchor", func() ast.Document {
			return dtDoc(dtNode(ast.NodeBookImage, dtAttrs{"assetPath": "assets/a.png", "anchorId": "fig1"}))
		}, dtSet(dtGraphicx, dtHyperref)},

		// booktabs + tabularx.
		{"table", func() ast.Document { return dtDoc(dtTable(dtPara(dtText("c")))) }, dtSet(dtBooktabs, dtTabularx)},

		// hyperref.
		{"externalLink", func() ast.Document { return dtDoc(dtPara(dtText("x", dtLink()))) }, dtSet(dtHyperref)},
		{"crossRef selection", func() ast.Document { return dtDoc(dtPara(dtText("x", dtRef("selection")))) }, dtSet(dtHyperref)},
		{"crossRef page-number", func() ast.Document { return dtDoc(dtPara(dtText("x", dtRef("page-number")))) }, dtSet(dtHyperref)},
		{"block anchorId", func() ast.Document {
			return dtDoc(dtNode(ast.NodeParagraph, dtAttrs{ast.AttrAnchorID: "p1"}, dtText("x")))
		}, dtSet(dtHyperref)},
		{"heading anchorId", func() ast.Document {
			return dtDoc(dtNode(ast.NodeHeading, dtAttrs{ast.AttrAnchorID: "h1", ast.AttrIncludeInToc: true}, dtText("x")))
		}, dtSet(dtHyperref)},
		{"blockquote includeInToc", func() ast.Document {
			return dtDoc(dtNode(ast.NodeBlockquote, dtAttrs{ast.AttrIncludeInToc: true}, dtPara(dtText("x"))))
		}, dtSet(dtHyperref)},
		{"span anchorId", func() ast.Document {
			return dtDoc(dtPara(dtText("x", dtSpan(dtAttrs{ast.AttrAnchorID: "s1"}))))
		}, dtSet(dtHyperref)},
		{"hardBreak in heading", func() ast.Document {
			return dtDoc(dtNode(ast.NodeHeading, nil, dtText("a"), dtNode(ast.NodeHardBreak, nil), dtText("b")))
		}, dtSet(dtHyperref)},
		{"hardBreak in section-role paragraph", func() ast.Document {
			return dtDoc(dtNode(ast.NodeParagraph, dtAttrs{ast.AttrRole: ast.RoleSection},
				dtText("a"), dtNode(ast.NodeHardBreak, nil), dtText("b")))
		}, dtSet(dtHyperref)},
		{"link in heading", func() ast.Document {
			return dtDoc(dtNode(ast.NodeHeading, nil, dtText("a", dtLink())))
		}, dtSet(dtHyperref)},

		{"hardBreak in a heading footnote", func() ast.Document {
			return dtDoc(dtNode(ast.NodeHeading, nil, dtText("a"),
				dtFootnote(dtText("n"), dtNode(ast.NodeHardBreak, nil), dtText("m"))))
		}, dtSet()},

		// luz_macros.
		{"span role", func() ast.Document {
			return dtDoc(dtPara(dtText("x", dtSpan(dtAttrs{ast.AttrRole: "com.example.name"}))))
		}, dtSet(dtLuzMacros)},
		{"epigraph role", func() ast.Document {
			return dtDoc(dtNode(ast.NodeParagraph, dtAttrs{ast.AttrRole: ast.RoleEpigraph}, dtText("x")))
		}, dtSet(dtLuzMacros)},
		{"verse role on heading", func() ast.Document {
			return dtDoc(dtNode(ast.NodeHeading, dtAttrs{ast.AttrRole: ast.RoleVerse}, dtText("x")))
		}, dtSet(dtLuzMacros)},
		{"plugin role on container", func() ast.Document {
			return dtDoc(dtNode(ast.NodeSemanticContainer, dtAttrs{ast.AttrRole: "com.example.letter"}, dtPara(dtText("x"))))
		}, dtSet(dtLuzMacros)},
		{"sceneBreak", func() ast.Document {
			return dtDoc(dtNode(ast.NodeSceneBreak, dtAttrs{"ornament": "asterism"}))
		}, dtSet(dtLuzMacros)},

		// Nesting.
		{"underline in footnote", func() ast.Document {
			return dtDoc(dtPara(dtText("x"), dtFootnote(dtText("n", dtMark(ast.MarkUnderline, nil)))))
		}, dtSet(dtUlem)},
		{"crossRef in footnote", func() ast.Document {
			return dtDoc(dtPara(dtText("x"), dtFootnote(dtText("n", dtRef("section-number")))))
		}, dtSet(dtHyperref)},
		{"span color in table cell", func() ast.Document {
			return dtDoc(dtTable(dtPara(dtText("c", dtSpan(dtAttrs{ast.AttrTextColor: "#abcdef"})))))
		}, dtSet(dtBooktabs, dtTabularx, dtXcolor)},
		{"strike in list item", func() ast.Document {
			return dtDoc(dtList(ast.NodeBulletList, dtPara(dtText("i", dtMark(ast.MarkStrike, nil)))))
		}, dtSet(dtUlem)},
		{"image in nested ordered list", func() ast.Document {
			return dtDoc(dtList(ast.NodeOrderedList, dtPara(dtText("i")),
				dtList(ast.NodeBulletList, dtNode(ast.NodeBookImage, dtAttrs{"assetPath": "assets/b.png"}))))
		}, dtSet(dtGraphicx)},
		{"table inside blockquote", func() ast.Document {
			return dtDoc(dtNode(ast.NodeBlockquote, nil, dtTable(dtPara(dtText("c", dtLink())))))
		}, dtSet(dtBooktabs, dtTabularx, dtHyperref)},
		{"footnote in table cell in list", func() ast.Document {
			return dtDoc(dtList(ast.NodeBulletList,
				dtTable(dtPara(dtText("c"), dtFootnote(dtText("n", dtSpan(dtAttrs{ast.AttrRole: "com.example.r"})))))))
		}, dtSet(dtBooktabs, dtTabularx, dtLuzMacros)},
		{"block attrs in container in list", func() ast.Document {
			return dtDoc(dtList(ast.NodeBulletList,
				dtNode(ast.NodeSemanticContainer, nil, dtNode(ast.NodeParagraph, dtAttrs{ast.AttrTextColor: "#111111"}, dtText("x")))))
		}, dtSet(dtXcolor)},
	}
}

func TestSolver_DetectFeatures_Table(t *testing.T) {
	t.Parallel()
	for _, tc := range dtCases() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := solver.DetectFeatures([]ast.Document{tc.build()})
			if got == nil {
				t.Fatal("DetectFeatures returned nil map")
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("DetectFeatures = %v, want %v", dtKeys(got), dtKeys(tc.want))
			}
		})
	}
}

func TestSolver_DetectFeatures_PlainTextEmpty(t *testing.T) {
	t.Parallel()
	for _, docs := range [][]ast.Document{
		nil,
		{},
		{dtDoc(dtPara(dtText("plain")))},
		{ast.NewEmptyDocument("01J00000000000000000000003")},
	} {
		got := solver.DetectFeatures(docs)
		if got == nil || len(got) != 0 {
			t.Fatalf("DetectFeatures(%d docs) = %v, want empty non-nil map", len(docs), got)
		}
	}
}

func TestSolver_DetectFeatures_UnionAcrossDocuments(t *testing.T) {
	t.Parallel()
	docs := []ast.Document{
		dtDoc(dtPara(dtText("x", dtMark(ast.MarkUnderline, nil)))),
		dtDoc(dtPara(dtText("plain"))),
		dtDoc(dtTable(dtPara(dtText("c")))),
	}
	want := dtSet(dtUlem, dtBooktabs, dtTabularx)
	if got := solver.DetectFeatures(docs); !reflect.DeepEqual(got, want) {
		t.Fatalf("DetectFeatures = %v, want %v", dtKeys(got), dtKeys(want))
	}
	// Order of documents does not matter.
	slices.Reverse(docs)
	if got := solver.DetectFeatures(docs); !reflect.DeepEqual(got, want) {
		t.Fatalf("reversed: DetectFeatures = %v, want %v", dtKeys(got), dtKeys(want))
	}
}

func TestSolver_DetectFeatures_DoesNotMutateInput(t *testing.T) {
	t.Parallel()
	var docs, pristine []ast.Document
	for _, tc := range dtCases() {
		docs = append(docs, tc.build())
		pristine = append(pristine, tc.build())
	}
	if !reflect.DeepEqual(docs, pristine) {
		t.Fatal("fixture builders are not deterministic")
	}
	_ = solver.DetectFeatures(docs)
	if !reflect.DeepEqual(docs, pristine) {
		t.Fatal("DetectFeatures mutated its input documents")
	}
}

// TestSolver_DetectFeatures_SupersetOfTexgen emits every case through the
// texgen emitter and checks that each feature texgen records while writing the
// body has its hidden option in DetectFeatures. Blocks or inline nodes texgen
// cannot emit yet (owned by later cards) are skipped, so they are checked
// automatically once their emitter lands.
func TestSolver_DetectFeatures_SupersetOfTexgen(t *testing.T) {
	t.Parallel()
	checked := 0
	for _, tc := range dtCases() {
		doc := tc.build()
		detected := solver.DetectFeatures([]ast.Document{doc})
		for i, block := range doc.Doc.Content {
			var e texgen.Emitter
			err := e.EmitBlock(block)
			if errors.Is(err, texgen.ErrUnsupportedBlock) || errors.Is(err, texgen.ErrUnsupportedNode) {
				t.Logf("%s: block %d (%s) not emittable by texgen yet: %v", tc.name, i, block.Type, err)
				continue
			}
			if err != nil {
				t.Fatalf("%s: block %d: EmitBlock: %v", tc.name, i, err)
			}
			checked++
			dtAssertCovered(t, tc.name, e.Features(), detected)
		}
		// Inline content of top-level paragraphs also goes through EmitInline
		// and, for a sectioning block, EmitHeadingInline directly.
		for _, block := range doc.Doc.Content {
			if block.Type != ast.NodeParagraph && block.Type != ast.NodeHeading {
				continue
			}
			_, sectioning := texgen.TopHeadingLevel(dtDoc(block))
			for _, heading := range []bool{false, true} {
				if heading && !sectioning {
					continue // never emitted as a heading, where a hardBreak needs hyperref
				}
				var e texgen.Emitter
				emit := e.EmitInline
				if heading {
					emit = e.EmitHeadingInline
				}
				if err := emit(block.Content); err != nil {
					if errors.Is(err, texgen.ErrUnsupportedNode) {
						continue
					}
					t.Fatalf("%s: inline (heading=%v): %v", tc.name, heading, err)
				}
				checked++
				dtAssertCovered(t, tc.name, e.Features(), detected)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no case was emitted by texgen")
	}
}

// The two sides agree on every case: with the hooks of EmitDocument, which also writes footnotes,
// texgen records luz_macros exactly when DetectFeatures reports core.luz_macros (LW-145).
func TestSolver_DetectFeatures_LuzMacrosMatchTexgen(t *testing.T) {
	t.Parallel()
	for _, tc := range dtCases() {
		doc := tc.build()
		_, fs, err := texgen.EmitDocument(doc, texgen.EmitOptions{})
		if err != nil {
			t.Fatalf("%s: EmitDocument: %v", tc.name, err)
		}
		detected := solver.DetectFeatures([]ast.Document{doc})
		dtAssertCovered(t, tc.name, fs, detected)
		if fs[texgen.FeatureLuzMacros] != detected[dtLuzMacros] {
			t.Errorf("%s: texgen luz_macros = %v, detected = %v", tc.name, fs[texgen.FeatureLuzMacros], detected[dtLuzMacros])
		}
	}
}

func dtAssertCovered(t *testing.T, name string, fs texgen.FeatureSet, detected map[string]bool) {
	t.Helper()
	for _, f := range fs.Sorted() {
		opt, ok := dtTexgenToOption[f]
		if !ok {
			t.Fatalf("%s: texgen feature %q has no option mapping; extend dtTexgenToOption and DetectFeatures", name, f)
		}
		if !detected[opt] {
			t.Errorf("%s: texgen recorded %q but DetectFeatures lacks %q (got %v)", name, f, opt, dtKeys(detected))
		}
	}
}

func dtKeys(m map[string]bool) []string {
	keys := make([]string, 0, len(m))
	for k, v := range m {
		if v {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	return keys
}
