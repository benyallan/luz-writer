package texgen

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"strings"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
)

// Errors returned (wrapped in a *BlockError) by the block emitter.
var (
	// ErrUnsupportedBlock: the node is not a block this emitter can write (an
	// inline node where a block is expected, an unknown type, or a block type
	// owned by another card while no emitter for it is registered).
	ErrUnsupportedBlock = errors.New("texgen: unsupported block node")
	// ErrInvalidBlockAttr: a core block attr (or heading.level) has a value
	// the emitter cannot turn into safe TeX, or a role does not fit the node.
	ErrInvalidBlockAttr = errors.New("texgen: invalid block attr")
)

// BlockError reports which block (and attr, if any) could not be emitted. It
// unwraps to ErrUnsupportedBlock, ErrInvalidBlockAttr or, when the inline
// content of the block failed, the *InlineError of that content.
type BlockError struct {
	// Path locates the block below the node given to EmitBlock: "" is that
	// node, "content[1].content[0]" a descendant.
	Path     string
	NodeType string
	Attr     string // offending attr key, "" when the error is not about an attr
	Detail   string
	Err      error
}

func (e *BlockError) Error() string {
	where := "block " + e.NodeType
	if e.Path != "" {
		where += " at " + e.Path
	}
	if e.Attr != "" {
		where += " attr " + e.Attr
	}
	msg := e.Err.Error() + ": " + where
	if e.Detail != "" {
		msg += ": " + e.Detail
	}
	return msg
}

func (e *BlockError) Unwrap() error { return e.Err }

// blockFunc renders one block node owned by another file of this package. path
// is where n sits in the block given to EmitBlock ("" for that block itself);
// a *BlockError it returns carries the full path of the failing node.
type blockFunc func(e *Emitter, n ast.Node, path string) (string, FeatureSet, error)

// extraBlocks maps the block types this file does not own (sceneBreak,
// bookImage, lists and tables: LW-026, nodes_extra.go) to their emitters, so
// such blocks also work inside a blockquote or semanticContainer. It is only
// written from package init functions and is read-only afterwards, so the
// emitter keeps no mutable global state. An unregistered type fails with
// ErrUnsupportedBlock.
var extraBlocks map[string]blockFunc

// Sectioning commands by level: tocLevel 1..4 and heading.level 1..6.
var sectionByLevel = [...]string{1: "chapter", 2: "section", 3: "subsection", 4: "subsubsection", 5: "paragraph", 6: "subparagraph"}

// Environments for textAlign; inherit and justify have none.
var alignEnv = map[string]string{
	ast.TextAlignInherit: "",
	ast.TextAlignJustify: "",
	ast.TextAlignLeft:    "flushleft",
	ast.TextAlignCenter:  "center",
	ast.TextAlignRight:   "flushright",
}

// EmitBlock appends the LaTeX for one block node: paragraph, heading,
// blockquote or semanticContainer (whose children are emitted recursively),
// or a block type registered by another file of the package.
//
// Rules (references/02 §BLOCK ATTRS, §EMISSION 3):
//   - Role chapter, section or subsection on a paragraph or heading becomes
//     \chapter{…}, \section{…} or \subsection{…}, starred when includeInToc
//     is false (a starred command never reaches the TOC). A heading with
//     role none is a sectioning command by heading.level: 1 chapter,
//     2 section, 3 subsection, 4 subsubsection, 5 paragraph, 6 subparagraph
//     (missing level = 1). The title is emitted in heading mode
//     (EmitHeadingInline). Unstarred commands take an optional short title:
//     tocTitle when set, otherwise PlainText of the content when it holds a
//     link, crossRef, hardBreak or footnote (even if that text is empty), so
//     the TOC, running heads and bookmarks stay clean. A starred command has no TOC entry, so tocTitle
//     is not used. anchorId becomes \label{id} right after the command.
//   - Every other block is a body block. Role epigraph wraps it in luzepigraph,
//     verse in luzverse, any plugin role in \begin{luzblock}{role}; role none
//     on a blockquote gives the quote environment. anchorId becomes
//     \phantomsection\label{id} at the start of the block's content.
//     includeInToc adds \addcontentsline{toc}{<tocLevel name>}{title} there
//     too (after \phantomsection, so the TOC link lands on the block), with
//     title = tocTitle, or PlainText of the block's first paragraph/heading.
//   - textColor wraps a paragraph or heading's content in
//     \textcolor[HTML]{RRGGBB}{…} (inside \texorpdfstring for a sectioning
//     title); for a blockquote or semanticContainer, whose content holds
//     paragraphs, it opens \begingroup\color[HTML]{RRGGBB} … \par\endgroup.
//   - textAlign left, center or right wraps the whole block in flushleft,
//     center or flushright; inherit and justify emit nothing.
//   - Children of a container, and blocks given to successive EmitBlock
//     calls, are separated by one blank line. A paragraph with no content,
//     no anchor and no TOC entry emits nothing.
//
// Strings are escaped like the inline content: tocTitle and roles through
// EscapeTeX, anchorId through EscapeLabel. A sectioning role on a blockquote
// or semanticContainer (whose content is not inline) fails with
// ErrInvalidBlockAttr.
//
// On error nothing is appended and no feature is recorded.
func (e *Emitter) EmitBlock(n ast.Node) error {
	fs := FeatureSet{}
	tex, err := e.blockTeX(n, "", fs)
	if err != nil {
		return err
	}
	if tex == "" {
		return nil
	}
	s := e.buf.String()
	switch {
	case s == "", strings.HasSuffix(s, "\n\n"):
	case strings.HasSuffix(s, "\n"):
		e.buf.WriteString("\n")
	default:
		e.buf.WriteString("\n\n")
	}
	e.buf.WriteString(tex)
	e.buf.WriteString("\n")
	if len(fs) > 0 && e.features == nil {
		e.features = FeatureSet{}
	}
	maps.Copy(e.features, fs)
	return nil
}

