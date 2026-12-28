package workspace_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	"github.com/benyallan/luz-writer/internal/events"
	"github.com/benyallan/luz-writer/internal/platform/ids"
	"github.com/benyallan/luz-writer/internal/workspace"
)

const pluginID = "com.example.style"

// proposalDocJSON has one anchor "a1" before "the qu" + bold "ick" + " fox", so the anchored
// text crosses a mark boundary, and a second anchor "a2" at the end of another paragraph.
const proposalDocJSON = `{
  "schemaVersion": "1.0.0",
  "nodeId": "%s",
  "doc": {"type": "doc", "content": [
    {"type": "paragraph", "content": [
      {"type": "text", "text": "Lead "},
      {"type": "annotationAnchor", "attrs": {"id": "a1"}},
      {"type": "text", "text": "the qu"},
      {"type": "text", "marks": [{"type": "bold"}], "text": "ick"},
      {"type": "text", "text": " fox"}
    ]},
    {"type": "paragraph", "content": [
      {"type": "text", "text": "Second"},
      {"type": "annotationAnchor", "attrs": {"id": "a2"}},
      {"type": "text", "marks": [{"type": "italic"}], "text": "word"}
    ]}
  ]},
  "annotations": [],
  "pluginData": {}
}`

type proposalFixture struct {
	svc    *workspace.ProposalService
	store  *workspace.DocStore
	hub    *events.Hub
	root   string
	nodeID string

	mu  sync.Mutex
	got []events.Envelope
}

func newProposalFixture(t *testing.T) *proposalFixture {
	t.Helper()
	f := &proposalFixture{root: t.TempDir(), nodeID: ids.New(), hub: events.NewHub()}
	fsys, err := os.OpenRoot(f.root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fsys.Close() })
	f.store = workspace.NewDocStore(fsys, workspace.NewNodeLockRegistry(), nil)
	f.svc = workspace.NewProposalService(f.store, f.hub)

	var doc ast.NodeDocument
	if err := json.Unmarshal([]byte(fmt.Sprintf(proposalDocJSON, f.nodeID)), &doc); err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	if _, err := f.store.Save(doc); err != nil {
		t.Fatalf("save fixture: %v", err)
	}
	for _, topic := range []string{events.TopicPluginProposalAdded, events.TopicDocumentUpdated} {
		f.hub.Subscribe(topic, func(env events.Envelope) {
			f.mu.Lock()
			f.got = append(f.got, env)
			f.mu.Unlock()
		})
	}
	return f
}

func (f *proposalFixture) envelopes() []events.Envelope {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]events.Envelope(nil), f.got...)
}

func (f *proposalFixture) load(t *testing.T) ast.NodeDocument {
	t.Helper()
	doc, err := f.store.Load(f.nodeID)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	return doc
}

func (f *proposalFixture) fileBytes(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(f.root, "nodes", f.nodeID+".ast.json"))
	if err != nil {
		t.Fatalf("read node file: %v", err)
	}
	return b
}

func newProposal(id, anchor, original, proposed string) workspace.AnnotationProposal {
	return workspace.AnnotationProposal{
		ID:           id,
		Layer:        "plugin:" + pluginID,
		AnchorID:     anchor,
		AuthorType:   ast.AuthorTypePlugin,
		AuthorID:     pluginID,
		Kind:         ast.KindSuggestion,
		OriginalText: original,
		ProposedText: proposed,
		Rationale:    "tighter wording",
	}
}

func mustAdd(t *testing.T, f *proposalFixture, p workspace.AnnotationProposal) {
	t.Helper()
	if err := f.svc.Add(f.nodeID, p); err != nil {
		t.Fatalf("Add(%s): %v", p.ID, err)
	}
}

