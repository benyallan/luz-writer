// Package app is the composition root of Luz Writer: it builds the Core services, binds the
// Wails bridges (specs/06 §1, §3) and connects the EventHub to the main window (§4).
package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"sync"
	"time"

	"github.com/benyallan/luz-writer/internal/bridge"
	"github.com/benyallan/luz-writer/internal/compiler/engines"
	"github.com/benyallan/luz-writer/internal/compiler/solver"
	"github.com/benyallan/luz-writer/internal/events"
	"github.com/benyallan/luz-writer/internal/exporter"
	"github.com/benyallan/luz-writer/internal/platform/fsutil"
	"github.com/benyallan/luz-writer/internal/plugins"
	"github.com/benyallan/luz-writer/internal/workspace"
	"github.com/benyallan/luz-writer/internal/workspace/companion"
)

// MainWindowEmitterID is the EventHub emitter id of the main Wails window.
const MainWindowEmitterID = "main"

// EmitFunc sends one event to the main window. In the app it is runtime.EventsEmit.
type EmitFunc func(ctx context.Context, name string, data ...any)

// DirectoryDialogFunc shows the native folder dialog of the main window and returns the chosen
// directory, or "" when the user cancels. In the app it wraps runtime.OpenDirectoryDialog.
type DirectoryDialogFunc func(ctx context.Context, title string) (string, error)

// QuitFunc quits the application. In the app it is runtime.Quit.
type QuitFunc func(ctx context.Context)

// ExitFunc ends the process at once. In the app it is os.Exit(0).
type ExitFunc func()

// OnEventFunc subscribes to a Wails runtime event of the main window and returns the
// unsubscribe function. In the app it is runtime.EventsOn.
type OnEventFunc func(ctx context.Context, name string, cb func(data ...any)) func()

// BeforeCloseEvent is the Wails runtime event (not an EventHub topic) that asks the main window
// to save its pending edits and then answer with CloseReadyEvent or CloseHeldEvent (LW-204,
// LW-278, frontend/src/lifecycle/closeGuard.ts).
const BeforeCloseEvent = "app:before-close"

// CloseReadyEvent is the window's answer that the app may quit: everything is saved, or the
// author chose to quit without saving.
const CloseReadyEvent = "app:close-ready"

// CloseHeldEvent is the window's answer that text could not be saved or project settings have
// unsaved changes: it asks the author, and the app stays open. The next close request asks the
// window again.
const CloseHeldEvent = "app:close-held"

// CloseGuardReadyEvent is the Wails runtime event (not an EventHub topic) the main window emits
// once its close guard listens for BeforeCloseEvent (LW-214). Until it arrives no window can
// answer, so OnBeforeClose lets the close through at once instead of waiting closeGrace.
const CloseGuardReadyEvent = "app:close-guard-ready"

// CloseGuardQueryEvent is the Wails runtime event (not an EventHub topic) with which OnStartup,
// once it listens for CloseGuardReadyEvent, asks the window to send it again (LW-225): Wails runs
// OnStartup while the window loads, and an event nobody listens for yet is lost.
const CloseGuardQueryEvent = "app:close-guard-query"

// companionStopWait bounds how long OnShutdown waits for the calls of companion windows.
const companionStopWait = 2 * time.Second

// documentWriteWait bounds how long OnShutdown then waits for node writes in progress (LW-212).
// Closing the project under a write loses its text, so this is longer than two writes of one node
// take, one after the other, when Windows holds the file for all of their retries (LW-341).
const documentWriteWait = 2*fsutil.RenameRetryTime + 2*time.Second

// closeGrace is how long OnBeforeClose waits for the window's answer before quitting anyway. It is longer than the window's own flush timeout.
const closeGrace = 5 * time.Second

