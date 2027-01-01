package epub

import (
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"math"
	"net/url"
	"reflect"
	"regexp"
	"strconv"
	"strings"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	"github.com/benyallan/luz-writer/internal/platform/fsutil"
	wsvc "github.com/benyallan/luz-writer/internal/workspace"
)

// Errors returned by RenderSection, wrapped in a *RenderError that names the node.
var (
	// ErrUnsupportedNode: a node or mark type outside the closed schema, or one in a place
	// where it cannot be rendered (a table row child that is not a cell, for example).
	ErrUnsupportedNode = errors.New("epub: unsupported node")
	// ErrInvalidAttr: an attr value the renderer cannot emit (a textColor that is not
	// #RRGGBB, an unknown ornament, an asset path outside assets/, …).
	ErrInvalidAttr = errors.New("epub: invalid attr")
)

// RenderError locates a rendering failure. Path is the child-index path from doc, e.g. "2/0/1".
type RenderError struct {
	Path     string
	NodeType string
	Detail   string
	Err      error
}

func (e *RenderError) Error() string {
	return fmt.Sprintf("epub: %s at %q: %s: %v", e.NodeType, e.Path, e.Detail, e.Err)
}

func (e *RenderError) Unwrap() error { return e.Err }

// AnchorResolver resolves crossRef targets. *workspace.AnchorIndex satisfies it.
type AnchorResolver interface {
	Resolve(nodeID, anchorID string) wsvc.CrossRefTarget
}

// XHTMLContext carries what a section needs to know about the rest of the book.
type XHTMLContext struct {
	// FileForNode maps a node id to its section file name (e.g. "sec-03.xhtml"). Sections
	// live side by side, so crossRef hrefs are "<file>#<anchor>".
	FileForNode map[string]string
	// Anchors resolves crossRef targets for displayMode "target-title"; nil disables it.
	Anchors AnchorResolver
	// Language is the BCP 47 tag written to lang and xml:lang; "" writes neither.
	Language string
	// Stylesheet is the stylesheet href relative to the section ("" links none).
	Stylesheet string
	// AssetBase prefixes bookImage asset paths (which start with "assets/") to make them
	// relative to the section; "" means "../" (sections in EPUB/sections/, assets in
	// EPUB/assets/).
	AssetBase string
	// HeadingOffset (0..5, clamped) moves every sectioning heading (role chapter, section or
	// subsection, or a heading with role none) down by this many levels, capped at h6, as
	// texgen's BaseHeadingOffset does in the PDF: a node below a chapter gets its headings
	// one level below the chapter's (LW-252).
	HeadingOffset int
}

