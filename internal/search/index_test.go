package search

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	domain "github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/events"
	"github.com/benyallan/luz-writer/internal/workspace"
)

const (
	nodeA = "01JN0DEA000000000000000000"
	nodeB = "01JN0DEB000000000000000000"
)

// fixture covers each thing the index keeps. The first word is split over
// two text nodes, and its accents are written in both normal forms.
const fixture = `{
  "schemaVersion": "1.0.0", "nodeId": "01JN0DEA000000000000000000",
  "doc": {"type": "doc", "content": [
    {"type": "heading", "attrs": {"level": 1, "role": "chapter", "pluginData": {"com.example.a": {"status": "draft", "tags": ["x"], "n": 3, "on": true, "nil": null}}},
     "content": [{"type": "text", "text": "A\u00e7"}, {"type": "text", "text": "a\u0303o", "marks": [{"type": "bold"}]}, {"type": "text", "text": " e rea\u00e7\u00e3o"}]},
    {"type": "paragraph", "attrs": {"role": "none"}, "content": [
      {"type": "text", "text": "Era "},
      {"type": "annotationAnchor", "attrs": {"id": "anchor-1"}},
      {"type": "text", "text": "Jo\u00e3o", "marks": [{"type": "italic"}, {"type": "semanticSpan", "attrs": {"role": "com.example.a:person", "pluginData": {"com.example.a": {"ref": "joao"}}}}]},
      {"type": "footnote", "content": [{"type": "paragraph", "content": [{"type": "text", "text": "Rodap\u00e9"}]}]},
      {"type": "hardBreak"},
      {"type": "text", "text": "fim"}]},
    {"type": "paragraph"},
    {"type": "bookImage", "attrs": {"src": "assets/x.png", "caption": "Um mapa"}},
    {"type": "bulletList", "content": [{"type": "listItem", "content": [{"type": "paragraph", "content": [{"type": "text", "text": "item"}]}]}]}
  ]},
  "annotations": [
    {"id": "n1", "layer": "review", "anchorId": "anchor-1", "authorType": "user", "authorId": "u", "kind": "comment", "body": "secret", "resolved": false, "pluginData": {"com.example.b": {"score": 7}}},
    {"id": "n2", "layer": "plugin:com.example.a", "anchorId": "gone", "authorType": "user", "authorId": "u", "kind": "comment", "body": "", "resolved": false, "pluginData": {}}],
  "pluginData": {"com.example.a": {"doc": "yes", "deep": {"k": "v"}}}
}`

