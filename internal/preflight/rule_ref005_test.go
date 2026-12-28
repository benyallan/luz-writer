package preflight

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	domain "github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/workspace"
)

// --- AST fixture helpers ---

func refDoc(id string, blocks ...ast.Node) ast.Document {
	d := ast.NewEmptyDocument(id)
	d.Doc.Content = blocks
	return d
}

func refText(s string, marks ...ast.Mark) ast.Node {
	return ast.Node{Type: ast.NodeText, Text: s, Marks: marks}
}

func refPara(anchorID string, inline ...ast.Node) ast.Node {
	n := ast.Node{Type: ast.NodeParagraph, Content: inline}
	if anchorID != "" {
		n.Attrs = map[string]any{ast.AttrAnchorID: anchorID}
	}
	return n
}

func refBlock(typ, anchorID string, content ...ast.Node) ast.Node {
	return ast.Node{Type: typ, Attrs: map[string]any{ast.AttrAnchorID: anchorID}, Content: content}
}

func refImage(anchorID string) ast.Node {
	return ast.Node{Type: ast.NodeBookImage, Attrs: map[string]any{
		"assetPath": "assets/a.png", "caption": "cap", ast.AttrAnchorID: anchorID,
	}}
}

func refSpan(anchorID string) ast.Mark {
	return ast.Mark{Type: ast.MarkSemanticSpan, Attrs: map[string]any{ast.AttrAnchorID: anchorID}}
}

func refXRef(nodeID, anchorID string) ast.Mark {
	return ast.Mark{Type: ast.MarkCrossRef, Attrs: map[string]any{
		"targetNodeId": nodeID, "targetAnchorId": anchorID, "displayMode": "page-number",
	}}
}

func refFootnote(inline ...ast.Node) ast.Node {
	return ast.Node{Type: ast.NodeFootnote, Attrs: map[string]any{"id": "01J00000000000000000000FN1"}, Content: inline}
}

func refAnnotation(id string) ast.Node {
	return ast.Node{Type: ast.NodeAnnotationAnchor, Attrs: map[string]any{"id": id}}
}

func nodeFile(id string) string { return "nodes/" + id + ".ast.json" }

// refSummary renders diagnostics as "file|line:col|severity|message" for
// compact comparisons.
func refSummary(ds []PreFlightDiagnostic) []string {
	var out []string
	for _, d := range ds {
		if d.RuleCode != refRuleCode {
			out = append(out, "WRONG CODE "+d.RuleCode)
		}
		if d.Suggestion == "" {
			out = append(out, "MISSING SUGGESTION")
		}
		out = append(out, fmt.Sprintf("%s|%d:%d|%s|%s", d.FilePath, d.Line, d.Column, d.Severity, d.Message))
	}
	return out
}

func checkRef(t *testing.T, in Input, want []string) {
	t.Helper()
	got := refSummary(ReferenceRule{}.Check(in))
	if !reflect.DeepEqual(got, want) {
		t.Errorf("diagnostics mismatch\n got: %s\nwant: %s", strings.Join(got, "\n      "), strings.Join(want, "\n      "))
	}
}

const (
	nA = "01J0000000000000000000000A"
	nB = "01J0000000000000000000000B"
	nC = "01J0000000000000000000000C"
)

func TestReferenceRule_Code(t *testing.T) {
	if got := (ReferenceRule{}).Code(); got != "PF-REF-005" {
		t.Fatalf("Code() = %q", got)
	}
	var _ Rule = ReferenceRule{}
}

func TestReferenceRule_CleanUnitIsNil(t *testing.T) {
	docs := []ast.Document{
		refDoc(nA,
			refBlock(ast.NodeHeading, "intro", refText("Intro")),
			refPara("", refText("see "), refText("fig", refXRef(nB, "fig-1")), refText(" and "), refText("q", refXRef(nB, "quote"))),
		),
		refDoc(nB,
			refImage("fig-1"),
			refBlock(ast.NodeBlockquote, "quote", refPara("", refText("q"))),
			refBlock(ast.NodeSemanticContainer, "box", refPara("", refText("b"))),
			refPara("", refText("span", refSpan("sp")), refText("back", refXRef(nA, "intro"))),
		),
	}
	if got := (ReferenceRule{}).Check(Input{Docs: docs, ScopeNodeIDs: []string{nA, nB}}); got != nil {
		t.Fatalf("want nil, got %+v", got)
	}
	if got := (ReferenceRule{}).Check(Input{}); got != nil {
		t.Fatalf("empty input: want nil, got %+v", got)
	}
}

