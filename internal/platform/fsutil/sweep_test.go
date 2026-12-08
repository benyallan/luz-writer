package fsutil

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/benyallan/luz-writer/internal/platform/ids"
)

func writeFiles(t *testing.T, dir string, names ...string) {
	t.Helper()
	for _, n := range names {
		p := filepath.Join(dir, filepath.FromSlash(n))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("user data: "+n), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestIsAtomicTempName(t *testing.T) {
	t.Parallel()
	u := ids.New()
	cases := []struct {
		name string
		want bool
	}{
		{"project.luz.json.tmp." + u, true},
		{"a.tmp." + u, true},
		{"a.tmp.b.tmp." + u, true},
		{".luz-workspace.json.tmp." + u, true},
		{".tmp." + u, false},                        // no target name
		{"a.tmp", false},                            // no ULID
		{"a.tmp.", false},                           // empty ULID
		{"a.tmp.notaulid", false},                   // not a ULID
		{"a.tmp." + strings.ToLower(u), false},      // lowercase is not what the writer emits
		{"a.tmp." + u + ".json", false},             // suffix after the ULID
		{"a.tmp." + u + "0", false},                 // 27 chars
		{"a.tmp." + u[:25], false},                  // 25 chars
		{"a.tmp.8" + u[1:], false},                  // first char > 7 overflows a ULID
		{"a.tmp.0123456789ABCDEFGHJKMNPQRI", false}, // I is not Crockford base32
		{u, false},
		{"a_tmp_" + u, false},
		{"a.TMP." + u, false},
		{"notes.tmp." + u + ".bak", false},
	}
	for _, c := range cases {
		if got := isAtomicTempName(c.name); got != c.want {
			t.Errorf("isAtomicTempName(%q) = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestSweepTempFiles_RemovesOnlyAtomicTempFiles(t *testing.T) {
	t.Parallel()
	r, dir, outside := openRoot(t)
	u1, u2, u3, u4 := ids.New(), ids.New(), ids.New(), ids.New()

	stale := []string{
		"project.luz.json.tmp." + u1,
		".luz-workspace.json.tmp." + u2,
		"nodes/01ARZ3NDEKTSV4RRFFQ69G5FAV.ast.json.tmp." + u3,
	}
	user := []string{
		"project.luz.json",
		"notes.tmp",
		"notes.tmp.txt",
		"draft.tmp.notaulid",
		"draft.tmp." + strings.ToLower(u4),
		"draft.tmp." + u4 + ".bak",
		".tmp." + u4,
		u4,
		"nodes/01ARZ3NDEKTSV4RRFFQ69G5FAV.ast.json",
		"nodes/sub/deep.ast.json.tmp." + u4, // below a swept dir: the sweep is not recursive
		"assets/img.png.tmp." + u4,          // a dir that is not swept
	}
	writeFiles(t, dir, stale...)
	writeFiles(t, dir, user...)
	// A directory with a matching name is not a file: kept.
	if err := os.Mkdir(filepath.Join(dir, "folder.tmp."+u4), 0o755); err != nil {
		t.Fatal(err)
	}
	// A symlink with a matching name is kept, and so is the outside file it points to.
	outsideTmp := filepath.Join(outside, "victim.tmp."+u4)
	writeFiles(t, outside, "victim.tmp."+u4)
	linkName := "link.tmp." + ids.New()
	symlinkOrSkip(t, outsideTmp, filepath.Join(dir, linkName))

	removed, err := SweepTempFiles(r, ".", "nodes")
	if err != nil {
		t.Fatal(err)
	}
	if removed != len(stale) {
		t.Fatalf("removed = %d, want %d", removed, len(stale))
	}
	for _, n := range stale {
		if _, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(n))); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("stale temp %q still there: %v", n, err)
		}
	}
	for _, n := range user {
		if got := readFile(t, filepath.Join(dir, filepath.FromSlash(n))); got != "user data: "+n {
			t.Errorf("user file %q changed: %q", n, got)
		}
	}
	if info, err := os.Lstat(filepath.Join(dir, "folder.tmp."+u4)); err != nil || !info.IsDir() {
		t.Errorf("matching directory was touched: %v", err)
	}
	if info, err := os.Lstat(filepath.Join(dir, linkName)); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("matching symlink was touched: %v", err)
	}
	if got := readFile(t, outsideTmp); got != "user data: victim.tmp."+u4 {
		t.Errorf("outside file changed: %q", got)
	}

	// A second sweep finds nothing left to remove.
	removed, err = SweepTempFiles(r, ".", "nodes")
	if err != nil || removed != 0 {
		t.Fatalf("second sweep: removed=%d err=%v, want 0, nil", removed, err)
	}
}

func TestSweepTempFiles_NoDirsSweepsRoot(t *testing.T) {
	t.Parallel()
	r, dir, _ := openRoot(t)
	writeFiles(t, dir, "a.json.tmp."+ids.New(), "a.json", "nodes/b.tmp."+ids.New())
	removed, err := SweepTempFiles(r)
	if err != nil || removed != 1 {
		t.Fatalf("removed=%d err=%v, want 1, nil", removed, err)
	}
	assertDirEntries(t, dir, "a.json", "nodes")
	if entries, _ := os.ReadDir(filepath.Join(dir, "nodes")); len(entries) != 1 {
		t.Fatalf("nodes/ was swept: %v", entries)
	}
}

func TestSweepTempFiles_CleansUpAfterInterruptedWrite(t *testing.T) {
	t.Parallel()
	r, dir, _ := openRoot(t)
	// Simulate a crash between create and rename: the temp file the writer would create is
	// left behind next to the real file.
	if err := AtomicWriteFileInRoot(r, "project.luz.json", []byte(`{"v":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	a := rootAtomicFS(r)
	a.rename = func(_, _ string) error { return errInjected }
	a.remove = func(string) error { return errInjected } // the "crash" also skips the cleanup
	if err := a.writeFile("project.luz.json", []byte(`{"v":2}`), 0o644); err == nil {
		t.Fatal("want injected failure")
	}
	left := tempFiles(t, filepath.Join(dir, "project.luz.json"))
	if len(left) != 1 {
		t.Fatalf("want one leftover temp file, got %v", left)
	}

	removed, err := SweepTempFiles(r, ".")
	if err != nil || removed != 1 {
		t.Fatalf("removed=%d err=%v, want 1, nil", removed, err)
	}
	if got := readFile(t, filepath.Join(dir, "project.luz.json")); got != `{"v":1}` {
		t.Fatalf("real file changed: %q", got)
	}
	assertDirEntries(t, dir, "project.luz.json")
}

func TestSweepTempFiles_MissingDirIsSkipped(t *testing.T) {
	t.Parallel()
	r, dir, _ := openRoot(t)
	writeFiles(t, dir, "x.tmp."+ids.New())
	removed, err := SweepTempFiles(r, "nodes", ".")
	if err != nil || removed != 1 {
		t.Fatalf("removed=%d err=%v, want 1, nil", removed, err)
	}
}

func TestSweepTempFiles_RejectsEscapes(t *testing.T) {
	t.Parallel()
	r, dir, outside := openRoot(t)
	victim := "victim.json.tmp." + ids.New()
	writeFiles(t, outside, victim)
	symlinkOrSkip(t, outside, filepath.Join(dir, "evil"))
	writeFiles(t, dir, "keep.tmp."+ids.New())

	for _, d := range []string{"..", "../outside", "/", outside, "a/../..", "evil"} {
		removed, err := SweepTempFiles(r, d)
		if !errors.Is(err, ErrPathTraversal) {
			t.Errorf("dir %q: err = %v, want ErrPathTraversal", d, err)
		}
		if removed != 0 {
			t.Errorf("dir %q: removed = %d, want 0", d, removed)
		}
	}
	if got := readFile(t, filepath.Join(outside, victim)); got != "user data: "+victim {
		t.Fatalf("outside file changed: %q", got)
	}

	// An escaping dir does not stop the sweep of the other dirs.
	removed, err := SweepTempFiles(r, "evil", ".")
	if !errors.Is(err, ErrPathTraversal) || removed != 1 {
		t.Fatalf("removed=%d err=%v, want 1 and ErrPathTraversal", removed, err)
	}
	if _, err := os.Stat(filepath.Join(outside, victim)); err != nil {
		t.Fatalf("outside file removed: %v", err)
	}
}

func TestSweepTempFiles_NilRoot(t *testing.T) {
	t.Parallel()
	if _, err := SweepTempFiles(nil); err == nil {
		t.Fatal("want error")
	}
}
