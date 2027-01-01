package ast_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	"github.com/benyallan/luz-writer/internal/domain/workspace"
)

// validBase is a small document that uses every node type and every attr rule of the closed
// schema. Every fixture in testdata/invalid is this document with exactly one defect.
const validBase = `{
  "schemaVersion": "1.0.0",
  "nodeId": "01JABCDEFGHJKMNPQRSTVWXYZ0",
  "doc": {
    "type": "doc",
    "content": [
      {
        "type": "paragraph",
        "attrs": {"role": "chapter", "includeInToc": true, "tocLevel": 1, "tocTitle": null, "anchorId": "cap-01", "textColor": null, "textAlign": "justify", "pluginData": {}},
        "content": [
          {"type": "annotationAnchor", "attrs": {"id": "anc-1"}},
          {"type": "text", "text": "Hello"},
          {"type": "footnote", "attrs": {"id": "01JABCDEFGHJKMNPQRSTVWXYZ1", "pluginData": {}}, "content": [{"type": "text", "text": "note"}]},
          {"type": "text", "marks": [{"type": "externalLink", "attrs": {"url": "https://example.com/?a=1&b=2", "title": null}}], "text": "link"},
          {"type": "text", "marks": [{"type": "crossRef", "attrs": {"targetNodeId": "01JABCDEFGHJKMNPQRSTVWXYZ0", "targetAnchorId": "cap-01", "displayMode": "selection"}}], "text": "ref"},
          {"type": "text", "marks": [{"type": "semanticSpan", "attrs": {"role": "thought", "textColor": "#112233", "anchorId": "span-1", "pluginData": {}}}], "text": "span"}
        ]
      },
      {"type": "sceneBreak", "attrs": {"ornament": "asterism"}},
      {"type": "bookImage", "attrs": {"assetPath": "assets/fig.png", "caption": "Figure", "widthPercent": 80, "anchorId": "fig-1"}},
      {"type": "bulletList", "content": [{"type": "listItem", "content": [{"type": "paragraph", "content": [{"type": "text", "text": "item"}]}]}]},
      {"type": "table", "content": [{"type": "tableRow", "content": [
        {"type": "tableHeader", "content": [{"type": "paragraph", "content": [{"type": "text", "text": "H"}]}]},
        {"type": "tableCell", "content": [{"type": "paragraph"}]}
      ]}]},
      {"type": "heading", "attrs": {"level": 2, "role": "section"}, "content": [{"type": "text", "text": "Heading"}]},
      {"type": "blockquote", "content": [{"type": "paragraph", "content": [{"type": "text", "text": "quote"}]}]}
    ]
  },
  "annotations": [
    {"id": "ann-1", "layer": "notes", "anchorId": "anc-1", "authorType": "user", "authorId": "local-user", "kind": "comment", "body": "check", "resolved": false, "pluginData": {}}
  ],
  "pluginData": {}
}`

// testRoles is the core catalog plus one plugin block role and one plugin span role.
type testRoles struct{}

func (testRoles) IsBlockRole(r string) bool {
	return ast.CoreRoles{}.IsBlockRole(r) || r == "com.example.scene"
}

func (testRoles) IsSpanRole(r string) bool { return r == "thought" || r == "com.example.term" }

func decodeDoc(t *testing.T, b []byte) ast.NodeDocument {
	t.Helper()
	var d ast.NodeDocument
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return d
}

func baseDoc(t *testing.T) ast.NodeDocument {
	t.Helper()
	return decodeDoc(t, []byte(validBase))
}

func validationErrors(t *testing.T, err error) ast.ValidationErrors {
	t.Helper()
	if err == nil {
		t.Fatal("Validate returned nil, want errors")
	}
	if !errors.Is(err, ast.ErrValidationFailed) {
		t.Fatalf("error %v does not wrap ErrValidationFailed", err)
	}
	var ve ast.ValidationErrors
	if !errors.As(err, &ve) {
		t.Fatalf("error %T is not ValidationErrors", err)
	}
	return ve
}

// wantOne asserts err holds exactly one violation at path whose message contains msg.
func wantOne(t *testing.T, err error, path, msg string) {
	t.Helper()
	ve := validationErrors(t, err)
	if len(ve) != 1 {
		t.Fatalf("got %d errors, want 1: %v", len(ve), []ast.ValidationError(ve))
	}
	if ve[0].Path != path {
		t.Errorf("path = %q, want %q (message %q)", ve[0].Path, path, ve[0].Message)
	}
	if !strings.Contains(ve[0].Message, msg) {
		t.Errorf("message = %q, want it to contain %q", ve[0].Message, msg)
	}
}

