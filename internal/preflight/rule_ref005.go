package preflight

import (
	"fmt"
	"slices"
	"strings"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
)

// ReferenceRule is PF-REF-005: it checks that the anchors of one compiled
// unit are unique and that every reference in it has a target.
//
// The unit is the set of documents named by Input.ScopeNodeIDs (every
// document in Input.Docs when it is nil). Input.Docs should hold every
// content document of the project, so a target in a document outside the
// unit can be told apart from a missing one. Anchors and TeX labels share
// one namespace, because the emitter writes every anchorId as \label{id}:
//
//   - an anchorId or `\label` defined more than once in the unit: an error
//     at each definition;
//   - a crossRef whose (targetNodeId, targetAnchorId) is an anchor of a
//     document outside the unit: a warning, "target excluded from this
//     composition", as in split_per_node each unit is a separate TeX build;
//   - a crossRef whose target is not an anchor of targetNodeId: an error,
//     even when another node holds that anchorId;
//   - a `\ref` or `\pageref` in Input.Source whose label is neither a
//     `\label` of the source nor an anchor of the unit: a warning when an
//     excluded document has that anchor, an error otherwise.
//
// Anchors are found as the workspace AnchorIndex finds them: the anchorId
// of paragraph, heading, blockquote, semanticContainer and bookImage, and
// the anchorId of a semanticSpan mark, footnote bodies included, counted
// once over adjacent inline siblings. annotationAnchor ids are not
// reference targets (D-31). TeX is read with Lex, so labels in comments
// and verbatim material are ignored, and arguments that are not literal
// text or hold a `#` parameter are skipped. A crossRef split over adjacent
// text nodes is checked once.
type ReferenceRule struct{}

// refRuleCode is the code of ReferenceRule.
const refRuleCode = "PF-REF-005"

// Suggestions of ReferenceRule.
const (
	refDuplicateSuggestion = "rename the anchor so each anchorId and \\label is unique in the composition"
	refExcludedSuggestion  = "add the target node to the composition or remove the reference"
	refMissingSuggestion   = "point the reference at an existing anchor or remove it"
)

// Code returns "PF-REF-005".
func (ReferenceRule) Code() string { return refRuleCode }

// refAnchor is one anchor found in a document.
type refAnchor struct {
	id   string
	path []int // Walk path of the node carrying the anchor
}

// refCrossRef is one crossRef found in a document.
type refCrossRef struct {
	nodeID, anchorID string
	path             []int // Walk path of the first text node carrying it
}

// refLabel is one literal `\label`, `\ref` or `\pageref` in the source.
type refLabel struct {
	cmd, name string
	line, col int
}

