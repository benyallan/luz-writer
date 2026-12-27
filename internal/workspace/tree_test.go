package workspace

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"sync"
	"testing"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	"github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/platform/ids"
)

// presetIDs returns the ids in next first, then ids from a real generator.
type presetIDs struct {
	mu   sync.Mutex
	next []string
	real ids.Generator
}

func (g *presetIDs) New() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.next) > 0 {
		id := g.next[0]
		g.next = g.next[1:]
		return id
	}
	return g.real.New()
}

// mustCreate calls CreateNode and fails the test on error.
func mustCreate(t *testing.T, s *Service, parentID, title string, hasContent bool) *workspace.NodeItem {
	t.Helper()
	n, _, err := s.CreateNode(CreateNodeRequest{ParentID: parentID, Title: title, Role: "chapter", HasContent: hasContent})
	if err != nil {
		t.Fatalf("CreateNode(%q, %q): %v", parentID, title, err)
	}
	return n
}

// assertDiskMatchesMemory checks that project.luz.json holds the in-memory manifest.
func assertDiskMatchesMemory(t *testing.T, s *Service, dir string) {
	t.Helper()
	active, err := s.Active()
	if err != nil {
		t.Fatal(err)
	}
	disk := readManifest(t, filepath.Join(dir, manifestFile))
	if !reflect.DeepEqual(&disk, active) {
		t.Fatalf("manifest on disk differs from memory:\ndisk:   %+v\nmemory: %+v", disk.Tree, active.Tree)
	}
}

// snapshot returns the manifest bytes on disk and a copy of the in-memory manifest.
func snapshot(t *testing.T, s *Service, dir string) ([]byte, *workspace.ProjectManifest) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, manifestFile))
	if err != nil {
		t.Fatal(err)
	}
	m, err := s.Active()
	if err != nil {
		t.Fatal(err)
	}
	return data, m
}

// assertUnchanged checks that the disk and memory still hold the snapshot.
func assertUnchanged(t *testing.T, s *Service, dir string, data []byte, m *workspace.ProjectManifest) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(dir, manifestFile))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, data) {
		t.Error("project.luz.json changed on disk")
	}
	active, err := s.Active()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(active, m) {
		t.Errorf("in-memory manifest changed:\ngot:  %+v\nwant: %+v", active.Tree, m.Tree)
	}
}

// ids of a tree level, in order.
func idsOf(nodes []workspace.NodeItem) []string {
	out := make([]string, len(nodes))
	for i, n := range nodes {
		out[i] = n.ID
	}
	return out
}

func nodeFileExists(t *testing.T, dir, id string) bool {
	t.Helper()
	_, err := os.Stat(filepath.Join(dir, nodesDir, id+nodeFileSuffix))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return err == nil
}

// --- CreateNode -------------------------------------------------------------

func TestService_CreateNode_AtRootAppendsLastWithoutFile(t *testing.T) {
	t.Parallel()
	s, dir, m := createProject(t)

	n, _, err := s.CreateNode(CreateNodeRequest{Title: "Part One", Role: "section"})
	if err != nil {
		t.Fatal(err)
	}
	if !ids.IsValid(n.ID) {
		t.Errorf("id %q is not a ULID", n.ID)
	}
	if n.Title != "Part One" || n.Slug != "part-one" || n.Role != "section" || n.HasContent {
		t.Errorf("node = %+v", n)
	}
	if n.Children == nil || len(n.Children) != 0 {
		t.Errorf("children = %#v, want empty non-nil", n.Children)
	}
	if nodeFileExists(t, dir, n.ID) {
		t.Error("a logical group must not get a node file")
	}

	active, _ := s.Active()
	if got, want := idsOf(active.Tree), []string{m.Tree[0].ID, n.ID}; !slices.Equal(got, want) {
		t.Errorf("root ids = %v, want %v", got, want)
	}
	assertDiskMatchesMemory(t, s, dir)

	// The returned node is a copy.
	n.Title = "changed"
	active, _ = s.Active()
	if active.Tree[1].Title != "Part One" {
		t.Error("the returned node shares memory with the manifest")
	}
}

