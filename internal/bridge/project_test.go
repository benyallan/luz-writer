package bridge

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	"github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/events"
	"github.com/benyallan/luz-writer/internal/platform/fsutil"
	wsvc "github.com/benyallan/luz-writer/internal/workspace"
)

type projFixture struct {
	b    *ProjectBridge
	ws   *wsvc.Service
	base string
	rec  *recorder
	pick *fakePicker
}

// newProjFixture returns a ProjectBridge over a real workspace service with no project open,
// and a recorder of the project:manifest-updated events.
func newProjFixture(t *testing.T) *projFixture {
	t.Helper()
	ws := wsvc.NewService(nil, nil)
	base := t.TempDir()
	t.Cleanup(func() { _ = ws.Close() }) // after TempDir, so it runs first: Windows keeps a folder in use
	hub := events.NewHub()
	rec := &recorder{}
	hub.Subscribe(events.TopicProjectManifestUpdated, func(e events.Envelope) {
		rec.mu.Lock()
		defer rec.mu.Unlock()
		rec.envs = append(rec.envs, e)
	})
	pick := &fakePicker{}
	return &projFixture{b: NewProjectBridge(ws, hub, pick), ws: ws, base: base, rec: rec, pick: pick}
}

// create makes a project in a new directory under the fixture base.
func (f *projFixture) create(t *testing.T, name string) (*workspace.ProjectManifest, string) {
	t.Helper()
	dir := filepath.Join(f.base, name)
	m, err := f.b.CreateProject(dir, "Book "+name, "")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	return m, dir
}

// lastManifest returns the payload of the last recorded event.
func (f *projFixture) lastManifest(t *testing.T) *workspace.ProjectManifest {
	t.Helper()
	envs := f.rec.got()
	if len(envs) == 0 {
		t.Fatal("no project:manifest-updated event published")
	}
	e := envs[len(envs)-1]
	if e.OriginWindowID != "" {
		t.Errorf("origin = %q, want \"\"", e.OriginWindowID)
	}
	m, ok := e.Payload.(*workspace.ProjectManifest)
	if !ok {
		t.Fatalf("payload = %T, want *workspace.ProjectManifest", e.Payload)
	}
	return m
}

func TestProjectBridge_BoundMethodsMatchContract(t *testing.T) {
	t.Parallel()
	typ := reflect.TypeFor[*ProjectBridge]()
	var got []string
	for m := range typ.Methods() {
		got = append(got, m.Name)
	}
	want := []string{
		"CloseProject", "CreateNode", "CreateProject", "CreateProjectInteractive", "DeleteNode",
		"GetActiveProject", "LoadWorkspaceSession", "MoveNode", "OpenProject",
		"OpenProjectInteractive", "RenameNode", "SaveCompositions", "SaveWorkspaceSession",
		"UpdateNodeMetadata",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("exported methods = %v, want exactly %v (06-ipc §ProjectBridge; no Startup: I-01)", got, want)
	}

	sigs := map[string]any{
		"CreateProject":            (*ProjectBridge).CreateProject,
		"OpenProject":              (*ProjectBridge).OpenProject,
		"CreateProjectInteractive": (*ProjectBridge).CreateProjectInteractive,
		"OpenProjectInteractive":   (*ProjectBridge).OpenProjectInteractive,
		"CloseProject":             (*ProjectBridge).CloseProject,
		"GetActiveProject":         (*ProjectBridge).GetActiveProject,
		"CreateNode":               (*ProjectBridge).CreateNode,
		"RenameNode":               (*ProjectBridge).RenameNode,
		"MoveNode":                 (*ProjectBridge).MoveNode,
		"UpdateNodeMetadata":       (*ProjectBridge).UpdateNodeMetadata,
		"DeleteNode":               (*ProjectBridge).DeleteNode,
		"SaveCompositions":         (*ProjectBridge).SaveCompositions,
		"LoadWorkspaceSession":     (*ProjectBridge).LoadWorkspaceSession,
		"SaveWorkspaceSession":     (*ProjectBridge).SaveWorkspaceSession,
	}
	type pb = *ProjectBridge
	type man = *workspace.ProjectManifest
	wantSigs := map[string]reflect.Type{
		"CreateProject":            reflect.TypeOf(func(pb, string, string, string) (man, error) { return nil, nil }),
		"OpenProject":              reflect.TypeOf(func(pb, string) (man, error) { return nil, nil }),
		"CreateProjectInteractive": reflect.TypeOf(func(pb, string, string) (man, error) { return nil, nil }),
		"OpenProjectInteractive":   reflect.TypeOf(func(pb) (man, error) { return nil, nil }),
		"CloseProject":             reflect.TypeOf(func(pb) error { return nil }),
		"GetActiveProject":         reflect.TypeOf(func(pb) (man, error) { return nil, nil }),
		"CreateNode":               reflect.TypeOf(func(pb, wsvc.CreateNodeRequest) (*workspace.NodeItem, error) { return nil, nil }),
		"RenameNode":               reflect.TypeOf(func(pb, string, string) error { return nil }),
		"MoveNode":                 reflect.TypeOf(func(pb, string, string, int) error { return nil }),
		"UpdateNodeMetadata":       reflect.TypeOf(func(pb, string, string, bool, workspace.PluginDataMap) error { return nil }),
		"DeleteNode":               reflect.TypeOf(func(pb, string) error { return nil }),
		"SaveCompositions":         reflect.TypeOf(func(pb, []workspace.BuildComposition) error { return nil }),
		"LoadWorkspaceSession":     reflect.TypeOf(func(pb) (*workspace.WorkspaceSessionState, error) { return nil, nil }),
		"SaveWorkspaceSession":     reflect.TypeOf(func(pb, string, workspace.WorkspaceSessionState) error { return nil }),
	}
	for name, fn := range sigs {
		if got := reflect.TypeOf(fn); got != wantSigs[name] {
			t.Errorf("%s signature = %v, want %v", name, got, wantSigs[name])
		}
	}
}

