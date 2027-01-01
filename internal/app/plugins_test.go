package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	"github.com/benyallan/luz-writer/internal/exporter"
	"github.com/benyallan/luz-writer/internal/platform/fsutil"
)

func appWithData(t *testing.T, dir string) *App {
	t.Helper()
	cache, err := exporter.NewLuaCache(filepath.Join(t.TempDir(), "texmf-var"))
	if err != nil {
		t.Fatal(err)
	}
	a, err := New(Options{Runner: noRunner{}, LuaCache: cache, DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.OnShutdown(context.Background()) })
	return a
}

// usable reports whether a has a registry: only then is an unknown plugin "not installed".
func usable(a *App) bool {
	err := a.Windows.UninstallPlugin("org.example.a")
	return err != nil && err.Error() == "ERR_VALIDATION_FAILED: the plugin is not installed"
}

func TestPlugins_OneAppAtATime(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	first := appWithData(t, dir)
	second := appWithData(t, dir)
	if !usable(first) || usable(second) {
		t.Errorf("plugins: first %v, second %v", usable(first), usable(second))
	}
	first.OnShutdown(context.Background())
	if !usable(appWithData(t, dir)) {
		t.Error("the folder is still locked after the first app quit")
	}
}

// TestPlugins_DamagedState: the app starts, and leaves the file as it is.
func TestPlugins_DamagedState(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "plugins", "plugins.json")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if usable(appWithData(t, dir)) {
		t.Error("the damaged registry is used")
	}
	release, err := fsutil.TryLock(dir, pluginsLockFile)
	if err != nil {
		t.Fatalf("the folder is still locked: %v", err)
	}
	release()
	if b, err := os.ReadFile(file); err != nil || string(b) != "{" {
		t.Errorf("the file = %q, %v", b, err)
	}
}

// TestPlugins_RoleOfAnotherPlugin: a text with the role of a plugin that is not there is still saved.
func TestPlugins_RoleOfAnotherPlugin(t *testing.T) {
	a := newApp(t, nil)
	m, err := a.Project.CreateProject(filepath.Join(t.TempDir(), "book"), "Book", "")
	if err != nil {
		t.Fatal(err)
	}
	node := m.Tree[0].ID
	loaded, err := a.Document.LoadNodeDocument(node)
	if err != nil {
		t.Fatal(err)
	}
	doc := loaded.Document
	doc.Doc = ast.Node{Type: "doc", Content: []ast.Node{{Type: "paragraph", Attrs: map[string]any{"role": "org.gone.psalm"}}}}
	if _, err := a.Document.SaveNodeDocument(doc, int64(loaded.Revision), ""); err != nil {
		t.Errorf("save: %v", err)
	}
	if err := a.Project.UpdateNodeMetadata(node, "org.gone.psalm", false, nil); err != nil {
		t.Errorf("role of the node: %v", err)
	}
}
