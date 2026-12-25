package ast

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/platform/ids"
)

// ErrValidationFailed is wrapped by every ValidationErrors returned by Validate, so callers can
// test errors.Is(err, ErrValidationFailed). The bridge maps it to ERR_VALIDATION_FAILED.
var ErrValidationFailed = errors.New("ast: document is outside the closed schema")

// RoleCatalog reports which block roles (paragraph, heading, blockquote, semanticContainer
// attrs.role) and span roles (semanticSpan attrs.role) are known: the core roles plus the roles
// registered by plugins (EP-03). Implementations must be safe for concurrent use.
type RoleCatalog interface {
	IsBlockRole(r string) bool
	IsSpanRole(r string) bool
}

// CoreRoles is the RoleCatalog of Core alone: block roles none, chapter, section, subsection,
// epigraph and verse. Core defines no span role, so IsSpanRole is always false; span roles come
// from plugins.
type CoreRoles struct{}

// IsBlockRole reports whether r is one of the core block roles.
func (CoreRoles) IsBlockRole(r string) bool {
	switch r {
	case RoleNone, RoleChapter, RoleSection, RoleSubsection, RoleEpigraph, RoleVerse:
		return true
	}
	return false
}

// IsSpanRole is always false: Core defines no span role.
func (CoreRoles) IsSpanRole(string) bool { return false }

// ValidationError is one violation of the closed schema. Path locates the offending value with
// Go-like selectors from the document root, for example
// "doc.content[1].content[4].marks[0].attrs.url" or "annotations[0].anchorId".
type ValidationError struct {
	Path    string
	Message string
}

// Error returns "<path>: <message>".
func (e ValidationError) Error() string { return e.Path + ": " + e.Message }

// ValidationErrors lists every violation found, in document order. It wraps ErrValidationFailed.
type ValidationErrors []ValidationError

// Error summarises the violations.
func (e ValidationErrors) Error() string {
	switch len(e) {
	case 0:
		return ErrValidationFailed.Error()
	case 1:
		return ErrValidationFailed.Error() + ": " + e[0].Error()
	}
	return fmt.Sprintf("%s: %s (and %d more)", ErrValidationFailed, e[0].Error(), len(e)-1)
}

// Unwrap returns ErrValidationFailed.
func (e ValidationErrors) Unwrap() error { return ErrValidationFailed }

// maxValidationErrors bounds the error list so a hostile document cannot make it huge. When the
// limit is hit, a final entry at path "" says the list was truncated.
const maxValidationErrors = 100

// MaxNestingDepth is the deepest a node may sit below the doc node (the doc node is depth 0).
// Real documents stay far below it (ten nested lists are depth 20); the cap keeps Validate's
// memory linear in document size, since each node's error path grows with its depth, and it
// protects the recursive emitters (LW-123). Validate applies it when a document is saved, and
// CheckNesting when one is loaded (LW-253).
const MaxNestingDepth = 128

// CheckNesting returns the error Validate gives for a document nested deeper than
// MaxNestingDepth, or nil. It checks nothing else, so it can run on a stored document whose
// roles or attrs may no longer be valid.
func CheckNesting(doc NodeDocument) error {
	path := tooDeepAt(doc.Doc, 0)
	if path == nil {
		return nil
	}
	var b strings.Builder
	b.WriteString("doc")
	for _, i := range slices.Backward(path) {
		fmt.Fprintf(&b, ".content[%d]", i)
	}
	return ValidationErrors{{Path: b.String(), Message: fmt.Sprintf(tooDeepMessage, MaxNestingDepth)}}
}

// tooDeepAt returns the child indices, deepest first, of the first node below n that is deeper
// than MaxNestingDepth, or nil. It goes no deeper than that node.
func tooDeepAt(n Node, depth int) []int {
	for i, child := range n.Content {
		if depth == MaxNestingDepth {
			return []int{i}
		}
		if path := tooDeepAt(child, depth+1); path != nil {
			return append(path, i)
		}
	}
	return nil
}

const tooDeepMessage = "nesting is deeper than %d levels"

