package preflight

import (
	"fmt"
	"slices"
	"strings"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
)

// StructureRule is PF-STR-008 (D-50): a text structure that the export refuses or sets badly. It
// reports:
//
//   - an error for a role chapter, section or subsection on a blockquote or semanticContainer,
//     which every export format refuses (D-32);
//   - a warning for a sectioning title (a paragraph or heading with such a role, or a heading with
//     no role) with no text: it prints an empty heading and, with includeInToc and no tocTitle,
//     has no name to show in the table of contents (a PDF leaves a blank line for the levels it
//     lists, an EPUB shows "Untitled"). Footnotes are not title text;
//   - lists nested too deep, which stop LaTeX with "Too deeply nested". Only when Input.TeX is set.
//
// LaTeX allows strMaxSameList levels of itemize, as many of enumerate, and strMaxListDepth levels
// in total. The total also counts what texgen emits as quote (a blockquote with no role) and
// luzverse (the role verse); luzepigraph, luzblock and the alignments are not list levels. A table
// inside a list goes on with the count of the list. Footnotes hold only inline content. The first
// block past a limit is reported, and nothing inside it. It is an error, except that it is a
// warning with a custom preamble, which may raise the limits (enumitem's \setlistdepth).
type StructureRule struct{}

const (
	strRuleCode = "PF-STR-008"

	strMaxSameList  = 4
	strMaxListDepth = 6

	strListSuggestion  = "move the inner block out of the lists and quotes around it, or turn it into plain paragraphs"
	strRoleSuggestion  = "set the role on the paragraph or heading inside the block, and set the role of the block to none"
	strTitleSuggestion = "write the title, or delete the block"
)

// Code returns "PF-STR-008".
func (StructureRule) Code() string { return strRuleCode }

// listDepth counts the levels open at one place of a document.
type listDepth struct{ bullet, ordered, total int }

// Check reports the blocks of in.Docs described above. The result is nil when there is none.
func (StructureRule) Check(in Input) []PreFlightDiagnostic {
	var out []PreFlightDiagnostic
	seen := map[string]bool{}
	for _, doc := range in.Docs {
		if seen[doc.NodeID] {
			continue // a node is read once; the first document wins
		}
		seen[doc.NodeID] = true
		var visit func(n ast.Node, path []int, d listDepth)
		visit = func(n ast.Node, path []int, d listDepth) {
			report := func(sev DiagnosticSeverity, problem, suggestion string) {
				out = append(out, PreFlightDiagnostic{
					RuleCode:   strRuleCode,
					Severity:   sev,
					FilePath:   "nodes/" + doc.NodeID + ".ast.json",
					Message:    fmt.Sprintf("%s at %s in node %s %s", n.Type, nodePath(path), doc.NodeID, problem),
					Suggestion: suggestion,
					AnchorID:   nearestAnchor(doc.Doc, path),
				})
			}
			a := ast.ParseBlockAttrs(n)
			switch {
			case isSectioningRole(a.Role) && (n.Type == ast.NodeBlockquote || n.Type == ast.NodeSemanticContainer):
				report(SeverityError, fmt.Sprintf("has the role %s; only a paragraph or a heading can have it", a.Role), strRoleSuggestion)
			case isSectionTitle(n, a) && !hasTitleText(n):
				problem := "is a title with no text: it prints an empty heading"
				if a.IncludeInToc && (a.TocTitle == nil || strings.TrimSpace(*a.TocTitle) == "") {
					problem += " and has no name to show in the table of contents"
				}
				report(SeverityWarning, problem, strTitleSuggestion)
			}

			problem := ""
			switch {
			case n.Type == ast.NodeBulletList:
				d.bullet++
				d.total++
			case n.Type == ast.NodeOrderedList:
				d.ordered++
				d.total++
			case isQuoteLevel(n, a):
				d.total++
			}
			switch {
			case !in.TeX:
			case d.bullet > strMaxSameList:
				problem = fmt.Sprintf("is level %d of bulleted lists; LaTeX allows %d", d.bullet, strMaxSameList)
			case d.ordered > strMaxSameList:
				problem = fmt.Sprintf("is level %d of numbered lists; LaTeX allows %d", d.ordered, strMaxSameList)
			case d.total > strMaxListDepth:
				problem = fmt.Sprintf("is level %d of lists, quotes and verses inside each other; LaTeX allows %d", d.total, strMaxListDepth)
			}
			if problem != "" {
				sev := SeverityError
				if in.CustomPreamble {
					sev = SeverityWarning
					problem += " unless the preamble raises the limit"
				}
				report(sev, problem, strListSuggestion)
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

func isSectioningRole(role string) bool {
	return role == ast.RoleChapter || role == ast.RoleSection || role == ast.RoleSubsection
}

// isSectionTitle reports whether n, with attrs a, is exported as a chapter or section title.
func isSectionTitle(n ast.Node, a ast.BlockAttrs) bool {
	switch n.Type {
	case ast.NodeParagraph:
		return isSectioningRole(a.Role)
	case ast.NodeHeading:
		return isSectioningRole(a.Role) || a.Role == ast.RoleNone
	}
	return false
}

// hasTitleText reports whether n has text of its own that is not only white space.
func hasTitleText(n ast.Node) bool {
	return slices.ContainsFunc(n.Content, func(c ast.Node) bool {
		return c.Type == ast.NodeText && strings.TrimSpace(c.Text) != ""
	})
}

// isQuoteLevel reports whether texgen puts n, with attrs a, in an environment that is one more
// list level: quote or luzverse (texgen's wrapRole).
func isQuoteLevel(n ast.Node, a ast.BlockAttrs) bool {
	switch n.Type {
	case ast.NodeBlockquote:
		return a.Role == ast.RoleNone || a.Role == ast.RoleVerse
	case ast.NodeSemanticContainer:
		return a.Role == ast.RoleVerse
	case ast.NodeParagraph, ast.NodeHeading:
		// A paragraph that emits nothing gets no environment. An annotation anchor emits only
		// when its note is exported, which is not known here: it does not count, as a wrong
		// error would block the export.
		return a.Role == ast.RoleVerse && (a.AnchorID != nil || a.IncludeInToc ||
			slices.ContainsFunc(n.Content, func(c ast.Node) bool { return c.Type != ast.NodeAnnotationAnchor }))
	}
	return false
}
