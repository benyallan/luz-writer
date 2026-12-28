package search

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"unicode"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	domain "github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/events"
	"github.com/benyallan/luz-writer/internal/platform/textfold"
	"github.com/benyallan/luz-writer/internal/workspace"
)

// termKind says what a term is.
type termKind uint8

const (
	kindWord   termKind = iota // a folded word of the text (see words)
	kindRole                   // a block or semanticSpan role
	kindMark                   // a mark type, such as "bold"
	kindLayer                  // an annotation layer
	kindPlugin                 // a pluginData key, "<plugin id>/<key>" (pluginTerm)
)

// term is one entry of the inverted index.
type term struct {
	kind  termKind
	value string
}

// span is a run of a block's text that has marks. Start and End are byte
// offsets in block.Text.
type span struct {
	Start, End int
	Marks      []string // mark types, in document order
	Roles      []string // roles of its semanticSpan marks
	PluginData domain.PluginDataMap
}

// block is one AST node that has text of its own, a role or plugin data.
// Text joins the text nodes directly inside it, with "\n" for a hard break;
// for a bookImage it is the caption. A footnote is not part of the text
// around it: its paragraphs are blocks of their own.
type block struct {
	Path       []int // child indices from the doc node
	Role       string
	Text       string
	Spans      []span
	PluginData domain.PluginDataMap
}

// note is one annotation. Block is the index in nodeEntry.Blocks of the
// block that holds its anchor and Offset the byte offset of the anchor in
// that block's text; Block is -1 when the document has no such anchor.
type note struct {
	ID, Layer     string
	Block, Offset int
	PluginData    domain.PluginDataMap
}

// nodeEntry is everything the index keeps about one node. It is never
// changed after it is built, so a reader may use it without the lock.
type nodeEntry struct {
	Blocks     []block
	Notes      []note
	PluginData domain.PluginDataMap // of the document itself
	terms      map[term]struct{}
}

// Index is the in-memory inverted index of a project (EP-05): the words of
// the text, roles, marks, annotation layers and plugin data keys of every
// node. It is safe for concurrent use.
//
// Words are matched without case and diacritics: "acao" finds "Ação".
//
// Only pluginData keys whose value is a string, a number or a boolean are
// indexed. Core gives plugin data no meaning, so the values are kept but are
// not part of the text.
type Index struct {
	rebuild sync.Mutex // held by the Rebuild in progress

	mu       sync.RWMutex
	nodes    map[string]*nodeEntry
	postings map[term]map[string]struct{} // term -> node ids
	// changed holds the nodes updated or removed while a Rebuild runs; nil
	// when none does.
	changed map[string]struct{}
}

// NewIndex returns an empty Index.
func NewIndex() *Index {
	return &Index{nodes: map[string]*nodeEntry{}, postings: map[term]map[string]struct{}{}}
}

// Rebuild replaces the whole index with docs, keyed by node id. Readers see
// the old index until it returns. A node that Update or Remove changes while
// Rebuild runs keeps that change, which is newer than docs. When ctx ends
// first, Rebuild returns its error and the index stays as it was.
//
// A change saved after the caller read docs but before it calls Rebuild is
// not seen: Subscribe first, read docs, and Update the nodes that changed in
// between.
func (ix *Index) Rebuild(ctx context.Context, docs map[string]ast.NodeDocument) error {
	ix.rebuild.Lock()
	defer ix.rebuild.Unlock()

	ix.mu.Lock()
	ix.changed = map[string]struct{}{}
	ix.mu.Unlock()

	next := NewIndex()
	err := ctx.Err()
	for id, doc := range docs {
		if err = ctx.Err(); err != nil {
			break
		}
		next.put(id, newEntry(doc))
	}

	ix.mu.Lock()
	defer ix.mu.Unlock()
	changed := ix.changed
	ix.changed = nil
	if err != nil {
		return err
	}
	for id := range changed {
		next.drop(id)
		if e := ix.nodes[id]; e != nil {
			next.put(id, e)
		}
	}
	ix.nodes, ix.postings = next.nodes, next.postings
	return nil
}

// Update indexes doc as the current content of nodeID, in place of what the
// index had. It does not keep doc.
func (ix *Index) Update(nodeID string, doc ast.NodeDocument) {
	e := newEntry(doc)
	ix.mu.Lock()
	defer ix.mu.Unlock()
	ix.drop(nodeID)
	ix.put(nodeID, e)
	ix.touch(nodeID)
}

