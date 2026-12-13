package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/platform/fsutil"
)

// ErrSessionReset is wrapped by the warning LoadSession returns when .luz-workspace.json exists
// but cannot be used (unreadable, not valid JSON, or an invalid layout tree). LoadSession then
// also returns DefaultSession(), so the caller logs the warning and carries on: a bad session file
// never fails project open.
var ErrSessionReset = errors.New("workspace: session reset to default")

// defaultTabGroupID is the id of the single tab group of DefaultSession. Layout node ids only
// need to be unique within one session file; the frontend assigns its own ids to new panes.
const defaultTabGroupID = "main"

// DefaultSession returns the session used when a project has no usable .luz-workspace.json: one
// empty tab group (no tabs, no active tab, no sync group) and no companion windows.
func DefaultSession() workspace.WorkspaceSessionState {
	return workspace.WorkspaceSessionState{
		SchemaVersion: workspace.SessionSchemaVersion,
		Layout: workspace.LayoutNode{
			Type: workspace.LayoutTabGroup,
			ID:   defaultTabGroupID,
			Tabs: []workspace.WorkspaceTab{},
		},
		CompanionWindows: []workspace.CompanionWindowState{},
	}
}

// LoadSession reads <projectRoot>/.luz-workspace.json (I-WS-02).
//
//   - A missing file returns DefaultSession() and a nil error.
//   - A file that cannot be read, does not decode, or whose main layout or any companion window
//     layout fails LayoutNode.Validate returns DefaultSession() and a warning error wrapping
//     ErrSessionReset (and the cause, so errors.As(err, &workspace.ValidationErrors{}) works for
//     a bad layout). The file itself is left as it is.
//
// The returned state is never nil. A null or absent companionWindows decodes as an empty slice.
// LoadSession never reads or writes project.luz.json.
func LoadSession(projectRoot string) (*workspace.WorkspaceSessionState, error) {
	def := DefaultSession()

	fsys, err := os.OpenRoot(projectRoot)
	if err != nil {
		return &def, sessionReset("open project root", err)
	}
	defer fsys.Close()

	data, err := fsys.ReadFile(sessionFile)
	if errors.Is(err, fs.ErrNotExist) {
		return &def, nil
	}
	if err != nil {
		return &def, sessionReset("read", err)
	}

	var st workspace.WorkspaceSessionState
	if err := json.Unmarshal(data, &st); err != nil {
		return &def, sessionReset("decode", err)
	}
	if err := validateSession(st); err != nil {
		return &def, sessionReset("validate", err)
	}
	if st.CompanionWindows == nil {
		st.CompanionWindows = []workspace.CompanionWindowState{}
	}
	return &st, nil
}

// SaveSession validates st's main layout and every companion window layout with
// LayoutNode.Validate, then writes st atomically to <projectRoot>/.luz-workspace.json through
// the project's *os.Root. An invalid layout returns an error wrapping the
// workspace.ValidationErrors (and workspace.ErrInvalidLayout) and writes nothing. SaveSession
// never touches project.luz.json (I-WS-02).
func SaveSession(projectRoot string, st workspace.WorkspaceSessionState) error {
	if err := validateSession(st); err != nil {
		return fmt.Errorf("workspace: save session: %w", err)
	}
	fsys, err := os.OpenRoot(projectRoot)
	if err != nil {
		return fmt.Errorf("workspace: save session: %w", err)
	}
	defer fsys.Close()
	if err := fsutil.WriteJSONAtomicInRoot(fsys, sessionFile, st); err != nil {
		return fmt.Errorf("workspace: save session: %w", err)
	}
	return nil
}

// validateSession runs LayoutNode.Validate on the main layout and on each companion window's
// layout. Paths of companion errors are prefixed with companionWindows[i].layout.
func validateSession(st workspace.WorkspaceSessionState) error {
	var errs []error
	if err := st.Layout.Validate(); err != nil {
		errs = append(errs, fmt.Errorf("layout: %w", err))
	}
	for i, w := range st.CompanionWindows {
		if err := w.Layout.Validate(); err != nil {
			errs = append(errs, fmt.Errorf("companionWindows[%d].layout: %w", i, err))
		}
	}
	return errors.Join(errs...)
}

func sessionReset(step string, cause error) error {
	return fmt.Errorf("%w: %s %s: %w", ErrSessionReset, step, sessionFile, cause)
}