// Options configure New.
type Options struct {
	// Emit forwards hub events to the main window. Nil means no window (tests, headless).
	Emit EmitFunc
	// Quit quits the app, once the window answers a held close or closeGrace ends. Nil means
	// OnBeforeClose never holds a close.
	Quit QuitFunc
	// Exit ends the process after OnShutdown when the app quits while a folder dialog is open
	// (LW-281, LW-287): Wails would first wait for the author to close the dialog. Nil means Quit is
	// used then too.
	Exit ExitFunc
	// Show brings the main window back when it is minimised or hidden, so that the author sees
	// the question of a held close. Nil means nothing is shown.
	Show func(ctx context.Context)
	// OnEvent subscribes to the main window's runtime events (CloseGuardReadyEvent and its
	// answers to a held close). Nil means the window's readiness is never known: a close is held
	// and the app quits after closeGrace.
	OnEvent OnEventFunc
	// OpenDirectoryDialog backs ProjectBridge's interactive methods (D-40). Nil means no
	// dialog: those methods fail with ERR_INTERNAL.
	OpenDirectoryDialog DirectoryDialogFunc
	// Runner starts external programs (engine probe, TeX runs). Nil means engines.ExecRunner{}.
	Runner engines.CommandRunner
	// EngineDirs are extra directories searched for TeX engines before PATH.
	EngineDirs []string
	// LuaCache is the app luaotfload cache. Nil opens exporter.DefaultLuaCache; when that
	// fails, lualatex runs with a cold per-run cache and a warning is logged.
	LuaCache *exporter.LuaCache
	// Assets is the built frontend, with index.html at its root, that companion windows load. Nil
	// means that none can be opened.
	Assets fs.FS
	// DataDir is the folder of the app's own data: plugins and licenses. Empty means no plugins.
	DataDir string
	// TrustedPublishers has the keys of the publishers whose plugins may be installed. Nil means none,
	// so every package is refused.
	TrustedPublishers plugins.TrustStore
	// OpenPluginDialog shows the file dialog for a plugin package. Nil means no dialog.
	OpenPluginDialog FileDialogFunc
}

// App owns the Core services and the Wails bridges. Bound by main.go through Bind, started by
// OnStartup and stopped by OnShutdown.
//
// Plugins can be installed and enabled, and their properties and roles are in the Inspector. Their
// scripts do not run yet, and their preamble options do not reach the solver (LW-356).
type App struct {
	ws      *workspace.Service
	hub     *events.Hub
	emit    EmitFunc
	dialog  DirectoryDialogFunc
	quit    QuitFunc
	exit    ExitFunc
	show    func(ctx context.Context)
	onEvent OnEventFunc
	// afterFunc schedules OnBeforeClose's fallback quit and returns its stop function;
	// time.AfterFunc outside tests.
	afterFunc func(d time.Duration, f func()) (stop func() bool)

	// ctx lives from New to OnShutdown; long calls that take it (engine detection) stop when
	// it is cancelled.
	ctx    context.Context
	cancel context.CancelFunc

	Project    *bridge.ProjectBridge
	Document   *bridge.DocumentBridge
	Typography *bridge.TypographyBridge
	Export     *bridge.ExportBridge
	Windows    *bridge.PluginAndWindowBridge
	// companions are the windows behind Windows.
	companions *companionWindows
	// unlockData lets another instance of the app use DataDir.
	unlockData func()

	mu      sync.Mutex
	started bool
	// uiCtx is the Wails context of OnStartup; the folder dialog needs it.
	uiCtx context.Context
	// dialogs counts the folder dialogs that are open.
	dialogs int
	// closing is set while the window is asked whether the app may quit.
	closing bool
	// closeSeq counts those requests, so a late fallback cannot answer a newer one.
	closeSeq int
	// terminating is set by Terminate: a held close quits, as nobody may be there to answer.
	terminating bool
	// mayClose is set once the app is to quit: the next close goes through.
	mayClose bool
	// guardReady is set when the window reports its close guard (CloseGuardReadyEvent).
	guardReady bool
	// stopFallback stops the fallback quit of OnBeforeClose; nil when none is pending.
	stopFallback func() bool
}

