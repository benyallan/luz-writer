package preflight

import (
	"encoding/json"
	"testing"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
)

// D-45: a diagnostic of a node document names the closest anchor, so the editor can open it.
func TestDiagnostics_AnchorID(t *testing.T) {
	t.Parallel()
	const id = "01JN0DE0000000000000000000"
	var root ast.Node
	if err := json.Unmarshal([]byte(`{"type":"doc","content":[
		{"type":"blockquote","attrs":{"anchorId":"quote"},"content":[
			{"type":"paragraph","content":[
				{"type":"text","text":"in quote","marks":[{"type":"externalLink","attrs":{"url":"file:///a"}}]},
				{"type":"text","text":"span","marks":[{"type":"externalLink","attrs":{"url":"file:///b"}},{"type":"semanticSpan","attrs":{"anchorId":"span"}}]}]},
			{"type":"paragraph","attrs":{"anchorId":"inner"},"content":[
				{"type":"text","text":"ref","marks":[{"type":"crossRef","attrs":{"targetNodeId":"x","targetAnchorId":"y"}}]}]}]},
		{"type":"bookImage","attrs":{"anchorId":"fig","assetPath":"pictures/a.png"}},
		{"type":"paragraph","content":[
			{"type":"text","text":"none","marks":[{"type":"externalLink","attrs":{"url":"file:///c"}}]}]},
		{"type":"paragraph","attrs":{"anchorId":"inner"}}
	]}`), &root); err != nil {
		t.Fatal(err)
	}
	in := Input{Docs: []ast.Document{{NodeID: id, Doc: root}}, ProjectRoot: t.TempDir()}
	for _, c := range []struct {
		rule Rule
		want []string
	}{
		{LinkSchemeRule{}, []string{"quote", "span", ""}},
		{ReferenceRule{}, []string{"inner", "inner", "inner"}}, // two definitions and the crossRef
		{AssetRule{}, []string{"fig"}},
	} {
		diags := c.rule.Check(in)
		if len(diags) != len(c.want) {
			t.Fatalf("%s: %d diagnostics, want %d: %+v", c.rule.Code(), len(diags), len(c.want), diags)
		}
		for i, d := range diags {
			if d.AnchorID != c.want[i] {
				t.Errorf("%s: %q has anchor %q, want %q", c.rule.Code(), d.Message, d.AnchorID, c.want[i])
			}
		}
	}
}
