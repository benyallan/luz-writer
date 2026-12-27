package exporter

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	"github.com/benyallan/luz-writer/internal/compiler/engines"
)

// PF-STR-008 and LaTeX must agree. A custom preamble makes the finding a warning, so the run goes
// on to the engine.
func TestListDepthSmoke_RuleAgreesWithLaTeX(t *testing.T) {
	if os.Getenv("LUZ_TEX_SMOKE") != "1" {
		t.Skip("set LUZ_TEX_SMOKE=1 to run the real TeX engines")
	}
	bin, err := exec.LookPath(engines.EnginePDFLaTeX)
	if err != nil {
		t.Skip("pdflatex not installed")
	}
	const macros = `\usepackage{tabularx,booktabs}
\newenvironment{luzepigraph}{\par\begin{flushright}\small\itshape}{\end{flushright}\par}
\newenvironment{luzverse}{\begin{verse}}{\end{verse}}
\newenvironment{luzblock}[1]{\par}{\par}
`
	wrap := func(typ, role string, c ast.Node) ast.Node {
		n := ast.Node{Type: typ, Content: []ast.Node{c}}
		if role != "" {
			n.Attrs = map[string]any{ast.AttrRole: role}
		}
		return n
	}
	six := []string{"b", "o", "b", "o", "b", "o"}
	for name, blocks := range map[string][]string{
		"4 bulleted":       {"b", "b", "b", "b"},
		"5 bulleted":       {"b", "b", "b", "b", "b"},
		"5 numbered":       {"o", "o", "o", "o", "o"},
		"6 mixed":          six,
		"7 mixed":          append(slices.Clone(six), "b"),
		"quote":            append(slices.Clone(six), "q"),
		"verse container":  append(slices.Clone(six), "verse"),
		"epigraph":         append(slices.Clone(six), "epigraph"),
		"plugin block":     append(slices.Clone(six), "com.example.note"),
		"table":            append(slices.Clone(six), "t"),
		"list in a table":  {"b", "b", "t", "b", "b", "b"},
		"4 through tables": {"b", "b", "t", "b", "b"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			n := paraN(nil, txtN("x"))
			for _, b := range slices.Backward(blocks) {
				switch b {
				case "b":
					n = wrap(ast.NodeBulletList, "", wrap(ast.NodeListItem, "", n))
				case "o":
					n = wrap(ast.NodeOrderedList, "", wrap(ast.NodeListItem, "", n))
				case "q":
					n = wrap(ast.NodeBlockquote, "", n)
				case "t":
					n = wrap(ast.NodeTable, "", wrap(ast.NodeTableRow, "", wrap(ast.NodeTableCell, "", n)))
				default:
					n = wrap(ast.NodeSemanticContainer, b, n)
				}
			}
			doc, err := json.Marshal(docN(plNodeOne, nil, n))
			if err != nil {
				t.Fatal(err)
			}
			s, _ := plProject(t, map[string]string{
				"nodes/" + plNodeOne + ".ast.json": string(doc),
				"preambles/custom.tex":             plCustomPreamble + macros,
			})
			p := plCustom(plProfile(plCompMerged))
			p.EngineID = engines.EnginePDFLaTeX
			res := NewPDFPipeline(PDFDeps{
				Workspace:    s,
				Solver:       coreSolver(t),
				Runner:       engines.ExecRunner{},
				EngineBinary: func(context.Context, string) (string, error) { return bin, nil },
			}).Run(context.Background(), p, nil)
			flagged := false
			for _, d := range res.Preflight.Diagnostics {
				flagged = flagged || d.RuleCode == "PF-STR-008"
			}
			tooDeep := res.Err != nil && strings.Contains(res.Err.Error(), "Too deeply nested")
			if res.Err != nil && !tooDeep {
				t.Fatalf("the run failed for another reason: %v", res.Err)
			}
			if flagged != tooDeep {
				t.Errorf("PF-STR-008 reported = %v, LaTeX refused = %v", flagged, tooDeep)
			}
		})
	}
}

// A chapter role on a quote used to end both exports with an emitter error and no diagnostic.
func TestPipelines_ChapterRoleOnAQuoteIsAPreflightError(t *testing.T) {
	quote := ast.Node{Type: ast.NodeBlockquote, Attrs: map[string]any{ast.AttrRole: ast.RoleChapter},
		Content: []ast.Node{paraN(nil, txtN("x"))}}
	doc, err := json.Marshal(docN(plNodeOne, nil, quote))
	if err != nil {
		t.Fatal(err)
	}
	s, _ := plProject(t, map[string]string{"nodes/" + plNodeOne + ".ast.json": string(doc)})
	for name, res := range map[string]ProfileResult{
		"pdf":  plPipeline(t, s, &fakeTex{}, 1).Run(context.Background(), plProfile(plCompMerged), nil),
		"epub": epPipeline(s).Run(context.Background(), epProfile(plCompMerged, "exports/b.epub"), nil),
	} {
		if !errors.Is(res.Err, ErrPreflightBlocked) || !strings.Contains(res.Err.Error(), "blockquote at doc.content[0]") {
			t.Errorf("%s: Err = %v, want a preflight error that names the block", name, res.Err)
		}
	}
}