// RenderSection renders one node document as a standalone XHTML5 content document
// (04-export §PIPELINE epub). title becomes the <title>.
//
// Mapping (references/02):
//   - Role chapter, section and subsection on a paragraph or heading become h1, h2 and h3; a
//     heading with role none uses its level (1..6, default 1). Both move down by
//     ctx.HeadingOffset, capped at h6. Other roles become a class (epigraph, verse) or, for
//     plugin roles, data-role; a heading with such a role keeps its level unshifted.
//   - anchorId becomes id; textColor becomes style color; textAlign left, center, right or
//     justify becomes style text-align.
//   - Marks nest inner→outer in the texgen order: code, sup/sub, em, strong, u, s,
//     semanticSpan span, crossRef/externalLink a. A semanticSpan anchorId is written as an id
//     once per section. A run with both crossRef and externalLink keeps only the crossRef link
//     (HTML forbids nested links).
//   - crossRef links to "<file>#<anchor>" ("#<anchor>" inside the same node). displayMode
//     target-title shows the resolved anchor text; page-number and section-number have no
//     EPUB equivalent and keep the selected text. A target node with no section file
//     renders the text unlinked.
//   - externalLink keeps only http, https and mailto URLs; any other scheme renders the text
//     unlinked (PF-LNK-007 reports it before the build).
//   - footnote becomes a noteref link _fnref-N in a <sup>, with its body in an
//     <aside epub:type="footnote" id="_fn-N"> after the content; N counts from 1 per section.
//     The leading "_" keeps these ids apart from author anchors, which start with a letter or
//     digit.
//   - bookImage becomes figure/img/figcaption; sceneBreak an <hr class="scene-break …"/>;
//     lists ul/ol (with start); tables table/thead/tbody, the leading all-header rows being
//     the thead; hardBreak <br/>. annotationAnchor and annotations are not emitted.
//
// All text and attribute values are XML-escaped. On error no output is returned.
func RenderSection(doc ast.Document, title string, ctx XHTMLContext) ([]byte, error) {
	r := &renderer{ctx: ctx, nodeID: doc.NodeID, spanIDs: map[string]bool{}}
	r.ctx.HeadingOffset = min(max(r.ctx.HeadingOffset, 0), 5)
	if r.ctx.AssetBase == "" {
		r.ctx.AssetBase = "../"
	}
	var body strings.Builder
	if err := r.blocks(&body, doc.Doc.Content, ""); err != nil {
		return nil, err
	}

	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n<!DOCTYPE html>\n")
	b.WriteString(`<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops"`)
	if ctx.Language != "" {
		b.WriteString(` lang="` + esc(ctx.Language) + `" xml:lang="` + esc(ctx.Language) + `"`)
	}
	b.WriteString(">\n<head>\n<meta charset=\"utf-8\"/>\n<title>" + esc(title) + "</title>\n")
	if ctx.Stylesheet != "" {
		b.WriteString(`<link rel="stylesheet" type="text/css" href="` + esc(ctx.Stylesheet) + "\"/>\n")
	}
	b.WriteString("</head>\n<body>\n")
	b.WriteString(body.String())
	for _, fn := range r.notes {
		b.WriteString(fn)
	}
	b.WriteString("</body>\n</html>\n")
	return []byte(b.String()), nil
}

type renderer struct {
	ctx     XHTMLContext
	nodeID  string
	notes   []string        // rendered <aside> elements, in reference order
	spanIDs map[string]bool // semanticSpan anchorIds already written as an id
}

var hexColor = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)

var headingTag = map[string]string{ast.RoleChapter: "h1", ast.RoleSection: "h2", ast.RoleSubsection: "h3"}

// headingLevel is the unshifted heading level of a sectioning role.
var headingLevel = map[string]int{ast.RoleChapter: 1, ast.RoleSection: 2, ast.RoleSubsection: 3}

var roleClass = map[string]string{ast.RoleEpigraph: "epigraph", ast.RoleVerse: "verse"}

var sceneOrnaments = map[string]bool{"asterism": true, "blank": true, "line": true}

func (r *renderer) blocks(b *strings.Builder, nodes []ast.Node, path string) error {
	for i, n := range nodes {
		if err := r.block(b, n, join(path, i)); err != nil {
			return err
		}
	}
	return nil
}

func (r *renderer) block(b *strings.Builder, n ast.Node, path string) error {
	switch n.Type {
	case ast.NodeParagraph, ast.NodeHeading, ast.NodeBlockquote, ast.NodeSemanticContainer:
		return r.textBlock(b, n, path)
	case ast.NodeSceneBreak:
		orn := "asterism"
		if v, ok := n.Attrs["ornament"]; ok && v != nil {
			s, isStr := v.(string)
			if !isStr || !sceneOrnaments[s] {
				return attrErr(n, path, "ornament must be asterism|blank|line, got %v", v)
			}
			orn = s
		}
		b.WriteString(`<hr class="scene-break scene-break-` + orn + "\"/>\n")
		return nil
	case ast.NodeBookImage:
		return r.image(b, n, path)
	case ast.NodeBulletList, ast.NodeOrderedList:
		return r.list(b, n, path)
	case ast.NodeTable:
		return r.table(b, n, path)
	default:
		return &RenderError{Path: path, NodeType: n.Type, Detail: "not a block node", Err: ErrUnsupportedNode}
	}
}