func TestProjectBridge_NoProjectOpen(t *testing.T) {
	t.Parallel()
	f := newProjFixture(t)
	calls := map[string]func() error{
		"GetActiveProject": func() error { _, err := f.b.GetActiveProject(); return err },
		"CreateNode": func() error {
			_, err := f.b.CreateNode(wsvc.CreateNodeRequest{Title: "x", HasContent: true})
			return err
		},
		"RenameNode":           func() error { return f.b.RenameNode("01J0000000000000000000000A", "x") },
		"MoveNode":             func() error { return f.b.MoveNode("01J0000000000000000000000A", "", 0) },
		"UpdateNodeMetadata":   func() error { return f.b.UpdateNodeMetadata("01J0000000000000000000000A", "", false, nil) },
		"DeleteNode":           func() error { return f.b.DeleteNode("01J0000000000000000000000A") },
		"SaveCompositions":     func() error { return f.b.SaveCompositions(nil) },
		"LoadWorkspaceSession": func() error { _, err := f.b.LoadWorkspaceSession(); return err },
		"SaveWorkspaceSession": func() error { return f.b.SaveWorkspaceSession("p", wsvc.DefaultSession()) },
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			wantCode(t, call(), ErrProjectNotOpen)
		})
	}
	if err := f.b.CloseProject(); err != nil {
		t.Fatalf("CloseProject with no project open = %v, want nil", err)
	}
	if n := len(f.rec.got()); n != 0 {
		t.Fatalf("%d events published, want 0", n)
	}
}

func TestProjectBridge_CreateProject_PublishesManifest(t *testing.T) {
	t.Parallel()
	f := newProjFixture(t)
	m, dir := f.create(t, "a")
	if m.Title != "Book a" || m.DefaultLanguage != "pt-BR" || len(m.Tree) != 1 {
		t.Fatalf("manifest = %+v, want title \"Book a\", pt-BR, one node", m)
	}
	if _, err := os.Stat(filepath.Join(dir, "project.luz.json")); err != nil {
		t.Fatalf("project.luz.json not written: %v", err)
	}
	if got := f.lastManifest(t); got.ProjectID != m.ProjectID {
		t.Fatalf("event projectId = %s, want %s", got.ProjectID, m.ProjectID)
	}
	active, err := f.b.GetActiveProject()
	if err != nil || active.ProjectID != m.ProjectID {
		t.Fatalf("GetActiveProject = %v, %v; want project %s", active, err, m.ProjectID)
	}
	// The returned manifest is a copy: changing it does not change the active project.
	m.Title = "changed"
	if active, _ := f.b.GetActiveProject(); active.Title != "Book a" {
		t.Fatalf("active title = %q after editing the returned manifest", active.Title)
	}
}

