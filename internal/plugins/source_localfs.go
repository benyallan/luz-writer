package plugins

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// LocalFSSourceID is the ID of the local file-system source.
const LocalFSSourceID = "local-fs"

// PackageExt is the file extension of a plugin package.
const PackageExt = ".luzplugin"

// ErrInvalidSource is returned when a source cannot resolve a ref.
var ErrInvalidSource = errors.New("plugins: invalid plugin source reference")

// LocalFSSource installs a .luzplugin file the user picked on disk. Its ref
// is the absolute path of that file.
type LocalFSSource struct{}

// NewLocalFSSource returns the local-fs source.
func NewLocalFSSource() LocalFSSource { return LocalFSSource{} }

// ID returns LocalFSSourceID.
func (LocalFSSource) ID() string { return LocalFSSourceID }

// Fetch checks that ref is an absolute path to a regular file ending in
// .luzplugin (ignoring case) and returns it cleaned. Every failure wraps
// ErrInvalidSource.
func (LocalFSSource) Fetch(ctx context.Context, ref string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if !filepath.IsAbs(ref) {
		return "", fmt.Errorf("%w: %q is not an absolute path", ErrInvalidSource, ref)
	}
	p := filepath.Clean(ref)
	if !strings.EqualFold(filepath.Ext(p), PackageExt) {
		return "", fmt.Errorf("%w: %q is not a %s file", ErrInvalidSource, ref, PackageExt)
	}
	fi, err := os.Stat(p)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrInvalidSource, err)
	}
	if !fi.Mode().IsRegular() {
		return "", fmt.Errorf("%w: %q is not a regular file", ErrInvalidSource, ref)
	}
	return p, nil
}
