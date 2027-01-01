package texgen

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
)

// Feature names recorded in a FeatureSet by the inline emitter. Each names the
// LaTeX package a generated macro needs, or luz_macros for the macros of Luz itself:
//   - FeatureXcolor: \textcolor (semanticSpan textColor);
//   - FeatureUlem: \uline and \sout (underline, strike);
//   - FeatureHyperref: \href, \hyperref, \nameref, \pageref-backed links and
//     \phantomsection (externalLink, crossRef, semanticSpan anchorId), and
//     \texorpdfstring (those links and a hardBreak in heading content);
//   - FeatureLuzMacros: \luzspan (semanticSpan role) and, from the block
//     emitters, luzepigraph, luzverse, luzblock (block roles) and
//     \luzscenebreak (sceneBreak), all defined by core.luz_macros.
const (
	FeatureXcolor    = "xcolor"
	FeatureUlem      = "ulem"
	FeatureHyperref  = "hyperref"
	FeatureLuzMacros = "luz_macros"
)

// FeatureSet is the set of LaTeX features used by the emitted source. The
// emitter adds a feature exactly when it writes a macro that needs it, so the
// preamble solver can activate the matching hidden options.
type FeatureSet map[string]bool

// Sorted returns the feature names in ascending order.
func (f FeatureSet) Sorted() []string {
	names := make([]string, 0, len(f))
	for k, v := range f {
		if v {
			names = append(names, k)
		}
	}
	slices.Sort(names)
	return names
}

// Errors returned (wrapped in an *InlineError) by the inline emitter.
var (
	// ErrUnsupportedNode: the node type is not inline content this emitter can
	// write (a block node, an unknown type, or a footnote while no footnote
	// emitter is installed; footnotes are emitted by LW-026).
	ErrUnsupportedNode = errors.New("texgen: unsupported inline node")
	// ErrInvalidMark: a mark is unknown, repeated on one node, or has attrs the
	// emitter cannot turn into safe TeX (bad colour, missing url or anchor,
	// unknown displayMode).
	ErrInvalidMark = errors.New("texgen: invalid inline mark")
)

// InlineError reports which inline node (and mark, if any) could not be
// emitted. It unwraps to ErrUnsupportedNode, ErrInvalidMark or, for a node
// handed to the inline hook, the error that hook returned.
type InlineError struct {
	Index    int    // index of the node in the slice given to the emitter
	NodeType string // type of that node
	MarkType string // type of the offending mark, "" for node errors
	Detail   string
	Err      error
}

func (e *InlineError) Error() string {
	where := fmt.Sprintf("inline node %d (%s)", e.Index, e.NodeType)
	if e.MarkType != "" {
		where += " mark " + e.MarkType
	}
	msg := e.Err.Error() + ": " + where
	if e.Detail != "" {
		msg += ": " + e.Detail
	}
	return msg
}

func (e *InlineError) Unwrap() error { return e.Err }

// Emitter writes deterministic LaTeX for AST content and records the
// features it uses. The zero value is ready to use. An Emitter is not safe
// for concurrent use.
type Emitter struct {
	buf      strings.Builder
	features FeatureSet

	// inlineHook, when set, emits the inline nodes this file does not own:
	// footnote (LW-026, nodes_extra.go) and annotationAnchor (LW-027). It is
	// called with the node and returns its TeX and the features that TeX
	// uses. Hook output is placed at the top level of the inline content,
	// outside every mark wrapper, glued to the text before it. With no hook,
	// a footnote fails with ErrUnsupportedNode and an annotationAnchor emits
	// nothing; an annotationAnchor whose hook output is empty also emits
	// nothing and does not split the surrounding runs.
	inlineHook func(n ast.Node) (string, FeatureSet, error)
}

// String returns everything emitted so far.
func (e *Emitter) String() string { return e.buf.String() }

// Features returns a copy of the features used by everything emitted so far.
func (e *Emitter) Features() FeatureSet {
	out := make(FeatureSet, len(e.features))
	maps.Copy(out, e.features)
	return out
}

