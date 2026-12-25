package ast_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"testing"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	"github.com/benyallan/luz-writer/internal/domain/workspace"
)

const fixture = "spec02_example.ast.json"

func readFixture(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", fixture))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func decodeFixture(t *testing.T) ast.NodeDocument {
	t.Helper()
	var d ast.NodeDocument
	if err := json.Unmarshal(readFixture(t), &d); err != nil {
		t.Fatalf("unmarshal fixture: %v", err)
	}
	return d
}

// generic decodes JSON into a generic tree with lossless numbers.
func generic(t *testing.T, b []byte) any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("generic decode: %v", err)
	}
	return v
}

func TestNodeDocument_Spec02ExampleRoundTrip_SemanticallyIdentical(t *testing.T) {
	t.Parallel()
	src := readFixture(t)
	d := decodeFixture(t)
	out, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if want, got := generic(t, src), generic(t, out); !reflect.DeepEqual(want, got) {
		t.Fatalf("round trip changed document\nwant: %v\n got: %v", want, got)
	}

	// Second round trip is byte-identical (deterministic output).
	var d2 ast.NodeDocument
	if err := json.Unmarshal(out, &d2); err != nil {
		t.Fatal(err)
	}
	out2, err := json.Marshal(d2)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out, out2) {
		t.Fatalf("second round trip not byte-identical\n1: %s\n2: %s", out, out2)
	}
}

func TestNodeDocument_FixtureDecodesExpectedValues(t *testing.T) {
	t.Parallel()
	d := decodeFixture(t)
	if d.SchemaVersion != ast.SchemaVersion || d.NodeID != "01JXXXXXXXXXXXXXXXXXXXXX02" || d.Doc.Type != ast.NodeDoc {
		t.Fatalf("header mismatch: %+v", d)
	}
	if got := d.PluginData.Namespace("com.example.unknown")["flag"]; got != true {
		t.Fatalf("doc pluginData flag = %v", got)
	}

	wantAnn := ast.Annotation{
		ID: "01JXXXXXXXXXXXXXXXXXXXANN1", Layer: "work-notes", AnchorID: "01JXXXXXXXXXXXXXXXXXXXM01",
		AuthorType: ast.AuthorTypeUser, AuthorID: "local-user", Kind: ast.KindComment,
		Body: "Revisar fluidez deste parágrafo na segunda leitura.", Resolved: false,
		PluginData: workspace.PluginDataMap{"com.example.review": {"score": "12345678901234567890"}},
	}
	if len(d.Annotations) != 1 || !reflect.DeepEqual(d.Annotations[0], wantAnn) {
		t.Fatalf("annotation = %+v", d.Annotations)
	}

	p2 := d.Doc.Content[1]
	if got := p2.Attrs["futureCoreKey"]; !reflect.DeepEqual(got, map[string]any{
		"nested": []any{json.Number("1"), json.Number("2.5"), "x", nil, true},
	}) {
		t.Fatalf("unknown attr = %#v", got)
	}
	big := p2.Attrs["pluginData"].(map[string]any)["com.example.unknown"].(map[string]any)["bigInt"]
	if big != "9007199254740993" { // a string: beyond 2^53 (D-47)
		t.Fatalf("bigInt = %#v", big)
	}

	fn := p2.Content[2]
	if fn.Type != ast.NodeFootnote || fn.Attrs["id"] != "01JXXXXXXXXXXXXXXXXXXXFN01" || len(fn.Content) != 3 {
		t.Fatalf("footnote = %+v", fn)
	}
	if m := fn.Content[1].Marks; len(m) != 1 || m[0].Type != ast.MarkItalic || m[0].Attrs != nil {
		t.Fatalf("footnote marks = %+v", m)
	}
	cr := p2.Content[4].Marks[2]
	if cr.Type != ast.MarkCrossRef || cr.Attrs["displayMode"] != "selection" {
		t.Fatalf("crossRef mark = %+v", cr)
	}
}

func TestNodeDocument_FixtureUsesOnlyClosedSchema(t *testing.T) {
	t.Parallel()
	d := decodeFixture(t)
	seen := map[string]bool{}
	ast.Walk(d.Doc, func(_ []int, n ast.Node) bool {
		if !ast.IsNodeType(n.Type) {
			t.Errorf("unexpected node type %q", n.Type)
		}
		seen[n.Type] = true
		for _, m := range n.Marks {
			if !ast.IsMarkType(m.Type) {
				t.Errorf("unexpected mark type %q", m.Type)
			}
		}
		return true
	})
	for _, want := range []string{ast.NodeFootnote, ast.NodeAnnotationAnchor, ast.NodeHardBreak, ast.NodeTableHeader} {
		if !seen[want] {
			t.Errorf("fixture does not exercise %q", want)
		}
	}
}

