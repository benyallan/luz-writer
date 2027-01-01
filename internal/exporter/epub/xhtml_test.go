package epub

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	wsvc "github.com/benyallan/luz-writer/internal/workspace"
)

var updateXHTML = flag.Bool("update-xhtml", false, "rewrite testdata/xhtml/*.golden from the current output")

const (
	thisNode  = "01HZX4K9B6Q8V7N2M3P5R7T9W1"
	otherNode = "01HZX4K9B6Q8V7N2M3P5R7T9W2"
	lostNode  = "01HZX4K9B6Q8V7N2M3P5R7T9W3"
)

type fakeAnchors map[string]string // nodeId/anchorId -> snippet

func (f fakeAnchors) Resolve(nodeID, anchorID string) wsvc.CrossRefTarget {
	s, ok := f[nodeID+"/"+anchorID]
	return wsvc.CrossRefTarget{Exists: ok, NodeID: nodeID, AnchorID: anchorID, Snippet: s}
}

func testCtx() XHTMLContext {
	return XHTMLContext{
		FileForNode: map[string]string{thisNode: "sec-01.xhtml", otherNode: "sec-02.xhtml"},
		Anchors:     fakeAnchors{otherNode + "/intro": "Intro & <Overview>"},
		Language:    "pt-BR",
		Stylesheet:  "../assets/style.css",
	}
}

// decodeDoc parses a document the way the exporter reads node files (numbers as json.Number).
func decodeDoc(t *testing.T, content string) ast.Document {
	t.Helper()
	var d ast.Document
	src := `{"schemaVersion":"1.0.0","nodeId":"` + thisNode + `","doc":{"type":"doc","content":` + content + `},"annotations":[],"pluginData":{}}`
	if err := json.Unmarshal([]byte(src), &d); err != nil {
		t.Fatal(err)
	}
	return d
}

