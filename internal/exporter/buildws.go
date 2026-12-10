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
)

// This file implements step 1 of the pdf pipeline (spec04 §3.1, invariant I-04): every export
// run gets its own build directory <projectRoot>/build/<profileId>-<runId>/, the referenced
// project assets are made available under its assets/ subtree, and the generated .tex files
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
	assetsDirName = "assets"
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
	// copiedAssetPerm is the mode of assets copied (not linked) into the workspace: read-only.
	copiedAssetPerm fs.FileMode = 0o444
	// buildDirPerm is the mode of directories created inside the workspace.
	buildDirPerm fs.FileMode = 0o755
)

// ErrWorkspaceClosed is returned by LinkAssets and WriteFile after Cleanup, and by every
// method of a BuildWorkspace that was not made by NewBuildWorkspace.
var ErrWorkspaceClosed = errors.New("exporter: build workspace is closed")

// BuildWorkspace is the isolated directory of one export run.
//
// Dir is the absolute path <projectRoot>/build/<ProfileID>-<RunID>. RunID is a UTC timestamp
// (runIDTimeLayout) followed by "-" and 6 random lowercase hex characters, so two runs of the
// same profile never share a directory.
//
// A BuildWorkspace is safe for concurrent use. The zero value is not usable: create one with
// NewBuildWorkspace and always call Cleanup when the run ends, also on error or cancellation.
type BuildWorkspace struct {
	Dir       string
	RunID     string
	ProfileID string

	mu        sync.Mutex
	buildRoot *os.Root // <projectRoot>/build; nil after Cleanup
	root      *os.Root // Dir; nil after Cleanup
	name      string   // base name of Dir inside buildRoot
	// symlink creates the link name (relative to root) pointing at target. It is a field so
	// tests can force the copy fallback used where symlinks are not allowed (Windows).
	symlink func(root *os.Root, target, name string) error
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
		symlink:   (*os.Root).Symlink,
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

// checkSegment rejects anything that is not a single, plain path segment.
func checkSegment(s string) error {
	if s == "" || s == "." || s == ".." || strings.ContainsAny(s, "/\\\x00") || !filepath.IsLocal(s) {
		return fmt.Errorf("%q is not a single path segment: %w", s, fsutil.ErrPathTraversal)
	}
	return nil
}

// LinkAssets makes the project assets named by rel available inside the workspace.
//
// Each rel is a project-relative path under assets/ (the form of bookImage.assetPath, for
// example "assets/fig/a.png"); it is placed at the same relative path inside Dir, so the paths
// that texgen writes into \includegraphics resolve from the build directory unchanged. Each
// asset is a symlink to the project file; where symlinks cannot be created (Windows without
// the privilege, some filesystems) the file is copied instead and made read-only (0444).
//
// rel is validated on both sides: in the project with fsutil.SafeJoin (absolute paths, ".."
// segments and symlinks resolving outside projectRoot are refused) and in the workspace by the
// workspace root. A rel that fails either check, or that is not below assets/, returns an
// error wrapping fsutil.ErrPathTraversal. The source must be a regular file. Duplicates in rel
// are linked once; an asset already present in the workspace is an error.
//
// LinkAssets validates every rel before creating anything, so an invalid entry leaves the
// workspace untouched. An I/O error part way leaves the assets linked so far in place; Cleanup
// removes them with the rest of the workspace.
func (b *BuildWorkspace) LinkAssets(projectRoot string, rel []string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.root == nil {
		return ErrWorkspaceClosed
	}

	type asset struct{ rel, src, dst string }
	names := slices.Clone(rel)
	slices.Sort(names)
	names = slices.Compact(names)
	assets := make([]asset, 0, len(names))
	for _, r := range names {
		dst, err := assetName(r)
		if err != nil {
			return fmt.Errorf("exporter: link asset: %w", err)
		}
		src, err := fsutil.SafeJoin(projectRoot, r)
		if err != nil {
			return fmt.Errorf("exporter: link asset: %w", err)
		}
		// The parent directory only: an asset already linked here is a symlink leading out
		// of Dir by design, and is reported below as fs.ErrExist.
		if _, err := fsutil.SafeJoin(b.Dir, path.Dir(r)); err != nil {
			return fmt.Errorf("exporter: link asset: %w", err)
		}
		assets = append(assets, asset{rel: r, src: src, dst: dst})
	}

	projRoot, err := os.OpenRoot(projectRoot)
	if err != nil {
		return fmt.Errorf("exporter: link asset: open project root: %w", err)
	}
	defer projRoot.Close()
	for _, a := range assets {
		if err := b.linkAsset(projRoot, a.rel, a.src, a.dst); err != nil {
			return fmt.Errorf("exporter: link asset %q: %w", a.rel, err)
		}
	}
	return nil
}

// assetName checks that rel is a clean relative path below assets/ and returns it with the
// OS separator.
func assetName(rel string) (string, error) {
	if strings.IndexByte(rel, 0) >= 0 || strings.Contains(rel, `\`) {
		return "", fmt.Errorf("%q is not a slash-separated relative path: %w", rel, fsutil.ErrPathTraversal)
	}
	segs := strings.Split(rel, "/")
	if len(segs) < 2 || segs[0] != assetsDirName {
		return "", fmt.Errorf("%q is not below %s/: %w", rel, assetsDirName, fsutil.ErrPathTraversal)
	}
	for _, s := range segs {
		if err := checkSegment(s); err != nil {
			return "", err
		}
	}
	return filepath.FromSlash(rel), nil
}

// linkAsset places one asset: a symlink to the fully resolved source file, or a read-only copy
// read through projRoot when the symlink cannot be created.
func (b *BuildWorkspace) linkAsset(projRoot *os.Root, rel, src, dst string) error {
	info, err := projRoot.Stat(filepath.FromSlash(rel))
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("not a regular file (mode %s)", info.Mode().Type())
	}
	if err := b.root.MkdirAll(filepath.Dir(dst), buildDirPerm); err != nil {
		return err
	}
	// Link to the resolved file, so the link does not depend on symlinks in the project that
	// could be swapped after the check.
	target, err := filepath.EvalSymlinks(src)
	if err == nil {
		target, err = filepath.Abs(target)
	}
	if err != nil {
		return err
	}
	if err := b.symlink(b.root, target, dst); err == nil {
		return nil
	} else if errors.Is(err, fs.ErrExist) {
		return err
	}
	return copyAsset(projRoot, b.root, filepath.FromSlash(rel), dst)
}

// copyAsset copies the regular file rel of projRoot to dst in root, read-only. The copy is
// created exclusively; on failure the partial copy is removed.
func copyAsset(projRoot, root *os.Root, rel, dst string) (err error) {
	in, err := projRoot.Open(rel)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := root.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, copiedAssetPerm)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			_ = root.Remove(dst)
		}
	}()
	_, err = io.Copy(out, in)
	return err
}

// WriteFile writes data to name inside the workspace atomically, with mode 0644, creating the
// parent directories. name is a relative path whose directory is checked with fsutil.SafeJoin
// against Dir; the file is written with fsutil.AtomicWriteFileInRoot through the workspace root, so it can never land
// outside Dir; an absolute name, a ".." segment or a symlink leading outside returns an error
// wrapping fsutil.ErrPathTraversal. A final component that is a symlink (a linked asset) is
// replaced by the new file, never written through.
func (b *BuildWorkspace) WriteFile(name string, data []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.root == nil {
		return ErrWorkspaceClosed
	}
	// SafeJoin checks the parent directory; the final component is checked by
	// AtomicWriteFileInRoot, which replaces a symlink (a linked asset) instead of following it.
	dir := filepath.Dir(filepath.FromSlash(name))
	if _, err := fsutil.SafeJoin(b.Dir, dir); err != nil {
		return fmt.Errorf("exporter: write build file: %w", err)
	}
	if dir := filepath.Clean(dir); dir != "." {
		if err := b.root.MkdirAll(dir, buildDirPerm); err != nil {
			return fmt.Errorf("exporter: write build file %q: %w", name, err)
		}
	}
	if err := fsutil.AtomicWriteFileInRoot(b.root, name, data, buildFilePerm); err != nil {
		return fmt.Errorf("exporter: write build file: %w", err)
	}
	return nil
}

// Cleanup removes the workspace directory and everything in it, and releases its handles.
// Symlinked assets are removed as links; the project files they point to are not touched.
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