// EmitInline appends the LaTeX for the inline nodes (text, hardBreak,
// annotationAnchor and, through the LW-026 hook, footnote) of one block.
//
// Rules (references/02 §INLINE MARKS, §EMISSION):
//   - Text goes through EscapeTeX before any wrapping; URLs through
//     EscapeURL; anchor ids through EscapeLabel; roles through EscapeTeX.
//   - Marks wrap inner→outer in the canonical order, whatever their order in
//     the JSON: \texttt, \textsuperscript, \textsubscript, \emph, \textbf,
//     \uline, \sout, \luzspan{role}, \textcolor[HTML]{RRGGBB}, crossRef,
//     \href, then the semanticSpan anchor prefix \phantomsection\label{id}.
//     crossRef sits inside externalLink when a run has both.
//   - Adjacent runs are merged level by level from the outermost mark
//     inwards: consecutive runs that share the same outer mark share one
//     wrapper, so runs with identical mark sets become one wrapped run and a
//     link or span crossing differently formatted text stays one macro.
//   - crossRef displayMode selection wraps the text in \hyperref[a]{…};
//     target-title, page-number and section-number replace the text with
//     \nameref{a}, \pageref{a} or \ref{a}, keeping the inner marks shared by
//     the whole referenced run around the generated reference.
//   - A semanticSpan anchorId is emitted once, at the start of the span; the
//     same anchorId on adjacent sibling nodes is one span (as in ast.Validate).
//   - hardBreak becomes \\ (\\{} when the next output starts with [ or *, so
//     the text is not read as an argument of \\; \leavevmode\\ when nothing
//     visible precedes it, since \\ needs a line to end); it closes every
//     open wrapper.
//   - annotationAnchor emits nothing (D-31) unless the LW-027 hook does.
//
// On error nothing is appended and no feature is recorded.
func (e *Emitter) EmitInline(nodes []ast.Node) error {
	return e.emit(nodes, false)
}

// EmitHeadingInline is EmitInline for the content of a heading or sectioning
// command. Every externalLink and crossRef is wrapped in
// \texorpdfstring{<tex>}{<plain text>} so PDF bookmarks get plain text.
// A hardBreak becomes \texorpdfstring{\\{}}{ }. For the numeric crossRef
// modes (page-number, section-number) and target-title the bookmark branch is
// the author's placeholder text of the reference, since the generated number
// or title is not known when the PDF string is written.
// Running heads still typeset the TeX branch; the block emitter (LW-025)
// should pass PlainText of the same nodes as the optional short title
// (\section[short]{…}) when the content holds links.
func (e *Emitter) EmitHeadingInline(nodes []ast.Node) error {
	return e.emit(nodes, true)
}

func (e *Emitter) emit(nodes []ast.Node, heading bool) error {
	tex, fs, err := e.inlineTeX(nodes, heading)
	if err != nil {
		return err
	}
	e.buf.WriteString(tex)
	if len(fs) > 0 && e.features == nil {
		e.features = FeatureSet{}
	}
	maps.Copy(e.features, fs)
	return nil
}

// PlainText returns the text of inline nodes with no macro: EscapeTeX of
// the text as a whole, a space for each hardBreak, nothing for marks,
// annotationAnchor and footnote. It suits the optional short title of a
// sectioning command and the PDF-string branch of \texorpdfstring.
func PlainText(nodes []ast.Node) string {
	var b strings.Builder
	for _, n := range nodes {
		switch n.Type {
		case ast.NodeText:
			b.WriteString(n.Text)
		case ast.NodeHardBreak:
			b.WriteByte(' ')
		}
	}
	return EscapeTeX(b.String())
}

// Mark levels, outermost first. Grouping walks them in this order and
// wrapping applies them innermost first, which gives the canonical nesting.
const (
	lvAnchor = iota // semanticSpan anchorId: \phantomsection\label prefix
	lvLink          // externalLink
	lvRef           // crossRef
	lvColor         // semanticSpan textColor
	lvRole          // semanticSpan role
	lvStrike
	lvUnderline
	lvBold
	lvItalic
	lvSub
	lvSup
	lvCode
	numLevels
)

// crossRef displayModes.
const (
	refSelection     = "selection"
	refTargetTitle   = "target-title"
	refPageNumber    = "page-number"
	refSectionNumber = "section-number"
)