// Check reports every duplicate anchor and unresolved reference of the
// unit. The result is nil when the unit is clean.
func (ReferenceRule) Check(in Input) []PreFlightDiagnostic {
	inScope := refScope(in)

	// anchorsOf maps node id => anchor ids of that node, over every
	// document; scopeCount counts the definitions of each label in the
	// unit, TeX labels included; excluded holds anchor ids defined only
	// outside the unit.
	anchorsOf := map[string]map[string]bool{}
	scopeCount := map[string]int{}
	seen := map[string]bool{}
	var scoped []ast.Document
	for _, doc := range in.Docs {
		if seen[doc.NodeID] {
			continue // a node is read once; the first document wins
		}
		seen[doc.NodeID] = true
		set := map[string]bool{}
		anchors, _ := refWalk(doc.Doc)
		for _, a := range anchors {
			set[a.id] = true
			if inScope(doc.NodeID) {
				scopeCount[a.id]++
			}
		}
		anchorsOf[doc.NodeID] = set
		if inScope(doc.NodeID) {
			scoped = append(scoped, doc)
		}
	}
	excluded := map[string]bool{}
	for nodeID, set := range anchorsOf {
		if inScope(nodeID) {
			continue
		}
		for id := range set {
			excluded[id] = true
		}
	}

	var labels []refLabel
	if in.Source != "" {
		labels = texLabels(Lex(in.Source))
		for _, l := range labels {
			if l.cmd == `\label` {
				scopeCount[l.name]++
			}
		}
	}

	var out []PreFlightDiagnostic
	for _, doc := range scoped {
		file := "nodes/" + doc.NodeID + ".ast.json"
		report := func(sev DiagnosticSeverity, msg, sugg, anchor string) {
			out = append(out, PreFlightDiagnostic{
				RuleCode:   refRuleCode,
				Severity:   sev,
				FilePath:   file,
				Message:    msg,
				Suggestion: sugg,
				AnchorID:   anchor,
			})
		}
		anchors, refs := refWalk(doc.Doc)
		for _, a := range anchors {
			if n := scopeCount[a.id]; n > 1 {
				report(SeverityError,
					fmt.Sprintf("anchor %q at %s is defined %d times in this composition", a.id, nodePath(a.path), n),
					refDuplicateSuggestion, a.id)
			}
		}
		for _, r := range refs {
			at := fmt.Sprintf("crossRef at %s targets anchor %q in node %s", nodePath(r.path), r.anchorID, r.nodeID)
			switch {
			case !anchorsOf[r.nodeID][r.anchorID]:
				report(SeverityError, at+", which is not found", refMissingSuggestion, nearestAnchor(doc.Doc, r.path))
			case !inScope(r.nodeID):
				report(SeverityWarning, at+": target excluded from this composition", refExcludedSuggestion, nearestAnchor(doc.Doc, r.path))
			}
		}
	}

	for _, l := range labels {
		report := func(sev DiagnosticSeverity, msg, sugg string) {
			out = append(out, PreFlightDiagnostic{
				RuleCode:   refRuleCode,
				Severity:   sev,
				FilePath:   in.FilePath,
				Line:       l.line,
				Column:     l.col,
				Message:    msg,
				Suggestion: sugg,
			})
		}
		at := fmt.Sprintf("%s{%s}", l.cmd, l.name)
		switch {
		case l.cmd == `\label`:
			if n := scopeCount[l.name]; n > 1 {
				report(SeverityError, fmt.Sprintf("%s is defined %d times in this composition", at, n), refDuplicateSuggestion)
			}
		case scopeCount[l.name] > 0:
		case excluded[l.name]:
			report(SeverityWarning, at+": target excluded from this composition", refExcludedSuggestion)
		default:
			report(SeverityError, at+" targets a label that is not found", refMissingSuggestion)
		}
	}

	if len(out) == 0 {
		return nil
	}
	SortDiagnostics(out)
	return out
}

// refScope returns the membership test of in.ScopeNodeIDs; with a nil
// scope every node is in it.
func refScope(in Input) func(string) bool {
	if in.ScopeNodeIDs == nil {
		return func(string) bool { return true }
	}
	set := make(map[string]bool, len(in.ScopeNodeIDs))
	for _, id := range in.ScopeNodeIDs {
		set[id] = true
	}
	return func(id string) bool { return set[id] }
}

// refWalk returns the anchors and crossRefs of root in document order.
// Anchors follow workspace.collectAnchors: block anchorIds, bookImage
// anchorIds, and semanticSpan anchorIds on inline children counted once
// over adjacent siblings. A crossRef repeated on adjacent inline siblings
// is one reference.
func refWalk(root ast.Node) (anchors []refAnchor, refs []refCrossRef) {
	ast.Walk(root, func(p []int, n ast.Node) bool {
		if id := refBlockAnchor(n); id != "" {
			anchors = append(anchors, refAnchor{id: id, path: slices.Clone(p)})
		}
		prevSpan := ""
		var prevRef *refCrossRef
		for i, c := range n.Content {
			child := append(append([]int(nil), p...), i)
			id := refSpanAnchor(c)
			if id != "" && id != prevSpan {
				anchors = append(anchors, refAnchor{id: id, path: child})
			}
			prevSpan = id

			r, ok := refCrossRefOf(c)
			if ok && (prevRef == nil || prevRef.nodeID != r.nodeID || prevRef.anchorID != r.anchorID) {
				r.path = child
				refs = append(refs, r)
			}
			if ok {
				prevRef = &r
			} else {
				prevRef = nil
			}
		}
		return true
	})
	return anchors, refs
}

