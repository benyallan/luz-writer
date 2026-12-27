package exporter

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/benyallan/luz-writer/internal/platform/fsutil"
	"github.com/benyallan/luz-writer/internal/platform/ids"
)

// ErrOutputInUse is wrapped by the error of an export whose finished file could not replace the
// existing one because, as far as Windows tells, another program has it open. The error text is
// meant for the user.
var ErrOutputInUse = errors.New("it is open in another program or write-protected; close it there and export again")

// stagedOutput is one output of an export: a file or, with dir, a directory. It is written under
// a temporary name next to its place and moved there by placeOutputs.
type stagedOutput struct {
	name     string // the unit, for error messages; "" when there is only one
	output   string // absolute output path
	rel      string // output path relative to the project root, OS separators
	dir      bool
	tmp      string // staged name relative to the project root; "" until staged
	duration time.Duration

	placed      bool
	ours        fs.FileInfo // the entry at the output just after it was placed
	prevDir     fs.FileInfo // the empty directory at the output before that, if any
	prevFile    string      // where the file that was at the output is kept until all are placed
	prevDurable bool        // prevFile is not a temporary name, which a later export removes
}

// wrap wraps err, naming the unit of o.
func (o *stagedOutput) wrap(err error) error {
	if o.name == "" {
		return err
	}
	return fmt.Errorf("unit %s: %w", o.name, err)
}

// stagedName makes the directory of o.rel, removes what killed exports left there and returns a
// new <name>.tmp.<ulid>, the atomic-write temp name (fsutil.SweepTempFiles, removeStaleTemps).
func stagedName(projRoot *os.Root, o *stagedOutput) (string, error) {
	if dir := filepath.Dir(o.rel); dir != "." {
		if err := projRoot.MkdirAll(dir, buildDirPerm); err != nil {
			return "", fmt.Errorf("exporter: create output directory %s: %w", dir, err)
		}
	}
	removeStaleTemps(projRoot, o.rel, o.dir)
	return o.rel + ".tmp." + ids.New(), nil
}

// stageFile writes a file with write under the staged name of o, created exclusively through the
// project root, and syncs it. It records the name in o.tmp once something exists to remove.
func stageFile(projRoot *os.Root, o *stagedOutput, write func(io.Writer) error) error {
	tmp, err := stagedName(projRoot, o)
	if err != nil {
		return err
	}
	f, err := projRoot.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, outputFilePerm)
	if err != nil {
		return fmt.Errorf("exporter: write %s: %w", o.output, err)
	}
	o.tmp = tmp
	err = write(f)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("exporter: write %s: %w", o.output, err)
	}
	return nil
}

// removeStaged removes what is left under the staged names of outs.
func removeStaged(projRoot *os.Root, outs []*stagedOutput) {
	for _, o := range outs {
		if o.tmp != "" {
			_ = projRoot.RemoveAll(o.tmp)
		}
	}
}

// placeOutputs puts every staged output in place, or none: when one fails, the places of the
// ones before it go back to what they were. What is left under the staged names is the caller's
// to remove (removeStaged). Only a crash between two renames can leave some outputs new and
// others old.
func placeOutputs(projRoot *os.Root, outs []*stagedOutput) error {
	for i, o := range outs {
		start := time.Now()
		// Nothing can fail after the last output, so the file it replaces is not kept.
		err := recordPrevious(projRoot, o, i < len(outs)-1)
		if err == nil {
			err = placeStaged(projRoot, o)
		}
		if err != nil {
			err = o.wrap(err)
			for _, p := range slices.Backward(outs[:i+1]) {
				if terr := takeBack(projRoot, p); terr != nil {
					err = fmt.Errorf("%w; %w", err, terr)
				}
			}
			return err
		}
		o.duration += time.Since(start)
	}
	for _, o := range outs {
		if o.prevFile != "" {
			_ = projRoot.Remove(o.prevFile)
		}
	}
	return nil
}

// recordPrevious notes what is at the output of o, for takeBack. With keep, the file about to be
// replaced gets a second name (a hard link, so the output is never missing); a file system
// without links moves it there instead, to a name that survives a crash.
func recordPrevious(projRoot *os.Root, o *stagedOutput, keep bool) error {
	prev, err := projRoot.Lstat(o.rel)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return fmt.Errorf("exporter: write %s: %w", o.output, err)
	case o.dir:
		if prev.IsDir() {
			o.prevDir = prev
		}
		return nil // placeStaged refuses anything but an empty directory
	case !prev.Mode().IsRegular():
		return fmt.Errorf("exporter: write %s: the output is not a regular file (mode %s)", o.output, prev.Mode().Type())
	case !keep:
		return nil
	}
	if name := o.rel + ".tmp." + ids.New(); projRoot.Link(o.rel, name) == nil {
		o.prevFile = name
		return nil
	}
	return movePrevious(projRoot, o)
}

