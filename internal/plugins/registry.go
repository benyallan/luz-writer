package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"sync"

	"golang.org/x/mod/semver"

	"github.com/benyallan/luz-writer/internal/domain/namespace"
	"github.com/benyallan/luz-writer/internal/platform/fsutil"
	"github.com/benyallan/luz-writer/internal/platform/ids"
)

// Registry errors.
var (
	// ErrPluginNotFound: no installed plugin has the given id.
	ErrPluginNotFound = errors.New("plugins: plugin not installed")
	// ErrPluginDowngrade: Install was given an older version than the one
	// installed. Uninstall first to go back.
	ErrPluginDowngrade = errors.New("plugins: a newer version is already installed")
	// ErrRegistryState: plugins.json could not be read or has an unknown
	// schemaVersion.
	ErrRegistryState = errors.New("plugins: invalid registry state")
)

// Registry layout below the data directory.
const (
	pluginsDir        = "plugins"
	stateFile         = "plugins/plugins.json"
	stateSchema       = "1.0.0"
	stagingPrefix     = ".staging-"
	pluginDirPerm     = 0o755
	maxStateFileBytes = 4 << 20
)

// InstalledPluginInfo describes one installed plugin. Permissions are the
// ones its manifest declares; ApprovedPermissions are the ones the user
// approved by enabling it. Source is the ID of the source it came from.
type InstalledPluginInfo struct {
	ID                  string             `json:"id"`
	Name                string             `json:"name"`
	Version             string             `json:"version"`
	Publisher           string             `json:"publisher"`
	Enabled             bool               `json:"enabled"`
	Permissions         []PluginPermission `json:"permissions"`
	ApprovedPermissions []PluginPermission `json:"approvedPermissions"`
	Source              string             `json:"source"`
}

// stateRecord is one plugin in plugins.json. The manifest itself is read
// back from <id>/<version>/plugin.json.
type stateRecord struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	Enabled bool   `json:"enabled"`
	Source  string `json:"source"`
}

type stateDoc struct {
	SchemaVersion string        `json:"schemaVersion"`
	Plugins       []stateRecord `json:"plugins"`
}

type installed struct {
	rec      stateRecord
	manifest PluginManifest
}

// Registry installs, lists, enables, disables and uninstalls plugins kept in
// <dataDir>/plugins (references/05 §SOURCES):
//
//	<dataDir>/plugins/plugins.json        state, written atomically
//	<dataDir>/plugins/approvals.json      approved permissions, kept by Gate
//	<dataDir>/plugins/<id>/<version>/     the extracted, verified package
//
// Every file-system call goes through an *os.Root opened on dataDir, and the
// plugins/<id> chain is checked to contain no symlink before a package is
// extracted. A Registry is safe for concurrent use. One Registry owns a data
// directory: NewRegistry sweeps files it does not know, including another
// process's install in progress, so two app instances must not share it.
type Registry struct {
	dataDir string
	trust   TrustStore
	gate    *PermissionGate

	mu      sync.RWMutex
	plugins map[string]*installed
}

