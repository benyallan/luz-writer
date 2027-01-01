package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	"github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/platform/fsutil"
	"github.com/benyallan/luz-writer/internal/platform/ids"
)

// Project layout names (specs/01 §1, references/01 §DISK).
const (
	manifestFile = "project.luz.json"
	sessionFile  = ".luz-workspace.json"
	// oldSessionFile is the last session file that could not be used, kept when a new one replaced it.
	oldSessionFile = ".luz-workspace.old.json"
	gitignoreFile  = ".gitignore"
	assetsDir      = "assets"
	preamblesDir   = "preambles"
	exportsDir     = "exports"
)

// Defaults written by Service.Create.
const (
	defaultLanguage         = "pt-BR"
	firstNodeTitle          = "Untitled"
	defaultCompositionTitle = "Full work"
)

// projectDirs are the subdirectories Create makes, in this order.
var projectDirs = []string{nodesDir, assetsDir, preamblesDir, exportsDir}

// Service holds the single active project (specs/06 §3.1 ProjectBridge): its directory, its
// manifest, and the DocStore and NodeLockRegistry that serve its node files. At most one project
// is open at a time; opening or creating another one closes the previous one.
//
// mu guards every field. Methods that only read take RLock; Create, Open, Close and manifest
// writes take Lock. Active returns a deep copy, so callers never share memory with the open
// manifest.
//
// # Write order between project.luz.json and node files
//
// project.luz.json is the commit point of the project: a node is part of the project only once
// the manifest lists it. Node files are therefore written BEFORE the manifest that references
// them (Create writes nodes/<id>.ast.json first and project.luz.json last), and the manifest is
// written BEFORE the node file of a removed node is deleted. A crash between the two steps leaves
// at most an orphan node file that no manifest entry names, never a manifest entry whose file is
// missing. Open ignores orphan node files.
//
// # Tree and node files disagree
//
//   - A content node (hasContent=true) whose file is missing makes Open fail with an error that
//     wraps both ErrInvalidProject and ErrNodeFileMissing. Open never recreates the file: an
//     empty document would silently replace lost text.
//   - A node file that no tree entry names (an orphan) is ignored by Open and left on disk.
//   - Tree operations (LW-017) follow the order above: when creating a node, DocStore.Create
//     runs first; ErrNodeFileExists means an orphan with that id is on disk, and the operation
//     fails without touching the manifest. When deleting a node, the manifest is saved first;
//     ErrNodeFileMissing from DocStore.Delete afterwards means the file was already gone, which
//     is the desired end state, so it is not an error.
type Service struct {
	mu       sync.RWMutex
	root     string
	manifest *workspace.ProjectManifest
	docs     *DocStore
	opened   uint64 // projects made active so far; each gets its own range of revisions
	locks    *NodeLockRegistry
	ids      ids.Generator

	// fsys is the project directory opened as an *os.Root for the whole session. Every write of
	// project.luz.json and every access of docs to a node file goes through it.
	fsys   *os.Root
	roles  ast.RoleCatalog
	logger *slog.Logger

	sessionMu sync.Mutex // held by the saves of the session, and by Close; taken before mu
	// companions is what each companion window saved last (SaveCompanionSession), by window id.
	companions map[string]workspace.CompanionWindowState
}

// NewService returns a Service with no project open. gen creates project, node and composition
// ids; nil uses ids.NewGenerator. roles is the role catalog passed to each project's DocStore;
// nil validates against ast.CoreRoles.
func NewService(gen ids.Generator, roles ast.RoleCatalog) *Service {
	if gen == nil {
		gen = ids.NewGenerator(nil)
	}
	return &Service{ids: gen, roles: roles, logger: slog.Default()}
}

