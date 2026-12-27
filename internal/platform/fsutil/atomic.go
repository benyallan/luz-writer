package fsutil

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/benyallan/luz-writer/internal/platform/ids"
)

// jsonPerm is the mode WriteJSONAtomic creates files with (before the umask).
const jsonPerm fs.FileMode = 0o644

// AtomicWriteFile writes data to path so that readers see either the old content or the new
// content, never a partial file. It writes <path>.tmp.<ulid> in the same directory, calls
// Sync on it, closes it and renames it over path. On any error the temp file is removed and
// path is left untouched.
//
// perm is applied (subject to the umask) to the new file, like os.WriteFile. Concurrent
// calls for the same path are safe: each uses its own temp file and the last rename wins.
// On Windows a rename that finds path in use is tried again for up to renameRetryTime. After
// the rename the parent directory is synced on a best-effort basis (not on Windows).
func AtomicWriteFile(path string, data []byte, perm fs.FileMode) error {
	return osAtomicFS().writeFile(path, data, perm)
}

// WriteJSONAtomic encodes v as JSON and writes it with AtomicWriteFile (mode 0644).
//
// The output is deterministic: two-space indent, a single trailing newline, map keys sorted
// (encoding/json), struct fields in declaration order, and no HTML escaping, so "<", ">" and
// "&" stay readable in project files.
func WriteJSONAtomic(path string, v any) error {
	data, err := marshalJSON(v)
	if err != nil {
		return fmt.Errorf("fsutil: encode JSON for %s: %w", path, err)
	}
	return AtomicWriteFile(path, data, jsonPerm)
}

func marshalJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil { // Encode appends the trailing "\n"
		return nil, err
	}
	return buf.Bytes(), nil
}

// tempFile is the part of *os.File that AtomicWriteFile uses; tests substitute failing ones.
type tempFile interface {
	Write(p []byte) (int, error)
	Sync() error
	Close() error
}

// atomicFS holds the filesystem operations AtomicWriteFile depends on, so tests can inject
// failures at each step. The production value comes from osAtomicFS and is never mutated.
type atomicFS struct {
	newID    func() string
	openFile func(name string, flag int, perm fs.FileMode) (tempFile, error)
	rename   func(oldpath, newpath string) error
	remove   func(name string) error
	syncDir  func(dir string)
}

func osAtomicFS() atomicFS {
	return atomicFS{
		newID: ids.New,
		openFile: func(name string, flag int, perm fs.FileMode) (tempFile, error) {
			return os.OpenFile(name, flag, perm)
		},
		rename:  Rename,
		remove:  os.Remove,
		syncDir: syncDir,
	}
}

// Rename is os.Rename, repeated for up to renameRetryTime while Windows refuses it because another
// program holds a file open (see IsInUse). On other systems it is plain os.Rename.
func Rename(oldpath, newpath string) error {
	return retryRename(os.Rename, isTransientRename)(oldpath, newpath)
}

// RenameInRoot is root.Rename with the retry of Rename.
func RenameInRoot(root *os.Root, oldname, newname string) error {
	return retryRename(root.Rename, isTransientRename)(oldname, newname)
}

// IsInUse reports whether a rename failed with the error Windows gives when another program holds
// a file open. Windows gives the same error for a file that may not be written, so a message must
// name both causes. It is always false on other systems, where an open file can be replaced.
func IsInUse(err error) bool { return isTransientRename(err) }

// renameRetryTime bounds how long retryRename keeps trying. On Windows a lasting refusal, such as
// a read-only target, costs all of it, and the caller holds its locks meanwhile.
const renameRetryTime = 2 * time.Second

// retryRename returns rename, repeated with growing pauses while it fails with an error that
// transient accepts, for renameRetryTime in all. The last error is returned.
func retryRename(rename func(oldpath, newpath string) error, transient func(error) bool) func(oldpath, newpath string) error {
	return func(oldpath, newpath string) error {
		deadline := time.Now().Add(renameRetryTime)
		pause := time.Millisecond
		for {
			err := rename(oldpath, newpath)
			if err == nil || !transient(err) || !time.Now().Add(pause).Before(deadline) {
				return err
			}
			time.Sleep(pause)
			pause = min(2*pause, 10*time.Millisecond)
		}
	}
}

func (a atomicFS) writeFile(path string, data []byte, perm fs.FileMode) (err error) {
	tmp := path + ".tmp." + a.newID()
	f, err := a.openFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return fmt.Errorf("fsutil: atomic write %s: create temp: %w", path, err)
	}

	closed := false
	defer func() {
		if err == nil {
			return
		}
		if !closed {
			_ = f.Close()
		}
		if rmErr := a.remove(tmp); rmErr != nil && !errors.Is(rmErr, fs.ErrNotExist) {
			err = errors.Join(err, fmt.Errorf("fsutil: remove temp %s: %w", tmp, rmErr))
		}
	}()

	if _, err = f.Write(data); err != nil {
		return fmt.Errorf("fsutil: atomic write %s: write: %w", path, err)
	}
	if err = f.Sync(); err != nil {
		return fmt.Errorf("fsutil: atomic write %s: sync: %w", path, err)
	}
	closed = true
	if err = f.Close(); err != nil {
		return fmt.Errorf("fsutil: atomic write %s: close: %w", path, err)
	}
	if err = a.rename(tmp, path); err != nil {
		return fmt.Errorf("fsutil: atomic write %s: rename: %w", path, err)
	}
	a.syncDir(filepath.Dir(path))
	return nil
}

// syncDir fsyncs dir so the rename itself survives a crash. It is best effort: the new
// content is already in place, so a failure here is not reported. Windows cannot open a
// directory for syncing, so it is skipped there.
func syncDir(dir string) {
	if runtime.GOOS == "windows" {
		return
	}
	d, err := os.Open(dir)
	if err != nil {
		return
	}
	_ = d.Sync()
	_ = d.Close()
}