func TestValidate_ValidBase_Passes(t *testing.T) {
	t.Parallel()
	if err := ast.Validate(baseDoc(t), testRoles{}); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestValidate_Spec02Example_Passes(t *testing.T) {
	t.Parallel()
	if err := ast.Validate(decodeFixture(t), testRoles{}); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestValidate_NewEmptyDocument_Passes(t *testing.T) {
	t.Parallel()
	if err := ast.Validate(ast.NewEmptyDocument("01JABCDEFGHJKMNPQRSTVWXYZ0"), nil); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

// invalidFixtures maps each testdata/invalid/<name>.ast.json to the single violation it must
// produce.
var invalidFixtures = []struct{ name, path, msg string }{
	{"unknown-node-type-script", "doc.content[0].content[6].type", "unknown node type \"script\""},
	{"unknown-mark-type", "doc.content[0].content[1].marks[0].type", "unknown mark type \"link\""},
	{"text-in-block-position", "doc.content[7].type", "\"text\" is not allowed in doc"},
	{"block-in-inline-position", "doc.content[0].content[6].type", "\"paragraph\" is not allowed in paragraph"},
	{"listitem-outside-list", "doc.content[7].type", "\"listItem\" is not allowed in doc"},
	{"nested-doc", "doc.content[7].type", "doc is only allowed as the root node"},
	{"root-not-doc", "doc.type", "root node must be \"doc\""},
	{"empty-doc", "doc.content", "doc must contain at least one block"},
	{"list-non-item-child", "doc.content[3].content[0].type", "\"paragraph\" is not allowed in bulletList"},
	{"listitem-without-leading-paragraph", "doc.content[3].content[0].content[0].type", "listItem must start with a paragraph"},
	{"table-row-bad-child", "doc.content[4].content[0].content[0].type", "\"paragraph\" is not allowed in tableRow"},
	{"empty-text", "doc.content[0].content[1].text", "text nodes must not be empty"},
	{"text-on-non-text", "doc.content[0].content[6].text", "only text nodes carry text"},
	{"marks-on-block", "doc.content[0].marks", "marks are only allowed on inline nodes"},
	{"duplicate-mark", "doc.content[0].content[1].marks[1].type", "duplicate mark \"bold\""},
	{"leaf-with-content", "doc.content[1].content", "sceneBreak nodes have no content"},
	{"schema-version", "schemaVersion", "must be \"1.0.0\""},
	{"node-id-not-ulid", "nodeId", "must be a ULID"},
	{"block-role-unknown", "doc.content[0].attrs.role", "unknown block role \"script\""},
	{"block-role-null", "doc.content[0].attrs.role", "unknown block role null"},
	{"toc-level-out-of-range", "doc.content[0].attrs.tocLevel", "must be an integer in 1..4, got 5"},
	{"toc-level-fraction", "doc.content[0].attrs.tocLevel", "must be an integer in 1..4, got 1.5"},
	{"include-in-toc-not-bool", "doc.content[0].attrs.includeInToc", "must be a boolean"},
	{"toc-title-not-string", "doc.content[0].attrs.tocTitle", "must be a string or null"},
	{"text-align-enum", "doc.content[0].attrs.textAlign", "must be one of inherit|left|center|right|justify"},
	{"text-color-not-hex", "doc.content[0].attrs.textColor", "must be null or a #RRGGBB color"},
	{"anchor-id-unsafe", "doc.content[0].attrs.anchorId", "must be null or a safe anchor"},
	{"anchor-id-duplicate", "doc.content[2].attrs.anchorId", "duplicate anchorId \"cap-01\" (first at doc.content[0].attrs.anchorId)"},
	{"plugin-data-not-object", "doc.content[0].attrs.pluginData", "must be an object"},
	{"plugin-namespace-not-object", "doc.content[0].attrs.pluginData.com.example.x", "namespace data must be an object"},
	{"heading-level", "doc.content[5].attrs.level", "must be an integer in 1..6"},
	{"ordered-list-start", "doc.content[7].attrs.start", "must be an integer"},
	{"scene-break-ornament", "doc.content[1].attrs.ornament", "must be one of asterism|blank|line, got \"stars\""},
	{"scene-break-ornament-missing", "doc.content[1].attrs.ornament", "must be one of asterism|blank|line, got null"},
	{"image-path-dotdot-inside-assets", "doc.content[2].attrs.assetPath", "must not contain \".\" or \"..\" segments"},
	{"image-path-parent", "doc.content[2].attrs.assetPath", "must be a relative path under \"assets/\""},
	{"image-path-absolute", "doc.content[2].attrs.assetPath", "must be a relative path under \"assets/\""},
	{"image-path-backslash", "doc.content[2].attrs.assetPath", "not backslashes"},
	{"image-path-outside-assets", "doc.content[2].attrs.assetPath", "must be a relative path under \"assets/\""},
	{"image-path-missing", "doc.content[2].attrs.assetPath", "must be a string, got null"},
	{"image-width-out-of-range", "doc.content[2].attrs.widthPercent", "must be a number in (0,100] or null, got 150"},
	{"image-caption-not-string", "doc.content[2].attrs.caption", "must be a string or null"},
	{"footnote-id-not-ulid", "doc.content[0].content[2].attrs.id", "footnote id must be a ULID"},
	{"footnote-nested", "doc.content[0].content[2].content[1].type", "footnotes must not be nested"},
	{"footnote-id-duplicate", "doc.content[0].content[6].attrs.id", "duplicate footnote id"},
	{"annotation-anchor-id-empty", "doc.content[0].content[6].attrs.id", "annotationAnchor id must be a non-empty string"},
	{"annotation-anchor-id-duplicate", "doc.content[0].content[6].attrs.id", "duplicate annotationAnchor id \"anc-1\""},
	{"span-role-unknown", "doc.content[0].content[5].marks[0].attrs.role", "unknown span role \"evil\""},
	{"span-text-color", "doc.content[0].content[5].marks[0].attrs.textColor", "must be null or a #RRGGBB color"},
	{"span-anchor-unsafe", "doc.content[0].content[5].marks[0].attrs.anchorId", "must be null or a safe anchor"},
	{"span-anchor-duplicate", "doc.content[0].content[5].marks[0].attrs.anchorId", "duplicate anchorId \"cap-01\" (first at doc.content[0].attrs.anchorId)"},
	{"external-link-javascript", "doc.content[0].content[3].marks[0].attrs.url", "scheme \"javascript\" is not allowed"},
	{"external-link-relative", "doc.content[0].content[3].marks[0].attrs.url", "must start with an http, https or mailto scheme"},
	{"external-link-missing-url", "doc.content[0].content[3].marks[0].attrs.url", "externalLink must have a url"},
	{"external-link-title-not-string", "doc.content[0].content[3].marks[0].attrs.title", "must be a string or null"},
	{"crossref-display-mode", "doc.content[0].content[4].marks[0].attrs.displayMode", "must be one of selection|target-title|page-number|section-number"},
	{"crossref-empty-target-anchor", "doc.content[0].content[4].marks[0].attrs.targetAnchorId", "must be a non-empty safe anchor"},
	{"crossref-target-node-not-ulid", "doc.content[0].content[4].marks[0].attrs.targetNodeId", "must be a ULID"},
	{"annotation-anchor-missing", "annotations[0].anchorId", "no annotationAnchor with id \"nope\" in doc"},
	{"annotation-id-duplicate", "annotations[1].id", "duplicate annotation id \"ann-1\""},
	{"annotation-id-empty", "annotations[0].id", "must be a non-empty string"},
	{"annotation-author-type", "annotations[0].authorType", "must be one of user|plugin"},
	{"annotation-kind", "annotations[0].kind", "must be one of comment|suggestion"},
	{"annotation-layer-empty", "annotations[0].layer", "must not be empty"},
	{"annotation-author-id-empty", "annotations[0].authorId", "must not be empty"},
}

func TestValidate_InvalidFixtures(t *testing.T) {
	t.Parallel()
	for _, tc := range invalidFixtures {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			b, err := os.ReadFile(filepath.Join("testdata", "invalid", tc.name+".ast.json"))
			if err != nil {
				t.Fatal(err)
			}
			wantOne(t, ast.Validate(decodeDoc(t, b), testRoles{}), tc.path, tc.msg)
		})
	}
}

func TestValidate_InvalidFixtures_AllListed(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob(filepath.Join("testdata", "invalid", "*.ast.json"))
	if err != nil {
		t.Fatal(err)
	}
	var onDisk, listed []string
	for _, f := range files {
		onDisk = append(onDisk, strings.TrimSuffix(filepath.Base(f), ".ast.json"))
	}
	for _, tc := range invalidFixtures {
		listed = append(listed, tc.name)
	}
	slices.Sort(onDisk)
	slices.Sort(listed)
	if !slices.Equal(onDisk, listed) {
		t.Fatalf("fixtures on disk and table differ\n disk: %v\ntable: %v", onDisk, listed)
	}
}

func setLinkURL(d *ast.NodeDocument, url any) {
	d.Doc.Content[0].Content[3].Marks[0].Attrs["url"] = url
}

const linkURLPath = "doc.content[0].content[3].marks[0].attrs.url"

func TestValidate_ExternalLinkURL_Allowed(t *testing.T) {
	t.Parallel()
	for _, u := range []string{
		"https://example.com",
		"http://example.com/a?b=c#d",
		"HTTPS://EXAMPLE.COM",
		"Http://example.com",
		"mailto:someone@example.com",
		"MAILTO:someone@example.com",
		"  https://example.com  ", // D-17: trimmed before the scheme check
		"\u00a0https://example.com",
		"\ufeffhttps://example.com",
		"https://example.com/a#b#c", // more than one # is a preflight warning, not a schema error
	} {
		t.Run(u, func(t *testing.T) {
			t.Parallel()
			d := baseDoc(t)
			setLinkURL(&d, u)
			if err := ast.Validate(d, testRoles{}); err != nil {
				t.Fatalf("Validate(%q): %v", u, err)
			}
		})
	}
}

func TestValidate_ExternalLinkURL_Rejected(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		url any
		msg string
	}{
		{"javascript:alert(1)", `scheme "javascript" is not allowed`},
		{"JavaScript:alert(1)", `scheme "javascript" is not allowed`},
		{"JAVASCRIPT:alert(1)", `scheme "javascript" is not allowed`},
		{"  javascript:alert(1)", `scheme "javascript" is not allowed`},
		{"\n\tjavascript:alert(1)", `scheme "javascript" is not allowed`},
		{"\x00javascript:alert(1)", "control characters"},
		{"\x01https://example.com", "control characters"},
		{"\x1fhttps://example.com", "control characters"},
		{"\x7fhttps://example.com", "control characters"},
		{"\u0085javascript:alert(1)", `scheme "javascript" is not allowed`}, // NEL is Unicode space: trimmed, then refused
		{"java\tscript:alert(1)", "control characters"},
		{"java\nscript:alert(1)", "control characters"},
		{"java\rscript:alert(1)", "control characters"},
		{"https://example.com/\x00", "control characters"},
		{"\u200bjavascript:alert(1)", "control characters"},
		{"\u202ehttps://example.com", "control characters"},
		{"https\u200b://example.com", "control characters"},
		{"vbscript:msgbox(1)", `scheme "vbscript" is not allowed`},
		{"data:text/html,<script>alert(1)</script>", `scheme "data" is not allowed`},
		{"file:///etc/passwd", `scheme "file" is not allowed`},
		{"FILE:///etc/passwd", `scheme "file" is not allowed`},
		{"run:calc.exe", `scheme "run" is not allowed`},
		{"https+evil://x", `scheme "https+evil" is not allowed`},
		{"https:", "must have a target after the scheme"},
		{"  mailto:  ", "must have a target after the scheme"},
		{"//evil.example.com", "must start with an http, https or mailto scheme"},
		{"evil.example.com", "must start with an http, https or mailto scheme"},
		{"../x.pdf", "must start with an http, https or mailto scheme"},
		{":https://x", "must start with an http, https or mailto scheme"},
		{"ht tp://x", "must start with an http, https or mailto scheme"},
		{"1http://x", "must start with an http, https or mailto scheme"},
		{"", "must start with an http, https or mailto scheme"},
		{"   ", "must start with an http, https or mailto scheme"},
		{"\xffhttps://x", "valid UTF-8"},
		{nil, "must be a string"},
		{json.Number("1"), "must be a string"},
	} {
		name, _ := tc.url.(string)
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d := baseDoc(t)
			setLinkURL(&d, tc.url)
			wantOne(t, ast.Validate(d, testRoles{}), linkURLPath, tc.msg)
		})
	}
}

