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

func TestOpenatNoFollow_RegularFiles(t *testing.T) {
	root, _ := noFollowRoot(t)
	if openReadBackNoFollow == nil {
		t.Fatal("openReadBack does not use O_NOFOLLOW on Linux")
	}
	for name, want := range map[string]string{"real": "data", filepath.Join("sub", "f"): "nested"} {
		f, err := openatNoFollow(root, name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := readAll(t, f); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
		f, _, err = openReadBack(root, name, 0)
		if err != nil {
			t.Fatalf("openReadBack(%s): %v", name, err)
		}
		readAll(t, f)
	}
}

// os.Root.OpenFile would follow "link" to "real", even with O_NOFOLLOW. openat(O_NOFOLLOW)
// refuses it with the read-back's link refusal.
func TestOpenatNoFollow_InRootSymlinkRefused(t *testing.T) {
	root, _ := noFollowRoot(t)
	f, err := openatNoFollow(root, "link")
	if err == nil {
		f.Close()
		t.Fatal("opened an in-root symlink")
	}
	if !errors.Is(err, errReadBackRefused) {
		t.Fatalf("err = %v, want errReadBackRefused", err)
	}
	if _, _, err := openReadBack(root, "link", 0); !errors.Is(err, errReadBackRefused) {
		t.Fatalf("openReadBack err = %v, want errReadBackRefused", err)
	}
}

func TestOpenatNoFollow_SymlinkedParentRefused(t *testing.T) {
	root, dir := noFollowRoot(t)
	outside := t.TempDir()
	put(t, outside, "secret", "s")
	if err := os.Symlink(outside, filepath.Join(dir, "out")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{filepath.Join("sublink", "f"), filepath.Join("out", "secret")} {
		f, err := openatNoFollow(root, name)
		if err == nil {
			f.Close()
			t.Fatalf("%s: opened through a symlinked parent", name)
		}
		if _, _, err := openReadBack(root, name, 0); err == nil {
			t.Fatalf("openReadBack(%s) succeeded through a symlinked parent", name)
		}
	}
	if _, err := openatNoFollow(root, filepath.Join("sublink", "f")); !errors.Is(err, errReadBackRefused) {
		t.Errorf("in-root parent link: err = %v, want errReadBackRefused", err)
	}
}

func TestOpenatNoFollow_BadNames(t *testing.T) {
	root, _ := noFollowRoot(t)
	for _, name := range []string{".", "..", "sub/..", ""} {
		f, err := openatNoFollow(root, name)
		if err == nil {
			f.Close()
			t.Errorf("%q opened", name)
		}
	}
}

func TestOpenatNoFollow_FIFODoesNotBlock(t *testing.T) {
	root, dir := noFollowRoot(t)
	mkfifoOrSkip(t, filepath.Join(dir, "fifo"))
	done := make(chan error, 2)
	go func() {
		f, err := openatNoFollow(root, "fifo")
		if err == nil {
			f.Close()
		}
		_, _, err = openReadBack(root, "fifo", 0)
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, errReadBackRefused) {
			t.Fatalf("openReadBack(fifo) err = %v, want errReadBackRefused", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("opening a FIFO blocked")
	}
}