func TestProjectBridge_CreateProject_NonEmptyDirKeepsPreviousProject(t *testing.T) {
	t.Parallel()
	f := newProjFixture(t)
	first, _ := f.create(t, "a")
	busy := filepath.Join(f.base, "busy")
	if err := os.MkdirAll(busy, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(busy, "notes.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	events := len(f.rec.got())

	_, err := f.b.CreateProject(busy, "Other", "")
	be := wantCode(t, err, ErrValidationFailed)
	if strings.Contains(be.Message, f.base) {
		t.Errorf("message leaks an absolute path: %q", be.Message)
	}
	if active, err := f.b.GetActiveProject(); err != nil || active.ProjectID != first.ProjectID {
		t.Fatalf("active project = %v, %v; want the previous one", active, err)
	}
	if n := len(f.rec.got()); n != events {
		t.Fatalf("a failed create published %d events", n-events)
	}
}

func TestProjectBridge_OpenProject(t *testing.T) {
	t.Parallel()
	f := newProjFixture(t)
	a, dirA := f.create(t, "a")
	b, _ := f.create(t, "b")

	got, err := f.b.OpenProject(dirA)
	if err != nil {
		t.Fatalf("OpenProject: %v", err)
	}
	if got.ProjectID != a.ProjectID || got.ProjectID == b.ProjectID {
		t.Fatalf("opened project %s, want %s", got.ProjectID, a.ProjectID)
	}
	if ev := f.lastManifest(t); ev.ProjectID != a.ProjectID {
		t.Fatalf("event projectId = %s, want %s", ev.ProjectID, a.ProjectID)
	}
}

func TestProjectBridge_OpenProject_InvalidDir(t *testing.T) {
	t.Parallel()
	f := newProjFixture(t)
	a, dirA := f.create(t, "a")
	if err := os.Remove(filepath.Join(dirA, "project.luz.json")); err != nil {
		t.Fatal(err)
	}

	for name, dir := range map[string]string{
		"the active one, now broken": dirA,
		"missing":                    filepath.Join(f.base, "missing"),
		"not a project": func() string {
			d := filepath.Join(f.base, "plain")
			_ = os.MkdirAll(d, 0o755)
			return d
		}(),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := f.b.OpenProject(dir)
			be := wantCode(t, err, ErrValidationFailed)
			if strings.Contains(be.Message, f.base) {
				t.Errorf("message leaks an absolute path: %q", be.Message)
			}
		})
	}
	if active, err := f.b.GetActiveProject(); err != nil || active.ProjectID != a.ProjectID {
		t.Fatalf("active project = %v, %v; want the previous one", active, err)
	}
}

func TestProjectBridge_CloseProject(t *testing.T) {
	t.Parallel()
	f := newProjFixture(t)
	f.create(t, "a")
	if err := f.b.CloseProject(); err != nil {
		t.Fatalf("CloseProject: %v", err)
	}
	_, err := f.b.GetActiveProject()
	wantCode(t, err, ErrProjectNotOpen)
}

// Not parallel: the redacted project root is process-wide.
func TestProjectBridge_CloseProject_FailureKeepsRootRedacted(t *testing.T) {
	f := newProjFixture(t)
	_, dir := f.create(t, "a")
	root, err := f.ws.Root()
	if err != nil {
		t.Fatal(err)
	}
	if currentProjectRoot() != root {
		t.Fatalf("root = %q, want %q", currentProjectRoot(), root)
	}

	f.b.closeWS = func() error { return fmt.Errorf("workspace: close project: %s: boom", filepath.Join(dir, "x")) }
	err = f.b.CloseProject()
	wantCode(t, err, ErrInternal)
	if got := currentProjectRoot(); got != root {
		t.Fatalf("after a failed close root = %q, want %q (still redacted)", got, root)
	}
	if msg := sanitizeMessage("cannot read " + filepath.Join(dir, "nodes")); strings.Contains(msg, dir) {
		t.Fatalf("project path leaked after a failed close: %q", msg)
	}

	f.b.closeWS = f.ws.Close
	if err := f.b.CloseProject(); err != nil {
		t.Fatalf("CloseProject: %v", err)
	}
	if got := currentProjectRoot(); got != "" {
		t.Fatalf("after a successful close root = %q, want \"\"", got)
	}
}