// NewRegistry opens the registry in dataDir, creating <dataDir>/plugins when
// missing, and loads plugins.json. A plugin listed there whose plugin.json
// is missing or invalid is dropped (and leaves plugins.json at the next
// change), and one that is enabled without all its approvals is disabled.
// Directories no record points at are removed (see sweep). A plugins.json
// that cannot be decoded wraps ErrRegistryState, and an approvals.json
// ErrApprovalState.
func NewRegistry(dataDir string, trust TrustStore) (*Registry, error) {
	if trust == nil {
		return nil, errors.New("plugins: NewRegistry: nil TrustStore")
	}
	gate, err := NewPermissionGate(dataDir)
	if err != nil {
		return nil, err
	}
	r := &Registry{dataDir: dataDir, trust: trust, gate: gate, plugins: map[string]*installed{}}
	root, err := r.openRoot()
	if err != nil {
		return nil, err
	}
	defer root.Close()

	raw, err := readRootFile(root, stateFile)
	if errors.Is(err, fs.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRegistryState, err)
	}
	var doc stateDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRegistryState, err)
	}
	if doc.SchemaVersion != stateSchema {
		return nil, fmt.Errorf("%w: schemaVersion %q, want %q", ErrRegistryState, doc.SchemaVersion, stateSchema)
	}
	for _, rec := range doc.Plugins {
		if !namespace.ValidPluginID(rec.ID) || r.plugins[rec.ID] != nil {
			continue
		}
		mb, err := readRootFile(root, path.Join(pluginsDir, rec.ID, rec.Version, ManifestFile))
		if err != nil {
			continue
		}
		m, err := ParseManifest(mb)
		if err != nil || m.ID != rec.ID || m.Version != rec.Version {
			continue
		}
		if _, err := gate.replace(m, gate.approved(m)); err != nil { // without what m does not declare
			return nil, err
		}
		rec.Enabled = rec.Enabled && len(gate.approved(m)) == len(m.Permissions)
		r.plugins[rec.ID] = &installed{rec: rec, manifest: m}
	}
	r.sweep(root)
	return r, nil
}

// Gate returns the gate that holds the approvals of the installed plugins.
// The Registry keeps it up to date: callers only ask it, with Has and
// Require.
func (r *Registry) Gate() *PermissionGate { return r.gate }

// saveWith makes perms the approvals of m in the gate, and saves the state.
// When the save fails the approvals are as they were. The caller holds r.mu.
func (r *Registry) saveWith(root *os.Root, m PluginManifest, perms []PluginPermission) error {
	undo, err := r.gate.replace(m, perms)
	if err != nil {
		return err
	}
	if err := r.save(root); err != nil {
		return errors.Join(err, undo())
	}
	return nil
}