func setAssetPath(d *ast.NodeDocument, p any) { d.Doc.Content[2].Attrs["assetPath"] = p }

const assetPathPath = "doc.content[2].attrs.assetPath"

func TestValidate_BookImageAssetPath_Allowed(t *testing.T) {
	t.Parallel()
	for _, p := range []string{
		"assets/fig.png",
		"assets/sub/dir/fig-1_final.v2.jpg",
		"assets/my photo.png",
		"assets/ação.png",
		"assets/..hidden.png",
		"assets/a..b.png",
	} {
		t.Run(p, func(t *testing.T) {
			t.Parallel()
			d := baseDoc(t)
			setAssetPath(&d, p)
			if err := ast.Validate(d, testRoles{}); err != nil {
				t.Fatalf("Validate(%q): %v", p, err)
			}
		})
	}
}

func TestValidate_BookImageAssetPath_Rejected(t *testing.T) {
	t.Parallel()
	const (
		under   = `must be a relative path under "assets/"`
		dots    = `must not contain "." or ".." segments`
		empty   = "must not contain empty segments"
		bslash  = "not backslashes"
		control = "control characters"
		tex     = "TeX special characters"
	)
	for _, tc := range []struct {
		path any
		msg  string
	}{
		{"/etc/passwd", under},
		{"/assets/fig.png", under},
		{"../fig.png", under},
		{"../../etc/passwd", under},
		{"./assets/fig.png", under},
		{"fig.png", under},
		{"ASSETS/fig.png", under},
		{"assetsx/fig.png", under},
		{"assets", under},
		{"nodes/01JABCDEFGHJKMNPQRSTVWXYZ0.ast.json", under},
		{"C:/assets/fig.png", under},
		{"file:///etc/passwd", under},
		{"assets/../fig.png", dots},
		{"assets/../../etc/passwd", dots},
		{"assets/sub/../../x.png", dots},
		{"assets/..", dots},
		{"assets/sub/..", dots},
		{"assets/./fig.png", dots},
		{"assets/.", dots},
		{"assets/", empty},
		{"assets//fig.png", empty},
		{"assets/sub/", empty},
		{`assets\fig.png`, bslash},
		{`assets\..\..\x.png`, bslash},
		{`assets/..\..\x.png`, bslash},
		{`C:\Windows\win.ini`, bslash},
		{`\\server\share\x.png`, bslash},
		{"assets/fig\x00.png", control},
		{"assets/fig\n.png", control},
		{"assets/\u202egnp.exe", control},
		{"assets/fig%.png", tex},
		{"assets/{fig}.png", tex},
		{"assets/fig#1.png", tex},
		{`assets/a"b.png`, tex},
		{"assets/~x.png", tex},
		{"assets/\xff.png", "valid UTF-8"},
		{"", under},
		{nil, "must be a string"},
		{json.Number("1"), "must be a string"},
	} {
		name, _ := tc.path.(string)
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d := baseDoc(t)
			setAssetPath(&d, tc.path)
			wantOne(t, ast.Validate(d, testRoles{}), assetPathPath, tc.msg)
		})
	}
}