func TestReferenceRule_DuplicateAnchors(t *testing.T) {
	docs := []ast.Document{
		refDoc(nA, refPara("dup", refText("a"))),
		refDoc(nB, refImage("dup")),
		refDoc(nC, refPara("dup", refText("c"))),
	}

	t.Run("in scope across nodes => error at each definition", func(t *testing.T) {
		checkRef(t, Input{Docs: docs, ScopeNodeIDs: []string{nA, nB}}, []string{
			nodeFile(nA) + `|0:0|error|anchor "dup" at doc.content[0] is defined 2 times in this composition`,
			nodeFile(nB) + `|0:0|error|anchor "dup" at doc.content[0] is defined 2 times in this composition`,
		})
	})
	t.Run("whole project in scope counts all three", func(t *testing.T) {
		got := ReferenceRule{}.Check(Input{Docs: docs})
		if len(got) != 3 || !strings.Contains(got[0].Message, "defined 3 times") {
			t.Fatalf("got %+v", got)
		}
	})
	t.Run("duplicate only across an out-of-scope node => no error", func(t *testing.T) {
		checkRef(t, Input{Docs: docs, ScopeNodeIDs: []string{nA}}, nil)
	})
	t.Run("within one node: block and span", func(t *testing.T) {
		d := []ast.Document{refDoc(nA,
			refPara("x", refText("a")),
			refPara("", refText("b", refSpan("x"))),
		)}
		checkRef(t, Input{Docs: d}, []string{
			nodeFile(nA) + `|0:0|error|anchor "x" at doc.content[0] is defined 2 times in this composition`,
			nodeFile(nA) + `|0:0|error|anchor "x" at doc.content[1].content[0] is defined 2 times in this composition`,
		})
	})
	t.Run("span split over adjacent text nodes is one anchor", func(t *testing.T) {
		bold := ast.Mark{Type: ast.MarkBold}
		d := []ast.Document{refDoc(nA, refPara("", refText("a", refSpan("s")), refText("b", bold, refSpan("s"))))}
		checkRef(t, Input{Docs: d}, nil)
	})
	t.Run("same span id on non-adjacent siblings is a duplicate", func(t *testing.T) {
		d := []ast.Document{refDoc(nA, refPara("", refText("a", refSpan("s")), refText(" gap "), refText("b", refSpan("s"))))}
		got := ReferenceRule{}.Check(Input{Docs: d})
		if len(got) != 2 {
			t.Fatalf("want 2 errors, got %+v", got)
		}
	})
	t.Run("annotation anchor id never collides", func(t *testing.T) {
		d := []ast.Document{refDoc(nA, refPara("note-1", refText("a"), refAnnotation("note-1")))}
		checkRef(t, Input{Docs: d}, nil)
	})
}