const fullDoc = `[
 {"type":"heading","attrs":{"role":"chapter","anchorId":"ch1","includeInToc":true},"content":[{"type":"text","text":"One & Only"}]},
 {"type":"heading","attrs":{"level":4},"content":[{"type":"text","text":"Level four"}]},
 {"type":"paragraph","attrs":{"role":"section","textAlign":"center"},"content":[{"type":"text","text":"A section"}]},
 {"type":"paragraph","attrs":{"role":"subsection"},"content":[{"type":"text","text":"A subsection"}]},
 {"type":"paragraph","attrs":{"textColor":"#AA00ff","textAlign":"justify","anchorId":"p1"},"content":[
   {"type":"text","text":"b","marks":[{"type":"bold"}]},
   {"type":"text","text":"i","marks":[{"type":"italic"}]},
   {"type":"text","text":"u","marks":[{"type":"underline"}]},
   {"type":"text","text":"s","marks":[{"type":"strike"}]},
   {"type":"text","text":"c","marks":[{"type":"code"}]},
   {"type":"text","text":"2","marks":[{"type":"superscript"}]},
   {"type":"text","text":"0","marks":[{"type":"subscript"}]},
   {"type":"text","text":"all","marks":[{"type":"strike"},{"type":"code"},{"type":"bold"},{"type":"italic"},{"type":"underline"}]},
   {"type":"hardBreak"},
   {"type":"text","text":"span ","marks":[{"type":"semanticSpan","attrs":{"anchorId":"sp","role":"org.example.term","textColor":"#112233"}}]},
   {"type":"annotationAnchor","attrs":{"id":"ann-1"}},
   {"type":"text","text":"continues","marks":[{"type":"bold"},{"type":"semanticSpan","attrs":{"anchorId":"sp","role":"org.example.term","textColor":"#112233"}}]}
 ]},
 {"type":"paragraph","content":[
   {"type":"text","text":"see "},
   {"type":"text","text":"there","marks":[{"type":"crossRef","attrs":{"targetNodeId":"` + otherNode + `","targetAnchorId":"intro","displayMode":"selection"}}]},
   {"type":"text","text":", "},
   {"type":"text","text":"title","marks":[{"type":"italic"},{"type":"crossRef","attrs":{"targetNodeId":"` + otherNode + `","targetAnchorId":"intro","displayMode":"target-title"}}]},
   {"type":"text","text":", "},
   {"type":"text","text":"here","marks":[{"type":"crossRef","attrs":{"targetNodeId":"` + thisNode + `","targetAnchorId":"p1","displayMode":"page-number"}}]},
   {"type":"text","text":", "},
   {"type":"text","text":"lost","marks":[{"type":"crossRef","attrs":{"targetNodeId":"` + lostNode + `","targetAnchorId":"x","displayMode":"selection"}}]},
   {"type":"text","text":", "},
   {"type":"text","text":"web","marks":[{"type":"externalLink","attrs":{"url":"\ufeff https://example.com/a?b=1&c=2 ","title":"Ex \"ample\""}}]},
   {"type":"text","text":", "},
   {"type":"text","text":"bad","marks":[{"type":"externalLink","attrs":{"url":"javascript:alert(1)","title":null}}]},
   {"type":"text","text":" end"},
   {"type":"footnote","attrs":{"id":"01HZX4K9B6Q8V7N2M3P5R7T9F1","pluginData":{}},"content":[
     {"type":"text","text":"Note "},{"type":"text","text":"one","marks":[{"type":"italic"}]}]},
   {"type":"text","text":" and"},
   {"type":"footnote","attrs":{"id":"01HZX4K9B6Q8V7N2M3P5R7T9F2","pluginData":{}},"content":[{"type":"text","text":"Note two"}]}
 ]},
 {"type":"blockquote","attrs":{"role":"epigraph"},"content":[{"type":"paragraph","content":[{"type":"text","text":"Quoted"}]}]},
 {"type":"semanticContainer","attrs":{"role":"org.example.box","textColor":"#000000"},"content":[{"type":"paragraph","attrs":{"role":"verse"},"content":[{"type":"text","text":"Verse"}]}]},
 {"type":"sceneBreak","attrs":{"ornament":"line"}},
 {"type":"sceneBreak"},
 {"type":"bookImage","attrs":{"assetPath":"assets/fig 1.png","caption":"A <fig> & caption","widthPercent":62.5,"anchorId":"fig-1"}},
 {"type":"bookImage","attrs":{"assetPath":"assets/plain.jpg","caption":null,"widthPercent":null,"anchorId":null}},
 {"type":"bulletList","content":[{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"dot"}]}]}]},
 {"type":"orderedList","attrs":{"start":3},"content":[{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"three"}]}]}]},
 {"type":"heading","attrs":{"role":"section","level":4,"anchorId":"sec-l4"},"content":[{"type":"text","text":"Section heading at level 4"}]},
 {"type":"heading","attrs":{"role":"epigraph","level":3},"content":[{"type":"text","text":"Epigraph heading"}]},
 {"type":"heading","attrs":{"role":"org.example.title","level":2},"content":[{"type":"text","text":"Plugin heading"}]},
 {"type":"paragraph","attrs":{"role":"verse","anchorId":"fn-1"},"content":[
   {"type":"text","text":"line one","marks":[{"type":"semanticSpan","attrs":{"anchorId":"v1","role":null}}]},
   {"type":"hardBreak","marks":[{"type":"semanticSpan","attrs":{"anchorId":"v1"}}]},
   {"type":"text","text":"line two","marks":[{"type":"semanticSpan","attrs":{"anchorId":"v1"}}]},
   {"type":"footnote","attrs":{"id":"01HZX4K9B6Q8V7N2M3P5R7T9F3","pluginData":{}},"content":[{"type":"text","text":"Verse note"}]},
   {"type":"text","text":" both","marks":[{"type":"externalLink","attrs":{"url":"https://example.com","title":null}},{"type":"crossRef","attrs":{"targetNodeId":"` + otherNode + `","targetAnchorId":"intro","displayMode":"selection"}}]}
 ]},
 {"type":"orderedList","attrs":{"start":1},"content":[{"type":"listItem","content":[{"type":"paragraph","content":[{"type":"text","text":"one"}]}]}]},
 {"type":"table","content":[{"type":"tableRow","content":[{"type":"tableHeader","content":[{"type":"paragraph","content":[{"type":"text","text":"Only header"}]}]}]}]},
 {"type":"table","content":[
   {"type":"tableRow","content":[{"type":"tableHeader","content":[{"type":"paragraph","content":[{"type":"text","text":"H1"}]}]},{"type":"tableHeader","content":[{"type":"paragraph","content":[{"type":"text","text":"H2"}]}]}]},
   {"type":"tableRow","content":[{"type":"tableCell","attrs":{"colspan":2,"rowspan":1},"content":[{"type":"paragraph","content":[{"type":"text","text":"wide"}]}]}]}
 ]}
]`