// textBlock renders paragraph, heading, blockquote and semanticContainer.
func (r *renderer) textBlock(b *strings.Builder, n ast.Node, path string) error {
	a := ast.ParseBlockAttrs(n)
	textual := n.Type == ast.NodeParagraph || n.Type == ast.NodeHeading

	tag := map[string]string{
		ast.NodeParagraph: "p", ast.NodeHeading: "h1",
		ast.NodeBlockquote: "blockquote", ast.NodeSemanticContainer: "div",
	}[n.Type]
	var classes []string
	dataRole := ""
	switch {
	case headingTag[a.Role] != "":
		if !textual {
			return attrErr(n, path, "role %q needs inline content (paragraph or heading)", a.Role)
		}
		tag = headingTag[a.Role]
	case a.Role == ast.RoleNone:
	case roleClass[a.Role] != "":
		classes = append(classes, roleClass[a.Role])
	default:
		dataRole = a.Role
	}
	if n.Type == ast.NodeHeading && headingTag[a.Role] == "" {
		// A heading that is not a sectioning role keeps its level, whatever its role.
		lvl := 1
		if v, ok := n.Attrs["level"]; ok && v != nil {
			l, isInt := intValue(v)
			if !isInt || l < 1 || l > 6 {
				return attrErr(n, path, "level must be 1..6, got %v", v)
			}
			lvl = l
		}
		if a.Role == ast.RoleNone {
			lvl = min(lvl+r.ctx.HeadingOffset, 6)
		}
		tag = "h" + strconv.Itoa(lvl)
	} else if lvl, sectioning := headingLevel[a.Role]; sectioning && textual {
		tag = "h" + strconv.Itoa(min(lvl+r.ctx.HeadingOffset, 6))
	}
	if n.Type == ast.NodeSemanticContainer {
		classes = append([]string{"semantic-container"}, classes...)
	}

	var style []string
	if a.TextColor != nil {
		if !hexColor.MatchString(*a.TextColor) {
			return attrErr(n, path, "textColor must be #RRGGBB, got %q", *a.TextColor)
		}
		style = append(style, "color:"+strings.ToLower(*a.TextColor))
	}
	switch a.TextAlign {
	case ast.TextAlignInherit:
	case ast.TextAlignLeft, ast.TextAlignCenter, ast.TextAlignRight, ast.TextAlignJustify:
		style = append(style, "text-align:"+a.TextAlign)
	default:
		return attrErr(n, path, "textAlign must be inherit|left|center|right|justify, got %q", a.TextAlign)
	}

	b.WriteString("<" + tag)
	if a.AnchorID != nil && *a.AnchorID != "" {
		b.WriteString(` id="` + esc(*a.AnchorID) + `"`)
	}
	if len(classes) > 0 {
		b.WriteString(` class="` + esc(strings.Join(classes, " ")) + `"`)
	}
	if dataRole != "" {
		b.WriteString(` data-role="` + esc(dataRole) + `"`)
	}
	if len(style) > 0 {
		b.WriteString(` style="` + esc(strings.Join(style, ";")) + `"`)
	}
	b.WriteString(">")
	if textual {
		if err := r.inline(b, n.Content, path); err != nil {
			return err
		}
	} else {
		b.WriteString("\n")
		if err := r.blocks(b, n.Content, path); err != nil {
			return err
		}
	}
	b.WriteString("</" + tag + ">\n")
	return nil
}

func (r *renderer) image(b *strings.Builder, n ast.Node, path string) error {
	asset, _ := n.Attrs["assetPath"].(string)
	if err := fsutil.CheckAssetPath(asset); err != nil || !strings.HasPrefix(asset, "assets/") {
		return attrErr(n, path, "assetPath must be a path under assets/, got %q", asset)
	}
	caption, _ := n.Attrs["caption"].(string)
	anchor, _ := n.Attrs[ast.AttrAnchorID].(string)

	b.WriteString("<figure")
	if anchor != "" {
		b.WriteString(` id="` + esc(anchor) + `"`)
	}
	b.WriteString(">")
	src := r.ctx.AssetBase + (&url.URL{Path: asset}).EscapedPath()
	b.WriteString(`<img src="` + esc(src) + `" alt="` + esc(caption) + `"`)
	if v, ok := n.Attrs["widthPercent"]; ok && v != nil {
		p, isNum := floatValue(v)
		if !isNum || !(p > 0 && p <= 100) {
			return attrErr(n, path, "widthPercent must be a number in (0,100], got %v", v)
		}
		b.WriteString(` style="width:` + strconv.FormatFloat(math.Round(p*100)/100, 'f', -1, 64) + `%"`)
	}
	b.WriteString("/>")
	if caption != "" {
		b.WriteString("<figcaption>" + esc(caption) + "</figcaption>")
	}
	b.WriteString("</figure>\n")
	return nil
}

