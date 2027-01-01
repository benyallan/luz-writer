package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"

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
//   - A file that cannot be read, does not decode (LayoutNode decodes strictly), or fails
//     WorkspaceSessionState.Validate (an unknown or empty schemaVersion included, since there is
//     no session migration yet) returns DefaultSession() and a warning error wrapping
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

// SaveSession validates st with WorkspaceSessionState.Validate, then writes st atomically to <projectRoot>/.luz-workspace.json through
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

// keepUnusableSession renames a session file that LoadSession cannot use to oldSessionFile, so that the
// next save does not destroy it: a newer version of the app may have written it (LW-331). It replaces
// the copy kept before.
func keepUnusableSession(projectRoot string) error {
	_, reset := LoadSession(projectRoot)
	if reset == nil {
		return nil
	}
	fsys, err := os.OpenRoot(projectRoot)
	if err != nil {
		return fmt.Errorf("workspace: keep the old session: %w", err)
	}
	defer fsys.Close()
	if err := fsutil.RenameInRoot(fsys, sessionFile, oldSessionFile); err != nil {
		return fmt.Errorf("workspace: keep the old session: %w", err)
	}
	return nil
}

// SaveSession writes st, as the main window has it, to the open project (see the function SaveSession),
// which must be projectID. A session file that cannot be used is kept as oldSessionFile first.
// A companion window in st that saved its own state keeps that one: the main window read the session
// before, and would undo what the other window saved meanwhile.
func (s *Service) SaveSession(projectID string, st workspace.WorkspaceSessionState) error {
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	root, err := s.rootOf(projectID)
	if err != nil {
		return err
	}
	st.CompanionWindows = slices.Clone(st.CompanionWindows)
	kept := map[string]workspace.CompanionWindowState{}
	for i, w := range st.CompanionWindows {
		if own, ok := s.companions[w.WindowID]; ok {
			st.CompanionWindows[i] = own
			kept[w.WindowID] = own
		}
	}
	if err := validateSession(st); err != nil {
		return fmt.Errorf("workspace: save session: %w", err)
	}
	if err := keepUnusableSession(root); err != nil {
		return err
	}
	if err := SaveSession(root, st); err != nil {
		return err
	}
	s.companions = kept
	return nil
}

// SaveCompanionSession saves what the companion window windowID may change in the session: its own
// entry in companionWindows. The rest of st is ignored. It does nothing for a window that the
// session no longer has, which is being closed.
func (s *Service) SaveCompanionSession(windowID, projectID string, st workspace.WorkspaceSessionState) error {
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	root, err := s.rootOf(projectID)
	if err != nil {
		return err
	}
	is := func(w workspace.CompanionWindowState) bool { return w.WindowID == windowID }
	from := slices.IndexFunc(st.CompanionWindows, is)
	stored, err := LoadSession(root)
	if err != nil {
		return nil // reset: it has no windows
	}
	to := slices.IndexFunc(stored.CompanionWindows, is)
	if from < 0 || to < 0 {
		return nil
	}
	own := st.CompanionWindows[from]
	stored.CompanionWindows[to] = own
	if err := SaveSession(root, *stored); err != nil {
		return err
	}
	if s.companions == nil {
		s.companions = map[string]workspace.CompanionWindowState{}
	}
	s.companions[windowID] = own
	return nil
}

// validateSession runs WorkspaceSessionState.Validate (LW-192): schemaVersion, every layout,
// window ids, geometry and ids unique across the session, in one ValidationErrors.
func validateSession(st workspace.WorkspaceSessionState) error {
	return st.Validate()
}

func sessionReset(step string, cause error) error {
	return fmt.Errorf("%w: %s %s: %w", ErrSessionReset, step, sessionFile, cause)
}
