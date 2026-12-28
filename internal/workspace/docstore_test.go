package workspace

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	"github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/platform/fsutil"
)

const (
	dsNodeA = "01JD000000000000000000DS0A"
	dsNodeB = "01JD000000000000000000DS0B"
)

func newTestDocStore(t *testing.T, roles ast.RoleCatalog) (*DocStore, *NodeLockRegistry, string) {
	t.Helper()
	root := t.TempDir()
	fsys, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fsys.Close() })
	locks := NewNodeLockRegistry()
	return NewDocStore(fsys, locks, roles), locks, root
}

func dsNodeFile(root, id string) string {
	return filepath.Join(root, "nodes", id+".ast.json")
}

// docWithText returns a valid document for id with one paragraph holding text.
func docWithText(id, text string) ast.NodeDocument {
	doc := ast.NewEmptyDocument(id)
	doc.Doc.Content = []ast.Node{{
		Type:    ast.NodeParagraph,
		Content: []ast.Node{{Type: ast.NodeText, Text: text}},
	}}
	return doc
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return data
}

func TestDocStore_CreateThenLoadReturnsEmptyDocument(t *testing.T) {
	t.Parallel()
	s, _, root := newTestDocStore(t, nil)

	if err := s.Create(dsNodeA); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := os.Stat(dsNodeFile(root, dsNodeA)); err != nil {
		t.Fatalf("node file not at nodes/<id>.ast.json: %v", err)
	}
	got, err := s.Load(dsNodeA)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if want := ast.NewEmptyDocument(dsNodeA); !reflect.DeepEqual(got, want) {
		t.Fatalf("Load after Create = %+v, want %+v", got, want)
	}
	if r := s.Revision(dsNodeA); r != 0 {
		t.Fatalf("Revision after Create = %d, want 0", r)
	}
}

func TestDocStore_CreateRefusesExistingFile(t *testing.T) {
	t.Parallel()
	s, _, root := newTestDocStore(t, nil)

	if _, err := s.Save(docWithText(dsNodeA, "keep me")); err != nil {
		t.Fatalf("Save: %v", err)
	}
	before := readFile(t, dsNodeFile(root, dsNodeA))

	err := s.Create(dsNodeA)
	if !errors.Is(err, ErrNodeFileExists) || !errors.Is(err, fs.ErrExist) {
		t.Fatalf("Create on existing file: err = %v, want ErrNodeFileExists", err)
	}
	if after := readFile(t, dsNodeFile(root, dsNodeA)); !bytes.Equal(before, after) {
		t.Fatal("Create overwrote an existing document")
	}
}

func TestDocStore_SaveLoadRoundTripAndRevisions(t *testing.T) {
	t.Parallel()
	s, _, root := newTestDocStore(t, nil)

	doc := docWithText(dsNodeA, `100% <sure> & "quoted"`)
	doc.PluginData = workspace.PluginDataMap{"com.example.unknown": {"n": json.Number("9007199254740991"), "big": "12345678901234567890", "keep": []any{json.Number("1"), "two"}}}
	doc.Doc.Content[0].Attrs = map[string]any{
		"role":       "chapter",
		"pluginData": map[string]any{"org.example.p": map[string]any{"x": json.Number("-9007199254740991")}},
	}

	for want := uint64(1); want <= 3; want++ {
		rev, err := s.Save(doc)
		if err != nil {
			t.Fatalf("Save #%d: %v", want, err)
		}
		if rev != want {
			t.Fatalf("Save #%d returned revision %d", want, rev)
		}
		if got := s.Revision(dsNodeA); got != want {
			t.Fatalf("Revision after save #%d = %d", want, got)
		}
	}
	if got := s.Revision(dsNodeB); got != 0 {
		t.Fatalf("Revision of an untouched node = %d, want 0", got)
	}

	got, err := s.Load(dsNodeA)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	wantJSON, _ := json.Marshal(doc)
	gotJSON, _ := json.Marshal(got)
	if !bytes.Equal(gotJSON, wantJSON) {
		t.Fatalf("round trip changed the document\n got: %s\nwant: %s", gotJSON, wantJSON)
	}

	// A second save of the loaded document is byte-identical on disk (determinism).
	first := readFile(t, dsNodeFile(root, dsNodeA))
	if _, err := s.Save(got); err != nil {
		t.Fatalf("re-Save: %v", err)
	}
	if second := readFile(t, dsNodeFile(root, dsNodeA)); !bytes.Equal(first, second) {
		t.Fatalf("re-saving a loaded document changed the file\nfirst:  %s\nsecond: %s", first, second)
	}
}

func TestDocStore_SaveRejectsInvalidDocumentAndLeavesFileUntouched(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		mutate func(*ast.NodeDocument)
	}{
		{"unknown node type", func(d *ast.NodeDocument) { d.Doc.Content = append(d.Doc.Content, ast.Node{Type: "script"}) }},
		{"unknown block role", func(d *ast.NodeDocument) {
			d.Doc.Content[0].Attrs = map[string]any{"role": "org.example.unregistered"}
		}},
		{"root is not doc", func(d *ast.NodeDocument) { d.Doc.Type = ast.NodeParagraph }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, _, root := newTestDocStore(t, nil)
			if _, err := s.Save(docWithText(dsNodeA, "original")); err != nil {
				t.Fatalf("Save valid: %v", err)
			}
			before := readFile(t, dsNodeFile(root, dsNodeA))

			bad := docWithText(dsNodeA, "replacement")
			tc.mutate(&bad)
			rev, err := s.Save(bad)
			if !errors.Is(err, ast.ErrValidationFailed) {
				t.Fatalf("Save invalid: err = %v, want ErrValidationFailed", err)
			}
			if rev != 0 {
				t.Fatalf("Save invalid returned revision %d, want 0", rev)
			}
			if after := readFile(t, dsNodeFile(root, dsNodeA)); !bytes.Equal(before, after) {
				t.Fatal("invalid save modified the file")
			}
			if r := s.Revision(dsNodeA); r != 1 {
				t.Fatalf("Revision after rejected save = %d, want 1", r)
			}
			assertNoTempFiles(t, root)
		})
	}
}

