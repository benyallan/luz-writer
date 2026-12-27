package fsutil

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// holdOpen opens path the way a viewer or a virus scanner may: others can read it, but not
// replace, rename or delete it. The returned function closes it.
func holdOpen(t *testing.T, path string) func() {
	t.Helper()
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := syscall.CreateFile(name, syscall.GENERIC_READ, syscall.FILE_SHARE_READ, nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	return func() { _ = syscall.CloseHandle(h) }
}

// LW-293: each case fails at once without the retry.
func TestRename_WaitsForAFileInUse(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, held, from, to string }{
		{"target file", "book.pdf", "new.pdf", "book.pdf"},
		{"file inside the renamed directory", "stage/a.lua", "stage", "entry"},
	} {
		for _, inRoot := range []bool{false, true} {
			dir := t.TempDir()
			for _, f := range []string{"book.pdf", "new.pdf", "stage/a.lua"} {
				p := filepath.Join(dir, f)
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(f), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			from, to := filepath.Join(dir, c.from), filepath.Join(dir, c.to)
			release := holdOpen(t, filepath.Join(dir, c.held))
			if err := os.Rename(from, to); !IsInUse(err) {
				t.Errorf("%s: plain rename = %v, want an in-use error", c.name, err)
			}
			time.AfterFunc(200*time.Millisecond, release)
			if inRoot {
				err = RenameInRoot(root, c.from, c.to)
			} else {
				err = Rename(from, to)
			}
			if err != nil {
				t.Errorf("%s, in root %v: %v", c.name, inRoot, err)
			}
			_ = root.Close()
		}
	}
}