func TestNodeDocument_NilCollectionsSerialiseAsEmpty(t *testing.T) {
	t.Parallel()
	d := ast.NodeDocument{
		SchemaVersion: ast.SchemaVersion, NodeID: "N",
		Doc:         ast.Node{Type: ast.NodeDoc},
		Annotations: []ast.Annotation{{ID: "A"}},
	}
	out, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"schemaVersion":"1.0.0","nodeId":"N","doc":{"type":"doc"},"annotations":[{"id":"A","layer":"","anchorId":"","authorType":"","authorId":"","kind":"","body":"","resolved":false,"pluginData":{}}],"pluginData":{}}`
	if string(out) != want {
		t.Fatalf("got  %s\nwant %s", out, want)
	}

	d.Annotations = nil
	out, err = json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"schemaVersion":"1.0.0","nodeId":"N","doc":{"type":"doc"},"annotations":[],"pluginData":{}}`; string(out) != want {
		t.Fatalf("got  %s\nwant %s", out, want)
	}
}

func TestNodeDocument_UnmarshalErrors(t *testing.T) {
	t.Parallel()
	for name, in := range map[string]string{
		"malformed":      `{"schemaVersion":`,
		"trailing data":  `{"schemaVersion":"1.0.0"} {}`,
		"wrong doc type": `{"doc":[]}`,
		"bad pluginData": `{"pluginData":{"ns":1}}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var d ast.NodeDocument
			if err := json.Unmarshal([]byte(in), &d); err == nil {
				t.Fatalf("expected error for %s", in)
			}
		})
	}
}

func TestNewEmptyDocument(t *testing.T) {
	t.Parallel()
	d := ast.NewEmptyDocument("01JNODE")
	out, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"schemaVersion":"1.0.0","nodeId":"01JNODE","doc":{"type":"doc","content":[{"type":"paragraph"}]},"annotations":[],"pluginData":{}}`
	if string(out) != want {
		t.Fatalf("got  %s\nwant %s", out, want)
	}
	var back ast.NodeDocument
	if err := json.Unmarshal(out, &back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back, d) {
		t.Fatalf("empty document round trip: %+v != %+v", back, d)
	}
	// Each call returns an independent document.
	d.Doc.Content[0].Type = ast.NodeHeading
	if ast.NewEmptyDocument("x").Doc.Content[0].Type != ast.NodeParagraph {
		t.Fatal("NewEmptyDocument shares state between calls")
	}
}

func ptr(s string) *string { return &s }

func TestParseBlockAttrs(t *testing.T) {
	t.Parallel()
	defaults := ast.BlockAttrs{Role: "none", TocLevel: 1, TextAlign: "inherit"}
	tests := []struct {
		name  string
		attrs map[string]any
		want  ast.BlockAttrs
	}{
		{name: "nil attrs uses defaults", attrs: nil, want: defaults},
		{name: "empty attrs uses defaults", attrs: map[string]any{}, want: defaults},
		{
			name: "all null uses defaults",
			attrs: map[string]any{
				"role": nil, "includeInToc": nil, "tocLevel": nil, "tocTitle": nil,
				"anchorId": nil, "textColor": nil, "textAlign": nil, "pluginData": nil,
			},
			want: defaults,
		},
		{
			name: "all seven core keys and pluginData present",
			attrs: map[string]any{
				"role": "section", "includeInToc": true, "tocLevel": json.Number("3"),
				"tocTitle": "Short", "anchorId": "sec-1", "textColor": "#FF0000", "textAlign": "center",
				"pluginData": map[string]any{"com.example.p": map[string]any{"k": "v"}},
				"unknown":    "ignored",
			},
			want: ast.BlockAttrs{
				Role: "section", IncludeInToc: true, TocLevel: 3,
				TocTitle: ptr("Short"), AnchorID: ptr("sec-1"), TextColor: ptr("#FF0000"), TextAlign: "center",
				PluginData: workspace.PluginDataMap{"com.example.p": {"k": "v"}},
			},
		},
		{
			name:  "empty strings are kept for nullable keys",
			attrs: map[string]any{"tocTitle": "", "anchorId": ""},
			want:  ast.BlockAttrs{Role: "none", TocLevel: 1, TextAlign: "inherit", TocTitle: ptr(""), AnchorID: ptr("")},
		},
		{name: "float64 tocLevel", attrs: map[string]any{"tocLevel": float64(4)}, want: ast.BlockAttrs{Role: "none", TocLevel: 4, TextAlign: "inherit"}},
		{name: "int tocLevel", attrs: map[string]any{"tocLevel": 2}, want: ast.BlockAttrs{Role: "none", TocLevel: 2, TextAlign: "inherit"}},
		{name: "out of range tocLevel kept for validator", attrs: map[string]any{"tocLevel": json.Number("9")}, want: ast.BlockAttrs{Role: "none", TocLevel: 9, TextAlign: "inherit"}},
		{name: "fractional tocLevel falls back", attrs: map[string]any{"tocLevel": 1.5}, want: defaults},
		{name: "fractional json.Number tocLevel falls back", attrs: map[string]any{"tocLevel": json.Number("2.5")}, want: defaults},
		{name: "huge tocLevel falls back", attrs: map[string]any{"tocLevel": json.Number("99999999999")}, want: defaults},
		{
			name: "wrong types fall back to defaults",
			attrs: map[string]any{
				"role": 7, "includeInToc": "yes", "tocLevel": "2", "tocTitle": 1,
				"anchorId": true, "textColor": []any{}, "textAlign": 3, "pluginData": "x",
			},
			want: defaults,
		},
		{name: "empty role and textAlign fall back", attrs: map[string]any{"role": "", "textAlign": ""}, want: defaults},
		{
			name:  "non-object plugin namespaces are skipped",
			attrs: map[string]any{"pluginData": map[string]any{"a": 1, "b": map[string]any{}}},
			want:  ast.BlockAttrs{Role: "none", TocLevel: 1, TextAlign: "inherit", PluginData: workspace.PluginDataMap{"b": {}}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := ast.ParseBlockAttrs(ast.Node{Type: ast.NodeParagraph, Attrs: tc.attrs})
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got  %+v\nwant %+v", got, tc.want)
			}
		})
	}
}

