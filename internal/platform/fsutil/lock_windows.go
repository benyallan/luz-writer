package fsutil

import (
	"errors"
	"fmt"
	"path/filepath"
	"syscall"
)

// errSharingViolation is ERROR_SHARING_VIOLATION.
const errSharingViolation = syscall.Errno(32)

// TryLock takes the lock file name in dir, which must exist, or returns ErrLocked at once. The lock
// ends with release or with the process, also after a crash. The file stays.
func TryLock(dir, name string) (release func(), err error) {
	p, err := syscall.UTF16PtrFromString(filepath.Join(dir, name))
	if err != nil {
		return nil, fmt.Errorf("fsutil: lock: %w", err)
	}
	// Shared with nobody: another open fails.
	h, err := syscall.CreateFile(p, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_ALWAYS, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if errors.Is(err, errSharingViolation) {
		return nil, ErrLocked
	}
	if err != nil {
		return nil, fmt.Errorf("fsutil: lock: %w", err)
	}
	return func() { _ = syscall.CloseHandle(h) }, nil
}