// Install fetches ref from src, verifies the package with ReadPackage and
// installs it disabled, with no approved permissions.
//
//   - The same id and version already installed: nothing changes and the
//     current info is returned.
//   - A newer version: it is extracted next to the old one, recorded, and
//     the old version directory is removed. Approvals the new version still
//     declares are kept; the plugin stays enabled only when it asks for no
//     permission the user has not approved.
//   - An older version: ErrPluginDowngrade.
//
// Every package rejection wraps ErrPluginSignature (bridges map it to
// ERR_PLUGIN_SIGNATURE) and leaves the registry unchanged.
func (r *Registry) Install(ctx context.Context, src PluginSourceProvider, ref string) (InstalledPluginInfo, error) {
	if src == nil {
		return InstalledPluginInfo{}, fmt.Errorf("%w: nil source", ErrInvalidSource)
	}
	p, err := src.Fetch(ctx, ref)
	if err != nil {
		return InstalledPluginInfo{}, err
	}
	remote, isRemote := src.(remoteSource)
	if isRemote {
		defer remote.Release(p)
	}
	if err := ctx.Err(); err != nil {
		return InstalledPluginInfo{}, err
	}
	pkg, err := ReadPackage(p, r.trust)
	if err != nil {
		return InstalledPluginInfo{}, err
	}
	m := pkg.Manifest
	if isRemote {
		if err := remote.CheckPackage(ref, m); err != nil {
			return InstalledPluginInfo{}, err
		}
	}
	if err := ctx.Err(); err != nil {
		return InstalledPluginInfo{}, err
	}

	root, err := r.openRoot()
	if err != nil {
		return InstalledPluginInfo{}, err
	}
	defer root.Close()

	// Extract to a private staging dir before taking the lock, so List and
	// friends are not blocked while a package of up to MaxUncompressedSize is
	// written. Whatever is not renamed into place is removed on return.
	idDir := path.Join(pluginsDir, m.ID)
	if err := mkdirNoSymlink(root, idDir); err != nil {
		return InstalledPluginInfo{}, err
	}
	staging := path.Join(idDir, stagingPrefix+ids.New())
	defer func() { _ = root.RemoveAll(staging) }()
	if err := pkg.ExtractTo(filepath.Join(r.dataDir, filepath.FromSlash(staging))); err != nil {
		return InstalledPluginInfo{}, err
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	old := r.plugins[m.ID]
	if old != nil {
		switch c := compareVersions(m.Version, old.rec.Version); {
		case c == 0:
			return r.info(old), nil
		case c < 0:
			return InstalledPluginInfo{}, fmt.Errorf("%w: %s %s is installed, got %s", ErrPluginDowngrade, m.ID, old.rec.Version, m.Version)
		}
	}
	if err := ctx.Err(); err != nil {
		return InstalledPluginInfo{}, err
	}
	verDir := path.Join(idDir, m.Version)
	// A directory left by an install that never reached plugins.json.
	if err := root.RemoveAll(verDir); err != nil {
		return InstalledPluginInfo{}, fmt.Errorf("plugins: install %s: %w", m.ID, err)
	}
	if err := fsutil.RenameInRoot(root, staging, verDir); err != nil {
		return InstalledPluginInfo{}, fmt.Errorf("plugins: install %s: %w", m.ID, err)
	}

	rec := stateRecord{ID: m.ID, Version: m.Version, Source: src.ID()}
	approved := []PluginPermission{} // also when approvals of an id that is gone are left
	if old != nil {
		approved = r.gate.approved(m)
		rec.Enabled = old.rec.Enabled && len(approved) == len(m.Permissions)
	}
	next := &installed{rec: rec, manifest: m}
	r.plugins[m.ID] = next
	if err := r.saveWith(root, m, approved); err != nil {
		if old != nil {
			r.plugins[m.ID] = old
		} else {
			delete(r.plugins, m.ID)
		}
		_ = root.RemoveAll(verDir)
		return InstalledPluginInfo{}, err
	}
	if old != nil {
		_ = root.RemoveAll(path.Join(idDir, old.rec.Version))
	}
	return r.info(next), nil
}

// List returns every installed plugin, sorted by ID.
func (r *Registry) List() []InstalledPluginInfo {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]InstalledPluginInfo, 0, len(r.plugins))
	for _, p := range r.plugins {
		out = append(out, r.info(p))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// UnapprovedError says which permissions of a plugin the user has not approved. It wraps
// ErrPermissionDenied.
type UnapprovedError struct {
	PluginID    string
	Permissions []PluginPermission
}

func (e *UnapprovedError) Error() string {
	return fmt.Sprintf("%v: %s needs the approval of %q", ErrPermissionDenied, e.PluginID, e.Permissions)
}

func (e *UnapprovedError) Unwrap() error { return ErrPermissionDenied }

// Enable enables a plugin and persists it. approved are the permissions that the user was shown and
// approved now: with the ones approved before, they must be all that the manifest declares, or nothing
// changes and the error is an *UnapprovedError. So a plugin that was updated in the meantime gets no
// permission that the user did not see. allowed may refuse the plugin for another reason; its error is
// returned as it is. An unknown id returns ErrPluginNotFound.
func (r *Registry) Enable(id string, approved []PluginPermission, allowed func(PluginManifest) error) error {
	return r.change(id, func(p *installed) ([]PluginPermission, error) {
		have := append(r.gate.approved(p.manifest), approved...)
		missing := slices.DeleteFunc(slices.Clone(p.manifest.Permissions), func(q PluginPermission) bool { return slices.Contains(have, q) })
		if len(missing) > 0 {
			return nil, &UnapprovedError{PluginID: id, Permissions: missing}
		}
		if allowed != nil {
			if err := allowed(cloneManifest(p.manifest)); err != nil {
				return nil, err
			}
		}
		p.rec.Enabled = true
		return p.manifest.Permissions, nil
	})
}

// Disable disables a plugin and persists it. Its approvals are kept. An unknown id returns
// ErrPluginNotFound.
func (r *Registry) Disable(id string) error {
	return r.change(id, func(p *installed) ([]PluginPermission, error) {
		p.rec.Enabled = false
		return r.gate.approved(p.manifest), nil
	})
}

// change lets f change the record of a plugin, and saves it with the approvals that f returns. After
// an error the plugin is as it was.
func (r *Registry) change(id string, f func(p *installed) ([]PluginPermission, error)) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	p := r.plugins[id]
	if p == nil {
		return fmt.Errorf("%w: %q", ErrPluginNotFound, id)
	}
	root, err := r.openRoot()
	if err != nil {
		return err
	}
	defer root.Close()

	prev := p.rec
	approved, err := f(p)
	if err == nil {
		err = r.saveWith(root, p.manifest, approved)
	}
	if err != nil {
		p.rec = prev
	}
	return err
}