// Closed attr vocabularies.
var (
	textAligns    = []string{TextAlignInherit, TextAlignLeft, TextAlignCenter, TextAlignRight, TextAlignJustify}
	ornaments     = []string{"asterism", "blank", "line"}
	displayModes  = []string{"selection", "target-title", "page-number", "section-number"}
	authorTypes   = []string{AuthorTypeUser, AuthorTypePlugin}
	annotKinds    = []string{KindComment, KindSuggestion}
	annotStatuses = []string{StatusPending, StatusAccepted, StatusRejected}
	linkSchemes   = []string{"http", "https", "mailto"}
	assetsPrefix  = "assets/"
	maxAnchorSize = 128
)

// Validate checks doc against the closed TipTap schema (references/02 §CLOSED_SCHEMA, §BLOCK
// ATTRS, §INLINE MARKS) and returns nil or a ValidationErrors listing every violation. roles
// decides which block and span roles are known; nil means CoreRoles.
//
// Rules:
//   - schemaVersion is "1.0.0"; nodeId is a ULID.
//   - The root is a doc node. Every node and mark type belongs to the closed set, and each node
//     sits where the content model allows it: doc, blockquote, semanticContainer, tableCell and
//     tableHeader hold block+; paragraph and heading hold inline*; bulletList and orderedList
//     hold listItem+; listItem holds a paragraph then block*; table holds tableRow+; tableRow
//     holds (tableCell|tableHeader)+; footnote holds inline* and never a footnote; sceneBreak,
//     bookImage, text, hardBreak and annotationAnchor hold nothing. text, hardBreak, footnote and
//     annotationAnchor are the inline nodes. Only text nodes carry text, never empty; only
//     inline nodes carry marks, and never the same mark type twice.
//   - Block attrs (paragraph, heading, blockquote, semanticContainer): role is a block role of
//     the catalog; includeInToc is a boolean; tocLevel is an integer in 1..4; tocTitle is a
//     string or null; anchorId is a safe anchor or null; textColor is "#RRGGBB" or null;
//     textAlign is inherit|left|center|right|justify; pluginData is an object of objects,
//     with every integer outside ±(2^53-1) written as a string (D-47; also in the pluginData
//     of the document, of annotations and of every other node and mark).
//     heading.level is an integer in 1..6 when present; orderedList.start is an integer.
//   - sceneBreak.ornament is asterism|blank|line. bookImage.assetPath is a relative path under
//     "assets/" with no "..", "." or empty segment, no backslash, control character or TeX
//     special character; caption is a string or null; widthPercent is a number in (0,100] or
//     null; anchorId is a safe anchor or null.
//   - footnote.id is a ULID. annotationAnchor.id is a non-empty string without control
//     characters.
//   - semanticSpan: role is a span role of the catalog or null; textColor and anchorId as for
//     blocks; pluginData as above. externalLink: url is a string whose scheme, after trimming
//     surrounding whitespace, is http, https or mailto in any letter case (D-17, PF-LNK-007),
//     with no control character anywhere and something after the colon; title is a string or
//     null. crossRef: targetNodeId is a ULID; targetAnchorId is a safe anchor; displayMode is
//     selection|target-title|page-number|section-number.
//   - Ids are unique: footnote ids, annotationAnchor ids and annotation ids each within their
//     own set, and label anchors (block, bookImage and semanticSpan anchorId) together, since
//     they all become \label. A semanticSpan anchorId repeated on adjacent inline siblings is
//     one span split by other marks and counts once.
//   - annotations[]: id is non-empty and unique; anchorId names an annotationAnchor of doc;
//     authorType is user|plugin; kind is comment|suggestion; layer and authorId are non-empty.
//     originalText, proposedText, rationale and status are set only when kind is suggestion,
//     and status, when set, is pending|accepted|rejected (D-31).
//
// Nodes deeper than MaxNestingDepth are not validated: the first one gives a single error at
// its path, and the subtree below it is skipped.
//
// A safe anchor is 1..128 ASCII characters from [A-Za-z0-9._:-] starting with a letter or
// digit, so it can be emitted inside \label{} and \ref{} as is.
//
// Attr keys outside these lists are left alone: LW-013 keeps unknown keys for round trips, and
// the emitter never reads them. Validate never mutates doc.
func Validate(doc NodeDocument, roles RoleCatalog) error {
	if roles == nil {
		roles = CoreRoles{}
	}
	v := &validator{
		roles:       roles,
		labels:      map[string]string{},
		footnotes:   map[string]string{},
		annotAnchor: map[string]string{},
	}
	v.validate(doc)
	if len(v.errs) == 0 {
		return nil
	}
	return v.errs
}

