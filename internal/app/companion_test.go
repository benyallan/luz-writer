package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/coder/websocket"

	"github.com/benyallan/luz-writer/internal/bridge"
	"github.com/benyallan/luz-writer/internal/compiler/ast"
	domain "github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/events"
	"github.com/benyallan/luz-writer/internal/exporter"
	"github.com/benyallan/luz-writer/internal/platform/ids"
	"github.com/benyallan/luz-writer/internal/workspace"
)

func newCompanionApp(t *testing.T, emit EmitFunc) (*App, *domain.ProjectManifest) {
	t.Helper()
	cache, err := exporter.NewLuaCache(filepath.Join(t.TempDir(), "texmf-var"))
	if err != nil {
		t.Fatal(err)
	}
	a, err := New(Options{Emit: emit, Runner: noRunner{}, LuaCache: cache, Assets: fstest.MapFS{"index.html": {Data: []byte("page")}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.OnShutdown(context.Background()) })
	a.OnStartup(context.Background())
	m, err := a.Project.CreateProject(filepath.Join(t.TempDir(), "book"), "Book", "")
	if err != nil {
		t.Fatal(err)
	}
	return a, m
}

func editorTab(nodeID string) domain.WorkspaceTab {
	return domain.WorkspaceTab{ID: "tab-1", Kind: "node-editor", TargetID: nodeID, Title: "One"}
}

// page is the WebSocket of a companion window's page.
type page struct {
	t  *testing.T
	id string
	ws *websocket.Conn
}

func openPage(t *testing.T, a *App, nodeID string) *page {
	t.Helper()
	info, err := a.Windows.OpenCompanionWindow(editorTab(nodeID))
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(info.URL)
	if err != nil {
		t.Fatal(err)
	}
	u.Scheme, u.Path = "ws", "/ws"
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, u.String(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.CloseNow() })
	return &page{t, info.WindowID, ws}
}

func (p *page) send(method, args string) {
	p.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := p.ws.Write(ctx, websocket.MessageText, fmt.Appendf(nil, `{"type":"call","id":1,"method":%q,"args":%s}`, method, args)); err != nil {
		p.t.Fatal(err)
	}
}

type answer struct {
	Type   string
	Result json.RawMessage
	Error  struct {
		Code    bridge.ErrorCode
		Message string
		Details json.RawMessage
	}
}

// call runs a bridge method and returns its answer, skipping events and the token.
func (p *page) call(method, args string) answer {
	p.t.Helper()
	p.send(method, args)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for {
		_, b, err := p.ws.Read(ctx)
		if err != nil {
			p.t.Fatalf("%s: %v", method, err)
		}
		var m answer
		if err := json.Unmarshal(b, &m); err != nil {
			p.t.Fatal(err)
		}
		if m.Type != "event" && m.Type != "token" {
			return m
		}
	}
}

// answerCloseRequest waits until the page is asked to close, and answers.
func (p *page) answerCloseRequest(answer string) {
	p.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for {
		_, b, err := p.ws.Read(ctx)
		if err != nil {
			p.t.Fatal(err)
		}
		if string(b) == `{"type":"close-request"}` {
			break
		}
	}
	if err := p.ws.Write(ctx, websocket.MessageText, []byte(answer)); err != nil {
		p.t.Fatal(err)
	}
}

