package exporter

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/benyallan/luz-writer/internal/platform/fsutil"
	"github.com/benyallan/luz-writer/internal/preflight"
)

// This file implements step 1 of the pdf pipeline (spec04 §3.1, invariant I-04): every export
// run gets its own build directory <projectRoot>/build/<profileId>-<runId>/, the referenced
// project assets are copied read-only under its assets/ subtree, and the generated .tex files
// are written into it. Nothing is ever written outside that directory.
//
// Containment is enforced by *os.Root handles, not only by path checks: the workspace keeps
// one root on <projectRoot>/build (used to create and remove the run directory) and one on the
// run directory itself (used for every write). The OS checks each open made through a root, so
// a symlink or ".." swapped in after a check cannot redirect a write outside it (LW-116).

const (
	// buildDirName is the directory under the project root that holds every run directory.
	buildDirName = "build"
	// assetsDirName is the project directory whose files LinkAssets accepts, and the
	// directory inside the workspace where they are placed at the same relative path.
	assetsDirName = fsutil.AssetsDir
	// runIDTimeLayout is the timestamp part of a RunID (UTC, sortable, no separators that
	// are special in TeX or on Windows).
	runIDTimeLayout = "20060102T150405Z"
	// runIDRandBytes is the number of random bytes in a RunID (6 hex chars).
	runIDRandBytes = 3
	// maxRunIDAttempts bounds how many RunIDs NewBuildWorkspace tries when the run directory
	// it picked already exists (another run of the same profile in the same second with the
	// same random suffix).
	maxRunIDAttempts = 16
	// buildFilePerm is the mode of files written with WriteFile.
	buildFilePerm fs.FileMode = 0o644
	// copiedAssetPerm is the mode of assets copied into the workspace: read-only.
	copiedAssetPerm fs.FileMode = 0o444
	// buildDirPerm is the mode of directories created inside the workspace.
	buildDirPerm fs.FileMode = 0o755
)

// ErrWorkspaceClosed is returned by LinkAssets and WriteFile after Cleanup or Close, and by every
// method of a BuildWorkspace that was not made by NewBuildWorkspace.
var ErrWorkspaceClosed = errors.New("exporter: build workspace is closed")

// BuildWorkspace is the isolated directory of one export run.
//
// Dir is the absolute path <projectRoot>/build/<ProfileID>-<RunID>. RunID is a UTC timestamp
// (runIDTimeLayout) followed by "-" and 6 random lowercase hex characters, so two runs of the
// same profile never share a directory.
//
// A BuildWorkspace is safe for concurrent use. The zero value is not usable: create one with
// NewBuildWorkspace and always call Cleanup or Close when the run ends, also on error or cancellation.
type BuildWorkspace struct {
	Dir       string
	RunID     string
	ProfileID string

	mu        sync.Mutex
	buildRoot *os.Root // <projectRoot>/build; nil after Cleanup or Close
	root      *os.Root // Dir; nil after Cleanup or Close
	name      string   // base name of Dir inside buildRoot
}