// blockTeX renders n without touching the buffer, adding its features to fs.
func (e *Emitter) blockTeX(n ast.Node, path string, fs FeatureSet) (string, error) {
	switch n.Type {
	case ast.NodeParagraph, ast.NodeHeading, ast.NodeBlockquote, ast.NodeSemanticContainer:
		return e.coreBlockTeX(n, path, fs)
	}
	if f := extraBlocks[n.Type]; f != nil {
		tex, extra, err := f(e, n, path)
		if err != nil {
			var be *BlockError
			if errors.As(err, &be) {
				return "", err
			}
			return "", &BlockError{Path: path, NodeType: n.Type, Detail: "block emitter failed", Err: err}
		}
		for k, v := range extra {
			if v {
				fs[k] = true
			}
		}
		return tex, nil
	}
	return "", &BlockError{Path: path, NodeType: n.Type, Detail: "not a block node this emitter handles", Err: ErrUnsupportedBlock}
}

// blockAttrs is the checked, escaped form of the core block attrs.
type blockAttrs struct {
	role     string // "none", a core role or a plugin role (raw)
	inToc    bool
	tocLevel int    // 1..4
	tocTitle string // EscapeTeX(tocTitle); "" when null or empty
	anchor   string // EscapeLabel(anchorId); "" when null
	color    string // RRGGBB; "" when null
	align    string // environment name; "" for inherit/justify
}

func (e *Emitter) coreBlockTeX(n ast.Node, path string, fs FeatureSet) (string, error) {
	a, err := parseBlockAttrs(n, path)
	if err != nil {
		return "", err
	}
	textual := n.Type == ast.NodeParagraph || n.Type == ast.NodeHeading

	section := ""
	switch a.role {
	case ast.RoleChapter, ast.RoleSection, ast.RoleSubsection:
		section = a.role
	case ast.RoleNone:
		if n.Type == ast.NodeHeading {
			lvl, err := headingLevel(n, path)
			if err != nil {
				return "", err
			}
			section = sectionByLevel[lvl]
		}
	}

	var tex string
	switch {
	case section != "" && !textual:
		return "", &BlockError{Path: path, NodeType: n.Type, Attr: ast.AttrRole,
			Detail: fmt.Sprintf("role %q needs inline content (paragraph or heading)", a.role), Err: ErrInvalidBlockAttr}
	case section != "":
		tex, err = e.sectionTeX(n, path, a, section, fs)
	case textual:
		tex, err = e.textBodyTeX(n, path, a, fs)
	default:
		tex, err = e.containerTeX(n, path, a, fs)
	}
	if err != nil || tex == "" {
		return "", err
	}
	if a.align != "" {
		tex = `\begin{` + a.align + "}\n" + tex + "\n" + `\end{` + a.align + `}`
	}
	return tex, nil
}

