package preflight

import (
	"fmt"
	"slices"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
)

// StructureRule is PF-STR-008 (D-50): a text structure that LaTeX cannot set. Today it reports
// lists nested too deep, which stop the run with "Too deeply nested". LaTeX allows
// strMaxSameList levels of itemize, as many of enumerate, and strMaxListDepth levels in total.
// The total also counts what texgen emits as quote (a blockquote with no role) and luzverse (the
// role verse); luzepigraph, luzblock and the alignments are not list levels. A table inside a
// list goes on with the count of the list. Footnotes hold only inline content.
//
// The first block past a limit is reported, not the ones inside it. It is an error, except that
// it is a warning with a custom preamble, which may raise the limits (enumitem's \setlistdepth).
//
// The limits are LaTeX's: the runner uses the rule only for profiles that go through TeX.
type StructureRule struct{}

const (
	strRuleCode = "PF-STR-008"

	strMaxSameList  = 4
	strMaxListDepth = 6

	strListSuggestion = "move the inner block out of the lists and quotes around it, or turn it into plain paragraphs"
)

// Code returns "PF-STR-008".
func (StructureRule) Code() string { return strRuleCode }

// listDepth counts the levels open at one place of a document.
type listDepth struct{ bullet, ordered, total int }

// Check reports every block of in.Docs that LaTeX would refuse. The result is nil when there is
// none.
func (StructureRule) Check(in Input) []PreFlightDiagnostic {
	var out []PreFlightDiagnostic
	seen := map[string]bool{}
	sev := SeverityError
	if in.CustomPreamble {
		sev = SeverityWarning
	}
	for _, doc := range in.Docs {
		if seen[doc.NodeID] {
			continue // a node is read once; the first document wins
		}
		seen[doc.NodeID] = true
		var visit func(n ast.Node, path []int, d listDepth)
		visit = func(n ast.Node, path []int, d listDepth) {
			problem := ""
			switch {
			case n.Type == ast.NodeBulletList:
				d.bullet++
				d.total++
			case n.Type == ast.NodeOrderedList:
				d.ordered++
				d.total++
			case isQuoteLevel(n):
				d.total++
			}
			switch {
			case d.bullet > strMaxSameList:
				problem = fmt.Sprintf("is level %d of bulleted lists; LaTeX allows %d", d.bullet, strMaxSameList)
			case d.ordered > strMaxSameList:
				problem = fmt.Sprintf("is level %d of numbered lists; LaTeX allows %d", d.ordered, strMaxSameList)
			case d.total > strMaxListDepth:
				problem = fmt.Sprintf("is level %d of lists, quotes and verses inside each other; LaTeX allows %d", d.total, strMaxListDepth)
			}
			if problem != "" {
				if in.CustomPreamble {
					problem += " unless the preamble raises the limit"
				}
				out = append(out, PreFlightDiagnostic{
					RuleCode:   strRuleCode,
					Severity:   sev,
					FilePath:   "nodes/" + doc.NodeID + ".ast.json",
					Message:    fmt.Sprintf("%s at %s in node %s %s", n.Type, nodePath(path), doc.NodeID, problem),
					Suggestion: strListSuggestion,
					AnchorID:   nearestAnchor(doc.Doc, path),
				})
				return
			}
			for i, c := range n.Content {
				visit(c, append(slices.Clip(path), i), d)
			}
		}
		visit(doc.Doc, nil, listDepth{})
	}
	return out
}

// isQuoteLevel reports whether texgen puts n in an environment that is one more list level:
// quote or luzverse (texgen's wrapRole).
func isQuoteLevel(n ast.Node) bool {
	role, _ := n.Attrs[ast.AttrRole].(string)
	switch n.Type {
	case ast.NodeBlockquote:
		return role == "" || role == ast.RoleNone || role == ast.RoleVerse
	case ast.NodeSemanticContainer:
		return role == ast.RoleVerse
	case ast.NodeParagraph, ast.NodeHeading:
		// An empty paragraph emits nothing.
		return role == ast.RoleVerse && len(n.Content) > 0
	}
	return false
}