func textDocument(t *testing.T, doc ast.NodeDocument, text string) string {
	t.Helper()
	doc.Doc = ast.Node{Type: "doc", Content: []ast.Node{{Type: "paragraph", Content: []ast.Node{{Type: "text", Text: text}}}}}
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestCompanionMethods_EveryBoundMethodIsDecided: a new bridge method must be allowed or refused
// for companion windows on purpose, and the origin index must name a string parameter.
func TestCompanionMethods_EveryBoundMethodIsDecided(t *testing.T) {
	refused := []string{
		"ProjectBridge.CreateProject", "ProjectBridge.CreateProjectInteractive", "ProjectBridge.OpenProject",
		"ProjectBridge.OpenProjectInteractive", "ProjectBridge.CloseProject", "PluginAndWindowBridge.OpenCompanionWindow",
		"PluginAndWindowBridge.InstallLocalPlugin", "PluginAndWindowBridge.InstallLocalPluginInteractive", "PluginAndWindowBridge.InstallFromMarketplace",
		"PluginAndWindowBridge.SetPluginEnabled", "PluginAndWindowBridge.UninstallPlugin", "PluginAndWindowBridge.SearchMarketplace",
		"PluginAndWindowBridge.ActivatePluginLicense",
	}
	bound := map[string]bool{}
	for _, s := range newApp(t, nil).Bind() {
		typ := reflect.TypeOf(s)
		for i := range typ.NumMethod() {
			m := typ.Method(i)
			name := typ.Elem().Name() + "." + m.Name
			bound[name] = true
			origin, allowed := companionMethods[name]
			if allowed == slices.Contains(refused, name) {
				t.Errorf("%s must be either in companionMethods or refused", name)
			}
			if allowed && origin != noOrigin && m.Type.In(origin+1).Kind() != reflect.String {
				t.Errorf("%s: parameter %d is not a window id", name, origin)
			}
		}
	}
	for name := range companionMethods {
		if !bound[name] {
			t.Errorf("companionMethods has %s, which is not bound", name)
		}
	}
}

func TestCompanion_CallsAndEvents(t *testing.T) {
	rec := &emitRec{}
	a, m := newCompanionApp(t, rec.emit)
	node := m.Tree[0].ID
	p, other := openPage(t, a, node), openPage(t, a, node)
	if tab, ok := a.companions.server.Tab(p.id); !ok || !strings.Contains(string(tab), node) {
		t.Errorf("tab of the window = %s, %v", tab, ok)
	}

	got := p.call("DocumentBridge.LoadNodeDocument", fmt.Sprintf("[%q]", node))
	var loaded bridge.LoadedNodeDocument
	if err := json.Unmarshal(got.Result, &loaded); err != nil {
		t.Fatalf("%v: %+v", err, got)
	}
	// The page claims to be the main window.
	got = p.call("DocumentBridge.SaveNodeDocument", fmt.Sprintf(`[%s,%d,"main"]`, textDocument(t, loaded.Document, "from the page"), loaded.Revision))
	if got.Type != "result" || string(got.Result) != fmt.Sprint(loaded.Revision+1) {
		t.Fatalf("save: %+v", got)
	}
	waitFor(t, func() bool {
		return slices.ContainsFunc(rec.got(), func(c emitCall) bool { return c.name == string(events.TopicDocumentUpdated) })
	})
	for _, c := range rec.got() {
		if env := c.data[0].(events.Envelope); c.name == string(events.TopicDocumentUpdated) && env.OriginWindowID != p.id {
			t.Errorf("origin of the save = %q, want the window %q", env.OriginWindowID, p.id)
		}
	}
	stored, err := a.Document.LoadNodeDocument(node)
	if err != nil || stored.Document.Doc.Content[0].Content[0].Text != "from the page" {
		t.Errorf("stored = %+v, %v", stored, err)
	}

	if got := p.call("ProjectBridge.RenameNode", fmt.Sprintf(`[%q,"New"]`, node)); got.Type != "result" || string(got.Result) != "null" {
		t.Errorf("a method with no result: %+v", got)
	}
	for _, tc := range []struct {
		method, args string
		code         bridge.ErrorCode
	}{
		{"ProjectBridge.CloseProject", "[]", bridge.ErrPermissionDenied},
		{"ProjectBridge.OpenProject", `["/etc"]`, bridge.ErrPermissionDenied},
		{"PluginAndWindowBridge.OpenCompanionWindow", "[{}]", bridge.ErrPermissionDenied},
		{"ProjectBridge.None", "[]", bridge.ErrPermissionDenied},
		{"None.None", "[]", bridge.ErrPermissionDenied},
		{"ProjectBridge.RenameNode", `["a"]`, bridge.ErrValidationFailed},
		{"ProjectBridge.RenameNode", `["a","b","c"]`, bridge.ErrValidationFailed},
		{"ProjectBridge.RenameNode", `["secret",2]`, bridge.ErrValidationFailed},
		{"DocumentBridge.LoadNodeDocument", `["../x"]`, bridge.ErrPathTraversal},
	} {
		if got := p.call(tc.method, tc.args); got.Type != "error" || got.Error.Code != tc.code || got.Error.Message == "" || strings.Contains(got.Error.Message, "secret") {
			t.Errorf("%s%s: %+v, want %s", tc.method, tc.args, got, tc.code)
		}
	}
	if _, err := a.Project.GetActiveProject(); err != nil {
		t.Errorf("the project is not open any more: %v", err)
	}

	// A window can close only itself, whatever it asks for.
	p.send("PluginAndWindowBridge.CloseCompanionWindow", fmt.Sprintf("[%q]", other.id))
	p.answerCloseRequest(`{"type":"close-ready"}`)
	waitFor(t, func() bool { _, ok := a.companions.server.Tab(p.id); return !ok })
	if got := other.call("ProjectBridge.GetActiveProject", "[]"); got.Type != "result" {
		t.Errorf("the other window: %+v", got)
	}
}

// TestCompanion_ResolvesAProposalAsItself: the window is the origin, whatever it claims to be.
func TestCompanion_ResolvesAProposalAsItself(t *testing.T) {
	rec := &emitRec{}
	a, m := newCompanionApp(t, rec.emit)
	node := m.Tree[0].ID
	loaded, err := a.Document.LoadNodeDocument(node)
	if err != nil {
		t.Fatal(err)
	}
	doc := loaded.Document
	doc.Doc = ast.Node{Type: "doc", Content: []ast.Node{{Type: "paragraph", Content: []ast.Node{
		{Type: ast.NodeAnnotationAnchor, Attrs: map[string]any{"id": "a1"}}, {Type: "text", Text: "the quick fox"},
	}}}}
	if _, err := a.Document.SaveNodeDocument(doc, int64(loaded.Revision), ""); err != nil {
		t.Fatal(err)
	}
	proposal := ids.New()
	if err := workspace.NewProposalService(a.ws.Docs(), a.hub).Add(node, workspace.AnnotationProposal{
		ID: proposal, Layer: "plugin:com.example.style", AnchorID: "a1", AuthorType: ast.AuthorTypePlugin,
		AuthorID: "com.example.style", Kind: ast.KindSuggestion, OriginalText: "the quick", ProposedText: "a swift",
	}); err != nil {
		t.Fatal(err)
	}

	p := openPage(t, a, node)
	got := p.call("DocumentBridge.ResolveAnnotationProposal", fmt.Sprintf(`[%q,%q,true,"main"]`, node, proposal))
	if got.Type != "result" || !strings.Contains(string(got.Result), "a swift") {
		t.Fatalf("%+v", got)
	}
	waitFor(t, func() bool {
		return slices.ContainsFunc(rec.got(), func(c emitCall) bool {
			return c.name == string(events.TopicDocumentUpdated) && c.data[0].(events.Envelope).OriginWindowID == p.id
		})
	})
}

// ProjectBridge has the name of a bound bridge, and a method whose error is not a *BridgeError.
type ProjectBridge struct{}

func (*ProjectBridge) GetActiveProject() (string, error) {
	return "", fmt.Errorf("wrapped: %w", workspace.ErrProjectNotOpen)
}

// TestCompanionCalls_MapsErrors: a window gets the code of an error that the bridge did not map.
func TestCompanionCalls_MapsErrors(t *testing.T) {
	newApp(t, nil) // registers the codes
	_, err := companionCalls([]any{&ProjectBridge{}}, nil)(context.Background(), "ProjectBridge.GetActiveProject", json.RawMessage("[]"), "w")
	wantBridgeCode(t, err, bridge.ErrProjectNotOpen)
}

// TestCompanion_ShutdownClosesTheWindows: quitting does not leave their pages open.
func TestCompanion_ShutdownClosesTheWindows(t *testing.T) {
	a, m := newCompanionApp(t, nil)
	p := openPage(t, a, m.Tree[0].ID)
	a.OnShutdown(context.Background())
	if _, ok := a.companions.server.Tab(p.id); ok {
		t.Error("the window is still open")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for {
		_, _, err := p.ws.Read(ctx)
		if err == nil {
			continue // an event from before
		}
		if got := websocket.CloseStatus(err); got != websocket.StatusGoingAway {
			t.Errorf("the page was closed with %v: %v", got, err)
		}
		return
	}
}

func TestOpenCompanionWindow(t *testing.T) {
	a, m := newCompanionApp(t, nil)
	info, err := a.Windows.OpenCompanionWindow(editorTab(m.Tree[0].ID))
	if err != nil || info.WindowID == "" || !strings.HasPrefix(info.URL, "http://127.0.0.1:") {
		t.Fatalf("%+v, %v", info, err)
	}
	status := func() int {
		resp, err := http.Get(info.URL)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	if got := status(); got != http.StatusOK {
		t.Errorf("page: %d", got)
	}
	if err := a.Windows.CloseCompanionWindow(info.WindowID); err != nil {
		t.Error(err)
	}
	if got := status(); got != http.StatusUnauthorized {
		t.Errorf("page of a closed window: %d, want 401", got)
	}
	if err := a.Windows.CloseCompanionWindow("unknown"); err != nil {
		t.Error(err)
	}

	_, err = a.Windows.OpenCompanionWindow(domain.WorkspaceTab{ID: "t", Kind: "terminal"})
	wantBridgeCode(t, err, bridge.ErrValidationFailed)
	_, err = a.Windows.OpenCompanionWindow(domain.WorkspaceTab{Kind: "node-editor"})
	wantBridgeCode(t, err, bridge.ErrValidationFailed)
	if err := a.Project.CloseProject(); err != nil {
		t.Fatal(err)
	}
	_, err = a.Windows.OpenCompanionWindow(editorTab("x"))
	wantBridgeCode(t, err, bridge.ErrProjectNotOpen)
}

func TestOpenCompanionWindow_NotAvailable(t *testing.T) {
	a := newApp(t, nil) // no Assets
	if _, err := a.Project.CreateProject(filepath.Join(t.TempDir(), "book"), "Book", ""); err != nil {
		t.Fatal(err)
	}
	_, err := a.Windows.OpenCompanionWindow(editorTab("x"))
	wantBridgeCode(t, err, bridge.ErrInternal)
	if err := a.Windows.CloseCompanionWindow("x"); err != nil {
		t.Error(err)
	}

	// The server must not start again while the app quits.
	b, _ := newCompanionApp(t, nil)
	if err := b.companions.shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, err = b.Windows.OpenCompanionWindow(editorTab("x"))
	wantBridgeCode(t, err, bridge.ErrInternal)
}

// TestCompanion_ShutdownWaitsForItsSave: a save that reached Go ends before the project is closed.
func TestCompanion_ShutdownWaitsForItsSave(t *testing.T) {
	a, m := newCompanionApp(t, nil)
	node := m.Tree[0].ID
	p := openPage(t, a, node)
	doc, err := a.Document.LoadNodeDocument(node)
	if err != nil {
		t.Fatal(err)
	}
	root, err := a.ws.Root()
	if err != nil {
		t.Fatal(err)
	}
	locked, unlock := make(chan struct{}), make(chan struct{})
	go func() {
		_, _ = a.ws.Docs().Update(node, func(*ast.NodeDocument) error {
			close(locked)
			<-unlock
			return nil
		})
	}()
	<-locked
	p.send("DocumentBridge.SaveNodeDocument", fmt.Sprintf(`[%s,-1,""]`, textDocument(t, doc.Document, "kept at shutdown")))
	time.Sleep(50 * time.Millisecond) // the save is now waiting for the node lock
	shut := make(chan struct{})
	go func() { a.OnShutdown(context.Background()); close(shut) }()
	select {
	case <-shut:
		t.Fatal("OnShutdown returned while a companion's save was in progress")
	case <-time.After(100 * time.Millisecond):
	}
	close(unlock)
	<-shut
	if _, err := a.Project.OpenProject(root); err != nil {
		t.Fatal(err)
	}
	got, err := a.ws.Docs().Load(node)
	if err != nil || got.Doc.Content[0].Content[0].Text != "kept at shutdown" {
		t.Errorf("stored = %+v, %v", got, err)
	}
	_ = a.Project.CloseProject()
}

// TestCompanion_Session: the main window and a companion window save the same file, each its own part.
func TestCompanion_Session(t *testing.T) {
	rec := &emitRec{}
	a, m := newCompanionApp(t, rec.emit)
	node, projectID := m.Tree[0].ID, m.ProjectID
	p := openPage(t, a, node)
	layout := func(id, title string) domain.LayoutNode {
		tab := domain.WorkspaceTab{ID: "tab-" + id, Kind: "node-editor", TargetID: node, Title: title}
		return domain.LayoutNode{Type: domain.LayoutTabGroup, ID: id, Tabs: []domain.WorkspaceTab{tab}, ActiveTabID: &tab.ID}
	}
	window := func(id, title string) domain.CompanionWindowState {
		return domain.CompanionWindowState{WindowID: id, Layout: layout("group-"+id, title), Geometry: domain.WindowGeometry{Width: 800, Height: 600}}
	}
	session := func(mainTitle string, windows ...domain.CompanionWindowState) domain.WorkspaceSessionState {
		return domain.WorkspaceSessionState{SchemaVersion: domain.SessionSchemaVersion, Layout: layout("main", mainTitle), CompanionWindows: windows}
	}
	pageSaves := func(st domain.WorkspaceSessionState) answer {
		t.Helper()
		b, err := json.Marshal([]any{projectID, st})
		if err != nil {
			t.Fatal(err)
		}
		return p.call("ProjectBridge.SaveWorkspaceSession", string(b))
	}
	check := func(mainTitle string, want ...string) {
		t.Helper()
		st, err := a.Project.LoadWorkspaceSession()
		if err != nil {
			t.Fatal(err)
		}
		got := []string{}
		for _, w := range st.CompanionWindows {
			got = append(got, w.WindowID+"="+w.Layout.Tabs[0].Title)
		}
		if st.Layout.Tabs[0].Title != mainTitle || !slices.Equal(got, want) {
			t.Errorf("session = %s %v, want %s %v", st.Layout.Tabs[0].Title, got, mainTitle, want)
		}
	}

	// Not in the session yet: nothing to save.
	if got := pageSaves(session("page", window(p.id, "new"))); got.Type != "result" {
		t.Fatalf("%+v", got)
	}
	if st, err := a.Project.LoadWorkspaceSession(); err != nil || len(st.CompanionWindows) != 0 {
		t.Errorf("a window that the session does not have was added: %+v, %v", st, err)
	}
	before := session("one", window(p.id, "old"), window("other", "old"))
	if err := a.Project.SaveWorkspaceSession(projectID, before); err != nil {
		t.Fatal(err)
	}
	if got := pageSaves(session("page", window("other", "page"), window(p.id, "new"))); got.Type != "result" {
		t.Fatalf("%+v", got)
	}
	check("one", p.id+"=new", "other=old")
	projectID = "another" // the page was loaded for a project that is not open now
	if got := pageSaves(session("page", window(p.id, "late"))); got.Error.Code != bridge.ErrProjectNotOpen {
		t.Errorf("another project: %+v", got)
	}
	projectID = m.ProjectID
	check("one", p.id+"=new", "other=old")
	bad := window(p.id, "bad")
	bad.Geometry.Width = 0
	if got := pageSaves(session("page", bad)); got.Error.Code != bridge.ErrValidationFailed {
		t.Errorf("invalid: %+v", got)
	}
	// The main window saves what it read before the page saved.
	before.Layout = layout("main", "two")
	if err := a.Project.SaveWorkspaceSession(projectID, before); err != nil {
		t.Fatal(err)
	}
	check("two", p.id+"=new", "other=old")

	// Closing: the page cannot save, then it can.
	result := make(chan error, 1)
	request := func(answer string) error {
		t.Helper()
		go func() { result <- a.Windows.CloseCompanionWindow(p.id) }()
		p.answerCloseRequest(answer)
		return <-result
	}
	wantBridgeCode(t, request(`{"type":"close-held","reason":"“One” is not saved."}`), bridge.ErrValidationFailed)
	if err := request(`{"type":"close-ready"}`); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		return slices.ContainsFunc(rec.got(), func(c emitCall) bool {
			return c.name == string(events.TopicCompanionClosed) && c.data[0].(events.Envelope).Payload == any(bridge.CompanionClosedPayload{WindowID: p.id})
		})
	})
	if err := a.Project.SaveWorkspaceSession(projectID, session("three")); err != nil {
		t.Fatal(err)
	}
	check("three")
	if err := a.Project.CloseProject(); err != nil {
		t.Fatal(err)
	}
	wantBridgeCode(t, a.Project.SaveWorkspaceSession(projectID, before), bridge.ErrProjectNotOpen)
}