func TestDocStore_SaveUsesInjectedRoleCatalog(t *testing.T) {
	t.Parallel()
	doc := docWithText(dsNodeA, "x")
	doc.Doc.Content[0].Attrs = map[string]any{"role": "org.example.scripture"}

	core, _, _ := newTestDocStore(t, ast.CoreRoles{})
	if _, err := core.Save(doc); !errors.Is(err, ast.ErrValidationFailed) {
		t.Fatalf("core catalog accepted a plugin role: err = %v", err)
	}
	withPlugin, _, _ := newTestDocStore(t, extraRoles{block: "org.example.scripture"})
	if _, err := withPlugin.Save(doc); err != nil {
		t.Fatalf("catalog with plugin role rejected it: %v", err)
	}
}

type extraRoles struct{ block string }

func (r extraRoles) IsBlockRole(s string) bool { return s == r.block || ast.CoreRoles{}.IsBlockRole(s) }
func (extraRoles) IsSpanRole(string) bool      { return false }

func TestDocStore_RejectsInvalidNodeIDs(t *testing.T) {
	t.Parallel()

	badIDs := []string{
		"",
		"../evil",
		"../../etc/passwd",
		"/etc/passwd",
		`..\evil`,
		"nodes/01JD000000000000000000DS0A",
		"01JD000000000000000000DS0A/../../x",
		"01jd000000000000000000ds0a", // lowercase is not canonical
		"01JD000000000000000000DS0",  // 25 chars
		"01JD000000000000000000DS0AA",
		"81JD000000000000000000DS0A", // overflows 128 bits
		"01JD000000000000000000DS0I", // I is not Crockford
	}
	for _, id := range badIDs {
		t.Run(fmt.Sprintf("%q", id), func(t *testing.T) {
			t.Parallel()
			s, _, root := newTestDocStore(t, nil)

			check := func(op string, err error) {
				t.Helper()
				if !errors.Is(err, ErrInvalidNodeID) || !errors.Is(err, fsutil.ErrPathTraversal) {
					t.Fatalf("%s(%q): err = %v, want ErrInvalidNodeID wrapping ErrPathTraversal", op, id, err)
				}
			}
			_, err := s.Load(id)
			check("Load", err)
			_, err = s.Save(docWithText(id, "x"))
			check("Save", err)
			check("Create", s.Create(id))
			check("Delete", s.Delete(id))

			entries, err := os.ReadDir(root)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Fatalf("rejected id %q still wrote %d entries under root", id, len(entries))
			}
		})
	}
}

func TestDocStore_SaveRefusesNodesSymlinkOutsideRoot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	t.Parallel()
	s, _, root := newTestDocStore(t, nil)
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "nodes")); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	if _, err := s.Save(docWithText(dsNodeA, "x")); !errors.Is(err, fsutil.ErrPathTraversal) {
		t.Fatalf("Save through escaping symlink: err = %v, want ErrPathTraversal", err)
	}
	if err := s.Create(dsNodeA); !errors.Is(err, fsutil.ErrPathTraversal) {
		t.Fatalf("Create through escaping symlink: err = %v, want ErrPathTraversal", err)
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Fatalf("wrote %d entries outside the project root", len(entries))
	}
}

// LW-142: nodes/ may be replaced by a symlink while the project is open; nothing reads, writes or
// removes a file through it.
func TestDocStore_NodesSwappedForSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	t.Parallel()
	s, _, root := newTestDocStore(t, nil)
	if err := s.Create(dsNodeA); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "nodes")
	if err := os.Rename(filepath.Join(root, "nodes"), outside); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "nodes")); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(outside, dsNodeA+".ast.json")
	before := readFile(t, file)

	for op, err := range allOperations(s) {
		if !errors.Is(err, fsutil.ErrPathTraversal) {
			t.Errorf("%s: err = %v, want ErrPathTraversal", op, err)
		}
	}
	if !bytes.Equal(readFile(t, file), before) {
		t.Error("the file outside the project changed")
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 1 {
		t.Errorf("%d entries outside the project, want 1", len(entries))
	}
}

// A node file that is a symlink out of the project is not read, and a save replaces the link.
func TestDocStore_NodeFileSymlinkOutsideRoot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	t.Parallel()
	s, _, root := newTestDocStore(t, nil)
	if err := s.Create(dsNodeA); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "victim.json")
	if err := os.Rename(dsNodeFile(root, dsNodeA), outside); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, dsNodeFile(root, dsNodeA)); err != nil {
		t.Fatal(err)
	}
	before := readFile(t, outside)

	if _, err := s.Load(dsNodeA); !errors.Is(err, fsutil.ErrPathTraversal) {
		t.Fatalf("Load: err = %v, want ErrPathTraversal", err)
	}
	if _, err := s.Save(docWithText(dsNodeA, "x")); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if doc, err := s.Load(dsNodeA); err != nil || !slices.Equal(paragraphTexts(doc), []string{"x"}) {
		t.Fatalf("Load after Save = %v, %v", paragraphTexts(doc), err)
	}
	if !bytes.Equal(readFile(t, outside), before) {
		t.Error("the file outside the project changed")
	}
}

// A window may keep the store of a project that was closed: every operation fails, none panics.
func TestDocStore_ClosedRoot(t *testing.T) {
	t.Parallel()
	s, _, root := newTestDocStore(t, nil)
	if err := s.Create(dsNodeA); err != nil {
		t.Fatal(err)
	}
	if err := s.root.Close(); err != nil {
		t.Fatal(err)
	}
	for op, err := range allOperations(s) {
		if !errors.Is(err, os.ErrClosed) {
			t.Errorf("%s: err = %v, want os.ErrClosed", op, err)
		}
	}
	if rev := s.Revision(dsNodeA); rev != 0 {
		t.Errorf("revision = %d after writes that failed, want 0", rev)
	}
	if _, err := os.Stat(dsNodeFile(root, dsNodeA)); err != nil {
		t.Error(err)
	}
}