func TestService_CreateNode_NestedWithContentWritesFile(t *testing.T) {
	t.Parallel()
	s, dir, _ := createProject(t)

	part := mustCreate(t, s, "", "Part", false)
	ch1 := mustCreate(t, s, part.ID, "Chapter 1", true)
	ch2 := mustCreate(t, s, part.ID, "Chapter 2", true)
	sec := mustCreate(t, s, ch1.ID, "Section", true)

	for _, id := range []string{ch1.ID, ch2.ID, sec.ID} {
		if !nodeFileExists(t, dir, id) {
			t.Errorf("node file of %s missing", id)
		}
		doc, err := s.Docs().Load(id)
		if err != nil {
			t.Fatalf("Load(%s): %v", id, err)
		}
		if doc.NodeID != id {
			t.Errorf("doc nodeId = %q, want %q", doc.NodeID, id)
		}
	}

	active, _ := s.Active()
	got := active.Tree[1]
	if got.ID != part.ID || !slices.Equal(idsOf(got.Children), []string{ch1.ID, ch2.ID}) {
		t.Errorf("part children = %v", idsOf(got.Children))
	}
	if !slices.Equal(idsOf(got.Children[0].Children), []string{sec.ID}) {
		t.Errorf("chapter 1 children = %v", idsOf(got.Children[0].Children))
	}
	assertDiskMatchesMemory(t, s, dir)

	// The project re-opens with the new nodes.
	s2 := NewService(nil, nil)
	t.Cleanup(func() { _ = s2.Close() })
	if _, err := s2.Open(dir); err != nil {
		t.Fatalf("re-open: %v", err)
	}
}

func TestService_CreateNode_SlugsAreUniqueProjectWide(t *testing.T) {
	t.Parallel()
	s, dir, m := createProject(t) // the first node is "Untitled", slug "untitled"

	if m.Tree[0].Slug != "untitled" {
		t.Fatalf("first node slug = %q", m.Tree[0].Slug)
	}
	a := mustCreate(t, s, "", "Untitled", false)
	b := mustCreate(t, s, a.ID, "Untitled", true) // nested: still project-wide
	c := mustCreate(t, s, "", "Ünτitled!", false)
	d := mustCreate(t, s, "", "", false) // empty title falls back to "untitled"

	for n, want := range map[*workspace.NodeItem]string{a: "untitled-2", b: "untitled-3", d: "untitled-4"} {
		if n.Slug != want {
			t.Errorf("slug of %q = %q, want %q", n.Title, n.Slug, want)
		}
	}
	if c.Slug == "" || c.Slug == "untitled" || c.Slug == a.Slug || c.Slug == b.Slug {
		t.Errorf("slug %q collides", c.Slug)
	}
	assertDiskMatchesMemory(t, s, dir)
}