func (r *renderer) list(b *strings.Builder, n ast.Node, path string) error {
	tag := "ul"
	if n.Type == ast.NodeOrderedList {
		tag = "ol"
	}
	b.WriteString("<" + tag)
	if v, ok := n.Attrs["start"]; ok && v != nil && tag == "ol" {
		s, isInt := intValue(v)
		if !isInt {
			return attrErr(n, path, "start must be an integer, got %v", v)
		}
		if s != 1 {
			b.WriteString(` start="` + strconv.Itoa(s) + `"`)
		}
	}
	b.WriteString(">\n")
	for i, item := range n.Content {
		ipath := join(path, i)
		if item.Type != ast.NodeListItem {
			return &RenderError{Path: ipath, NodeType: item.Type, Detail: "list child is not a listItem", Err: ErrUnsupportedNode}
		}
		b.WriteString("<li>")
		if err := r.blocks(b, item.Content, ipath); err != nil {
			return err
		}
		b.WriteString("</li>\n")
	}
	b.WriteString("</" + tag + ">\n")
	return nil
}

func (r *renderer) table(b *strings.Builder, n ast.Node, path string) error {
	// The leading rows made only of tableHeader cells form the thead.
	head := 0
	for _, row := range n.Content {
		allHeader := len(row.Content) > 0
		for _, c := range row.Content {
			if c.Type != ast.NodeTableHeader {
				allHeader = false
			}
		}
		if !allHeader {
			break
		}
		head++
	}
	b.WriteString("<table>\n")
	for i, row := range n.Content {
		rpath := join(path, i)
		if row.Type != ast.NodeTableRow {
			return &RenderError{Path: rpath, NodeType: row.Type, Detail: "table child is not a tableRow", Err: ErrUnsupportedNode}
		}
		switch i {
		case 0:
			if head > 0 {
				b.WriteString("<thead>\n")
			} else {
				b.WriteString("<tbody>\n")
			}
		case head:
			b.WriteString("</thead>\n<tbody>\n")
		}
		b.WriteString("<tr>")
		for j, cell := range row.Content {
			cpath := join(rpath, j)
			tag := map[string]string{ast.NodeTableCell: "td", ast.NodeTableHeader: "th"}[cell.Type]
			if tag == "" {
				return &RenderError{Path: cpath, NodeType: cell.Type, Detail: "row child is not a tableCell or tableHeader", Err: ErrUnsupportedNode}
			}
			b.WriteString("<" + tag)
			for _, key := range []string{"colspan", "rowspan"} {
				if v, ok := cell.Attrs[key]; ok && v != nil {
					span, isInt := intValue(v)
					if !isInt || span < 1 {
						return attrErr(cell, cpath, "%s must be a positive integer, got %v", key, v)
					}
					if span > 1 {
						b.WriteString(" " + key + `="` + strconv.Itoa(span) + `"`)
					}
				}
			}
			b.WriteString(">")
			if err := r.blocks(b, cell.Content, cpath); err != nil {
				return err
			}
			b.WriteString("</" + tag + ">")
		}
		b.WriteString("</tr>\n")
	}
	switch {
	case len(n.Content) == 0:
	case head == len(n.Content):
		b.WriteString("</thead>\n")
	default:
		b.WriteString("</tbody>\n")
	}
	b.WriteString("</table>\n")
	return nil
}

// Mark wrapping order, innermost first (references/02 §EMISSION 2).
var markOrder = []string{
	ast.MarkCode, ast.MarkSuperscript, ast.MarkSubscript, ast.MarkItalic, ast.MarkBold,
	ast.MarkUnderline, ast.MarkStrike, ast.MarkSemanticSpan, ast.MarkCrossRef, ast.MarkExternalLink,
}