// allOperations runs every method of s that touches the file of dsNodeA and returns their errors.
func allOperations(s *DocStore) map[string]error {
	doc := docWithText(dsNodeA, "x")
	errs := map[string]error{}
	_, errs["Load"] = s.Load(dsNodeA)
	_, _, errs["LoadWithRevision"] = s.LoadWithRevision(dsNodeA)
	_, errs["Save"] = s.Save(doc)
	errs["SaveIfRevision"] = s.SaveIfRevision(dsNodeA, &doc, 0)
	_, errs["Replace"] = s.Replace(doc)
	_, errs["ReplaceIfRevision"] = s.ReplaceIfRevision(doc, 0)
	_, errs["Update"] = s.Update(dsNodeA, func(*ast.NodeDocument) error { return nil })
	errs["Create"] = s.Create(dsNodeA)
	errs["Delete"] = s.Delete(dsNodeA)
	_, errs["BuildAnchorIndex"] = BuildAnchorIndex(workspace.ProjectManifest{
		Tree: []workspace.NodeItem{{ID: dsNodeA, HasContent: true}},
	}, s)
	return errs
}

func TestDocStore_LoadRejectsMismatchingNodeID(t *testing.T) {
	t.Parallel()
	s, _, root := newTestDocStore(t, nil)

	// The file of node A claims to be node B.
	if err := os.MkdirAll(filepath.Join(root, "nodes"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fsutil.WriteJSONAtomic(dsNodeFile(root, dsNodeA), docWithText(dsNodeB, "x")); err != nil {
		t.Fatal(err)
	}

	_, err := s.Load(dsNodeA)
	if !errors.Is(err, ErrNodeIDMismatch) || !errors.Is(err, ast.ErrValidationFailed) {
		t.Fatalf("Load mismatching file: err = %v, want ErrNodeIDMismatch", err)
	}
	doc, rev, err := s.LoadWithRevision(dsNodeA)
	if !errors.Is(err, ErrNodeIDMismatch) || !errors.Is(err, ast.ErrValidationFailed) || doc != nil || rev != 0 {
		t.Fatalf("LoadWithRevision mismatching file = %v, %d, %v, want ErrNodeIDMismatch", doc, rev, err)
	}
}

func TestDocStore_SaveWritesToFileNamedByDocNodeID(t *testing.T) {
	t.Parallel()
	s, _, root := newTestDocStore(t, nil)

	if _, err := s.Save(docWithText(dsNodeB, "b")); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if _, err := os.Stat(dsNodeFile(root, dsNodeA)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("node A file should not exist: %v", err)
	}
	got, err := s.Load(dsNodeB)
	if err != nil || got.NodeID != dsNodeB {
		t.Fatalf("Load(B) = %+v, %v", got, err)
	}
}

func TestDocStore_LoadRejectsCorruptFile(t *testing.T) {
	t.Parallel()
	s, _, root := newTestDocStore(t, nil)
	if err := os.MkdirAll(filepath.Join(root, "nodes"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dsNodeFile(root, dsNodeA), []byte(`{"nodeId":`), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := s.Load(dsNodeA)
	if !errors.Is(err, ErrNodeFileCorrupt) {
		t.Fatalf("Load of a truncated file: err = %v, want ErrNodeFileCorrupt", err)
	}
	var syntaxErr *json.SyntaxError
	if !errors.As(err, &syntaxErr) && !strings.Contains(err.Error(), "unexpected end of JSON input") {
		t.Fatalf("Load of a truncated file lost the decode error: %v", err)
	}
	doc, rev, revErr := s.LoadWithRevision(dsNodeA)
	if !errors.Is(revErr, ErrNodeFileCorrupt) || doc != nil || rev != 0 {
		t.Fatalf("LoadWithRevision of a truncated file = %v, %d, %v, want ErrNodeFileCorrupt", doc, rev, revErr)
	}
	if errors.Is(err, ErrNodeFileMissing) {
		t.Fatalf("corrupt file reported as missing: %v", err)
	}
}

func TestDocStore_MissingFile(t *testing.T) {
	t.Parallel()
	s, locks, _ := newTestDocStore(t, nil)

	_, err := s.Load(dsNodeA)
	if !errors.Is(err, ErrNodeFileMissing) || !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Load missing: err = %v, want ErrNodeFileMissing", err)
	}
	if err := s.Delete(dsNodeA); !errors.Is(err, ErrNodeFileMissing) {
		t.Fatalf("Delete missing: err = %v, want ErrNodeFileMissing", err)
	}
	if n := locks.entryCount(); n != 0 {
		t.Fatalf("lookups of an absent node left %d lock entries, want 0", n)
	}
}

func TestDocStore_DeleteRemovesFileBumpsRevisionAndForgetsLock(t *testing.T) {
	t.Parallel()
	s, locks, root := newTestDocStore(t, nil)

	if _, err := s.Save(docWithText(dsNodeA, "a")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Save(docWithText(dsNodeB, "b")); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(dsNodeA); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	if _, err := os.Stat(dsNodeFile(root, dsNodeA)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("file still present after Delete: %v", err)
	}
	if _, err := s.Load(dsNodeA); !errors.Is(err, ErrNodeFileMissing) {
		t.Fatalf("Load after Delete: err = %v, want ErrNodeFileMissing", err)
	}
	// LW-193: Delete bumps the revision (1 save + 1 delete) instead of dropping it.
	if r := s.Revision(dsNodeA); r != 2 {
		t.Fatalf("Revision after Delete = %d, want 2", r)
	}
	if r := s.Revision(dsNodeB); r != 1 {
		t.Fatalf("Delete of A changed B's revision to %d", r)
	}
	// A's entry is gone (Delete and the missing Load both Forget it); B's is idle but kept.
	locks.Forget(dsNodeB)
	if n := locks.entryCount(); n != 0 {
		t.Fatalf("lock registry holds %d entries after Delete+Forget, want 0", n)
	}
}

func TestDocStore_SaveWaitsForReadersOfSameNodeOnly(t *testing.T) {
	t.Parallel()
	s, locks, _ := newTestDocStore(t, nil)
	if _, err := s.Save(docWithText(dsNodeB, "b")); err != nil {
		t.Fatal(err)
	}

	// An exporter holds a read lock on A.
	unlock := locks.RLock(dsNodeA)

	done := make(chan error, 1)
	go func() {
		_, err := s.Save(docWithText(dsNodeA, "a"))
		done <- err
	}()

	// A save of B and a load of B are not blocked by the read lock on A.
	if _, err := s.Save(docWithText(dsNodeB, "b2")); err != nil {
		t.Fatalf("Save(B) while A is read-locked: %v", err)
	}
	if _, err := s.Load(dsNodeB); err != nil {
		t.Fatalf("Load(B) while A is read-locked: %v", err)
	}

	select {
	case err := <-done:
		t.Fatalf("Save(A) finished while A was read-locked (err=%v)", err)
	case <-time.After(50 * time.Millisecond):
	}
	unlock()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Save(A): %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Save(A) did not finish after the read lock was released")
	}
}

func TestDocStore_ConcurrentSavesOnSameNode(t *testing.T) {
	t.Parallel()
	s, _, root := newTestDocStore(t, nil)

	const writers, perWriter = 8, 25
	revs := make(chan uint64, writers*perWriter)
	var wg sync.WaitGroup
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < perWriter; i++ {
				rev, err := s.Save(docWithText(dsNodeA, fmt.Sprintf("w%d-%d", w, i)))
				if err != nil {
					t.Errorf("Save: %v", err)
					return
				}
				revs <- rev
			}
		}(w)
	}
	wg.Wait()
	close(revs)

	seen := map[uint64]bool{}
	for r := range revs {
		if seen[r] {
			t.Fatalf("revision %d returned twice", r)
		}
		seen[r] = true
	}
	const total = writers * perWriter
	for r := uint64(1); r <= total; r++ {
		if !seen[r] {
			t.Fatalf("revision %d never returned", r)
		}
	}
	if got := s.Revision(dsNodeA); got != total {
		t.Fatalf("final revision = %d, want %d", got, total)
	}
	if _, err := s.Load(dsNodeA); err != nil {
		t.Fatalf("Load after concurrent saves: %v", err)
	}
	assertNoTempFiles(t, root)
}

// TestDocStore_ConcurrentSavesAndLoadsOnTenNodes runs writers and readers on 10 nodes at once.
// Every Load must decode a complete document of the right node: never a partial file.
func TestDocStore_ConcurrentSavesAndLoadsOnTenNodes(t *testing.T) {
	t.Parallel()
	s, _, root := newTestDocStore(t, nil)

	const nodes, writersPerNode, savesPerWriter, readersPerNode, loadsPerReader = 10, 3, 15, 3, 30
	nodeIDs := make([]string, nodes)
	for i := range nodeIDs {
		nodeIDs[i] = fmt.Sprintf("01JD0000000000000000DS%04d", i)
		if err := s.Create(nodeIDs[i]); err != nil {
			t.Fatalf("Create %s: %v", nodeIDs[i], err)
		}
	}

	var wg sync.WaitGroup
	for _, id := range nodeIDs {
		for w := 0; w < writersPerNode; w++ {
			wg.Add(1)
			go func(id string, w int) {
				defer wg.Done()
				for i := 0; i < savesPerWriter; i++ {
					// Large enough that a torn write would be visible to readers.
					text := strings.Repeat(fmt.Sprintf("%s-w%d-%d ", id, w, i), 200)
					if _, err := s.Save(docWithText(id, text)); err != nil {
						t.Errorf("Save %s: %v", id, err)
						return
					}
				}
			}(id, w)
		}
		for r := 0; r < readersPerNode; r++ {
			wg.Add(1)
			go func(id string) {
				defer wg.Done()
				for i := 0; i < loadsPerReader; i++ {
					doc, err := s.Load(id)
					if err != nil {
						t.Errorf("Load %s: %v", id, err)
						return
					}
					if doc.NodeID != id {
						t.Errorf("Load %s returned node %s", id, doc.NodeID)
						return
					}
					if err := ast.Validate(doc, nil); err != nil {
						t.Errorf("Load %s returned an invalid document: %v", id, err)
						return
					}
					_ = s.Revision(id)
				}
			}(id)
		}
	}
	wg.Wait()

	for _, id := range nodeIDs {
		if got, want := s.Revision(id), uint64(writersPerNode*savesPerWriter); got != want {
			t.Fatalf("revision of %s = %d, want %d", id, got, want)
		}
		doc, err := s.Load(id)
		if err != nil {
			t.Fatalf("final Load %s: %v", id, err)
		}
		if text := doc.Doc.Content[0].Content[0].Text; !strings.HasPrefix(text, id+"-w") {
			t.Fatalf("final document of %s holds another node's text: %.40q", id, text)
		}
	}
	assertNoTempFiles(t, root)
}

// TestDocStore_DeleteInterleavedWithSaveLoadCreate races Delete against every other operation on
// the same few nodes. Each call must succeed or fail with a documented sentinel only: a file that
// vanishes between path resolution and use must never surface as a bare filesystem error.
func TestDocStore_DeleteInterleavedWithSaveLoadCreate(t *testing.T) {
	t.Parallel()
	s, locks, root := newTestDocStore(t, nil)

	nodeIDs := []string{
		"01JD000000000000000000DR01",
		"01JD000000000000000000DR02",
		"01JD000000000000000000DR03",
	}
	const goroutines, opsPerGoroutine = 12, 200

	allowed := func(err error, sentinels ...error) bool {
		if err == nil {
			return true
		}
		for _, s := range sentinels {
			if errors.Is(err, s) {
				return true
			}
		}
		return false
	}

	var wg sync.WaitGroup
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < opsPerGoroutine; i++ {
				id := nodeIDs[(g+i)%len(nodeIDs)]
				switch (g*7 + i) % 4 {
				case 0:
					if _, err := s.Save(docWithText(id, fmt.Sprintf("g%d-%d", g, i))); err != nil {
						t.Errorf("Save %s: unexpected error %v", id, err)
						return
					}
				case 1:
					doc, err := s.Load(id)
					if !allowed(err, ErrNodeFileMissing) {
						t.Errorf("Load %s: unexpected error %v", id, err)
						return
					}
					if err == nil && doc.NodeID != id {
						t.Errorf("Load %s returned node %s", id, doc.NodeID)
						return
					}
				case 2:
					if err := s.Create(id); !allowed(err, ErrNodeFileExists) {
						t.Errorf("Create %s: unexpected error %v", id, err)
						return
					}
				case 3:
					if err := s.Delete(id); !allowed(err, ErrNodeFileMissing) {
						t.Errorf("Delete %s: unexpected error %v", id, err)
						return
					}
				}
			}
		}(g)
	}
	wg.Wait()

	// Every id ends either present and loadable or absent; nothing else is left behind.
	for _, id := range nodeIDs {
		if _, err := s.Load(id); !allowed(err, ErrNodeFileMissing) {
			t.Fatalf("final Load %s: %v", id, err)
		}
		_ = s.Delete(id)
	}
	assertNoTempFiles(t, root)
	if n := locks.entryCount(); n != 0 {
		t.Fatalf("lock registry holds %d entries after deleting every node, want 0", n)
	}
}

