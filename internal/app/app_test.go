package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/benyallan/luz-writer/internal/bridge"
	"github.com/benyallan/luz-writer/internal/compiler/ast"
	"github.com/benyallan/luz-writer/internal/compiler/engines"
	domain "github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/events"
	"github.com/benyallan/luz-writer/internal/exporter"
	"github.com/benyallan/luz-writer/internal/platform/ids"
)

// emitRec records what the app sends to the main window.
type emitRec struct {
	mu    sync.Mutex
	calls []emitCall
}

type emitCall struct {
	ctx  context.Context
	name string
	data []any
}

func (r *emitRec) emit(ctx context.Context, name string, data ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, emitCall{ctx, name, data})
}

func (r *emitRec) got() []emitCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]emitCall(nil), r.calls...)
}

// waitFor polls until cond holds; emitters run on their own goroutine.
func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met in time")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// newApp builds an App that never touches the user cache dir and runs no real program.
func newApp(t *testing.T, emit EmitFunc) *App {
	t.Helper()
	cache, err := exporter.NewLuaCache(filepath.Join(t.TempDir(), "texmf-var"))
	if err != nil {
		t.Fatal(err)
	}
	a, err := New(Options{Emit: emit, Runner: noRunner{}, LuaCache: cache})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { a.OnShutdown(context.Background()) })
	return a
}

// noRunner finds no program, so every engine is reported unavailable.
type noRunner struct{ engines.CommandRunner }

func (noRunner) LookPath(string) (string, error) { return "", errors.New("not found") }

func wantBridgeCode(t *testing.T, err error, code bridge.ErrorCode) {
	t.Helper()
	var be *bridge.BridgeError
	if !errors.As(err, &be) || be.Code != code {
		t.Fatalf("err = %v, want *BridgeError %s", err, code)
	}
}

func TestApp_BindsTheFourMVPBridges(t *testing.T) {
	a := newApp(t, nil)
	got := a.Bind()
	want := []any{a.Project, a.Document, a.Typography, a.Export}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Bind() = %v, want %v", got, want)
	}
	for i, b := range got {
		if reflect.ValueOf(b).IsNil() {
			t.Fatalf("bound service %d is nil", i)
		}
	}
}

func TestApp_StartsWithNoProjectAndNoPlugins(t *testing.T) {
	a := newApp(t, (&emitRec{}).emit)
	a.OnStartup(context.Background())
	// The empty window's first call: it must reach the bridge and get a mapped error.
	_, err := a.Project.GetActiveProject()
	wantBridgeCode(t, err, bridge.ErrProjectNotOpen)
	if _, err := a.Typography.ListEngines(); err != nil {
		t.Fatalf("ListEngines: %v", err)
	}
	if _, err := a.Typography.GetPreambleCatalog(); err != nil {
		t.Fatalf("GetPreambleCatalog: %v", err)
	}
}

func TestApp_HubEventsReachTheMainWindowAsEnvelopes(t *testing.T) {
	rec := &emitRec{}
	a := newApp(t, rec.emit)
	type key struct{}
	ctx := context.WithValue(context.Background(), key{}, "wails")
	a.OnStartup(ctx)
	a.OnStartup(ctx) // a second call must not add a second emitter

	m, err := a.Project.CreateProject(filepath.Join(t.TempDir(), "book"), "Book", "")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	waitFor(t, func() bool { return len(rec.got()) >= 1 })
	time.Sleep(20 * time.Millisecond)
	calls := rec.got()
	if len(calls) != 1 {
		t.Fatalf("%d window events, want exactly 1", len(calls))
	}
	c := calls[0]
	if c.ctx != ctx || c.name != events.TopicProjectManifestUpdated || len(c.data) != 1 {
		t.Fatalf("emit = %+v, want the Wails ctx, topic %s and one envelope", c, events.TopicProjectManifestUpdated)
	}
	env, ok := c.data[0].(events.Envelope)
	if !ok {
		t.Fatalf("data = %T, want events.Envelope", c.data[0])
	}
	pm, ok := env.Payload.(*domain.ProjectManifest)
	if env.Topic != events.TopicProjectManifestUpdated || !ok || pm.ProjectID != m.ProjectID {
		t.Fatalf("envelope = %+v", env)
	}
}