// run is one text node ready for grouping, or several in a row with the same
// marks: what EscapeTeX does to a character depends on the next one ("--"). keys[lv] is "" when the mark of
// that level is absent; otherwise it holds the already escaped value the
// wrapper needs, so equal keys mean identical wrappers.
type run struct {
	keys        [numLevels]string
	text        string
	tex         string // EscapeTeX(text)
	anchorStart bool   // the span anchorId starts at this node
	visible     bool   // the text has a rune other than whitespace and controls
}

// hasVisibleRune reports whether s has a rune that typesets something: not
// an ASCII space, a line break or tab, nor a control EscapeTeX strips.
// Whitespace-only text does not give a following \\ a line to end.
func hasVisibleRune(s string) bool {
	for _, r := range s {
		if r > ' ' && r != 0x7f {
			return true
		}
	}
	return false
}

// inlineTeX renders nodes without touching the emitter's buffer.
func (e *Emitter) inlineTeX(nodes []ast.Node, heading bool) (string, FeatureSet, error) {
	r := renderer{heading: heading, fs: FeatureSet{}}
	var pieces []string
	var bareBreak []bool // pieces[i] is a bare \\ that the [ / * guard applies to
	var seg []run
	// inLine is true once something visible has been emitted, so a \\ has a
	// line to end. Text and footnote markers are visible; an annotationAnchor
	// (even one whose hook emits a margin note) is not.
	inLine := false
	add := func(p string, bare bool) {
		pieces = append(pieces, p)
		bareBreak = append(bareBreak, bare)
	}
	flush := func() {
		if len(seg) > 0 {
			add(r.group(seg, 0), false)
			for _, x := range seg {
				if x.visible {
					inLine = true
					break
				}
			}
			seg = nil
		}
	}
	addText := func(x run) {
		if k := len(seg) - 1; k >= 0 && seg[k].keys == x.keys {
			seg[k].text += x.text
			seg[k].tex = EscapeTeX(seg[k].text)
			seg[k].visible = seg[k].visible || x.visible
			return
		}
		x.tex = EscapeTeX(x.text)
		seg = append(seg, x)
	}
	prevAnchor := ""
	for i, n := range nodes {
		keys, err := markKeys(i, n)
		if err != nil {
			return "", nil, err
		}
		anchor := keys[lvAnchor]
		start := anchor != "" && anchor != prevAnchor
		if n.Type == ast.NodeText || !start {
			prevAnchor = anchor // the label goes before the first text of the span
		}

		switch n.Type {
		case ast.NodeText:
			if n.Text == "" {
				continue
			}
			addText(run{keys: keys, text: n.Text, anchorStart: start, visible: hasVisibleRune(n.Text)})
		case ast.NodeHardBreak:
			flush()
			br := `\\`
			if !inLine {
				// Nothing visible precedes the break: \\ alone would fail with
				// "There's no line here to end".
				br = `\leavevmode\\`
			}
			inLine = true
			if r.heading {
				// Bookmarks get a space instead of the line break.
				// \texorpdfstring drops the braces of its argument, so the
				// break carries its own {} to stop \\ from reading a
				// following [ or * as its argument.
				r.fs[FeatureHyperref] = true
				add(`\texorpdfstring{`+br+`{}}{ }`, false)
			} else {
				add(br, true)
			}
		case ast.NodeFootnote, ast.NodeAnnotationAnchor:
			if e.inlineHook == nil {
				if n.Type == ast.NodeAnnotationAnchor {
					continue
				}
				return "", nil, &InlineError{Index: i, NodeType: n.Type, Detail: "no footnote emitter installed (LW-026)", Err: ErrUnsupportedNode}
			}
			tex, fs, err := e.inlineHook(n)
			if err != nil {
				return "", nil, &InlineError{Index: i, NodeType: n.Type, Detail: "inline hook failed", Err: err}
			}
			if tex == "" && n.Type == ast.NodeAnnotationAnchor {
				continue
			}
			flush()
			add(tex, false)
			if n.Type == ast.NodeFootnote {
				inLine = true
			}
			for k, v := range fs {
				if v {
					r.fs[k] = true
				}
			}
		default:
			return "", nil, &InlineError{Index: i, NodeType: n.Type, Detail: "not an inline node", Err: ErrUnsupportedNode}
		}
	}
	flush()

	var b strings.Builder
	for i, p := range pieces {
		b.WriteString(p)
		if bareBreak[i] && i+1 < len(pieces) {
			next := strings.TrimLeft(pieces[i+1], " ")
			if strings.HasPrefix(next, "[") || strings.HasPrefix(next, "*") {
				b.WriteString("{}")
			}
		}
	}
	return b.String(), r.fs, nil
}