// The editor refuses an image by the same file (LW-235).
func TestValidate_BookImageAssetPath_RuleFixture(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(filepath.Join("testdata", "asset_path_rule.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Path  string `json:"path"`
		Valid bool   `json:"valid"`
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) < 40 {
		t.Fatalf("%d cases, want the whole file", len(cases))
	}
	for _, c := range cases {
		d := baseDoc(t)
		setAssetPath(&d, c.Path)
		if err := ast.Validate(d, testRoles{}); (err == nil) != c.Valid {
			t.Errorf("Validate(%q) = %v, want valid %v", c.Path, err, c.Valid)
		}
	}
}

func TestValidate_PluginRoles_FollowCatalog(t *testing.T) {
	t.Parallel()
	d := baseDoc(t)
	d.Doc.Content[0].Attrs["role"] = "com.example.scene"
	d.Doc.Content[0].Content[5].Marks[0].Attrs["role"] = "com.example.term"
	if err := ast.Validate(d, testRoles{}); err != nil {
		t.Fatalf("plugin roles reported by the catalog must pass: %v", err)
	}
	ve := validationErrors(t, ast.Validate(d, ast.CoreRoles{}))
	var paths []string
	for _, e := range ve {
		paths = append(paths, e.Path)
	}
	want := []string{"doc.content[0].attrs.role", "doc.content[0].content[5].marks[0].attrs.role"}
	if !slices.Equal(paths, want) {
		t.Fatalf("CoreRoles paths = %v, want %v", paths, want)
	}
}

func TestValidate_NilCatalog_UsesCoreRoles(t *testing.T) {
	t.Parallel()
	d := baseDoc(t)
	d.Doc.Content[0].Content[5].Marks[0].Attrs["role"] = nil // span role null is allowed
	if err := ast.Validate(d, nil); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	d.Doc.Content[0].Attrs["role"] = "com.example.scene"
	wantOne(t, ast.Validate(d, nil), "doc.content[0].attrs.role", "unknown block role")
}

func TestCoreRoles(t *testing.T) {
	t.Parallel()
	for _, r := range []string{"none", "chapter", "section", "subsection", "epigraph", "verse"} {
		if !(ast.CoreRoles{}).IsBlockRole(r) {
			t.Errorf("IsBlockRole(%q) = false", r)
		}
	}
	for _, r := range []string{"", "Chapter", "script", "com.example.scene"} {
		if (ast.CoreRoles{}).IsBlockRole(r) {
			t.Errorf("IsBlockRole(%q) = true", r)
		}
	}
	if (ast.CoreRoles{}).IsSpanRole("thought") {
		t.Error("Core defines no span roles")
	}
}

func TestValidate_SpanAnchorSplitByMarks_CountsOnce(t *testing.T) {
	t.Parallel()
	d := baseDoc(t)
	span := d.Doc.Content[0].Content[5]
	bold := ast.Node{Type: ast.NodeText, Text: "bold part", Marks: append([]ast.Mark{{Type: ast.MarkBold}}, span.Marks...)}
	p := &d.Doc.Content[0]
	p.Content = append(p.Content, bold) // adjacent to span: same span, split by bold
	if err := ast.Validate(d, testRoles{}); err != nil {
		t.Fatalf("adjacent pieces of one span must pass: %v", err)
	}
	p.Content = append(p.Content, ast.Node{Type: ast.NodeText, Text: "gap"}, bold)
	wantOne(t, ast.Validate(d, testRoles{}), "doc.content[0].content[8].marks[1].attrs.anchorId", `duplicate anchorId "span-1"`)
}

func TestValidate_TocLevelNumberForms(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		v  any
		ok bool
	}{
		{json.Number("4"), true},
		{4, true},
		{float64(2), true},
		{json.Number("0"), false},
		{json.Number("-1"), false},
		{json.Number("1.0"), false},
		{json.Number("1e0"), false},
		{json.Number("4294967297"), false}, // would wrap to 1 in a 32-bit cast
		{json.Number("99999999999999999999999"), false},
		{float64(4294967297), false},
		{"1", false},
		{true, false},
		{nil, false},
	} {
		d := baseDoc(t)
		d.Doc.Content[0].Attrs["tocLevel"] = tc.v
		err := ast.Validate(d, testRoles{})
		if tc.ok && err != nil {
			t.Errorf("tocLevel %#v: %v", tc.v, err)
		}
		if !tc.ok {
			if err == nil {
				t.Errorf("tocLevel %#v: accepted", tc.v)
				continue
			}
			wantOne(t, err, "doc.content[0].attrs.tocLevel", "must be an integer in 1..4")
		}
	}
}