// NewBuildWorkspace creates <projectRoot>/build/<profileID>-<runID>/ and returns its workspace.
// The build directory is created when missing.
//
// profileID must be a single path segment (non-empty, not "." or "..", no "/", "\" or NUL);
// any other value returns an error wrapping fsutil.ErrPathTraversal. So does a build directory
// that resolves outside projectRoot (for example a "build" symlink pointing elsewhere). If a
// later step fails, the partly created run directory is removed before returning.
func NewBuildWorkspace(projectRoot, profileID string) (*BuildWorkspace, error) {
	if err := checkSegment(profileID); err != nil {
		return nil, fmt.Errorf("exporter: build workspace: profile id: %w", err)
	}
	if projectRoot == "" {
		return nil, errors.New("exporter: build workspace: empty project root")
	}
	// Lexical and symlink check of build/ (classifies an escaping "build" link as
	// ErrPathTraversal); the root operations below enforce containment again at open time.
	buildDir, err := fsutil.SafeJoin(projectRoot, buildDirName)
	if err != nil {
		return nil, fmt.Errorf("exporter: build workspace: %w", err)
	}

	projRoot, err := os.OpenRoot(projectRoot)
	if err != nil {
		return nil, fmt.Errorf("exporter: build workspace: open project root: %w", err)
	}
	defer projRoot.Close()
	if err := projRoot.Mkdir(buildDirName, buildDirPerm); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, fmt.Errorf("exporter: build workspace: create %s: %w", buildDirName, err)
	}
	buildRoot, err := projRoot.OpenRoot(buildDirName)
	if err != nil {
		return nil, fmt.Errorf("exporter: build workspace: open %s: %w", buildDirName, err)
	}

	runID, name, err := mkdirRun(buildRoot, profileID)
	if err != nil {
		buildRoot.Close()
		return nil, err
	}
	root, err := buildRoot.OpenRoot(name)
	if err != nil {
		_ = buildRoot.RemoveAll(name)
		buildRoot.Close()
		return nil, fmt.Errorf("exporter: build workspace: open %s: %w", name, err)
	}
	return &BuildWorkspace{
		Dir:       filepath.Join(buildDir, name),
		RunID:     runID,
		ProfileID: profileID,
		buildRoot: buildRoot,
		root:      root,
		name:      name,
	}, nil
}

// mkdirRun creates the run directory <profileID>-<runID> inside buildRoot, retrying with a new
// RunID while the name is taken. Mkdir fails when the name exists, so concurrent callers can
// never be handed the same directory.
func mkdirRun(buildRoot *os.Root, profileID string) (runID, name string, err error) {
	for range maxRunIDAttempts {
		runID, err = newRunID(time.Now())
		if err != nil {
			return "", "", err
		}
		name = profileID + "-" + runID
		err = buildRoot.Mkdir(name, buildDirPerm)
		if err == nil {
			return runID, name, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return "", "", fmt.Errorf("exporter: build workspace: create %s: %w", name, err)
		}
	}
	return "", "", fmt.Errorf("exporter: build workspace: no free run directory for profile %q after %d attempts: %w",
		profileID, maxRunIDAttempts, fs.ErrExist)
}

// newRunID returns the RunID for a run started at now: the UTC timestamp, "-" and 6 random
// lowercase hex characters.
func newRunID(now time.Time) (string, error) {
	var b [runIDRandBytes]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("exporter: build workspace: run id: %w", err)
	}
	return now.UTC().Format(runIDTimeLayout) + "-" + hex.EncodeToString(b[:]), nil
}

// checkSegment rejects anything that is not a single, plain path segment (fsutil.CheckSegment).
func checkSegment(s string) error { return fsutil.CheckSegment(s) }

// LinkAssets makes the project assets named by rel available inside the workspace.
//
// Each rel is a project-relative path under assets/ (the form of bookImage.assetPath, for
// example "assets/fig/a.png"); it is placed at the same relative path inside Dir, so the paths
// that texgen writes into \includegraphics resolve from the build directory unchanged.
//
// Every asset is a read-only (0444) copy, never a symlink: kpathsea's openout_any=p does not
// stop TeX from opening a relative path such as assets/x.png for writing, so a symlink would
// let a document overwrite the project file through the build directory (I-04). The source is
// read through an *os.Root on projectRoot, so it cannot be a file outside the project even if
// a symlink is swapped in after the checks.
//
// rel is validated on both sides: in the project with fsutil.SafeJoin (absolute paths, ".."
// segments and symlinks resolving outside projectRoot are refused) and in the workspace by
// fsutil.SafeJoin on its parent directory and by the workspace root. A rel that fails either check, or that is not below assets/, returns an
// error wrapping fsutil.ErrPathTraversal. The source must be a regular file. Duplicates in rel
// are copied once; an asset already present in the workspace is an error (fs.ErrExist).
//
// LinkAssets validates every rel before creating anything, so an invalid entry leaves the
// workspace untouched. An I/O error part way leaves the assets copied so far in place; Cleanup
// removes them with the rest of the workspace.
func (b *BuildWorkspace) LinkAssets(projectRoot string, rel []string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.root == nil {
		return ErrWorkspaceClosed
	}

	type asset struct{ rel, dst string }
	names := slices.Clone(rel)
	slices.Sort(names)
	names = slices.Compact(names)
	assets := make([]asset, 0, len(names))
	for _, r := range names {
		dst, err := assetName(r)
		if err != nil {
			return fmt.Errorf("exporter: link asset: %w", err)
		}
		if _, err := fsutil.SafeJoin(projectRoot, r); err != nil {
			return fmt.Errorf("exporter: link asset: %w", err)
		}
		// The parent directory only: the final name is created exclusively below, so an
		// existing entry there (of any kind) is reported as fs.ErrExist, never followed.
		if _, err := fsutil.SafeJoin(b.Dir, path.Dir(r)); err != nil {
			return fmt.Errorf("exporter: link asset: %w", err)
		}
		assets = append(assets, asset{rel: r, dst: dst})
	}

	projRoot, err := os.OpenRoot(projectRoot)
	if err != nil {
		return fmt.Errorf("exporter: link asset: open project root: %w", err)
	}
	defer projRoot.Close()
	for _, a := range assets {
		if err := b.copyAsset(projRoot, a.dst); err != nil {
			return fmt.Errorf("exporter: link asset %q: %w", a.rel, err)
		}
	}
	return nil
}

