package fsutil

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"runtime"

	"github.com/benyallan/luz-writer/internal/platform/ids"
)

// This file adds root-scoped variants of AtomicWriteFile and WriteJSONAtomic. SafeJoin checks a
// path once and returns a string; a symlink swapped in between that check and the later open
// can still redirect the write (check-then-use). The InRoot helpers instead perform every step
// (create temp, rename, remove temp, sync directory) through an *os.Root, which the OS enforces
// at each open: no step can follow a symlink or ".." to a location outside the root.
//
// Symlink semantics, shared with AtomicWriteFile: when the final component of the target path
// is a symlink, the atomic rename replaces the symlink itself with a regular file. Neither
// AtomicWriteFile nor AtomicWriteFileInRoot writes through a symlink to its target, so a link
// that points outside the root is never used to modify the file it points to. Symlinks in the
// directory part of rel are followed by the InRoot helpers only while they stay inside the root.

// pathEscapesMsg is the text of the unexported os error that *os.Root operations wrap (in a
// *fs.PathError) when a name escapes the root. os does not export a sentinel for it.
const pathEscapesMsg = "path escapes from parent"

// AtomicWriteFileInRoot writes data to the file named rel inside root with the same guarantees
// as AtomicWriteFile: rel.tmp.<ulid> is created in the same directory, written, synced, closed
// and renamed over rel; on failure the temp file is removed and rel is left untouched. Every
// filesystem call goes through root, so containment is enforced when each file is opened, not
// only when the path is checked.
//
// rel is user-controlled and is checked lexically like SafeJoin does (no absolute or rooted
// path, no volume name, no ".." segment, no NUL byte). Those inputs, and any rel that the OS
// finds escaping root through a symlink while a step runs, return an error wrapping
// ErrPathTraversal. rel must name a file below root: "" and "." are rejected. The parent
// directory must already exist. perm is applied (subject to the umask) like os.WriteFile.
//
// Concurrent calls for the same rel are safe; the last rename wins. A final component that is a
// symlink is replaced, not written through (see the file comment above).
func AtomicWriteFileInRoot(root *os.Root, rel string, data []byte, perm fs.FileMode) error {
	name, err := rootRelName(root, rel)
	if err != nil {
		return err
	}
	if err := rootAtomicFS(root).writeFile(name, data, perm); err != nil {
		return AsTraversal(err, rel)
	}
	return nil
}

// WriteJSONAtomicInRoot encodes v exactly like WriteJSONAtomic (two-space indent, trailing
// newline, sorted map keys, no HTML escaping) and writes it with AtomicWriteFileInRoot using
// mode 0644.
func WriteJSONAtomicInRoot(root *os.Root, rel string, v any) error {
	data, err := marshalJSON(v)
	if err != nil {
		return fmt.Errorf("fsutil: encode JSON for %s: %w", rel, err)
	}
	return AtomicWriteFileInRoot(root, rel, data, jsonPerm)
}

// rootRelName validates root and rel and returns rel cleaned with the OS separator.
func rootRelName(root *os.Root, rel string) (string, error) {
	if root == nil {
		return "", errors.New("fsutil: atomic write in root: nil root")
	}
	name, err := cleanRelative(rel)
	if err != nil {
		return "", fmt.Errorf("fsutil: atomic write in root: %w", err)
	}
	if name == "." {
		return "", fmt.Errorf("fsutil: atomic write in root: %q names the root directory, not a file", rel)
	}
	return name, nil
}

// rootAtomicFS returns the atomicFS operations bound to root, so that AtomicWriteFileInRoot
// shares the temp-file, cleanup and error handling of AtomicWriteFile.
func rootAtomicFS(root *os.Root) atomicFS {
	return atomicFS{
		newID: ids.New,
		openFile: func(name string, flag int, perm fs.FileMode) (tempFile, error) {
			return root.OpenFile(name, flag, perm)
		},
		rename:  func(o, n string) error { return RenameInRoot(root, o, n) },
		remove:  root.Remove,
		syncDir: func(dir string) { syncRootDir(root, dir) },
	}
}

// syncRootDir fsyncs the directory dir inside root on a best-effort basis, like syncDir.
func syncRootDir(root *os.Root, dir string) {
	if runtime.GOOS == "windows" {
		return
	}
	d, err := root.Open(dir)
	if err != nil {
		return
	}
	_ = d.Sync()
	_ = d.Close()
}

// AsTraversal wraps err, the error of an *os.Root method called on rel, with ErrPathTraversal when
// it was caused by a name escaping the root, and returns it unchanged otherwise (nil included).
func AsTraversal(err error, rel string) error {
	if !isPathEscape(err) {
		return err
	}
	return fmt.Errorf("fsutil: %q escapes the root: %w: %w", rel, ErrPathTraversal, err)
}

// isPathEscape reports whether err, or any error it wraps (including errors.Join members), is
// the os error for a path that escapes an *os.Root.
func isPathEscape(err error) bool {
	if err == nil {
		return false
	}
	if err.Error() == pathEscapesMsg {
		return true
	}
	switch u := err.(type) {
	case interface{ Unwrap() []error }:
		for _, e := range u.Unwrap() {
			if isPathEscape(e) {
				return true
			}
		}
	case interface{ Unwrap() error }:
		return isPathEscape(u.Unwrap())
	}
	return false
}