func TestService_CreateNode_Errors(t *testing.T) {
	t.Parallel()

	t.Run("unknown parent", func(t *testing.T) {
		t.Parallel()
		s, dir, _ := createProject(t)
		data, m := snapshot(t, s, dir)

		_, _, err := s.CreateNode(CreateNodeRequest{ParentID: "01JZZZZZZZZZZZZZZZZZZZZZZZ", Title: "X", HasContent: true})
		if !errors.Is(err, ErrNodeNotFound) || !errors.Is(err, ast.ErrValidationFailed) {
			t.Fatalf("err = %v, want ErrNodeNotFound wrapping ErrValidationFailed", err)
		}
		assertUnchanged(t, s, dir, data, m)
		if entries, _ := os.ReadDir(filepath.Join(dir, nodesDir)); len(entries) != 1 {
			t.Errorf("nodes/ holds %d files, want 1", len(entries))
		}
	})

	t.Run("unknown role", func(t *testing.T) {
		t.Parallel()
		s, dir, _ := createProject(t)
		data, m := snapshot(t, s, dir)

		for _, role := range []string{"org.example.poem", "Chapter", "part"} {
			_, _, err := s.CreateNode(CreateNodeRequest{Title: "X", Role: role, HasContent: true})
			if !errors.Is(err, ErrUnknownRole) || !errors.Is(err, ast.ErrValidationFailed) {
				t.Errorf("role %q: err = %v, want ErrUnknownRole wrapping ErrValidationFailed", role, err)
			}
		}
		assertUnchanged(t, s, dir, data, m)
		if entries, _ := os.ReadDir(filepath.Join(dir, nodesDir)); len(entries) != 1 {
			t.Errorf("nodes/ holds %d files, want 1", len(entries))
		}
	})

	t.Run("plugin role from the service catalog", func(t *testing.T) {
		t.Parallel()
		s := NewService(nil, customRoles{})
		dir := filepath.Join(t.TempDir(), "book")
		t.Cleanup(func() { _ = s.Close() }) // after TempDir, so it runs first: Windows keeps a folder in use
		if _, err := s.Create(dir, "Book", ""); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.CreateNode(CreateNodeRequest{Title: "X", Role: "org.example.poem"}); err != nil {
			t.Errorf("a role of the catalog was refused: %v", err)
		}
	})

	t.Run("orphan node file with the new id", func(t *testing.T) {
		t.Parallel()
		gen := &presetIDs{real: ids.NewGenerator(nil)}
		s := NewService(gen, nil)
		dir := filepath.Join(t.TempDir(), "book")
		t.Cleanup(func() { _ = s.Close() }) // after TempDir, so it runs first: Windows keeps a folder in use
		if _, err := s.Create(dir, "Book", ""); err != nil {
			t.Fatal(err)
		}
		orphan := gen.real.New()
		writeEmptyNode(t, dir, orphan)
		orphanData, err := os.ReadFile(filepath.Join(dir, nodesDir, orphan+nodeFileSuffix))
		if err != nil {
			t.Fatal(err)
		}
		gen.mu.Lock()
		gen.next = []string{orphan}
		gen.mu.Unlock()
		data, m := snapshot(t, s, dir)

		_, _, err = s.CreateNode(CreateNodeRequest{Title: "Chapter", HasContent: true})
		if !errors.Is(err, ErrNodeFileExists) {
			t.Fatalf("err = %v, want ErrNodeFileExists", err)
		}
		assertUnchanged(t, s, dir, data, m)
		got, err := os.ReadFile(filepath.Join(dir, nodesDir, orphan+nodeFileSuffix))
		if err != nil || !bytes.Equal(got, orphanData) {
			t.Errorf("the orphan file was changed or removed (err %v)", err)
		}
	})

	t.Run("manifest write fails removes the new node file", func(t *testing.T) {
		t.Parallel()
		if runtime.GOOS == "windows" || os.Geteuid() == 0 {
			t.Skip("needs POSIX permissions enforced for a non-root user")
		}
		s, dir, _ := createProject(t)
		data, m := snapshot(t, s, dir)

		// A read-only project root makes the atomic manifest rename fail; nodes/ stays writable.
		if err := os.Chmod(dir, 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

		_, _, err := s.CreateNode(CreateNodeRequest{Title: "Chapter", HasContent: true})
		if err == nil {
			t.Fatal("CreateNode succeeded with a read-only project root")
		}
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		assertUnchanged(t, s, dir, data, m)
		entries, err := os.ReadDir(filepath.Join(dir, nodesDir))
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 1 || entries[0].Name() != m.Tree[0].ID+nodeFileSuffix {
			t.Errorf("nodes/ = %v, want only the first node's file", entries)
		}
	})

	t.Run("no project open", func(t *testing.T) {
		t.Parallel()
		s := NewService(nil, nil)
		if _, _, err := s.CreateNode(CreateNodeRequest{Title: "X"}); !errors.Is(err, ErrProjectNotOpen) {
			t.Errorf("CreateNode: err = %v, want ErrProjectNotOpen", err)
		}
		if _, err := s.RenameNode("01JZZZZZZZZZZZZZZZZZZZZZZZ", "X"); !errors.Is(err, ErrProjectNotOpen) {
			t.Errorf("RenameNode: err = %v, want ErrProjectNotOpen", err)
		}
		if _, err := s.MoveNode("01JZZZZZZZZZZZZZZZZZZZZZZZ", "", 0); !errors.Is(err, ErrProjectNotOpen) {
			t.Errorf("MoveNode: err = %v, want ErrProjectNotOpen", err)
		}
	})
}

// --- RenameNode -------------------------------------------------------------

func TestService_RenameNode_ChangesTitleOnly(t *testing.T) {
	t.Parallel()
	s, dir, m := createProject(t)
	part := mustCreate(t, s, "", "Part", false)
	ch := mustCreate(t, s, part.ID, "Chapter", true)
	before := listTree(t, dir)
	docBefore, err := os.ReadFile(filepath.Join(dir, nodesDir, ch.ID+nodeFileSuffix))
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct{ id, title string }{
		{ch.ID, "A Brand New Name"},
		{part.ID, "Renamed Part"},
		{m.Tree[0].ID, "Prologue"},
	} {
		if _, err := s.RenameNode(tc.id, tc.title); err != nil {
			t.Fatalf("RenameNode(%s): %v", tc.id, err)
		}
	}

	active, _ := s.Active()
	checks := []struct {
		got        workspace.NodeItem
		title, slg string
	}{
		{active.Tree[0], "Prologue", "untitled"},
		{active.Tree[1], "Renamed Part", "part"},
		{active.Tree[1].Children[0], "A Brand New Name", "chapter"},
	}
	for _, c := range checks {
		if c.got.Title != c.title || c.got.Slug != c.slg {
			t.Errorf("node %s: title %q slug %q, want %q %q", c.got.ID, c.got.Title, c.got.Slug, c.title, c.slg)
		}
	}
	if after := listTree(t, dir); !slices.Equal(after, before) {
		t.Errorf("files changed:\nbefore %v\nafter  %v", before, after)
	}
	docAfter, err := os.ReadFile(filepath.Join(dir, nodesDir, ch.ID+nodeFileSuffix))
	if err != nil || !bytes.Equal(docAfter, docBefore) {
		t.Errorf("node file changed (err %v)", err)
	}
	assertDiskMatchesMemory(t, s, dir)
}

func TestService_RenameNode_UnknownNode(t *testing.T) {
	t.Parallel()
	s, dir, _ := createProject(t)
	data, m := snapshot(t, s, dir)

	_, err := s.RenameNode("01JZZZZZZZZZZZZZZZZZZZZZZZ", "X")
	if !errors.Is(err, ErrNodeNotFound) {
		t.Fatalf("err = %v, want ErrNodeNotFound", err)
	}
	assertUnchanged(t, s, dir, data, m)
}

// --- MoveNode ---------------------------------------------------------------

// moveFixture builds this tree and returns the service, dir and ids by name:
//
//	U (first node, content)
//	A
//	  A1 (content)
//	    A1a (content)
//	  A2 (content)
//	B
func moveFixture(t *testing.T) (*Service, string, map[string]string) {
	t.Helper()
	s, dir, m := createProject(t)
	id := map[string]string{"U": m.Tree[0].ID}
	id["A"] = mustCreate(t, s, "", "A", false).ID
	id["A1"] = mustCreate(t, s, id["A"], "A1", true).ID
	id["A1a"] = mustCreate(t, s, id["A1"], "A1a", true).ID
	id["A2"] = mustCreate(t, s, id["A"], "A2", true).ID
	id["B"] = mustCreate(t, s, "", "B", false).ID
	return s, dir, id
}

// shape renders the tree as "U,A(A1(A1a),A2),B" with names instead of ids.
func shape(nodes []workspace.NodeItem, names map[string]string) string {
	out := ""
	for i, n := range nodes {
		if i > 0 {
			out += ","
		}
		out += names[n.ID]
		if len(n.Children) > 0 {
			out += "(" + shape(n.Children, names) + ")"
		}
	}
	return out
}

func TestService_MoveNode(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		node   string
		parent string // name, "" = root
		index  int
		want   string
	}{
		{"to root first", "A2", "", 0, "A2,U,A(A1(A1a)),B"},
		{"to root middle", "A1a", "", 2, "U,A(A1,A2),A1a,B"},
		{"to root index past end clamps to last", "A1", "", 99, "U,A(A2),B,A1(A1a)"},
		{"negative index clamps to first", "B", "A", -5, "U,A(B,A1(A1a),A2)"},
		{"into another parent with its subtree", "A1", "B", 0, "U,A(A2),B(A1(A1a))"},
		{"reorder within the same parent", "A1", "A", 1, "U,A(A2,A1(A1a)),B"},
		{"same position is a no-op shape", "A2", "A", 1, "U,A(A1(A1a),A2),B"},
		{"reorder roots", "U", "", 2, "A(A1(A1a),A2),B,U"},
		{"into a deeper node", "B", "A1a", 0, "U,A(A1(A1a(B)),A2)"},
		{"up to grandparent", "A1a", "A", 0, "U,A(A1a,A1,A2),B"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, dir, id := moveFixture(t)
			names := map[string]string{}
			for k, v := range id {
				names[v] = k
			}
			before := listTree(t, dir)
			parent := ""
			if tc.parent != "" {
				parent = id[tc.parent]
			}
			if _, err := s.MoveNode(id[tc.node], parent, tc.index); err != nil {
				t.Fatalf("MoveNode: %v", err)
			}
			active, _ := s.Active()
			if got := shape(active.Tree, names); got != tc.want {
				t.Errorf("tree = %s, want %s", got, tc.want)
			}
			assertDiskMatchesMemory(t, s, dir)
			if after := listTree(t, dir); !slices.Equal(after, before) {
				t.Errorf("files changed:\nbefore %v\nafter  %v", before, after)
			}
		})
	}
}