func TestValidate_TextColorForms(t *testing.T) {
	t.Parallel()
	for _, c := range []any{nil, "#000000", "#aBcDeF"} {
		d := baseDoc(t)
		d.Doc.Content[0].Attrs["textColor"] = c
		if err := ast.Validate(d, testRoles{}); err != nil {
			t.Errorf("textColor %#v: %v", c, err)
		}
	}
	for _, c := range []any{"", "#FFF", "#GGGGGG", "000000", "#0000000", "#00000}", " #000000", "rgb(0,0,0)", 0} {
		d := baseDoc(t)
		d.Doc.Content[0].Attrs["textColor"] = c
		wantOne(t, ast.Validate(d, testRoles{}), "doc.content[0].attrs.textColor", "#RRGGBB")
	}
}

func TestValidate_AnchorIDForms(t *testing.T) {
	t.Parallel()
	for _, a := range []any{nil, "cap-01", "01JABCDEFGHJKMNPQRSTVWXYZ9", "sec:intro", "a.b_c", strings.Repeat("a", 128)} {
		d := baseDoc(t)
		d.Doc.Content[0].Attrs["anchorId"] = a
		d.Doc.Content[0].Content[4].Marks[0].Attrs["targetAnchorId"] = "fig-1"
		if err := ast.Validate(d, testRoles{}); err != nil {
			t.Errorf("anchorId %#v: %v", a, err)
		}
	}
	for _, a := range []any{"", "-x", ".x", "a b", "a}b", `a\b`, "a#b", "a%b", "ação", strings.Repeat("a", 129), 1} {
		d := baseDoc(t)
		d.Doc.Content[0].Attrs["anchorId"] = a
		wantOne(t, ast.Validate(d, testRoles{}), "doc.content[0].attrs.anchorId", "safe anchor")
	}
}