// Files returns the files of an enabled plugin, by their path in the package.
func (r *Registry) Files(id string) (fs.FS, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p := r.plugins[id]
	if p == nil || !p.rec.Enabled {
		return nil, false
	}
	return packageDir(filepath.Join(r.dataDir, pluginsDir, id, p.rec.Version)), true
}

// packageDir is the directory of an extracted package. Nothing outside it can be opened, not even
// through a symlink, and no file of it stays open: Windows could not delete the plugin then.
type packageDir string

func (d packageDir) Open(name string) (fs.File, error) {
	root, err := os.OpenRoot(string(d))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return root.Open(filepath.FromSlash(name))
}

// Uninstall removes a plugin and its approvals, and deletes its directory.
// An unknown id returns ErrPluginNotFound.
func (r *Registry) Uninstall(id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	p := r.plugins[id]
	if p == nil {
		return fmt.Errorf("%w: %q", ErrPluginNotFound, id)
	}
	root, err := r.openRoot()
	if err != nil {
		return err
	}
	defer root.Close()

	delete(r.plugins, id)
	if err := r.saveWith(root, p.manifest, nil); err != nil {
		r.plugins[id] = p
		return err
	}
	// The plugin is gone once plugins.json is saved. Only its recorded version
	// is removed, then the id directory if that left it empty: an Install of
	// the same id may be extracting into a staging dir there (it runs outside
	// the lock), and removing the whole id dir would cut files out of it. What
	// cannot be removed now is swept by the next NewRegistry.
	idDir := path.Join(pluginsDir, id)
	_ = root.RemoveAll(path.Join(idDir, p.rec.Version))
	_ = root.Remove(idDir)
	return nil
}

