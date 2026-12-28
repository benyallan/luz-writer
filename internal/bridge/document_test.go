package bridge

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	domain "github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/events"
	"github.com/benyallan/luz-writer/internal/platform/ids"
	wsvc "github.com/benyallan/luz-writer/internal/workspace"
)

// docRecorder collects document:updated envelopes.
type docRecorder struct {
	mu   sync.Mutex
	envs []events.Envelope
}

func (r *docRecorder) got() []events.Envelope {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.envs)
}

type docFixture struct {
	b      *DocumentBridge
	ws     *wsvc.Service
	hub    *events.Hub
	dir    string
	nodeID string // the first content node of the project
	rec    *docRecorder
}

// newDocFixture returns a DocumentBridge over a real workspace service with a freshly created
// project (open=true) or no project open.
func newDocFixture(t *testing.T, open bool) *docFixture {
	t.Helper()
	ws := wsvc.NewService(nil, nil)
	f := &docFixture{ws: ws, hub: events.NewHub(), dir: filepath.Join(t.TempDir(), "book"), rec: &docRecorder{}}
	t.Cleanup(func() { _ = ws.Close() }) // after TempDir, so it runs first: Windows keeps a folder in use
	if open {
		m, err := ws.Create(f.dir, "Book", "")
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		f.nodeID = docFirstContentNode(m.Tree)
		if f.nodeID == "" {
			t.Fatal("new project has no content node")
		}
	}
	f.hub.Subscribe(events.TopicDocumentUpdated, func(e events.Envelope) {
		f.rec.mu.Lock()
		defer f.rec.mu.Unlock()
		f.rec.envs = append(f.rec.envs, e)
	})
	b, err := NewDocumentBridge(DocumentDeps{Workspace: ws, Hub: f.hub})
	if err != nil {
		t.Fatalf("NewDocumentBridge: %v", err)
	}
	f.b = b
	return f
}

func docFirstContentNode(tree []domain.NodeItem) string {
	for _, n := range tree {
		if n.HasContent {
			return n.ID
		}
		if id := docFirstContentNode(n.Children); id != "" {
			return id
		}
	}
	return ""
}

func (f *docFixture) nodeFile(nodeID string) string {
	return filepath.Join(f.dir, "nodes", nodeID+".ast.json")
}

func (f *docFixture) readFile(t *testing.T, nodeID string) []byte {
	t.Helper()
	data, err := os.ReadFile(f.nodeFile(nodeID))
	if err != nil {
		t.Fatalf("read node file: %v", err)
	}
	return data
}

// docFromJSON decodes a NodeDocument whose JSON has one %s for the node id.
func docFromJSON(t *testing.T, format, nodeID string) ast.NodeDocument {
	t.Helper()
	var d ast.NodeDocument
	if err := json.Unmarshal(fmt.Appendf(nil, format, nodeID), &d); err != nil {
		t.Fatalf("decode doc: %v", err)
	}
	return d
}

// docParagraph returns a valid document of nodeID with one paragraph holding text.
func docParagraph(nodeID, text string) ast.NodeDocument {
	d := ast.NewEmptyDocument(nodeID)
	d.Doc.Content = []ast.Node{{Type: ast.NodeParagraph, Content: []ast.Node{{Type: "text", Text: text}}}}
	return d
}

const docAnchorsJSON = `{
  "schemaVersion": "1.0.0",
  "nodeId": "%s",
  "doc": {"type": "doc", "content": [
    {"type": "heading", "attrs": {"level": 1, "role": "chapter", "anchorId": "ch-one"}, "content": [
      {"type": "text", "text": "Chapter One"}
    ]},
    {"type": "paragraph", "content": [
      {"type": "text", "text": "Lead "},
      {"type": "annotationAnchor", "attrs": {"id": "a1"}},
      {"type": "text", "text": "the quick fox"}
    ]}
  ]},
  "annotations": [],
  "pluginData": {}
}`