func TestRegisterSharedErrors(t *testing.T) {
	t.Parallel()
	registerSharedErrors()
	for _, tc := range []struct {
		err  error
		want ErrorCode
	}{
		{wsvc.ErrProjectNotOpen, ErrProjectNotOpen},
		{fmt.Errorf("x: %w", fsutil.ErrPathTraversal), ErrPathTraversal},
		{fmt.Errorf("x: %w", ast.ErrValidationFailed), ErrValidationFailed},
	} {
		wantCode(t, MapError(tc.err), tc.want)
	}
}

func TestProjectBridge_TreeOperations_PublishNewManifest(t *testing.T) {
	t.Parallel()
	f := newProjFixture(t)
	m, dir := f.create(t, "a")
	first := m.Tree[0].ID

	part, err := f.b.CreateNode(wsvc.CreateNodeRequest{Title: "Part One"})
	if err != nil {
		t.Fatalf("CreateNode: %v", err)
	}
	if part.Slug != "part-one" || part.HasContent {
		t.Fatalf("node = %+v, want slug part-one, logical group", part)
	}
	if ev := f.lastManifest(t); len(ev.Tree) != 2 || ev.Tree[1].ID != part.ID {
		t.Fatalf("event tree after CreateNode = %+v", ev.Tree)
	}

	ch, err := f.b.CreateNode(wsvc.CreateNodeRequest{ParentID: part.ID, Title: "Chapter", Role: "chapter", HasContent: true})
	if err != nil {
		t.Fatalf("CreateNode child: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "nodes", ch.ID+".ast.json")); err != nil {
		t.Fatalf("content node file not written: %v", err)
	}

	if err := f.b.RenameNode(ch.ID, "Renamed"); err != nil {
		t.Fatalf("RenameNode: %v", err)
	}
	if ev := f.lastManifest(t); ev.Tree[1].Children[0].Title != "Renamed" {
		t.Fatalf("event after RenameNode = %+v", ev.Tree[1].Children)
	}

	if err := f.b.MoveNode(first, part.ID, 0); err != nil {
		t.Fatalf("MoveNode: %v", err)
	}
	ev := f.lastManifest(t)
	if len(ev.Tree) != 1 || ev.Tree[0].Children[0].ID != first {
		t.Fatalf("event tree after MoveNode = %+v", ev.Tree)
	}

	pd := workspace.PluginDataMap{"com.example.x": {"k": "v"}}
	if err := f.b.UpdateNodeMetadata(ch.ID, "section", true, pd); err != nil {
		t.Fatalf("UpdateNodeMetadata: %v", err)
	}
	got := f.lastManifest(t).Tree[0].Children[1]
	if got.Role != "section" || !got.ExcludeFromDefaultBuild || got.PluginData["com.example.x"]["k"] != "v" {
		t.Fatalf("node after UpdateNodeMetadata = %+v", got)
	}

	if err := f.b.DeleteNode(ch.ID); err != nil {
		t.Fatalf("DeleteNode: %v", err)
	}
	if ev := f.lastManifest(t); len(ev.Tree[0].Children) != 1 {
		t.Fatalf("event tree after DeleteNode = %+v", ev.Tree)
	}
	if _, err := os.Stat(filepath.Join(dir, "nodes", ch.ID+".ast.json")); !os.IsNotExist(err) {
		t.Fatalf("node file of deleted node: %v, want not exist", err)
	}
}

func TestProjectBridge_TreeOperations_Errors(t *testing.T) {
	t.Parallel()
	f := newProjFixture(t)
	m, _ := f.create(t, "a")
	only := m.Tree[0].ID
	const unknown = "01J0000000000000000000000A"
	group, err := f.b.CreateNode(wsvc.CreateNodeRequest{Title: "Group"})
	if err != nil {
		t.Fatal(err)
	}
	before := len(f.rec.got())

	cases := []struct {
		name string
		call func() error
		code ErrorCode
	}{
		{"delete last content node", func() error { return f.b.DeleteNode(only) }, ErrLastNodeProtected},
		{"delete unknown node", func() error { return f.b.DeleteNode(unknown) }, ErrValidationFailed},
		{"rename unknown node", func() error { return f.b.RenameNode(unknown, "x") }, ErrValidationFailed},
		{"move into own subtree", func() error { return f.b.MoveNode(group.ID, group.ID, 0) }, ErrValidationFailed},
		{"move under unknown parent", func() error { return f.b.MoveNode(only, unknown, 0) }, ErrValidationFailed},
		{"unknown role", func() error { return f.b.UpdateNodeMetadata(only, "no-such-role", false, nil) }, ErrValidationFailed},
		{"create under unknown parent", func() error {
			_, err := f.b.CreateNode(wsvc.CreateNodeRequest{ParentID: unknown, Title: "x"})
			return err
		}, ErrValidationFailed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			wantCode(t, tc.call(), tc.code)
		})
	}
	if n := len(f.rec.got()); n != before {
		t.Fatalf("failed operations published %d events", n-before)
	}
	if active, _ := f.b.GetActiveProject(); len(active.Tree) != 2 {
		t.Fatalf("tree changed by failed operations: %+v", active.Tree)
	}
}