func loadFixture(t testing.TB) ast.NodeDocument {
	t.Helper()
	var doc ast.NodeDocument
	if err := json.Unmarshal([]byte(fixture), &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

// textDoc is a document with one paragraph.
func textDoc(id, text string) ast.NodeDocument {
	doc := ast.NewEmptyDocument(id)
	doc.Doc.Content[0].Content = []ast.Node{{Type: ast.NodeText, Text: text}}
	return doc
}

func rebuild(t testing.TB, ix *Index, docs map[string]ast.NodeDocument) {
	t.Helper()
	if err := ix.Rebuild(context.Background(), docs); err != nil {
		t.Fatal(err)
	}
}

func wantNodes(t testing.TB, ix *Index, k termKind, value string, want ...string) {
	t.Helper()
	if got := ix.nodesWith(term{k, value}); !slices.Equal(got, want) {
		t.Errorf("nodes with %v %q = %v, want %v", k, value, got, want)
	}
}

func TestIndex_RebuildFixture(t *testing.T) {
	t.Parallel()
	ix := NewIndex()
	rebuild(t, ix, map[string]ast.NodeDocument{nodeA: loadFixture(t), nodeB: textDoc(nodeB, "AÇÃO")})
	wantNodes(t, ix, kindWord, "acao", nodeA, nodeB)

	var got []string
	for tm := range ix.entry(nodeA).terms {
		got = append(got, fmt.Sprint(tm.kind, " ", tm.value))
	}
	slices.Sort(got)
	want := []string{
		"0 acao", "0 e", "0 era", "0 fim", "0 item", "0 joao", "0 mapa", "0 reacao", "0 rodape", "0 um",
		"1 chapter", "1 com.example.a:person",
		"2 bold", "2 italic", "2 semanticSpan",
		"3 plugin:com.example.a", "3 review",
		"4 com.example.a/doc", "4 com.example.a/n", "4 com.example.a/on", "4 com.example.a/ref", "4 com.example.a/status", "4 com.example.b/score",
	}
	if !slices.Equal(got, want) {
		t.Errorf("terms = %q\nwant %q", got, want)
	}
}

func TestIndex_Blocks(t *testing.T) {
	t.Parallel()
	ix := NewIndex()
	ix.Update(nodeA, loadFixture(t))
	e := ix.entry(nodeA)
	plugin := func(kv ...any) domain.PluginDataMap {
		m := map[string]any{}
		for i := 0; i < len(kv); i += 2 {
			m[kv[i].(string)] = kv[i+1]
		}
		return domain.PluginDataMap{"com.example.a": m}
	}
	want := []block{
		{Path: []int{0}, Role: "chapter", Text: "Aça\u0303o e reação", Spans: []span{{Start: 3, End: 7, Marks: []string{"bold"}}},
			PluginData: plugin("status", "draft", "n", json.Number("3"), "on", true)},
		{Path: []int{1}, Text: "Era João\nfim", Spans: []span{{
			Start: 4, End: 9, Marks: []string{"italic", "semanticSpan"}, Roles: []string{"com.example.a:person"}, PluginData: plugin("ref", "joao")}}},
		{Path: []int{1, 3, 0}, Text: "Rodapé"},
		{Path: []int{3}, Text: "Um mapa"},
		{Path: []int{4, 0, 0}, Text: "item"},
	}
	if len(e.Blocks) != len(want) {
		t.Fatalf("%d blocks, want %d: %+v", len(e.Blocks), len(want), e.Blocks)
	}
	for i := range want {
		if fmt.Sprintf("%+v", e.Blocks[i]) != fmt.Sprintf("%+v", want[i]) {
			t.Errorf("block %d = %+v\nwant %+v", i, e.Blocks[i], want[i])
		}
	}
	if !reflect.DeepEqual(e.PluginData, plugin("doc", "yes")) {
		t.Errorf("document plugin data = %v", e.PluginData)
	}
	notes := []note{
		{ID: "n1", Layer: "review", Block: 1, Offset: 4, PluginData: domain.PluginDataMap{"com.example.b": {"score": json.Number("7")}}},
		{ID: "n2", Layer: "plugin:com.example.a", Block: -1},
	}
	if !reflect.DeepEqual(e.Notes, notes) {
		t.Errorf("notes = %+v\nwant %+v", e.Notes, notes)
	}
}

// TestIndex_AnchorAlone keeps the place of an annotation in a paragraph
// that has nothing else.
func TestIndex_AnchorAlone(t *testing.T) {
	t.Parallel()
	doc := ast.NewEmptyDocument(nodeA)
	doc.Doc.Content[0].Content = []ast.Node{{Type: ast.NodeAnnotationAnchor, Attrs: map[string]any{"id": "x"}}}
	doc.Annotations = []ast.Annotation{{ID: "n", Layer: "l", AnchorID: "x"}}
	e := newEntry(doc)
	if len(e.Blocks) != 1 || e.Notes[0].Block != 0 {
		t.Errorf("blocks %+v, notes %+v", e.Blocks, e.Notes)
	}
}

// TestIndex_DeepPaths checks the paths of deep siblings, for which
// ast.Walk reuses one path slice.
func TestIndex_DeepPaths(t *testing.T) {
	t.Parallel()
	doc := textDoc(nodeA, "x")
	p := doc.Doc.Content[0]
	quote := ast.Node{Type: ast.NodeBlockquote, Content: []ast.Node{p, p, p}}
	item := ast.Node{Type: ast.NodeListItem, Content: []ast.Node{quote, p}}
	doc.Doc.Content = []ast.Node{{Type: ast.NodeBulletList, Content: []ast.Node{item}}}
	var got []string
	for _, b := range newEntry(doc).Blocks {
		got = append(got, fmt.Sprint(b.Path))
	}
	if want := []string{"[0 0 0 0]", "[0 0 0 1]", "[0 0 0 2]", "[0 0 1]"}; !slices.Equal(got, want) {
		t.Errorf("paths = %v, want %v", got, want)
	}
}

func TestIndex_Words(t *testing.T) {
	t.Parallel()
	for in, want := range map[string][]string{
		"":                         {},
		"É, não? D'Água--2ª":       {"e", "nao", "d", "agua", "2a"},
		"STRASSE straße ﬁm":        {"strasse", "strasse", "fim"},
		"İstanbul Ǆ":               {"istanbul", "dz"},
		"co\u00adordenar a\u200bb": {"coordenar", "ab"},
		"Ἀθῆναι Йод":               {"αθηναι", "иод"},
		"日本語 हिन्दी":               {"日本語", "हिन्दी"},
		"が か กิน กน":               {"か\u3099", "か", "กิน", "กน"},
		"Łódź Søren Đà ırmak":      {"lodz", "soren", "da", "irmak"},
		"שָׁלוֹם كِتَاب":           {"שלום", "كتاب"},
		"a_b\tc\u00a0d":            {"a", "b", "c", "d"},
		"№ ℌ":                      {"no", "h"},
		"\xff ok":                  {"ok"},
	} {
		if got := words(in); !slices.Equal(got, want) {
			t.Errorf("words(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestIndex_UpdateAndRemove checks that nothing of the old content stays.
func TestIndex_UpdateAndRemove(t *testing.T) {
	t.Parallel()
	ix := NewIndex()
	ix.Update(nodeA, loadFixture(t))
	ix.Update(nodeB, textDoc(nodeB, "item comum"))
	ix.Update(nodeA, textDoc(nodeA, "novo comum"))
	wantNodes(t, ix, kindWord, "acao")
	wantNodes(t, ix, kindLayer, "review")
	wantNodes(t, ix, kindWord, "item", nodeB)
	wantNodes(t, ix, kindWord, "comum", nodeA, nodeB)

	ix.Remove("unknown")
	ix.Remove(nodeA)
	wantNodes(t, ix, kindWord, "comum", nodeB)
	ix.Remove(nodeB)
	if len(ix.nodes) != 0 || len(ix.postings) != 0 {
		t.Errorf("left after Remove: %v %v", ix.nodes, ix.postings)
	}
}

func TestIndex_RebuildReplaces(t *testing.T) {
	t.Parallel()
	ix := NewIndex()
	ix.Update(nodeA, textDoc(nodeA, "velho"))
	rebuild(t, ix, map[string]ast.NodeDocument{nodeB: textDoc(nodeB, "novo")})
	wantNodes(t, ix, kindWord, "velho")
	wantNodes(t, ix, kindWord, "novo", nodeB)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, docs := range []map[string]ast.NodeDocument{nil, {nodeA: textDoc(nodeA, "x")}} {
		if err := ix.Rebuild(ctx, docs); !errors.Is(err, context.Canceled) {
			t.Errorf("Rebuild with an ended context = %v", err)
		}
	}
	wantNodes(t, ix, kindWord, "novo", nodeB)
	rebuild(t, ix, nil)
	if len(ix.nodes) != 0 || ix.changed != nil {
		t.Errorf("nodes %v, changed %v", ix.nodes, ix.changed)
	}
}

// hookContext runs hook when Rebuild first asks for its error.
type hookContext struct {
	context.Context
	once *sync.Once
	hook func()
}

func (c hookContext) Err() error { c.once.Do(c.hook); return nil }

// TestIndex_ChangesDuringRebuild checks that a change made while Rebuild
// runs is not undone by its older documents.
func TestIndex_ChangesDuringRebuild(t *testing.T) {
	t.Parallel()
	ix := NewIndex()
	docs := map[string]ast.NodeDocument{nodeA: textDoc(nodeA, "velho"), nodeB: textDoc(nodeB, "velho")}
	ctx := hookContext{context.Background(), &sync.Once{}, func() {
		ix.Update(nodeA, textDoc(nodeA, "novo"))
		ix.Remove(nodeB)
	}}
	if err := ix.Rebuild(ctx, docs); err != nil {
		t.Fatal(err)
	}
	wantNodes(t, ix, kindWord, "velho")
	wantNodes(t, ix, kindWord, "novo", nodeA)
}

func TestIndex_Subscribe(t *testing.T) {
	t.Parallel()
	hub, ix := events.NewHub(), NewIndex()
	docs := map[string]ast.NodeDocument{nodeA: textDoc(nodeA, "primeiro")}
	var fail error
	unsubscribe := ix.Subscribe(hub, func(id string) (ast.NodeDocument, error) {
		if fail != nil {
			return ast.NodeDocument{}, fail
		}
		return docs[id], nil
	})
	publish := func() {
		hub.Publish(events.TopicDocumentUpdated, "main", workspace.DocumentUpdatedPayload{NodeID: nodeA, Revision: 1})
	}
	publish()
	wantNodes(t, ix, kindWord, "primeiro", nodeA)
	docs[nodeA] = textDoc(nodeA, "segundo")
	hub.Publish(events.TopicDocumentUpdated, "", "not a payload")
	wantNodes(t, ix, kindWord, "primeiro", nodeA)
	publish()
	wantNodes(t, ix, kindWord, "primeiro")
	wantNodes(t, ix, kindWord, "segundo", nodeA)

	fail = errors.New("disk")
	publish()
	wantNodes(t, ix, kindWord, "segundo", nodeA)
	fail = fmt.Errorf("load: %w", workspace.ErrNodeFileMissing)
	publish()
	wantNodes(t, ix, kindWord, "segundo")

	fail = nil
	unsubscribe()
	publish()
	wantNodes(t, ix, kindWord, "segundo")
}

// TestIndex_SubscribeKeepsTheNewest saves one node from many goroutines:
// the index must end with the last content.
func TestIndex_SubscribeKeepsTheNewest(t *testing.T) {
	t.Parallel()
	hub, ix := events.NewHub(), NewIndex()
	var mu sync.Mutex
	version := 0
	defer ix.Subscribe(hub, func(id string) (ast.NodeDocument, error) {
		mu.Lock()
		doc := textDoc(id, fmt.Sprintf("v%d", version))
		mu.Unlock()
		// Lets another save come between the read and the update.
		time.Sleep(rand.N(time.Millisecond))
		return doc, nil
	})()
	var wg sync.WaitGroup
	for range 200 {
		wg.Go(func() {
			mu.Lock()
			version++
			mu.Unlock()
			hub.Publish(events.TopicDocumentUpdated, "", workspace.DocumentUpdatedPayload{NodeID: nodeA})
		})
	}
	wg.Wait()
	wantNodes(t, ix, kindWord, "v200", nodeA)
}

// TestIndex_Concurrent runs 50 readers and 50 writers with rebuilds, then
// checks that the postings agree with the entries.
func TestIndex_Concurrent(t *testing.T) {
	t.Parallel()
	ix := NewIndex()
	fix := loadFixture(t)
	docs := map[string]ast.NodeDocument{}
	for i := range 10 {
		docs[fmt.Sprint("n", i)] = fix
	}
	rebuild(t, ix, docs)
	var wg sync.WaitGroup
	for g := range 50 {
		wg.Go(func() {
			for i := range 20 {
				ix.nodesWith(term{kindWord, "acao"})
				if e := ix.entry(fmt.Sprint("n", i%10)); e != nil {
					_ = len(e.Blocks[0].Text)
				}
			}
		})
		wg.Go(func() {
			for i := range 20 {
				id := fmt.Sprint("n", (g+i)%10)
				switch {
				case g == 0:
					rebuild(t, ix, docs)
				case i%5 == 0:
					ix.Remove(id)
				case i%2 == 0:
					ix.Update(id, fix)
				default:
					ix.Update(id, textDoc(id, fmt.Sprint("w", g)))
				}
			}
		})
	}
	wg.Wait()
	check := NewIndex()
	for id, e := range ix.nodes {
		check.put(id, e)
	}
	if !reflect.DeepEqual(ix.postings, check.postings) {
		t.Error("the postings do not match the nodes")
	}
}

// BenchmarkIndex_Rebuild indexes a book of 100 chapters of about 5,000
// words each.
func BenchmarkIndex_Rebuild(b *testing.B) {
	docs := map[string]ast.NodeDocument{}
	for i := range 100 {
		doc := ast.NewEmptyDocument(fmt.Sprint(i))
		for p := range 100 {
			text := ""
			for w := range 50 {
				text += fmt.Sprintf("Ação%d palavra ", (i*p+w)%900)
			}
			doc.Doc.Content = append(doc.Doc.Content, ast.Node{Type: ast.NodeParagraph, Content: []ast.Node{{Type: ast.NodeText, Text: text}}})
		}
		docs[fmt.Sprint(i)] = doc
	}
	for b.Loop() {
		rebuild(b, NewIndex(), docs)
	}
}
