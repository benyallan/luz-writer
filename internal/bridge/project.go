package bridge

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/events"
	wsvc "github.com/benyallan/luz-writer/internal/workspace"
)

// ProjectBridge is the Wails service for the project lifecycle, the node tree, the build
// compositions and the UI session of the open project (specs/06 §3, references/06-ipc.min.md
// §ProjectBridge). It is a thin facade over *workspace.Service: validation lives in the
// workspace package; the bridge only maps arguments, errors and events. Every exported method
// is bound to the frontend and takes and returns JSON DTOs only (I-01), so the bridge has no
// Startup(ctx) method; all errors are *BridgeError.
//
// Every successful manifest mutation (CreateProject, OpenProject, the tree operations and
// SaveCompositions) publishes project:manifest-updated with the new manifest. The contract
// signatures carry no originWindowID, so the event is published with origin "": every window,
// the caller included, receives it. CloseProject publishes nothing: there is no manifest left
// to send. The session methods write .luz-workspace.json only, which is not part of the
// manifest (I-WS-02), so they publish nothing either.
type ProjectBridge struct {
	ws     *wsvc.Service
	hub    *events.Hub
	picker DirectoryPicker
	// closeWS closes the workspace project: ws.Close, replaced in tests to inject a failure.
	closeWS func() error
	// beforeSwitch stops work tied to the active project before it is closed or replaced
	// (SetBeforeProjectSwitch, LW-216). Nil means nothing to stop.
	beforeSwitch func() (done func())
}

// SetBeforeProjectSwitch makes b call f before CloseProject, OpenProject and CreateProject
// (and their interactive forms, once a folder is chosen) touch the active project, and call the
// function f returns (nil for none) when the switch is over, whether it worked or not. The app
// wires it to HoldBatchExports, so a batch export never runs against a project that is being
// closed or replaced (LW-216, LW-226). f must return once that work has stopped, or after a
// bounded wait. It is a function, not a method, so Wails does not bind it.
func SetBeforeProjectSwitch(b *ProjectBridge, f func() (done func())) {
	b.beforeSwitch = f
}

// stopProjectWork stops the work tied to the active project and returns the function that lets
// it start again. Use it as: defer b.stopProjectWork()()
func (b *ProjectBridge) stopProjectWork() (done func()) {
	if b.beforeSwitch != nil {
		if done = b.beforeSwitch(); done != nil {
			return done
		}
	}
	return func() {}
}

// DirectoryPicker shows the native folder dialog with the given title and returns the chosen
// directory, or "" when the user cancels. In the app it is the Wails OpenDirectoryDialog of the
// main window (D-40).
type DirectoryPicker interface {
	PickDirectory(title string) (string, error)
}

// DirectoryPickerFunc adapts a function to DirectoryPicker.
type DirectoryPickerFunc func(title string) (string, error)

// PickDirectory calls f(title).
func (f DirectoryPickerFunc) PickDirectory(title string) (string, error) { return f(title) }

// Dialog titles of the interactive project methods.
const (
	createProjectDialogTitle = "Choose an empty folder for the new project"
	openProjectDialogTitle   = "Open a Luz Writer project folder"
)

// errNoDirectoryPicker is returned (as ERR_INTERNAL) by the interactive methods of a bridge
// built without a DirectoryPicker.
var errNoDirectoryPicker = errors.New("bridge: folder dialog unavailable")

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
	registerSharedErrors()
	registerProjectErrorsOnce.Do(func() {
		for _, r := range []struct {
			err  error
			code ErrorCode
		}{
			{wsvc.ErrLastNodeProtected, ErrLastNodeProtected},
			{wsvc.ErrProjectExists, ErrValidationFailed},
			{wsvc.ErrInvalidProject, ErrValidationFailed},
			{workspace.ErrInvalidLayout, ErrValidationFailed},
		} {
			Register(r.err, r.code)
		}
	})
}

// NewProjectBridge returns a ProjectBridge over ws that publishes on hub and asks picker for
// folders in its interactive methods, and registers the domain errors its methods can return
// with the bridge error mapping. ws and hub must not be nil; a nil picker makes the interactive
// methods fail with ERR_INTERNAL.
func NewProjectBridge(ws *wsvc.Service, hub *events.Hub, picker DirectoryPicker) *ProjectBridge {
	registerProjectErrors()
	return &ProjectBridge{ws: ws, hub: hub, picker: picker, closeWS: ws.Close}
}