func TestRenderSection_Golden(t *testing.T) {
	got, err := RenderSection(decodeDoc(t, fullDoc), `Chapter <1> & "more"`, testCtx())
	if err != nil {
		t.Fatal(err)
	}
	golden := filepath.Join("testdata", "xhtml", "full.xhtml.golden")
	if *updateXHTML {
		if err := os.MkdirAll(filepath.Dir(golden), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(golden, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("output differs from golden:\n%s", got)
	}
	assertWellFormed(t, got)
	assertUniqueIDs(t, got)
}

// assertUniqueIDs fails when two elements of data share an id (LW-237).
func assertUniqueIDs(t *testing.T, data []byte) {
	t.Helper()
	seen := map[string]bool{}
	dec := xml.NewDecoder(bytes.NewReader(data))
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		if el, ok := tok.(xml.StartElement); ok {
			for _, a := range el.Attr {
				if a.Name.Local == "id" {
					if seen[a.Value] {
						t.Fatalf("duplicate id %q:\n%s", a.Value, data)
					}
					seen[a.Value] = true
				}
			}
		}
	}
}

func assertWellFormed(t *testing.T, data []byte) {
	t.Helper()
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = true
	for {
		_, err := dec.Token()
		if err == io.EOF {
			return
		}
		if err != nil {
			t.Fatalf("not well-formed XML: %v\n%s", err, data)
		}
	}
}

// TestRenderSection_ExternalLinks: every URL that PF-LNK-007 allows is a link (LW-267).
func TestRenderSection_ExternalLinks(t *testing.T) {
	for _, c := range []struct{ url, href string }{
		{"https://e.x/a?b=1&c=2#d", "https://e.x/a?b=1&amp;c=2#d"},
		{"https://e.x/50%", "https://e.x/50%25"},
		{"https://e.x/50%2", "https://e.x/50%252"},
		{"https://e.x/%zz%C3%a9", "https://e.x/%25zz%C3%a9"},
		{"https://e.x/%2z", "https://e.x/%252z"},
		{"https://e.x/a b", "https://e.x/a%20b"},
		{`https://e.x/\{}^"<>` + "`|", "https://e.x/%5C%7B%7D%5E%22%3C%3E%60%7C"},
		{"https://exämple.com/ação", "https://exämple.com/ação"},
		{"https://e.x/\uFFFEa\uFFFF%\uFFFD", "https://e.x/%EF%BF%BEa%EF%BF%BF%25\uFFFD"},
		{"https://e.x:port/", "https://e.x:port/"},
		{"mailto:a@e.x?subject=50% off", "mailto:a@e.x?subject=50%25%20off"},
		{"HTTPS://E.X", "HTTPS://E.X"},
		{"javascript:alert(1)", ""},
		{"https:", ""},
		{"java\u200bscript:x", ""},
		{"https://e.x/\x01", ""},
	} {
		if allowed := ast.LinkURLProblem(c.url) == ""; allowed != (c.href != "") {
			t.Fatalf("%q: the policy allows it: %v", c.url, allowed)
		}
		doc := decodeDoc(t, `[]`)
		doc.Doc.Content = []ast.Node{{Type: ast.NodeParagraph, Content: []ast.Node{{
			Type: ast.NodeText, Text: "x", Marks: []ast.Mark{{Type: ast.MarkExternalLink, Attrs: map[string]any{"url": c.url}}},
		}}}}
		data, err := RenderSection(doc, "T", testCtx())
		if err != nil {
			t.Fatal(err)
		}
		assertWellFormed(t, data)
		want := `<a href="` + c.href + `">x</a>`
		if c.href == "" {
			if bytes.Contains(data, []byte("<a ")) {
				t.Errorf("%q became a link: %s", c.url, data)
			}
		} else if !bytes.Contains(data, []byte(want)) {
			t.Errorf("%q: no %s in %s", c.url, want, data)
		}
	}
}

// A comment of the author changes nothing in the book (LW-346).
func TestRenderSection_AnnotationAnchorChangesNothing(t *testing.T) {
	render := func(content string) string {
		t.Helper()
		data, err := RenderSection(decodeDoc(t, `[{"type":"paragraph","content":[`+content+`]}]`), "T", testCtx())
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	const anchor = `,{"type":"annotationAnchor","attrs":{"id":"c"}}`
	for _, marks := range []string{``, `,"marks":[]`, `,"marks":[{"type":"externalLink","attrs":{"url":"https://e.x"}}]`, `,"marks":[{"type":"bold"},{"type":"semanticSpan","attrs":{"role":"none","anchorId":"here"}}]`} {
		text := func(s string) string { return `{"type":"text","text":"` + s + `"` + marks + `}` }
		want := render(text("one two"))
		for _, got := range []string{
			render(text("one ") + anchor + `,` + text("two")),
			render(text("o") + anchor + anchor + `,` + text("ne ") + anchor + `,` + text("two") + anchor),
			render(anchor[1:] + `,` + text("one two")),
		} {
			if got != want {
				t.Errorf("marks %q:\ngot  %s\nwant %s", marks, got, want)
			}
		}
	}
	// Another formatting, or a break, still ends the text.
	got := render(`{"type":"text","text":"a"}` + anchor + `,{"type":"text","text":"b","marks":[{"type":"bold"}]},{"type":"hardBreak"},{"type":"text","text":"c"}`)
	if !strings.Contains(got, "a<strong>b</strong><br/>c") {
		t.Errorf("got %s", got)
	}
}

func TestRenderSection_EscapesMarkupInText(t *testing.T) {
	doc := decodeDoc(t, `[{"type":"paragraph","attrs":{"anchorId":"a\"><script>x</script>"},"content":[
		{"type":"text","text":"<script>alert('x')</script> & \u0001"}]}]`)
	got, err := RenderSection(doc, "<script>t</script>", testCtx())
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(got, []byte("<script")) {
		t.Fatalf("unescaped script tag:\n%s", got)
	}
	assertWellFormed(t, got)
	// The escaped text reads back as the original.
	var page struct {
		Body struct {
			P string `xml:"p"`
		} `xml:"body"`
	}
	if err := xml.Unmarshal(got, &page); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(page.Body.P, "<script>alert('x')</script> & ") {
		t.Fatalf("text round trip = %q", page.Body.P)
	}
}

func TestRenderSection_Rejects(t *testing.T) {
	cases := []struct {
		name, content string
		want          error
	}{
		{"unknown block", `[{"type":"video"}]`, ErrUnsupportedNode},
		{"unknown inline", `[{"type":"paragraph","content":[{"type":"emoji"}]}]`, ErrUnsupportedNode},
		{"unknown mark", `[{"type":"paragraph","content":[{"type":"text","text":"x","marks":[{"type":"blink"}]}]}]`, ErrUnsupportedNode},
		{"bad color", `[{"type":"paragraph","attrs":{"textColor":"red"},"content":[]}]`, ErrInvalidAttr},
		{"bad span color", `[{"type":"paragraph","content":[{"type":"text","text":"x","marks":[{"type":"semanticSpan","attrs":{"textColor":"#12"}}]}]}]`, ErrInvalidAttr},
		{"bad align", `[{"type":"paragraph","attrs":{"textAlign":"middle"}}]`, ErrInvalidAttr},
		{"bad level", `[{"type":"heading","attrs":{"level":7}}]`, ErrInvalidAttr},
		{"section role on container", `[{"type":"blockquote","attrs":{"role":"chapter"},"content":[]}]`, ErrInvalidAttr},
		{"bad ornament", `[{"type":"sceneBreak","attrs":{"ornament":"stars"}}]`, ErrInvalidAttr},
		{"asset outside assets", `[{"type":"bookImage","attrs":{"assetPath":"../secret.png"}}]`, ErrInvalidAttr},
		{"empty asset", `[{"type":"bookImage","attrs":{"assetPath":""}}]`, ErrInvalidAttr},
		{"bad width", `[{"type":"bookImage","attrs":{"assetPath":"assets/a.png","widthPercent":120}}]`, ErrInvalidAttr},
		{"bad start", `[{"type":"orderedList","attrs":{"start":1.5},"content":[]}]`, ErrInvalidAttr},
		{"list child", `[{"type":"bulletList","content":[{"type":"paragraph"}]}]`, ErrUnsupportedNode},
		{"row child", `[{"type":"table","content":[{"type":"paragraph"}]}]`, ErrUnsupportedNode},
		{"cell child", `[{"type":"table","content":[{"type":"tableRow","content":[{"type":"paragraph"}]}]}]`, ErrUnsupportedNode},
		{"bad colspan", `[{"type":"table","content":[{"type":"tableRow","content":[{"type":"tableCell","attrs":{"colspan":0}}]}]}]`, ErrInvalidAttr},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := RenderSection(decodeDoc(t, tc.content), "t", testCtx())
			if !errors.Is(err, tc.want) || out != nil {
				t.Fatalf("RenderSection = %q, %v; want nil, %v", out, err, tc.want)
			}
			var re *RenderError
			if !errors.As(err, &re) || re.NodeType == "" {
				t.Fatalf("error %v is not a located *RenderError", err)
			}
		})
	}
}

