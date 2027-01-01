package app

import (
	"context"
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
	"github.com/benyallan/luz-writer/internal/platform/fsutil"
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

func TestApp_BindsTheFiveBridges(t *testing.T) {
	a := newApp(t, nil)
	got := a.Bind()
	want := []any{a.Project, a.Document, a.Typography, a.Export, a.Windows}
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

func TestFormatError_SendsBridgeErrorsAsJSONText(t *testing.T) {
	be := &bridge.BridgeError{Code: bridge.ErrValidationFailed, Message: "bad", Details: map[string]any{"problems": []string{"x"}}}
	const text = `{"code":"ERR_VALIDATION_FAILED","message":"bad","details":{"problems":["x"]}}`
	for name, tc := range map[string]struct {
		err  error
		want any
	}{
		"bridge error": {be, text},
		"wrapped":      {fmt.Errorf("wrapped: %w", be), text},
		"other error":  {errors.New("boom /home/secret"), `{"code":"ERR_INTERNAL","message":"an unexpected internal error occurred"}`},
		"details that JSON cannot hold": {
			&bridge.BridgeError{Code: bridge.ErrValidationFailed, Message: "bad", Details: func() {}},
			`{"code":"ERR_VALIDATION_FAILED","message":"bad"}`,
		},
		"none": {nil, nil},
	} {
		if got := FormatError(tc.err); got != tc.want {
			t.Errorf("%s: FormatError = %#v, want %#v", name, got, tc.want)
		}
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

// closeWindow is an app whose window has a close guard: it records what Go does and answers.
type closeWindow struct {
	*App
	asked, quits int
	scheduled    time.Duration
	fallback     func()
	stops        int
	answer       map[string]func(...any)
}

func newCloseWindow(t *testing.T) *closeWindow {
	t.Helper()
	w := &closeWindow{answer: map[string]func(...any){}}
	w.App = newApp(t, func(_ context.Context, name string, _ ...any) {
		if name == BeforeCloseEvent {
			w.asked++
		}
	})
	// Like Wails: Quit asks OnBeforeClose and quits only when it lets the close through.
	w.quit = func(ctx context.Context) {
		if !w.OnBeforeClose(ctx) {
			w.quits++
		}
	}
	w.afterFunc = func(d time.Duration, f func()) func() bool {
		w.scheduled, w.fallback = d, f
		return func() bool { w.stops++; return true }
	}
	w.onEvent = func(_ context.Context, name string, cb func(...any)) func() {
		w.answer[name] = cb
		return func() {}
	}
	w.OnStartup(context.Background())
	w.answer[CloseGuardReadyEvent]()
	return w
}

// LW-204, LW-278: closes are held while the window saves, also a second click on the close
// button; the window's answer quits the app.
func TestOnBeforeClose_HoldsUntilTheWindowAnswers(t *testing.T) {
	w := newCloseWindow(t)
	ctx := context.Background()
	for range 2 {
		if !w.OnBeforeClose(ctx) {
			t.Fatal("close was not held")
		}
	}
	if w.asked != 1 || w.scheduled != closeGrace {
		t.Fatalf("asked %d times, fallback after %v", w.asked, w.scheduled)
	}
	w.answer[CloseReadyEvent]()
	if w.quits != 1 || w.stops != 1 {
		t.Fatalf("quit %d times, fallback stopped %d times, want 1 and 1", w.quits, w.stops)
	}
}

// LW-278: a held close leaves the app open, whatever the old fallback does; the next close asks
// again, and the author can still quit without saving.
func TestOnBeforeClose_HeldKeepsTheAppOpen(t *testing.T) {
	w := newCloseWindow(t)
	ctx := context.Background()
	w.OnBeforeClose(ctx)
	old := w.fallback
	w.answer[CloseHeldEvent]()
	if w.stops != 1 {
		t.Fatalf("fallback stopped %d times, want 1", w.stops)
	}
	old()
	if !w.OnBeforeClose(ctx) || w.asked != 2 {
		t.Fatalf("the next close was not asked again (asked %d times)", w.asked)
	}
	old()
	if w.quits != 0 {
		t.Fatal("an old fallback quit the app")
	}
	w.answer[CloseHeldEvent]()
	w.answer[CloseReadyEvent]()
	if w.quits != 1 {
		t.Fatalf("quit %d times, want 1", w.quits)
	}
}

// A window that does not answer cannot keep the app open, also after an earlier held close.
func TestOnBeforeClose_QuitsWithoutAnAnswer(t *testing.T) {
	w := newCloseWindow(t)
	ctx := context.Background()
	w.OnBeforeClose(ctx)
	w.answer[CloseHeldEvent]()
	w.OnBeforeClose(ctx)
	w.fallback()
	if w.quits != 1 {
		t.Fatalf("fallback quit %d times, want 1", w.quits)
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
// project is closed, also when it takes longer than the retries of one rename (LW-341).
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
			return errors.New("only the save below writes")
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
	case <-time.After(fsutil.RenameRetryTime + 200*time.Millisecond):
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

// LW-280: the system ends the app (SIGTERM) also when some text cannot be saved, whether the close
// is new, already held, or waiting for the author's answer. The window still saves first.
func TestTerminate_DoesNotWaitForTheAuthor(t *testing.T) {
	ctx := context.Background()
	for name, before := range map[string]func(w *closeWindow){
		"app in use":    func(*closeWindow) {},
		"close held":    func(w *closeWindow) { w.OnBeforeClose(ctx) },
		"question open": func(w *closeWindow) { w.OnBeforeClose(ctx); w.answer[CloseHeldEvent]() },
	} {
		t.Run(name, func(t *testing.T) {
			w := newCloseWindow(t)
			before(w)
			shows := 0
			w.show = func(context.Context) { shows++ }
			w.Terminate()
			if w.asked == 0 || w.quits != 0 {
				t.Fatalf("asked the window to save %d times and quit %d times before its answer", w.asked, w.quits)
			}
			w.answer[CloseHeldEvent]()
			if w.quits != 1 || shows != 0 {
				t.Fatalf("quit %d times, showed the window %d times, want 1 and 0", w.quits, shows)
			}
		})
	}
}

// LW-281, LW-287: Wails cannot quit while the folder dialog is open, so the app shuts down and ends
// the process itself, once the window has saved.
func TestTerminate_WithTheFolderDialogOpen(t *testing.T) {
	ctx := context.Background()
	open := func(t *testing.T) (w *closeWindow, exits *int, closeDialog func()) {
		w = newCloseWindow(t)
		exits = new(int)
		w.exit = func() {
			if w.ctx.Err() == nil {
				t.Error("the process ended before OnShutdown")
			}
			*exits++
		}
		opened, end, closed := make(chan struct{}), make(chan struct{}), make(chan struct{})
		w.dialog = func(context.Context, string) (string, error) { close(opened); <-end; return "", nil }
		go func() { defer close(closed); _, _ = w.pickDirectory("Open project") }()
		<-opened
		closeDialog = sync.OnceFunc(func() { close(end); <-closed })
		t.Cleanup(closeDialog)
		return w, exits, closeDialog
	}
	for _, answer := range []string{CloseReadyEvent, CloseHeldEvent} {
		t.Run(answer, func(t *testing.T) {
			w, exits, _ := open(t)
			w.Terminate()
			if w.asked != 1 || *exits != 0 {
				t.Fatalf("asked the window %d times and ended %d times before its answer", w.asked, *exits)
			}
			w.answer[answer]()
			if *exits != 1 {
				t.Fatalf("process ended %d times, want 1", *exits)
			}
		})
	}
	t.Run("the author quits", func(t *testing.T) {
		w, exits, _ := open(t)
		w.OnBeforeClose(ctx)
		w.answer[CloseReadyEvent]()
		if *exits != 1 || w.quits != 0 {
			t.Fatalf("ended %d times, quit %d times, want 1 and 0", *exits, w.quits)
		}
	})
	t.Run("dialog closed again", func(t *testing.T) {
		w, exits, closeDialog := open(t)
		closeDialog()
		w.Terminate()
		w.answer[CloseReadyEvent]()
		if *exits != 0 || w.quits != 1 {
			t.Fatalf("ended %d times, quit %d times, want 0 and 1", *exits, w.quits)
		}
	})
	t.Run("no dialog opens any more", func(t *testing.T) {
		w := newCloseWindow(t)
		w.dialog = func(context.Context, string) (string, error) { t.Error("dialog opened"); return "x", nil }
		w.Terminate()
		if dir, err := w.pickDirectory("Open project"); dir != "" || err != nil {
			t.Fatalf("pickDirectory = %q, %v, want a cancelled dialog", dir, err)
		}
	})
	t.Run("the author quits and the window has answered: no dialog opens any more", func(t *testing.T) {
		w := newCloseWindow(t)
		opened := 0
		w.dialog = func(context.Context, string) (string, error) { opened++; return "x", nil }
		w.OnBeforeClose(ctx)
		if dir, err := w.pickDirectory("Open project"); dir != "x" || err != nil {
			t.Fatalf("pickDirectory = %q, %v before the answer, which may be to stay open", dir, err)
		}
		w.answer[CloseReadyEvent]()
		if dir, err := w.pickDirectory("Open project"); dir != "" || err != nil || opened != 1 {
			t.Fatalf("pickDirectory = %q, %v, want a cancelled dialog", dir, err)
		}
	})
	t.Run("the author quits, and the window stays open", func(t *testing.T) {
		w, exits, _ := open(t)
		w.OnBeforeClose(ctx)
		w.answer[CloseHeldEvent]()
		if *exits != 0 || w.quits != 0 {
			t.Fatalf("ended %d times, quit %d times, want none", *exits, w.quits)
		}
	})
}

// LW-225: Wails drops a ready event that comes before OnStartup listens for it. The window's guard
// answers the question that OnStartup asks next, so closes are held all the same.
func TestOnStartup_AsksTheCloseGuardAgain(t *testing.T) {
	answer := map[string]func(...any){}
	window := func(name string) { // the window emits an event: lost without a listener
		if cb := answer[name]; cb != nil {
			cb()
		}
	}
	queries := 0
	a := newApp(t, func(_ context.Context, name string, _ ...any) {
		if name == CloseGuardQueryEvent {
			queries++
			window(CloseGuardReadyEvent)
		}
	})
	a.quit = func(context.Context) {}
	a.afterFunc = func(time.Duration, func()) func() bool { return func() bool { return true } }
	a.onEvent = func(_ context.Context, name string, cb func(...any)) func() {
		answer[name] = cb
		return func() {}
	}
	ctx := context.Background()
	window(CloseGuardReadyEvent)
	a.OnStartup(ctx)
	if !a.OnBeforeClose(ctx) {
		t.Fatal("close not held: the ready event sent before OnStartup was lost")
	}
	a.OnStartup(ctx)
	if queries != 1 {
		t.Fatalf("asked the close guard %d times, want 1", queries)
	}
}

// LW-280: a signal that comes while the window is still opening ends the app once it is ready.
func TestTerminate_WhileTheWindowOpens(t *testing.T) {
	a := newApp(t, func(context.Context, string, ...any) {})
	quits := 0
	a.quit = func(context.Context) { quits++ }
	answer := map[string]func(...any){}
	a.onEvent = func(_ context.Context, name string, cb func(...any)) func() {
		answer[name] = cb
		return func() {}
	}
	a.Terminate()
	if quits != 0 {
		t.Fatal("quit called without a window")
	}
	a.OnStartup(context.Background())
	answer[CloseGuardReadyEvent]()
	if quits != 1 {
		t.Fatalf("quit %d times once the window was ready, want 1", quits)
	}
}

// LW-280: the author must see the question, so a held close shows the window; a close that quits
// does not.
func TestOnBeforeClose_HeldShowsTheWindow(t *testing.T) {
	w := newCloseWindow(t)
	shows := 0
	w.show = func(context.Context) { shows++ }
	w.OnBeforeClose(context.Background())
	if shows != 0 {
		t.Fatal("window shown before its answer")
	}
	w.answer[CloseHeldEvent]()
	if shows != 1 || w.quits != 0 {
		t.Fatalf("showed the window %d times and quit %d times, want 1 and 0", shows, w.quits)
	}
	w.answer[CloseReadyEvent]()
	if shows != 1 {
		t.Fatal("window shown while quitting")
	}
}

// LW-214: shutdown stops a fallback quit that is still pending.
func TestOnShutdown_StopsTheFallback(t *testing.T) {
	w := newCloseWindow(t)
	w.OnBeforeClose(context.Background())
	w.OnShutdown(context.Background())
	if w.stops != 1 {
		t.Fatalf("shutdown stopped the pending fallback %d times, want 1", w.stops)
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