func assertNoTempFiles(t *testing.T, root string) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(root, "nodes"))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return
		}
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp.") {
			t.Fatalf("leftover temp file %s", e.Name())
		}
	}
}

// paragraphTexts returns the text of every top-level paragraph of doc, in order.
func paragraphTexts(doc ast.NodeDocument) []string {
	var out []string
	for _, n := range doc.Doc.Content {
		if n.Type == ast.NodeParagraph && len(n.Content) == 1 {
			out = append(out, n.Content[0].Text)
		}
	}
	return out
}

func appendParagraph(doc *ast.NodeDocument, text string) {
	doc.Doc.Content = append(doc.Doc.Content, ast.Node{
		Type:    ast.NodeParagraph,
		Content: []ast.Node{{Type: ast.NodeText, Text: text}},
	})
}

func TestDocStore_UpdateAppliesFnAndBumpsRevision(t *testing.T) {
	t.Parallel()
	s, _, root := newTestDocStore(t, nil)
	if _, err := s.Save(docWithText(dsNodeA, "first")); err != nil {
		t.Fatal(err)
	}

	got, err := s.Update(dsNodeA, func(d *ast.NodeDocument) error {
		appendParagraph(d, "second")
		return nil
	})
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if want := []string{"first", "second"}; !reflect.DeepEqual(paragraphTexts(*got), want) {
		t.Fatalf("Update returned %v, want %v", paragraphTexts(*got), want)
	}
	loaded, err := s.Load(dsNodeA)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(loaded, *got) {
		t.Fatalf("Load after Update = %+v, want returned doc %+v", loaded, *got)
	}
	if r := s.Revision(dsNodeA); r != 2 {
		t.Fatalf("Revision after Save+Update = %d, want 2", r)
	}
	assertNoTempFiles(t, root)
}

