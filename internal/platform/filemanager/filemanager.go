// Package filemanager shows files in the file manager of the operating system.
package filemanager

import (
	"errors"
	"path/filepath"
)

// errNotAbsolute is returned by Reveal for a relative path.
var errNotAbsolute = errors.New("filemanager: path is not absolute")

// Reveal opens the file manager on the directory that holds path, with path selected when the
// file manager supports it. It never opens or runs path itself, not even when path is a
// directory. path must be absolute and must come from the Core (fsutil.SafeJoin), never
// straight from the frontend.
//
// It returns once the file manager was asked to open; it does not wait for the window.
func Reveal(path string) error {
	if !filepath.IsAbs(path) {
		return errNotAbsolute
	}
	return reveal(filepath.Clean(path))
}