func TestParseBlockAttrs_FixtureChapter(t *testing.T) {
	t.Parallel()
	got := ast.ParseBlockAttrs(decodeFixture(t).Doc.Content[0])
	want := ast.BlockAttrs{
		Role: ast.RoleChapter, IncludeInToc: true, TocLevel: 1, AnchorID: ptr("cap-01"),
		TextAlign: ast.TextAlignJustify, PluginData: workspace.PluginDataMap{},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
}

func TestParseBlockAttrs_PluginDataIsDeepCopy(t *testing.T) {
	t.Parallel()
	inner := map[string]any{"list": []any{"a"}}
	n := ast.Node{Type: ast.NodeParagraph, Attrs: map[string]any{"pluginData": map[string]any{"ns": inner}}}
	a := ast.ParseBlockAttrs(n)
	a.PluginData["ns"]["list"].([]any)[0] = "changed"
	a.PluginData["ns"]["new"] = true
	if inner["list"].([]any)[0] != "a" || inner["new"] != nil {
		t.Fatalf("ParseBlockAttrs aliased the node's pluginData: %#v", inner)
	}
}

func TestWalk_PreOrderPaths(t *testing.T) {
	t.Parallel()
	root := ast.Node{Type: ast.NodeDoc, Content: []ast.Node{
		{Type: ast.NodeParagraph, Content: []ast.Node{
			{Type: ast.NodeText, Text: "a"},
			{Type: ast.NodeFootnote, Content: []ast.Node{{Type: ast.NodeText, Text: "fn"}}},
		}},
		{Type: ast.NodeSceneBreak},
	}}
	type visit struct {
		path []int
		typ  string
	}
	var got []visit
	ast.Walk(root, func(path []int, n ast.Node) bool {
		got = append(got, visit{slices.Clone(path), n.Type})
		return true
	})
	want := []visit{
		{nil, ast.NodeDoc},
		{[]int{0}, ast.NodeParagraph},
		{[]int{0, 0}, ast.NodeText},
		{[]int{0, 1}, ast.NodeFootnote},
		{[]int{0, 1, 0}, ast.NodeText},
		{[]int{1}, ast.NodeSceneBreak},
	}
	if len(got) != len(want) {
		t.Fatalf("visited %d nodes, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i].typ != want[i].typ || !slices.Equal(got[i].path, want[i].path) {
			t.Fatalf("visit %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestWalk_FalseSkipsChildrenOnly(t *testing.T) {
	t.Parallel()
	root := ast.Node{Type: ast.NodeDoc, Content: []ast.Node{
		{Type: ast.NodeParagraph, Content: []ast.Node{{Type: ast.NodeText, Text: "x"}}},
		{Type: ast.NodeFootnote, Content: []ast.Node{{Type: ast.NodeText, Text: "skipped"}}},
		{Type: ast.NodeSceneBreak},
	}}
	var types []string
	ast.Walk(root, func(_ []int, n ast.Node) bool {
		types = append(types, n.Type)
		return n.Type != ast.NodeFootnote
	})
	want := []string{ast.NodeDoc, ast.NodeParagraph, ast.NodeText, ast.NodeFootnote, ast.NodeSceneBreak}
	if !slices.Equal(types, want) {
		t.Fatalf("got %v, want %v", types, want)
	}
}

func TestWalk_EmptyRootVisitedOnce(t *testing.T) {
	t.Parallel()
	calls := 0
	ast.Walk(ast.Node{}, func(path []int, _ ast.Node) bool {
		calls++
		if len(path) != 0 {
			t.Fatalf("root path = %v", path)
		}
		return true
	})
	if calls != 1 {
		t.Fatalf("calls = %d", calls)
	}
}

func TestWalk_ConcurrentReaders(t *testing.T) {
	t.Parallel()
	d := decodeFixture(t)
	var wg sync.WaitGroup
	counts := make([]int, 50)
	for i := range counts {
		wg.Go(func() {
			ast.Walk(d.Doc, func(_ []int, n ast.Node) bool {
				_ = ast.ParseBlockAttrs(n)
				counts[i]++
				return true
			})
		})
	}
	wg.Wait()
	for i, c := range counts {
		if c != counts[0] {
			t.Fatalf("reader %d visited %d nodes, reader 0 visited %d", i, c, counts[0])
		}
	}
}

func TestCatalog_ClosedSchema(t *testing.T) {
	t.Parallel()
	wantNodes := []string{
		"doc", "paragraph", "heading", "blockquote", "semanticContainer", "sceneBreak", "bookImage",
		"bulletList", "orderedList", "listItem", "table", "tableRow", "tableCell", "tableHeader",
		"text", "hardBreak", "footnote", "annotationAnchor",
	}
	wantMarks := []string{
		"bold", "italic", "underline", "strike", "code", "superscript", "subscript",
		"semanticSpan", "externalLink", "crossRef",
	}
	if got := ast.NodeTypes(); !slices.Equal(got, wantNodes) {
		t.Fatalf("NodeTypes = %v", got)
	}
	if got := ast.MarkTypes(); !slices.Equal(got, wantMarks) {
		t.Fatalf("MarkTypes = %v", got)
	}
	for _, n := range wantNodes {
		if !ast.IsNodeType(n) || ast.IsMarkType(n) {
			t.Errorf("node %q misclassified", n)
		}
	}
	for _, m := range wantMarks {
		if !ast.IsMarkType(m) || ast.IsNodeType(m) {
			t.Errorf("mark %q misclassified", m)
		}
	}
	for _, bad := range []string{"", "image", "link", "Paragraph", "codeBlock", "highlight"} {
		if ast.IsNodeType(bad) || ast.IsMarkType(bad) {
			t.Errorf("%q must be outside the closed schema", bad)
		}
	}
	// Returned slices are copies.
	ast.NodeTypes()[0] = "mutated"
	ast.MarkTypes()[0] = "mutated"
	if !ast.IsNodeType("doc") || !ast.IsMarkType("bold") {
		t.Fatal("catalog mutated through accessor")
	}
}

// LW-253: Walk does not copy the path for every node, which is quadratic in the depth.
func TestWalk_DeepDocumentAllocatesLinearly(t *testing.T) {
	const depth = 5000
	root := ast.Node{Type: ast.NodeText}
	for range depth {
		root = ast.Node{Type: ast.NodeBlockquote, Content: []ast.Node{root}}
	}
	deepest := 0
	allocs := testing.AllocsPerRun(5, func() {
		ast.Walk(root, func(path []int, _ ast.Node) bool {
			deepest = max(deepest, len(path))
			return true
		})
	})
	if deepest != depth {
		t.Fatalf("deepest path = %d, want %d", deepest, depth)
	}
	if allocs > 100 {
		t.Errorf("%v allocations for %d levels, want the path to be reused", allocs, depth)
	}
}