// ActiveManifests returns the manifests of the enabled plugins, sorted by
// ID. Each is a deep copy.
func (r *Registry) ActiveManifests() []PluginManifest {
	r.mu.RLock()
	defer r.mu.RUnlock()
	ids := make([]string, 0, len(r.plugins))
	for id, p := range r.plugins {
		if p.rec.Enabled {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	out := make([]PluginManifest, 0, len(ids))
	for _, id := range ids {
		out = append(out, cloneManifest(r.plugins[id].manifest))
	}
	return out
}

func (r *Registry) info(p *installed) InstalledPluginInfo {
	return InstalledPluginInfo{
		ID:                  p.rec.ID,
		Name:                p.manifest.Name,
		Version:             p.rec.Version,
		Publisher:           p.manifest.Publisher.Name,
		Enabled:             p.rec.Enabled,
		Permissions:         append([]PluginPermission{}, p.manifest.Permissions...),
		ApprovedPermissions: r.gate.approved(p.manifest),
		Source:              p.rec.Source,
	}
}

// save writes plugins.json atomically. The caller holds r.mu.
func (r *Registry) save(root *os.Root) error {
	doc := stateDoc{SchemaVersion: stateSchema, Plugins: make([]stateRecord, 0, len(r.plugins))}
	for _, p := range r.plugins {
		doc.Plugins = append(doc.Plugins, p.rec)
	}
	sort.Slice(doc.Plugins, func(i, j int) bool { return doc.Plugins[i].ID < doc.Plugins[j].ID })
	if err := fsutil.WriteJSONAtomicInRoot(root, stateFile, doc); err != nil {
		return fmt.Errorf("plugins: save state: %w", err)
	}
	return nil
}

// openRoot opens dataDir as a root and makes sure plugins/ exists and is a
// real directory.
func (r *Registry) openRoot() (*os.Root, error) {
	if err := os.MkdirAll(r.dataDir, pluginDirPerm); err != nil {
		return nil, fmt.Errorf("plugins: data dir: %w", err)
	}
	root, err := os.OpenRoot(r.dataDir)
	if err != nil {
		return nil, fmt.Errorf("plugins: data dir: %w", err)
	}
	if err := mkdirNoSymlink(root, pluginsDir); err != nil {
		root.Close()
		return nil, err
	}
	return root, nil
}

// mkdirNoSymlink creates every directory of the slash path rel inside root
// and fails when any of them is not a real directory (a symlink included),
// so ExtractTo, which works on an OS path, cannot be redirected.
func mkdirNoSymlink(root *os.Root, rel string) error {
	cur := ""
	for _, seg := range splitSlash(rel) {
		cur = path.Join(cur, seg)
		err := root.Mkdir(cur, pluginDirPerm)
		if err != nil && !errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("plugins: create %s: %w", cur, err)
		}
		fi, err := root.Lstat(cur)
		if err != nil {
			return fmt.Errorf("plugins: create %s: %w", cur, err)
		}
		if !fi.IsDir() {
			return fmt.Errorf("plugins: %s is not a directory: %w", cur, fsutil.ErrPathTraversal)
		}
	}
	return nil
}

func splitSlash(s string) []string {
	var out []string
	for s != "" {
		i := 0
		for i < len(s) && s[i] != '/' {
			i++
		}
		if i > 0 {
			out = append(out, s[:i])
		}
		if i == len(s) {
			break
		}
		s = s[i+1:]
	}
	return out
}

// sweep removes what a crash or a failed removal left below plugins/: the
// directory of any id with no record, every entry of a recorded id's
// directory other than its recorded version (old versions, unrecorded new
// ones, staging dirs), and temp files of the atomic plugins.json write.
// Errors are ignored: a later load tries again.
func (r *Registry) sweep(root *os.Root) {
	_, _ = fsutil.SweepTempFiles(root, pluginsDir)
	for _, name := range readDirNames(root, pluginsDir) {
		dir := path.Join(pluginsDir, name)
		fi, err := root.Lstat(dir)
		if err != nil || !fi.IsDir() {
			continue
		}
		p := r.plugins[name]
		if p == nil {
			_ = root.RemoveAll(dir)
			continue
		}
		for _, v := range readDirNames(root, dir) {
			if v != p.rec.Version {
				_ = root.RemoveAll(path.Join(dir, v))
			}
		}
	}
}

func readDirNames(root *os.Root, dir string) []string {
	f, err := root.Open(dir)
	if err != nil {
		return nil
	}
	defer f.Close()
	names, _ := f.Readdirnames(-1)
	return names
}

// readRootFile reads a regular file of at most maxStateFileBytes through
// root.
func readRootFile(root *os.Root, rel string) ([]byte, error) {
	f, err := root.Open(rel)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > maxStateFileBytes {
		return nil, fmt.Errorf("%s: not a regular file of at most %d bytes", rel, maxStateFileBytes)
	}
	b := make([]byte, fi.Size())
	if _, err := f.ReadAt(b, 0); err != nil && fi.Size() > 0 {
		return nil, err
	}
	return b, nil
}

// keepDeclared returns the approved permissions the manifest still declares,
// in declaration order.
func keepDeclared(approved, declared []PluginPermission) []PluginPermission {
	out := []PluginPermission{}
	for _, p := range declared {
		if slices.Contains(approved, p) {
			out = append(out, p)
		}
	}
	return out
}

// compareVersions compares two SemVer 2.0.0 versions (build metadata
// ignored).
func compareVersions(a, b string) int {
	return semver.Compare("v"+a, "v"+b)
}

func cloneManifest(m PluginManifest) PluginManifest {
	b, err := json.Marshal(m)
	if err != nil {
		return m
	}
	var out PluginManifest
	if err := json.Unmarshal(b, &out); err != nil {
		return m
	}
	return out
}