// Create makes a new project in dir and makes it the active project, closing the previous one.
//
// dir is cleaned first (filepath.Clean), so "missing/../book" is "book". It must not exist or be
// an empty directory; otherwise Create returns ErrProjectExists. Create writes the layout of
// specs/01 §1: nodes/, assets/, preambles/ and exports/, one content node "Untitled" with role
// "chapter" and its nodes/<id>.ast.json (I-WS-01), a default composition "Full work" (merged,
// strategy all), and a .gitignore that ignores .luz-workspace.json and its old copy (UI state, I-WS-02). An empty
// lang means "pt-BR". The node file is written before project.luz.json (see the Service doc).
//
// The manifest is validated before the first write, so Create never leaves a project that Open
// rejects. Missing parents of dir are created too. When Create fails it removes what it created,
// parents included, so the disk is left as it was found, and the previously active project stays
// open. A directory in which another program put something meanwhile stays, with what is in it.
// Of several Creates on one dir, in this process or another, one succeeds: making nodes/ claims
// the directory, the others get ErrProjectExists, and their cleanup only removes directories
// that are empty (LW-143).
func (s *Service) Create(dir, title, lang string) (*workspace.ProjectManifest, error) {
	if lang == "" {
		lang = defaultLanguage
	}

	m := s.newManifest(title, lang)
	if err := workspace.ValidateManifest(*m); err != nil {
		return nil, fmt.Errorf("workspace: create project: %w", err)
	}

	if dir != "" { // Clean would make it ".", the working directory
		dir = filepath.Clean(dir)
	}
	createdDirs, err := prepareEmptyDir(dir)
	var p *project
	if err == nil {
		p, err = s.createIn(dir, m)
	}
	if err != nil {
		removeEmptyDirs(createdDirs)
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.activateLocked(p)
	return cloneManifest(p.manifest), nil
}

// createIn writes the new project m into the empty directory dir and returns it, not yet active.
// On failure it removes the files it wrote inside dir, and the directories it made if nothing else
// is in them.
func (s *Service) createIn(dir string, m *workspace.ProjectManifest) (_ *project, err error) {
	fsys, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("workspace: create project: %w", err)
	}
	created := []string{}
	defer func() {
		if err == nil {
			return
		}
		removeCreated(fsys, created)
		_ = fsys.Close()
	}()

	for _, d := range projectDirs {
		if err := fsys.Mkdir(d, 0o755); err != nil {
			if errors.Is(err, fs.ErrExist) {
				// Another Create claimed dir after it was found empty.
				err = errors.Join(ErrProjectExists, err)
			}
			return nil, fmt.Errorf("workspace: create project: %w", err)
		}
		created = append(created, d)
	}

	p := newProject(dir, fsys, m, s.roles)

	// A write that fails leaves no file, so a file is listed only once it is written.
	if err := fsutil.AtomicWriteFileInRoot(fsys, gitignoreFile, []byte(sessionFile+"\n"+oldSessionFile+"\n"), 0o644); err != nil {
		return nil, fmt.Errorf("workspace: create project: %w", err)
	}
	created = append(created, gitignoreFile)
	if err := p.docs.Create(m.Tree[0].ID); err != nil {
		return nil, fmt.Errorf("workspace: create project: %w", err)
	}
	created = append(created, path.Join(nodesDir, m.Tree[0].ID+nodeFileSuffix))
	if err := writeManifest(fsys, *m); err != nil {
		return nil, fmt.Errorf("workspace: create project: %w", err)
	}
	return p, nil
}

// removeCreated removes the files and the empty directories of created (relative to fsys), last
// first. A directory that holds anything else stays.
func removeCreated(fsys *os.Root, created []string) {
	for _, name := range slices.Backward(created) {
		_ = fsys.Remove(name)
	}
}

// newManifest returns the manifest of a new project with one content node and the default
// composition.
func (s *Service) newManifest(title, lang string) *workspace.ProjectManifest {
	return &workspace.ProjectManifest{
		SchemaVersion:   workspace.SchemaVersion,
		ProjectID:       s.ids.New(),
		Title:           title,
		Authors:         []workspace.Author{},
		DefaultLanguage: lang,
		EngineConfig: workspace.EngineConfiguration{
			DefaultEngine:   workspace.DefaultEngineID,
			PreambleOptions: map[string]any{},
		},
		Tree: []workspace.NodeItem{{
			ID:         s.ids.New(),
			Title:      firstNodeTitle,
			Slug:       workspace.Slugify(firstNodeTitle),
			Role:       ast.RoleChapter,
			HasContent: true,
			Children:   []workspace.NodeItem{},
		}},
		Compositions: []workspace.BuildComposition{{
			ID:   s.ids.New(),
			Name: defaultCompositionTitle,
			Mode: workspace.ModeMerged,
			Selection: workspace.CompositionSelection{
				Strategy:           workspace.StrategyAll,
				NodeIDs:            []string{},
				RespectExcludeFlag: true,
			},
		}},
		ExportProfiles: []workspace.ExportProfile{},
	}
}