func docWantCode(t *testing.T, err error, code ErrorCode) *BridgeError {
	t.Helper()
	be, ok := err.(*BridgeError)
	if !ok {
		t.Fatalf("err = %v (%T), want *BridgeError %s", err, err, code)
	}
	if be.Code != code {
		t.Fatalf("code = %s (%q), want %s", be.Code, be.Message, code)
	}
	return be
}

func TestDocumentBridge_BoundMethodsMatchContract(t *testing.T) {
	t.Parallel()
	typ := reflect.TypeFor[*DocumentBridge]()
	var got []string
	for m := range typ.Methods() {
		got = append(got, m.Name)
	}
	// SearchWorkspace is added by LW-073 (EP-05 index).
	want := []string{"ListAllAnchors", "LoadNodeDocument", "ResolveAnnotationProposal", "ResolveCrossRef", "SaveNodeDocument"}
	if !slices.Equal(got, want) {
		t.Fatalf("exported methods = %v, want exactly %v (06-ipc §DocumentBridge)", got, want)
	}

	sigs := map[string]any{
		"LoadNodeDocument":          (*DocumentBridge).LoadNodeDocument,
		"SaveNodeDocument":          (*DocumentBridge).SaveNodeDocument,
		"ListAllAnchors":            (*DocumentBridge).ListAllAnchors,
		"ResolveCrossRef":           (*DocumentBridge).ResolveCrossRef,
		"ResolveAnnotationProposal": (*DocumentBridge).ResolveAnnotationProposal,
	}
	wantSigs := map[string]reflect.Type{
		"LoadNodeDocument":          reflect.TypeOf(func(*DocumentBridge, string) (*LoadedNodeDocument, error) { return nil, nil }),
		"SaveNodeDocument":          reflect.TypeOf(func(*DocumentBridge, ast.NodeDocument, int64, string) (uint64, error) { return 0, nil }),
		"ListAllAnchors":            reflect.TypeOf(func(*DocumentBridge) ([]wsvc.AnchorSummary, error) { return nil, nil }),
		"ResolveCrossRef":           reflect.TypeOf(func(*DocumentBridge, string, string) (*wsvc.CrossRefTarget, error) { return nil, nil }),
		"ResolveAnnotationProposal": reflect.TypeOf(func(*DocumentBridge, string, string, bool, string) (*LoadedNodeDocument, error) { return nil, nil }),
	}
	for name, fn := range sigs {
		if got := reflect.TypeOf(fn); got != wantSigs[name] {
			t.Errorf("%s has type %v, want %v", name, got, wantSigs[name])
		}
	}
}

func TestNewDocumentBridge_RequiresDeps(t *testing.T) {
	t.Parallel()
	ws := wsvc.NewService(nil, nil)
	for name, deps := range map[string]DocumentDeps{
		"no workspace": {Hub: events.NewHub()},
		"no hub":       {Workspace: ws},
	} {
		if b, err := NewDocumentBridge(deps); err == nil || b != nil {
			t.Errorf("%s: NewDocumentBridge = %v, %v; want nil and an error", name, b, err)
		}
	}
}

func TestDocumentBridge_NoProjectOpen(t *testing.T) {
	t.Parallel()
	f := newDocFixture(t, false)
	id := ids.New()
	calls := map[string]func() error{
		"LoadNodeDocument": func() error { _, err := f.load(id); return err },
		"SaveNodeDocument": func() error { return f.save(docParagraph(id, "x"), "w1") },
		"ListAllAnchors":   func() error { _, err := f.b.ListAllAnchors(); return err },
		"ResolveCrossRef":  func() error { _, err := f.b.ResolveCrossRef(id, "a"); return err },
		"ResolveAnnotationProposal": func() error {
			_, err := f.b.ResolveAnnotationProposal(id, "p", true, "w1")
			return err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) { docWantCode(t, call(), ErrProjectNotOpen) })
	}
	if n := len(f.rec.got()); n != 0 {
		t.Fatalf("%d events published with no project open", n)
	}
}

