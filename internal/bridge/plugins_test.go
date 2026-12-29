package bridge_test

import (
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/benyallan/luz-writer/internal/bridge"
	"github.com/benyallan/luz-writer/internal/compiler/ast"
	domain "github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/workspace"
)

type fakeWindows struct {
	opened []domain.WorkspaceTab
	closed []string
	err    error

	closeErr error
}

func (f *fakeWindows) Open(tab domain.WorkspaceTab) (string, string, error) {
	f.opened = append(f.opened, tab)
	return "w1", "http://127.0.0.1:1/", f.err
}

func (f *fakeWindows) Close(id string) error {
	f.closed = append(f.closed, id)
	return f.closeErr
}

func TestPluginAndWindowBridge(t *testing.T) {
	dir := t.TempDir() // before the Cleanup: Windows removes no folder that the project holds open
	ws := workspace.NewService(nil, nil)
	t.Cleanup(func() { _ = ws.Close() })
	w := &fakeWindows{}
	for _, d := range []bridge.PluginAndWindowDeps{{}, {Workspace: ws}, {Windows: w}} {
		if _, err := bridge.NewPluginAndWindowBridge(d); err == nil {
			t.Errorf("NewPluginAndWindowBridge(%+v) worked", d)
		}
	}
	b, err := bridge.NewPluginAndWindowBridge(bridge.PluginAndWindowDeps{Workspace: ws, Windows: w})
	if err != nil {
		t.Fatal(err)
	}
	code := func(err error) bridge.ErrorCode {
		var be *bridge.BridgeError
		if !errors.As(err, &be) {
			t.Fatalf("err = %v, want a *BridgeError", err)
		}
		return be.Code
	}
	tab := domain.WorkspaceTab{ID: "t1", Kind: "preamble-form", TargetID: "project", Title: "Defaults", Pinned: true}

	if got, err := b.GetInspectorSchema(); err != nil || !reflect.DeepEqual(got, ast.CoreProperties()) {
		t.Errorf("GetInspectorSchema = %+v, %v", got, err)
	}
	if _, err := b.OpenCompanionWindow(tab); code(err) != bridge.ErrProjectNotOpen {
		t.Errorf("no project: %v", err)
	}
	if _, err := ws.Create(filepath.Join(dir, "book"), "Book", ""); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []domain.WorkspaceTab{{Kind: "node-editor"}, {ID: "t"}, {ID: "t", Kind: "other"}} {
		if _, err := b.OpenCompanionWindow(bad); code(err) != bridge.ErrValidationFailed {
			t.Errorf("%+v: %v", bad, err)
		}
	}
	if len(w.opened) != 0 {
		t.Fatalf("opened %+v", w.opened)
	}
	info, err := b.OpenCompanionWindow(tab)
	if err != nil || *info != (bridge.CompanionWindowInfo{WindowID: "w1", URL: "http://127.0.0.1:1/"}) || w.opened[0] != tab {
		t.Errorf("%+v, %v, opened %+v", info, err, w.opened)
	}
	w.err = errors.New("no port at /home/x")
	if _, err := b.OpenCompanionWindow(tab); code(err) != bridge.ErrInternal {
		t.Errorf("server error: %v", err)
	}
	if err := b.CloseCompanionWindow("w1"); err != nil || len(w.closed) != 1 || w.closed[0] != "w1" {
		t.Errorf("close: %v, %v", err, w.closed)
	}
	w.closeErr = &bridge.CompanionHeldError{Reason: "“One” is not saved."}
	if err := b.CloseCompanionWindow("w1"); code(err) != bridge.ErrValidationFailed || !strings.Contains(err.Error(), "“One” is not saved.") {
		t.Errorf("held: %v", err)
	}
}