func TestApp_ExportPreflightIsWired(t *testing.T) {
	a := newApp(t, nil)
	a.OnStartup(context.Background())
	m, err := a.Project.CreateProject(filepath.Join(t.TempDir(), "book"), "Book", "")
	if err != nil {
		t.Fatal(err)
	}
	p := domain.NewDefaultPDFProfile(ids.New(), "Print", "print", m.Compositions[0].ID)
	if err := a.Export.SaveExportProfiles([]domain.ExportProfile{p}); err != nil {
		t.Fatalf("SaveExportProfiles: %v", err)
	}
	if _, err := a.Export.RunPreFlight(p.ID); err != nil {
		t.Fatalf("RunPreFlight: %v", err)
	}
}

// LW-226: New wires project switches to the batch exports, for each way to switch. The manifest is
// published before the switch is over, and Go subscribers run inside it.
func TestApp_NoBatchExportDuringAProjectSwitch(t *testing.T) {
	a := newApp(t, nil)
	a.OnStartup(context.Background())
	var during []error
	unsubscribe := a.Hub().Subscribe(events.TopicProjectManifestUpdated, func(events.Envelope) {
		_, err := a.Export.RunBatchExport([]string{ids.New()})
		during = append(during, err)
	})
	dir := filepath.Join(t.TempDir(), "book")
	if _, err := a.Project.CreateProject(dir, "Book", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Project.OpenProject(dir); err != nil {
		t.Fatal(err)
	}
	unsubscribe()
	if len(during) != 2 {
		t.Fatalf("%d switches seen, want 2", len(during))
	}
	for _, err := range during {
		wantBridgeCode(t, err, bridge.ErrValidationFailed)
	}
	if _, err := a.Export.RunBatchExport([]string{ids.New()}); err != nil {
		t.Fatalf("RunBatchExport after the switch: %v", err)
	}
}

func TestApp_OnShutdownStopsEverything(t *testing.T) {
	rec := &emitRec{}
	a := newApp(t, rec.emit)
	a.OnStartup(context.Background())
	if _, err := a.Project.CreateProject(filepath.Join(t.TempDir(), "book"), "Book", ""); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(rec.got()) == 1 })

	a.OnShutdown(context.Background())
	if a.ctx.Err() == nil {
		t.Fatal("app context not cancelled on shutdown")
	}
	_, err := a.Project.GetActiveProject()
	wantBridgeCode(t, err, bridge.ErrProjectNotOpen)

	// The window is disconnected: later events are not emitted.
	a.Hub().Publish(events.TopicProjectManifestUpdated, "", nil)
	time.Sleep(30 * time.Millisecond)
	if n := len(rec.got()); n != 1 {
		t.Fatalf("%d window events after shutdown, want 1", n)
	}
	a.OnShutdown(context.Background()) // idempotent
}

func TestApp_HeadlessWithoutEmit(t *testing.T) {
	a := newApp(t, nil)
	a.OnStartup(context.Background())
	if _, err := a.Project.CreateProject(filepath.Join(t.TempDir(), "book"), "Book", ""); err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
}

func TestFormatError_SendsBridgeErrorsAsObjects(t *testing.T) {
	be := &bridge.BridgeError{Code: bridge.ErrValidationFailed, Message: "bad", Details: map[string]any{"problems": []string{"x"}}}
	if got := FormatError(be); got != be {
		t.Fatalf("FormatError(*BridgeError) = %#v, want the same *BridgeError", got)
	}
	if got := FormatError(fmt.Errorf("wrapped: %w", be)); got != be {
		t.Fatalf("FormatError(wrapped) = %#v, want the inner *BridgeError", got)
	}
	got, ok := FormatError(errors.New("boom /home/secret")).(*bridge.BridgeError)
	if !ok || got.Code != bridge.ErrInternal || strings.Contains(got.Message, "/home/secret") {
		t.Fatalf("FormatError(plain) = %#v, want sanitised ERR_INTERNAL", got)
	}
	if FormatError(nil) != nil {
		t.Fatal("FormatError(nil) != nil")
	}
	b, err := json.Marshal(FormatError(be))
	if err != nil || string(b) != `{"code":"ERR_VALIDATION_FAILED","message":"bad","details":{"problems":["x"]}}` {
		t.Fatalf("JSON = %s, %v", b, err)
	}
}