// PlaceInputs places the project files a custom preamble reads at the same relative paths inside
// Dir, as read-only copies made like those of LinkAssets. A TeX file is written from the text
// that was collected, not read again. Unlike LinkAssets it accepts paths outside assets/: only a
// custom preamble has inputs, and that is custom TeX, which needs the trust confirmation when
// there is no OS sandbox (ADR-0002 §4). Each path is checked with fsutil.SafeJoin in the project
// and in the workspace before anything is created; an entry already there is an error
// (fs.ErrExist).
func (b *BuildWorkspace) PlaceInputs(projectRoot string, inputs []preflight.TexInput) error {
	if len(inputs) == 0 {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.root == nil {
		return ErrWorkspaceClosed
	}
	for _, in := range inputs {
		if _, err := fsutil.SafeJoin(projectRoot, in.Path); err != nil {
			return fmt.Errorf("exporter: place preamble input: %w", err)
		}
		if _, err := fsutil.SafeJoin(b.Dir, path.Dir(in.Path)); err != nil {
			return fmt.Errorf("exporter: place preamble input: %w", err)
		}
	}
	projRoot, err := os.OpenRoot(projectRoot)
	if err != nil {
		return fmt.Errorf("exporter: place preamble input: open project root: %w", err)
	}
	defer projRoot.Close()
	for _, in := range inputs {
		name := filepath.FromSlash(in.Path)
		if in.TeX {
			err = b.createReadOnly(name, strings.NewReader(in.Source))
		} else {
			err = b.copyAsset(projRoot, name)
		}
		if err != nil {
			return fmt.Errorf("exporter: place preamble input %q: %w", in.Path, err)
		}
	}
	return nil
}

// assetName checks that rel is a clean relative path below assets/ (fsutil.CheckAssetPath, the
// rule preflight PF-AST-004 shares) and returns it with the OS separator.
func assetName(rel string) (string, error) {
	if err := fsutil.CheckAssetPath(rel); err != nil {
		return "", err
	}
	return filepath.FromSlash(rel), nil
}

// copyAsset copies the regular file name of projRoot to the same name in the workspace,
// read-only. The source is opened and checked through projRoot and the copy is created
// exclusively through the workspace root; on failure the partial copy is removed.
func (b *BuildWorkspace) copyAsset(projRoot *os.Root, name string) error {
	in, err := projRoot.Open(name)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("not a regular file (mode %s)", info.Mode().Type())
	}
	return b.createReadOnly(name, in)
}

