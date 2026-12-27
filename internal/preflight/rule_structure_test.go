package preflight

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"strings"
	"testing"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	domain "github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/workspace"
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
	return StructureRule{}.Check(Input{Docs: []ast.Document{refDoc(strNode, blocks...)}, TeX: true, CustomPreamble: custom})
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
	noteVerse := emptyVerse
	noteVerse.Content = []ast.Node{{Type: ast.NodeAnnotationAnchor, Attrs: map[string]any{"id": "n"}}}
	with := func(n ast.Node, key string, v any) ast.Node {
		n.Attrs = maps.Clone(n.Attrs)
		n.Attrs[key] = v
		return n
	}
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
		{"empty verse paragraph with an anchor", with(emptyVerse, ast.AttrAnchorID, "a"), six, "is level 7"},
		{"empty verse paragraph in the contents", with(emptyVerse, ast.AttrIncludeInToc, true), six, "is level 7"},
		{"verse paragraph with only a note anchor", noteVerse, six, ""},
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

func TestStructureRule_SectioningRoleOnAContainer(t *testing.T) {
	t.Parallel()
	for _, typ := range []string{ast.NodeBlockquote, ast.NodeSemanticContainer} {
		for role, bad := range map[string]bool{
			ast.RoleChapter: true, ast.RoleSection: true, ast.RoleSubsection: true,
			ast.RoleNone: false, ast.RoleEpigraph: false, ast.RoleVerse: false, "com.example.note": false,
		} {
			n := ast.Node{Type: typ, Attrs: map[string]any{ast.AttrRole: role}, Content: []ast.Node{refPara("", refText("x"))}}
			for _, tex := range []bool{true, false} {
				got := StructureRule{}.Check(Input{Docs: []ast.Document{refDoc(strNode, n)}, TeX: tex})
				if !bad {
					if got != nil {
						t.Errorf("%s with role %s: got %+v, want none", typ, role, got)
					}
					continue
				}
				want := typ + " at doc.content[0] in node " + strNode + " has the role " + role
				if len(got) != 1 || got[0].Severity != SeverityError || !strings.HasPrefix(got[0].Message, want) {
					t.Errorf("%s with role %s, tex %v: got %+v, want one error", typ, role, tex, got)
				}
			}
		}
	}
}

func TestStructureRule_EmptyTitle(t *testing.T) {
	t.Parallel()
	brk := ast.Node{Type: ast.NodeHardBreak}
	note := ast.Node{Type: ast.NodeFootnote, Content: []ast.Node{refText("a note")}}
	block := func(typ string, attrs map[string]any, c ...ast.Node) ast.Node {
		return ast.Node{Type: typ, Attrs: attrs, Content: c}
	}
	chapter := map[string]any{ast.AttrRole: ast.RoleChapter}
	toc := func(title any) map[string]any {
		return map[string]any{ast.AttrRole: ast.RoleSection, ast.AttrIncludeInToc: true, ast.AttrTocTitle: title}
	}
	cases := []struct {
		name       string
		n          ast.Node
		warn, line bool // line: the message names the blank line in the contents
	}{
		{"chapter", block(ast.NodeParagraph, chapter), true, false},
		{"heading", block(ast.NodeHeading, nil), true, false},
		{"heading with a role", block(ast.NodeHeading, chapter), true, false},
		{"breaks and spaces", block(ast.NodeParagraph, chapter, refText(" \u00a0"), brk), true, false},
		{"only a footnote", block(ast.NodeParagraph, chapter, note), true, false},
		{"in the contents", block(ast.NodeParagraph, toc(nil)), true, true},
		{"in the contents, blank tocTitle", block(ast.NodeParagraph, toc(" ")), true, true},
		{"in the contents, with tocTitle", block(ast.NodeParagraph, toc("Part")), true, false},
		{"with text", block(ast.NodeParagraph, toc(nil), brk, refText("One")), false, false},
		{"empty paragraph", block(ast.NodeParagraph, nil), false, false},
		{"empty epigraph heading", block(ast.NodeHeading, map[string]any{ast.AttrRole: ast.RoleEpigraph}), false, false},
	}
	for _, c := range cases {
		for _, tex := range []bool{true, false} {
			got := StructureRule{}.Check(Input{Docs: []ast.Document{refDoc(strNode, c.n)}, TeX: tex})
			if !c.warn {
				if got != nil {
					t.Errorf("%s: got %+v, want none", c.name, got)
				}
				continue
			}
			if len(got) != 1 || got[0].Severity != SeverityWarning || !strings.Contains(got[0].Message, "title with no text") ||
				strings.Contains(got[0].Message, "blank line in the table of contents") != c.line {
				t.Errorf("%s, tex %v: got %+v", c.name, tex, got)
			}
		}
	}
}

// The assembler refuses a chapter role on a quote: the report must still say where it is.
func TestRunner_StructureErrorSkipsTheAssembler(t *testing.T) {
	t.Parallel()
	s, _ := openRunFixture(t, func(dir string) {
		writeFile(t, filepath.Join(dir, "nodes", runNodeOne+".ast.json"),
			fmt.Sprintf(`{"schemaVersion":%q,"nodeId":%q,"doc":{"type":"doc","content":[{"type":"blockquote","attrs":{"role":"chapter"},"content":[{"type":"paragraph"}]}]},"annotations":[]}`, ast.SchemaVersion, runNodeOne))
	})
	r := NewRunner(s, nil, WithTexAssembler(func(context.Context, domain.ExportProfile, []workspace.ResolvedUnit) (GeneratedFile, []GeneratedFile, error) {
		return GeneratedFile{}, nil, errors.New("the emitter refuses it")
	}))
	for _, format := range []string{domain.FormatPDF, domain.FormatEPUB} {
		p := runProfile(domain.PreambleSourceSolver, runCompOnlyOne, "lualatex", "")
		p.TargetFormat = format
		rep := mustRun(t, r, p)
		if !rep.Blocked || len(rep.Diagnostics) != 1 || rep.Diagnostics[0].RuleCode != strRuleCode {
			t.Errorf("%s: %+v, want one PF-STR-008 error", format, rep)
		}
	}
}
