package fsutil

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// newRoot creates a "project" dir and a sibling "outside" dir holding secret.txt. It mirrors
// the helper of the external safepath tests, which this internal test package cannot see.
func newRoot(t *testing.T) (root, outside string) {
	t.Helper()
	base := t.TempDir()
	root = filepath.Join(base, "project")
	outside = filepath.Join(base, "outside")
	for _, d := range []string{root, outside} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	return root, outside
}

func symlinkOrSkip(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks not supported here: %v", err)
	}
}

// openRoot creates a project dir and a sibling "outside" dir (with secret.txt) and opens the
// project dir as an *os.Root that is closed at the end of the test.
func openRoot(t *testing.T) (root *os.Root, dir, outside string) {
	t.Helper()
	dir, outside = newRoot(t)
	r, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return r, dir, outside
}

// assertDirEntries fails when dir does not hold exactly the given names.
func assertDirEntries(t *testing.T, dir string, want ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, e.Name())
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("entries of %s = %v, want %v", dir, got, want)
	}
}

func TestAtomicWriteFileInRoot_CreatesAndReplaces(t *testing.T) {
	t.Parallel()
	r, dir, _ := openRoot(t)
	if err := os.MkdirAll(filepath.Join(dir, "nodes", "deep"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"project.luz.json", "nodes/deep/a.ast.json", "nodes//./deep/b.txt"} {
		for _, content := range []string{"first", "second, longer content"} {
			if err := AtomicWriteFileInRoot(r, rel, []byte(content), 0o644); err != nil {
				t.Fatalf("write %q: %v", rel, err)
			}
			p := filepath.Join(dir, filepath.FromSlash(filepath.Clean(rel)))
			if got := readFile(t, p); got != content {
				t.Fatalf("%q = %q, want %q", rel, got, content)
			}
			if left := tempFiles(t, p); len(left) != 0 {
				t.Fatalf("temp files left for %q: %v", rel, left)
			}
		}
	}
}

func TestAtomicWriteFileInRoot_AppliesPerm(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Unix permission bits")
	}
	r, dir, _ := openRoot(t)
	if err := AtomicWriteFileInRoot(r, "secret.txt", []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, "secret.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("perm = %o, want 600", got)
	}
}

func TestAtomicWriteFileInRoot_RejectsLexicalEscapes(t *testing.T) {
	t.Parallel()
	r, dir, outside := openRoot(t)
	cases := []string{
		"../outside/secret.txt",
		"..",
		"a/../../outside/x",
		"a/../b", // ".." is refused even when it would stay inside
		`..\outside\x`,
		"/etc/passwd",
		filepath.Join(outside, "secret.txt"),
		`\Windows\x`,
		`C:\x`,
		"C:x",
		"a\x00b",
	}
	for _, rel := range cases {
		t.Run(fmt.Sprintf("%q", rel), func(t *testing.T) {
			err := AtomicWriteFileInRoot(r, rel, []byte("pwned"), 0o644)
			if !errors.Is(err, ErrPathTraversal) {
				t.Fatalf("err = %v, want ErrPathTraversal", err)
			}
		})
	}
	if got := readFile(t, filepath.Join(outside, "secret.txt")); got != "secret" {
		t.Fatalf("outside file changed: %q", got)
	}
	assertDirEntries(t, outside, "secret.txt")
	assertDirEntries(t, dir)
}

func TestAtomicWriteFileInRoot_RootItselfAndNilRoot(t *testing.T) {
	t.Parallel()
	r, _, _ := openRoot(t)
	for _, rel := range []string{"", ".", "./"} {
		err := AtomicWriteFileInRoot(r, rel, []byte("x"), 0o644)
		if err == nil || errors.Is(err, ErrPathTraversal) {
			t.Fatalf("rel %q: err = %v, want a non-traversal error", rel, err)
		}
	}
	if err := AtomicWriteFileInRoot(nil, "a.txt", []byte("x"), 0o644); err == nil {
		t.Fatal("nil root: want error")
	}
	if err := WriteJSONAtomicInRoot(nil, "a.json", 1); err == nil {
		t.Fatal("nil root JSON: want error")
	}
}