// CreateProjectInteractive shows the native folder dialog and creates the project in the
// chosen folder, exactly as CreateProject (D-40). The folder must not exist or be empty. The
// path never reaches the frontend (I-01). It returns nil, and changes nothing, when the user
// cancels the dialog.
//
// Errors: as CreateProject; a dialog failure or a bridge with no picker is ERR_INTERNAL.
func (b *ProjectBridge) CreateProjectInteractive(title, defaultLang string) (*workspace.ProjectManifest, error) {
	dir, err := b.pick(createProjectDialogTitle)
	if err != nil || dir == "" {
		return nil, err
	}
	return b.CreateProject(dir, title, defaultLang)
}

// OpenProjectInteractive shows the native folder dialog and opens the project in the chosen
// folder, exactly as OpenProject (D-40). The path never reaches the frontend (I-01). It returns
// nil, and changes nothing, when the user cancels the dialog.
//
// Errors: as OpenProject; a dialog failure or a bridge with no picker is ERR_INTERNAL.
func (b *ProjectBridge) OpenProjectInteractive() (*workspace.ProjectManifest, error) {
	dir, err := b.pick(openProjectDialogTitle)
	if err != nil || dir == "" {
		return nil, err
	}
	return b.OpenProject(dir)
}

// pick shows the folder dialog; "" means cancelled.
func (b *ProjectBridge) pick(title string) (string, error) {
	if b.picker == nil {
		return "", MapError(errNoDirectoryPicker)
	}
	dir, err := b.picker.PickDirectory(title)
	if err != nil {
		return "", MapError(fmt.Errorf("bridge: folder dialog: %w", err))
	}
	return dir, nil
}

// CreateProject creates a new project in dirPath and makes it the active project, closing the
// previous one (workspace.Service.Create). An empty defaultLang means "pt-BR". It returns the
// new manifest and publishes project:manifest-updated with it.
//
// Errors: a dirPath that exists and is not an empty directory is ERR_VALIDATION_FAILED; on any
// error the previously active project stays open.
func (b *ProjectBridge) CreateProject(dirPath, title, defaultLang string) (*workspace.ProjectManifest, error) {
	defer b.stopProjectWork()()
	m, err := b.ws.Create(dirPath, title, defaultLang)
	if err != nil {
		return nil, MapError(err)
	}
	b.activated(m)
	return m, nil
}

// OpenProject opens the project in dirPath and makes it the active project, closing the
// previous one (workspace.Service.Open). Work tied to the active project (a running batch
// export) is stopped first, even if the open then fails (SetBeforeProjectSwitch). It returns the manifest and publishes
// project:manifest-updated with it.
//
// Errors: a directory that is missing or is not a valid project (no or invalid
// project.luz.json, a content node with no file) is ERR_VALIDATION_FAILED; the previously
// active project then stays open, also when dirPath is that project itself.
func (b *ProjectBridge) OpenProject(dirPath string) (*workspace.ProjectManifest, error) {
	defer b.stopProjectWork()()
	m, err := b.ws.Open(dirPath)
	if err != nil {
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
// Work tied to the project (a running batch export) is stopped first (SetBeforeProjectSwitch).
//
// The project root stops being redacted from error messages only after a successful close: when
// the close fails, the root stays redacted, so neither the failure nor a later error leaks it.
func (b *ProjectBridge) CloseProject() error {
	defer b.stopProjectWork()()
	if err := b.closeWS(); err != nil {
		return MapError(err)
	}
	SetProjectRoot("")
	return nil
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
	n, m, err := b.ws.CreateNode(req)
	if err != nil {
		return nil, MapProjectError(err)
	}
	b.publish(m)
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

// SaveWorkspaceSession validates the whole session st, including that the ids of its windows, layout
// nodes and tabs are unique, and writes it atomically to .luz-workspace.json.
// project.luz.json is never touched (I-WS-02). The layout of an open companion window stays the one
// that the window saved last. A session file that could not be used is kept as
// .luz-workspace.old.json.
//
// Errors: an invalid session is ERR_VALIDATION_FAILED with details.problems and nothing is
// written; ERR_PROJECT_NOT_OPEN when the open project is not projectID, or none is open (D-52).
func (b *ProjectBridge) SaveWorkspaceSession(projectID string, st workspace.WorkspaceSessionState) error {
	return MapProjectError(b.ws.SaveSession(projectID, st))
}

// mutated maps the error of a manifest mutation, or publishes on success the manifest that
// mutation wrote. Publishing that snapshot, not a re-read of the active manifest, keeps two
// concurrent mutations from each publishing a manifest that already holds the other's change.
func (b *ProjectBridge) mutated(m *workspace.ProjectManifest, err error) error {
	if err != nil {
		return MapProjectError(err)
	}
	b.publish(m)
	return nil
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

// MapProjectError is MapError, except that workspace.ValidationErrors become
// ERR_VALIDATION_FAILED with details {"problems": [...]} so the UI can point at the bad field.
func MapProjectError(err error) error {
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