func TestValidate_UnknownAttrKeys_Kept(t *testing.T) {
	t.Parallel()
	d := baseDoc(t)
	d.Doc.Content[0].Attrs["futureCoreKey"] = map[string]any{"x": json.Number("1")}
	d.Doc.Content[1].Attrs["futureCoreKey"] = true
	if err := ast.Validate(d, testRoles{}); err != nil {
		t.Fatalf("unknown attr keys must not fail validation: %v", err)
	}
}

func TestValidate_ReportsAllErrorsInDocumentOrder(t *testing.T) {
	t.Parallel()
	d := baseDoc(t)
	d.SchemaVersion = "0"
	d.Doc.Content[0].Attrs["tocLevel"] = json.Number("9")
	d.Doc.Content[2].Attrs["assetPath"] = "../x"
	d.Annotations[0].Kind = "x"
	ve := validationErrors(t, ast.Validate(d, testRoles{}))
	var paths []string
	for _, e := range ve {
		paths = append(paths, e.Path)
	}
	want := []string{"schemaVersion", "doc.content[0].attrs.tocLevel", "doc.content[2].attrs.assetPath", "annotations[0].kind"}
	if !slices.Equal(paths, want) {
		t.Fatalf("paths = %v, want %v", paths, want)
	}
	if got := ve.Error(); !strings.Contains(got, "schemaVersion") || !strings.Contains(got, "and 3 more") {
		t.Errorf("Error() = %q", got)
	}
}

func TestValidate_ErrorListIsBounded(t *testing.T) {
	t.Parallel()
	d := baseDoc(t)
	for i := 0; i < 500; i++ {
		d.Doc.Content = append(d.Doc.Content, ast.Node{Type: "script"})
	}
	ve := validationErrors(t, ast.Validate(d, testRoles{}))
	if len(ve) != 101 {
		t.Fatalf("got %d errors, want 100 plus the truncation note", len(ve))
	}
	if last := ve[len(ve)-1]; last.Path != "" || !strings.Contains(last.Message, "truncated") {
		t.Fatalf("last error = %+v", last)
	}
}

func TestValidate_DoesNotMutate(t *testing.T) {
	t.Parallel()
	d := decodeFixture(t)
	before, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	_ = ast.Validate(d, testRoles{})
	d.Doc.Content[0].Attrs["tocLevel"] = json.Number("9")
	_ = ast.Validate(d, testRoles{})
	d.Doc.Content[0].Attrs["tocLevel"] = json.Number("1")
	after, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(generic(t, before), generic(t, after)) {
		t.Fatal("Validate changed the document")
	}
}

func TestValidate_ConcurrentUse(t *testing.T) {
	t.Parallel()
	good := baseDoc(t)
	bad := baseDoc(t)
	setLinkURL(&bad, "javascript:alert(1)")
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := ast.Validate(good, testRoles{}); err != nil {
				t.Errorf("good: %v", err)
			}
			if err := ast.Validate(bad, testRoles{}); err == nil {
				t.Error("bad: accepted")
			}
		}()
	}
	wg.Wait()
}

func TestValidationError_Strings(t *testing.T) {
	t.Parallel()
	e := ast.ValidationError{Path: "doc.type", Message: "boom"}
	if e.Error() != "doc.type: boom" {
		t.Errorf("Error() = %q", e.Error())
	}
	one := ast.ValidationErrors{e}
	if !strings.HasSuffix(one.Error(), "doc.type: boom") {
		t.Errorf("Error() = %q", one.Error())
	}
	if !errors.Is(ast.ValidationErrors(nil), ast.ErrValidationFailed) {
		t.Error("empty ValidationErrors must still wrap ErrValidationFailed")
	}
}

