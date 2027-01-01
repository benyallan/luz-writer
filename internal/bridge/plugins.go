package bridge

import (
	"errors"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	"github.com/benyallan/luz-writer/internal/domain/workspace"
	wsvc "github.com/benyallan/luz-writer/internal/workspace"
)

// CompanionWindows opens and closes the companion windows (specs/01 §4.2).
type CompanionWindows interface {
	// Open registers a window that shows tab, and returns its id and the URL of its page.
	Open(tab workspace.WorkspaceTab) (windowID, url string, err error)
	// Close lets the page of the window save its pending edits, disconnects it and ends its token.
	// Unknown ids are ignored. The error is a *CompanionHeldError when the edits could not be saved:
	// the window stays open.
	Close(windowID string) error
}

// CompanionHeldError says why a companion window stays open, in words for the author.
type CompanionHeldError struct{ Reason string }

func (e *CompanionHeldError) Error() string { return e.Reason }

// CompanionClosedPayload is the payload of companion:closed (06-ipc §EVENTHUB): the window is closed,
// or its page went away for good.
type CompanionClosedPayload struct {
	WindowID string `json:"windowId"`
}

// CompanionWindowInfo is an opened companion window. URL holds a token that opens the window once: do not
// log it or store it.
type CompanionWindowInfo struct {
	WindowID string `json:"windowId"`
	URL      string `json:"url"`
}

// PluginAndWindowBridge is the Wails service for the companion windows, the Inspector schema and,
// with LW-081, the plugins (specs/06 §3, references/06-ipc.min.md §PluginAndWindowBridge). Every exported method is
// bound to the frontend; all errors it returns are *BridgeError.
type PluginAndWindowBridge struct {
	ws      *wsvc.Service
	windows CompanionWindows
}

// PluginAndWindowDeps are the dependencies of NewPluginAndWindowBridge. All are required.
type PluginAndWindowDeps struct {
	Workspace *wsvc.Service
	Windows   CompanionWindows
}

// NewPluginAndWindowBridge returns a PluginAndWindowBridge over deps, or an error when one of them
// is nil (a wiring bug, found at startup).
func NewPluginAndWindowBridge(deps PluginAndWindowDeps) (*PluginAndWindowBridge, error) {
	if deps.Workspace == nil || deps.Windows == nil {
		return nil, errors.New("bridge: NewPluginAndWindowBridge: Workspace and Windows are required")
	}
	registerSharedErrors()
	return &PluginAndWindowBridge{ws: deps.Workspace, windows: deps.Windows}, nil
}

// OpenCompanionWindow registers a companion window for tab and returns its id and URL. It opens no
// browser: the caller does that with the URL.
//
// Errors: no project open is ERR_PROJECT_NOT_OPEN; a tab with no id or of an unknown kind is
// ERR_VALIDATION_FAILED with details.problems; a server that cannot start is ERR_INTERNAL.
func (b *PluginAndWindowBridge) OpenCompanionWindow(tab workspace.WorkspaceTab) (*CompanionWindowInfo, error) {
	if _, err := b.ws.Root(); err != nil {
		return nil, MapError(err)
	}
	// The rules for a tab are those of a layout, so check it in one.
	layout := workspace.LayoutNode{
		Type: workspace.LayoutTabGroup, ID: tab.ID + "-group", Tabs: []workspace.WorkspaceTab{tab}, ActiveTabID: &tab.ID,
	}
	if err := layout.Validate(); err != nil {
		return nil, MapProjectError(err)
	}
	id, url, err := b.windows.Open(tab)
	if err != nil {
		return nil, MapError(err)
	}
	return &CompanionWindowInfo{WindowID: id, URL: url}, nil
}

// CloseCompanionWindow lets a companion window save its pending edits, then disconnects it and ends
// its token; companion:closed follows. A window that is not open is no error.
//
// Errors: a window whose edits could not be saved stays open, and is ERR_VALIDATION_FAILED with a
// message for the author.
func (b *PluginAndWindowBridge) CloseCompanionWindow(windowID string) error {
	err := b.windows.Close(windowID)
	var held *CompanionHeldError
	if errors.As(err, &held) {
		return &BridgeError{Code: ErrValidationFailed, Message: sanitizeMessage(held.Reason)}
	}
	return MapError(err)
}

// GetInspectorSchema returns the properties the Inspector edits, in display order. They are those of
// Core; the ones of active plugins join them with LW-081. It needs no open project.
func (b *PluginAndWindowBridge) GetInspectorSchema() ([]ast.PropertyDescriptor, error) {
	return ast.CoreProperties(), nil
}
