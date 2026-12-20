package preflight

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
)

// LinkSchemeRule is PF-LNK-007 (D-17): an author-supplied link must never become an
// executable or local-file PDF action. It checks the url of every externalLink mark in the
// documents of Input.Docs (footnote bodies included):
//
//   - an error unless the scheme, read after trimming surrounding spaces and control
//     characters and compared case-insensitively, is https, http or mailto. That covers run:
//     (hyperref emits a PDF /Launch action), file:, javascript:, data:, any other scheme,
//     and scheme-less or relative URLs (hyperref turns them into /GoToR); a control
//     character left inside the URL, or nothing after the colon, is an error too;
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

// lnkSchemes are the allowed schemes, lowercase.
var lnkSchemes = map[string]bool{"https": true, "http": true, "mailto": true}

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
				at := fmt.Sprintf("externalLink %q at %s in node %s", url, nodePath(path), doc.NodeID)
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

// linkProblem classifies url: msg is "" when the link is fine.
func linkProblem(url string) (sev DiagnosticSeverity, msg, sugg string) {
	t := strings.TrimFunc(url, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) || r == '\ufeff' })
	for _, r := range t {
		if unicode.IsControl(r) {
			return SeverityError, "contains a control character", lnkSchemeSuggestion
		}
	}
	scheme, rest, found := strings.Cut(t, ":")
	if !found || !isURLScheme(scheme) {
		return SeverityError, "has no scheme: a relative link becomes a PDF action that opens a local file", lnkSchemeSuggestion
	}
	scheme = strings.ToLower(scheme)
	if !lnkSchemes[scheme] {
		what := fmt.Sprintf("uses the scheme %q, which is not allowed (https, http or mailto)", scheme)
		if scheme == "run" {
			what += ": it would launch a program from the PDF"
		}
		return SeverityError, what, lnkSchemeSuggestion
	}
	if rest == "" {
		return SeverityError, "has nothing after the scheme", lnkSchemeSuggestion
	}
	if strings.Count(t, "#") > 1 {
		return SeverityWarning, "has more than one \"#\": the part after the second one is lost", lnkHashSuggestion
	}
	return "", "", ""
}

// isURLScheme reports whether s is an RFC 3986 scheme: ALPHA *( ALPHA / DIGIT / "+" / "-" / "." ).
func isURLScheme(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z':
		case i > 0 && ('0' <= c && c <= '9' || c == '+' || c == '-' || c == '.'):
		default:
			return false
		}
	}
	return s != ""
}