// movePrevious moves the file at the output of o to a name that no export removes.
func movePrevious(projRoot *os.Root, o *stagedOutput) error {
	name := previousName(o.rel)
	if err := outputError(o.rel, fsutil.RenameInRoot(projRoot, o.rel, name), fsutil.IsInUse); err != nil {
		return err
	}
	o.prevFile, o.prevDurable = name, true
	return nil
}

// previousName is the name for a previous version the user may need: it keeps the extension, so
// that it opens like the output, and is not a temporary name (removeStaleTemps).
func previousName(rel string) string {
	ext := filepath.Ext(rel)
	return strings.TrimSuffix(rel, ext) + ".previous-" + ids.New() + ext
}

// takeBack returns the output of o to what recordPrevious found. It moves what this export put
// there back to o.tmp and never touches an entry of someone else. The previous version is
// removed only when it is also at the output; when it cannot be put back, the error names it.
func takeBack(projRoot *os.Root, o *stagedOutput) error {
	cur, err := projRoot.Lstat(o.rel)
	missing := errors.Is(err, fs.ErrNotExist)
	switch {
	case err != nil && !missing:
		return keepPrevious(projRoot, o, err)
	case !missing && !(o.placed && os.SameFile(cur, o.ours)):
		// Never replaced, or replaced by someone else since.
		if o.prevFile == "" && !o.placed {
			return nil
		}
		if prev, err := projRoot.Lstat(o.prevFile); err == nil && os.SameFile(cur, prev) {
			_ = projRoot.Remove(o.prevFile)
			return nil
		}
		return keepPrevious(projRoot, o, errors.New("what is there now may come from another program"))
	case o.prevFile != "":
		if err := fsutil.RenameInRoot(projRoot, o.prevFile, o.rel); err != nil {
			return keepPrevious(projRoot, o, err)
		}
	default:
		if !missing {
			if err := fsutil.RenameInRoot(projRoot, o.rel, o.tmp); err != nil {
				return keepPrevious(projRoot, o, err)
			}
		}
		if o.prevDir != nil {
			if err := projRoot.Mkdir(o.rel, o.prevDir.Mode().Perm()); err != nil {
				return keepPrevious(projRoot, o, err)
			}
			// Mkdir applies the umask and no special bit.
			_ = projRoot.Chmod(o.rel, o.prevDir.Mode()&(fs.ModePerm|fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky))
		}
	}
	syncDirInRoot(projRoot, filepath.Dir(o.rel))
	return nil
}

// keepPrevious is the error of a takeBack that failed with err. The previous version, if there is
// one, gets a name that no later export removes, and the error gives it.
func keepPrevious(projRoot *os.Root, o *stagedOutput, err error) error {
	if o.prevFile == "" {
		return fmt.Errorf("%q could not be put back as it was: %w", filepath.ToSlash(o.rel), err)
	}
	if !o.prevDurable {
		if name := previousName(o.rel); fsutil.RenameInRoot(projRoot, o.prevFile, name) == nil {
			o.prevFile, o.prevDurable = name, true
		}
	}
	return fmt.Errorf("%q could not be put back, its previous version is %q: %w", filepath.ToSlash(o.rel), filepath.ToSlash(o.prevFile), err)
}

// placeStaged renames the staged entry of o into place and syncs the parent directory. A file
// replaces an existing regular file. A directory replaces only a missing entry or an empty real
// directory: rename(2) itself refuses a non-empty directory, a file and a symlink there; where
// the OS cannot rename over an empty directory (Windows), that directory is removed first, which
// also fails if it is no longer empty. The output is then missing until the rename right after
// it; if that fails, takeBack creates the directory again.
func placeStaged(projRoot *os.Root, o *stagedOutput) error {
	place := placeOutput
	if o.dir {
		place = placeOutputDir
	}
	if err := place(projRoot, o.tmp, o.rel); err != nil {
		return err
	}
	// Read after the rename, which may change the file id on FAT.
	o.placed = true
	o.ours, _ = projRoot.Lstat(o.rel)
	syncDirInRoot(projRoot, filepath.Dir(o.rel))
	return nil
}

// placeOutputDir tries once before it retries: Windows refuses to rename over any directory with
// the error it gives for a file in use, and waiting does not help there.
func placeOutputDir(projRoot *os.Root, tmp, rel string) error {
	err := projRoot.Rename(tmp, rel)
	if err == nil {
		return nil
	}
	info, lerr := projRoot.Lstat(rel)
	switch {
	case errors.Is(lerr, fs.ErrNotExist): // only a file of the staged directory can be in use
		return placeOutput(projRoot, tmp, rel)
	case lerr == nil && info.IsDir():
		if rerr := projRoot.Remove(rel); rerr != nil {
			return outputError(rel, rerr, fsutil.IsInUse)
		}
		return placeOutput(projRoot, tmp, rel)
	}
	return fmt.Errorf("exporter: write %s: rename: %w", rel, err)
}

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