func TestReferenceRule_CrossRefs(t *testing.T) {
	target := refDoc(nB, refPara("t", refText("target")))

	cases := []struct {
		name  string
		ref   ast.Mark
		scope []string
		want  []string
	}{
		{"resolved in scope", refXRef(nB, "t"), []string{nA, nB}, nil},
		{"target excluded => warning", refXRef(nB, "t"), []string{nA},
			[]string{nodeFile(nA) + `|0:0|warning|crossRef at doc.content[0].content[0] targets anchor "t" in node ` + nB + `: target excluded from this composition`}},
		{"missing anchor => error", refXRef(nB, "nope"), []string{nA, nB},
			[]string{nodeFile(nA) + `|0:0|error|crossRef at doc.content[0].content[0] targets anchor "nope" in node ` + nB + `, which is not found`}},
		{"missing anchor in excluded node => error, not warning", refXRef(nB, "nope"), []string{nA},
			[]string{nodeFile(nA) + `|0:0|error|crossRef at doc.content[0].content[0] targets anchor "nope" in node ` + nB + `, which is not found`}},
		{"unknown node => error", refXRef(nC, "t"), []string{nA, nB},
			[]string{nodeFile(nA) + `|0:0|error|crossRef at doc.content[0].content[0] targets anchor "t" in node ` + nC + `, which is not found`}},
		{"anchor exists but in another node => error", refXRef(nA, "t"), []string{nA, nB},
			[]string{nodeFile(nA) + `|0:0|error|crossRef at doc.content[0].content[0] targets anchor "t" in node ` + nA + `, which is not found`}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := refDoc(nA, refPara("", refText("ref", tc.ref)))
			checkRef(t, Input{Docs: []ast.Document{src, target}, ScopeNodeIDs: tc.scope}, tc.want)
		})
	}

	t.Run("references from out-of-scope nodes are not checked", func(t *testing.T) {
		broken := refDoc(nC, refPara("", refText("x", refXRef(nB, "nope"))))
		checkRef(t, Input{Docs: []ast.Document{broken, target}, ScopeNodeIDs: []string{nB}}, nil)
	})
	t.Run("crossRef split over adjacent text nodes is reported once", func(t *testing.T) {
		bold := ast.Mark{Type: ast.MarkBold}
		src := refDoc(nA, refPara("",
			refText("a", refXRef(nB, "nope")), refText("b", bold, refXRef(nB, "nope")),
			refText(" "), refText("c", refXRef(nB, "nope")),
		))
		got := ReferenceRule{}.Check(Input{Docs: []ast.Document{src, target}})
		if len(got) != 2 {
			t.Fatalf("want 2 errors (adjacent pair once + separate run), got %+v", got)
		}
		if !strings.Contains(got[1].Message, "doc.content[0].content[3]") {
			t.Fatalf("second diagnostic should be at content[3]: %q", got[1].Message)
		}
	})
	t.Run("annotation anchors are not targets", func(t *testing.T) {
		tgt := refDoc(nB, refPara("", refText("x"), refAnnotation("note-1")))
		src := refDoc(nA, refPara("", refText("ref", refXRef(nB, "note-1"))))
		checkRef(t, Input{Docs: []ast.Document{src, tgt}}, []string{
			nodeFile(nA) + `|0:0|error|crossRef at doc.content[0].content[0] targets anchor "note-1" in node ` + nB + `, which is not found`,
		})
	})
	t.Run("malformed crossRef attrs are left to AST validation", func(t *testing.T) {
		bad := ast.Mark{Type: ast.MarkCrossRef, Attrs: map[string]any{"targetNodeId": 7}}
		src := refDoc(nA, refPara("", refText("ref", bad)))
		checkRef(t, Input{Docs: []ast.Document{src}}, nil)
	})
}

func TestReferenceRule_FootnoteAnchors(t *testing.T) {
	// A span anchor inside a footnote body is a target, and a crossRef
	// inside a footnote is checked with its footnote path.
	tgt := refDoc(nB, refPara("", refText("body"), refFootnote(refText("fn", refSpan("fn-anchor")))))
	src := refDoc(nA, refPara("",
		refText("ok", refXRef(nB, "fn-anchor")),
		refFootnote(refText("bad", refXRef(nB, "gone"))),
	))
	checkRef(t, Input{Docs: []ast.Document{src, tgt}}, []string{
		nodeFile(nA) + `|0:0|error|crossRef at doc.content[0].content[1].content[0] targets anchor "gone" in node ` + nB + `, which is not found`,
	})

	t.Run("footnote span anchor duplicates a block anchor", func(t *testing.T) {
		d := refDoc(nA, refPara("x", refText("a"), refFootnote(refText("f", refSpan("x")))))
		checkRef(t, Input{Docs: []ast.Document{d}}, []string{
			nodeFile(nA) + `|0:0|error|anchor "x" at doc.content[0] is defined 2 times in this composition`,
			nodeFile(nA) + `|0:0|error|anchor "x" at doc.content[0].content[1].content[0] is defined 2 times in this composition`,
		})
	})
}