type validator struct {
	roles RoleCatalog
	errs  ValidationErrors
	full  bool
	// depth of the node being validated (doc = 0); tooDeep once MaxNestingDepth was reported
	depth   int
	tooDeep bool
	// first path seen for each id, by id set
	labels      map[string]string
	footnotes   map[string]string
	annotAnchor map[string]string
}

func (v *validator) fail(path, format string, args ...any) {
	if v.full {
		return
	}
	if len(v.errs) == maxValidationErrors {
		v.errs = append(v.errs, ValidationError{Path: "", Message: "too many errors; list truncated"})
		v.full = true
		return
	}
	v.errs = append(v.errs, ValidationError{Path: path, Message: fmt.Sprintf(format, args...)})
}

func (v *validator) validate(doc NodeDocument) {
	if doc.SchemaVersion != SchemaVersion {
		v.fail("schemaVersion", "must be %q, got %q", SchemaVersion, doc.SchemaVersion)
	}
	if !ids.IsValid(doc.NodeID) {
		v.fail("nodeId", "must be a ULID, got %q", doc.NodeID)
	}
	if doc.Doc.Type != NodeDoc {
		v.fail("doc.type", "root node must be %q, got %q", NodeDoc, doc.Doc.Type)
	} else {
		v.node(doc.Doc, "doc", false)
	}
	v.annotations(doc.Annotations)
	v.pluginDataMap(doc.PluginData, "pluginData")
}

// node kinds used by the content model.
const (
	kindBlock = iota
	kindInline
	kindStructural // doc, listItem, tableRow, tableCell, tableHeader: only where named
	kindUnknown
)

func nodeKind(t string) int {
	switch t {
	case NodeParagraph, NodeHeading, NodeBlockquote, NodeSemanticContainer, NodeSceneBreak,
		NodeBookImage, NodeBulletList, NodeOrderedList, NodeTable:
		return kindBlock
	case NodeText, NodeHardBreak, NodeFootnote, NodeAnnotationAnchor:
		return kindInline
	case NodeDoc, NodeListItem, NodeTableRow, NodeTableCell, NodeTableHeader:
		return kindStructural
	}
	return kindUnknown
}

// node validates n, already known to be of a closed type and allowed at path, and its subtree.
// inFootnote is true below a footnote.
func (v *validator) node(n Node, path string, inFootnote bool) {
	if v.depth > MaxNestingDepth {
		if !v.tooDeep {
			v.tooDeep = true
			v.fail(path, tooDeepMessage, MaxNestingDepth)
		}
		return
	}
	v.depth++
	defer func() { v.depth-- }()
	kind := nodeKind(n.Type)
	if n.Type != NodeText && n.Text != "" {
		v.fail(path+".text", "only text nodes carry text")
	}
	if len(n.Marks) > 0 && kind != kindInline {
		v.fail(path+".marks", "marks are only allowed on inline nodes")
	} else if len(n.Marks) > 0 {
		v.marks(n.Marks, path)
	}
	v.attrs(n, path)

	switch n.Type {
	case NodeDoc, NodeBlockquote, NodeSemanticContainer, NodeTableCell, NodeTableHeader:
		v.children(n, path, inFootnote, true, nil, "block", isBlock)
	case NodeParagraph, NodeHeading:
		v.inlineChildren(n, path, inFootnote, false)
	case NodeFootnote:
		v.inlineChildren(n, path, true, true)
	case NodeBulletList, NodeOrderedList:
		v.children(n, path, inFootnote, true, nil, NodeListItem, isType(NodeListItem))
	case NodeListItem:
		v.children(n, path, inFootnote, true, func(i int, t string) bool {
			return i == 0 && t != NodeParagraph
		}, "block", isBlock)
	case NodeTable:
		v.children(n, path, inFootnote, true, nil, NodeTableRow, isType(NodeTableRow))
	case NodeTableRow:
		v.children(n, path, inFootnote, true, nil, "tableCell or tableHeader", func(t string) bool {
			return t == NodeTableCell || t == NodeTableHeader
		})
	case NodeText:
		if n.Text == "" {
			v.fail(path+".text", "text nodes must not be empty")
		}
		v.leaf(n, path)
	default: // sceneBreak, bookImage, hardBreak, annotationAnchor
		v.leaf(n, path)
	}
}