func TestValidate_EmptyPluginDataNamespace_Rejected(t *testing.T) {
	t.Parallel()
	d := baseDoc(t)
	d.PluginData = map[string]map[string]any{"": {}}
	wantOne(t, ast.Validate(d, testRoles{}), "pluginData", "namespace must not be empty")
	d = baseDoc(t)
	d.Annotations[0].PluginData = map[string]map[string]any{"": {}}
	wantOne(t, ast.Validate(d, testRoles{}), "annotations[0].pluginData", "namespace must not be empty")
	d = baseDoc(t)
	d.Doc.Content[0].Attrs["pluginData"] = map[string]any{"": map[string]any{}}
	wantOne(t, ast.Validate(d, testRoles{}), "doc.content[0].attrs.pluginData", "namespace must not be empty")
}

// D-47: the frontend would round such an integer, so it is refused wherever pluginData sits.
func TestValidate_UnsafePluginIntegers_Rejected(t *testing.T) {
	t.Parallel()
	ns := map[string]any{"ids": []any{json.Number("9007199254740991"), json.Number("9007199254740993")}}
	data := map[string]any{"com.example.x": ns}
	const suffix = "pluginData.com.example.x.ids[1]"
	const msg = "must be strings, got 9007199254740993"
	check := func(d ast.NodeDocument, path string) {
		t.Helper()
		wantOne(t, ast.Validate(d, testRoles{}), path+suffix, msg)
	}

	d := decodeFixture(t)
	d.PluginData = workspace.PluginDataMap{"com.example.x": ns}
	check(d, "")
	d = decodeFixture(t)
	d.Annotations[0].PluginData = workspace.PluginDataMap{"com.example.x": ns}
	check(d, "annotations[0].")

	// Every node and mark of the fixture, one at a time.
	seen := map[string]bool{}
	var walk func(nodes []ast.Node, path string, visit func(attrs *map[string]any, typ, path string))
	walk = func(nodes []ast.Node, path string, visit func(attrs *map[string]any, typ, path string)) {
		for i := range nodes {
			p := fmt.Sprintf("%s.content[%d]", path, i)
			visit(&nodes[i].Attrs, nodes[i].Type, p+".attrs.")
			for k := range nodes[i].Marks {
				visit(&nodes[i].Marks[k].Attrs, nodes[i].Marks[k].Type, fmt.Sprintf("%s.marks[%d].attrs.", p, k))
			}
			walk(nodes[i].Content, p, visit)
		}
	}
	total := 0
	count := decodeFixture(t)
	walk(count.Doc.Content, "doc", func(_ *map[string]any, typ, _ string) { total++; seen[typ] = true })
	for target := range total {
		d := decodeFixture(t)
		at, n := "", 0
		walk(d.Doc.Content, "doc", func(attrs *map[string]any, _, path string) {
			if n == target {
				if *attrs == nil {
					*attrs = map[string]any{}
				}
				(*attrs)["pluginData"] = data
				at = path
			}
			n++
		})
		check(d, at)
	}
	for _, typ := range []string{ast.NodeParagraph, ast.NodeTable, ast.NodeListItem, ast.NodeBookImage, ast.NodeAnnotationAnchor, ast.MarkSemanticSpan} {
		if !seen[typ] {
			t.Errorf("the fixture has no %s", typ)
		}
	}
}

func TestValidate_SuggestionFields(t *testing.T) {
	t.Parallel()
	suggestion := func(a *ast.Annotation) {
		a.Kind = ast.KindSuggestion
		a.OriginalText = "Hello"
		a.ProposedText = "Hi"
		a.Rationale = "shorter"
	}
	cases := []struct {
		name   string
		edit   func(a *ast.Annotation)
		path   string
		msg    string
		wantOK bool
	}{
		{"suggestion-without-proposal-fields", func(a *ast.Annotation) { a.Kind = ast.KindSuggestion }, "", "", true},
		{"suggestion-pending", func(a *ast.Annotation) { suggestion(a); a.Status = ast.StatusPending }, "", "", true},
		{"suggestion-accepted", func(a *ast.Annotation) { suggestion(a); a.Status = ast.StatusAccepted }, "", "", true},
		{"suggestion-rejected", func(a *ast.Annotation) { suggestion(a); a.Status = ast.StatusRejected }, "", "", true},
		{"suggestion-status-unknown", func(a *ast.Annotation) { suggestion(a); a.Status = "applied" },
			"annotations[0].status", `must be one of pending|accepted|rejected, got "applied"`, false},
		{"comment-original-text", func(a *ast.Annotation) { a.OriginalText = "x" },
			"annotations[0].originalText", "is allowed only when kind is suggestion", false},
		{"comment-proposed-text", func(a *ast.Annotation) { a.ProposedText = "x" },
			"annotations[0].proposedText", "is allowed only when kind is suggestion", false},
		{"comment-rationale", func(a *ast.Annotation) { a.Rationale = "x" },
			"annotations[0].rationale", "is allowed only when kind is suggestion", false},
		{"comment-status", func(a *ast.Annotation) { a.Status = ast.StatusPending },
			"annotations[0].status", "is allowed only when kind is suggestion", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d := baseDoc(t)
			tc.edit(&d.Annotations[0])
			err := ast.Validate(d, testRoles{})
			if tc.wantOK {
				if err != nil {
					t.Fatalf("Validate = %v, want nil", err)
				}
				return
			}
			wantOne(t, err, tc.path, tc.msg)
		})
	}
}