var simpleMarkTag = map[string]string{
	ast.MarkCode: "code", ast.MarkSuperscript: "sup", ast.MarkSubscript: "sub", ast.MarkItalic: "em",
	ast.MarkBold: "strong", ast.MarkUnderline: "u", ast.MarkStrike: "s",
}

func (r *renderer) inline(b *strings.Builder, nodes []ast.Node, path string) error {
	for i := 0; i < len(nodes); i++ {
		n := nodes[i]
		npath := join(path, i)
		switch n.Type {
		case ast.NodeText:
			// One text, also with annotation anchors inside: a link stays one link.
			for i+1 < len(nodes) && (nodes[i+1].Type == ast.NodeAnnotationAnchor || nodes[i+1].Type == ast.NodeText && reflect.DeepEqual(n.Marks, nodes[i+1].Marks)) {
				i++
				n.Text += nodes[i].Text
			}
			s, err := r.text(n, npath)
			if err != nil {
				return err
			}
			b.WriteString(s)
		case ast.NodeHardBreak:
			b.WriteString("<br/>")
		case ast.NodeAnnotationAnchor:
			// Invisible in output (D-31).
		case ast.NodeFootnote:
			if err := r.footnote(b, n, npath); err != nil {
				return err
			}
		default:
			return &RenderError{Path: npath, NodeType: n.Type, Detail: "not an inline node", Err: ErrUnsupportedNode}
		}
	}
	return nil
}

func (r *renderer) footnote(b *strings.Builder, n ast.Node, path string) error {
	num := strconv.Itoa(len(r.notes) + 1)
	r.notes = append(r.notes, "") // reserve the number before nested footnotes take theirs
	idx := len(r.notes) - 1
	var body strings.Builder
	if err := r.inline(&body, n.Content, path); err != nil {
		return err
	}
	b.WriteString(`<sup><a epub:type="noteref" id="_fnref-` + num + `" href="#_fn-` + num + `">` + num + "</a></sup>")
	r.notes[idx] = `<aside epub:type="footnote" id="_fn-` + num + `"><p><a href="#_fnref-` + num + `">` + num + "</a> " +
		body.String() + "</p></aside>\n"
	return nil
}

// text renders one text node with its marks. A semanticSpan anchorId becomes an id only the first
// time it appears in the section: a span cut by a hardBreak, a footnote or other formatting is
// one anchor (as ast.Validate counts it), so later pieces carry no id.
func (r *renderer) text(n ast.Node, path string) (string, error) {
	byType := map[string]ast.Mark{}
	for _, m := range n.Marks {
		if simpleMarkTag[m.Type] == "" && m.Type != ast.MarkSemanticSpan && m.Type != ast.MarkCrossRef && m.Type != ast.MarkExternalLink {
			return "", &RenderError{Path: path, NodeType: n.Type, Detail: fmt.Sprintf("mark %q", m.Type), Err: ErrUnsupportedNode}
		}
		byType[m.Type] = m
	}
	if _, ok := byType[ast.MarkCrossRef]; ok {
		// HTML forbids a link inside a link. texgen nests the crossRef inside the externalLink,
		// so the crossRef is the innermost, clicked target there too: keep only it.
		delete(byType, ast.MarkExternalLink)
	}
	s := esc(n.Text)
	for _, mt := range markOrder {
		m, ok := byType[mt]
		if !ok {
			continue
		}
		if tag := simpleMarkTag[mt]; tag != "" {
			s = "<" + tag + ">" + s + "</" + tag + ">"
			continue
		}
		switch mt {
		case ast.MarkSemanticSpan:
			var attrs []string
			if a, _ := m.Attrs[ast.AttrAnchorID].(string); a != "" && !r.spanIDs[a] {
				r.spanIDs[a] = true
				attrs = append(attrs, `id="`+esc(a)+`"`)
			}
			if role, _ := m.Attrs[ast.AttrRole].(string); role != "" && role != ast.RoleNone {
				attrs = append(attrs, `data-role="`+esc(role)+`"`)
			}
			if c, present := m.Attrs[ast.AttrTextColor]; present && c != nil {
				cs, _ := c.(string)
				if !hexColor.MatchString(cs) {
					return "", &RenderError{Path: path, NodeType: n.Type, Detail: fmt.Sprintf("semanticSpan textColor must be #RRGGBB, got %v", c), Err: ErrInvalidAttr}
				}
				attrs = append(attrs, `style="color:`+strings.ToLower(cs)+`"`)
			}
			if len(attrs) > 0 {
				s = "<span " + strings.Join(attrs, " ") + ">" + s + "</span>"
			}
		case ast.MarkCrossRef:
			s = r.crossRef(m, s)
		case ast.MarkExternalLink:
			u, _ := m.Attrs["url"].(string)
			u = ast.TrimLinkURL(u)
			if ast.LinkURLProblem(u) != "" {
				continue // rendered unlinked; PF-LNK-007 reports the URL
			}
			a := `<a href="` + esc(hrefURL(u)) + `"`
			if t, _ := m.Attrs["title"].(string); t != "" {
				a += ` title="` + esc(t) + `"`
			}
			s = a + ">" + s + "</a>"
		}
	}
	return s, nil
}