// refBlockAnchor returns the anchorId of n when n is a block that can carry one, or "".
func refBlockAnchor(n ast.Node) string {
	switch n.Type {
	case ast.NodeParagraph, ast.NodeHeading, ast.NodeBlockquote, ast.NodeSemanticContainer, ast.NodeBookImage:
		id, _ := n.Attrs[ast.AttrAnchorID].(string)
		return id
	}
	return ""
}

// nearestAnchor returns the anchorId of the node at the Walk path p of root or, when it has
// none, of its closest ancestor that has one: the place the editor opens for a diagnostic at p.
// It is "" when no node on the path has an anchor.
func nearestAnchor(root ast.Node, p []int) string {
	found, n := "", root
	for _, i := range p {
		if i < 0 || i >= len(n.Content) {
			return found
		}
		n = n.Content[i]
		if id := refBlockAnchor(n); id != "" {
			found = id
		}
		if id := refSpanAnchor(n); id != "" {
			found = id
		}
	}
	return found
}

// refSpanAnchor returns the anchorId of the first semanticSpan mark of c,
// or "" when it has none (workspace.spanAnchor).
func refSpanAnchor(c ast.Node) string {
	for _, m := range c.Marks {
		if m.Type == ast.MarkSemanticSpan {
			id, _ := m.Attrs[ast.AttrAnchorID].(string)
			return id
		}
	}
	return ""
}

// refCrossRefOf returns the target of the first crossRef mark of c. ok is
// false when c has none or its target attributes are not strings (AST
// validation reports those).
func refCrossRefOf(c ast.Node) (r refCrossRef, ok bool) {
	for _, m := range c.Marks {
		if m.Type != ast.MarkCrossRef {
			continue
		}
		node, okN := m.Attrs["targetNodeId"].(string)
		anchor, okA := m.Attrs["targetAnchorId"].(string)
		if !okN || !okA {
			return refCrossRef{}, false
		}
		return refCrossRef{nodeID: node, anchorID: anchor}, true
	}
	return refCrossRef{}, false
}

// texLabels returns every `\label`, `\ref` and `\pageref` of toks whose
// argument is literal text without a `#` parameter, in source order. A
// star after `\ref` or `\pageref` (hyperref's unlinked form) is skipped.
func texLabels(toks []Token) []refLabel {
	var out []refLabel
	for i, t := range toks {
		if t.Kind != Command {
			continue
		}
		switch t.Value {
		case `\label`, `\ref`, `\pageref`:
		default:
			continue
		}
		name, ok := labelArg(toks, i+1, t.Value != `\label`)
		if !ok || name == "" || strings.Contains(name, "#") {
			continue
		}
		out = append(out, refLabel{cmd: t.Value, name: name, line: t.Line, col: t.Column})
	}
	return out
}

// labelArg reads the braced label argument starting at toks[i], after
// the space TeX skips and, when star is true, an optional `*`. ok is
// false when the argument is missing or holds anything but text.
func labelArg(toks []Token, i int, star bool) (string, bool) {
	i, rest := skipArgSpace(toks, i, "")
	if star && strings.HasPrefix(rest, "*") {
		i, rest = skipArgSpace(toks, i, rest[1:])
	}
	if rest != "" || i >= len(toks) || toks[i].Kind != BeginGroup {
		return "", false
	}
	var b strings.Builder
	for i++; i < len(toks); i++ {
		switch toks[i].Kind {
		case Text:
			b.WriteString(toks[i].Value)
		case EndGroup:
			return strings.TrimSpace(b.String()), true
		default:
			return "", false
		}
	}
	return "", false
}