func TestAnnotation_SuggestionFieldsJSON(t *testing.T) {
	t.Parallel()
	// A pre-D-31 annotation carries none of the new keys after a round trip.
	b, err := json.Marshal(baseDoc(t).Annotations[0])
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"originalText", "proposedText", "rationale", "status"} {
		if strings.Contains(string(b), `"`+k+`"`) {
			t.Errorf("comment annotation JSON %s must omit %q", b, k)
		}
	}
	// A suggestion keeps every field.
	in := ast.Annotation{
		ID: "ann-2", Layer: "plugin:com.example.style", AnchorID: "anc-1", AuthorType: ast.AuthorTypePlugin,
		AuthorID: "com.example.style", Kind: ast.KindSuggestion, OriginalText: "Hello", ProposedText: "Hi",
		Rationale: "shorter", Status: ast.StatusPending,
	}
	b, err = json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var out ast.Annotation
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	in.PluginData = out.PluginData // nil marshals as {} and decodes as an empty map
	if !reflect.DeepEqual(in, out) {
		t.Fatalf("round trip\n got %+v\nwant %+v", out, in)
	}
	if len(out.PluginData) != 0 {
		t.Fatalf("pluginData = %v, want empty", out.PluginData)
	}
}

// quoteChain is a valid document with k nested blockquotes around one paragraph: the paragraph
// sits at depth k+1 and its text node at depth k+2.
func quoteChain(k int) ast.NodeDocument {
	n := ast.Node{Type: ast.NodeParagraph, Content: []ast.Node{{Type: ast.NodeText, Text: "x"}}}
	for range k {
		n = ast.Node{Type: ast.NodeBlockquote, Content: []ast.Node{n}}
	}
	d := ast.NewEmptyDocument("01J00000000000000000000001")
	d.Doc.Content = []ast.Node{n}
	return d
}

// LW-123: nesting up to MaxNestingDepth is valid; one level more is one error at the first
// node too deep, whose subtree is not visited.
func TestValidate_MaxNestingDepth(t *testing.T) {
	t.Parallel()
	if err := ast.Validate(quoteChain(ast.MaxNestingDepth-2), nil); err != nil {
		t.Fatalf("depth %d: %v", ast.MaxNestingDepth, err)
	}
	path := "doc" + strings.Repeat(".content[0]", ast.MaxNestingDepth+1)
	wantOne(t, ast.Validate(quoteChain(ast.MaxNestingDepth-1), nil), path, "deeper than 128 levels")
	// Two too-deep branches still give one error.
	two := quoteChain(ast.MaxNestingDepth + 5)
	two.Doc.Content = append(two.Doc.Content, two.Doc.Content[0])
	wantOne(t, ast.Validate(two, nil), path, "deeper than")
}

// LW-123: a small but deep document no longer makes Validate allocate quadratically (876 MB at
// depth 8,000 before the cap).
func TestValidate_DeepNestingMemoryIsBounded(t *testing.T) {
	doc := quoteChain(200_000)
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	err := ast.Validate(doc, nil)
	runtime.ReadMemStats(&after)
	if err == nil {
		t.Fatal("depth 200,000 validated")
	}
	if got := after.TotalAlloc - before.TotalAlloc; got > 5<<20 {
		t.Errorf("Validate allocated %d bytes at depth 200,000, want under 5 MiB", got)
	}
}

// LW-123: depth is per path, not a count of visited nodes: a wide, shallow document is valid,
// and a branch near the cap after many siblings still passes.
func TestValidate_WideDocumentIsNotTooDeep(t *testing.T) {
	t.Parallel()
	d := quoteChain(ast.MaxNestingDepth - 2)
	deep := d.Doc.Content[0]
	d.Doc.Content = nil
	for range 3 * ast.MaxNestingDepth {
		d.Doc.Content = append(d.Doc.Content, ast.Node{Type: ast.NodeParagraph, Content: []ast.Node{{Type: ast.NodeText, Text: "x"}}})
	}
	d.Doc.Content = append(d.Doc.Content, deep)
	if err := ast.Validate(d, nil); err != nil {
		t.Fatalf("wide document: %v", err)
	}
}

// LW-253: CheckNesting gives the same error as Validate for a document nested too deep, and says
// nothing about a document that is invalid for another reason.
func TestCheckNesting(t *testing.T) {
	t.Parallel()
	if err := ast.CheckNesting(quoteChain(ast.MaxNestingDepth - 2)); err != nil {
		t.Fatalf("depth %d: %v", ast.MaxNestingDepth, err)
	}
	deep := quoteChain(200_000)
	deep.Doc.Content = append([]ast.Node{{Type: ast.NodeParagraph}, quoteChain(3).Doc.Content[0]}, deep.Doc.Content...)
	got, want := ast.CheckNesting(deep), ast.Validate(deep, nil)
	if !errors.Is(got, ast.ErrValidationFailed) || got.Error() != want.Error() {
		t.Fatalf("CheckNesting = %.200v\nValidate = %.200v", got, want)
	}
	if err := ast.CheckNesting(ast.NodeDocument{Doc: ast.Node{Type: "nonsense"}}); err != nil {
		t.Fatalf("shallow invalid document: %v", err)
	}
}