func TestProposalService_AddStoresPendingAnnotationAndPublishes(t *testing.T) {
	t.Parallel()
	f := newProposalFixture(t)
	before := f.load(t).Doc

	p := newProposal("p1", "a1", "the quick", "a swift")
	p.PluginData = map[string]map[string]any{pluginID: {"score": float64(3)}}
	mustAdd(t, f, p)

	doc := f.load(t)
	if !reflect.DeepEqual(doc.Doc, before) {
		t.Fatalf("Add changed doc.content")
	}
	if len(doc.Annotations) != 1 {
		t.Fatalf("annotations = %d, want 1", len(doc.Annotations))
	}
	got := doc.Annotations[0]
	if got.Status != ast.StatusPending || got.Resolved || got.Layer != "plugin:"+pluginID ||
		got.OriginalText != "the quick" || got.ProposedText != "a swift" || got.Rationale != "tighter wording" {
		t.Fatalf("stored proposal = %+v", got)
	}
	if fmt.Sprint(got.PluginData[pluginID]["score"]) != "3" {
		t.Fatalf("pluginData not round-tripped: %v", got.PluginData)
	}

	envs := f.envelopes()
	if len(envs) != 2 || envs[0].Topic != events.TopicDocumentUpdated || envs[1].Topic != events.TopicPluginProposalAdded ||
		envs[0].OriginWindowID != "" || envs[1].OriginWindowID != "" {
		t.Fatalf("events = %+v", envs)
	}
	// Windows showing the node learn its new revision (LW-256).
	if want := (workspace.DocumentUpdatedPayload{NodeID: f.nodeID, Revision: f.store.Revision(f.nodeID)}); envs[0].Payload != want {
		t.Fatalf("document:updated payload = %#v, want %#v", envs[0].Payload, want)
	}
	payload, ok := envs[1].Payload.(workspace.ProposalAddedPayload)
	if !ok || payload.NodeID != f.nodeID || payload.Proposal.ID != "p1" || payload.Proposal.Status != ast.StatusPending {
		t.Fatalf("payload = %#v", envs[1].Payload)
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"nodeId"`, `"proposal"`, `"kind":"suggestion"`, `"status":"pending"`} {
		if !strings.Contains(string(raw), key) {
			t.Errorf("payload JSON %s lacks %s", raw, key)
		}
	}
}

func TestProposalService_AddRejects(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		mutate func(*workspace.AnnotationProposal)
		want   error
	}{
		{"empty id", func(p *workspace.AnnotationProposal) { p.ID = "" }, workspace.ErrInvalidProposal},
		{"comment kind", func(p *workspace.AnnotationProposal) { p.Kind = ast.KindComment }, workspace.ErrInvalidProposal},
		{"user author", func(p *workspace.AnnotationProposal) { p.AuthorType = ast.AuthorTypeUser }, workspace.ErrInvalidProposal},
		{"empty author id", func(p *workspace.AnnotationProposal) { p.AuthorID = "" }, workspace.ErrInvalidProposal},
		{"foreign layer", func(p *workspace.AnnotationProposal) { p.Layer = "plugin:other" }, workspace.ErrInvalidProposal},
		{"empty original", func(p *workspace.AnnotationProposal) { p.OriginalText = "" }, workspace.ErrInvalidProposal},
		{"non-pending status", func(p *workspace.AnnotationProposal) { p.Status = ast.StatusAccepted }, workspace.ErrInvalidProposal},
		{"unknown anchor", func(p *workspace.AnnotationProposal) { p.AnchorID = "nope" }, ast.ErrAnchorNotFound},
		{"original mismatch", func(p *workspace.AnnotationProposal) { p.OriginalText = "the slow" }, ast.ErrStaleAnchorText},
		{"original longer than run", func(p *workspace.AnnotationProposal) { p.OriginalText = "the quick fox!" }, ast.ErrStaleAnchorText},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newProposalFixture(t)
			before := f.fileBytes(t)
			p := newProposal("p1", "a1", "the quick", "a swift")
			tc.mutate(&p)

			err := f.svc.Add(f.nodeID, p)
			if !errors.Is(err, tc.want) || !errors.Is(err, ast.ErrValidationFailed) {
				t.Fatalf("err = %v, want %v wrapping ErrValidationFailed", err, tc.want)
			}
			if string(f.fileBytes(t)) != string(before) {
				t.Fatalf("rejected Add changed the node file")
			}
			if n := len(f.envelopes()); n != 0 {
				t.Fatalf("rejected Add published %d events", n)
			}
		})
	}
}

func TestProposalService_AddRejectsDuplicateID(t *testing.T) {
	t.Parallel()
	f := newProposalFixture(t)
	mustAdd(t, f, newProposal("p1", "a1", "the", "a"))
	err := f.svc.Add(f.nodeID, newProposal("p1", "a2", "word", "term"))
	if !errors.Is(err, workspace.ErrProposalExists) || !errors.Is(err, ast.ErrValidationFailed) {
		t.Fatalf("err = %v, want ErrProposalExists", err)
	}
}

func TestProposalService_AddUnknownNode(t *testing.T) {
	t.Parallel()
	f := newProposalFixture(t)
	err := f.svc.Add(ids.New(), newProposal("p1", "a1", "the", "a"))
	if !errors.Is(err, workspace.ErrNodeFileMissing) {
		t.Fatalf("err = %v, want ErrNodeFileMissing", err)
	}
}

func TestProposalService_AcceptReplacesAnchoredTextAndPublishes(t *testing.T) {
	t.Parallel()
	f := newProposalFixture(t)
	mustAdd(t, f, newProposal("p1", "a1", "the quick", "a swift"))

	doc, _, err := f.svc.Resolve(f.nodeID, "p1", true, "win-1")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}

	// The span crossed "the qu" (no marks) and bold "ick"; the new text takes the marks of its
	// first rune (none) and merges with the plain " fox" that follows.
	wantPara := []ast.Node{
		{Type: ast.NodeText, Text: "Lead "},
		{Type: ast.NodeAnnotationAnchor, Attrs: map[string]any{"id": "a1"}},
		{Type: ast.NodeText, Text: "a swift fox"},
	}
	stored := f.load(t)
	for name, d := range map[string]ast.NodeDocument{"returned": *doc, "stored": stored} {
		if !reflect.DeepEqual(d.Doc.Content[0].Content, wantPara) {
			t.Fatalf("%s paragraph = %+v, want %+v", name, d.Doc.Content[0].Content, wantPara)
		}
		a := d.Annotations[0]
		if a.Status != ast.StatusAccepted || !a.Resolved {
			t.Fatalf("%s proposal = %+v, want accepted+resolved", name, a)
		}
	}

	envs := f.envelopes()
	last := envs[len(envs)-1]
	if last.Topic != events.TopicDocumentUpdated || last.OriginWindowID != "win-1" {
		t.Fatalf("last event = %+v", last)
	}
	want := workspace.DocumentUpdatedPayload{NodeID: f.nodeID, OriginWindowID: "win-1", Revision: f.store.Revision(f.nodeID)}
	if last.Payload != want {
		t.Fatalf("payload = %#v, want %#v", last.Payload, want)
	}
}

func TestProposalService_AcceptKeepsMarksOfFirstRune(t *testing.T) {
	t.Parallel()
	f := newProposalFixture(t)
	mustAdd(t, f, newProposal("p2", "a2", "word", "term"))

	doc, _, err := f.svc.Resolve(f.nodeID, "p2", true, "")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	got := doc.Doc.Content[1].Content[2]
	want := ast.Node{Type: ast.NodeText, Text: "term", Marks: []ast.Mark{{Type: "italic"}}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("replaced node = %+v, want %+v", got, want)
	}
}

func TestProposalService_RejectLeavesContentAndSetsStatus(t *testing.T) {
	t.Parallel()
	f := newProposalFixture(t)
	mustAdd(t, f, newProposal("p1", "a1", "the quick", "a swift"))
	before := f.load(t).Doc

	doc, _, err := f.svc.Resolve(f.nodeID, "p1", false, "win-2")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	stored := f.load(t)
	if !reflect.DeepEqual(stored.Doc, before) || !reflect.DeepEqual(doc.Doc, before) {
		t.Fatalf("reject changed doc.content")
	}
	if a := stored.Annotations[0]; a.Status != ast.StatusRejected || !a.Resolved {
		t.Fatalf("proposal = %+v, want rejected+resolved", a)
	}
	envs := f.envelopes()
	if last := envs[len(envs)-1]; last.Topic != events.TopicDocumentUpdated || last.OriginWindowID != "win-2" {
		t.Fatalf("last event = %+v", last)
	}
}

func TestProposalService_StaleProposalFailsAndLeavesFileUntouched(t *testing.T) {
	t.Parallel()
	f := newProposalFixture(t)
	mustAdd(t, f, newProposal("p1", "a1", "the quick", "a swift"))

	// The author edits the anchored text after the plugin proposed a change.
	doc := f.load(t)
	doc.Doc.Content[0].Content[2].Text = "the sl"
	if _, err := f.store.Save(doc); err != nil {
		t.Fatal(err)
	}
	before := f.fileBytes(t)
	nEvents := len(f.envelopes())

	_, _, err := f.svc.Resolve(f.nodeID, "p1", true, "win-1")
	if !errors.Is(err, ast.ErrStaleAnchorText) || !errors.Is(err, ast.ErrValidationFailed) {
		t.Fatalf("err = %v, want ErrStaleAnchorText wrapping ErrValidationFailed", err)
	}
	if string(f.fileBytes(t)) != string(before) {
		t.Fatalf("stale accept changed the node file")
	}
	if len(f.envelopes()) != nEvents {
		t.Fatalf("stale accept published an event")
	}
	if a := f.load(t).Annotations[0]; a.Status != ast.StatusPending {
		t.Fatalf("status = %q, want pending", a.Status)
	}
	// The user can still reject it.
	if _, _, err := f.svc.Resolve(f.nodeID, "p1", false, ""); err != nil {
		t.Fatalf("reject stale proposal: %v", err)
	}
}

func TestProposalService_ResolveUnknownOrResolved(t *testing.T) {
	t.Parallel()
	f := newProposalFixture(t)
	mustAdd(t, f, newProposal("p1", "a1", "the", "a"))

	// A comment annotation is not a proposal.
	doc := f.load(t)
	doc.Annotations = append(doc.Annotations, ast.Annotation{
		ID: "c1", Layer: "user", AnchorID: "a2", AuthorType: ast.AuthorTypeUser, AuthorID: "me", Kind: ast.KindComment, Body: "hi",
	})
	if _, err := f.store.Save(doc); err != nil {
		t.Fatal(err)
	}

	for _, id := range []string{"missing", "c1"} {
		if _, _, err := f.svc.Resolve(f.nodeID, id, true, ""); !errors.Is(err, workspace.ErrProposalNotFound) ||
			!errors.Is(err, ast.ErrValidationFailed) {
			t.Fatalf("Resolve(%s) err = %v, want ErrProposalNotFound", id, err)
		}
	}
	if _, _, err := f.svc.Resolve(ids.New(), "p1", true, ""); !errors.Is(err, workspace.ErrNodeFileMissing) {
		t.Fatalf("unknown node err = %v", err)
	}

	if _, _, err := f.svc.Resolve(f.nodeID, "p1", false, ""); err != nil {
		t.Fatal(err)
	}
	for _, accept := range []bool{true, false} {
		_, _, err := f.svc.Resolve(f.nodeID, "p1", accept, "")
		if !errors.Is(err, workspace.ErrProposalResolved) || !errors.Is(err, ast.ErrValidationFailed) {
			t.Fatalf("second Resolve(accept=%v) err = %v, want ErrProposalResolved", accept, err)
		}
	}
}

// TestProposalService_ProposalsStayOutOfContent checks that a proposal lives only in
// annotations[]: doc.content, which is the only input of the TeX/EPUB emitters, holds none of its
// text, so proposals are never emitted.
func TestProposalService_ProposalsStayOutOfContent(t *testing.T) {
	t.Parallel()
	f := newProposalFixture(t)
	p := newProposal("p1", "a1", "the quick", "PROPOSED-MARKER")
	p.Rationale = "RATIONALE-MARKER"
	mustAdd(t, f, p)

	content, err := json.Marshal(f.load(t).Doc)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"PROPOSED-MARKER", "RATIONALE-MARKER", "suggestion", "p1"} {
		if strings.Contains(string(content), s) {
			t.Fatalf("doc.content contains %q: %s", s, content)
		}
	}
	var file map[string]json.RawMessage
	if err := json.Unmarshal(f.fileBytes(t), &file); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(file["annotations"]), "PROPOSED-MARKER") {
		t.Fatalf("proposal not stored in annotations: %s", file["annotations"])
	}
}

func TestProposalService_ConcurrentResolveSameNode(t *testing.T) {
	t.Parallel()
	f := newProposalFixture(t)
	// p1 and p2 cover disjoint anchors, p3 races p1 on the same id.
	mustAdd(t, f, newProposal("p1", "a1", "the quick", "a swift"))
	mustAdd(t, f, newProposal("p2", "a2", "word", "term"))

	const n = 20
	var wg sync.WaitGroup
	errs := make(chan error, 2*n)
	for i := range n {
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, _, err := f.svc.Resolve(f.nodeID, "p1", i%2 == 0, fmt.Sprintf("w%d", i))
			errs <- err
		}()
		go func() {
			defer wg.Done()
			_, _, err := f.svc.Resolve(f.nodeID, "p2", true, "")
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)

	ok := 0
	for err := range errs {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, workspace.ErrProposalResolved):
		default:
			t.Fatalf("unexpected error: %v", err)
		}
	}
	if ok != 2 {
		t.Fatalf("successful resolves = %d, want exactly 2 (one per proposal)", ok)
	}

	doc := f.load(t)
	if got := doc.Doc.Content[1].Content[2].Text; got != "term" {
		t.Fatalf("p2 not applied: %q", got)
	}
	p1 := doc.Annotations[0]
	switch p1.Status {
	case ast.StatusAccepted:
		if got := doc.Doc.Content[0].Content[2].Text; got != "a swift fox" {
			t.Fatalf("accepted p1 but text = %q", got)
		}
	case ast.StatusRejected:
		if got := doc.Doc.Content[0].Content[2].Text; got != "the qu" {
			t.Fatalf("rejected p1 but text = %q", got)
		}
	default:
		t.Fatalf("p1 status = %q", p1.Status)
	}
	if rev := f.store.Revision(f.nodeID); rev != 1+2+2 { // fixture + 2 adds + 2 resolves
		t.Fatalf("revision = %d, want 5", rev)
	}
}

func TestProposalService_ConcurrentAddSameNode(t *testing.T) {
	t.Parallel()
	f := newProposalFixture(t)
	const n = 20
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := f.svc.Add(f.nodeID, newProposal(fmt.Sprintf("p%d", i), "a1", "the", "a")); err != nil {
				t.Errorf("Add p%d: %v", i, err)
			}
		}()
	}
	wg.Wait()
	if got := len(f.load(t).Annotations); got != n {
		t.Fatalf("annotations = %d, want %d (no lost update)", got, n)
	}
}

// TestProposalService_AddDoesNotLoseConcurrentDocumentUpdates races proposal Adds with other
// read-modify-write writers of the same node (DocStore.Update, as DocumentBridge will use). Before
// LW-141 the service's Load→Save could overwrite such a write, or be overwritten by it.
func TestProposalService_AddDoesNotLoseConcurrentDocumentUpdates(t *testing.T) {
	t.Parallel()
	f := newProposalFixture(t)
	before := len(f.load(t).Doc.Content)

	const n = 20
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(2)
		go func() {
			defer wg.Done()
			if err := f.svc.Add(f.nodeID, newProposal(fmt.Sprintf("p%d", i), "a1", "the", "a")); err != nil {
				t.Errorf("Add p%d: %v", i, err)
			}
		}()
		go func() {
			defer wg.Done()
			_, err := f.store.Update(f.nodeID, func(d *ast.NodeDocument) error {
				d.Doc.Content = append(d.Doc.Content, ast.Node{
					Type:    ast.NodeParagraph,
					Content: []ast.Node{{Type: ast.NodeText, Text: fmt.Sprintf("edit %d", i)}},
				})
				return nil
			})
			if err != nil {
				t.Errorf("Update %d: %v", i, err)
			}
		}()
	}
	wg.Wait()

	doc := f.load(t)
	if got := len(doc.Annotations); got != n {
		t.Fatalf("annotations = %d, want %d (lost proposal)", got, n)
	}
	if got := len(doc.Doc.Content); got != before+n {
		t.Fatalf("blocks = %d, want %d (lost document update)", got, before+n)
	}
	if rev := f.store.Revision(f.nodeID); rev != 1+2*n {
		t.Fatalf("revision = %d, want %d", rev, 1+2*n)
	}
}