// createReadOnly writes r to the new, read-only file name of the workspace, creating its parent
// directories. An existing entry is an error (fs.ErrExist); a partial file is removed.
func (b *BuildWorkspace) createReadOnly(name string, r io.Reader) (err error) {
	if err := b.root.MkdirAll(filepath.Dir(name), buildDirPerm); err != nil {
		return err
	}
	out, err := b.root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, copiedAssetPerm)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			_ = b.root.Remove(name)
		}
	}()
	_, err = io.Copy(out, r)
	return err
}

// WriteFile writes data to name inside the workspace atomically, with mode 0644, creating the
// parent directories. name is a slash-separated relative path ("a/b.tex", never `a\b.tex`:
// fsutil rejects backslashes on every OS, LW-124) whose directory is checked with fsutil.SafeJoin
// against Dir; the file is written with fsutil.AtomicWriteFileInRoot through the workspace root, so it can never land
// outside Dir; an absolute name, a ".." segment or a symlink leading outside returns an error
// wrapping fsutil.ErrPathTraversal. A final component that is a symlink is replaced by the new
// file, never written through.
func (b *BuildWorkspace) WriteFile(name string, data []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.root == nil {
		return ErrWorkspaceClosed
	}
	// The whole name first: path.Dir sees no directory in `C:\x.tex`, but filepath.Dir does on
	// Windows.
	if err := fsutil.CheckRelPath(name); err != nil {
		return fmt.Errorf("exporter: write build file: %w", err)
	}
	// SafeJoin checks the parent directory; the final component is checked by
	// AtomicWriteFileInRoot, which replaces a symlink instead of following it.
	// SafeJoin takes slash-separated paths (it rejects `\`), so check the slash form.
	if _, err := fsutil.SafeJoin(b.Dir, path.Dir(name)); err != nil {
		return fmt.Errorf("exporter: write build file: %w", err)
	}
	if dir := filepath.Dir(filepath.FromSlash(name)); dir != "." {
		if err := b.root.MkdirAll(dir, buildDirPerm); err != nil {
			return fmt.Errorf("exporter: write build file %q: %w", name, err)
		}
	}
	if err := b.makeReplaceable(filepath.FromSlash(name)); err != nil {
		return fmt.Errorf("exporter: write build file %q: %w", name, err)
	}
	if err := fsutil.AtomicWriteFileInRoot(b.root, name, data, buildFilePerm); err != nil {
		return fmt.Errorf("exporter: write build file: %w", err)
	}
	return nil
}

// makeReplaceable makes the regular file name of the workspace writable when it is read-only, like
// an asset copy: Windows does not rename over a read-only file.
func (b *BuildWorkspace) makeReplaceable(name string) error {
	info, err := b.root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o200 != 0 {
		return nil // nothing to do here; the write reports its own problems
	}
	return b.root.Chmod(name, buildFilePerm)
}

// Close releases the handles of the workspace and keeps its directory and files, for a failed
// build whose logs the user may need. Like Cleanup it is idempotent, and afterwards every method
// that writes or reads returns ErrWorkspaceClosed; Cleanup then removes nothing and returns nil.
func (b *BuildWorkspace) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	var errs []error
	if b.root != nil {
		errs = append(errs, b.root.Close())
		b.root = nil
	}
	if b.buildRoot != nil {
		errs = append(errs, b.buildRoot.Close())
		b.buildRoot = nil
	}
	return errors.Join(errs...)
}

// Cleanup removes the workspace directory and everything in it, and releases its handles.
// A symlink inside it is removed as a link; whatever it points to is not touched.
// Removal goes through the root on <projectRoot>/build, so it cannot reach outside it.
// Cleanup is idempotent: later calls return nil. After Cleanup, LinkAssets and WriteFile
// return ErrWorkspaceClosed.
func (b *BuildWorkspace) Cleanup() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.buildRoot == nil {
		return nil
	}
	var errs []error
	if b.root != nil {
		errs = append(errs, b.root.Close())
		b.root = nil
	}
	if err := b.buildRoot.RemoveAll(b.name); err != nil {
		errs = append(errs, fmt.Errorf("exporter: remove build workspace %s: %w", b.Dir, err))
	}
	errs = append(errs, b.buildRoot.Close())
	b.buildRoot = nil
	return errors.Join(errs...)
}
