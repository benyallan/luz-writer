package luzapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	domain "github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/events"
	"github.com/benyallan/luz-writer/internal/plugins"
	"github.com/benyallan/luz-writer/internal/plugins/sandbox"
	"github.com/benyallan/luz-writer/internal/workspace"
)

const (
	testID  = "dev.example.test"
	otherID = "dev.example.other"
)

func TestMain(m *testing.M) {
	sandbox.RunWorkerIfRequested()
	os.Exit(m.Run())
}

// start runs src as the plugin id, with every permission.
func start(t *testing.T, id, src string, ns ...sandbox.Namespace) *sandbox.Runtime {
	t.Helper()
	gate, err := plugins.NewPermissionGate(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	perms := plugins.KnownPermissions()
	if err := gate.Approve(plugins.PluginManifest{ID: id, Permissions: perms}, perms); err != nil {
		t.Fatal(err)
	}
	r, err := sandbox.NewRuntime(id, []byte(src), gate, ns, sandbox.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	return r
}

// project is an open project with two nodes, of which the second has the annotations n1 and n2.
type project struct {
	ws                  *workspace.Service
	hub                 *events.Hub
	dir                 string
	id, first, second   string
	manifests, document int // events
}

func newProject(t *testing.T) *project {
	t.Helper()
	p := &project{ws: workspace.NewService(nil, nil), hub: events.NewHub(), dir: filepath.Join(t.TempDir(), "book")}
	t.Cleanup(func() { _ = p.ws.Close() })
	m, err := p.ws.Create(p.dir, "Book", "en")
	if err != nil {
		t.Fatal(err)
	}
	p.id, p.first = m.ProjectID, m.Tree[0].ID
	n, _, err := p.ws.CreateNode(workspace.CreateNodeRequest{Title: "Two", HasContent: true})
	if err != nil {
		t.Fatal(err)
	}
	p.second = n.ID
	_, err = p.ws.Docs().Update(p.second, func(doc *ast.NodeDocument) error {
		doc.Doc.Content = []ast.Node{{Type: "paragraph", Content: []ast.Node{{Type: "annotationAnchor", Attrs: map[string]any{"id": "a1"}}}}}
		for _, id := range []string{"n1", "n2"} {
			doc.Annotations = append(doc.Annotations, ast.Annotation{ID: id, AnchorID: "a1", Layer: "review", AuthorType: "user", AuthorID: "me",
				Kind: ast.KindComment, Body: "b", PluginData: domain.PluginDataMap{otherID: {"keep": json.Number("1.50")}}})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	p.hub.Subscribe(events.TopicProjectManifestUpdated, func(events.Envelope) { p.manifests++ })
	p.hub.Subscribe(events.TopicDocumentUpdated, func(events.Envelope) { p.document++ })
	return p
}

const metadataJS = `
	function get(s, t) { return luz.metadata.get(s, t) }
	function kind(s, t) { return typeof luz.metadata.get(s, t) }
	function set(s, t, v) { return luz.metadata.set(s, t, v) }`

func TestMetadata_RoundTrip(t *testing.T) {
	p := newProject(t)
	if _, err := p.ws.UpdateNodeMetadata(p.first, "", false, domain.PluginDataMap{otherID: {"keep": json.Number("1.50")}}); err != nil {
		t.Fatal(err)
	}
	ns := MetadataNamespace(workspace.NewPluginDataStore(p.ws, p.hub))
	mine, other := start(t, testID, metadataJS, ns), start(t, otherID, metadataJS, ns)
	call := func(r *sandbox.Runtime, fn string, args ...any) string {
		t.Helper()
		v, err := r.Call(context.Background(), fn, args...)
		if err != nil {
			t.Fatalf("%s %v: %v", fn, args, err)
		}
		b, _ := json.Marshal(v)
		return string(b)
	}
	targets := [][2]string{{"project", p.id}, {"node", p.first}, {"annotation", "n2"}}
	for _, at := range targets {
		scope, id := at[0], at[1]
		if got := call(mine, "kind", scope, id); got != `"undefined"` {
			t.Errorf("%s before = %s", scope, got)
		}
		call(mine, "set", scope, id, map[string]any{"old": true})
		call(mine, "set", scope, id, map[string]any{"tone": scope, "list": []any{1, 2.5, "ç<"}})
		want := fmt.Sprintf(`{"list":[1,2.5,"ç\u003c"],"tone":%q}`, scope)
		if got := call(mine, "get", scope, id); got != want {
			t.Errorf("%s = %s, want %s", scope, got, want)
		}
	}
	if got := call(other, "get", "node", p.first); got != `{"keep":1.5}` {
		t.Errorf("the other plugin gets %s", got)
	}
	if got := call(other, "kind", "project", nil); got != `"undefined"` {
		t.Errorf("the other plugin gets a %s of the project", got)
	}
	if got := call(mine, "get", "project"); got != call(mine, "get", "project", p.id) {
		t.Errorf("without a target = %s", got)
	}
	if p.manifests != 4 || p.document != 2 {
		t.Errorf("events: %d of the manifest, %d of a document", p.manifests, p.document)
	}

	// What is on the disk, opened anew.
	if err := p.ws.Close(); err != nil {
		t.Fatal(err)
	}
	m, err := p.ws.Open(p.dir)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := p.ws.Docs().Load(p.second)
	if err != nil {
		t.Fatal(err)
	}
	for name, all := range map[string]domain.PluginDataMap{"node": m.Tree[0].PluginData, "annotation": doc.Annotations[1].PluginData} {
		if len(all) != 2 || fmt.Sprint(all[otherID]) != "map[keep:1.50]" || all[testID]["tone"] != name {
			t.Errorf("%s: %v", name, all)
		}
	}
	if len(m.PluginData) != 1 || m.PluginData[testID]["tone"] != "project" {
		t.Errorf("project: %v", m.PluginData)
	}
	if got := doc.Annotations[0].PluginData; len(got) != 1 {
		t.Errorf("the other annotation: %v", got)
	}
	if len(m.Tree[1].PluginData) != 0 {
		t.Errorf("the other node: %v", m.Tree[1].PluginData)
	}
}

func TestMetadata_Refuses(t *testing.T) {
	p := newProject(t)
	r := start(t, testID, metadataJS+`
		function big(n) { luz.metadata.set("project", null, {x: "a".repeat(n)}) }
		function deep(n) { let v = {}; for (let i = 1; i < n; i++) v = {v}; luz.metadata.set("project", null, v) }
		function none() { luz.metadata.set("project") }
		function bigint() { luz.metadata.set("project", null, {x: 1n}) }`,
		MetadataNamespace(workspace.NewPluginDataStore(p.ws, p.hub)))
	object := map[string]any{}
	const overhead = len(`{"x":""}`)
	for _, c := range []struct {
		fn   string
		args []any
		want error // nil: any
	}{
		{"set", []any{"block", p.first, object}, workspace.ErrInvalidPluginData},
		{"get", []any{"block", p.first}, workspace.ErrInvalidPluginData},
		{"set", []any{"project", p.first, object}, workspace.ErrInvalidPluginData},
		{"set", []any{"node", "01JD000000000000000000DS0A", object}, workspace.ErrNodeNotFound},
		{"get", []any{"node", nil}, workspace.ErrNodeNotFound},
		{"set", []any{"annotation", "n3", object}, workspace.ErrAnnotationNotFound},
		{"get", []any{"annotation", "a1"}, workspace.ErrAnnotationNotFound}, // an anchor: its id is in the file
		{"get", []any{object, p.first}, errArguments},
		{"get", []any{"node", 3}, errArguments},
		{"set", []any{"project", nil, nil}, workspace.ErrInvalidPluginData},
		{"set", []any{"project", nil, []any{1}}, workspace.ErrInvalidPluginData},
		{"set", []any{"project", nil, "text"}, workspace.ErrInvalidPluginData},
		{"set", []any{"project", nil, map[string]any{"n": 1 << 60}}, workspace.ErrInvalidPluginData},
		{"big", []any{workspace.MaxPluginData - overhead + 1}, workspace.ErrInvalidPluginData},
		{"deep", []any{33}, workspace.ErrInvalidPluginData},
		{"none", nil, workspace.ErrInvalidPluginData},
		{"bigint", nil, nil},
	} {
		if _, err := r.Call(context.Background(), c.fn, c.args...); err == nil || c.want != nil && !errors.Is(err, c.want) {
			t.Errorf("%s %v: %v, want %v", c.fn, c.args, err, c.want)
		}
	}
	m, err := p.ws.Active()
	if err != nil {
		t.Fatal(err)
	}
	if m.PluginData != nil || p.manifests+p.document != 0 {
		t.Errorf("something was written: %v", m.PluginData)
	}
	for fn, n := range map[string]int{"big": workspace.MaxPluginData - overhead, "deep": 32} {
		if _, err := r.Call(context.Background(), fn, n); err != nil {
			t.Errorf("%s %d: %v", fn, n, err)
		}
	}
	_ = p.ws.Close()
	for _, c := range [][]any{{"get", "project"}, {"get", "annotation", "n1"}, {"set", "project", nil, object}, {"set", "annotation", "n1", object}} {
		if _, err := r.Call(context.Background(), c[0].(string), c[1:]...); !errors.Is(err, workspace.ErrProjectNotOpen) {
			t.Errorf("%v with no project: %v", c, err)
		}
	}
}

// TestMetadata_StorageErrors: a broken node does not hide the annotations of the others, and the script
// does not learn where the project is.
func TestMetadata_StorageErrors(t *testing.T) {
	p := newProject(t)
	r := start(t, testID, metadataJS, MetadataNamespace(workspace.NewPluginDataStore(p.ws, p.hub)))
	if err := os.WriteFile(filepath.Join(p.dir, "nodes", p.first+".ast.json"), []byte(`{"n1" "n3"`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Call(context.Background(), "set", "annotation", "n1", map[string]any{"a": 1}); err != nil {
		t.Errorf("another node: %v", err)
	}
	if err := os.Remove(filepath.Join(p.dir, "nodes", p.first+".ast.json")); err != nil {
		t.Fatal(err)
	}
	_, err := r.Call(context.Background(), "get", "annotation", "n3")
	if !errors.Is(err, errStorage) || strings.Contains(err.Error(), p.first) {
		t.Errorf("the broken node: %v", err)
	}
}

// TestMetadata_GivenUp: nothing is written for a script that was given up.
func TestMetadata_GivenUp(t *testing.T) {
	p := newProject(t)
	ns := MetadataNamespace(workspace.NewPluginDataStore(p.ws, p.hub))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ns.Methods["set"](ctx, testID, []json.RawMessage{[]byte(`"project"`), []byte(`""`), []byte(`{}`)}); !errors.Is(err, context.Canceled) {
		t.Errorf("set: %v", err)
	}
	if _, err := ns.Methods["get"](ctx, testID, []json.RawMessage{[]byte(`"annotation"`), []byte(`"n1"`)}); !errors.Is(err, context.Canceled) {
		t.Errorf("get: %v", err)
	}
	if p.manifests != 0 {
		t.Error("it was written")
	}
}
