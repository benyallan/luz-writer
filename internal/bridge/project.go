package bridge

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	"github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/events"
	"github.com/benyallan/luz-writer/internal/platform/fsutil"
	wsvc "github.com/benyallan/luz-writer/internal/workspace"
)

// ProjectBridge is the Wails service for the project lifecycle, the node tree, the build
// compositions and the UI session of the open project (specs/06 §3, references/06-ipc.min.md
// §ProjectBridge). It is a thin facade over *workspace.Service: validation lives in the
// workspace package; the bridge only maps arguments, errors and events. Every exported method
// except Startup is bound to the frontend; all errors they return are *BridgeError.
//
// Every successful manifest mutation (CreateProject, OpenProject, the tree operations and
// SaveCompositions) publishes project:manifest-updated with the new manifest. The contract
// signatures carry no originWindowID, so the event is published with origin "": every window,
// the caller included, receives it. CloseProject publishes nothing: there is no manifest left
// to send. The session methods write .luz-workspace.json only, which is not part of the
// manifest (I-WS-02), so they publish nothing either.
type ProjectBridge struct {
	ctx context.Context
	ws  *wsvc.Service
	hub *events.Hub
}

var registerProjectErrorsOnce sync.Once

// registerProjectErrors maps the sentinel errors the project methods can return to bridge
// codes. It runs once per process, whatever the number of ProjectBridges built.
//
// ErrNodeNotFound, ErrInvalidMove and ErrUnknownRole wrap ast.ErrValidationFailed. A target
// directory that is not empty (ErrProjectExists), a directory that is not a valid project
// (ErrInvalidProject) and an invalid layout are bad requests from the UI, so they are
// ERR_VALIDATION_FAILED too. An orphan node file in the way of CreateNode (ErrNodeFileExists)
// stays ERR_INTERNAL: the UI cannot fix it.
func registerProjectErrors() {
	registerProjectErrorsOnce.Do(func() {
		for _, r := range []struct {
			err  error
			code ErrorCode
		}{
			{wsvc.ErrProjectNotOpen, ErrProjectNotOpen},
			{wsvc.ErrLastNodeProtected, ErrLastNodeProtected},
			{fsutil.ErrPathTraversal, ErrPathTraversal},
			{wsvc.ErrProjectExists, ErrValidationFailed},
			{wsvc.ErrInvalidProject, ErrValidationFailed},
			{workspace.ErrInvalidLayout, ErrValidationFailed},
			{ast.ErrValidationFailed, ErrValidationFailed},
		} {
			Register(r.err, r.code)
		}
	})
}

// NewProjectBridge returns a ProjectBridge over ws that publishes on hub, and registers the
// domain errors its methods can return with the bridge error mapping. ws and hub must not be
// nil.
func NewProjectBridge(ws *wsvc.Service, hub *events.Hub) *ProjectBridge {
	registerProjectErrors()
	return &ProjectBridge{ctx: context.Background(), ws: ws, hub: hub}
}

// Startup keeps the Wails application context. It is called from the OnStartup hook of
// wails.Run, before any bound method runs. A nil ctx is ignored.
func (b *ProjectBridge) Startup(ctx context.Context) {
	if ctx != nil {
		b.ctx = ctx
	}
}

// CreateProject creates a new project in dirPath and makes it the active project, closing the
// previous one (workspace.Service.Create). An empty defaultLang means "pt-BR". It returns the
// new manifest and publishes project:manifest-updated with it.
//
// Errors: a dirPath that exists and is not an empty directory is ERR_VALIDATION_FAILED; on any
// error the previously active project stays open.
func (b *ProjectBridge) CreateProject(dirPath, title, defaultLang string) (*workspace.ProjectManifest, error) {
	m, err := b.ws.Create(dirPath, title, defaultLang)
	if err != nil {
		return nil, MapError(err)
	}
	b.activated(m)
	return m, nil
}

// OpenProject opens the project in dirPath and makes it the active project, closing the
// previous one (workspace.Service.Open). It returns the manifest and publishes
// project:manifest-updated with it.
//
// Errors: a directory that is missing or is not a valid project (no or invalid
// project.luz.json, a content node with no file) is ERR_VALIDATION_FAILED; the previously
// active project then stays open, unless dirPath is that project itself (see
// workspace.Service.Open).
func (b *ProjectBridge) OpenProject(dirPath string) (*workspace.ProjectManifest, error) {
	m, err := b.ws.Open(dirPath)
	if err != nil {
		// A failed re-open of the active directory leaves no project open.
		if _, rootErr := b.ws.Root(); rootErr != nil {
			SetProjectRoot("")
		}
		return nil, MapError(err)
	}
	b.activated(m)
	return m, nil
}

// activated records the root of the project just created or opened, so error messages redact
// it, and publishes its manifest.
func (b *ProjectBridge) activated(m *workspace.ProjectManifest) {
	if root, err := b.ws.Root(); err == nil {
		SetProjectRoot(root)
	}
	b.publish(m)
}

// CloseProject closes the active project. With no project open it is a no-op and returns nil.
func (b *ProjectBridge) CloseProject() error {
	err := b.ws.Close()
	SetProjectRoot("")
	return MapError(err)
}

// GetActiveProject returns a copy of the active project's manifest.
//
// Errors: no project open is ERR_PROJECT_NOT_OPEN.
func (b *ProjectBridge) GetActiveProject() (*workspace.ProjectManifest, error) {
	m, err := b.ws.Active()
	if err != nil {
		return nil, MapError(err)
	}
	return m, nil
}