// New builds every Core service and bridge. It fails only on a wiring error.
func New(opts Options) (*App, error) {
	runner := opts.Runner
	if runner == nil {
		runner = engines.ExecRunner{}
	}
	luaCache := opts.LuaCache
	if luaCache == nil {
		c, err := exporter.DefaultLuaCache()
		if err != nil {
			slog.Warn("app: luaotfload cache unavailable, lualatex runs use a cold cache", "error", err)
		} else {
			luaCache = c
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	ok := false
	defer func() {
		if !ok {
			cancel()
		}
	}()

	ws := workspace.NewService(nil, plugins.RoleCatalog{})
	hub := events.NewHub()
	probe := engines.NewEngineProbe(runner, opts.EngineDirs...)
	reg := engines.DefaultRegistry()

	solv, err := newSolver(reg)
	if err != nil {
		return nil, err
	}

	pipelines := exporter.NewPipelineRegistry()
	pdf := exporter.PDFDeps{
		Workspace:    ws,
		Solver:       solv,
		Runner:       runner,
		EngineBinary: exporter.EngineBinaryFromProbe(probe),
		TexOptions:   exporter.TexRunOptions{LuaCache: luaCache},
		// TrustConfirmed stays nil until LW-164: at sandbox level none, custom TeX fails
		// closed (ADR-0002 ruling 1).
	}
	if err := exporter.RegisterBuiltinPipelines(pipelines, pdf, exporter.TexBundleDeps{Workspace: ws, Solver: solv}); err != nil {
		return nil, fmt.Errorf("app: register pipelines: %w", err)
	}
	if err := pipelines.Register(exporter.FormatEPUB, exporter.NewEPUBPipeline(exporter.EPUBDeps{Workspace: ws})); err != nil {
		return nil, fmt.Errorf("app: register pipelines: %w", err)
	}

	document, err := bridge.NewDocumentBridge(bridge.DocumentDeps{Workspace: ws, Hub: hub})
	if err != nil {
		return nil, fmt.Errorf("app: %w", err)
	}
	typography, err := bridge.NewTypographyBridge(bridge.TypographyDeps{
		Workspace: ws,
		Events:    hub,
		Probe:     probe,
		Registry:  reg,
		Context:   ctx,
	})
	if err != nil {
		return nil, fmt.Errorf("app: %w", err)
	}
	export := bridge.NewExportBridge(bridge.ExportDeps{
		Workspace: ws,
		Preflight: exporter.NewProjectPreflight(ws, nil, solv),
		Pipelines: pipelines,
		Hub:       hub,
		Context:   ctx,
	})

	a := &App{
		ctx:        ctx,
		cancel:     cancel,
		ws:         ws,
		hub:        hub,
		emit:       opts.Emit,
		dialog:     opts.OpenDirectoryDialog,
		quit:       opts.Quit,
		exit:       opts.Exit,
		show:       opts.Show,
		onEvent:    opts.OnEvent,
		afterFunc:  func(d time.Duration, f func()) func() bool { return time.AfterFunc(d, f).Stop },
		Document:   document,
		Typography: typography,
		Export:     export,
	}
	var picker bridge.DirectoryPicker
	if a.dialog != nil {
		picker = bridge.DirectoryPickerFunc(a.pickDirectory)
	}
	a.Project = bridge.NewProjectBridge(ws, hub, picker)
	// Closing, opening or creating a project first cancels a running batch export (LW-216), and
	// no other can start until it is done (LW-226).
	bridge.SetBeforeProjectSwitch(a.Project, func() (done func()) { return bridge.HoldBatchExports(export) })
	// The handler runs only once a window is open, long after New.
	var calls companion.CallHandler
	a.companions = newCompanionWindows(opts.Assets, hub, func(ctx context.Context, method string, args json.RawMessage, windowID string) (any, error) {
		return calls(ctx, method, args, windowID)
	})
	deps := bridge.PluginAndWindowDeps{Workspace: ws, Windows: a.companions, Context: ctx}
	// Licenses and Marketplace stay nil: neither the key that licenses are signed with nor the address
	// of the marketplace is decided (G-06).
	deps.Plugins, a.unlockData = openPlugins(opts.DataDir, opts.TrustedPublishers)
	if opts.OpenPluginDialog != nil {
		deps.PickPackage = func(title string) (string, error) { return a.pick(title, opts.OpenPluginDialog) }
	}
	a.Windows, err = bridge.NewPluginAndWindowBridge(deps)
	if err != nil {
		a.unlockData()
		return nil, fmt.Errorf("app: %w", err)
	}
	a.companions.setPluginFiles(bridge.PluginFiles(a.Windows))
	calls = companionCalls(a.Bind(), ws.SaveCompanionSession)
	ok = true
	return a, nil
}

// newSolver returns the preamble solver over the Core catalog.
func newSolver(reg *engines.Registry) (*solver.Solver, error) {
	cat := solver.NewCatalog()
	if err := cat.Register(bridge.CoreCatalog()...); err != nil {
		return nil, fmt.Errorf("app: core preamble catalog: %w", err)
	}
	return solver.NewSolver(cat, reg), nil
}

// Bind returns the Wails services to bind, in a fixed order.
func (a *App) Bind() []any {
	return []any{a.Project, a.Document, a.Typography, a.Export, a.Windows}
}

// Hub returns the EventHub every service publishes on.
func (a *App) Hub() *events.Hub { return a.hub }

// OnStartup is the wails.Run OnStartup hook: it connects the EventHub to the main window
// through the Wails context. A second call does nothing. The bridges take no context: long
// calls use the app context of New, cancelled by OnShutdown.
func (a *App) OnStartup(ctx context.Context) {
	if !a.start(ctx) {
		return
	}
	if a.emit != nil && a.onEvent != nil {
		a.emit(ctx, CloseGuardQueryEvent)
	}
}

// start is OnStartup without the question to the close guard, whose answer needs a.mu. It returns
// false when the app has started already.
func (a *App) start(ctx context.Context) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.started {
		return false
	}
	a.started = true
	a.uiCtx = ctx
	if a.emit != nil {
		a.hub.AddEmitter(MainWindowEmitterID, &windowEmitter{ctx: ctx, emit: a.emit})
	}
	if a.onEvent != nil {
		a.onEvent(ctx, CloseGuardReadyEvent, func(...any) {
			a.mu.Lock()
			a.guardReady = true
			terminating := a.terminating
			a.mu.Unlock()
			if terminating {
				// Asked while the window was still opening, when Wails cannot quit yet.
				a.Terminate()
			}
		})
		a.onEvent(ctx, CloseReadyEvent, func(...any) {
			a.quitIf(ctx, func() bool { return true })
		})
		a.onEvent(ctx, CloseHeldEvent, func(...any) {
			a.mu.Lock()
			a.closing = false
			a.stopFallbackLocked()
			terminating := a.terminating
			a.mu.Unlock()
			if terminating {
				a.quitIf(ctx, func() bool { return true })
			} else if a.show != nil {
				a.show(ctx)
			}
		})
	}
	return true
}

// Terminate quits the app because the system asks for it (SIGTERM at logout, Ctrl+C): the window
// saves what it can, and text that cannot be saved does not keep the app open (LW-280). While the
// window is still opening the quit may have no effect: it is repeated once the window is ready.
func (a *App) Terminate() {
	a.mu.Lock()
	a.terminating = true
	ctx, quit := a.uiCtx, a.quit
	a.mu.Unlock()
	// A close already held goes on; otherwise, also while the question is open, this asks the
	// window to save again.
	if ctx != nil && quit != nil {
		quit(ctx)
	}
}

// shutdownAndExit does what Wails does after its main loop, and ends the process.
func (a *App) shutdownAndExit(ctx context.Context) {
	a.OnShutdown(ctx)
	a.exit()
}

// errNotStarted is returned by the folder dialog before OnStartup.
var errNotStarted = errors.New("app: window not started")

// pickDirectory shows the folder dialog of the main window (bridge.DirectoryPicker). While the app
// quits no dialog opens, as if the author had cancelled it.
func (a *App) pickDirectory(title string) (string, error) { return a.pick(title, a.dialog) }

// pick is pickDirectory with any dialog.
func (a *App) pick(title string, dialog func(ctx context.Context, title string) (string, error)) (string, error) {
	a.mu.Lock()
	ctx := a.uiCtx
	if ctx == nil {
		a.mu.Unlock()
		return "", errNotStarted
	}
	if a.terminating || a.mayClose {
		a.mu.Unlock()
		return "", nil
	}
	a.dialogs++
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.dialogs--
		a.mu.Unlock()
	}()
	return dialog(ctx, title)
}

