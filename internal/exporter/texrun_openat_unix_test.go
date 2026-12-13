//go:build unix

package exporter

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// noFollowRoot returns a root holding a regular file "real", an in-root link "link" -> "real",
// a directory "sub" with "sub/f", and an in-root directory link "sublink" -> "sub".
func noFollowRoot(t *testing.T) (*os.Root, string) {
	t.Helper()
	dir := t.TempDir()
	put(t, dir, "real", "data")
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(dir, "sub"), "f", "nested")
	for link, target := range map[string]string{"link": "real", "sublink": "sub"} {
		if err := os.Symlink(target, filepath.Join(dir, link)); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	return root, dir
}

func readAll(t *testing.T, f *os.File) string {
	t.Helper()
	defer f.Close()
	b, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestReadBackParts(t *testing.T) {
	ok := map[string]int{"f": 1, filepath.Join("a", "b", "f"): 3, "a//f": 2, "a/./f": 2}
	for name, n := range ok {
		parts, err := readBackParts(name)
		if err != nil || len(parts) != n {
			t.Errorf("%q: parts = %q, err = %v, want %d parts", name, parts, err, n)
		}
	}
	for _, name := range []string{"", ".", "..", "sub/..", "../f", "a/../../f", "/etc/passwd"} {
		if parts, err := readBackParts(name); !errors.Is(err, errReadBackRefused) {
			t.Errorf("%q: parts = %q, err = %v, want errReadBackRefused", name, parts, err)
		}
	}
}

// lstatWalkOpen is the darwin/BSD read-back open; it is plain os.Root code, so it is tested on
// every Unix.
func TestLstatWalkOpen_RegularFiles(t *testing.T) {
	root, _ := noFollowRoot(t)
	for name, want := range map[string]string{"real": "data", filepath.Join("sub", "f"): "nested"} {
		f, err := lstatWalkOpen(root, name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := readAll(t, f); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
}

func TestLstatWalkOpen_SymlinksRefused(t *testing.T) {
	root, dir := noFollowRoot(t)
	outside := t.TempDir()
	put(t, outside, "secret", "s")
	if err := os.Symlink(outside, filepath.Join(dir, "out")); err != nil {
		t.Fatal(err)
	}
	if _, err := lstatWalkOpen(root, filepath.Join("sublink", "f")); !errors.Is(err, errReadBackRefused) {
		t.Errorf("in-root parent link: err = %v, want errReadBackRefused", err)
	}
	if f, err := lstatWalkOpen(root, filepath.Join("out", "secret")); err == nil {
		f.Close()
		t.Error("opened through a parent link out of the root")
	}
	// The final component is left to openReadBack's Lstat and same-file checks.
	saved := openReadBackNoFollow
	openReadBackNoFollow = lstatWalkOpen
	t.Cleanup(func() { openReadBackNoFollow = saved })
	if _, _, err := openReadBack(root, "link", 0); !errors.Is(err, errReadBackRefused) {
		t.Errorf("openReadBack(link) err = %v, want errReadBackRefused", err)
	}
	if f, _, err := openReadBack(root, "real", 0); err != nil {
		t.Errorf("openReadBack(real): %v", err)
	} else {
		f.Close()
	}
}

func TestLstatWalkOpen_FIFOsDoNotBlock(t *testing.T) {
	root, dir := noFollowRoot(t)
	mkfifoOrSkip(t, filepath.Join(dir, "fifo"))
	done := make(chan error, 1)
	go func() {
		f, err := lstatWalkOpen(root, "fifo")
		if err == nil {
			f.Close()
		}
		// A FIFO swapped in for the last parent after the Lstat walk: os.Root opens parents
		// with O_DIRECTORY, so this fails with ENOTDIR instead of blocking.
		f, err = root.OpenFile(filepath.Join("fifo", "f"), os.O_RDONLY, 0)
		if err == nil {
			f.Close()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("opened a file under a FIFO")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("opening through a FIFO blocked")
	}
}