func TestAtomicWriteFileInRoot_Symlinks(t *testing.T) {
	t.Parallel()

	t.Run("directory symlink to outside is refused", func(t *testing.T) {
		t.Parallel()
		r, dir, outside := openRoot(t)
		symlinkOrSkip(t, outside, filepath.Join(dir, "evil"))
		err := AtomicWriteFileInRoot(r, "evil/secret.txt", []byte("pwned"), 0o644)
		if !errors.Is(err, ErrPathTraversal) {
			t.Fatalf("err = %v, want ErrPathTraversal", err)
		}
		if got := readFile(t, filepath.Join(outside, "secret.txt")); got != "secret" {
			t.Fatalf("outside file changed: %q", got)
		}
		assertDirEntries(t, outside, "secret.txt")
	})

	t.Run("absolute directory symlink to outside is refused", func(t *testing.T) {
		t.Parallel()
		r, dir, outside := openRoot(t)
		abs, err := filepath.Abs(outside)
		if err != nil {
			t.Fatal(err)
		}
		symlinkOrSkip(t, abs, filepath.Join(dir, "evil"))
		err = AtomicWriteFileInRoot(r, "evil/new.txt", []byte("pwned"), 0o644)
		if !errors.Is(err, ErrPathTraversal) {
			t.Fatalf("err = %v, want ErrPathTraversal", err)
		}
		assertDirEntries(t, outside, "secret.txt")
	})

	t.Run("relative directory symlink climbing out is refused", func(t *testing.T) {
		t.Parallel()
		r, dir, outside := openRoot(t)
		if err := os.Mkdir(filepath.Join(dir, "a"), 0o755); err != nil {
			t.Fatal(err)
		}
		symlinkOrSkip(t, filepath.Join("..", "..", "outside"), filepath.Join(dir, "a", "up"))
		err := AtomicWriteFileInRoot(r, "a/up/new.txt", []byte("pwned"), 0o644)
		if !errors.Is(err, ErrPathTraversal) {
			t.Fatalf("err = %v, want ErrPathTraversal", err)
		}
		assertDirEntries(t, outside, "secret.txt")
	})

	t.Run("directory symlink inside root is followed", func(t *testing.T) {
		t.Parallel()
		r, dir, _ := openRoot(t)
		if err := os.Mkdir(filepath.Join(dir, "real"), 0o755); err != nil {
			t.Fatal(err)
		}
		symlinkOrSkip(t, "real", filepath.Join(dir, "alias"))
		if err := AtomicWriteFileInRoot(r, "alias/a.txt", []byte("ok"), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := readFile(t, filepath.Join(dir, "real", "a.txt")); got != "ok" {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("final symlink to outside is replaced, not written through", func(t *testing.T) {
		t.Parallel()
		r, dir, outside := openRoot(t)
		link := filepath.Join(dir, "doc.txt")
		symlinkOrSkip(t, filepath.Join(outside, "secret.txt"), link)
		if err := AtomicWriteFileInRoot(r, "doc.txt", []byte("mine"), 0o644); err != nil {
			t.Fatal(err)
		}
		info, err := os.Lstat(link)
		if err != nil {
			t.Fatal(err)
		}
		if !info.Mode().IsRegular() {
			t.Fatalf("doc.txt mode = %v, want a regular file replacing the link", info.Mode())
		}
		if got := readFile(t, link); got != "mine" {
			t.Fatalf("doc.txt = %q", got)
		}
		if got := readFile(t, filepath.Join(outside, "secret.txt")); got != "secret" {
			t.Fatalf("outside file changed: %q", got)
		}
	})
}

// TestAtomicWriteFileInRoot_RaceDirSwappedForSymlink swaps a directory inside the root for a
// symlink to an outside directory and back, while writers keep writing into it. A write may
// fail (the directory is missing, or it is a link that escapes), but nothing may ever land
// outside the root. This is the check-then-use race that SafeJoin alone cannot close.
func TestAtomicWriteFileInRoot_RaceDirSwappedForSymlink(t *testing.T) {
	r, dir, outside := openRoot(t)
	sub := filepath.Join(dir, "sub")
	stash := filepath.Join(dir, "stash")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	// Probe that symlinks work here before starting the race.
	symlinkOrSkip(t, outside, filepath.Join(dir, "probe"))
	if err := os.Remove(filepath.Join(dir, "probe")); err != nil {
		t.Fatal(err)
	}

	const writers, perWriter = 8, 150
	var stop atomic.Bool
	var swaps atomic.Int64
	swapDone := make(chan struct{})
	// Windows refuses to rename or remove what a writer holds open: try again there.
	step := func(op func() error) error {
		err := op()
		for err != nil && runtime.GOOS == "windows" && !stop.Load() {
			runtime.Gosched()
			err = op()
		}
		return err
	}
	go func() {
		defer close(swapDone)
		for !stop.Load() {
			if err := step(func() error { return os.Rename(sub, stash) }); err != nil {
				if !stop.Load() {
					t.Errorf("rename sub->stash: %v", err)
				}
				return
			}
			if err := os.Symlink(outside, sub); err != nil {
				t.Errorf("symlink: %v", err)
				return
			}
			runtime.Gosched()
			if err := step(func() error { return os.Remove(sub) }); err != nil {
				if !stop.Load() {
					t.Errorf("remove link: %v", err)
				}
				return
			}
			if err := step(func() error { return os.Rename(stash, sub) }); err != nil {
				if !stop.Load() {
					t.Errorf("rename stash->sub: %v", err)
				}
				return
			}
			swaps.Add(1)
		}
	}()

	var traversals, successes atomic.Int64
	var wg sync.WaitGroup
	for w := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range perWriter {
				err := AtomicWriteFileInRoot(r, "sub/target.txt", fmt.Appendf(nil, "w%d-%d", w, i), 0o644)
				switch {
				case err == nil:
					successes.Add(1)
				case errors.Is(err, ErrPathTraversal):
					traversals.Add(1)
				}
				if runtime.GOOS == "windows" {
					time.Sleep(time.Millisecond) // give the swapper a moment with no open file
				}
			}
		}()
	}
	wg.Wait()
	stop.Store(true)
	<-swapDone

	// The race must never have put anything outside the root.
	assertDirEntries(t, outside, "secret.txt")
	if got := readFile(t, filepath.Join(outside, "secret.txt")); got != "secret" {
		t.Fatalf("outside file changed: %q", got)
	}
	t.Logf("swaps=%d successes=%d traversals=%d", swaps.Load(), successes.Load(), traversals.Load())
	if swaps.Load() == 0 {
		t.Fatal("the swapper never ran; the race was not exercised")
	}
}

func TestAtomicWriteFileInRoot_ConcurrentWritersSamePath(t *testing.T) {
	t.Parallel()
	r, dir, _ := openRoot(t)
	const writers = 50
	want := make(map[string]bool, writers)
	for i := range writers {
		want[strings.Repeat(fmt.Sprintf("writer-%02d|", i), 200)] = true
	}

	var wg sync.WaitGroup
	errs := make(chan error, writers)
	for content := range want {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- AtomicWriteFileInRoot(r, "project.luz.json", []byte(content), 0o644)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	p := filepath.Join(dir, "project.luz.json")
	if got := readFile(t, p); !want[got] {
		t.Fatalf("final content is not one complete write (len %d)", len(got))
	}
	if left := tempFiles(t, p); len(left) != 0 {
		t.Fatalf("temp files left: %v", left)
	}
}

func TestAtomicWriteFileInRoot_FailureLeavesNoTemp(t *testing.T) {
	t.Parallel()
	r, dir, _ := openRoot(t)

	// Missing parent directory: the create fails and is not a traversal.
	err := AtomicWriteFileInRoot(r, "missing/a.txt", []byte("x"), 0o644)
	if err == nil || errors.Is(err, ErrPathTraversal) || !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("err = %v, want a not-exist error that is not a traversal", err)
	}

	// Rename onto a non-empty directory fails after the temp file was written: the temp file
	// must be removed and the directory left as is.
	if err := os.MkdirAll(filepath.Join(dir, "taken", "child"), 0o755); err != nil {
		t.Fatal(err)
	}
	err = AtomicWriteFileInRoot(r, "taken", []byte("x"), 0o644)
	if err == nil || errors.Is(err, ErrPathTraversal) {
		t.Fatalf("err = %v, want a non-traversal rename error", err)
	}
	assertDirEntries(t, dir, "taken")
	assertDirEntries(t, filepath.Join(dir, "taken"), "child")
}

func TestWriteJSONAtomicInRoot_MatchesWriteJSONAtomic(t *testing.T) {
	t.Parallel()
	r, dir, _ := openRoot(t)
	v := map[string]any{
		"title": "A <b> & c",
		"z":     []int{3, 1, 2},
		"a":     map[string]string{"y": "1", "x": "2"},
	}
	if err := WriteJSONAtomicInRoot(r, "in-root.json", v); err != nil {
		t.Fatal(err)
	}
	ref := filepath.Join(t.TempDir(), "ref.json")
	if err := WriteJSONAtomic(ref, v); err != nil {
		t.Fatal(err)
	}
	got, want := readFile(t, filepath.Join(dir, "in-root.json")), readFile(t, ref)
	if got != want {
		t.Fatalf("in-root JSON differs:\n got %q\nwant %q", got, want)
	}
	if !strings.HasSuffix(got, "}\n") || !strings.Contains(got, `"A <b> & c"`) {
		t.Fatalf("unexpected formatting: %q", got)
	}

	if err := WriteJSONAtomicInRoot(r, "bad.json", make(chan int)); err == nil {
		t.Fatal("want encode error")
	}
	if _, err := os.Stat(filepath.Join(dir, "bad.json")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("bad.json should not exist: %v", err)
	}
	if err := WriteJSONAtomicInRoot(r, "../escape.json", v); !errors.Is(err, ErrPathTraversal) {
		t.Fatalf("err = %v, want ErrPathTraversal", err)
	}
}

func TestIsPathEscape(t *testing.T) {
	t.Parallel()
	r, dir, outside := openRoot(t)
	symlinkOrSkip(t, outside, filepath.Join(dir, "evil"))
	_, osErr := r.Open("evil/secret.txt")
	if osErr == nil {
		t.Fatal("os.Root opened a path outside the root")
	}
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"os.Root escape", osErr, true},
		{"wrapped", fmt.Errorf("ctx: %w", osErr), true},
		{"joined", errors.Join(errors.New("other"), osErr), true},
		{"not exist", fs.ErrNotExist, false},
		{"plain", errors.New("boom"), false},
	}
	for _, c := range cases {
		if got := isPathEscape(c.err); got != c.want {
			t.Errorf("%s: isPathEscape = %v, want %v", c.name, got, c.want)
		}
	}
	if !bytes.Contains([]byte(osErr.Error()), []byte(pathEscapesMsg)) {
		t.Fatalf("os error text changed: %v", osErr)
	}
}
