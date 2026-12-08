package fsutil

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/benyallan/luz-writer/internal/platform/ids"
)

// tempMarker separates the target name from the ULID in the temp files that AtomicWriteFile and
// AtomicWriteFileInRoot create: <name>.tmp.<ulid>.
const tempMarker = ".tmp."

// SweepTempFiles removes the temp files that an interrupted atomic write (a crash or a kill
// between create and rename) left behind in the given directories of root, and returns how many
// it removed.
//
// Only regular files whose name is <name>.tmp.<ulid> are removed, where <name> is non-empty and
// <ulid> is a 26-character ULID accepted by ids.IsValid: exactly the names the atomic writers
// create. Every other entry is left untouched, including directories, symlinks (even with a
// matching name) and files such as "a.tmp", "a.tmp.bak" or "a.tmp.<ulid>.json".
//
// Each dir is relative to root, is checked like SafeJoin checks a path, and is scanned
// non-recursively; with no dirs, root itself is scanned. A dir that does not exist is skipped.
// A dir that escapes root (lexically or through a symlink) yields an error wrapping
// ErrPathTraversal. The sweep goes on after a failure: the errors of every dir and file are
// joined and returned together with the count of files that were removed.
//
// Call it only while no atomic write is running under root (for example when a project is
// opened, before anything writes to it): the temp file of a write in flight matches the pattern
// and would be removed, which makes that write fail at its rename.
func SweepTempFiles(root *os.Root, dirs ...string) (removed int, err error) {
	if root == nil {
		return 0, errors.New("fsutil: sweep temp files: nil root")
	}
	if len(dirs) == 0 {
		dirs = []string{"."}
	}
	var errs []error
	for _, dir := range dirs {
		n, dirErr := sweepDir(root, dir)
		removed += n
		if dirErr != nil {
			errs = append(errs, dirErr)
		}
	}
	return removed, errors.Join(errs...)
}

// sweepDir removes the atomic-write temp files directly inside dir.
func sweepDir(root *os.Root, dir string) (int, error) {
	name, err := cleanRelative(dir)
	if err != nil {
		return 0, fmt.Errorf("fsutil: sweep temp files: %w", err)
	}
	d, err := root.Open(name)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return 0, nil
		}
		return 0, asTraversal(fmt.Errorf("fsutil: sweep temp files: open %q: %w", dir, err), dir)
	}
	entries, err := d.ReadDir(-1)
	_ = d.Close()
	if err != nil {
		return 0, fmt.Errorf("fsutil: sweep temp files: read %q: %w", dir, err)
	}

	removed := 0
	var errs []error
	for _, e := range entries {
		if !e.Type().IsRegular() || !isAtomicTempName(e.Name()) {
			continue
		}
		p := filepath.Join(name, e.Name())
		if err := root.Remove(p); err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, asTraversal(fmt.Errorf("fsutil: sweep temp files: remove %q: %w", p, err), p))
			}
			continue
		}
		removed++
	}
	return removed, errors.Join(errs...)
}

// isAtomicTempName reports whether base has the form <name>.tmp.<ulid> with a non-empty name
// and a ULID valid for ids.IsValid.
func isAtomicTempName(base string) bool {
	i := strings.LastIndex(base, tempMarker)
	if i <= 0 {
		return false
	}
	return ids.IsValid(base[i+len(tempMarker):])
}
