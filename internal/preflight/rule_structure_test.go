package preflight

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	domain "github.com/benyallan/luz-writer/internal/domain/workspace"
)

const strNode = "01J0000000000000000000STR1"

// strNest puts core inside the given blocks, outermost first: "b" bulletList, "o" orderedList,
// "q" blockquote, "t" a table cell, "c" semanticContainer, and "q:role" or "c:role".
func strNest(core ast.Node, blocks ...string) ast.Node {
	for i := len(blocks) - 1; i >= 0; i-- {
		kind, role, _ := strings.Cut(blocks[i], ":")
		wrap := func(typ string) ast.Node { return ast.Node{Type: typ, Content: []ast.Node{core}} }
		switch kind {
		case "b", "o":
			core = wrap(ast.NodeListItem)
			core = wrap(map[string]string{"b": ast.NodeBulletList, "o": ast.NodeOrderedList}[kind])
		case "q":
			core = wrap(ast.NodeBlockquote)
		case "c":
			core = wrap(ast.NodeSemanticContainer)
		case "t":
			core = wrap(ast.NodeTableCell)
			core = wrap(ast.NodeTableRow)
			core = wrap(ast.NodeTable)
		}
		if role != "" {
			core.Attrs = map[string]any{ast.AttrRole: role}
		}
	}
	return core
}

func strCheck(custom bool, blocks ...ast.Node) []PreFlightDiagnostic {
	return StructureRule{}.Check(Input{Docs: []ast.Document{refDoc(strNode, blocks...)}, CustomPreamble: custom})
}

func TestStructureRule_Limits(t *testing.T) {
	t.Parallel()
	if got := (StructureRule{}).Code(); got != "PF-STR-008" {
		t.Fatalf("Code() = %q", got)
	}
	six := []string{"b", "o", "b", "o", "b", "o"}
	in := func(more ...string) []string { return append(append([]string(nil), six...), more...) }
	verse := refPara("", refText("x"))
	verse.Attrs = map[string]any{ast.AttrRole: ast.RoleVerse}
	emptyVerse := ast.Node{Type: ast.NodeParagraph, Attrs: map[string]any{ast.AttrRole: ast.RoleVerse}}
	cases := []struct {
		name   string
		core   ast.Node
		blocks []string
		want   string // part of the message; "" when clean
	}{
		{"4 bulleted", refPara(""), []string{"b", "b", "b", "b"}, ""},
		{"5 bulleted", refPara(""), []string{"b", "b", "b", "b", "b"}, "is level 5 of bulleted lists; LaTeX allows 4"},
		{"4 numbered", refPara(""), []string{"o", "o", "o", "o"}, ""},
		{"5 numbered", refPara(""), []string{"o", "o", "o", "o", "o"}, "is level 5 of numbered lists; LaTeX allows 4"},
		{"6 mixed", refPara(""), six, ""},
		{"7 mixed", refPara(""), in("b"), "is level 7 of lists, quotes and verses"},
		{"6 quotes", refPara(""), []string{"q", "q", "q", "q", "q", "q"}, ""},
		{"7 quotes", refPara(""), []string{"q", "q", "q", "q", "q", "q", "q"}, "blockquote at"},
		{"quote with role none", refPara(""), in("q:none"), "is level 7"},
		{"verse quote", refPara(""), in("q:verse"), "is level 7"},
		{"verse container", refPara(""), in("c:verse"), "is level 7"},
		{"verse paragraph", verse, six, "paragraph at"},
		{"empty verse paragraph", emptyVerse, six, ""},
		{"epigraph quote", refPara(""), in("q:epigraph"), ""},
		{"plugin role quote", refPara(""), in("q:com.example.note"), ""},
		{"plain container", refPara(""), in("c"), ""},
		{"through a table", refPara(""), []string{"b", "b", "t", "b", "b", "b"}, "is level 5 of bulleted lists"},
		{"a table is not a level", refPara(""), in("t"), ""},
	}
	for _, c := range cases {
		got := strCheck(false, refPara(""), strNest(c.core, c.blocks...))
		if c.want == "" {
			if got != nil {
				t.Errorf("%s: got %+v, want none", c.name, got)
			}
			continue
		}
		if len(got) != 1 || !strings.Contains(got[0].Message, c.want) || got[0].Severity != SeverityError || got[0].RuleCode != "PF-STR-008" {
			t.Errorf("%s: got %+v, want one error with %q", c.name, got, c.want)
		}
	}
}