// OnBeforeClose is the wails.Run OnBeforeClose hook (LW-204, LW-278). A close request is held:
// the main window receives BeforeCloseEvent, saves its pending edits and answers. CloseReadyEvent
// quits the app; CloseHeldEvent keeps it open, unless the system asked to end it (Terminate). Without an answer within closeGrace (no frontend,
// a frozen window) the app quits anyway. More close requests meanwhile are held too. Without Emit
// or Quit nothing is held.
func (a *App) OnBeforeClose(ctx context.Context) (prevent bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.mayClose || a.emit == nil || a.quit == nil || (a.onEvent != nil && !a.guardReady) {
		// Answered, or no window can answer (none, or its close guard is not installed yet).
		return false
	}
	if a.closing {
		return true
	}
	a.closing = true
	a.closeSeq++
	seq := a.closeSeq
	a.emit(ctx, BeforeCloseEvent)
	a.stopFallback = a.afterFunc(closeGrace, func() {
		a.quitIf(ctx, func() bool { return a.closing && a.closeSeq == seq })
	})
	return true
}

// quitIf quits the app, unless ok (called with a.mu held) says no; OnBeforeClose lets that close
// through. Quitting through Wails would wait until an open folder dialog is closed, so then the
// process ends from here (LW-281, LW-287).
func (a *App) quitIf(ctx context.Context, ok func() bool) {
	a.mu.Lock()
	if !ok() {
		a.mu.Unlock()
		return
	}
	a.mayClose = true
	a.stopFallbackLocked()
	quit, exit := a.quit, a.dialogs > 0 && a.exit != nil
	a.mu.Unlock()
	if exit {
		a.shutdownAndExit(ctx)
		return
	}
	// Not under the lock: Quit may call OnBeforeClose before it returns.
	if quit != nil {
		quit(ctx)
	}
}