func isBlock(t string) bool { return nodeKind(t) == kindBlock }

func isType(want string) func(string) bool { return func(t string) bool { return t == want } }

func (v *validator) leaf(n Node, path string) {
	if len(n.Content) > 0 {
		v.fail(path+".content", "%s nodes have no content", n.Type)
	}
}

// children validates a container whose children must satisfy allowed. firstBad, when non-nil,
// flags a child at a given index that breaks a positional rule (listItem must start with a
// paragraph).
func (v *validator) children(n Node, path string, inFootnote, nonEmpty bool,
	firstBad func(i int, t string) bool, want string, allowed func(string) bool) {
	if nonEmpty && len(n.Content) == 0 {
		v.fail(path+".content", "%s must contain at least one %s", n.Type, want)
		return
	}
	for i, c := range n.Content {
		cp := fmt.Sprintf("%s.content[%d]", path, i)
		if !v.knownType(c, cp) {
			continue
		}
		if firstBad != nil && firstBad(i, c.Type) {
			v.fail(cp+".type", "%s must start with a paragraph, got %q", n.Type, c.Type)
			continue
		}
		if !allowed(c.Type) {
			v.fail(cp+".type", "%q is not allowed in %s (expected %s)", c.Type, n.Type, want)
			continue
		}
		v.node(c, cp, inFootnote)
	}
}

// inlineChildren validates inline* content. Inside a footnote (inFootnote) a footnote child is
// rejected.
func (v *validator) inlineChildren(n Node, path string, inFootnote, isFootnote bool) {
	prevSpanAnchor := ""
	for i, c := range n.Content {
		cp := fmt.Sprintf("%s.content[%d]", path, i)
		if !v.knownType(c, cp) {
			prevSpanAnchor = ""
			continue
		}
		if nodeKind(c.Type) != kindInline {
			v.fail(cp+".type", "%q is not allowed in %s (expected inline content)", c.Type, n.Type)
			prevSpanAnchor = ""
			continue
		}
		if c.Type == NodeFootnote && (inFootnote || isFootnote) {
			v.fail(cp+".type", "footnotes must not be nested")
			prevSpanAnchor = ""
			continue
		}
		v.node(c, cp, inFootnote || isFootnote)
		prevSpanAnchor = v.spanAnchor(c, cp, prevSpanAnchor)
	}
}

// spanAnchor registers the semanticSpan anchorId of inline node c (if any, and well formed) as
// a label, unless it repeats prev, the span anchor of the previous sibling. It returns c's span
// anchor.
func (v *validator) spanAnchor(c Node, path string, prev string) string {
	for i, m := range c.Marks {
		if m.Type != MarkSemanticSpan {
			continue
		}
		s, ok := m.Attrs[AttrAnchorID].(string)
		if !ok || !isSafeAnchor(s) {
			return ""
		}
		if s != prev {
			v.unique(v.labels, s, fmt.Sprintf("%s.marks[%d].attrs.anchorId", path, i), "anchorId")
		}
		return s
	}
	return ""
}

func (v *validator) knownType(n Node, path string) bool {
	if nodeKind(n.Type) == kindUnknown {
		v.fail(path+".type", "unknown node type %q", n.Type)
		return false
	}
	if n.Type == NodeDoc {
		v.fail(path+".type", "doc is only allowed as the root node")
		return false
	}
	return true
}