func TestService_MoveNode_Errors(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		node    string
		parent  string
		wantErr error
	}{
		{"into itself", "A", "A", ErrInvalidMove},
		{"into own child", "A", "A1", ErrInvalidMove},
		{"into own grandchild", "A", "A1a", ErrInvalidMove},
		{"leaf into itself", "A1a", "A1a", ErrInvalidMove},
		{"unknown node", "?", "", ErrNodeNotFound},
		{"unknown parent", "A1", "?", ErrNodeNotFound},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, dir, id := moveFixture(t)
			id["?"] = "01JZZZZZZZZZZZZZZZZZZZZZZZ"
			data, m := snapshot(t, s, dir)

			_, err := s.MoveNode(id[tc.node], id[tc.parent], 0)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			if !errors.Is(err, ast.ErrValidationFailed) {
				t.Errorf("err = %v does not wrap ast.ErrValidationFailed", err)
			}
			assertUnchanged(t, s, dir, data, m)
		})
	}
}

func TestService_MoveNode_KeepsNodeFields(t *testing.T) {
	t.Parallel()
	s, dir, id := moveFixture(t)

	// Give A1 pluginData and the exclude flag straight in memory and on disk, then move it.
	s.mu.Lock()
	path, _ := findNode(s.manifest.Tree, id["A1"])
	n := nodeAt(s.manifest.Tree, path)
	n.ExcludeFromDefaultBuild = true
	n.PluginData = workspace.PluginDataMap{"com.example.x": {"k": []any{"v", json.Number("1")}}}
	if err := s.saveManifestLocked(); err != nil {
		s.mu.Unlock()
		t.Fatal(err)
	}
	s.mu.Unlock()
	before, _ := s.Active()
	path, _ = findNode(before.Tree, id["A1"])
	want := *nodeAt(before.Tree, path)

	if _, err := s.MoveNode(id["A1"], id["B"], 0); err != nil {
		t.Fatal(err)
	}
	after, _ := s.Active()
	path, _ = findNode(after.Tree, id["A1"])
	if got := *nodeAt(after.Tree, path); !reflect.DeepEqual(got, want) {
		t.Errorf("moved node = %+v, want %+v", got, want)
	}
	assertDiskMatchesMemory(t, s, dir)
}

