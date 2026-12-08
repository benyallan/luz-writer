package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"unicode/utf8"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	"github.com/benyallan/luz-writer/internal/domain/workspace"
)

// previewRunes is the length of AnchorSummary.PreviewText and CrossRefTarget.Snippet, in runes
// (Unicode code points).
const previewRunes = 80

// AnchorSummary describes one cross-reference anchor (references/06 §DocumentBridge
// ListAllAnchors).
//
// Role is the semantic role of the element that defines the anchor: the block's attrs.role for a
// block anchor, the mark's role for a semanticSpan anchor, and ast.RoleNone when there is none
// (always for bookImage, which has no role).
type AnchorSummary struct {
	NodeID      string `json:"nodeId"`
	NodeTitle   string `json:"nodeTitle"`
	AnchorID    string `json:"anchorId"`
	PreviewText string `json:"previewText"`
	Role        string `json:"role"`
}

// CrossRefTarget is the result of resolving a crossRef mark (references/06 §DocumentBridge
// ResolveCrossRef). When Exists is false, NodeID and AnchorID echo the request and NodeTitle is
// set only if the node is a content node of the manifest.
type CrossRefTarget struct {
	Exists    bool   `json:"exists"`
	NodeID    string `json:"nodeId"`
	NodeTitle string `json:"nodeTitle"`
	AnchorID  string `json:"anchorId"`
	Snippet   string `json:"snippet"`
}

// AnchorIndex is a point-in-time index of every cross-reference anchor of a project.
//
// Anchors are the label anchors of references/02: attrs.anchorId of paragraph, heading,
// blockquote and semanticContainer blocks, attrs.anchorId of bookImage, and the anchorId of
// semanticSpan marks. annotationAnchor ids are NOT indexed: they anchor annotations and plugin
// proposals (D-31), are invisible in output and can never be a crossRef target.
//
// An AnchorIndex is immutable after BuildAnchorIndex returns, so it is safe for concurrent use.
// It does not follow later saves: rebuild it (a full rebuild is the v1 strategy; incremental
// indexing is LW-072).
type AnchorIndex struct {
	all    []AnchorSummary            // DFS node order, then document order
	byID   map[string][]int           // anchorId -> positions in all, ascending
	titles map[string]string          // content node id -> title
	dupes  map[string][]AnchorSummary // anchorId -> definitions, when more than one
}

// BuildAnchorIndex scans every content node (NodeItem.HasContent) of m, in depth-first pre-order
// of m.Tree, and indexes its anchors in document order.
//
// Consistency: the node files are read while holding RLockMany on all content nodes at once, so
// the index is a snapshot of one instant: no Save, Create or Delete of any of those nodes can land
// between two reads. The files are read through the unexported DocStore.readNode rather than
// DocStore.Load, because Load takes the node's RLock itself and re-entering a sync.RWMutex read
// lock while a writer is queued deadlocks. Decoding happens after the locks are released.
//
// A content node whose file is missing fails the build with an error wrapping ErrNodeFileMissing;
// a non-ULID node id fails with ErrInvalidNodeID, a corrupt file with ErrNodeFileCorrupt and a
// file holding another nodeId with ErrNodeIDMismatch, exactly like DocStore.Load.
func BuildAnchorIndex(m workspace.ProjectManifest, docs *DocStore) (*AnchorIndex, error) {
	if docs == nil {
		return nil, errors.New("workspace: build anchor index: nil DocStore")
	}

	nodes := contentNodes(m.Tree)
	idx := &AnchorIndex{
		byID:   make(map[string][]int),
		titles: make(map[string]string, len(nodes)),
		dupes:  make(map[string][]AnchorSummary),
	}
	nodeIDs := make([]string, len(nodes))
	for i, n := range nodes {
		if err := checkNodeID(n.ID); err != nil {
			return nil, fmt.Errorf("workspace: build anchor index: %w", err)
		}
		nodeIDs[i] = n.ID
		idx.titles[n.ID] = n.Title
	}

	raw, err := readSnapshot(docs, nodeIDs)
	if err != nil {
		return nil, fmt.Errorf("workspace: build anchor index: %w", err)
	}

	for i, n := range nodes {
		doc, err := decodeNodeDocument(n.ID, raw[i])
		if err != nil {
			return nil, fmt.Errorf("workspace: build anchor index: %w", err)
		}
		collectAnchors(doc.Doc, func(anchorID, preview, role string) {
			idx.byID[anchorID] = append(idx.byID[anchorID], len(idx.all))
			idx.all = append(idx.all, AnchorSummary{
				NodeID:      n.ID,
				NodeTitle:   n.Title,
				AnchorID:    anchorID,
				PreviewText: preview,
				Role:        role,
			})
		})
	}

	for id, pos := range idx.byID {
		if len(pos) < 2 {
			continue
		}
		list := make([]AnchorSummary, len(pos))
		for j, p := range pos {
			list[j] = idx.all[p]
		}
		idx.dupes[id] = list
	}
	return idx, nil
}