func (v *validator) unique(set map[string]string, id, path, what string) {
	if first, dup := set[id]; dup {
		v.fail(path, "duplicate %s %q (first at %s)", what, id, first)
		return
	}
	set[id] = path
}

// attrs validates the attrs of node n.
func (v *validator) attrs(n Node, path string) {
	a := n.Attrs
	ap := path + ".attrs"
	v.safeNumbers(a[AttrPluginData], ap+"."+AttrPluginData)
	switch n.Type {
	case NodeParagraph, NodeHeading, NodeBlockquote, NodeSemanticContainer:
		v.blockAttrs(a, ap)
		if n.Type == NodeHeading {
			if raw, ok := a["level"]; ok {
				if lvl, ok := intAttr(raw); !ok || lvl < 1 || lvl > 6 {
					v.fail(ap+".level", "must be an integer in 1..6, got %s", show(raw))
				}
			}
		}
	case NodeOrderedList:
		if raw, ok := a["start"]; ok {
			if _, ok := intAttr(raw); !ok {
				v.fail(ap+".start", "must be an integer, got %s", show(raw))
			}
		}
	case NodeSceneBreak:
		v.enum(a, "ornament", ap, ornaments, true)
	case NodeBookImage:
		v.assetPath(a, ap)
		v.nullableString(a, "caption", ap)
		if raw, ok := a["widthPercent"]; ok && raw != nil {
			if f, ok := numberAttr(raw); !ok || !(f > 0 && f <= 100) {
				v.fail(ap+".widthPercent", "must be a number in (0,100] or null, got %s", show(raw))
			}
		}
		v.labelAnchor(a, ap)
	case NodeFootnote:
		id, ok := a["id"].(string)
		switch {
		case !ok:
			v.fail(ap+".id", "footnote id must be a ULID string, got %s", show(a["id"]))
		case !ids.IsValid(id):
			v.fail(ap+".id", "footnote id must be a ULID, got %q", id)
		default:
			v.unique(v.footnotes, id, ap+".id", "footnote id")
		}
		v.pluginData(a, ap)
	case NodeAnnotationAnchor:
		id, ok := a["id"].(string)
		switch {
		case !ok || id == "":
			v.fail(ap+".id", "annotationAnchor id must be a non-empty string, got %s", show(a["id"]))
		case hasControl(id):
			v.fail(ap+".id", "annotationAnchor id must not contain control characters")
		default:
			v.unique(v.annotAnchor, id, ap+".id", "annotationAnchor id")
		}
	}
}

func (v *validator) blockAttrs(a map[string]any, ap string) {
	if raw, ok := a[AttrRole]; ok {
		if r, ok := raw.(string); !ok || !v.roles.IsBlockRole(r) {
			v.fail(ap+"."+AttrRole, "unknown block role %s", show(raw))
		}
	}
	if raw, ok := a[AttrIncludeInToc]; ok {
		if _, ok := raw.(bool); !ok {
			v.fail(ap+"."+AttrIncludeInToc, "must be a boolean, got %s", show(raw))
		}
	}
	if raw, ok := a[AttrTocLevel]; ok {
		if lvl, ok := intAttr(raw); !ok || lvl < 1 || lvl > 4 {
			v.fail(ap+"."+AttrTocLevel, "must be an integer in 1..4, got %s", show(raw))
		}
	}
	v.nullableString(a, AttrTocTitle, ap)
	v.labelAnchor(a, ap)
	v.textColor(a, ap)
	v.enum(a, AttrTextAlign, ap, textAligns, false)
	v.pluginData(a, ap)
}

// labelAnchor validates attrs.anchorId of a block or bookImage and registers it as a label.
func (v *validator) labelAnchor(a map[string]any, ap string) {
	raw, ok := a[AttrAnchorID]
	if !ok || raw == nil {
		return
	}
	p := ap + "." + AttrAnchorID
	s, ok := raw.(string)
	if !ok || !isSafeAnchor(s) {
		v.fail(p, "must be null or a safe anchor ([A-Za-z0-9._:-], 1..%d chars, starting with a letter or digit), got %s", maxAnchorSize, show(raw))
		return
	}
	v.unique(v.labels, s, p, "anchorId")
}

