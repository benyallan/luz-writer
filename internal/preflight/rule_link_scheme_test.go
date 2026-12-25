package preflight

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	"github.com/benyallan/luz-writer/internal/platform/ids"
)

const lnkNode = "01J0000000000000000000LNK1"

func lnkMark(url any) ast.Mark {
	return ast.Mark{Type: ast.MarkExternalLink, Attrs: map[string]any{"url": url}}
}

func lnkCheck(blocks ...ast.Node) []PreFlightDiagnostic {
	return LinkSchemeRule{}.Check(Input{Docs: []ast.Document{refDoc(lnkNode, blocks...)}})
}

func TestLinkSchemeRule_Code(t *testing.T) {
	if got := (LinkSchemeRule{}).Code(); got != "PF-LNK-007" {
		t.Fatalf("Code() = %q", got)
	}
}

func TestLinkSchemeRule_AllowedSchemesAreClean(t *testing.T) {
	t.Parallel()
	for _, url := range []string{
		"https://example.com/a?b=c#frag", "http://example.com", "mailto:a@example.com",
		"HTTPS://EXAMPLE.COM", "Mailto:x@y.z", "  https://padded.example  ", "\thttp://tab.example\n",
		"\u00a0https://nbsp.example", "\ufeffhttps://bom.example",
	} {
		if d := lnkCheck(refPara("", refText("x", lnkMark(url)))); d != nil {
			t.Errorf("%q: %+v", url, d)
		}
	}
}

func TestLinkSchemeRule_DisallowedURLsAreErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ url, want string }{
		{"run:calc.exe", `scheme "run"`},
		{"RUN:calc.exe", `scheme "run"`},
		{"file:///etc/passwd", `scheme "file"`},
		{"javascript:alert(1)", `scheme "javascript"`},
		{"data:text/html,x", `scheme "data"`},
		{"ftp://example.com", `scheme "ftp"`},
		{"chapter2.pdf", "must start with an http, https or mailto scheme"},
		{"../other.pdf", "must start with an http, https or mailto scheme"},
		{"/abs/path", "must start with an http, https or mailto scheme"},
		{"", "must start with an http, https or mailto scheme"},
		{"1http://x", "must start with an http, https or mailto scheme"},
		{"java\tscript:alert(1)", "control characters"},
		{"\x01https://x", "control characters"},
		{"https\u200b://x", "control characters"},
		{"\xffhttps://x", "valid UTF-8"},
		{"https:", "must have a target after the scheme"},
	} {
		d := lnkCheck(refPara("", refText("x", lnkMark(tc.url))))
		if len(d) != 1 || d[0].Severity != SeverityError || d[0].RuleCode != "PF-LNK-007" || !strings.Contains(d[0].Message, tc.want) {
			t.Errorf("%q: %+v, want one error containing %q", tc.url, d, tc.want)
			continue
		}
		if d[0].FilePath != nodeFile(lnkNode) || !strings.Contains(d[0].Message, lnkNode) || !strings.Contains(d[0].Message, "doc.content[0].content[0]") {
			t.Errorf("%q: location %q / %q", tc.url, d[0].FilePath, d[0].Message)
		}
		if d[0].Suggestion == "" {
			t.Errorf("%q: no suggestion", tc.url)
		}
	}
}

// TestLinkSchemeRule_AgreesWithSave: a document that can be saved has no PF-LNK-007 error, and one
// that cannot because of a URL has one (LW-251).
func TestLinkSchemeRule_AgreesWithSave(t *testing.T) {
	t.Parallel()
	pads := []string{"", " ", "\t\n", "\u00a0", "\u0085", "\u3000", "\ufeff", "\x01", "\x7f", "\u200b", "\u202e", "\xff"}
	urls := []string{"https://e.x/a", "HTTP://e.x", "mailto:a@e.x", "https:", "run:x", "file:///x", "javascript:x", "data:,", "a.pdf", "//e.x", "", ":x", "1http://x", "https://e.x/#a#b"}
	allowed := 0
	for _, u := range urls {
		for _, before := range pads {
			for _, after := range pads {
				url := before + u + after
				para := refPara("", refText("x", lnkMark(url)))
				doc := ast.NewEmptyDocument(ids.New())
				doc.Doc.Content = []ast.Node{para}
				saved := ast.Validate(doc, ast.CoreRoles{}) == nil
				clean := !slices.ContainsFunc(lnkCheck(para), func(d PreFlightDiagnostic) bool { return d.Severity == SeverityError })
				if saved != clean {
					t.Errorf("%q: saved %v, passes preflight %v", url, saved, clean)
				}
				if saved {
					allowed++
				}
			}
		}
	}
	if allowed == 0 {
		t.Fatal("no URL was allowed")
	}
}

