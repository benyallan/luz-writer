package exporter

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/benyallan/luz-writer/internal/platform/fsutil"
)

// ErrOutputInUse is wrapped by the error of an export whose finished file could not replace the
// existing one because, as far as Windows tells, another program has it open. The error text is
// meant for the user.
var ErrOutputInUse = errors.New("the file is open in another program or is write-protected; close it there and export again")

// placeOutput renames the staged file tmp over rel, both relative to the project root, and tries
// again for a moment while another program holds the file (fsutil.RenameInRoot).
func placeOutput(projRoot *os.Root, tmp, rel string) error {
	return outputError(rel, fsutil.RenameInRoot(projRoot, tmp, rel), fsutil.IsInUse)
}

// outputError describes the failure err of the rename that puts the output rel in place.
func outputError(rel string, err error, inUse func(error) bool) error {
	switch {
	case err == nil:
		return nil
	case inUse(err):
		slog.Warn("exporter: output not replaced", "output", rel, "error", err)
		return fmt.Errorf("cannot write %q: %w", filepath.ToSlash(rel), ErrOutputInUse)
	}
	return fmt.Errorf("exporter: write %s: rename: %w", rel, err)
}
