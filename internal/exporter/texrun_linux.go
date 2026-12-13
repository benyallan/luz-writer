package exporter

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

func init() { openReadBackNoFollow = openatNoFollow }

const (
	// readBackDirFlags opens one parent directory of a read-back file: never a link, never
	// anything but a directory, and never blocking (a FIFO fails with ENOTDIR first).
	readBackDirFlags = syscall.O_RDONLY | syscall.O_DIRECTORY | syscall.O_NOFOLLOW | syscall.O_NONBLOCK | syscall.O_CLOEXEC
	// readBackFileFlags opens the read-back file itself: never a link, never blocking.
	readBackFileFlags = syscall.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_NONBLOCK | syscall.O_CLOEXEC
)

// openatNoFollow opens name in root for reading without following a link at any component
// (ADR-0002 §9). os.Root.OpenFile ignores a caller's O_NOFOLLOW and resolves symlinks that stay
// inside the root, so the name is walked one component at a time with openat, each relative to
// the fd of the one before, starting at the root's own fd. Parents are opened with
// O_DIRECTORY|O_NOFOLLOW|O_NONBLOCK, so a parent swapped for a link or a FIFO can neither
// redirect nor block the walk; the file is opened with O_NOFOLLOW|O_NONBLOCK. A link anywhere
// (ELOOP) or a parent that is not a directory (ENOTDIR) is refused. The caller re-checks the
// opened file with Fstat.
func openatNoFollow(root *os.Root, name string) (*os.File, error) {
	parts, err := readBackParts(name)
	if err != nil {
		return nil, err
	}
	cur, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	prefix := ""
	for i, part := range parts {
		last := i == len(parts)-1
		prefix = filepath.Join(prefix, part)
		flags := readBackDirFlags
		if last {
			flags = readBackFileFlags
		}
		next, err := openatIn(cur, part, flags, filepath.Join(root.Name(), prefix))
		cur.Close()
		switch {
		case errors.Is(err, syscall.ELOOP):
			return nil, fmt.Errorf("%s: %w: %s is a symbolic link", name, errReadBackRefused, prefix)
		case !last && errors.Is(err, syscall.ENOTDIR):
			return nil, fmt.Errorf("%s: %w: %s is not a directory", name, errReadBackRefused, prefix)
		case err != nil:
			return nil, &os.PathError{Op: "openat", Path: name, Err: err}
		}
		cur = next
	}
	return cur, nil
}

// openatIn opens part relative to the directory dir with flags, retrying on EINTR. path names
// the returned file.
func openatIn(dir *os.File, part string, flags int, path string) (*os.File, error) {
	sc, err := dir.SyscallConn()
	if err != nil {
		return nil, err
	}
	fd := -1
	var openErr error
	ctlErr := sc.Control(func(dfd uintptr) {
		for {
			fd, openErr = syscall.Openat(int(dfd), part, flags, 0)
			if !errors.Is(openErr, syscall.EINTR) {
				return
			}
		}
	})
	if ctlErr != nil {
		return nil, ctlErr
	}
	if openErr != nil {
		return nil, openErr
	}
	return os.NewFile(uintptr(fd), path), nil
}
