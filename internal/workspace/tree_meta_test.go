package workspace

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	"github.com/benyallan/luz-writer/internal/domain/workspace"
)

// customRoles accepts the core block roles plus "org.example.poem".
type customRoles struct{ ast.CoreRoles }

func (r customRoles) IsBlockRole(role string) bool {
	return role == "org.example.poem" || r.CoreRoles.IsBlockRole(role)
}

// nodeByID returns a copy of the node with id in the active manifest.
func nodeByID(t *testing.T, s *Service, id string) workspace.NodeItem {
	t.Helper()
	m, err := s.Active()
	if err != nil {
		t.Fatal(err)
	}
	path, ok := findNode(m.Tree, id)
	if !ok {
		t.Fatalf("node %s not in the tree", id)
	}
	return *nodeAt(m.Tree, path)
}

// --- UpdateNodeMetadata ------------------------------------------------------

func TestService_UpdateNodeMetadata_MergesPluginDataPerNamespace(t *testing.T) {
	t.Parallel()
	s, dir, id := moveFixture(t)

	if _, err := s.UpdateNodeMetadata(id["A1"], "section", false, workspace.PluginDataMap{
		"org.a": {"x": "1"},
		"org.b": {"y": "2", "keep": "no"},
	}); err != nil {
		t.Fatal(err)
	}
	arg := workspace.PluginDataMap{
		"org.b": {"z": "3"},
		"org.c": {"w": []any{"4"}},
	}
	if _, err := s.UpdateNodeMetadata(id["A1"], "verse", true, arg); err != nil {
		t.Fatal(err)
	}
	// The argument was copied: changing it afterwards does not reach the manifest.
	arg["org.b"]["z"] = "changed"
	arg["org.c"]["w"].([]any)[0] = "changed"

	n := nodeByID(t, s, id["A1"])
	want := workspace.PluginDataMap{
		"org.a": {"x": "1"},
		"org.b": {"z": "3"},
		"org.c": {"w": []any{"4"}},
	}
	if !reflect.DeepEqual(n.PluginData, want) {
		t.Errorf("pluginData = %v, want %v", n.PluginData, want)
	}
	if n.Role != "verse" || !n.ExcludeFromDefaultBuild {
		t.Errorf("role = %q, exclude = %v, want verse, true", n.Role, n.ExcludeFromDefaultBuild)
	}
	if n.Title != "A1" || !n.HasContent || len(n.Children) != 1 {
		t.Errorf("other fields changed: %+v", n)
	}
	assertDiskMatchesMemory(t, s, dir)
	if !nodeFileExists(t, dir, id["A1"]) {
		t.Error("the node file was removed")
	}
}

func TestService_UpdateNodeMetadata_NilPluginDataKeepsAll(t *testing.T) {
	t.Parallel()
	s, dir, id := moveFixture(t)
	pd := workspace.PluginDataMap{"org.a": {"x": "1"}}
	if _, err := s.UpdateNodeMetadata(id["B"], "chapter", true, pd); err != nil {
		t.Fatal(err)
	}
	for _, arg := range []workspace.PluginDataMap{nil, {}} {
		if _, err := s.UpdateNodeMetadata(id["B"], "", false, arg); err != nil {
			t.Fatalf("UpdateNodeMetadata(%v): %v", arg, err)
		}
		n := nodeByID(t, s, id["B"])
		if !reflect.DeepEqual(n.PluginData, pd) {
			t.Errorf("pluginData = %v, want %v", n.PluginData, pd)
		}
		if n.Role != "" || n.ExcludeFromDefaultBuild {
			t.Errorf("role = %q, exclude = %v, want empty, false", n.Role, n.ExcludeFromDefaultBuild)
		}
	}
	assertDiskMatchesMemory(t, s, dir)
}

// D-47: an integer the frontend would round is refused, and the manifest stays as it was.
func TestService_UpdateNodeMetadata_UnsafeIntegerRefused(t *testing.T) {
	t.Parallel()
	s, dir, id := moveFixture(t)
	before, _ := s.Active()
	_, err := s.UpdateNodeMetadata(id["A1"], "section", true, workspace.PluginDataMap{
		"org.a": {"list": []any{json.Number("9007199254740993")}},
	})
	if !errors.Is(err, ast.ErrValidationFailed) || !strings.Contains(err.Error(), "pluginData.org.a.list[0]") {
		t.Fatalf("err = %v, want a validation error naming the value", err)
	}
	if after, _ := s.Active(); !reflect.DeepEqual(after, before) {
		t.Error("a refused update changed the manifest")
	}
	assertDiskMatchesMemory(t, s, dir)
}

