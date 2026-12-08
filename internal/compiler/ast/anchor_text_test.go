package ast_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
)

// anchorDoc has one anchor before a run split by marks, a second paragraph, an anchor before
// a hardBreak, and an anchor inside a footnote.
const anchorDoc = `{
  "schemaVersion": "1.0.0",
  "nodeId": "01JABCDEFGHJKMNPQRSTVWXYZ0",
  "doc": {"type": "doc", "content": [
    {"type": "paragraph", "content": [
      {"type": "text", "text": "Lead "},
      {"type": "annotationAnchor", "attrs": {"id": "a1"}},
      {"type": "text", "text": "the qu"},
      {"type": "text", "marks": [{"type": "bold"}], "text": "ick"},
      {"type": "text", "text": " fox"},
      {"type": "hardBreak"},
      {"type": "annotationAnchor", "attrs": {"id": "a5"}},
      {"type": "text", "text": "after break"}
    ]},
    {"type": "paragraph", "content": [
      {"type": "text", "text": "Next block"},
      {"type": "annotationAnchor", "attrs": {"id": "a2"}},
      {"type": "hardBreak"},
      {"type": "text", "text": "x"},
      {"type": "footnote", "attrs": {"id": "01JABCDEFGHJKMNPQRSTVWXYZ1", "pluginData": {}}, "content": [
        {"type": "annotationAnchor", "attrs": {"id": "a3"}},
        {"type": "text", "marks": [{"type": "italic"}], "text": "Ação né"}
      ]}
    ]},
    {"type": "paragraph", "content": [
      {"type": "annotationAnchor", "attrs": {"id": "a4"}},
      {"type": "text", "marks": [{"type": "italic"}], "text": "ab"},
      {"type": "text", "text": "cd"},
      {"type": "text", "marks": [{"type": "italic"}], "text": "ef"}
    ]}
  ]},
  "annotations": [
    {"id": "s1", "layer": "plugin:com.example.style", "anchorId": "a1", "authorType": "plugin", "authorId": "com.example.style", "kind": "suggestion", "body": "", "resolved": false, "pluginData": {}, "originalText": "the quick", "proposedText": "a slow", "status": "pending"}
  ],
  "pluginData": {}
}`

func anchorTestDoc(t *testing.T) ast.NodeDocument {
	t.Helper()
	d := decodeDoc(t, []byte(anchorDoc))
	if err := ast.Validate(d, nil); err != nil {
		t.Fatalf("fixture must validate: %v", err)
	}
	return d
}

func textNode(text string, marks ...string) ast.Node {
	n := ast.Node{Type: ast.NodeText, Text: text}
	for _, m := range marks {
		n.Marks = append(n.Marks, ast.Mark{Type: m})
	}
	return n
}

func anchorNode(id string) ast.Node {
	return ast.Node{Type: ast.NodeAnnotationAnchor, Attrs: map[string]any{"id": id}}
}