// TestDocStore_UpdateRejectedLeavesNodeUntouched covers every way an Update can refuse to write:
// fn errors (even after mutating its copy), fn changes the nodeId, fn leaves an invalid document.
func TestDocStore_UpdateRejectedLeavesNodeUntouched(t *testing.T) {
	t.Parallel()
	errBoom := errors.New("boom")

	tests := []struct {
		name    string
		fn      func(*ast.NodeDocument) error
		wantErr error
	}{
		{"fn error", func(*ast.NodeDocument) error { return errBoom }, errBoom},
		{"fn error after mutating", func(d *ast.NodeDocument) error {
			d.Doc.Content = nil
			appendParagraph(d, "half-done")
			return errBoom
		}, errBoom},
		{"fn changes nodeId", func(d *ast.NodeDocument) error { d.NodeID = dsNodeB; return nil }, ErrNodeIDMismatch},
		{"fn leaves invalid document", func(d *ast.NodeDocument) error {
			d.Doc.Content = append(d.Doc.Content, ast.Node{Type: "script"})
			return nil
		}, ast.ErrValidationFailed},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, _, root := newTestDocStore(t, nil)
			if _, err := s.Save(docWithText(dsNodeA, "original")); err != nil {
				t.Fatal(err)
			}
			before := readFile(t, dsNodeFile(root, dsNodeA))

			got, err := s.Update(dsNodeA, tc.fn)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("Update: err = %v, want %v", err, tc.wantErr)
			}
			if got != nil {
				t.Fatalf("Update returned doc %+v on error, want nil", got)
			}
			if after := readFile(t, dsNodeFile(root, dsNodeA)); !bytes.Equal(before, after) {
				t.Fatal("rejected Update modified the file")
			}
			if r := s.Revision(dsNodeA); r != 1 {
				t.Fatalf("Revision after rejected Update = %d, want 1", r)
			}
			if _, err := os.Stat(dsNodeFile(root, dsNodeB)); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("rejected Update created another node file: %v", err)
			}
			assertNoTempFiles(t, root)
		})
	}
}