func TestProjectBridge_SaveCompositions(t *testing.T) {
	t.Parallel()
	f := newProjFixture(t)
	m, _ := f.create(t, "a")

	comps := []workspace.BuildComposition{
		m.Compositions[0],
		{ID: "01J0000000000000000000000B", Name: "Only first", Mode: workspace.ModeSplitPerNode,
			Selection: workspace.CompositionSelection{Strategy: workspace.StrategyExplicit, NodeIDs: []string{m.Tree[0].ID}}},
	}
	if err := f.b.SaveCompositions(comps); err != nil {
		t.Fatalf("SaveCompositions: %v", err)
	}
	if ev := f.lastManifest(t); len(ev.Compositions) != 2 || ev.Compositions[1].Name != "Only first" {
		t.Fatalf("event compositions = %+v", ev.Compositions)
	}

	before := len(f.rec.got())
	bad := []workspace.BuildComposition{{ID: "01J0000000000000000000000C", Name: "Bad", Mode: "nope",
		Selection: workspace.CompositionSelection{Strategy: workspace.StrategyAll}}}
	be := wantCode(t, f.b.SaveCompositions(bad), ErrValidationFailed)
	details, ok := be.Details.(map[string]any)
	if !ok {
		t.Fatalf("details = %T, want map", be.Details)
	}
	problems, ok := details["problems"].([]ProjectProblem)
	if !ok || len(problems) == 0 {
		t.Fatalf("details.problems = %#v, want []ProjectProblem", details["problems"])
	}
	if !slices.ContainsFunc(problems, func(p ProjectProblem) bool { return strings.HasSuffix(p.Path, ".mode") }) {
		t.Errorf("problems = %+v, want one on .mode", problems)
	}
	if n := len(f.rec.got()); n != before {
		t.Fatalf("a failed save published %d events", n-before)
	}
	if active, _ := f.b.GetActiveProject(); len(active.Compositions) != 2 {
		t.Fatalf("compositions changed by a failed save: %+v", active.Compositions)
	}
}

func TestProjectBridge_WorkspaceSession(t *testing.T) {
	t.Parallel()
	f := newProjFixture(t)
	m, dir := f.create(t, "a")
	manifestBefore, err := os.ReadFile(filepath.Join(dir, "project.luz.json"))
	if err != nil {
		t.Fatal(err)
	}
	events := len(f.rec.got())

	st, err := f.b.LoadWorkspaceSession()
	if err != nil {
		t.Fatalf("LoadWorkspaceSession: %v", err)
	}
	if !reflect.DeepEqual(*st, wsvc.DefaultSession()) {
		t.Fatalf("session with no file = %+v, want default", st)
	}

	active := "t1"
	next := workspace.WorkspaceSessionState{
		SchemaVersion: workspace.SessionSchemaVersion,
		Layout: workspace.LayoutNode{Type: workspace.LayoutTabGroup, ID: "g1", ActiveTabID: &active,
			Tabs: []workspace.WorkspaceTab{{ID: "t1", Kind: workspace.TabKindNodeEditor, TargetID: m.Tree[0].ID, Title: "Untitled"}}},
		CompanionWindows: []workspace.CompanionWindowState{},
		ActiveNodeID:     m.Tree[0].ID,
	}
	if err := f.b.SaveWorkspaceSession(m.ProjectID, next); err != nil {
		t.Fatalf("SaveWorkspaceSession: %v", err)
	}
	got, err := f.b.LoadWorkspaceSession()
	if err != nil {
		t.Fatalf("LoadWorkspaceSession: %v", err)
	}
	if !reflect.DeepEqual(*got, next) {
		t.Fatalf("round trip = %+v, want %+v", got, next)
	}

	// An invalid layout is refused and the saved session is kept.
	bad := next
	bad.Layout = workspace.LayoutNode{Type: "nope", ID: "x"}
	be := wantCode(t, f.b.SaveWorkspaceSession(m.ProjectID, bad), ErrValidationFailed)
	if _, ok := be.Details.(map[string]any)["problems"]; !ok {
		t.Errorf("details = %#v, want problems", be.Details)
	}
	if got, _ := f.b.LoadWorkspaceSession(); !reflect.DeepEqual(*got, next) {
		t.Fatalf("session after a refused save = %+v", got)
	}

	// So is one of a project that is not the open one (D-52).
	other := next
	other.ActiveNodeID = ""
	wantCode(t, f.b.SaveWorkspaceSession("another", other), ErrProjectNotOpen)
	if got, _ := f.b.LoadWorkspaceSession(); !reflect.DeepEqual(*got, next) {
		t.Fatalf("session after a save for another project = %+v", got)
	}

	// The session never touches the manifest and publishes nothing (I-WS-02).
	manifestAfter, _ := os.ReadFile(filepath.Join(dir, "project.luz.json"))
	if string(manifestAfter) != string(manifestBefore) {
		t.Fatal("project.luz.json changed by session methods")
	}
	if n := len(f.rec.got()); n != events {
		t.Fatalf("session methods published %d events", n-events)
	}
}