func TestTextAfterAnchor(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		anchor string
		n      int
		want   string
	}{
		{"within-first-node", "a1", 3, "the"},
		{"across-marks", "a1", 9, "the quick"},
		{"stops-at-hard-break", "a1", 50, "the quick fox"},
		{"zero-runes", "a1", 0, ""},
		{"nothing-before-hard-break", "a2", 5, ""},
		{"ends-at-block-end", "a5", 50, "after break"},
		{"inside-footnote-counts-runes", "a3", 4, "Ação"},
		{"whole-footnote-run", "a3", 7, "Ação né"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d := anchorTestDoc(t)
			got, err := ast.TextAfterAnchor(&d, tc.anchor, tc.n)
			if err != nil {
				t.Fatalf("TextAfterAnchor: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestTextAfterAnchor_Errors(t *testing.T) {
	t.Parallel()
	d := anchorTestDoc(t)
	if _, err := ast.TextAfterAnchor(&d, "nope", 3); !errors.Is(err, ast.ErrAnchorNotFound) || !errors.Is(err, ast.ErrValidationFailed) {
		t.Fatalf("unknown anchor: err = %v, want ErrAnchorNotFound wrapping ErrValidationFailed", err)
	}
	if _, err := ast.TextAfterAnchor(&d, "a1", -1); err == nil {
		t.Fatal("negative n: want error")
	}
	if _, err := ast.TextAfterAnchor(nil, "a1", 1); err == nil {
		t.Fatal("nil doc: want error")
	}
}

func TestReplaceAfterAnchor(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name               string
		anchor             string
		original, proposed string
		block              []int // path of the inline parent to compare
		want               []ast.Node
	}{
		{
			name: "within-one-node", anchor: "a1", original: "the", proposed: "a",
			block: []int{0},
			want: []ast.Node{textNode("Lead "), anchorNode("a1"), textNode("a qu"), textNode("ick", "bold"),
				textNode(" fox"), {Type: ast.NodeHardBreak}, anchorNode("a5"), textNode("after break")},
		},
		{
			name: "across-marks-takes-first-rune-marks", anchor: "a1", original: "the quick", proposed: "a slow",
			block: []int{0},
			want: []ast.Node{textNode("Lead "), anchorNode("a1"), textNode("a slow fox"),
				{Type: ast.NodeHardBreak}, anchorNode("a5"), textNode("after break")},
		},
		{
			name: "whole-run-removes-empty-nodes", anchor: "a1", original: "the quick fox", proposed: "it",
			block: []int{0},
			want: []ast.Node{textNode("Lead "), anchorNode("a1"), textNode("it"),
				{Type: ast.NodeHardBreak}, anchorNode("a5"), textNode("after break")},
		},
		{
			name: "empty-proposed-deletes-span", anchor: "a1", original: "the qu", proposed: "",
			block: []int{0},
			want: []ast.Node{textNode("Lead "), anchorNode("a1"), textNode("ick", "bold"),
				textNode(" fox"), {Type: ast.NodeHardBreak}, anchorNode("a5"), textNode("after break")},
		},
		{
			name: "marked-first-rune-and-merge", anchor: "a4", original: "abcd", proposed: "XY",
			block: []int{2},
			want:  []ast.Node{anchorNode("a4"), textNode("XYef", "italic")},
		},
		{
			name: "inside-footnote-unicode", anchor: "a3", original: "Ação", proposed: "Ato",
			block: []int{1, 4},
			want:  []ast.Node{anchorNode("a3"), textNode("Ato né", "italic")},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d := anchorTestDoc(t)
			if err := ast.ReplaceAfterAnchor(&d, tc.anchor, tc.original, tc.proposed); err != nil {
				t.Fatalf("ReplaceAfterAnchor: %v", err)
			}
			parent := d.Doc
			for _, i := range tc.block {
				parent = parent.Content[i]
			}
			if !reflect.DeepEqual(parent.Content, tc.want) {
				gotJSON, _ := json.Marshal(parent.Content)
				wantJSON, _ := json.Marshal(tc.want)
				t.Fatalf("content\n got %s\nwant %s", gotJSON, wantJSON)
			}
			if err := ast.Validate(d, nil); err != nil {
				t.Fatalf("result must validate: %v", err)
			}
		})
	}
}

func TestReplaceAfterAnchor_OtherBlocksUntouched(t *testing.T) {
	t.Parallel()
	d := anchorTestDoc(t)
	before := anchorTestDoc(t)
	if err := ast.ReplaceAfterAnchor(&d, "a1", "the", "a"); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(d.Doc.Content[1:], before.Doc.Content[1:]) {
		t.Fatal("blocks other than the anchor's changed")
	}
	if !reflect.DeepEqual(d.Annotations, before.Annotations) {
		t.Fatal("annotations changed")
	}
}

func TestReplaceAfterAnchor_Errors(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		anchor   string
		original string
		want     error
	}{
		{"unknown-anchor", "nope", "the", ast.ErrAnchorNotFound},
		{"stale-text", "a1", "the slow", ast.ErrStaleAnchorText},
		{"does-not-cross-hard-break", "a1", "the quick fox after", ast.ErrStaleAnchorText},
		{"does-not-skip-hard-break", "a2", "x", ast.ErrStaleAnchorText},
		{"does-not-cross-block-boundary", "a5", "after breakNext", ast.ErrStaleAnchorText},
		{"does-not-read-before-anchor", "a1", "Lead", ast.ErrStaleAnchorText},
		{"empty-original", "a1", "", ast.ErrValidationFailed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d := anchorTestDoc(t)
			err := ast.ReplaceAfterAnchor(&d, tc.anchor, tc.original, "new")
			if !errors.Is(err, tc.want) || !errors.Is(err, ast.ErrValidationFailed) {
				t.Fatalf("err = %v, want %v wrapping ErrValidationFailed", err, tc.want)
			}
			if !reflect.DeepEqual(d, anchorTestDoc(t)) {
				t.Fatal("document changed on error")
			}
		})
	}
	if err := ast.ReplaceAfterAnchor(nil, "a1", "the", "a"); err == nil {
		t.Fatal("nil doc: want error")
	}
}

// TestReplaceAfterAnchor_KeepsAnchorAndMarksIndependent checks that the new text node owns its
// marks slice and that the anchor still reads the new text.
func TestReplaceAfterAnchor_KeepsAnchorAndMarksIndependent(t *testing.T) {
	t.Parallel()
	d := anchorTestDoc(t)
	if err := ast.ReplaceAfterAnchor(&d, "a4", "ab", "Z"); err != nil {
		t.Fatal(err)
	}
	p := d.Doc.Content[2]
	p.Content[1].Marks[0].Type = ast.MarkBold // mutate the new node's marks
	if d.Doc.Content[2].Content[3].Marks[0].Type != ast.MarkItalic {
		t.Fatal("new text node shares its marks slice with another node")
	}
	if got, _ := ast.TextAfterAnchor(&d, "a4", 10); got != "Zcdef" {
		t.Fatalf("text after anchor = %q, want %q", got, "Zcdef")
	}
}