func TestDocStore_UpdateFailsLikeLoad(t *testing.T) {
	t.Parallel()
	s, locks, root := newTestDocStore(t, nil)
	called := false
	fn := func(*ast.NodeDocument) error { called = true; return nil }

	if _, err := s.Update(dsNodeA, fn); !errors.Is(err, ErrNodeFileMissing) {
		t.Fatalf("Update missing: err = %v, want ErrNodeFileMissing", err)
	}
	if _, err := os.Stat(dsNodeFile(root, dsNodeA)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Update of a missing node created its file: %v", err)
	}
	if n := locks.entryCount(); n != 0 {
		t.Fatalf("lock registry holds %d entries after Update of a missing node, want 0", n)
	}
	if _, err := s.Update("../evil", fn); !errors.Is(err, ErrInvalidNodeID) {
		t.Fatalf("Update bad id: err = %v, want ErrInvalidNodeID", err)
	}
	if err := os.MkdirAll(filepath.Join(root, "nodes"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dsNodeFile(root, dsNodeA), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Update(dsNodeA, fn); !errors.Is(err, ErrNodeFileCorrupt) {
		t.Fatalf("Update corrupt: err = %v, want ErrNodeFileCorrupt", err)
	}
	if _, err := s.Update(dsNodeA, nil); err == nil {
		t.Fatal("Update with nil fn succeeded")
	}
	if called {
		t.Fatal("fn called although the node could not be loaded")
	}
}

func TestDocStore_SaveIfRevision(t *testing.T) {
	t.Parallel()
	s, _, root := newTestDocStore(t, nil)
	if _, err := s.Save(docWithText(dsNodeA, "v1")); err != nil {
		t.Fatal(err)
	}

	// Matching revision: written, revision becomes expected+1.
	v2 := docWithText(dsNodeA, "v2")
	if err := s.SaveIfRevision(dsNodeA, &v2, 1); err != nil {
		t.Fatalf("SaveIfRevision(1): %v", err)
	}
	if r := s.Revision(dsNodeA); r != 2 {
		t.Fatalf("Revision = %d, want 2", r)
	}
	before := readFile(t, dsNodeFile(root, dsNodeA))

	stale := docWithText(dsNodeA, "stale")
	err := s.SaveIfRevision(dsNodeA, &stale, 1)
	if !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("SaveIfRevision(stale): err = %v, want ErrRevisionConflict", err)
	}

	mismatch := docWithText(dsNodeB, "other")
	if err := s.SaveIfRevision(dsNodeA, &mismatch, 2); !errors.Is(err, ErrNodeIDMismatch) {
		t.Fatalf("SaveIfRevision(other nodeId): err = %v, want ErrNodeIDMismatch", err)
	}
	invalid := docWithText(dsNodeA, "x")
	invalid.Doc.Type = ast.NodeParagraph
	if err := s.SaveIfRevision(dsNodeA, &invalid, 2); !errors.Is(err, ast.ErrValidationFailed) {
		t.Fatalf("SaveIfRevision(invalid): err = %v, want ErrValidationFailed", err)
	}
	if err := s.SaveIfRevision(dsNodeA, nil, 2); !errors.Is(err, ast.ErrValidationFailed) {
		t.Fatalf("SaveIfRevision(nil): err = %v, want ErrValidationFailed", err)
	}
	if err := s.SaveIfRevision("../evil", &v2, 2); !errors.Is(err, ErrInvalidNodeID) {
		t.Fatalf("SaveIfRevision(bad id): err = %v, want ErrInvalidNodeID", err)
	}

	if after := readFile(t, dsNodeFile(root, dsNodeA)); !bytes.Equal(before, after) {
		t.Fatal("refused SaveIfRevision modified the file")
	}
	if r := s.Revision(dsNodeA); r != 2 {
		t.Fatalf("Revision after refused saves = %d, want 2", r)
	}
	if _, err := os.Stat(dsNodeFile(root, dsNodeB)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("mismatching SaveIfRevision wrote node B: %v", err)
	}

	// A missing node is at revision 0, so SaveIfRevision(…, 0) creates it like Save.
	b := docWithText(dsNodeB, "new")
	if err := s.SaveIfRevision(dsNodeB, &b, 0); err != nil {
		t.Fatalf("SaveIfRevision(new node, 0): %v", err)
	}
	assertNoTempFiles(t, root)
}

// TestDocStore_ConcurrentUpdatesAndSavesLoseNoUpdate races read-modify-write writers of one node:
// Update writers, and optimistic writers that Load, edit and SaveIfRevision (retrying on
// ErrRevisionConflict) the way DocumentBridge.SaveNodeDocument will, with readers alongside.
// Every writer appends one unique paragraph per write, so a lost update shows as a missing
// paragraph.
func TestDocStore_ConcurrentUpdatesAndSavesLoseNoUpdate(t *testing.T) {
	t.Parallel()
	s, _, root := newTestDocStore(t, nil)
	if _, err := s.Save(docWithText(dsNodeA, "base")); err != nil {
		t.Fatal(err)
	}

	const updaters, savers, readers, perWriter = 8, 8, 4, 15
	var writers, readersWG sync.WaitGroup
	stop := make(chan struct{})
	conflicts := make(chan int, savers)

	for w := range updaters {
		writers.Add(1)
		go func() {
			defer writers.Done()
			for i := range perWriter {
				if _, err := s.Update(dsNodeA, func(d *ast.NodeDocument) error {
					appendParagraph(d, fmt.Sprintf("u%d-%d", w, i))
					return nil
				}); err != nil {
					t.Errorf("Update: %v", err)
					return
				}
			}
		}()
	}
	for w := range savers {
		writers.Add(1)
		go func() {
			defer writers.Done()
			n := 0
			for i := range perWriter {
				for {
					rev := s.Revision(dsNodeA) // before Load: see SaveIfRevision
					doc, err := s.Load(dsNodeA)
					if err != nil {
						t.Errorf("Load: %v", err)
						return
					}
					appendParagraph(&doc, fmt.Sprintf("s%d-%d", w, i))
					err = s.SaveIfRevision(dsNodeA, &doc, rev)
					if err == nil {
						break
					}
					if !errors.Is(err, ErrRevisionConflict) {
						t.Errorf("SaveIfRevision: %v", err)
						return
					}
					n++
					runtime.Gosched()
				}
			}
			conflicts <- n
		}()
	}
	for range readers {
		readersWG.Add(1)
		go func() {
			defer readersWG.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				if _, err := s.Load(dsNodeA); err != nil {
					t.Errorf("Load: %v", err)
					return
				}
			}
		}()
	}
	writers.Wait()
	close(stop)
	readersWG.Wait()
	close(conflicts)
	total := 0
	for n := range conflicts {
		total += n
	}
	t.Logf("SaveIfRevision conflicts retried: %d", total)

	doc, err := s.Load(dsNodeA)
	if err != nil {
		t.Fatal(err)
	}
	texts := paragraphTexts(doc)
	seen := make(map[string]int, len(texts))
	for _, tx := range texts {
		seen[tx]++
	}
	want := []string{"base"}
	for w := range updaters {
		for i := range perWriter {
			want = append(want, fmt.Sprintf("u%d-%d", w, i))
		}
	}
	for w := range savers {
		for i := range perWriter {
			want = append(want, fmt.Sprintf("s%d-%d", w, i))
		}
	}
	for _, tx := range want {
		if seen[tx] != 1 {
			t.Fatalf("paragraph %q appears %d times, want 1 (lost or duplicated update)", tx, seen[tx])
		}
	}
	if len(texts) != len(want) {
		t.Fatalf("document holds %d paragraphs, want %d", len(texts), len(want))
	}
	if r, want := s.Revision(dsNodeA), uint64(1+(updaters+savers)*perWriter); r != want {
		t.Fatalf("final revision = %d, want %d", r, want)
	}
	assertNoTempFiles(t, root)
}