// CreateNode adds a node as the last child of req.parentId ("" = the root of the tree) and
// returns it (workspace.Service.CreateNode). A content node gets an empty node file.
//
// Errors: an unknown parent is ERR_VALIDATION_FAILED; an invalid title or role is
// ERR_VALIDATION_FAILED with details.problems.
func (b *ProjectBridge) CreateNode(req wsvc.CreateNodeRequest) (*workspace.NodeItem, error) {
	n, err := b.ws.CreateNode(req)
	if err != nil {
		return nil, mapProjectError(err)
	}
	b.publishActive()
	return n, nil
}

// RenameNode changes the title of nodeID; its slug follows the title, its id and node file name
// do not (I-WS-03).
//
// Errors: an unknown node or an invalid title is ERR_VALIDATION_FAILED.
func (b *ProjectBridge) RenameNode(nodeID, newTitle string) error {
	return b.mutated(b.ws.RenameNode(nodeID, newTitle))
}

// MoveNode moves nodeID, with its subtree, to position targetIndex among the children of
// newParentID ("" = the root of the tree).
//
// Errors: an unknown node or parent, or a move into the node's own subtree, is
// ERR_VALIDATION_FAILED.
func (b *ProjectBridge) MoveNode(nodeID, newParentID string, targetIndex int) error {
	return b.mutated(b.ws.MoveNode(nodeID, newParentID, targetIndex))
}

// UpdateNodeMetadata sets the role and the excludeFromDefaultBuild flag of nodeID and merges
// pluginData into its plugin data per namespace (workspace.Service.UpdateNodeMetadata).
//
// Errors: an unknown node or role is ERR_VALIDATION_FAILED.
func (b *ProjectBridge) UpdateNodeMetadata(nodeID, role string, excludeFromDefaultBuild bool, pluginData workspace.PluginDataMap) error {
	return b.mutated(b.ws.UpdateNodeMetadata(nodeID, role, excludeFromDefaultBuild, pluginData))
}

// DeleteNode removes nodeID with its whole subtree and the node files of its content nodes.
//
// Errors: deleting the last content node of the project is ERR_LAST_NODE_PROTECTED and changes
// nothing; an unknown node is ERR_VALIDATION_FAILED.
func (b *ProjectBridge) DeleteNode(nodeID string) error {
	return b.mutated(b.ws.DeleteNode(nodeID))
}

// SaveCompositions replaces the build compositions of the open project.
//
// Errors: compositions that fail manifest validation are ERR_VALIDATION_FAILED with
// details.problems; nothing is written then.
func (b *ProjectBridge) SaveCompositions(compositions []workspace.BuildComposition) error {
	return b.mutated(b.ws.SaveCompositions(compositions))
}

// LoadWorkspaceSession returns the UI session of the open project, read from
// .luz-workspace.json. A missing file gives the default session (one empty tab group). A file
// that cannot be used (unreadable, not JSON, invalid layout) also gives the default session: the
// problem is logged and the call succeeds, so a bad session file never blocks the UI.
//
// Errors: no project open is ERR_PROJECT_NOT_OPEN.
func (b *ProjectBridge) LoadWorkspaceSession() (*workspace.WorkspaceSessionState, error) {
	root, err := b.ws.Root()
	if err != nil {
		return nil, MapError(err)
	}
	st, err := wsvc.LoadSession(root)
	if err != nil {
		slog.Warn("bridge: workspace session reset to default", "error", sanitizeMessage(err.Error()))
	}
	return st, nil
}

// SaveWorkspaceSession validates st's layouts and writes st atomically to .luz-workspace.json.
// project.luz.json is never touched (I-WS-02).
//
// Errors: an invalid layout is ERR_VALIDATION_FAILED with details.problems and nothing is
// written; no project open is ERR_PROJECT_NOT_OPEN.
func (b *ProjectBridge) SaveWorkspaceSession(st workspace.WorkspaceSessionState) error {
	root, err := b.ws.Root()
	if err != nil {
		return MapError(err)
	}
	return mapProjectError(wsvc.SaveSession(root, st))
}

// mutated maps the error of a manifest mutation, or publishes the new manifest on success.
func (b *ProjectBridge) mutated(err error) error {
	if err != nil {
		return mapProjectError(err)
	}
	b.publishActive()
	return nil
}

// publishActive publishes the active manifest. When the project was closed in between there is
// nothing to publish.
func (b *ProjectBridge) publishActive() {
	m, err := b.ws.Active()
	if err != nil {
		return
	}
	b.publish(m)
}

func (b *ProjectBridge) publish(m *workspace.ProjectManifest) {
	b.hub.Publish(events.TopicProjectManifestUpdated, "", m)
}

// ProjectProblem is one item of details.problems of an ERR_VALIDATION_FAILED from a
// ProjectBridge method: Path is the JSON path of the bad value in the manifest or session
// (for example "tree[0].title" or "layout.sizes"), Message what is wrong with it.
type ProjectProblem struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}

// mapProjectError is MapError, except that workspace.ValidationErrors become
// ERR_VALIDATION_FAILED with details {"problems": [...]} so the UI can point at the bad field.
func mapProjectError(err error) error {
	if err == nil {
		return nil
	}
	var ves workspace.ValidationErrors
	if !errors.As(err, &ves) {
		return MapError(err)
	}
	problems := make([]ProjectProblem, len(ves))
	msgs := make([]string, len(ves))
	for i, ve := range ves {
		problems[i] = ProjectProblem{Path: ve.Path, Message: sanitizeMessage(ve.Message)}
		msgs[i] = ve.Path + ": " + problems[i].Message
	}
	return &BridgeError{
		Code:    ErrValidationFailed,
		Message: sanitizeMessage("invalid project data: " + strings.Join(msgs, "; ")),
		Details: map[string]any{"problems": problems},
	}
}
