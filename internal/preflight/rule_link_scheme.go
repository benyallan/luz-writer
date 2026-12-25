package preflight

import (
	"fmt"
	"strings"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
)

// LinkSchemeRule is PF-LNK-007 (D-17): an author-supplied link must never become an
// executable or local-file PDF action. It checks the url of every externalLink mark in the
// documents of Input.Docs (footnote bodies included):
//
//   - an error when ast.LinkURLProblem refuses it, exactly the URLs that saving a document
//     refuses (LW-251). That covers run: (hyperref emits a PDF /Launch action), file:,
//     javascript:, data:, any other scheme, and scheme-less or relative URLs (hyperref turns
//     them into /GoToR);
//   - a warning for an allowed URL with more than one "#", whose tail after the second "#"
//     is lost.
//
// A link split over adjacent text nodes (other marks change in between) is reported once.
// The message names the node id and the block path (doc.content[i]...), never an absolute
// path. EscapeURL only escapes TeX syntax; this rule is the URL policy.
type LinkSchemeRule struct{}

// lnkRuleCode is the code of LinkSchemeRule.
const lnkRuleCode = "PF-LNK-007"

// Suggestions of LinkSchemeRule.
const (
	lnkSchemeSuggestion = "use an https:, http: or mailto: link, or remove the link"
	lnkHashSuggestion   = "percent-encode every \"#\" after the first as %23"
)

// lnkMaxShown is how many characters of a URL a message quotes: a data: URL can be megabytes long.
const lnkMaxShown = 80

// Code returns "PF-LNK-007".
func (LinkSchemeRule) Code() string { return lnkRuleCode }

// Check reports every disallowed externalLink url of in.Docs. The result is nil when every link
// is allowed.
func (LinkSchemeRule) Check(in Input) []PreFlightDiagnostic {
	var out []PreFlightDiagnostic
	seen := map[string]bool{}
	for _, doc := range in.Docs {
		if seen[doc.NodeID] {
			continue // a node is read once; the first document wins
		}
		seen[doc.NodeID] = true
		file := "nodes/" + doc.NodeID + ".ast.json"
		ast.Walk(doc.Doc, func(p []int, n ast.Node) bool {
			prev, havePrev := "", false
			for i, c := range n.Content {
				url, ok := externalLinkURL(c)
				if !ok {
					havePrev = false
					continue
				}
				if havePrev && url == prev {
					continue // the same link continued in the next text node
				}
				prev, havePrev = url, true
				path := append(append([]int(nil), p...), i)
				at := fmt.Sprintf("externalLink %q at %s in node %s", shownURL(url), nodePath(path), doc.NodeID)
				sev, msg, sugg := linkProblem(url)
				if msg == "" {
					continue
				}
				out = append(out, PreFlightDiagnostic{
					RuleCode:   lnkRuleCode,
					Severity:   sev,
					FilePath:   file,
					Message:    at + " " + msg,
					Suggestion: sugg,
					AnchorID:   nearestAnchor(doc.Doc, path),
				})
			}
			return true
		})
	}
	return out
}

// externalLinkURL returns the url of c's externalLink mark. ok is false when c has none; a url
// that is not a string is returned as "" (and reported as scheme-less).
func externalLinkURL(c ast.Node) (url string, ok bool) {
	for _, m := range c.Marks {
		if m.Type == ast.MarkExternalLink {
			s, _ := m.Attrs["url"].(string)
			return s, true
		}
	}
	return "", false
}

// shownURL is url cut to lnkMaxShown characters.
func shownURL(url string) string {
	n := 0
	for i := range url {
		if n == lnkMaxShown {
			return url[:i] + "…"
		}
		n++
	}
	return url
}

// linkProblem classifies url: msg is "" when the link is fine.
func linkProblem(url string) (sev DiagnosticSeverity, msg, sugg string) {
	t := ast.TrimLinkURL(url)
	if problem := ast.LinkURLProblem(url); problem != "" {
		// The scheme ast quotes can be as long as the URL.
		msg = "is not allowed: " + shownURL(problem)
		switch scheme, _, found := strings.Cut(t, ":"); {
		case strings.EqualFold(scheme, "run"):
			msg += "; it would launch a program from the PDF"
		case !found:
			msg += "; a relative link becomes a PDF action that opens a local file"
		}
		return SeverityError, msg, lnkSchemeSuggestion
	}
	if strings.Count(t, "#") > 1 {
		return SeverityWarning, "has more than one \"#\": the part after the second one is lost", lnkHashSuggestion
	}
	return "", "", ""
}