// LW-193 item 1: LoadWithRevision returns a document and the revision of exactly that document,
// even while saves land. Each save i writes text "i" and becomes revision i.
func TestDocStore_LoadWithRevisionPairsDocumentAndRevision(t *testing.T) {
	t.Parallel()
	s, _, _ := newTestDocStore(t, nil)
	if _, err := s.Save(docWithText(dsNodeA, "1")); err != nil {
		t.Fatal(err)
	}
	const saves = 60
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 2; i <= saves; i++ {
			if rev, err := s.Save(docWithText(dsNodeA, fmt.Sprint(i))); err != nil || rev != uint64(i) {
				t.Errorf("save %d: rev %d, %v", i, rev, err)
				return
			}
		}
	}()
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range saves {
				doc, rev, err := s.LoadWithRevision(dsNodeA)
				if err != nil {
					t.Errorf("LoadWithRevision: %v", err)
					return
				}
				if got := paragraphTexts(*doc); len(got) != 1 || got[0] != fmt.Sprint(rev) {
					t.Errorf("document %v paired with revision %d", got, rev)
					return
				}
			}
		}()
	}
	wg.Wait()

	if _, _, err := s.LoadWithRevision(dsNodeB); !errors.Is(err, ErrNodeFileMissing) {
		t.Fatalf("missing node: err = %v, want ErrNodeFileMissing", err)
	}
	if _, _, err := s.LoadWithRevision("../x"); !errors.Is(err, ErrInvalidNodeID) {
		t.Fatalf("bad id: err = %v, want ErrInvalidNodeID", err)
	}
}

// LW-193 item 2: a revision held from before a Delete never matches after the node is restored.
func TestDocStore_NoRevisionABAAfterDeleteAndRestore(t *testing.T) {
	t.Parallel()
	s, _, _ := newTestDocStore(t, nil)
	if err := s.Create(dsNodeA); err != nil {
		t.Fatal(err)
	}
	_, stale, err := s.LoadWithRevision(dsNodeA)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(dsNodeA); err != nil {
		t.Fatal(err)
	}
	if err := s.Create(dsNodeA); err != nil { // restored under the same id
		t.Fatal(err)
	}
	doc := docWithText(dsNodeA, "stale edit")
	if err := s.SaveIfRevision(dsNodeA, &doc, stale); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("stale revision %d after delete+restore: err = %v, want ErrRevisionConflict", stale, err)
	}
	_, fresh, err := s.LoadWithRevision(dsNodeA)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SaveIfRevision(dsNodeA, &doc, fresh); err != nil {
		t.Fatalf("fresh revision %d: %v", fresh, err)
	}
}

// mutatingRoles accepts the core roles and, the first time it is consulted, changes the
// caller's document behind the store's back (as a racing caller would).
type mutatingRoles struct {
	once   *sync.Once
	target *ast.NodeDocument
}

func (r mutatingRoles) IsBlockRole(s string) bool {
	r.once.Do(func() { r.target.Doc.Content[0].Content[0].Text = "MUTATED AFTER VALIDATION" })
	return ast.CoreRoles{}.IsBlockRole(s)
}
func (mutatingRoles) IsSpanRole(string) bool { return false }

// LW-193 item 3: SaveIfRevision and Replace validate and write one private copy, so a change to
// the caller's document during the call is not written.
func TestDocStore_WritesThePrivateCopyItValidated(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"SaveIfRevision", "Replace"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			doc := docWithText(dsNodeA, "validated")
			doc.Doc.Content[0].Attrs = map[string]any{"role": "chapter"}
			s, _, _ := newTestDocStore(t, mutatingRoles{once: &sync.Once{}, target: &doc})
			if err := s.Create(dsNodeA); err != nil {
				t.Fatal(err)
			}
			var err error
			if name == "Replace" {
				_, err = s.Replace(doc)
			} else {
				err = s.SaveIfRevision(dsNodeA, &doc, 0)
			}
			if err != nil {
				t.Fatal(err)
			}
			got, err := s.Load(dsNodeA)
			if err != nil {
				t.Fatal(err)
			}
			if texts := paragraphTexts(got); len(texts) != 1 || texts[0] != "validated" {
				t.Fatalf("written %v, want the validated copy", texts)
			}
		})
	}
}