// TestReferenceRule_SplitVsMerged covers the cross-unit decision: in
// split_per_node each unit is checked alone, so a reference into another
// unit is excluded; merged, the same project is clean.
func TestReferenceRule_SplitVsMerged(t *testing.T) {
	ch1 := refDoc(nA, refPara("c1", refText("one ", refXRef(nC, "c2"))))
	ch1b := refDoc(nB, refPara("", refText("child of one", refXRef(nA, "c1"))))
	ch2 := refDoc(nC, refPara("c2", refText("two")))
	docs := []ast.Document{ch1, ch1b, ch2}

	t.Run("merged", func(t *testing.T) {
		checkRef(t, Input{Docs: docs, ScopeNodeIDs: []string{nA, nB, nC}}, nil)
	})
	t.Run("split unit 1 (A with child B)", func(t *testing.T) {
		checkRef(t, Input{Docs: docs, ScopeNodeIDs: []string{nA, nB}}, []string{
			nodeFile(nA) + `|0:0|warning|crossRef at doc.content[0].content[0] targets anchor "c2" in node ` + nC + `: target excluded from this composition`,
		})
	})
	t.Run("split unit 2 (C)", func(t *testing.T) {
		checkRef(t, Input{Docs: docs, ScopeNodeIDs: []string{nC}}, nil)
	})
	t.Run("same anchor id in two units is unique per unit", func(t *testing.T) {
		d := []ast.Document{refDoc(nA, refPara("same")), refDoc(nC, refPara("same"))}
		checkRef(t, Input{Docs: d, ScopeNodeIDs: []string{nA}}, nil)
		checkRef(t, Input{Docs: d, ScopeNodeIDs: []string{nC}}, nil)
		if got := (ReferenceRule{}).Check(Input{Docs: d, ScopeNodeIDs: []string{nA, nC}}); len(got) != 2 {
			t.Fatalf("merged: want 2 duplicate errors, got %+v", got)
		}
	})
	t.Run("empty scope checks nothing", func(t *testing.T) {
		checkRef(t, Input{Docs: docs, ScopeNodeIDs: []string{}}, nil)
	})
}

func TestReferenceRule_TeXLabels(t *testing.T) {
	docs := []ast.Document{
		refDoc(nA, refPara("ast-a", refText("a"))),
		refDoc(nB, refPara("ast-b", refText("b"))),
	}
	in := func(src string) Input {
		return Input{FilePath: "preambles/custom.tex", Source: src, Docs: docs, ScopeNodeIDs: []string{nA}}
	}
	const f = "preambles/custom.tex"

	cases := []struct {
		name string
		src  string
		want []string
	}{
		{"label and refs resolve", `\label{tl}\ref{tl} \pageref{ast-a} \ref*{tl}`, nil},
		{"duplicate label", "\\label{x}\n\\label{x}", []string{
			f + `|1:1|error|\label{x} is defined 2 times in this composition`,
			f + `|2:1|error|\label{x} is defined 2 times in this composition`,
		}},
		{"label collides with AST anchor", `\label{ast-a}`, []string{
			nodeFile(nA) + `|0:0|error|anchor "ast-a" at doc.content[0] is defined 2 times in this composition`,
			f + `|1:1|error|\label{ast-a} is defined 2 times in this composition`,
		}},
		{"label equal to excluded anchor is fine", `\label{ast-b}`, nil},
		{"missing ref and pageref", "\\ref{nope}\n  \\pageref {gone}", []string{
			f + `|1:1|error|\ref{nope} targets a label that is not found`,
			f + `|2:3|error|\pageref{gone} targets a label that is not found`,
		}},
		{"ref to excluded AST anchor", `\pageref{ast-b}`, []string{
			f + `|1:1|warning|\pageref{ast-b}: target excluded from this composition`,
		}},
		{"comments and verbatim are ignored", "% \\ref{nope}\n\\verb|\\ref{nope}|\n\\begin{verbatim}\\label{x}\\label{x}\\end{verbatim}", nil},
		{"non-literal and parameter args are skipped", `\newcommand\r[1]{\ref{#1}}\ref{\foo}\label{\x}\ref`, nil},
		{"unrelated commands", `\refstepcounter{x}\labelitemi \cref{nope}`, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { checkRef(t, in(tc.src), tc.want) })
	}
}

// TestReferenceRule_Deterministic shuffles Docs and ScopeNodeIDs and runs the
// rule repeatedly: the output must not change.
func TestReferenceRule_Deterministic(t *testing.T) {
	docs := []ast.Document{
		refDoc(nA, refPara("d", refText("x", refXRef(nB, "nope"))), refPara("", refText("y", refXRef(nC, "c")))),
		refDoc(nB, refPara("d"), refPara("", refText("z", refXRef(nA, "gone")))),
		refDoc(nC, refPara("c")),
	}
	src := "\\ref{missing}\n\\label{d}"
	base := ReferenceRule{}.Check(Input{FilePath: "p.tex", Source: src, Docs: docs, ScopeNodeIDs: []string{nA, nB}})
	if len(base) != 7 {
		t.Fatalf("want 7 diagnostics, got %d: %v", len(base), refSummary(base))
	}
	// FilePath order: nodes/...A, nodes/...B, p.tex.
	if base[0].FilePath != nodeFile(nA) || base[len(base)-1].FilePath != "p.tex" {
		t.Fatalf("not sorted by file: %v", refSummary(base))
	}
	perms := [][]int{{2, 1, 0}, {1, 0, 2}, {0, 2, 1}}
	for i := 0; i < 20; i++ {
		p := perms[i%len(perms)]
		shuffled := []ast.Document{docs[p[0]], docs[p[1]], docs[p[2]]}
		scope := []string{nB, nA}
		if i%2 == 0 {
			scope = []string{nA, nB}
		}
		got := ReferenceRule{}.Check(Input{FilePath: "p.tex", Source: src, Docs: shuffled, ScopeNodeIDs: scope})
		if !reflect.DeepEqual(got, base) {
			t.Fatalf("run %d differs:\n got %v\nwant %v", i, refSummary(got), refSummary(base))
		}
	}
}