func (v *validator) textColor(a map[string]any, ap string) {
	raw, ok := a[AttrTextColor]
	if !ok || raw == nil {
		return
	}
	if s, ok := raw.(string); !ok || !isHexColor(s) {
		v.fail(ap+"."+AttrTextColor, "must be null or a #RRGGBB color, got %s", show(raw))
	}
}

func (v *validator) nullableString(a map[string]any, key, ap string) {
	raw, ok := a[key]
	if !ok || raw == nil {
		return
	}
	if _, ok := raw.(string); !ok {
		v.fail(ap+"."+key, "must be a string or null, got %s", show(raw))
	}
}

func (v *validator) enum(a map[string]any, key, ap string, values []string, required bool) {
	raw, ok := a[key]
	if !ok && !required {
		return
	}
	if s, ok := raw.(string); ok && contains(values, s) {
		return
	}
	v.fail(ap+"."+key, "must be one of %s, got %s", strings.Join(values, "|"), show(raw))
}

// pluginData validates attrs.pluginData: absent, or an object whose namespaces are non-empty
// keys mapped to objects.
func (v *validator) pluginData(a map[string]any, ap string) {
	raw, ok := a[AttrPluginData]
	if !ok {
		return
	}
	p := ap + "." + AttrPluginData
	m, ok := raw.(map[string]any)
	if !ok {
		v.fail(p, "must be an object, got %s", show(raw))
		return
	}
	for _, ns := range sortedKeys(m) {
		if ns == "" {
			v.fail(p, "namespace must not be empty")
			continue
		}
		if _, ok := m[ns].(map[string]any); !ok {
			v.fail(p+"."+ns, "namespace data must be an object, got %s", show(m[ns]))
		}
	}
}

// safeNumbers refuses numbers of the plugin data at path p that the frontend cannot hold
// exactly (D-47). Only the first one is reported.
func (v *validator) safeNumbers(data any, p string) {
	if at, n, found := workspace.FindUnsafeNumber(data); found {
		v.fail(p+at, "integers outside ±(2^53-1) must be strings, got %s", n)
	}
}

// pluginDataMap validates the pluginData at path p of the document itself or of an annotation.
func (v *validator) pluginDataMap(m workspace.PluginDataMap, p string) {
	for _, ns := range slices.Sorted(maps.Keys(m)) {
		if ns == "" {
			v.fail(p, "namespace must not be empty")
			continue
		}
		v.safeNumbers(m[ns], p+"."+ns)
	}
}

func (v *validator) assetPath(a map[string]any, ap string) {
	p := ap + ".assetPath"
	s, ok := a["assetPath"].(string)
	if !ok {
		v.fail(p, "must be a string, got %s", show(a["assetPath"]))
		return
	}
	if msg := assetPathProblem(s); msg != "" {
		v.fail(p, "%s, got %q", msg, s)
	}
}

// assetPathProblem returns why s is not a safe path under assets/, or "".
func assetPathProblem(s string) string {
	if !utf8.ValidString(s) {
		return "must be valid UTF-8"
	}
	for _, r := range s {
		switch {
		case r == '\\':
			return `must use "/" separators, not backslashes`
		case isControl(r):
			return "must not contain control characters"
		case strings.ContainsRune(`{}%#~^$&"`, r):
			return "must not contain TeX special characters"
		}
	}
	if !strings.HasPrefix(s, assetsPrefix) {
		return `must be a relative path under "assets/"`
	}
	segs := strings.Split(s[len(assetsPrefix):], "/")
	for _, seg := range segs {
		switch seg {
		case "":
			return "must not contain empty segments or end with /"
		case ".", "..":
			return `must not contain "." or ".." segments`
		}
	}
	return ""
}