func TestApp_FolderDialogUsesTheWindowContext(t *testing.T) {
	t.Parallel()
	cache, err := exporter.NewLuaCache(filepath.Join(t.TempDir(), "texmf-var"))
	if err != nil {
		t.Fatal(err)
	}
	type ctxKey struct{}
	dir := filepath.Join(t.TempDir(), "book")
	var gotTitle string
	var gotCtx context.Context
	a, err := New(Options{
		Runner:   noRunner{},
		LuaCache: cache,
		OpenDirectoryDialog: func(ctx context.Context, title string) (string, error) {
			gotCtx, gotTitle = ctx, title
			return dir, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.OnShutdown(context.Background()) })

	// Before OnStartup there is no window to show the dialog on.
	_, err = a.Project.OpenProjectInteractive()
	wantBridgeCode(t, err, bridge.ErrInternal)

	uiCtx := context.WithValue(context.Background(), ctxKey{}, "window")
	a.OnStartup(uiCtx)
	m, err := a.Project.CreateProjectInteractive("Book", "en")
	if err != nil || m == nil {
		t.Fatalf("CreateProjectInteractive = %v, %v", m, err)
	}
	if gotCtx != uiCtx || gotTitle == "" {
		t.Fatalf("dialog got ctx %v title %q; want the OnStartup context and a title", gotCtx, gotTitle)
	}
}

func TestApp_NoFolderDialogWithoutOption(t *testing.T) {
	t.Parallel()
	a := newApp(t, nil)
	a.OnStartup(context.Background())
	_, err := a.Project.OpenProjectInteractive()
	wantBridgeCode(t, err, bridge.ErrInternal)
}

// LW-204: the first close is held and the window is asked to save; the close the window then
// triggers goes through; without an answer the fallback quits after closeGrace.
func TestOnBeforeClose_HoldsFirstCloseAndAsksTheWindowToSave(t *testing.T) {
	var mu sync.Mutex
	var emitted []string
	emit := func(_ context.Context, name string, _ ...any) {
		mu.Lock()
		defer mu.Unlock()
		emitted = append(emitted, name)
	}
	a := newApp(t, emit)
	quits := 0
	a.quit = func(context.Context) { quits++ }
	var scheduled time.Duration
	var fallback func()
	a.afterFunc = func(d time.Duration, f func()) func() bool {
		scheduled, fallback = d, f
		return func() bool { return true }
	}

	ctx := context.Background()
	if !a.OnBeforeClose(ctx) {
		t.Fatal("first close was not held")
	}
	mu.Lock()
	got := slices.Clone(emitted)
	mu.Unlock()
	if !slices.Contains(got, BeforeCloseEvent) {
		t.Fatalf("emitted %v, want %q", got, BeforeCloseEvent)
	}
	if scheduled != closeGrace || fallback == nil {
		t.Fatalf("fallback scheduled after %v", scheduled)
	}
	if a.OnBeforeClose(ctx) {
		t.Fatal("second close (the window's Quit) was held")
	}
	fallback()
	if quits != 1 {
		t.Fatalf("fallback quit %d times", quits)
	}
}

func TestOnBeforeClose_WithoutWindowNeverHolds(t *testing.T) {
	a := newApp(t, nil)
	a.quit = func(context.Context) { t.Fatal("quit called") }
	if a.OnBeforeClose(context.Background()) {
		t.Fatal("close held without a window to answer")
	}
	b := newApp(t, func(context.Context, string, ...any) {})
	if b.OnBeforeClose(context.Background()) {
		t.Fatal("close held without a Quit function")
	}
}

// LW-212: a node save that reached Go before shutdown finishes, and is written, before the
// project is closed.
func TestApp_OnShutdownWaitsForSaveInProgress(t *testing.T) {
	a := newApp(t, nil)
	root := filepath.Join(t.TempDir(), "book")
	m, err := a.Project.CreateProject(root, "Book", "")
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}
	nodeID := m.Tree[0].ID
	doc, err := a.Document.LoadNodeDocument(nodeID)
	if err != nil {
		t.Fatalf("LoadNodeDocument: %v", err)
	}

	// Hold the node's write lock so the save below blocks inside Go.
	locked := make(chan struct{})
	unlock := make(chan struct{})
	go func() {
		_, _ = a.ws.Docs().Update(nodeID, func(*ast.NodeDocument) error {
			close(locked)
			<-unlock
			return nil
		})
	}()
	<-locked

	saved := make(chan error, 1)
	next := doc.Document
	next.Doc = ast.Node{Type: "doc", Content: []ast.Node{{Type: "paragraph", Content: []ast.Node{{Type: "text", Text: "kept at shutdown"}}}}}
	go func() {
		_, err := a.Document.SaveNodeDocument(next, bridge.OverwriteRevision, "w")
		saved <- err
	}()
	time.Sleep(20 * time.Millisecond) // the save is now waiting for the node lock

	shut := make(chan struct{})
	go func() {
		a.OnShutdown(context.Background())
		close(shut)
	}()
	select {
	case <-shut:
		t.Fatal("OnShutdown returned while a save was in progress")
	case <-time.After(100 * time.Millisecond):
	}
	close(unlock)
	if err := <-saved; err != nil {
		t.Fatalf("SaveNodeDocument: %v", err)
	}
	<-shut
	raw, err := os.ReadFile(filepath.Join(root, "nodes", nodeID+".ast.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "kept at shutdown") {
		t.Fatalf("node file does not hold the saved text: %s", raw)
	}
}

// LW-214: the fallback quit stops once the window's own Quit arrives, and on shutdown.
func TestOnBeforeClose_StopsFallbackOnNormalQuit(t *testing.T) {
	a := newApp(t, func(context.Context, string, ...any) {})
	a.quit = func(context.Context) {}
	stops := 0
	a.afterFunc = func(time.Duration, func()) func() bool { return func() bool { stops++; return true } }
	ctx := context.Background()
	if !a.OnBeforeClose(ctx) {
		t.Fatal("first close was not held")
	}
	if a.OnBeforeClose(ctx) {
		t.Fatal("the window's Quit was held")
	}
	if stops != 1 {
		t.Fatalf("fallback stopped %d times after the window quit, want 1", stops)
	}
	a.OnShutdown(ctx)
	if stops != 1 {
		t.Fatalf("fallback stopped again on shutdown: %d", stops)
	}

	// Shutdown with the fallback still pending stops it.
	b := newApp(t, func(context.Context, string, ...any) {})
	b.quit = func(context.Context) {}
	bStops := 0
	b.afterFunc = func(time.Duration, func()) func() bool { return func() bool { bStops++; return true } }
	b.OnBeforeClose(ctx)
	b.OnShutdown(ctx)
	if bStops != 1 {
		t.Fatalf("shutdown stopped the pending fallback %d times, want 1", bStops)
	}
}

// LW-214: before the window reports its close guard, a close goes through at once.
func TestOnBeforeClose_WaitsForTheCloseGuardOnlyOnceItIsReady(t *testing.T) {
	var emitted []string
	a := newApp(t, func(_ context.Context, name string, _ ...any) { emitted = append(emitted, name) })
	a.quit = func(context.Context) {}
	a.afterFunc = func(time.Duration, func()) func() bool { return func() bool { return true } }
	var ready func(...any)
	a.onEvent = func(_ context.Context, name string, cb func(...any)) func() {
		if name == CloseGuardReadyEvent {
			ready = cb
		}
		return func() {}
	}
	ctx := context.Background()
	a.OnStartup(ctx)
	if ready == nil {
		t.Fatalf("OnStartup did not subscribe to %q", CloseGuardReadyEvent)
	}
	if a.OnBeforeClose(ctx) {
		t.Fatal("close held before the window's close guard was ready")
	}
	if slices.Contains(emitted, BeforeCloseEvent) {
		t.Fatal("asked a window with no close guard to save")
	}
	ready()
	if !a.OnBeforeClose(ctx) {
		t.Fatal("close not held once the close guard was ready")
	}
	if !slices.Contains(emitted, BeforeCloseEvent) {
		t.Fatalf("emitted %v, want %q", emitted, BeforeCloseEvent)
	}
}
