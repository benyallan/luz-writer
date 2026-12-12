package exporter

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

func init() { openReadBackNoFollow = openatNoFollow }

// openatNoFollow opens name in root for reading without following a link at its last component
// (ADR-0002 §9). os.Root.OpenFile ignores a caller's O_NOFOLLOW and resolves symlinks that stay
// inside the root, so the parent directory is opened through root and the file with
// openat(O_NOFOLLOW) relative to it. Every directory on the way must be a real directory, not a
// link. A link at the last component (ELOOP) is refused like any other link; O_NONBLOCK keeps a
// FIFO from blocking. The caller re-checks the opened file with Fstat.
func openatNoFollow(root *os.Root, name string) (*os.File, error) {
	name = filepath.Clean(name)
	dir, base := filepath.Split(name)
	if base == "" || base == "." || base == ".." || strings.ContainsRune(base, filepath.Separator) {
		return nil, fmt.Errorf("%s: %w: not a file name", name, errReadBackRefused)
	}
	dir = filepath.Clean(dir)
	if dir != "." {
		prefix := ""
		for _, part := range strings.Split(dir, string(filepath.Separator)) {
			prefix = filepath.Join(prefix, part)
			info, err := root.Lstat(prefix)
			if err != nil {
				return nil, err
			}
			if !info.IsDir() {
				return nil, fmt.Errorf("%s: %w: %s is not a directory (mode %s)", name, errReadBackRefused, prefix, info.Mode().Type())
			}
		}
	}
	parent, err := root.Open(dir)
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	sc, err := parent.SyscallConn()
	if err != nil {
		return nil, err
	}
	fd := -1
	var openErr error
	ctlErr := sc.Control(func(pfd uintptr) {
		for {
			fd, openErr = syscall.Openat(int(pfd), base, syscall.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
			if !errors.Is(openErr, syscall.EINTR) {
				return
			}
		}
	})
	if ctlErr != nil {
		return nil, ctlErr
	}
	if errors.Is(openErr, syscall.ELOOP) {
		return nil, fmt.Errorf("%s: %w: a symbolic link", name, errReadBackRefused)
	}
	if openErr != nil {
		return nil, &os.PathError{Op: "openat", Path: name, Err: openErr}
	}
	return os.NewFile(uintptr(fd), filepath.Join(root.Name(), name)), nil
}