func TestReferenceRule_RepeatedDocIsReadOnce(t *testing.T) {
	d := refDoc(nA, refPara("x"))
	other := refDoc(nA, refPara("y")) // same NodeID: ignored
	checkRef(t, Input{Docs: []ast.Document{d, d, other}}, nil)
	src := refDoc(nB, refPara("", refText("r", refXRef(nA, "y"))))
	if got := (ReferenceRule{}).Check(Input{Docs: []ast.Document{d, other, src}}); len(got) != 1 || got[0].Severity != SeverityError {
		t.Fatalf("second copy of a node must not add anchors: %+v", got)
	}
}

// TestReferenceRule_AnchorWalkMatchesAnchorIndex guards the copy of the
// anchor semantics (Option A): on a fixture project the rule's anchor walk
// must find exactly the anchors workspace.BuildAnchorIndex finds, in the
// same order.
func TestReferenceRule_AnchorWalkMatchesAnchorIndex(t *testing.T) {
	bold := ast.Mark{Type: ast.MarkBold}
	docs := []ast.Document{
		refDoc(nA,
			refBlock(ast.NodeHeading, "h1", refText("Title", refSpan("in-heading"))),
			refPara("p1",
				refText("a", refSpan("s1")), refText("b", bold, refSpan("s1")), // split span: once
				refText(" "), refText("c", refSpan("s1")), // separate run: again
				refAnnotation("ann-1"), // not an anchor
				refFootnote(refText("f", refSpan("fn-1")), refText("g", refSpan("fn-1"))),
			),
			refBlock(ast.NodeBlockquote, "bq", refPara("bq-p", refText("q"))),
			refBlock(ast.NodeSemanticContainer, "box", refPara("", refText("x", refSpan("box-span")))),
			ast.Node{Type: ast.NodeBulletList, Content: []ast.Node{{Type: ast.NodeListItem, Content: []ast.Node{refPara("li", refText("i"))}}}},
		),
		refDoc(nB,
			refImage("img"),
			refPara("", refText("plain")),
			ast.Node{Type: ast.NodeTable, Content: []ast.Node{{Type: ast.NodeTableRow, Content: []ast.Node{
				{Type: ast.NodeTableCell, Content: []ast.Node{refPara("cell", refText("c", refSpan("cell-span")))}},
			}}}},
		),
		refDoc(nC, refPara("p1"), refPara("", refText("no anchors"))),
	}

	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "nodes"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, d := range docs {
		data, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "nodes", d.NodeID+".ast.json"), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	m := domain.ProjectManifest{Tree: []domain.NodeItem{
		{ID: nA, Title: "A", Slug: "a", HasContent: true, Children: []domain.NodeItem{{ID: nB, Title: "B", Slug: "b", HasContent: true}}},
		{ID: nC, Title: "C", Slug: "c", HasContent: true},
	}}
	fsys, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fsys.Close() })
	idx, err := workspace.BuildAnchorIndex(m, workspace.NewDocStore(fsys, workspace.NewNodeLockRegistry(), nil))
	if err != nil {
		t.Fatalf("BuildAnchorIndex: %v", err)
	}

	var want []string
	for _, a := range idx.All() {
		want = append(want, a.NodeID+"/"+a.AnchorID)
	}
	var got []string
	for _, id := range []string{nA, nB, nC} { // DFS order of the tree
		i := slices.IndexFunc(docs, func(d ast.Document) bool { return d.NodeID == id })
		anchors, _ := refWalk(docs[i].Doc)
		for _, a := range anchors {
			got = append(got, id+"/"+a.id)
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("anchor walk drifted from AnchorIndex\n rule: %v\nindex: %v", got, want)
	}
	if len(want) < 12 {
		t.Fatalf("fixture too small to be meaningful: %v", want)
	}
}
