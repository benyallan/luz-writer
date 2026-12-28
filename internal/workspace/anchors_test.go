package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	"github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/platform/ids"
)

// writeNodeDoc writes doc to nodes/<doc.NodeID>.ast.json without validation, so fixtures can hold
// states the validator would reject (such as a duplicate anchor inside one node).
func writeNodeDoc(t *testing.T, root string, doc ast.NodeDocument) {
	t.Helper()
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal %s: %v", doc.NodeID, err)
	}
	if err := os.MkdirAll(filepath.Join(root, "nodes"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dsNodeFile(root, doc.NodeID), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func docOf(id string, blocks ...ast.Node) ast.NodeDocument {
	doc := ast.NewEmptyDocument(id)
	doc.Doc.Content = blocks
	return doc
}

func txt(s string, marks ...ast.Mark) ast.Node {
	return ast.Node{Type: ast.NodeText, Text: s, Marks: marks}
}

func para(attrs map[string]any, inline ...ast.Node) ast.Node {
	return ast.Node{Type: ast.NodeParagraph, Attrs: attrs, Content: inline}
}

func spanMark(anchorID string, extra ...string) ast.Mark {
	attrs := map[string]any{ast.AttrAnchorID: anchorID}
	if len(extra) > 0 {
		attrs[ast.AttrRole] = extra[0]
	}
	return ast.Mark{Type: ast.MarkSemanticSpan, Attrs: attrs}
}

func image(anchorID, caption string) ast.Node {
	return ast.Node{Type: ast.NodeBookImage, Attrs: map[string]any{
		"assetPath": "assets/fig.png", "caption": caption, "widthPercent": 50, ast.AttrAnchorID: anchorID,
	}}
}

func item(id, title string, hasContent bool, children ...workspace.NodeItem) workspace.NodeItem {
	return workspace.NodeItem{ID: id, Title: title, Slug: strings.ToLower(title), HasContent: hasContent, Children: children}
}

func ids4() (a, b, c, d string) { return ids.New(), ids.New(), ids.New(), ids.New() }

// TestAnchorIndex_AllInDFSAndDocumentOrder covers the checklist fixture: anchors in blocks, spans
// and images across three content nodes, nested in the tree, returned in DFS then document order.
func TestAnchorIndex_AllInDFSAndDocumentOrder(t *testing.T) {
	docs, _, root := newTestDocStore(t, nil)
	partID, ch1, ch2, ch3 := ids4()

	// Tree: Part (no content) > [Ch1 > [Ch2]], Ch3. DFS content order: Ch1, Ch2, Ch3.
	m := workspace.ProjectManifest{Tree: []workspace.NodeItem{
		item(partID, "Part", false, item(ch1, "One", true, item(ch2, "Two", true))),
		item(ch3, "Three", true),
	}}

	writeNodeDoc(t, root, docOf(ch3,
		para(nil, txt("Before "), txt("spanned", spanMark("c3-span", "aside")), txt(" after.")),
	))
	writeNodeDoc(t, root, docOf(ch1,
		ast.Node{Type: ast.NodeHeading, Attrs: map[string]any{"level": 1, ast.AttrRole: ast.RoleChapter, ast.AttrAnchorID: "ch1"},
			Content: []ast.Node{txt("Chapter One")}},
		para(nil, txt("plain, no anchor")),
		image("fig-1", "A figure caption"),
	))
	writeNodeDoc(t, root, docOf(ch2,
		ast.Node{Type: ast.NodeBlockquote, Attrs: map[string]any{ast.AttrAnchorID: "quote"}, Content: []ast.Node{
			para(nil, txt("First line"), ast.Node{Type: ast.NodeHardBreak}, txt("second")),
			para(nil, txt("Next para"), ast.Node{Type: ast.NodeFootnote, Attrs: map[string]any{"id": ids.New()},
				Content: []ast.Node{txt("note "), txt("body", spanMark("fn-span"))}}),
		}},
		// Annotation anchors are not cross-ref anchors (D-31).
		para(nil, txt("x"), ast.Node{Type: ast.NodeAnnotationAnchor, Attrs: map[string]any{"id": "ann-1"}}, txt("y")),
	))

	idx, err := BuildAnchorIndex(m, docs)
	if err != nil {
		t.Fatalf("BuildAnchorIndex: %v", err)
	}
	want := []AnchorSummary{
		{NodeID: ch1, NodeTitle: "One", AnchorID: "ch1", PreviewText: "Chapter One", Role: ast.RoleChapter},
		{NodeID: ch1, NodeTitle: "One", AnchorID: "fig-1", PreviewText: "A figure caption", Role: ast.RoleNone},
		{NodeID: ch2, NodeTitle: "Two", AnchorID: "quote", PreviewText: "First line second Next para", Role: ast.RoleNone},
		{NodeID: ch2, NodeTitle: "Two", AnchorID: "fn-span", PreviewText: "note body", Role: ast.RoleNone},
		{NodeID: ch3, NodeTitle: "Three", AnchorID: "c3-span", PreviewText: "Before spanned after.", Role: "aside"},
	}
	if got := idx.All(); !reflect.DeepEqual(got, want) {
		t.Fatalf("All() =\n%+v\nwant\n%+v", got, want)
	}
	if d := idx.Duplicates(); len(d) != 0 {
		t.Fatalf("Duplicates() = %v, want none", d)
	}

	// All returns a copy.
	got := idx.All()
	got[0].AnchorID = "mutated"
	if idx.All()[0].AnchorID != "ch1" {
		t.Fatal("All() exposes internal state")
	}
}

// LW-144: the anchors of a footnote come where the footnote is, between those of the text around it.
func TestAnchorIndex_FootnoteAnchorsInDocumentOrder(t *testing.T) {
	docs, _, root := newTestDocStore(t, nil)
	id := ids.New()
	footnote := func(content ...ast.Node) ast.Node {
		return ast.Node{Type: ast.NodeFootnote, Attrs: map[string]any{"id": ids.New()}, Content: content}
	}
	writeNodeDoc(t, root, docOf(id,
		ast.Node{Type: ast.NodeBlockquote, Attrs: map[string]any{ast.AttrAnchorID: "q"}, Content: []ast.Node{
			para(map[string]any{ast.AttrAnchorID: "p"},
				txt("a", spanMark("s1")), footnote(txt("n", spanMark("f1")), txt(" "), txt("m", spanMark("f2"))),
				txt("b", spanMark("s2")), footnote(txt("o", spanMark("f3"))), txt("c", spanMark("s3"))),
		}},
		para(nil, txt("d", spanMark("last"))),
	))
	idx, err := BuildAnchorIndex(workspace.ProjectManifest{Tree: []workspace.NodeItem{item(id, "N", true)}}, docs)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, a := range idx.All() {
		got = append(got, a.AnchorID+"="+a.PreviewText)
	}
	want := []string{"q=abc", "p=abc", "s1=abc", "f1=n m", "f2=n m", "s2=abc", "f3=o", "s3=abc", "last=d"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("All() = %v, want %v", got, want)
	}
}

func TestPlainText_Spaces(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"  a \t\n b\u2003\u2009c ": "a b c",
		"p.\u00a012":               "p.\u00a012",
		"quoi\u202f? 10\u00a0%":    "quoi\u202f? 10\u00a0%",
		"\u00a0a\u202f":            "a",
		"\u00a0 \u202f":            "",
	} {
		if got := plainText(para(nil, txt(in))); got != want {
			t.Errorf("plainText(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAnchorIndex_SplitSpanIsOneAnchor(t *testing.T) {
	docs, _, root := newTestDocStore(t, nil)
	id := ids.New()
	writeNodeDoc(t, root, docOf(id, para(nil,
		txt("ab", spanMark("s")),
		txt("cd", spanMark("s"), ast.Mark{Type: ast.MarkBold}),
		txt(" gap "),
		txt("ef", spanMark("s")), // not adjacent: a second definition
	)))
	idx, err := BuildAnchorIndex(workspace.ProjectManifest{Tree: []workspace.NodeItem{item(id, "N", true)}}, docs)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(idx.All()); n != 2 {
		t.Fatalf("len(All()) = %d, want 2: %+v", n, idx.All())
	}
	if n := len(idx.Duplicates()["s"]); n != 2 {
		t.Fatalf("Duplicates()[s] has %d entries, want 2", n)
	}
}

func TestAnchorIndex_PreviewIs80RunesOfMultiByteText(t *testing.T) {
	docs, _, root := newTestDocStore(t, nil)
	id := ids.New()
	long := strings.Repeat("ação😀", 30) // 150 runes, multi-byte and 4-byte runes
	short := "Coração"
	writeNodeDoc(t, root, docOf(id,
		para(map[string]any{ast.AttrAnchorID: "long"}, txt(long)),
		para(map[string]any{ast.AttrAnchorID: "short"}, txt(short)),
	))
	idx, err := BuildAnchorIndex(workspace.ProjectManifest{Tree: []workspace.NodeItem{item(id, "N", true)}}, docs)
	if err != nil {
		t.Fatal(err)
	}
	all := idx.All()
	p := all[0].PreviewText
	if utf8.RuneCountInString(p) != 80 || !utf8.ValidString(p) || p != string([]rune(long)[:80]) {
		t.Fatalf("preview = %q (%d runes), want first 80 runes of the block text", p, utf8.RuneCountInString(p))
	}
	if all[1].PreviewText != short {
		t.Fatalf("short preview = %q, want %q", all[1].PreviewText, short)
	}
	if r := idx.Resolve(id, "long"); r.Snippet != p {
		t.Fatalf("Resolve snippet = %q, want the preview", r.Snippet)
	}
}

func TestAnchorIndex_DuplicatesAcrossAndWithinNodes(t *testing.T) {
	docs, _, root := newTestDocStore(t, nil)
	a, b, _, _ := ids4()
	writeNodeDoc(t, root, docOf(a,
		para(map[string]any{ast.AttrAnchorID: "dup"}, txt("first")),
		para(map[string]any{ast.AttrAnchorID: "same-node"}, txt("x")),
		image("same-node", "y"),
		para(map[string]any{ast.AttrAnchorID: "unique"}, txt("z")),
	))
	writeNodeDoc(t, root, docOf(b, para(nil, txt("second", spanMark("dup")))))
	m := workspace.ProjectManifest{Tree: []workspace.NodeItem{item(a, "A", true), item(b, "B", true)}}

	idx, err := BuildAnchorIndex(m, docs)
	if err != nil {
		t.Fatal(err)
	}
	d := idx.Duplicates()
	if len(d) != 2 {
		t.Fatalf("Duplicates() keys = %v, want dup and same-node", d)
	}
	wantDup := []AnchorSummary{
		{NodeID: a, NodeTitle: "A", AnchorID: "dup", PreviewText: "first", Role: ast.RoleNone},
		{NodeID: b, NodeTitle: "B", AnchorID: "dup", PreviewText: "second", Role: ast.RoleNone},
	}
	if !reflect.DeepEqual(d["dup"], wantDup) {
		t.Fatalf("Duplicates()[dup] = %+v, want %+v", d["dup"], wantDup)
	}
	if got := d["same-node"]; len(got) != 2 || got[0].PreviewText != "x" || got[1].PreviewText != "y" {
		t.Fatalf("Duplicates()[same-node] = %+v", got)
	}
	// Within one node the first definition in document order wins.
	if r := idx.Resolve(a, "same-node"); !r.Exists || r.Snippet != "x" {
		t.Fatalf("Resolve(a, same-node) = %+v", r)
	}
	// The returned map is a copy.
	d["dup"][0].AnchorID = "mutated"
	delete(d, "same-node")
	if again := idx.Duplicates(); again["dup"][0].AnchorID != "dup" || len(again) != 2 {
		t.Fatal("Duplicates() exposes internal state")
	}
}

func TestAnchorIndex_Resolve(t *testing.T) {
	docs, _, root := newTestDocStore(t, nil)
	a, b, unknown, _ := ids4()
	writeNodeDoc(t, root, docOf(a, para(map[string]any{ast.AttrAnchorID: "target"}, txt("Target text"))))
	writeNodeDoc(t, root, docOf(b, para(nil, txt("nothing"))))
	m := workspace.ProjectManifest{Tree: []workspace.NodeItem{item(a, "Alpha", true), item(b, "Beta", true)}}
	idx, err := BuildAnchorIndex(m, docs)
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name           string
		node, anchorID string
		want           CrossRefTarget
	}{
		{"hit", a, "target", CrossRefTarget{Exists: true, NodeID: a, NodeTitle: "Alpha", AnchorID: "target", Snippet: "Target text"}},
		{"missing anchor", a, "nope", CrossRefTarget{NodeID: a, NodeTitle: "Alpha", AnchorID: "nope"}},
		{"anchor in another node", b, "target", CrossRefTarget{NodeID: b, NodeTitle: "Beta", AnchorID: "target"}},
		{"missing node", unknown, "target", CrossRefTarget{NodeID: unknown, AnchorID: "target"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := idx.Resolve(tc.node, tc.anchorID); got != tc.want {
				t.Fatalf("Resolve(%s, %s) = %+v, want %+v", tc.node, tc.anchorID, got, tc.want)
			}
		})
	}
}

func TestAnchorIndex_SkipsNodesWithoutContent(t *testing.T) {
	docs, _, root := newTestDocStore(t, nil)
	folder, leaf, _, _ := ids4()
	// The folder has no file at all; if it were scanned the build would fail.
	writeNodeDoc(t, root, docOf(leaf, para(map[string]any{ast.AttrAnchorID: "leaf"}, txt("t"))))
	m := workspace.ProjectManifest{Tree: []workspace.NodeItem{item(folder, "Folder", false, item(leaf, "Leaf", true))}}
	idx, err := BuildAnchorIndex(m, docs)
	if err != nil {
		t.Fatal(err)
	}
	if all := idx.All(); len(all) != 1 || all[0].NodeID != leaf {
		t.Fatalf("All() = %+v", all)
	}
}

func TestAnchorIndex_BuildErrors(t *testing.T) {
	docs, locks, root := newTestDocStore(t, nil)
	ok, missing, corrupt, other := ids4()
	writeNodeDoc(t, root, docOf(ok, para(nil, txt("ok"))))
	if err := os.WriteFile(dsNodeFile(root, corrupt), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	mismatch := ids.New()
	writeNodeDoc(t, root, docOf(other, para(nil, txt("x"))))
	if err := os.Rename(dsNodeFile(root, other), dsNodeFile(root, mismatch)); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name string
		node string
		want error
	}{
		{"missing node file", missing, ErrNodeFileMissing},
		{"corrupt node file", corrupt, ErrNodeFileCorrupt},
		{"nodeId mismatch", mismatch, ErrNodeIDMismatch},
		{"invalid node id", "../evil", ErrInvalidNodeID},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := workspace.ProjectManifest{Tree: []workspace.NodeItem{item(ok, "OK", true), item(tc.node, "Bad", true)}}
			idx, err := BuildAnchorIndex(m, docs)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if idx != nil {
				t.Fatal("index returned with an error")
			}
		})
	}
	// Locks are released (a writer can take them) and the missing node's entry is forgotten.
	locks.Lock(ok)()
	locks.Lock(corrupt)()
	locks.Forget(ok)
	locks.Forget(corrupt)
	locks.Forget(mismatch)
	if n := locks.entryCount(); n != 0 {
		t.Fatalf("lock registry holds %d entries after build errors, want 0", n)
	}

	if _, err := BuildAnchorIndex(workspace.ProjectManifest{}, nil); err == nil {
		t.Fatal("nil DocStore accepted")
	}
}

func TestAnchorIndex_EmptyProject(t *testing.T) {
	docs, _, _ := newTestDocStore(t, nil)
	idx, err := BuildAnchorIndex(workspace.ProjectManifest{}, docs)
	if err != nil {
		t.Fatal(err)
	}
	if len(idx.All()) != 0 || len(idx.Duplicates()) != 0 {
		t.Fatal("empty project has anchors")
	}
	if r := idx.Resolve("X", "y"); r.Exists {
		t.Fatal("Resolve hit on empty index")
	}
}

// TestAnchorIndex_ConcurrentBuildAndSave builds indexes while other goroutines save the same
// nodes. Run with -race. Every index must be a consistent snapshot: each node holds exactly one
// anchor whose generation matches its preview text, because Save rewrites both in one file.
func TestAnchorIndex_ConcurrentBuildAndSave(t *testing.T) {
	docs, _, _ := newTestDocStore(t, nil)
	const nodes, saves, builders = 6, 40, 4

	var tree []workspace.NodeItem
	nodeIDs := make([]string, nodes)
	for i := range nodeIDs {
		nodeIDs[i] = ids.New()
		tree = append(tree, item(nodeIDs[i], fmt.Sprintf("N%d", i), true))
	}
	m := workspace.ProjectManifest{Tree: tree}

	save := func(node, gen int) error {
		doc := docOf(nodeIDs[node], para(map[string]any{ast.AttrAnchorID: fmt.Sprintf("n%d-g%d", node, gen)},
			txt(fmt.Sprintf("gen %d", gen))))
		_, err := docs.Save(doc)
		return err
	}
	for i := range nodeIDs {
		if err := save(i, 0); err != nil {
			t.Fatal(err)
		}
	}

	var wg sync.WaitGroup
	errc := make(chan error, nodes+builders)
	for i := range nodeIDs {
		wg.Add(1)
		go func(node int) {
			defer wg.Done()
			for g := 1; g <= saves; g++ {
				if err := save(node, g); err != nil {
					errc <- err
					return
				}
			}
		}(i)
	}
	for range builders {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range saves {
				idx, err := BuildAnchorIndex(m, docs)
				if err != nil {
					errc <- err
					return
				}
				all := idx.All()
				if len(all) != nodes {
					errc <- fmt.Errorf("index has %d anchors, want %d", len(all), nodes)
					return
				}
				for i, a := range all {
					var node, gen int
					if _, err := fmt.Sscanf(a.AnchorID, "n%d-g%d", &node, &gen); err != nil || node != i ||
						a.NodeID != nodeIDs[i] || a.PreviewText != fmt.Sprintf("gen %d", gen) {
						errc <- fmt.Errorf("inconsistent anchor %d: %+v", i, a)
						return
					}
				}
			}
		}()
	}
	wg.Wait()
	close(errc)
	for err := range errc {
		t.Error(err)
	}
}