// marks validates the marks of an inline node at path.
func (v *validator) marks(ms []Mark, path string) {
	seen := map[string]int{}
	for i, m := range ms {
		mp := fmt.Sprintf("%s.marks[%d]", path, i)
		if !IsMarkType(m.Type) {
			v.fail(mp+".type", "unknown mark type %q", m.Type)
			continue
		}
		if first, dup := seen[m.Type]; dup {
			v.fail(mp+".type", "duplicate mark %q (first at marks[%d])", m.Type, first)
			continue
		}
		seen[m.Type] = i
		ap := mp + ".attrs"
		v.safeNumbers(m.Attrs[AttrPluginData], ap+"."+AttrPluginData)
		switch m.Type {
		case MarkSemanticSpan:
			if raw, ok := m.Attrs[AttrRole]; ok && raw != nil {
				if r, ok := raw.(string); !ok || !v.roles.IsSpanRole(r) {
					v.fail(ap+"."+AttrRole, "unknown span role %s", show(raw))
				}
			}
			v.textColor(m.Attrs, ap)
			if raw, ok := m.Attrs[AttrAnchorID]; ok && raw != nil {
				// Uniqueness is checked by inlineChildren, which knows the siblings.
				if s, ok := raw.(string); !ok || !isSafeAnchor(s) {
					v.fail(ap+"."+AttrAnchorID, "must be null or a safe anchor ([A-Za-z0-9._:-], 1..%d chars, starting with a letter or digit), got %s", maxAnchorSize, show(raw))
				}
			}
			v.pluginData(m.Attrs, ap)
		case MarkExternalLink:
			if raw, ok := m.Attrs["url"]; !ok {
				v.fail(ap+".url", "externalLink must have a url")
			} else if s, ok := raw.(string); !ok {
				v.fail(ap+".url", "must be a string, got %s", show(raw))
			} else if msg := LinkURLProblem(s); msg != "" {
				v.fail(ap+".url", "%s, got %q", msg, s)
			}
			v.nullableString(m.Attrs, "title", ap)
		case MarkCrossRef:
			if s, ok := m.Attrs["targetNodeId"].(string); !ok || !ids.IsValid(s) {
				v.fail(ap+".targetNodeId", "must be a ULID, got %s", show(m.Attrs["targetNodeId"]))
			}
			if s, ok := m.Attrs["targetAnchorId"].(string); !ok || !isSafeAnchor(s) {
				v.fail(ap+".targetAnchorId", "must be a non-empty safe anchor ([A-Za-z0-9._:-], 1..%d chars, starting with a letter or digit), got %s", maxAnchorSize, show(m.Attrs["targetAnchorId"]))
			}
			v.enum(m.Attrs, "displayMode", ap, displayModes, true)
		}
	}
}

// TrimLinkURL returns an externalLink url without surrounding whitespace and U+FEFF: the form D-17
// judges and every output writes.
func TrimLinkURL(s string) string {
	return strings.TrimFunc(s, func(r rune) bool { return unicode.IsSpace(r) || r == '\uFEFF' })
}

// LinkURLProblem returns why s is not an allowed externalLink url, or "". It is the one policy of
// D-17, shared by Validate and the preflight rule PF-LNK-007 (LW-251): the scheme is read after
// TrimLinkURL and compared case-insensitively against http, https and mailto. Control characters
// are refused anywhere, since browsers and PDF viewers drop some of them ("java\tscript:").
func LinkURLProblem(s string) string {
	if !utf8.ValidString(s) {
		return "must be valid UTF-8"
	}
	t := TrimLinkURL(s)
	for _, r := range t {
		if isControl(r) {
			return "must not contain control characters"
		}
	}
	colon := strings.IndexByte(t, ':')
	if colon <= 0 || !isScheme(t[:colon]) {
		return "must start with an http, https or mailto scheme"
	}
	scheme := strings.ToLower(t[:colon])
	if !contains(linkSchemes, scheme) {
		return fmt.Sprintf("scheme %q is not allowed (http, https or mailto)", scheme)
	}
	if colon == len(t)-1 {
		return "must have a target after the scheme"
	}
	return ""
}