// All returns every anchor, ordered by the depth-first position of its node in the manifest tree
// and then by document order inside the node. The slice is a copy.
func (i *AnchorIndex) All() []AnchorSummary {
	out := make([]AnchorSummary, len(i.all))
	copy(out, i.all)
	return out
}

// Resolve looks up anchorID inside node nodeID. When the anchor is defined more than once in that
// node, the first definition in document order wins.
func (i *AnchorIndex) Resolve(nodeID, anchorID string) CrossRefTarget {
	for _, p := range i.byID[anchorID] {
		a := i.all[p]
		if a.NodeID == nodeID {
			return CrossRefTarget{
				Exists:    true,
				NodeID:    a.NodeID,
				NodeTitle: a.NodeTitle,
				AnchorID:  a.AnchorID,
				Snippet:   a.PreviewText,
			}
		}
	}
	return CrossRefTarget{NodeID: nodeID, NodeTitle: i.titles[nodeID], AnchorID: anchorID}
}

// Duplicates returns every anchorId defined more than once in the project (in one node or across
// nodes; LaTeX labels are global), each with its definitions in All() order. The map and slices
// are copies.
func (i *AnchorIndex) Duplicates() map[string][]AnchorSummary {
	out := make(map[string][]AnchorSummary, len(i.dupes))
	for id, list := range i.dupes {
		out[id] = append([]AnchorSummary(nil), list...)
	}
	return out
}

// contentNodes returns the HasContent nodes of tree in depth-first pre-order. Children of a node
// without content are still visited.
func contentNodes(tree []workspace.NodeItem) []workspace.NodeItem {
	var out []workspace.NodeItem
	var visit func([]workspace.NodeItem)
	visit = func(items []workspace.NodeItem) {
		for _, n := range items {
			if n.HasContent {
				out = append(out, n)
			}
			visit(n.Children)
		}
	}
	visit(tree)
	return out
}

// readSnapshot reads the raw files of nodeIDs while holding read locks on all of them at once.
// raw[i] belongs to nodeIDs[i].
func readSnapshot(docs *DocStore, nodeIDs []string) ([][]byte, error) {
	raw := make([][]byte, len(nodeIDs))
	var missing []string
	var readErr error

	unlock := docs.locks.RLockMany(nodeIDs)
	for i, id := range nodeIDs {
		data, err := docs.readNode(id)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				missing = append(missing, id)
			}
			readErr = missingOr(id, "read", err)
			break
		}
		raw[i] = data
	}
	unlock()

	// Like DocStore.Load: drop lock entries created for files that do not exist.
	for _, id := range missing {
		docs.locks.Forget(id)
	}
	if readErr != nil {
		return nil, readErr
	}
	return raw, nil
}