// stopFallbackLocked stops the pending fallback quit of OnBeforeClose, if any. The caller
// holds a.mu.
func (a *App) stopFallbackLocked() {
	if a.stopFallback != nil {
		a.stopFallback()
		a.stopFallback = nil
	}
}

// OnShutdown is the wails.Run OnShutdown hook: it cancels the app context and a running batch
// export, disconnects the main window, closes the companion windows, waits for their calls (at most
// companionStopWait) and for node saves in progress (at most documentWriteWait), and closes the open
// project, which waits for a save of the layout.
func (a *App) OnShutdown(_ context.Context) {
	a.mu.Lock()
	a.stopFallbackLocked()
	a.mu.Unlock()
	a.cancel()
	if err := a.Export.CancelActiveBatchExport(); err != nil {
		slog.Warn("app: cancel batch export on shutdown", "error", err)
	}
	a.hub.RemoveEmitter(MainWindowEmitterID)
	ctx, cancel := context.WithTimeout(context.Background(), companionStopWait)
	defer cancel()
	if err := a.companions.shutdown(ctx); err != nil {
		slog.Warn("app: close companion windows on shutdown", "error", err)
	}
	if !bridge.WaitForDocumentWrites(a.Document, documentWriteWait) {
		slog.Warn("app: node saves still running at shutdown", "waited", documentWriteWait)
	}
	if err := a.ws.Close(); err != nil {
		slog.Warn("app: close project on shutdown", "error", err)
	}
	a.unlockData()
}

// FormatError is the wails.Run ErrorFormatter: a *BridgeError reaches the frontend as the JSON text
// of {code, message, details} (references/06-ipc §BridgeError), not as its Error() string, so the UI
// can switch on code and read details. It must be text: Wails puts the value in `new Error(value)`,
// which turns an object into "[object Object]" (LW-329). Any other error (there should be none:
// every bridge method maps its errors) is mapped with bridge.MapError first.
func FormatError(err error) any {
	if err == nil {
		return nil
	}
	var be *bridge.BridgeError
	if !errors.As(err, &be) || be == nil {
		if !errors.As(bridge.MapError(err), &be) || be == nil {
			return err.Error()
		}
	}
	text, jsonErr := json.Marshal(be)
	if jsonErr != nil {
		slog.Error("app: details of a bridge error left out", "code", be.Code, "error", jsonErr)
		text, _ = json.Marshal(&bridge.BridgeError{Code: be.Code, Message: be.Message})
	}
	return string(text)
}

// windowEmitter forwards hub envelopes to a Wails window. The window receives the whole
// events.Envelope (topic, originWindowId, seq, payload) under the topic name, so it can drop
// its own echoes by originWindowId and order events by seq.
type windowEmitter struct {
	ctx  context.Context
	emit EmitFunc
}

func (e *windowEmitter) Emit(topic string, env events.Envelope) {
	e.emit(e.ctx, topic, env)
}