// --- findNode ---------------------------------------------------------------

func TestFindNode(t *testing.T) {
	t.Parallel()
	tree := []workspace.NodeItem{
		{ID: "a"},
		{ID: "b", Children: []workspace.NodeItem{
			{ID: "b0"},
			{ID: "b1", Children: []workspace.NodeItem{{ID: "b1x"}}},
		}},
	}
	tests := []struct {
		id   string
		want []int
		ok   bool
	}{
		{"a", []int{0}, true},
		{"b", []int{1}, true},
		{"b0", []int{1, 0}, true},
		{"b1x", []int{1, 1, 0}, true},
		{"zz", nil, false},
		{"", nil, false},
	}
	for _, tc := range tests {
		got, ok := findNode(tree, tc.id)
		if ok != tc.ok || !slices.Equal(got, tc.want) {
			t.Errorf("findNode(%q) = %v, %v; want %v, %v", tc.id, got, ok, tc.want, tc.ok)
		}
	}
	if _, ok := findNode(nil, "a"); ok {
		t.Error("findNode(nil) found a node")
	}
}

// --- concurrency ------------------------------------------------------------

func TestService_TreeOps_Concurrent(t *testing.T) {
	t.Parallel()
	s, dir, m := createProject(t)
	const writers = 25

	var wg sync.WaitGroup
	errs := make(chan error, writers*2)
	for i := range writers {
		wg.Add(2)
		go func() {
			defer wg.Done()
			n, _, err := s.CreateNode(CreateNodeRequest{Title: "Chapter", HasContent: i%2 == 0})
			if err != nil {
				errs <- err
				return
			}
			if _, err := s.RenameNode(n.ID, fmt.Sprintf("Chapter %d", i)); err != nil {
				errs <- err
				return
			}
			if _, err := s.MoveNode(n.ID, "", 0); err != nil {
				errs <- err
			}
		}()
		go func() {
			defer wg.Done()
			if _, err := s.Active(); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}

	active, _ := s.Active()
	if len(active.Tree) != writers+1 {
		t.Fatalf("root has %d nodes, want %d", len(active.Tree), writers+1)
	}
	if active.Tree[writers].ID != m.Tree[0].ID {
		t.Error("the first node is not last after every new node moved to index 0")
	}
	slugs := takenSlugs(active.Tree)
	if len(slugs) != writers+1 {
		t.Errorf("%d distinct slugs, want %d", len(slugs), writers+1)
	}
	assertDiskMatchesMemory(t, s, dir)
}

// Every manifest mutation returns the manifest it wrote, as a deep copy (LW-196).
func TestMutationsReturnTheSavedManifest(t *testing.T) {
	t.Parallel()
	s, _, m0 := createProject(t)
	first := m0.Tree[0].ID

	check := func(name string, got *workspace.ProjectManifest, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		active, _ := s.Active()
		if !reflect.DeepEqual(got, active) {
			t.Fatalf("%s returned %+v, want the active manifest %+v", name, got, active)
		}
		got.Title = "changed by the caller"
		if again, _ := s.Active(); again.Title == got.Title {
			t.Fatalf("%s returned the stored manifest, not a copy", name)
		}
	}

	n, m, err := s.CreateNode(CreateNodeRequest{Title: "Two", HasContent: true})
	check("CreateNode", m, err)
	if len(m.Tree) != 2 || m.Tree[1].ID != n.ID {
		t.Fatalf("CreateNode manifest tree = %+v", m.Tree)
	}
	m, err = s.RenameNode(n.ID, "Dois")
	check("RenameNode", m, err)
	m, err = s.MoveNode(n.ID, "", 0)
	check("MoveNode", m, err)
	m, err = s.UpdateNodeMetadata(n.ID, "", true, nil)
	check("UpdateNodeMetadata", m, err)
	m, err = s.SaveCompositions([]workspace.BuildComposition{})
	check("SaveCompositions", m, err)
	m, err = s.DeleteNode(first)
	check("DeleteNode", m, err)
	if len(m.Tree) != 1 || m.Tree[0].Title != "Dois" {
		t.Fatalf("DeleteNode manifest tree = %+v", m.Tree)
	}
}

// LW-250: moving a listed node inside another listed node drops the nested id from the explicit
// selection (the ancestor already includes it) instead of failing validation.
func TestService_MoveNode_DropsNestedSelectionIDs(t *testing.T) {
	t.Parallel()
	s, _, id := moveFixture(t)
	active, _ := s.Active()
	comps := append(active.Compositions, workspace.BuildComposition{
		ID: ids.New(), Name: "Two", Mode: workspace.ModeSplitPerNode,
		Selection: workspace.CompositionSelection{Strategy: workspace.StrategyExplicit, NodeIDs: []string{id["B"], id["A"], id["U"]}},
	})
	if _, err := s.SaveCompositions(comps); err != nil {
		t.Fatal(err)
	}
	m, err := s.MoveNode(id["B"], id["A1"], 0)
	if err != nil {
		t.Fatalf("MoveNode: %v", err)
	}
	if got := m.Compositions[len(m.Compositions)-1].Selection.NodeIDs; !slices.Equal(got, []string{id["A"], id["U"]}) {
		t.Errorf("nodeIds = %v, want [A U]", got)
	}
}