func TestProjectBridge_LoadWorkspaceSession_CorruptFileGivesDefault(t *testing.T) {
	t.Parallel()
	f := newProjFixture(t)
	_, dir := f.create(t, "a")
	if err := os.WriteFile(filepath.Join(dir, ".luz-workspace.json"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := f.b.LoadWorkspaceSession()
	if err != nil {
		t.Fatalf("LoadWorkspaceSession = %v, want nil", err)
	}
	if !reflect.DeepEqual(*st, wsvc.DefaultSession()) {
		t.Fatalf("session = %+v, want default", st)
	}
}

func TestProjectBridge_ConcurrentMutations(t *testing.T) {
	t.Parallel()
	f := newProjFixture(t)
	f.create(t, "a")
	before := len(f.rec.got())

	const n = 20
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			if _, err := f.b.CreateNode(wsvc.CreateNodeRequest{Title: "Node", HasContent: i%2 == 0}); err != nil {
				t.Errorf("CreateNode: %v", err)
			}
		})
		wg.Go(func() {
			if _, err := f.b.GetActiveProject(); err != nil {
				t.Errorf("GetActiveProject: %v", err)
			}
		})
	}
	wg.Wait()

	m, _ := f.b.GetActiveProject()
	if len(m.Tree) != n+1 {
		t.Fatalf("tree has %d nodes, want %d", len(m.Tree), n+1)
	}
	slugs := map[string]bool{}
	for _, node := range m.Tree {
		if slugs[node.Slug] {
			t.Fatalf("duplicate slug %q", node.Slug)
		}
		slugs[node.Slug] = true
	}
	envs := f.rec.got()[before:]
	if len(envs) != n {
		t.Fatalf("%d events published, want %d", len(envs), n)
	}
	// Each mutation publishes the manifest it wrote (LW-196): the n events hold n different
	// trees, of 2..n+1 nodes. Re-reading the active manifest could publish one state twice.
	sizes := map[int]bool{}
	for _, e := range envs {
		sizes[len(e.Payload.(*workspace.ProjectManifest).Tree)] = true
	}
	for want := 2; want <= n+1; want++ {
		if !sizes[want] {
			t.Fatalf("no event published the tree of %d nodes; sizes = %v", want, sizes)
		}
	}
}

// LW-221: the event of a mutation holds the manifest that mutation wrote, also when another one
// has changed the active manifest before the event is published.
func TestProjectBridge_PublishesTheManifestTheMutationWrote(t *testing.T) {
	t.Parallel()
	f := newProjFixture(t)
	m, _ := f.create(t, "a")
	id := m.Tree[0].ID
	wrote, err := f.b.ws.RenameNode(id, "First")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.b.RenameNode(id, "Second"); err != nil {
		t.Fatal(err)
	}
	if err := f.b.mutated(wrote, nil); err != nil {
		t.Fatal(err)
	}
	if got := f.lastManifest(t).Tree[0].Title; got != "First" {
		t.Fatalf("published title %q, want %q: the active manifest was read again", got, "First")
	}
}