// Remove drops nodeID from the index. An unknown id is ignored.
func (ix *Index) Remove(nodeID string) {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	ix.drop(nodeID)
	ix.touch(nodeID)
}

// Subscribe keeps the index current: on each document:updated it reads the
// node with load and calls Update. load must read the file under the node's
// shared lock, as workspace.DocStore.Load does. A node whose file is gone is
// removed; on any other error the index keeps what it had.
//
// The work runs on the publisher's goroutine, so a search that starts after
// a save returned sees that save. Nodes deleted from the project publish no
// document:updated: their owner calls Remove.
func (ix *Index) Subscribe(h *events.Hub, load func(nodeID string) (ast.NodeDocument, error)) (unsubscribe func()) {
	// Held from load to Update: otherwise, of two saves of one node, the
	// older content could be indexed last.
	var mu sync.Mutex
	return h.Subscribe(events.TopicDocumentUpdated, func(env events.Envelope) {
		p, ok := env.Payload.(workspace.DocumentUpdatedPayload)
		if !ok {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		doc, err := load(p.NodeID)
		switch {
		case err == nil:
			ix.Update(p.NodeID, doc)
		case errors.Is(err, workspace.ErrNodeFileMissing):
			ix.Remove(p.NodeID)
		default:
			slog.Warn("search: node not indexed", "nodeId", p.NodeID, "error", err)
		}
	})
}

// nodesWith returns the ids of the nodes that have t, sorted.
func (ix *Index) nodesWith(t term) []string {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	ids := make([]string, 0, len(ix.postings[t]))
	for id := range ix.postings[t] {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

// entry returns what the index has about nodeID, or nil.
func (ix *Index) entry(nodeID string) *nodeEntry {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	return ix.nodes[nodeID]
}

// put adds e, for a node the index does not have. The caller holds ix.mu.
func (ix *Index) put(nodeID string, e *nodeEntry) {
	ix.nodes[nodeID] = e
	for t := range e.terms {
		ids := ix.postings[t]
		if ids == nil {
			ids = map[string]struct{}{}
			ix.postings[t] = ids
		}
		ids[nodeID] = struct{}{}
	}
}

// drop removes nodeID and its postings. The caller holds ix.mu.
func (ix *Index) drop(nodeID string) {
	e := ix.nodes[nodeID]
	if e == nil {
		return
	}
	delete(ix.nodes, nodeID)
	for t := range e.terms {
		delete(ix.postings[t], nodeID)
		if len(ix.postings[t]) == 0 {
			delete(ix.postings, t)
		}
	}
}

// touch records a change for the Rebuild in progress. The caller holds ix.mu.
func (ix *Index) touch(nodeID string) {
	if ix.changed != nil {
		ix.changed[nodeID] = struct{}{}
	}
}

// anchorPos is where an annotationAnchor stands.
type anchorPos struct{ block, offset int }

// newEntry extracts what the index keeps of doc.
func newEntry(doc ast.NodeDocument) *nodeEntry {
	e := &nodeEntry{terms: map[term]struct{}{}}
	anchors := map[string]anchorPos{}
	ast.Walk(doc.Doc, func(path []int, n ast.Node) bool {
		e.addBlock(path, n, anchors)
		return true
	})
	e.PluginData = e.pluginData(doc.PluginData)
	for _, a := range doc.Annotations {
		n := note{ID: a.ID, Layer: a.Layer, Block: -1, PluginData: e.pluginData(a.PluginData)}
		if pos, ok := anchors[a.AnchorID]; ok {
			n.Block, n.Offset = pos.block, pos.offset
		}
		e.Notes = append(e.Notes, n)
		e.add(kindLayer, a.Layer)
	}
	return e
}

func (e *nodeEntry) add(k termKind, value string) {
	if value != "" {
		e.terms[term{k, value}] = struct{}{}
	}
}

// isInline reports whether n is part of the text of its parent.
func isInline(n ast.Node) bool {
	switch n.Type {
	case ast.NodeText, ast.NodeHardBreak, ast.NodeFootnote, ast.NodeAnnotationAnchor:
		return true
	}
	return false
}

// addBlock adds the block of n, if it has something to keep, and records
// the anchors directly inside it.
func (e *nodeEntry) addBlock(path []int, n ast.Node, anchors map[string]anchorPos) {
	if isInline(n) {
		return
	}
	b := block{Path: slices.Clone(path), PluginData: e.pluginData(ast.PluginDataAttr(n.Attrs))}
	if role, _ := n.Attrs[ast.AttrRole].(string); role != ast.RoleNone {
		b.Role = role
	}
	var text strings.Builder
	if n.Type == ast.NodeBookImage {
		caption, _ := n.Attrs["caption"].(string)
		text.WriteString(caption)
	}
	hasAnchor := false
	for _, c := range n.Content {
		switch c.Type {
		case ast.NodeText:
			start := text.Len()
			text.WriteString(c.Text)
			if len(c.Marks) > 0 {
				b.Spans = append(b.Spans, e.span(start, text.Len(), c.Marks))
			}
		case ast.NodeHardBreak:
			text.WriteByte('\n')
		case ast.NodeAnnotationAnchor:
			if id, _ := c.Attrs["id"].(string); id != "" {
				anchors[id] = anchorPos{len(e.Blocks), text.Len()}
				hasAnchor = true
			}
		}
	}
	b.Text = text.String()
	if b.Text == "" && b.Role == "" && b.PluginData == nil && !hasAnchor {
		return
	}
	e.add(kindRole, b.Role)
	for _, w := range words(b.Text) {
		e.add(kindWord, w)
	}
	e.Blocks = append(e.Blocks, b)
}

func (e *nodeEntry) span(start, end int, marks []ast.Mark) span {
	s := span{Start: start, End: end}
	for _, m := range marks {
		s.Marks = append(s.Marks, m.Type)
		e.add(kindMark, m.Type)
		if m.Type != ast.MarkSemanticSpan {
			continue
		}
		if role, _ := m.Attrs[ast.AttrRole].(string); role != "" && role != ast.RoleNone {
			s.Roles = append(s.Roles, role)
			e.add(kindRole, role)
		}
		for id, ns := range e.pluginData(ast.PluginDataAttr(m.Attrs)) {
			if s.PluginData == nil {
				s.PluginData = domain.PluginDataMap{}
			}
			s.PluginData[id] = ns
		}
	}
	return s
}

// pluginData returns the indexable part of m, or nil when it has none, and
// adds its keys to the terms.
func (e *nodeEntry) pluginData(m domain.PluginDataMap) domain.PluginDataMap {
	var out domain.PluginDataMap
	for id, ns := range m {
		for key, v := range ns {
			switch v.(type) {
			case string, bool, json.Number, float64:
			default:
				continue
			}
			if out == nil {
				out = domain.PluginDataMap{}
			}
			if out[id] == nil {
				out[id] = map[string]any{}
			}
			out[id][key] = v
			e.add(kindPlugin, pluginTerm(id, key))
		}
	}
	return out
}

// pluginTerm is the kindPlugin value of key in the data of plugin id. A
// plugin id has no "/".
func pluginTerm(id, key string) string { return id + "/" + key }

// diacriticScripts are the scripts whose nonspacing marks are diacritics or
// optional vowel points. In others, such as Kana, Thai and Devanagari, a
// mark makes another letter or a vowel, so fold keeps it.
var diacriticScripts = []*unicode.RangeTable{unicode.Latin, unicode.Greek, unicode.Cyrillic, unicode.Hebrew, unicode.Arabic}

// strokeLetters are Latin letters with a stroke, and the dotless i, which
// have no Unicode decomposition.
var strokeLetters = map[rune]rune{'ł': 'l', 'ø': 'o', 'đ': 'd', 'ħ': 'h', 'ŧ': 't', 'ı': 'i'}

// fold returns s without case, diacritics and invisible format characters
// (such as a soft hyphen), so that "Ação" and "acao" are equal.
func fold(s string) string {
	s = textfold.Decompose(textfold.CaselessKey(textfold.Decompose(s)))
	strip := true // whether a mark here is a diacritic
	return strings.Map(func(r rune) rune {
		switch {
		case unicode.Is(unicode.Cf, r):
			return -1
		case unicode.Is(unicode.Mn, r):
			if strip {
				return -1
			}
			return r
		}
		strip = !unicode.IsLetter(r) || unicode.In(r, diacriticScripts...)
		if plain, ok := strokeLetters[r]; ok {
			return plain
		}
		return r
	}, s)
}

// words returns the folded words of s: its runs of letters, digits and
// marks. Text written without spaces between words, as in Japanese or Thai,
// is one long word.
func words(s string) []string {
	return strings.FieldsFunc(fold(s), func(r rune) bool {
		return !unicode.In(r, unicode.L, unicode.N, unicode.M)
	})
}