func TestLoadNodeDocument(t *testing.T) {
	t.Parallel()
	f := newDocFixture(t, true)

	doc, err := f.load(f.nodeID)
	if err != nil {
		t.Fatalf("LoadNodeDocument: %v", err)
	}
	if doc.NodeID != f.nodeID || doc.Doc.Type != ast.NodeDoc {
		t.Fatalf("loaded %+v, want the document of node %s", doc, f.nodeID)
	}

	docWantCode(t, func() error { _, err := f.load(ids.New()); return err }(), ErrValidationFailed)
	docWantCode(t, func() error { _, err := f.load("../escape"); return err }(), ErrPathTraversal)
}

func TestSaveNodeDocument_WritesAndPublishesWithOrigin(t *testing.T) {
	t.Parallel()
	f := newDocFixture(t, true)

	want := docParagraph(f.nodeID, "Hello & welcome")
	if err := f.save(want, "win-main"); err != nil {
		t.Fatalf("SaveNodeDocument: %v", err)
	}

	got, err := f.load(f.nodeID)
	if err != nil {
		t.Fatalf("LoadNodeDocument: %v", err)
	}
	wantJSON, _ := json.Marshal(want)
	gotJSON, _ := json.Marshal(got)
	if !bytes.Equal(gotJSON, wantJSON) {
		t.Fatalf("stored %s, want %s", gotJSON, wantJSON)
	}

	envs := f.rec.got()
	if len(envs) != 1 {
		t.Fatalf("got %d document:updated events, want 1", len(envs))
	}
	env := envs[0]
	if env.Topic != events.TopicDocumentUpdated || env.OriginWindowID != "win-main" {
		t.Fatalf("envelope topic %q origin %q, want document:updated from win-main", env.Topic, env.OriginWindowID)
	}
	payload, err := json.Marshal(env.Payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	wantPayload := fmt.Sprintf(`{"nodeId":%q,"originWindowId":"win-main","revision":%d}`,
		f.nodeID, f.ws.Docs().Revision(f.nodeID))
	if string(payload) != wantPayload {
		t.Fatalf("payload = %s, want %s (06-ipc §EVENTHUB document:updated)", payload, wantPayload)
	}

	// A second save bumps the revision by exactly one.
	if err := f.save(docParagraph(f.nodeID, "again"), ""); err != nil {
		t.Fatalf("second SaveNodeDocument: %v", err)
	}
	envs = f.rec.got()
	r1 := envs[0].Payload.(wsvc.DocumentUpdatedPayload).Revision
	r2 := envs[1].Payload.(wsvc.DocumentUpdatedPayload).Revision
	if r2 != r1+1 || envs[1].OriginWindowID != "" {
		t.Fatalf("second event revision %d origin %q, want %d and \"\"", r2, envs[1].OriginWindowID, r1+1)
	}
}

func TestSaveNodeDocument_KeepsNoReferenceToCallerDocument(t *testing.T) {
	t.Parallel()
	f := newDocFixture(t, true)
	doc := docParagraph(f.nodeID, "original")
	doc.PluginData = domain.PluginDataMap{"com.example": {"k": "v"}}
	if err := f.save(doc, ""); err != nil {
		t.Fatalf("SaveNodeDocument: %v", err)
	}
	before := f.readFile(t, f.nodeID)
	doc.Doc.Content[0].Content[0].Text = "mutated"
	doc.PluginData["com.example"]["k"] = "changed"
	if after := f.readFile(t, f.nodeID); !bytes.Equal(before, after) {
		t.Fatal("node file changed after the caller mutated its document")
	}
}

func TestSaveNodeDocument_InvalidASTLeavesFileUntouched(t *testing.T) {
	t.Parallel()
	f := newDocFixture(t, true)
	before := f.readFile(t, f.nodeID)

	cases := map[string]ast.NodeDocument{
		"unknown node type": func() ast.NodeDocument {
			d := ast.NewEmptyDocument(f.nodeID)
			d.Doc.Content = []ast.Node{{Type: "iframe"}}
			return d
		}(),
		"unknown mark": func() ast.NodeDocument {
			d := docParagraph(f.nodeID, "x")
			d.Doc.Content[0].Content[0].Marks = []ast.Mark{{Type: "blink"}}
			return d
		}(),
		"wrong schema version": func() ast.NodeDocument {
			d := docParagraph(f.nodeID, "x")
			d.SchemaVersion = "9.9.9"
			return d
		}(),
		"root not doc": func() ast.NodeDocument {
			d := docParagraph(f.nodeID, "x")
			d.Doc.Type = ast.NodeParagraph
			return d
		}(),
		"not writable as JSON": func() ast.NodeDocument {
			d := docParagraph(f.nodeID, "x")
			d.Doc.Content[0].Attrs = map[string]any{ast.AttrAnchorID: func() {}}
			return d
		}(),
	}
	for name, doc := range cases {
		t.Run(name, func(t *testing.T) {
			docWantCode(t, f.save(doc, "w1"), ErrValidationFailed)
			if after := f.readFile(t, f.nodeID); !bytes.Equal(before, after) {
				t.Fatalf("node file changed:\nbefore %s\nafter  %s", before, after)
			}
		})
	}
	if n := len(f.rec.got()); n != 0 {
		t.Fatalf("%d events published for rejected saves", n)
	}
}

func TestSaveNodeDocument_UnknownNodeIsNotCreated(t *testing.T) {
	t.Parallel()
	f := newDocFixture(t, true)
	id := ids.New()
	docWantCode(t, f.save(docParagraph(id, "x"), "w1"), ErrValidationFailed)
	if _, err := os.Stat(f.nodeFile(id)); !os.IsNotExist(err) {
		t.Fatalf("save of an unknown node created its file (stat err %v)", err)
	}
	docWantCode(t, f.save(docParagraph("../../etc", "x"), "w1"), ErrPathTraversal)
	if n := len(f.rec.got()); n != 0 {
		t.Fatalf("%d events published for rejected saves", n)
	}
}

// TestSaveNodeDocument_ConcurrentSavesSerialize runs 20 concurrent saves of one node. Each must
// succeed, the file must end up as exactly one of the saved documents, and the 20 events must
// carry the distinct revisions 1..20 (run with -race).
func TestSaveNodeDocument_ConcurrentSavesSerialize(t *testing.T) {
	t.Parallel()
	f := newDocFixture(t, true)
	base := f.ws.Docs().Revision(f.nodeID)

	const n = 20
	texts := make(map[string]bool, n)
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := range n {
		text := fmt.Sprintf("writer %02d", i)
		texts[text] = true
		wg.Go(func() {
			errs <- f.save(docParagraph(f.nodeID, text), fmt.Sprintf("win-%02d", i))
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("SaveNodeDocument: %v", err)
		}
	}

	var stored ast.NodeDocument
	if err := json.Unmarshal(f.readFile(t, f.nodeID), &stored); err != nil {
		t.Fatalf("node file is not valid JSON after concurrent saves: %v", err)
	}
	if err := ast.Validate(stored, nil); err != nil {
		t.Fatalf("node file is not a valid document: %v", err)
	}
	if got := stored.Doc.Content[0].Content[0].Text; !texts[got] {
		t.Fatalf("stored text %q is none of the saved documents", got)
	}

	envs := f.rec.got()
	if len(envs) != n {
		t.Fatalf("got %d events, want %d", len(envs), n)
	}
	var revs []uint64
	for _, e := range envs {
		p := e.Payload.(wsvc.DocumentUpdatedPayload)
		if p.OriginWindowID != e.OriginWindowID {
			t.Fatalf("payload origin %q != envelope origin %q", p.OriginWindowID, e.OriginWindowID)
		}
		revs = append(revs, p.Revision)
	}
	slices.Sort(revs)
	for i, r := range revs {
		if r != base+uint64(i)+1 {
			t.Fatalf("revisions = %v, want %d..%d each once", revs, base+1, base+n)
		}
	}
	if got := f.ws.Docs().Revision(f.nodeID); got != base+n {
		t.Fatalf("final revision %d, want %d", got, base+n)
	}
}

func TestListAllAnchorsAndResolveCrossRef(t *testing.T) {
	t.Parallel()
	f := newDocFixture(t, true)

	got, err := f.b.ListAllAnchors()
	if err != nil {
		t.Fatalf("ListAllAnchors on a new project: %v", err)
	}
	if got == nil || len(got) != 0 {
		t.Fatalf("ListAllAnchors on a new project = %#v, want an empty non-nil slice", got)
	}

	if err := f.save(docFromJSON(t, docAnchorsJSON, f.nodeID), ""); err != nil {
		t.Fatalf("SaveNodeDocument: %v", err)
	}
	got, err = f.b.ListAllAnchors()
	if err != nil {
		t.Fatalf("ListAllAnchors: %v", err)
	}
	if len(got) != 1 || got[0].NodeID != f.nodeID || got[0].AnchorID != "ch-one" ||
		got[0].PreviewText != "Chapter One" || got[0].Role != "chapter" {
		t.Fatalf("ListAllAnchors = %+v, want the ch-one chapter anchor only (annotationAnchor ids are not indexed)", got)
	}

	hit, err := f.b.ResolveCrossRef(f.nodeID, "ch-one")
	if err != nil {
		t.Fatalf("ResolveCrossRef: %v", err)
	}
	if !hit.Exists || hit.NodeID != f.nodeID || hit.AnchorID != "ch-one" || hit.Snippet == "" {
		t.Fatalf("ResolveCrossRef hit = %+v", hit)
	}

	miss, err := f.b.ResolveCrossRef(f.nodeID, "nope")
	if err != nil {
		t.Fatalf("ResolveCrossRef miss: %v", err)
	}
	if miss.Exists || miss.NodeID != f.nodeID || miss.AnchorID != "nope" {
		t.Fatalf("ResolveCrossRef miss = %+v, want exists=false echoing the ids", miss)
	}
}

func TestListAllAnchors_CorruptNodeFailsWholeCall(t *testing.T) {
	t.Parallel()
	f := newDocFixture(t, true)
	if err := os.WriteFile(f.nodeFile(f.nodeID), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	docWantCode(t, func() error { _, err := f.b.ListAllAnchors(); return err }(), ErrInternal)
}

func TestResolveAnnotationProposal(t *testing.T) {
	t.Parallel()
	for _, accept := range []bool{true, false} {
		t.Run(fmt.Sprintf("accept=%v", accept), func(t *testing.T) {
			t.Parallel()
			f := newDocFixture(t, true)
			if err := f.save(docFromJSON(t, docAnchorsJSON, f.nodeID), ""); err != nil {
				t.Fatalf("SaveNodeDocument: %v", err)
			}
			proposalID := ids.New()
			err := wsvc.NewProposalService(f.ws.Docs(), f.hub).Add(f.nodeID, wsvc.AnnotationProposal{
				ID: proposalID, Layer: "plugin:com.example.style", AnchorID: "a1",
				AuthorType: ast.AuthorTypePlugin, AuthorID: "com.example.style", Kind: ast.KindSuggestion,
				OriginalText: "the quick", ProposedText: "a swift",
			})
			if err != nil {
				t.Fatalf("Add proposal: %v", err)
			}

			doc, err := f.b.ResolveAnnotationProposal(f.nodeID, proposalID, accept, "win-a")
			if err != nil {
				t.Fatalf("ResolveAnnotationProposal: %v", err)
			}
			wantStatus, wantText := ast.StatusRejected, "the quick fox"
			if accept {
				wantStatus, wantText = ast.StatusAccepted, "a swift fox"
			}
			if st := doc.Document.Annotations[0].Status; st != wantStatus {
				t.Fatalf("status = %q, want %q", st, wantStatus)
			}
			stored, err := f.load(f.nodeID)
			if err != nil {
				t.Fatal(err)
			}
			para := stored.Doc.Content[1].Content
			if got := para[len(para)-1].Text; got != wantText {
				t.Fatalf("anchored text = %q, want %q", got, wantText)
			}
			envs := f.rec.got()
			last := envs[len(envs)-1].Payload.(wsvc.DocumentUpdatedPayload)
			if last.NodeID != f.nodeID || last.Revision != f.ws.Docs().Revision(f.nodeID) {
				t.Fatalf("last document:updated = %+v", last)
			}
			// LW-195: the caller can ignore its echo, and its next save starts from this revision.
			if o := envs[len(envs)-1].OriginWindowID; o != "win-a" || last.OriginWindowID != "win-a" {
				t.Errorf("origin = %q, payload origin %q; want win-a", o, last.OriginWindowID)
			}
			if doc.Revision != last.Revision {
				t.Errorf("returned revision %d, event revision %d", doc.Revision, last.Revision)
			}

			// A resolved proposal cannot be resolved again; the file stays as it is.
			before := f.readFile(t, f.nodeID)
			docWantCode(t, func() error {
				_, err := f.b.ResolveAnnotationProposal(f.nodeID, proposalID, accept, "win-a")
				return err
			}(), ErrValidationFailed)
			if after := f.readFile(t, f.nodeID); !bytes.Equal(before, after) {
				t.Fatal("node file changed on a rejected resolution")
			}
		})
	}

	t.Run("unknown proposal", func(t *testing.T) {
		t.Parallel()
		f := newDocFixture(t, true)
		docWantCode(t, func() error {
			_, err := f.b.ResolveAnnotationProposal(f.nodeID, ids.New(), true, "")
			return err
		}(), ErrValidationFailed)
	})
}

// LW-212: WaitForDocumentWrites waits for node writes in progress, bounded.
func TestWaitForDocumentWrites(t *testing.T) {
	if !WaitForDocumentWrites(&DocumentBridge{}, time.Millisecond) {
		t.Fatal("no write in progress, but WaitForDocumentWrites timed out")
	}

	b := &DocumentBridge{}
	end := mustBeginWrite(t, b)
	end2 := mustBeginWrite(t, b)
	if WaitForDocumentWrites(b, 20*time.Millisecond) {
		t.Fatal("WaitForDocumentWrites returned true with writes in progress")
	}
	go func() {
		time.Sleep(20 * time.Millisecond)
		end()
		end2()
	}()
	if !WaitForDocumentWrites(b, time.Second) {
		t.Fatal("WaitForDocumentWrites timed out after the writes ended")
	}

	// Writes that start and end before shutdown leave the bridge idle again.
	c := &DocumentBridge{}
	mustBeginWrite(t, c)()
	end3 := mustBeginWrite(t, c) // a new write after idle gets a fresh idle channel
	done := make(chan bool)
	go func() { done <- WaitForDocumentWrites(c, time.Second) }()
	time.Sleep(10 * time.Millisecond)
	end3()
	if !<-done {
		t.Fatal("idle again, but WaitForDocumentWrites timed out")
	}
}

// LW-214: once shutdown starts waiting, new node writes are refused, so none can start
// between the wait and the close; a write already in progress still finishes.
func TestWaitForDocumentWrites_RefusesNewWrites(t *testing.T) {
	b := &DocumentBridge{}
	end := mustBeginWrite(t, b)
	done := make(chan bool)
	go func() { done <- WaitForDocumentWrites(b, time.Second) }()
	for !closingSet(b) {
		time.Sleep(time.Millisecond)
	}
	if _, err := b.beginWrite(); err == nil {
		t.Fatal("a write started after shutdown began waiting")
	} else {
		wantCode(t, err, ErrProjectNotOpen)
	}
	end()
	if !<-done {
		t.Fatal("the write in progress was not waited for")
	}

	// Through the bound methods: refused before any project access.
	f := newDocFixture(t, true)
	doc, err := f.load(f.nodeID)
	if err != nil {
		t.Fatalf("LoadNodeDocument: %v", err)
	}
	WaitForDocumentWrites(f.b, time.Millisecond)
	err = f.save(*doc, "")
	if be := wantCode(t, err, ErrProjectNotOpen); be != nil && !strings.Contains(be.Message, "closing") {
		t.Errorf("message = %q, want it to say the app is closing", be.Message)
	}
	if _, err := f.b.ResolveAnnotationProposal(f.nodeID, "x", true, ""); err == nil {
		t.Fatal("ResolveAnnotationProposal accepted after shutdown began")
	} else {
		wantCode(t, err, ErrProjectNotOpen)
	}
}

func mustBeginWrite(t *testing.T, b *DocumentBridge) func() {
	t.Helper()
	end, err := b.beginWrite()
	if err != nil {
		t.Fatalf("beginWrite: %v", err)
	}
	return end
}

func closingSet(b *DocumentBridge) bool {
	b.writesMu.Lock()
	defer b.writesMu.Unlock()
	return b.closing
}

// LW-193 item 6: the editor can overwrite a corrupt node file: SaveNodeDocument replaces the file
// without decoding it, and the event carries the revision of that write.
func TestSaveNodeDocument_OverwritesCorruptFile(t *testing.T) {
	t.Parallel()
	f := newDocFixture(t, true)
	if err := os.WriteFile(f.nodeFile(f.nodeID), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := f.load(f.nodeID); err == nil {
		t.Fatal("setup: a corrupt file loaded")
	}
	if err := f.save(docParagraph(f.nodeID, "recovered"), "win-main"); err != nil {
		t.Fatalf("SaveNodeDocument over a corrupt file: %v", err)
	}
	got, err := f.load(f.nodeID)
	if err != nil {
		t.Fatalf("LoadNodeDocument after the save: %v", err)
	}
	if !strings.Contains(string(f.readFile(t, f.nodeID)), "recovered") || got.NodeID != f.nodeID {
		t.Fatalf("file not replaced: %s", f.readFile(t, f.nodeID))
	}
	envs := f.rec.got()
	if len(envs) != 1 || envs[0].Payload.(wsvc.DocumentUpdatedPayload).Revision != f.ws.Docs().Revision(f.nodeID) {
		t.Fatalf("events %+v, want one with the current revision", envs)
	}
}

// save overwrites a node document without a revision check.
func (f *docFixture) save(doc ast.NodeDocument, origin string) error {
	_, err := f.b.SaveNodeDocument(doc, OverwriteRevision, origin)
	return err
}

// load returns a node document without its revision.
func (f *docFixture) load(nodeID string) (*ast.NodeDocument, error) {
	l, err := f.b.LoadNodeDocument(nodeID)
	if err != nil {
		return nil, err
	}
	return &l.Document, nil
}

// LW-195: two windows edit the same node. The second to save from a stale revision is refused
// and nothing is written; OverwriteRevision skips that check.
func TestSaveNodeDocument_RevisionConflict(t *testing.T) {
	t.Parallel()
	f := newDocFixture(t, true)
	a, err := f.b.LoadNodeDocument(f.nodeID)
	if err != nil {
		t.Fatal(err)
	}
	b, err := f.b.LoadNodeDocument(f.nodeID)
	if err != nil {
		t.Fatal(err)
	}
	if a.Revision != b.Revision {
		t.Fatalf("revisions %d and %d of one document", a.Revision, b.Revision)
	}
	base := int64(a.Revision)

	r1, err := f.b.SaveNodeDocument(docParagraph(f.nodeID, "window a"), base, "a")
	if err != nil || r1 != a.Revision+1 {
		t.Fatalf("first save = %d, %v; want revision %d", r1, err, a.Revision+1)
	}
	// Window a goes on from the revision its save returned.
	r2, err := f.b.SaveNodeDocument(docParagraph(f.nodeID, "window a again"), int64(r1), "a")
	if err != nil || r2 != r1+1 {
		t.Fatalf("second save = %d, %v; want revision %d", r2, err, r1+1)
	}

	before, events := f.readFile(t, f.nodeID), len(f.rec.got())
	_, err = f.b.SaveNodeDocument(docParagraph(f.nodeID, "window b"), base, "b")
	be := wantCode(t, err, ErrRevisionConflict)
	if got, _ := json.Marshal(be.Details); string(got) != fmt.Sprintf(`{"currentRevision":%d}`, r2) {
		t.Errorf("details = %s, want currentRevision %d", got, r2)
	}
	if after := f.readFile(t, f.nodeID); !bytes.Equal(before, after) {
		t.Errorf("a refused save changed the file: %s", after)
	}
	if n := len(f.rec.got()); n != events {
		t.Errorf("a refused save published %d events", n-events)
	}

	r3, err := f.b.SaveNodeDocument(docParagraph(f.nodeID, "window b wins"), OverwriteRevision, "b")
	if err != nil || r3 != r2+1 {
		t.Fatalf("overwrite = %d, %v; want revision %d", r3, err, r2+1)
	}
	got, err := f.b.LoadNodeDocument(f.nodeID)
	if err != nil || got.Revision != r3 || got.Document.Doc.Content[0].Content[0].Text != "window b wins" {
		t.Fatalf("stored = %+v, %v; want window b's text at revision %d", got, err, r3)
	}

	_, err = f.b.SaveNodeDocument(docParagraph(f.nodeID, "x"), -2, "b")
	wantCode(t, err, ErrValidationFailed)
	// An unknown node stays a validation failure, whatever the base revision.
	_, err = f.b.SaveNodeDocument(docParagraph(ids.New(), "x"), 7, "b")
	wantCode(t, err, ErrValidationFailed)
}

// LW-195: of many saves from one base revision exactly one wins (run with -race).
func TestSaveNodeDocument_OneConcurrentSaveWins(t *testing.T) {
	t.Parallel()
	f := newDocFixture(t, true)
	base := int64(f.ws.Docs().Revision(f.nodeID))
	const n = 20
	errs := make(chan error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			_, err := f.b.SaveNodeDocument(docParagraph(f.nodeID, fmt.Sprint(i)), base, "w")
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	won := 0
	for err := range errs {
		if err == nil {
			won++
			continue
		}
		wantCode(t, err, ErrRevisionConflict)
	}
	if won != 1 || len(f.rec.got()) != 1 {
		t.Errorf("%d saves won with %d events, want 1 and 1", won, len(f.rec.got()))
	}
}

// TestSaveNodeDocument_RevisionFromBeforeReopen: a window that stayed open while another one closed
// and reopened the project holds revisions of the old session. They must never pass the check, even
// once the node was written as many times as before (LW-256).
func TestSaveNodeDocument_RevisionFromBeforeReopen(t *testing.T) {
	t.Parallel()
	f := newDocFixture(t, true)
	base, err := f.b.LoadNodeDocument(f.nodeID)
	if err != nil {
		t.Fatal(err)
	}
	stale, err := f.b.SaveNodeDocument(docParagraph(f.nodeID, "old session"), int64(base.Revision), "w2")
	if err != nil {
		t.Fatal(err)
	}

	for _, reopen := range []func() error{
		func() error { return errors.Join(f.ws.Close(), openAgain(f)) },
		func() error { return openAgain(f) }, // without closing it first
	} {
		if err := reopen(); err != nil {
			t.Fatal(err)
		}
		loaded, err := f.b.LoadNodeDocument(f.nodeID)
		if err != nil {
			t.Fatal(err)
		}
		if loaded.Revision <= stale {
			t.Fatalf("revision after reopening = %d, want more than %d", loaded.Revision, stale)
		}
		rev, err := f.b.SaveNodeDocument(docParagraph(f.nodeID, "newer text"), int64(loaded.Revision), "w1")
		if err != nil {
			t.Fatal(err)
		}
		before := f.readFile(t, f.nodeID)
		_, err = f.b.SaveNodeDocument(docParagraph(f.nodeID, "stale text"), int64(stale), "w2")
		docWantCode(t, err, ErrRevisionConflict)
		if !bytes.Equal(before, f.readFile(t, f.nodeID)) {
			t.Fatal("a refused save changed the file")
		}
		stale = rev
	}
}

func openAgain(f *docFixture) error {
	_, err := f.ws.Open(f.dir)
	return err
}