// decodeNodeDocument decodes a node file read for nodeID with the same checks and errors as
// DocStore.Load (which cannot be reused here, see BuildAnchorIndex).
func decodeNodeDocument(nodeID string, data []byte) (ast.NodeDocument, error) {
	var doc ast.NodeDocument
	if err := json.Unmarshal(data, &doc); err != nil {
		return ast.NodeDocument{}, fmt.Errorf("workspace: decode node %s: %w", nodeID, errors.Join(ErrNodeFileCorrupt, err))
	}
	if doc.NodeID != nodeID {
		return ast.NodeDocument{}, fmt.Errorf("workspace: node file %s holds nodeId %q: %w", nodeID, doc.NodeID, ErrNodeIDMismatch)
	}
	return doc, nil
}

// collectAnchors walks root in document order and calls emit for each label anchor.
//
// A semanticSpan anchorId repeated on adjacent inline siblings is one anchor (TipTap splits a
// mark across text nodes), matching the validator's label rule.
func collectAnchors(root ast.Node, emit func(anchorID, preview, role string)) {
	ast.Walk(root, func(_ []int, n ast.Node) bool {
		switch n.Type {
		case ast.NodeParagraph, ast.NodeHeading, ast.NodeBlockquote, ast.NodeSemanticContainer:
			if id := stringAttr(n.Attrs, ast.AttrAnchorID); id != "" {
				emit(id, preview(plainText(n)), ast.ParseBlockAttrs(n).Role)
			}
		case ast.NodeBookImage:
			if id := stringAttr(n.Attrs, ast.AttrAnchorID); id != "" {
				emit(id, preview(stringAttr(n.Attrs, "caption")), ast.RoleNone)
			}
		}
		// Span anchors live on the inline children of n (paragraph, heading or footnote). Their
		// preview is the text of that inline container.
		prev := ""
		var text *string
		for _, c := range n.Content {
			id, role := spanAnchor(c)
			if id != "" && id != prev {
				if text == nil {
					s := preview(plainText(n))
					text = &s
				}
				emit(id, *text, role)
			}
			prev = id
		}
		return true
	})
}

// spanAnchor returns the anchorId and role of the first semanticSpan mark of inline node c, or ""
// when it has none. role defaults to ast.RoleNone.
func spanAnchor(c ast.Node) (id, role string) {
	for _, m := range c.Marks {
		if m.Type != ast.MarkSemanticSpan {
			continue
		}
		id = stringAttr(m.Attrs, ast.AttrAnchorID)
		if id == "" {
			return "", ""
		}
		role = stringAttr(m.Attrs, ast.AttrRole)
		if role == "" {
			role = ast.RoleNone
		}
		return id, role
	}
	return "", ""
}

// stringAttr returns attrs[key] when it is a string, else "".
func stringAttr(attrs map[string]any, key string) string {
	s, _ := attrs[key].(string)
	return s
}

// plainText returns the visible text of n: text nodes concatenated, a hardBreak as one space,
// child blocks separated by one space. Footnote bodies and annotationAnchors are left out.
// Whitespace runs are collapsed and the result is trimmed.
func plainText(n ast.Node) string {
	var b strings.Builder
	var visit func(ast.Node)
	visit = func(n ast.Node) {
		switch n.Type {
		case ast.NodeText:
			b.WriteString(n.Text)
			return
		case ast.NodeHardBreak:
			b.WriteByte(' ')
			return
		case ast.NodeFootnote, ast.NodeAnnotationAnchor:
			return
		}
		for _, c := range n.Content {
			visit(c)
		}
		b.WriteByte(' ') // block boundary
	}
	if n.Type == ast.NodeFootnote {
		// The inline container itself is a footnote: its own body is the text.
		for _, c := range n.Content {
			visit(c)
		}
	} else {
		visit(n)
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// preview truncates s to its first previewRunes runes.
func preview(s string) string {
	if utf8.RuneCountInString(s) <= previewRunes {
		return s
	}
	count := 0
	for i := range s {
		if count == previewRunes {
			return s[:i]
		}
		count++
	}
	return s
}