// prepareEmptyDir checks that dir is absent or an empty directory and creates it, with its
// missing parents, when absent. created lists the directories this call made, outermost first,
// also when it fails.
func prepareEmptyDir(dir string) (created []string, err error) {
	info, err := os.Stat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if created, err = makeDirs(dir); err != nil {
			return created, fmt.Errorf("workspace: create project: %w", err)
		}
	case err != nil:
		return nil, fmt.Errorf("workspace: create project: %w", err)
	case !info.IsDir():
		return nil, fmt.Errorf("workspace: create project: %s is not a directory: %w", dir, ErrProjectExists)
	}

	f, err := os.Open(dir)
	if err != nil {
		return created, fmt.Errorf("workspace: create project: %w", err)
	}
	defer f.Close()
	if _, err := f.Readdirnames(1); err == nil {
		return created, fmt.Errorf("workspace: create project: %s: %w", dir, ErrProjectExists)
	} else if !errors.Is(err, io.EOF) {
		return created, fmt.Errorf("workspace: create project: %w", err)
	}
	return created, nil
}

// makeDirs is os.MkdirAll that returns the directories it made, outermost first. One that
// somebody else makes at the same time is not in the list.
func makeDirs(dir string) (created []string, err error) {
	if parent := filepath.Dir(dir); parent != dir {
		if _, err := os.Stat(parent); errors.Is(err, fs.ErrNotExist) {
			if created, err = makeDirs(parent); err != nil {
				return created, err
			}
		}
	}
	switch err := os.Mkdir(dir, 0o755); {
	case err == nil:
		return append(created, dir), nil
	case errors.Is(err, fs.ErrExist):
		return created, nil
	default:
		return created, err
	}
}

// removeEmptyDirs removes dirs, innermost first, up to the first that is not empty.
func removeEmptyDirs(dirs []string) {
	for _, dir := range slices.Backward(dirs) {
		if os.Remove(dir) != nil {
			return
		}
	}
}

// Open loads the project in dir and makes it the active project.
//
// Open opens dir as an *os.Root, sweeps the temp files that an interrupted atomic write left in
// the project root and in nodes/ (fsutil.SweepTempFiles; a sweep error is logged and does not
// fail Open), reads and decodes project.luz.json, checks it with workspace.ValidateManifest and
// checks that every content node has its nodes/<id>.ast.json. Any failure returns an error
// wrapping ErrInvalidProject together with its cause (fs.ErrNotExist for a missing directory or
// manifest, workspace.ValidationErrors for an invalid manifest, ErrNodeFileMissing for a missing
// node file); the previously active project then stays open.
//
// On success the previous project is closed and replaced. Re-opening the directory that is
// already active reads it again without the sweep, which would race the active project's writers
// (LW-279); like any other failed Open, a failed re-open leaves that project open. A directory that
// was moved away and replaced by another one at the same path is not the active project.
//
// Document saves may still be running during such a re-open: the new DocStore takes over the locks
// and revisions of the old one, so each of them lands or is refused with ErrRevisionConflict, and
// none that was accepted is overwritten unseen (LW-284). The project's *os.Root stays open for them
// too (LW-142). In every other case the bridge must not call Open, Create or Close while saves of
// the active project are still running: the root is closed, so they fail, and a Close followed by an
// Open of the same directory sweeps and starts with new locks.
func (s *Service) Open(dir string) (*workspace.ProjectManifest, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	active := s.fsys != nil && isDir(s.fsys, dir)
	p, err := s.load(dir, !active)
	if err != nil {
		return nil, err
	}
	if active {
		p.docs.takeOver(s.docs)
		p.locks = s.locks
		// The old store may still be writing through its root, so that one stays and the new one goes.
		_ = p.fsys.Close()
		p.fsys, s.fsys = s.fsys, nil // nil: activateLocked must not close it
		p.docs.root = p.fsys
	}
	s.activateLocked(p)
	return cloneManifest(p.manifest), nil
}

// load opens and validates the project in dir without making it active. sweep removes stale temp
// files first; it must be false while the project in dir is active.
func (s *Service) load(dir string, sweep bool) (_ *project, err error) {
	fsys, err := os.OpenRoot(dir)
	if err != nil {
		return nil, invalidProject(dir, err)
	}
	defer func() {
		if err != nil {
			_ = fsys.Close()
		}
	}()

	if sweep {
		s.sweepTempFiles(fsys, dir)
	}

	data, err := fsys.ReadFile(manifestFile)
	if err != nil {
		return nil, invalidProject(dir, err)
	}
	var m workspace.ProjectManifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, invalidProject(dir, fmt.Errorf("decode %s: %w", manifestFile, err))
	}
	// Selections saved before LW-128 may repeat a node or list one inside another; drop those
	// ids (the content is still selected) so the project opens. The next save persists it.
	if workspace.NormalizeSelections(&m) {
		s.logger.Info("workspace: removed redundant node ids from composition selections", "dir", dir)
	}
	if err := workspace.ValidateManifest(m); err != nil {
		return nil, invalidProject(dir, err)
	}
	if err := checkNodeFiles(fsys, m.Tree); err != nil {
		return nil, invalidProject(dir, err)
	}
	return newProject(dir, fsys, &m, s.roles), nil
}

