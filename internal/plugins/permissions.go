package plugins

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"sync"

	"github.com/benyallan/luz-writer/internal/domain/namespace"
	"github.com/benyallan/luz-writer/internal/platform/fsutil"
)

// PermissionGate errors.
var (
	// ErrPermissionDenied: the user has not approved the permission for the
	// plugin. Bridges map it to ERR_PERMISSION_DENIED.
	ErrPermissionDenied = errors.New("plugins: permission denied")
	// ErrPermissionNotDeclared: Approve was given a permission that the
	// manifest does not declare.
	ErrPermissionNotDeclared = errors.New("plugins: permission not declared by the plugin")
	// ErrApprovalState: approvals.json could not be read or has an unknown
	// schemaVersion.
	ErrApprovalState = errors.New("plugins: invalid approval state")
)

const (
	approvalsFile   = "plugins/approvals.json"
	approvalsSchema = "1.0.0"
)

// approvalsDoc is approvals.json. The permissions of a plugin are in
// contract order (KnownPermissions).
type approvalsDoc struct {
	SchemaVersion string                        `json:"schemaVersion"`
	Approvals     map[string][]PluginPermission `json:"approvals"`
}

// PermissionGate keeps the permissions the user approved for each plugin,
// in <dataDir>/plugins/approvals.json, and answers permission checks. It
// denies everything it has no approval for, so a permission that a new
// version of a plugin adds stays denied until Approve is called again. A
// PermissionGate is safe for concurrent use; one gate owns the file. In the
// app that is the one of Registry.Gate, and only the Registry changes it.
//
// Approvals belong to the plugin id: a caller that uninstalls a plugin must
// call Revoke, or a later plugin with the same id gets them.
type PermissionGate struct {
	dataDir string

	mu        sync.RWMutex
	approvals map[string][]PluginPermission // never modified in place
}

// NewPermissionGate loads the approvals kept in dataDir; a missing file
// means none. Entries with an invalid plugin id and permissions this
// version does not know are dropped. A file that cannot be read or decoded
// wraps ErrApprovalState and is left as it is.
func NewPermissionGate(dataDir string) (*PermissionGate, error) {
	g := &PermissionGate{dataDir: dataDir, approvals: map[string][]PluginPermission{}}
	root, err := openPluginsRoot(dataDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()

	raw, err := readRootFile(root, approvalsFile)
	if errors.Is(err, fs.ErrNotExist) {
		return g, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrApprovalState, err)
	}
	var doc approvalsDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrApprovalState, err)
	}
	if doc.SchemaVersion != approvalsSchema {
		return nil, fmt.Errorf("%w: schemaVersion %q, want %q", ErrApprovalState, doc.SchemaVersion, approvalsSchema)
	}
	for id, perms := range doc.Approvals {
		if perms = keepDeclared(perms, KnownPermissions()); namespace.ValidPluginID(id) && len(perms) > 0 {
			g.approvals[id] = perms
		}
	}
	return g, nil
}

// Approve records that the user approved perms for the plugin of manifest
// m. Every one of them must be declared by m; otherwise nothing changes and
// the error wraps ErrPermissionNotDeclared. Earlier approvals are kept while
// m still declares them, so approving what a new version adds is enough;
// the ones m no longer declares are dropped, and need a new approval if a
// later version asks for them again.
func (g *PermissionGate) Approve(m PluginManifest, perms []PluginPermission) error {
	if !namespace.ValidPluginID(m.ID) {
		return fmt.Errorf("plugins: approve: invalid plugin id %q", m.ID)
	}
	for _, p := range perms {
		if !p.IsKnown() || !slices.Contains(m.Permissions, p) {
			return fmt.Errorf("%w: %s: %q", ErrPermissionNotDeclared, m.ID, p)
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	kept := keepDeclared(g.approvals[m.ID], m.Permissions)
	return g.set(m.ID, keepDeclared(append(kept, perms...), KnownPermissions()))
}

// Revoke withdraws every approval of a plugin. An id without approvals is
// not an error.
func (g *PermissionGate) Revoke(pluginID string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.set(pluginID, nil)
}

// Has reports whether the user approved p for the plugin.
func (g *PermissionGate) Has(pluginID string, p PluginPermission) bool {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return slices.Contains(g.approvals[pluginID], p)
}

// Require returns nil when the user approved p for the plugin, and an error
// that wraps ErrPermissionDenied otherwise.
func (g *PermissionGate) Require(pluginID string, p PluginPermission) error {
	if g.Has(pluginID, p) {
		return nil
	}
	return fmt.Errorf("%w: %s needs %q", ErrPermissionDenied, pluginID, p)
}

// approved returns the approvals of the plugin of m that m declares, in the
// order of m; never nil.
func (g *PermissionGate) approved(m PluginManifest) []PluginPermission {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return keepDeclared(g.approvals[m.ID], m.Permissions)
}

// replace makes perms the only approvals of the plugin of m. undo brings
// back the ones before.
func (g *PermissionGate) replace(m PluginManifest, perms []PluginPermission) (undo func() error, err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	prev := g.approvals[m.ID]
	if err := g.set(m.ID, keepDeclared(perms, KnownPermissions())); err != nil {
		return nil, err
	}
	return func() error {
		g.mu.Lock()
		defer g.mu.Unlock()
		err := g.set(m.ID, prev)
		if err != nil { // then the file has perms: until a restart, only what both have is approved
			g.approvals[m.ID] = keepDeclared(g.approvals[m.ID], prev)
		}
		return err
	}, nil
}

// set makes perms the approvals of id and saves them; when the save fails
// the approvals stay as they were. The caller holds g.mu.
func (g *PermissionGate) set(id string, perms []PluginPermission) error {
	prev, had := g.approvals[id]
	if slices.Equal(prev, perms) {
		return nil
	}
	if len(perms) == 0 {
		delete(g.approvals, id)
	} else {
		g.approvals[id] = perms
	}
	err := g.save()
	if err != nil {
		if had {
			g.approvals[id] = prev
		} else {
			delete(g.approvals, id)
		}
	}
	return err
}

// save writes approvals.json atomically. The caller holds g.mu.
func (g *PermissionGate) save() error {
	root, err := openPluginsRoot(g.dataDir)
	if err != nil {
		return err
	}
	defer root.Close()
	doc := approvalsDoc{SchemaVersion: approvalsSchema, Approvals: g.approvals}
	if err := fsutil.WriteJSONAtomicInRoot(root, approvalsFile, doc); err != nil {
		return fmt.Errorf("plugins: save approvals: %w", err)
	}
	return nil
}

// openPluginsRoot opens dataDir as a Registry does.
func openPluginsRoot(dataDir string) (*os.Root, error) {
	return (&Registry{dataDir: dataDir}).openRoot()
}
