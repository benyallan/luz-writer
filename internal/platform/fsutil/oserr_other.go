//go:build !windows

package fsutil

import (
	"errors"
	"syscall"
)

// isSymlinkLoop reports whether err is the OS error for a path with too many symlinks.
func isSymlinkLoop(err error) bool { return errors.Is(err, syscall.ELOOP) }

// isTransientRename is false: a rename here replaces a file that is open.
func isTransientRename(error) bool { return false }
