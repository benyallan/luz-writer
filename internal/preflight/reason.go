package preflight

import (
	"errors"
	"syscall"
)

// fsReason says why a file could not be checked or read, without naming any path: diagnostics
// reach the UI in events, and the text of a filesystem error holds the absolute project path
// (I-01). The caller names the file itself, by its project-relative path.
func fsReason(err error) string {
	if errors.Is(err, errNoProjectRoot) || errors.Is(err, errProjectRootClosed) {
		return err.Error()
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return errno.Error()
	}
	return "its path cannot be resolved"
}