// isScheme reports whether s is an RFC 3986 scheme: ALPHA *( ALPHA / DIGIT / "+" / "-" / "." ).
func isScheme(s string) bool {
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

func (v *validator) annotations(as []Annotation) {
	seen := map[string]string{}
	for i, a := range as {
		p := fmt.Sprintf("annotations[%d]", i)
		if a.ID == "" || hasControl(a.ID) {
			v.fail(p+".id", "must be a non-empty string without control characters, got %q", a.ID)
		} else {
			v.unique(seen, a.ID, p+".id", "annotation id")
		}
		if _, ok := v.annotAnchor[a.AnchorID]; !ok {
			v.fail(p+".anchorId", "no annotationAnchor with id %q in doc", a.AnchorID)
		}
		if !contains(authorTypes, a.AuthorType) {
			v.fail(p+".authorType", "must be one of %s, got %q", strings.Join(authorTypes, "|"), a.AuthorType)
		}
		if !contains(annotKinds, a.Kind) {
			v.fail(p+".kind", "must be one of %s, got %q", strings.Join(annotKinds, "|"), a.Kind)
		}
		if a.Layer == "" {
			v.fail(p+".layer", "must not be empty")
		}
		if a.AuthorID == "" {
			v.fail(p+".authorId", "must not be empty")
		}
		v.pluginDataMap(a.PluginData, p+".pluginData")
		v.suggestionFields(a, p)
	}
}

// suggestionFields checks the D-31 proposal fields of annotation a at path p.
func (v *validator) suggestionFields(a Annotation, p string) {
	if a.Kind != KindSuggestion {
		for _, f := range []struct{ key, val string }{
			{"originalText", a.OriginalText}, {"proposedText", a.ProposedText},
			{"rationale", a.Rationale}, {"status", a.Status},
		} {
			if f.val != "" {
				v.fail(p+"."+f.key, "is allowed only when kind is %s", KindSuggestion)
			}
		}
		return
	}
	if a.Status != "" && !contains(annotStatuses, a.Status) {
		v.fail(p+".status", "must be one of %s, got %q", strings.Join(annotStatuses, "|"), a.Status)
	}
}

// isSafeAnchor reports whether s is 1..maxAnchorSize ASCII characters from [A-Za-z0-9._:-]
// starting with a letter or digit.
func isSafeAnchor(s string) bool {
	if s == "" || len(s) > maxAnchorSize {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		alnum := 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9'
		if i == 0 && !alnum {
			return false
		}
		if !alnum && c != '.' && c != '_' && c != ':' && c != '-' {
			return false
		}
	}
	return true
}

func isHexColor(s string) bool {
	if len(s) != 7 || s[0] != '#' {
		return false
	}
	for i := 1; i < 7; i++ {
		c := s[i]
		if !('0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F') {
			return false
		}
	}
	return true
}

// isControl reports C0, DEL, C1 and the Unicode format characters that can hide or reorder text
// (bidi overrides, zero-width characters, BOM).
func isControl(r rune) bool {
	return unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
}

func hasControl(s string) bool { return strings.IndexFunc(s, isControl) >= 0 }

// numberAttr accepts the number forms a decoded attr may take (json.Number, float64, int).
func numberAttr(v any) (float64, bool) {
	switch t := v.(type) {
	case int:
		return float64(t), true
	case float64:
		return t, !math.IsNaN(t) && !math.IsInf(t, 0)
	case json.Number:
		f, err := strconv.ParseFloat(string(t), 64)
		return f, err == nil && !math.IsInf(f, 0)
	}
	return 0, false
}

// show renders an attr value for an error message.
func show(v any) string {
	switch t := v.(type) {
	case nil:
		return "null"
	case string:
		return strconv.Quote(t)
	case json.Number:
		return t.String()
	case bool, int, float64:
		return fmt.Sprint(t)
	case map[string]any:
		return "an object"
	case []any:
		return "an array"
	}
	return fmt.Sprintf("%T", v)
}

func contains(values []string, s string) bool { return slices.Contains(values, s) }

func sortedKeys(m map[string]any) []string { return slices.Sorted(maps.Keys(m)) }
