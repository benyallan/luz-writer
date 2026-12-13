package exporter

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
)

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

// nestedRoot returns a root holding "a/b/f" and an in-root directory link "a/lb" -> "b".
func nestedRoot(t *testing.T) (*os.Root, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "a", "b"), 0o755); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(dir, "a", "b"), "f", "deep")
	if err := os.Symlink("b", filepath.Join(dir, "a", "lb")); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	return root, dir
}

// withTimeout fails the test if fn does not return within 5 seconds.
func withTimeout(t *testing.T, what string, fn func() error) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- fn() }()
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		t.Fatalf("%s blocked", what)
		return nil
	}
}

func TestOpenatNoFollow_DeepNesting(t *testing.T) {
	root, _ := nestedRoot(t)
	f, err := openatNoFollow(root, filepath.Join("a", "b", "f"))
	if err != nil {
		t.Fatal(err)
	}
	if got := readAll(t, f); got != "deep" {
		t.Errorf("a/b/f = %q, want %q", got, "deep")
	}
	if _, err := openatNoFollow(root, filepath.Join("a", "lb", "f")); !errors.Is(err, errReadBackRefused) {
		t.Errorf("a/lb/f: err = %v, want errReadBackRefused", err)
	}
}

// A parent replaced by a FIFO after the Lstat walk is the LW-173 review finding: root.Open(dir)
// would block on it. The openat walk opens parents with O_DIRECTORY|O_NONBLOCK and refuses it.
func TestOpenatNoFollow_FIFOParentRefusedWithoutBlocking(t *testing.T) {
	for _, parent := range []string{"a", filepath.Join("a", "b")} {
		t.Run(parent, func(t *testing.T) {
			root, dir := nestedRoot(t)
			if err := os.RemoveAll(filepath.Join(dir, parent)); err != nil {
				t.Fatal(err)
			}
			mkfifoOrSkip(t, filepath.Join(dir, parent))
			name := filepath.Join("a", "b", "f")
			err := withTimeout(t, "openatNoFollow through a FIFO parent", func() error {
				f, err := openatNoFollow(root, name)
				if err == nil {
					f.Close()
				}
				return err
			})
			if !errors.Is(err, errReadBackRefused) {
				t.Fatalf("err = %v, want errReadBackRefused", err)
			}
			err = withTimeout(t, "openReadBack through a FIFO parent", func() error {
				f, _, err := openReadBack(root, name, 0)
				if err == nil {
					f.Close()
				}
				return err
			})
			if err == nil {
				t.Fatal("openReadBack succeeded through a FIFO parent")
			}
		})
	}
}

// A parent replaced by a symlink, in or out of the root, is refused by the walk itself, without
// relying on an earlier Lstat.
func TestOpenatNoFollow_SymlinkParentRefusedWithoutBlocking(t *testing.T) {
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(outside, "b"), 0o755); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(outside, "b"), "f", "secret")
	for target, desc := range map[string]string{"elsewhere": "in-root", outside: "outside"} {
		t.Run(desc, func(t *testing.T) {
			root, dir := nestedRoot(t)
			if target == "elsewhere" {
				if err := os.Rename(filepath.Join(dir, "a"), filepath.Join(dir, "elsewhere")); err != nil {
					t.Fatal(err)
				}
			} else if err := os.RemoveAll(filepath.Join(dir, "a")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, filepath.Join(dir, "a")); err != nil {
				t.Fatal(err)
			}
			err := withTimeout(t, "openatNoFollow through a symlinked parent", func() error {
				f, err := openatNoFollow(root, filepath.Join("a", "b", "f"))
				if err == nil {
					f.Close()
				}
				return err
			})
			if !errors.Is(err, errReadBackRefused) {
				t.Fatalf("err = %v, want errReadBackRefused", err)
			}
		})
	}
}

func TestOpenatNoFollow_MissingFileIsNotExist(t *testing.T) {
	root, _ := nestedRoot(t)
	for _, name := range []string{"nope", filepath.Join("a", "nope", "f"), filepath.Join("a", "b", "nope")} {
		if _, err := openatNoFollow(root, name); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: err = %v, want fs.ErrNotExist", name, err)
		}
	}
}