func (r *renderer) crossRef(m ast.Mark, inner string) string {
	node, _ := m.Attrs["targetNodeId"].(string)
	anchor, _ := m.Attrs["targetAnchorId"].(string)
	href := ""
	switch {
	case node == r.nodeID:
		href = "#" + anchor
	case r.ctx.FileForNode[node] != "":
		href = (&url.URL{Path: r.ctx.FileForNode[node]}).EscapedPath() + "#" + anchor
	default:
		return inner // the target is not in this book
	}
	if anchor == "" {
		href = strings.TrimSuffix(href, "#")
		if href == "" {
			return inner
		}
	}
	if mode, _ := m.Attrs["displayMode"].(string); mode == "target-title" && r.ctx.Anchors != nil {
		if t := r.ctx.Anchors.Resolve(node, anchor); t.Exists && strings.TrimSpace(t.Snippet) != "" {
			inner = esc(t.Snippet)
		}
	}
	return `<a href="` + esc(href) + `">` + inner + "</a>"
}

// hrefURL percent-encodes what a URL cannot hold, as texgen.EscapeURL does for the PDF: spaces,
// \ { } ^ " < > ` | and a "%" that starts no %XX. Non-ASCII text stays as it is, which XHTML allows,
// but for U+FFFE and U+FFFF, which esc would replace, changing the address (LW-273).
func hrefURL(u string) string {
	isHex := func(c byte) bool {
		return '0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F'
	}
	var b strings.Builder
	for i := 0; i < len(u); i++ {
		if s := u[i:]; strings.HasPrefix(s, "\uFFFE") || strings.HasPrefix(s, "\uFFFF") {
			fmt.Fprintf(&b, "%%%02X%%%02X%%%02X", s[0], s[1], s[2])
			i += 2
			continue
		}
		c := u[i]
		if strings.IndexByte(" \\{}^\"<>`|", c) >= 0 || c == '%' && (i+2 >= len(u) || !isHex(u[i+1]) || !isHex(u[i+2])) {
			fmt.Fprintf(&b, "%%%02X", c)
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

// esc XML-escapes s for text and attribute values alike; invalid XML characters become U+FFFD.
func esc(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func join(path string, i int) string {
	if path == "" {
		return strconv.Itoa(i)
	}
	return path + "/" + strconv.Itoa(i)
}

func attrErr(n ast.Node, path, format string, args ...any) error {
	return &RenderError{Path: path, NodeType: n.Type, Detail: fmt.Sprintf(format, args...), Err: ErrInvalidAttr}
}

// intValue accepts the integral number forms a decoded attr may take.
func intValue(v any) (int, bool) {
	f, ok := floatValue(v)
	if !ok || f != math.Trunc(f) || f < math.MinInt32 || f > math.MaxInt32 {
		return 0, false
	}
	return int(f), true
}

func floatValue(v any) (float64, bool) {
	switch t := v.(type) {
	case int:
		return float64(t), true
	case float64:
		return t, !math.IsNaN(t) && !math.IsInf(t, 0)
	case json.Number:
		f, err := t.Float64()
		return f, err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
	}
	return 0, false
}