// LW-193 item 6: Replace overwrites without decoding, never creates, and validates first.
func TestDocStore_Replace(t *testing.T) {
	t.Parallel()

	t.Run("overwrites a corrupt file", func(t *testing.T) {
		t.Parallel()
		s, _, root := newTestDocStore(t, nil)
		if err := s.Create(dsNodeA); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dsNodeFile(root, dsNodeA), []byte("{corrupt"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Load(dsNodeA); !errors.Is(err, ErrNodeFileCorrupt) {
			t.Fatalf("setup: Load err = %v", err)
		}
		rev, err := s.Replace(docWithText(dsNodeA, "fixed"))
		if err != nil || rev != 1 {
			t.Fatalf("Replace = %d, %v; want 1", rev, err)
		}
		got, err := s.Load(dsNodeA)
		if err != nil || paragraphTexts(got)[0] != "fixed" {
			t.Fatalf("after Replace: %v %v", paragraphTexts(got), err)
		}
	})

	t.Run("missing node is not created", func(t *testing.T) {
		t.Parallel()
		s, locks, root := newTestDocStore(t, nil)
		if _, err := s.Replace(docWithText(dsNodeA, "x")); !errors.Is(err, ErrNodeFileMissing) {
			t.Fatalf("err = %v, want ErrNodeFileMissing", err)
		}
		if _, err := os.Stat(dsNodeFile(root, dsNodeA)); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("Replace created the file: %v", err)
		}
		if n := locks.entryCount(); n != 0 {
			t.Fatalf("%d lock entries left for an absent node", n)
		}
	})

	t.Run("invalid document leaves the file untouched", func(t *testing.T) {
		t.Parallel()
		s, _, root := newTestDocStore(t, nil)
		if _, err := s.Save(docWithText(dsNodeA, "keep")); err != nil {
			t.Fatal(err)
		}
		before := readFile(t, dsNodeFile(root, dsNodeA))
		bad := docWithText(dsNodeA, "x")
		bad.Doc.Content[0].Type = "nope"
		if _, err := s.Replace(bad); !errors.Is(err, ast.ErrValidationFailed) {
			t.Fatalf("err = %v, want ErrValidationFailed", err)
		}
		if !bytes.Equal(readFile(t, dsNodeFile(root, dsNodeA)), before) || s.Revision(dsNodeA) != 1 {
			t.Fatal("file or revision changed after a rejected Replace")
		}
	})
}

// LW-193 item 5: UpdateWithRevision returns the revision of its own write.
func TestDocStore_UpdateWithRevisionReturnsItsRevision(t *testing.T) {
	t.Parallel()
	s, _, _ := newTestDocStore(t, nil)
	if _, err := s.Save(docWithText(dsNodeA, "a")); err != nil {
		t.Fatal(err)
	}
	doc, rev, err := s.UpdateWithRevision(dsNodeA, func(d *ast.NodeDocument) error {
		appendParagraph(d, "b")
		return nil
	})
	if err != nil || rev != 2 || s.Revision(dsNodeA) != 2 {
		t.Fatalf("UpdateWithRevision = rev %d, %v; Revision %d", rev, err, s.Revision(dsNodeA))
	}
	if got := paragraphTexts(*doc); len(got) != 2 {
		t.Fatalf("returned document %v", got)
	}
}

// LW-193 item 4: plain Save and Update on one node, concurrently, serialize: every write
// counts once in the revision and the file always decodes.
func TestDocStore_ConcurrentSaveAndUpdate(t *testing.T) {
	t.Parallel()
	s, _, _ := newTestDocStore(t, nil)
	if _, err := s.Save(docWithText(dsNodeA, "base")); err != nil {
		t.Fatal(err)
	}
	const each = 25
	var wg sync.WaitGroup
	for w := range 3 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for i := range each {
				if _, err := s.Save(docWithText(dsNodeA, fmt.Sprintf("save-%d-%d", w, i))); err != nil {
					t.Errorf("Save: %v", err)
					return
				}
			}
		}()
		go func() {
			defer wg.Done()
			for range each {
				if _, err := s.Update(dsNodeA, func(d *ast.NodeDocument) error {
					appendParagraph(d, "upd")
					return nil
				}); err != nil {
					t.Errorf("Update: %v", err)
					return
				}
			}
		}()
	}
	wg.Wait()
	if got, want := s.Revision(dsNodeA), uint64(1+2*3*each); got != want {
		t.Fatalf("revision = %d, want %d", got, want)
	}
	if _, err := s.Load(dsNodeA); err != nil {
		t.Fatalf("final Load: %v", err)
	}
}

// LW-253: a stored file nested deeper than a save allows does not open, by any way of reading it;
// one at the limit does.
func TestDocStore_LoadRejectsTooDeepNesting(t *testing.T) {
	t.Parallel()
	s, _, root := newTestDocStore(t, nil)
	if err := os.MkdirAll(filepath.Join(root, "nodes"), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(quotes int) {
		t.Helper()
		n := ast.Node{Type: ast.NodeParagraph, Content: []ast.Node{{Type: ast.NodeText, Text: "x"}}}
		for range quotes {
			n = ast.Node{Type: ast.NodeBlockquote, Content: []ast.Node{n}}
		}
		doc := ast.NewEmptyDocument(dsNodeA)
		doc.Doc.Content = []ast.Node{n}
		data, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dsNodeFile(root, dsNodeA), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	keep := func(*ast.NodeDocument) error { return nil }
	m := workspace.ProjectManifest{Tree: []workspace.NodeItem{{ID: dsNodeA, HasContent: true}}}

	write(ast.MaxNestingDepth - 2)
	doc, err := s.Load(dsNodeA)
	if err != nil {
		t.Fatalf("Load at the limit: %v", err)
	}
	if _, err := s.Save(doc); err != nil {
		t.Fatalf("Save at the limit: %v", err)
	}

	write(ast.MaxNestingDepth - 1)
	_, loadErr := s.Load(dsNodeA)
	_, _, revErr := s.LoadWithRevision(dsNodeA)
	_, updateErr := s.Update(dsNodeA, keep)
	_, indexErr := BuildAnchorIndex(m, s)
	for name, err := range map[string]error{"Load": loadErr, "LoadWithRevision": revErr, "Update": updateErr, "BuildAnchorIndex": indexErr} {
		if !errors.Is(err, ast.ErrValidationFailed) || !strings.Contains(err.Error(), "nesting is deeper than 128 levels") {
			t.Errorf("%s one level too deep: err = %v", name, err)
		}
	}
}
