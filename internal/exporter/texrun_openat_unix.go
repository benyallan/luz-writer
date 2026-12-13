//go:build unix

package exporter

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// readBackParts splits a read-back name into its path components (ADR-0002 §9). The name must
// be relative and name a file: every component is a plain name, never empty, "." or "..", so a
// component-by-component walk from the root can never leave it.
func readBackParts(name string) ([]string, error) {
	clean := filepath.Clean(name)
	if filepath.IsAbs(clean) {
		return nil, fmt.Errorf("%s: %w: not a relative name", name, errReadBackRefused)
	}
	parts := strings.Split(clean, string(filepath.Separator))
	for _, p := range parts {
		if p == "" || p == "." || p == ".." {
			return nil, fmt.Errorf("%s: %w: not a file name", name, errReadBackRefused)
		}
	}
	return parts, nil
}

// lstatWalkOpen is the read-back open where syscall has no openat (darwin and the BSDs; Linux
// uses openatNoFollow). Every parent directory must Lstat as a real directory, not a link, and
// the file is then opened through the root with O_NONBLOCK. os.Root opens every parent with
// O_DIRECTORY|O_NOFOLLOW, so a FIFO swapped in for a parent fails with ENOTDIR instead of
// blocking, and a link swapped in after the Lstat can only resolve inside the root. openReadBack
// then requires the opened file to be the regular, single-link file its Lstat saw (os.SameFile),
// so a link followed in a race can only reach that same file.
func lstatWalkOpen(root *os.Root, name string) (*os.File, error) {
	parts, err := readBackParts(name)
	if err != nil {
		return nil, err
	}
	prefix := ""
	for _, part := range parts[:len(parts)-1] {
		prefix = filepath.Join(prefix, part)
		info, err := root.Lstat(prefix)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("%s: %w: %s is not a directory (mode %s)", name, errReadBackRefused, prefix, info.Mode().Type())
		}
	}
	return root.OpenFile(filepath.Join(parts...), os.O_RDONLY|syscall.O_NONBLOCK, 0)
}