// sweepTempFiles removes stale temp files of the project in dir. It must run before anything can
// write to the project (coordinator note, LW-116).
func (s *Service) sweepTempFiles(fsys *os.Root, dir string) {
	if removed, err := fsutil.SweepTempFiles(fsys, ".", nodesDir); err != nil {
		s.logger.Warn("workspace: temp file sweep failed",
			"dir", dir, "removed", removed, "err", err,
			"pathTraversal", errors.Is(err, fsutil.ErrPathTraversal))
	} else if removed > 0 {
		s.logger.Info("workspace: removed stale temp files", "dir", dir, "removed", removed)
	}
}

// checkNodeFiles checks that every content node of tree, at any depth, has a regular node file.
// Node ids were already checked as ULIDs by ValidateManifest, so they are safe file names.
func checkNodeFiles(fsys *os.Root, tree []workspace.NodeItem) error {
	for _, n := range tree {
		if n.HasContent {
			rel := path.Join(nodesDir, n.ID+nodeFileSuffix)
			info, err := fsys.Stat(rel)
			switch {
			case errors.Is(err, fs.ErrNotExist):
				return fmt.Errorf("node %s (%q): %w", n.ID, n.Title, ErrNodeFileMissing)
			case err != nil:
				return fmt.Errorf("node %s (%q): %w", n.ID, n.Title, err)
			case !info.Mode().IsRegular():
				return fmt.Errorf("node %s (%q): %s is not a regular file", n.ID, n.Title, rel)
			}
		}
		if err := checkNodeFiles(fsys, n.Children); err != nil {
			return err
		}
	}
	return nil
}

// invalidProject wraps cause with ErrInvalidProject.
func invalidProject(dir string, cause error) error {
	return fmt.Errorf("workspace: open project %s: %w: %w", dir, ErrInvalidProject, cause)
}

// isDir reports whether dir names the directory that root has open.
func isDir(root *os.Root, dir string) bool {
	open, err := root.Stat(".")
	if err != nil {
		return false
	}
	named, err := os.Stat(dir)
	if err != nil {
		return false
	}
	return os.SameFile(open, named)
}

// Close closes the active project: it releases the project's *os.Root and drops its manifest,
// DocStore and NodeLockRegistry. Close with no project open is a no-op and returns nil. A save of the
// session in progress ends first, for at most sessionSaveWait: the process may end after Close.
func (s *Service) Close() error {
	if lockWithin(&s.sessionMu, sessionSaveWait) {
		defer s.sessionMu.Unlock()
	} else {
		s.logger.Warn("workspace: a save of the session is still running at close", "waited", sessionSaveWait)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closeLocked()
}

// sessionSaveWait is longer than a save of the session takes when Windows holds its file for all the
// retries of both renames: of the file that cannot be used, and of the new one.
const sessionSaveWait = 2*fsutil.RenameRetryTime + 2*time.Second

// lockWithin locks mu, or gives up after d and returns false.
func lockWithin(mu *sync.Mutex, d time.Duration) bool {
	for end := time.Now().Add(d); !mu.TryLock(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			return false
		}
	}
	return true
}

// closeLocked closes the active project, if any. The caller holds s.mu for writing.
func (s *Service) closeLocked() error {
	var err error
	if s.fsys != nil {
		err = s.fsys.Close()
	}
	s.root = ""
	s.manifest = nil
	s.docs = nil
	s.locks = nil
	s.fsys = nil
	if err != nil {
		return fmt.Errorf("workspace: close project: %w", err)
	}
	return nil
}

// Active returns a deep copy of the active project's manifest, or ErrProjectNotOpen.
func (s *Service) Active() (*workspace.ProjectManifest, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.manifest == nil {
		return nil, ErrProjectNotOpen
	}
	return cloneManifest(s.manifest), nil
}

// Docs returns the DocStore of the active project, or nil when no project is open. A new
// DocStore is made for every opened project, with a new NodeLockRegistry unless that project was
// already the active one, so callers must not keep it across a Close, Open or Create.
func (s *Service) Docs() *DocStore {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.docs
}

// Root returns the directory of the active project, or ErrProjectNotOpen.
func (s *Service) Root() (string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.manifest == nil {
		return "", ErrProjectNotOpen
	}
	return s.root, nil
}