func TestStructureRule_ReportsThePlaceOnce(t *testing.T) {
	t.Parallel()
	deep := strNest(refPara(""), "c", "b", "b", "b", "b", "b", "b", "b")
	deep.Attrs = map[string]any{ast.AttrAnchorID: "near"}
	second := strNest(refPara(""), "o", "o", "o", "o", "o")
	got := strCheck(false, refPara(""), deep, second)
	if len(got) != 2 {
		t.Fatalf("got %+v, want one finding for each list", got)
	}
	want := "bulletList at doc.content[1]" + strings.Repeat(".content[0]", 9) + " in node " + strNode + " is level 5 of bulleted lists; LaTeX allows 4"
	if got[0].Message != want || got[0].FilePath != "nodes/"+strNode+".ast.json" || got[0].AnchorID != "near" || got[0].Suggestion == "" {
		t.Errorf("first = %+v, want message %q", got[0], want)
	}
	if !strings.Contains(got[1].Message, "doc.content[2]") {
		t.Errorf("second = %+v", got[1])
	}
	// The levels of one list do not leak into its neighbour.
	if got := strCheck(false, strNest(refPara(""), "b", "b", "b"), strNest(refPara(""), "b", "b", "b")); got != nil {
		t.Errorf("siblings: %+v", got)
	}
}

func TestStructureRule_CustomPreambleIsAWarning(t *testing.T) {
	t.Parallel()
	got := strCheck(true, strNest(refPara(""), "b", "b", "b", "b", "b"))
	if len(got) != 1 || got[0].Severity != SeverityWarning || !strings.HasSuffix(got[0].Message, "unless the preamble raises the limit") {
		t.Errorf("got %+v, want one warning", got)
	}
}

func TestRunner_Structure(t *testing.T) {
	t.Parallel()
	list := `{"type":"paragraph","content":[{"type":"text","text":"x"}]}`
	for range 5 {
		list = `{"type":"bulletList","content":[{"type":"listItem","content":[` + list + `]}]}`
	}
	s, _ := openRunFixture(t, func(dir string) {
		writeFile(t, filepath.Join(dir, "nodes", runNodeOne+".ast.json"),
			fmt.Sprintf(`{"schemaVersion":%q,"nodeId":%q,"doc":{"type":"doc","content":[%s]},"annotations":[]}`, ast.SchemaVersion, runNodeOne, list))
	})
	r := NewRunner(s, nil)
	for _, c := range []struct {
		name, format string
		src          domain.PreambleSourceKind
		want         DiagnosticSeverity
	}{
		{"pdf", domain.FormatPDF, domain.PreambleSourceSolver, SeverityError},
		{"tex bundle", domain.FormatTexBundle, domain.PreambleSourcePluginPreset, SeverityError},
		{"custom preamble", domain.FormatPDF, domain.PreambleSourceCustomFile, SeverityWarning},
		{"epub", domain.FormatEPUB, domain.PreambleSourceSolver, ""},
	} {
		p := runProfile(c.src, runCompOnlyOne, "lualatex", "preambles/clean.tex")
		p.TargetFormat = c.format
		rep := mustRun(t, r, p)
		var got DiagnosticSeverity
		for _, d := range rep.Diagnostics {
			if d.RuleCode == strRuleCode {
				got = d.Severity
			}
		}
		if got != c.want || rep.Blocked != (c.want == SeverityError) {
			t.Errorf("%s: severity %q blocked %v, want %q (%+v)", c.name, got, rep.Blocked, c.want, rep.Diagnostics)
		}
	}
}