func TestLinkSchemeRule_LongURLIsCut(t *testing.T) {
	t.Parallel()
	for _, url := range []string{"data:image/png;base64," + strings.Repeat("é", 1000), strings.Repeat("a", 1000) + ":x", strings.Repeat("a", 1000)} {
		d := lnkCheck(refPara("", refText("x", lnkMark(url))))
		if len(d) != 1 || len(d[0].Message) > 500 || !strings.Contains(d[0].Message, "…") || !utf8.ValidString(d[0].Message) {
			t.Errorf("%.30q: %+v", url, d)
		}
	}
	exact := "file:" + strings.Repeat("a", 75)
	if d := lnkCheck(refPara("", refText("x", lnkMark(exact)))); len(d) != 1 || !strings.Contains(d[0].Message, `"`+exact+`"`) {
		t.Errorf("80 characters were cut: %+v", d)
	}
}

func TestLinkSchemeRule_NonStringURLIsAnError(t *testing.T) {
	t.Parallel()
	if d := lnkCheck(refPara("", refText("x", lnkMark(42)))); len(d) != 1 || d[0].Severity != SeverityError {
		t.Fatalf("got %+v", d)
	}
}

func TestLinkSchemeRule_SecondHashIsAWarning(t *testing.T) {
	t.Parallel()
	d := lnkCheck(refPara("", refText("x", lnkMark("https://example.com/#a#b"))))
	if len(d) != 1 || d[0].Severity != SeverityWarning || !strings.Contains(d[0].Message, `"#"`) {
		t.Fatalf("got %+v", d)
	}
	if d := lnkCheck(refPara("", refText("x", lnkMark("https://example.com/#a%23b")))); d != nil {
		t.Fatalf("one # flagged: %+v", d)
	}
}

func TestLinkSchemeRule_FindsLinksEverywhereOnce(t *testing.T) {
	t.Parallel()
	bold := ast.Mark{Type: ast.MarkBold}
	d := lnkCheck(
		// One link split by a bold run: reported once.
		refPara("", refText("a", lnkMark("run:x")), refText("b", lnkMark("run:x"), bold)),
		// Two links side by side with different URLs: both reported.
		refPara("", refText("a", lnkMark("file:a")), refText("b", lnkMark("file:b"))),
		// The same URL again after plain text: a new link.
		refPara("", refText("a", lnkMark("data:x")), refText(" "), refText("b", lnkMark("data:x"))),
		// Inside a footnote and a blockquote.
		refPara("", refFootnote(refText("n", lnkMark("javascript:x")))),
		refBlock(ast.NodeBlockquote, "", refPara("", refText("q", lnkMark("ftp://x")))),
	)
	var at []string
	for _, x := range d {
		at = append(at, x.Message[strings.Index(x.Message, " at ")+4:strings.Index(x.Message, " in node")])
	}
	want := []string{
		"doc.content[0].content[0]",
		"doc.content[1].content[0]", "doc.content[1].content[1]",
		"doc.content[2].content[0]", "doc.content[2].content[2]",
		"doc.content[3].content[0].content[0]",
		"doc.content[4].content[0].content[0]",
	}
	if strings.Join(at, "|") != strings.Join(want, "|") {
		t.Fatalf("reported at\n%v\nwant\n%v", at, want)
	}
}

func TestLinkSchemeRule_ReadsEachNodeOnce(t *testing.T) {
	t.Parallel()
	doc := refDoc(lnkNode, refPara("", refText("x", lnkMark("run:x"))))
	if d := (LinkSchemeRule{}).Check(Input{Docs: []ast.Document{doc, doc}}); len(d) != 1 {
		t.Fatalf("got %d diagnostics", len(d))
	}
}