// rootOf returns the directory of the active project if its id is projectID, else an error that wraps
// ErrProjectNotOpen: another project may have been opened since the caller read its data.
func (s *Service) rootOf(projectID string) (string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.manifest == nil {
		return "", ErrProjectNotOpen
	}
	if s.manifest.ProjectID != projectID {
		return "", fmt.Errorf("%w with the id of this session", ErrProjectNotOpen)
	}
	return s.root, nil
}

// saveManifestLocked validates the in-memory manifest and writes it to project.luz.json
// atomically. The caller holds s.mu for writing.
func (s *Service) saveManifestLocked() error {
	if s.manifest == nil {
		return ErrProjectNotOpen
	}
	return s.writeManifestLocked(*s.manifest)
}

// writeManifestLocked validates m and writes it to project.luz.json atomically through the
// project's *os.Root, without assigning it to s.manifest. Callers that change the manifest build
// the new value, call this, and assign s.manifest only on success, so a failed save leaves both
// the disk and memory unchanged. An invalid m returns the workspace.ValidationErrors unwrapped.
// The caller holds s.mu for writing.
func (s *Service) writeManifestLocked(m workspace.ProjectManifest) error {
	if s.fsys == nil {
		return ErrProjectNotOpen
	}
	if err := workspace.ValidateManifest(m); err != nil {
		return err
	}
	if err := writeManifest(s.fsys, m); err != nil {
		return fmt.Errorf("workspace: save manifest: %w", err)
	}
	return nil
}

// writeManifest writes m to project.luz.json inside fsys.
func writeManifest(fsys *os.Root, m workspace.ProjectManifest) error {
	return fsutil.WriteJSONAtomicInRoot(fsys, manifestFile, m)
}

// project is an opened (or created) project that is not yet active.
type project struct {
	root     string
	fsys     *os.Root
	manifest *workspace.ProjectManifest
	docs     *DocStore
	locks    *NodeLockRegistry
}

// newProject wires one NodeLockRegistry and one DocStore for the project in dir.
func newProject(dir string, fsys *os.Root, m *workspace.ProjectManifest, roles ast.RoleCatalog) *project {
	root := dir
	if abs, err := filepath.Abs(dir); err == nil {
		root = abs
	}
	locks := NewNodeLockRegistry()
	return &project{
		root:     root,
		fsys:     fsys,
		manifest: m,
		docs:     NewDocStore(fsys, locks, roles),
		locks:    locks,
	}
}

// activateLocked closes the active project, if any, and makes p active. The caller holds s.mu
// for writing.
func (s *Service) activateLocked(p *project) {
	if err := s.closeLocked(); err != nil {
		s.logger.Warn("workspace: closing the previous project failed", "err", err)
	}
	s.root = p.root
	s.fsys = p.fsys
	s.manifest = p.manifest
	// Above every revision of the projects opened before, this one included (LW-256).
	p.docs.startRevisionsAt(s.opened * revisionRange)
	s.opened++
	s.docs = p.docs
	s.locks = p.locks
}

// cloneManifest returns a deep copy of m: no slice, map or pointer is shared with m.
func cloneManifest(m *workspace.ProjectManifest) *workspace.ProjectManifest {
	c := *m
	c.Authors = cloneSlice(m.Authors)
	c.EngineConfig.PreambleOptions = cloneAnyMap(m.EngineConfig.PreambleOptions)
	if m.EngineConfig.CustomPreambleFile != nil {
		p := *m.EngineConfig.CustomPreambleFile
		c.EngineConfig.CustomPreambleFile = &p
	}
	c.Tree = cloneTree(m.Tree)
	if m.Compositions != nil {
		c.Compositions = cloneCompositions(m.Compositions)
	}
	if m.ExportProfiles != nil {
		c.ExportProfiles = cloneExportProfiles(m.ExportProfiles)
	}
	c.PluginData = m.PluginData.Clone()
	return &c
}

// cloneTree deep-copies a node tree.
func cloneTree(tree []workspace.NodeItem) []workspace.NodeItem {
	if tree == nil {
		return nil
	}
	out := make([]workspace.NodeItem, len(tree))
	for i, n := range tree {
		n.PluginData = n.PluginData.Clone()
		n.Children = cloneTree(n.Children)
		out[i] = n
	}
	return out
}

// cloneSlice copies a slice of values that hold no references, keeping nil as nil.
func cloneSlice[T any](s []T) []T {
	if s == nil {
		return nil
	}
	return append(make([]T, 0, len(s)), s...)
}

// cloneAnyMap deep-copies a JSON object (nested maps and slices included), keeping nil as nil.
// It reuses the deep copy of workspace.PluginDataMap, which holds the same JSON values.
func cloneAnyMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	return workspace.PluginDataMap{"": m}.Clone()[""]
}
