package fsutil

import (
	"errors"
	"syscall"
)

// Win32 error codes that package syscall does not name.
const (
	errorSharingViolation    syscall.Errno = 32
	errorCantResolveFilename syscall.Errno = 1921
)

// isSymlinkLoop reports whether err is the OS error for a path with too many symlinks. The
// ELOOP of package syscall is an invented value on Windows: no system call returns it.
func isSymlinkLoop(err error) bool {
	return errors.Is(err, errorCantResolveFilename) || errors.Is(err, syscall.ELOOP)
}

// isTransientRename reports whether a rename that failed with err may work a moment later.
// Windows refuses to replace a file that another handle holds open: another writer of the same
// file, a virus scanner or a sync client. A real lack of permission gives the same error.
func isTransientRename(err error) bool {
	return errors.Is(err, syscall.ERROR_ACCESS_DENIED) || errors.Is(err, errorSharingViolation)
}