// markKeys validates the marks of node i and returns its level keys.
func markKeys(i int, n ast.Node) ([numLevels]string, error) {
	var keys [numLevels]string
	seen := map[string]bool{}
	fail := func(m ast.Mark, format string, args ...any) error {
		return &InlineError{Index: i, NodeType: n.Type, MarkType: m.Type, Detail: fmt.Sprintf(format, args...), Err: ErrInvalidMark}
	}
	for _, m := range n.Marks {
		if seen[m.Type] {
			return keys, fail(m, "mark repeated on the same node")
		}
		seen[m.Type] = true
		switch m.Type {
		case ast.MarkBold:
			keys[lvBold] = "1"
		case ast.MarkItalic:
			keys[lvItalic] = "1"
		case ast.MarkUnderline:
			keys[lvUnderline] = "1"
		case ast.MarkStrike:
			keys[lvStrike] = "1"
		case ast.MarkCode:
			keys[lvCode] = "1"
		case ast.MarkSuperscript:
			keys[lvSup] = "1"
		case ast.MarkSubscript:
			keys[lvSub] = "1"
		case ast.MarkSemanticSpan:
			role, ok, err := optString(m.Attrs, ast.AttrRole)
			if err != nil {
				return keys, fail(m, "role %v", err)
			}
			if ok && role != "" {
				keys[lvRole] = EscapeTeX(role)
			}
			color, ok, err := optString(m.Attrs, ast.AttrTextColor)
			if err != nil {
				return keys, fail(m, "textColor %v", err)
			}
			if ok {
				hex, valid := normalizeColor(color)
				if !valid {
					return keys, fail(m, "textColor must be #RRGGBB, got %q", color)
				}
				keys[lvColor] = hex
			}
			anchor, ok, err := optString(m.Attrs, ast.AttrAnchorID)
			if err != nil {
				return keys, fail(m, "anchorId %v", err)
			}
			if ok {
				if anchor == "" {
					return keys, fail(m, "anchorId must not be empty")
				}
				keys[lvAnchor] = EscapeLabel(anchor)
			}
		case ast.MarkExternalLink:
			url, ok, err := optString(m.Attrs, "url")
			url = ast.TrimLinkURL(url)
			if err != nil || !ok || url == "" {
				return keys, fail(m, "url must be a non-empty string")
			}
			keys[lvLink] = EscapeURL(url)
		case ast.MarkCrossRef:
			target, ok, err := optString(m.Attrs, "targetAnchorId")
			if err != nil || !ok || target == "" {
				return keys, fail(m, "targetAnchorId must be a non-empty string")
			}
			mode, _, _ := optString(m.Attrs, "displayMode")
			switch mode {
			case refSelection, refTargetTitle, refPageNumber, refSectionNumber:
			default:
				return keys, fail(m, "unknown displayMode %q", mode)
			}
			keys[lvRef] = mode + "\x00" + EscapeLabel(target)
		default:
			return keys, fail(m, "unknown mark type")
		}
	}
	return keys, nil
}

// optString reads attrs[key]: absent or null gives ok=false; a non-string
// value is an error.
func optString(attrs map[string]any, key string) (string, bool, error) {
	v, present := attrs[key]
	if !present || v == nil {
		return "", false, nil
	}
	s, isString := v.(string)
	if !isString {
		return "", false, fmt.Errorf("must be a string or null, got %T", v)
	}
	return s, true, nil
}

// normalizeColor turns "#rrggbb" (the leading # is optional) into "RRGGBB".
func normalizeColor(c string) (string, bool) {
	c = strings.TrimPrefix(c, "#")
	if len(c) != 6 {
		return "", false
	}
	for i := 0; i < len(c); i++ {
		ch := c[i]
		if !(ch >= '0' && ch <= '9' || ch >= 'a' && ch <= 'f' || ch >= 'A' && ch <= 'F') {
			return "", false
		}
	}
	return strings.ToUpper(c), true
}