func TestService_UpdateNodeMetadata_RoleCatalog(t *testing.T) {
	t.Parallel()

	t.Run("unknown role is rejected", func(t *testing.T) {
		t.Parallel()
		s, dir, m := createProject(t)
		data, before := snapshot(t, s, dir)
		for _, role := range []string{"org.example.poem", "Chapter", "paragraph-ish"} {
			_, err := s.UpdateNodeMetadata(m.Tree[0].ID, role, true, workspace.PluginDataMap{"org.a": {"x": "1"}})
			if !errors.Is(err, ErrUnknownRole) || !errors.Is(err, ast.ErrValidationFailed) {
				t.Errorf("role %q: err = %v, want ErrUnknownRole wrapping ErrValidationFailed", role, err)
			}
		}
		assertUnchanged(t, s, dir, data, before)
	})

	t.Run("plugin role from the service catalog", func(t *testing.T) {
		t.Parallel()
		s := NewService(nil, customRoles{})
		dir := filepath.Join(t.TempDir(), "book")
		t.Cleanup(func() { _ = s.Close() }) // after TempDir, so it runs first: Windows keeps a folder in use
		m, err := s.Create(dir, "Book", "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.UpdateNodeMetadata(m.Tree[0].ID, "org.example.poem", false, nil); err != nil {
			t.Fatal(err)
		}
		if got := nodeByID(t, s, m.Tree[0].ID).Role; got != "org.example.poem" {
			t.Errorf("role = %q", got)
		}
		assertDiskMatchesMemory(t, s, dir)
	})
}