// LW-216: closing, opening or creating a project first cancels the running batch export, and
// the batch is over (export:failed, cancelled) before the project is closed.
func TestProjectBridge_SwitchCancelsTheActiveBatchFirst(t *testing.T) {
	t.Parallel()
	started := make(chan string, 4)
	h := newHarness(t, &fakePipeline{release: make(chan struct{}), started: started},
		fakeManifest(profile(tProfA, "a", true)), tBatch1, tBatch2, "batch-3")
	f := newProjFixture(t)
	switches := 0
	SetBeforeProjectSwitch(f.b, func() func() {
		switches++
		return HoldBatchExports(h.b)
	})
	f.create(t, "a")
	if switches != 1 {
		t.Fatalf("CreateProject ran the hook %d times, want 1", switches)
	}

	runBatch := func() {
		t.Helper()
		if _, err := h.b.RunBatchExport(nil); err != nil {
			t.Fatal(err)
		}
		<-started
	}
	batchOver := func() bool {
		h.b.mu.Lock()
		defer h.b.mu.Unlock()
		return h.b.active == nil
	}

	runBatch()
	overAtClose := false
	f.b.closeWS = func() error {
		overAtClose = batchOver()
		return f.ws.Close()
	}
	if err := f.b.CloseProject(); err != nil {
		t.Fatalf("CloseProject: %v", err)
	}
	if !overAtClose {
		t.Fatal("the batch was still running when the project was closed")
	}
	failed := h.rec.waitFor(t, events.TopicExportFailed, 1)
	want := map[string]any{"code": string(ErrInternal), "message": cancelledMessage, "details": map[string]any{"cancelled": true}}
	if got := failedJSON(t, failed[0])["error"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("export:failed error = %#v, want %#v", got, want)
	}

	// Opening another project (even a folder that is not one) cancels too.
	runBatch()
	if _, err := f.b.OpenProject(t.TempDir()); err == nil {
		t.Fatal("OpenProject of an empty folder succeeded")
	}
	if !batchOver() {
		t.Fatal("OpenProject left the batch running")
	}
	runBatch()
	f.create(t, "b")
	if !batchOver() {
		t.Fatal("CreateProject left the batch running")
	}
	if switches != 4 {
		t.Fatalf("hook ran %d times, want 4", switches)
	}
}

// LW-226: from the moment a switch stops the running batch until it is over, no batch starts.
func TestProjectBridge_NoBatchStartsDuringASwitch(t *testing.T) {
	t.Parallel()
	h := newHarness(t, &fakePipeline{}, fakeManifest(profile(tProfA, "a", true)), tBatch1)
	f := newProjFixture(t)
	SetBeforeProjectSwitch(f.b, func() func() { return HoldBatchExports(h.b) })
	f.create(t, "a")

	closing, goOn := make(chan struct{}), make(chan struct{})
	f.b.closeWS = func() error {
		close(closing)
		<-goOn
		return errors.New("boom")
	}
	closed := make(chan error, 1)
	go func() { closed <- f.b.CloseProject() }()
	<-closing
	_, err := h.b.RunBatchExport(nil)
	be := asBridgeError(t, err, ErrValidationFailed)
	if !strings.Contains(be.Message, "opened or closed") {
		t.Errorf("message = %q", be.Message)
	}
	close(goOn)
	if err := <-closed; err == nil {
		t.Fatal("CloseProject succeeded")
	}

	// The switch is over, even though it failed: batches start again.
	if _, err := h.b.RunBatchExport(nil); err != nil {
		t.Fatalf("RunBatchExport after the switch: %v", err)
	}
	waitIdle(t, h.b)
}

func TestHoldBatchExports_OverlappingSwitches(t *testing.T) {
	t.Parallel()
	h := newHarness(t, &fakePipeline{}, fakeManifest(profile(tProfA, "a", true)), tBatch1)
	first, second := HoldBatchExports(h.b), HoldBatchExports(h.b)
	first()
	first() // counts once
	_, err := h.b.RunBatchExport(nil)
	asBridgeError(t, err, ErrValidationFailed)
	second()
	if _, err := h.b.RunBatchExport(nil); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, h.b)
}