func TestRenderSection_FootnoteNumbersRestartPerSection(t *testing.T) {
	doc := decodeDoc(t, `[{"type":"paragraph","content":[{"type":"text","text":"x"},
		{"type":"footnote","attrs":{"id":"f"},"content":[{"type":"text","text":"n"}]}]}]`)
	for range 2 {
		got, err := RenderSection(doc, "t", XHTMLContext{})
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(got, []byte(`id="_fn-1"`)) || bytes.Contains(got, []byte(`_fn-2`)) {
			t.Fatalf("footnote numbering:\n%s", got)
		}
		if bytes.Contains(got, []byte("<link")) || bytes.Contains(got, []byte("lang=")) {
			t.Fatalf("empty context wrote a stylesheet or language:\n%s", got)
		}
	}
}

// LW-252: HeadingOffset shifts sectioning headings like texgen's BaseHeadingOffset.
func TestRenderSection_HeadingOffset(t *testing.T) {
	doc := decodeDoc(t, `[
		{"type":"paragraph","attrs":{"role":"chapter"},"content":[{"type":"text","text":"C"}]},
		{"type":"heading","attrs":{"role":"section"},"content":[{"type":"text","text":"S"}]},
		{"type":"heading","attrs":{"level":5},"content":[{"type":"text","text":"H5"}]},
		{"type":"heading","attrs":{"level":3,"role":"epigraph"},"content":[{"type":"text","text":"E"}]},
		{"type":"paragraph","content":[{"type":"text","text":"P"}]}]`)
	cases := []struct {
		offset int
		want   []string
	}{
		{0, []string{"<h1>C</h1>", "<h2>S</h2>", "<h5>H5</h5>", `<h3 class="epigraph">E</h3>`, "<p>P</p>"}},
		{1, []string{"<h2>C</h2>", "<h3>S</h3>", "<h6>H5</h6>", `<h3 class="epigraph">E</h3>`, "<p>P</p>"}},
		{4, []string{"<h5>C</h5>", "<h6>S</h6>", "<h6>H5</h6>", `<h3 class="epigraph">E</h3>`}},
		{-3, []string{"<h1>C</h1>", "<h2>S</h2>"}},
		{9, []string{"<h6>C</h6>"}},
	}
	for _, c := range cases {
		ctx := testCtx()
		ctx.HeadingOffset = c.offset
		got, err := RenderSection(doc, "t", ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range c.want {
			if !bytes.Contains(got, []byte(w)) {
				t.Errorf("offset %d: missing %s in\n%s", c.offset, w, got)
			}
		}
	}
}