type renderer struct {
	heading bool
	fs      FeatureSet
}

// group renders runs from mark level lv inwards: it splits runs into maximal
// stretches that share the key of level lv, renders each stretch's inner
// levels and wraps it in that level's macro.
func (r *renderer) group(runs []run, lv int) string {
	if lv == numLevels {
		var b strings.Builder
		for _, x := range runs {
			b.WriteString(x.tex)
		}
		return b.String()
	}
	var b strings.Builder
	for start := 0; start < len(runs); {
		end := start + 1
		key := runs[start].keys[lv]
		for end < len(runs) && runs[end].keys[lv] == key {
			end++
		}
		stretch := runs[start:end]
		switch {
		case key == "":
			b.WriteString(r.group(stretch, lv+1))
		case lv == lvAnchor:
			if stretch[0].anchorStart {
				r.fs[FeatureHyperref] = true
				b.WriteString(`\phantomsection\label{` + key + `}`)
			}
			b.WriteString(r.group(stretch, lv+1))
		case lv == lvRef:
			b.WriteString(r.crossRef(stretch, key))
		default:
			b.WriteString(r.wrap(lv, key, r.group(stretch, lv+1), stretch))
		}
		start = end
	}
	return b.String()
}

// crossRef renders a stretch of runs that share one crossRef.
func (r *renderer) crossRef(runs []run, key string) string {
	mode, label, _ := strings.Cut(key, "\x00")
	r.fs[FeatureHyperref] = true
	var tex string
	if mode == refSelection {
		tex = `\hyperref[` + label + `]{` + r.group(runs, lvRef+1) + `}`
	} else {
		cmd := map[string]string{refTargetTitle: `\nameref`, refPageNumber: `\pageref`, refSectionNumber: `\ref`}[mode]
		tex = cmd + `{` + label + `}`
		// The generated reference replaces the text; keep the inner marks
		// every run of the stretch shares.
		for lv := numLevels - 1; lv > lvRef; lv-- {
			k := runs[0].keys[lv]
			if k == "" {
				continue
			}
			shared := true
			for _, x := range runs[1:] {
				if x.keys[lv] != k {
					shared = false
					break
				}
			}
			if shared {
				tex = r.wrap(lv, k, tex, nil)
			}
		}
	}
	// In heading content the bookmark branch is the author's text of the
	// stretch. For target-title, page-number and section-number that text
	// is only a placeholder (the real title or number exists after the TeX
	// run), so the PDF bookmark shows the placeholder.
	return r.pdfString(tex, runs)
}

// pdfString wraps link TeX in \texorpdfstring inside heading content.
func (r *renderer) pdfString(tex string, runs []run) string {
	if !r.heading {
		return tex
	}
	var plain strings.Builder
	for _, x := range runs {
		plain.WriteString(x.tex)
	}
	return `\texorpdfstring{` + tex + `}{` + plain.String() + `}`
}

// wrap applies the macro of level lv (other than lvAnchor and lvRef).
func (r *renderer) wrap(lv int, key, inner string, runs []run) string {
	switch lv {
	case lvCode:
		return `\texttt{` + inner + `}`
	case lvSup:
		return `\textsuperscript{` + inner + `}`
	case lvSub:
		return `\textsubscript{` + inner + `}`
	case lvItalic:
		return `\emph{` + inner + `}`
	case lvBold:
		return `\textbf{` + inner + `}`
	case lvUnderline:
		r.fs[FeatureUlem] = true
		return `\uline{` + inner + `}`
	case lvStrike:
		r.fs[FeatureUlem] = true
		return `\sout{` + inner + `}`
	case lvRole:
		r.fs[FeatureLuzMacros] = true
		return `\luzspan{` + key + `}{` + inner + `}`
	case lvColor:
		r.fs[FeatureXcolor] = true
		return `\textcolor[HTML]{` + key + `}{` + inner + `}`
	case lvLink:
		r.fs[FeatureHyperref] = true
		return r.pdfString(`\href{`+key+`}{`+inner+`}`, runs)
	}
	return inner // lvAnchor and lvRef are handled by group and crossRef
}