func TestService_UpdateNodeMetadata_Errors(t *testing.T) {
	t.Parallel()

	t.Run("unknown node", func(t *testing.T) {
		t.Parallel()
		s, dir, _ := createProject(t)
		data, m := snapshot(t, s, dir)
		_, err := s.UpdateNodeMetadata("01JZZZZZZZZZZZZZZZZZZZZZZZ", "chapter", false, nil)
		if !errors.Is(err, ErrNodeNotFound) {
			t.Fatalf("err = %v, want ErrNodeNotFound", err)
		}
		assertUnchanged(t, s, dir, data, m)
	})

	t.Run("manifest write fails", func(t *testing.T) {
		t.Parallel()
		if runtime.GOOS == "windows" || os.Geteuid() == 0 {
			t.Skip("needs POSIX permissions enforced for a non-root user")
		}
		s, dir, m0 := createProject(t)
		data, m := snapshot(t, s, dir)
		if err := os.Chmod(dir, 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
		if _, err := s.UpdateNodeMetadata(m0.Tree[0].ID, "verse", true, workspace.PluginDataMap{"org.a": {}}); err == nil {
			t.Fatal("UpdateNodeMetadata succeeded with a read-only project root")
		}
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		assertUnchanged(t, s, dir, data, m)
	})
}

// --- DeleteNode ---------------------------------------------------------------

func TestService_DeleteNode_RemovesSubtreeFilesAndExplicitIDs(t *testing.T) {
	t.Parallel()
	s, dir, id := moveFixture(t)
	active, err := s.Active()
	if err != nil {
		t.Fatal(err)
	}
	comps := append(active.Compositions,
		workspace.BuildComposition{
			ID: "01JAAAAAAAAAAAAAAAAAAAAAA1", Name: "Picked", Mode: workspace.ModeSplitPerNode,
			Selection: workspace.CompositionSelection{
				Strategy: workspace.StrategyExplicit,
				NodeIDs:  []string{id["A1a"], id["U"], id["A2"], id["B"]},
			},
		},
		workspace.BuildComposition{
			ID: "01JAAAAAAAAAAAAAAAAAAAAAA2", Name: "Only A", Mode: workspace.ModeMerged,
			Selection: workspace.CompositionSelection{Strategy: workspace.StrategyExplicit, NodeIDs: []string{id["A"]}},
		},
	)
	if _, err := s.SaveCompositions(comps); err != nil {
		t.Fatal(err)
	}

	if _, err := s.DeleteNode(id["A"]); err != nil {
		t.Fatal(err)
	}

	m, err := s.Active()
	if err != nil {
		t.Fatal(err)
	}
	if got := shape(m.Tree, invert(id)); got != "U,B" {
		t.Errorf("tree = %s, want U,B", got)
	}
	for _, name := range []string{"A1", "A1a", "A2"} {
		if nodeFileExists(t, dir, id[name]) {
			t.Errorf("node file of %s still exists", name)
		}
	}
	if !nodeFileExists(t, dir, id["U"]) {
		t.Error("node file of U was removed")
	}
	if got := m.Compositions[0].Selection; got.Strategy != workspace.StrategyAll || len(got.NodeIDs) != 0 {
		t.Errorf("default composition changed: %+v", got)
	}
	if got, want := m.Compositions[1].Selection.NodeIDs, []string{id["U"], id["B"]}; !slices.Equal(got, want) {
		t.Errorf("explicit nodeIds = %v, want %v", got, want)
	}
	if got := m.Compositions[2].Selection.NodeIDs; len(got) != 0 {
		t.Errorf("only-a nodeIds = %v, want []", got)
	}
	assertDiskMatchesMemory(t, s, dir)

	// The project still opens: the manifest names no missing node file.
	s2 := NewService(nil, nil)
	t.Cleanup(func() { _ = s2.Close() })
	if _, err := s2.Open(dir); err != nil {
		t.Fatalf("Open after DeleteNode: %v", err)
	}
}

func TestService_DeleteNode_LeafAndGroup(t *testing.T) {
	t.Parallel()
	s, dir, id := moveFixture(t)
	if _, err := s.DeleteNode(id["A1a"]); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteNode(id["B"]); err != nil {
		t.Fatal(err)
	}
	// The first content node may go while others remain.
	if _, err := s.DeleteNode(id["U"]); err != nil {
		t.Fatal(err)
	}
	m, _ := s.Active()
	if got := shape(m.Tree, invert(id)); got != "A(A1,A2)" {
		t.Errorf("tree = %s, want A(A1,A2)", got)
	}
	if nodeFileExists(t, dir, id["A1a"]) || nodeFileExists(t, dir, id["U"]) {
		t.Error("a deleted node file still exists")
	}
	assertDiskMatchesMemory(t, s, dir)
}

func TestService_DeleteNode_FileAlreadyGoneIsNotAnError(t *testing.T) {
	t.Parallel()
	s, dir, id := moveFixture(t)
	if err := os.Remove(filepath.Join(dir, nodesDir, id["A2"]+nodeFileSuffix)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeleteNode(id["A2"]); err != nil {
		t.Fatalf("DeleteNode: %v", err)
	}
	assertDiskMatchesMemory(t, s, dir)
}

func TestService_DeleteNode_LastNodeProtected(t *testing.T) {
	t.Parallel()

	t.Run("only content node", func(t *testing.T) {
		t.Parallel()
		s, dir, m0 := createProject(t)
		data, m := snapshot(t, s, dir)
		files := listTree(t, dir)
		_, err := s.DeleteNode(m0.Tree[0].ID)
		if !errors.Is(err, ErrLastNodeProtected) {
			t.Fatalf("err = %v, want ErrLastNodeProtected", err)
		}
		if errors.Is(err, ast.ErrValidationFailed) {
			t.Error("ErrLastNodeProtected must not wrap ErrValidationFailed")
		}
		assertUnchanged(t, s, dir, data, m)
		if got := listTree(t, dir); !slices.Equal(got, files) {
			t.Errorf("files changed:\ngot:  %v\nwant: %v", got, files)
		}
	})

	t.Run("subtree holding every content node", func(t *testing.T) {
		t.Parallel()
		s, dir, id := moveFixture(t)
		if _, err := s.DeleteNode(id["U"]); err != nil {
			t.Fatal(err)
		}
		data, m := snapshot(t, s, dir)
		files := listTree(t, dir)
		if _, err := s.DeleteNode(id["A"]); !errors.Is(err, ErrLastNodeProtected) {
			t.Fatalf("err = %v, want ErrLastNodeProtected", err)
		}
		assertUnchanged(t, s, dir, data, m)
		if got := listTree(t, dir); !slices.Equal(got, files) {
			t.Errorf("files changed:\ngot:  %v\nwant: %v", got, files)
		}
	})
}

func TestService_DeleteNode_Errors(t *testing.T) {
	t.Parallel()

	t.Run("unknown node", func(t *testing.T) {
		t.Parallel()
		s, dir, _ := createProject(t)
		data, m := snapshot(t, s, dir)
		if _, err := s.DeleteNode("01JZZZZZZZZZZZZZZZZZZZZZZZ"); !errors.Is(err, ErrNodeNotFound) {
			t.Fatalf("err = %v, want ErrNodeNotFound", err)
		}
		assertUnchanged(t, s, dir, data, m)
	})

	t.Run("manifest write fails keeps the node files", func(t *testing.T) {
		t.Parallel()
		if runtime.GOOS == "windows" || os.Geteuid() == 0 {
			t.Skip("needs POSIX permissions enforced for a non-root user")
		}
		s, dir, id := moveFixture(t)
		data, m := snapshot(t, s, dir)
		if err := os.Chmod(dir, 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
		if _, err := s.DeleteNode(id["A"]); err == nil {
			t.Fatal("DeleteNode succeeded with a read-only project root")
		}
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		assertUnchanged(t, s, dir, data, m)
		for _, name := range []string{"A1", "A1a", "A2"} {
			if !nodeFileExists(t, dir, id[name]) {
				t.Errorf("node file of %s was removed", name)
			}
		}
	})

	t.Run("no project open", func(t *testing.T) {
		t.Parallel()
		s := NewService(nil, nil)
		if _, err := s.DeleteNode("01JZZZZZZZZZZZZZZZZZZZZZZZ"); !errors.Is(err, ErrProjectNotOpen) {
			t.Errorf("DeleteNode: err = %v, want ErrProjectNotOpen", err)
		}
		if _, err := s.UpdateNodeMetadata("01JZZZZZZZZZZZZZZZZZZZZZZZ", "", false, nil); !errors.Is(err, ErrProjectNotOpen) {
			t.Errorf("UpdateNodeMetadata: err = %v, want ErrProjectNotOpen", err)
		}
	})
}

// invert turns a name->id map into id->name.
func invert(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[v] = k
	}
	return out
}