// sectionTeX renders a paragraph or heading as a sectioning command.
func (e *Emitter) sectionTeX(n ast.Node, path string, a blockAttrs, cmd string, fs FeatureSet) (string, error) {
	title, err := e.inlineInto(n, path, true, fs)
	if err != nil {
		return "", err
	}
	plain := PlainText(n.Content)
	if a.color != "" {
		fs[FeatureXcolor] = true
		fs[FeatureHyperref] = true
		title = `\texorpdfstring{\textcolor[HTML]{` + a.color + `}{` + title + `}}{` + plain + `}`
	}
	var b strings.Builder
	b.WriteString(`\` + cmd)
	if !a.inToc {
		b.WriteString("*")
	} else {
		if a.tocTitle != "" {
			b.WriteString(optArg(a.tocTitle))
		} else if needsShortTitle(n.Content) {
			// Written even when plain is empty: without it a title that is only a note
			// puts the note in the TOC, the running heads and the bookmarks (LW-154).
			// memoir takes an empty short title as a missing one, so it gets a \space (LW-260).
			if plain == "" {
				plain = `\space`
			}
			b.WriteString(optArg(plain))
		}
	}
	b.WriteString("{" + title + "}")
	if a.anchor != "" {
		b.WriteString(`\label{` + a.anchor + `}`)
	}
	return b.String(), nil
}

// textBodyTeX renders a paragraph or heading that is not a sectioning command.
func (e *Emitter) textBodyTeX(n ast.Node, path string, a blockAttrs, fs FeatureSet) (string, error) {
	body, err := e.inlineInto(n, path, false, fs)
	if err != nil {
		return "", err
	}
	if body != "" && a.color != "" {
		fs[FeatureXcolor] = true
		body = `\textcolor[HTML]{` + a.color + `}{` + body + `}`
	}
	prefix := bodyPrefix(n, a, fs)
	if body == "" && prefix == "" {
		return "", nil
	}
	return wrapRole(n, a, prefix+body, fs), nil
}

// containerTeX renders a blockquote or semanticContainer and its children.
func (e *Emitter) containerTeX(n ast.Node, path string, a blockAttrs, fs FeatureSet) (string, error) {
	parts := make([]string, 0, len(n.Content))
	for i, c := range n.Content {
		tex, err := e.blockTeX(c, joinPath(path, i), fs)
		if err != nil {
			return "", err
		}
		if tex != "" {
			parts = append(parts, tex)
		}
	}
	body := strings.Join(parts, "\n\n")
	if body != "" && a.color != "" {
		fs[FeatureXcolor] = true
		body = `\begingroup\color[HTML]{` + a.color + "}\n" + body + "\n" + `\par\endgroup`
	}
	if prefix := bodyPrefix(n, a, fs); prefix != "" {
		body = prefix + "\n" + body
	}
	if body == "" && a.role == ast.RoleNone && n.Type == ast.NodeSemanticContainer {
		return "", nil
	}
	return wrapRole(n, a, body, fs), nil
}

// bodyPrefix is the anchor and TOC entry placed at the start of a body block.
func bodyPrefix(n ast.Node, a blockAttrs, fs FeatureSet) string {
	if a.anchor == "" && !a.inToc {
		return ""
	}
	fs[FeatureHyperref] = true
	p := `\phantomsection`
	if a.anchor != "" {
		p += `\label{` + a.anchor + `}`
	}
	if a.inToc {
		title := a.tocTitle
		if title == "" {
			title = PlainText(firstTextblock(n).Content)
		}
		p += `\addcontentsline{toc}{` + sectionByLevel[a.tocLevel] + `}{` + title + `}`
	}
	return p
}

// wrapRole puts a body block in the environment of its role.
func wrapRole(n ast.Node, a blockAttrs, body string, fs FeatureSet) string {
	open, end := "", ""
	switch a.role {
	case ast.RoleEpigraph:
		fs[FeatureLuzMacros] = true
		open, end = `\begin{luzepigraph}`, `\end{luzepigraph}`
	case ast.RoleVerse:
		fs[FeatureLuzMacros] = true
		open, end = `\begin{luzverse}`, `\end{luzverse}`
	case ast.RoleNone:
		if n.Type == ast.NodeBlockquote {
			open, end = `\begin{quote}`, `\end{quote}`
		}
	default: // plugin role
		fs[FeatureLuzMacros] = true
		open, end = `\begin{luzblock}{`+EscapeTeX(a.role)+`}`, `\end{luzblock}`
	}
	if open == "" {
		return body
	}
	if body == "" {
		return open + "\n" + end
	}
	return open + "\n" + body + "\n" + end
}

// inlineInto renders the inline content of a paragraph or heading.
func (e *Emitter) inlineInto(n ast.Node, path string, heading bool, fs FeatureSet) (string, error) {
	tex, ifs, err := e.inlineTeX(n.Content, heading)
	if err != nil {
		return "", &BlockError{Path: path, NodeType: n.Type, Detail: "inline content", Err: err}
	}
	for k, v := range ifs {
		if v {
			fs[k] = true
		}
	}
	return tex, nil
}

// firstTextblock returns n when it is a paragraph or heading, else its first
// paragraph or heading descendant in document order (a zero Node if none).
func firstTextblock(n ast.Node) ast.Node {
	if n.Type == ast.NodeParagraph || n.Type == ast.NodeHeading {
		return n
	}
	for _, c := range n.Content {
		if t := firstTextblock(c); t.Type != "" {
			return t
		}
	}
	return ast.Node{}
}

// needsShortTitle reports whether heading content holds something that should
// not reach the TOC, running heads or bookmarks as is.
func needsShortTitle(nodes []ast.Node) bool {
	for _, c := range nodes {
		switch c.Type {
		case ast.NodeHardBreak, ast.NodeFootnote, ast.NodeAnnotationAnchor:
			// An annotationAnchor may emit a note (LW-027), whatever the
			// export mode: the plain title keeps it out of the TOC.
			return true
		}
		for _, m := range c.Marks {
			if m.Type == ast.MarkExternalLink || m.Type == ast.MarkCrossRef {
				return true
			}
		}
	}
	return false
}

// optArg renders an optional argument, bracing it when it holds a ] that
// would end the argument early.
func optArg(s string) string {
	if strings.Contains(s, "]") {
		return "[{" + s + "}]"
	}
	return "[" + s + "]"
}

func joinPath(path string, i int) string {
	p := fmt.Sprintf("content[%d]", i)
	if path == "" {
		return p
	}
	return path + "." + p
}

// parseBlockAttrs reads and checks the core block attrs of n. Absent or null
// attrs take the spec defaults; values of the wrong type or out of range are
// errors (ast.ParseBlockAttrs would silently default them).
func parseBlockAttrs(n ast.Node, path string) (blockAttrs, error) {
	a := blockAttrs{role: ast.RoleNone, tocLevel: ast.DefaultTocLevel}
	fail := func(key, format string, args ...any) (blockAttrs, error) {
		return blockAttrs{}, &BlockError{Path: path, NodeType: n.Type, Attr: key, Detail: fmt.Sprintf(format, args...), Err: ErrInvalidBlockAttr}
	}
	attrs := n.Attrs

	role, ok, err := optString(attrs, ast.AttrRole)
	if err != nil {
		return fail(ast.AttrRole, "%v", err)
	}
	if ok && role != "" {
		a.role = role
	}

	if v, present := attrs[ast.AttrIncludeInToc]; present && v != nil {
		b, isBool := v.(bool)
		if !isBool {
			return fail(ast.AttrIncludeInToc, "must be a boolean or null, got %T", v)
		}
		a.inToc = b
	}

	if v, present := attrs[ast.AttrTocLevel]; present && v != nil {
		lvl, ok := intValue(v)
		if !ok || lvl < 1 || lvl > 4 {
			return fail(ast.AttrTocLevel, "must be an integer in 1..4, got %v", v)
		}
		a.tocLevel = lvl
	}

	title, _, err := optString(attrs, ast.AttrTocTitle)
	if err != nil {
		return fail(ast.AttrTocTitle, "%v", err)
	}
	a.tocTitle = EscapeTeX(title)

	anchor, ok, err := optString(attrs, ast.AttrAnchorID)
	if err != nil {
		return fail(ast.AttrAnchorID, "%v", err)
	}
	if ok {
		if anchor == "" {
			return fail(ast.AttrAnchorID, "must not be empty")
		}
		a.anchor = EscapeLabel(anchor)
	}

	color, ok, err := optString(attrs, ast.AttrTextColor)
	if err != nil {
		return fail(ast.AttrTextColor, "%v", err)
	}
	if ok {
		hex, valid := normalizeColor(color)
		if !valid {
			return fail(ast.AttrTextColor, "must be #RRGGBB, got %q", color)
		}
		a.color = hex
	}

	align, ok, err := optString(attrs, ast.AttrTextAlign)
	if err != nil {
		return fail(ast.AttrTextAlign, "%v", err)
	}
	if ok && align != "" {
		env, known := alignEnv[align]
		if !known {
			return fail(ast.AttrTextAlign, "must be inherit|left|center|right|justify, got %q", align)
		}
		a.align = env
	}
	return a, nil
}

// headingLevel reads heading.level: missing or null means 1.
func headingLevel(n ast.Node, path string) (int, error) {
	v, present := n.Attrs["level"]
	if !present || v == nil {
		return 1, nil
	}
	lvl, ok := intValue(v)
	if !ok || lvl < 1 || lvl > 6 {
		return 0, &BlockError{Path: path, NodeType: n.Type, Attr: "level", Detail: fmt.Sprintf("must be an integer in 1..6, got %v", v), Err: ErrInvalidBlockAttr}
	}
	return lvl, nil
}

// intValue accepts the integral number forms a decoded attr may take
// (json.Number, float64, int).
func intValue(v any) (int, bool) {
	switch t := v.(type) {
	case int:
		return t, true
	case json.Number:
		i, err := t.Int64()
		if err != nil || i < math.MinInt32 || i > math.MaxInt32 {
			return 0, false
		}
		return int(i), true
	case float64:
		if t != math.Trunc(t) || t < math.MinInt32 || t > math.MaxInt32 {
			return 0, false
		}
		return int(t), true
	}
	return 0, false
}
