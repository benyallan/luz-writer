package bridge

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	domain "github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/events"
	"github.com/benyallan/luz-writer/internal/exporter"
	"github.com/benyallan/luz-writer/internal/platform/filemanager"
	"github.com/benyallan/luz-writer/internal/platform/fsutil"
	"github.com/benyallan/luz-writer/internal/platform/ids"
	"github.com/benyallan/luz-writer/internal/preflight"
	"github.com/benyallan/luz-writer/internal/workspace"
)

// ExportWorkspace is the part of the open project the ExportBridge reads and writes.
// *workspace.Service satisfies it.
type ExportWorkspace interface {
	// Active returns a copy of the open project's manifest.
	Active() (*domain.ProjectManifest, error)
	// SaveExportProfiles validates and atomically saves the project's export profiles.
	SaveExportProfiles([]domain.ExportProfile) error
	// Root returns the directory of the open project.
	Root() (string, error)
}

// PreflightRunner runs the preflight rules of one profile. *preflight.Runner satisfies it.
// The app should build it like the pipelines do (preflight.NewRunner with
// preflight.WithTexAssembler), so the diagnostics shown before an export match the export.
type PreflightRunner interface {
	Run(ctx context.Context, p domain.ExportProfile) (preflight.Report, error)
}

// ExportDeps are the collaborators of an ExportBridge.
type ExportDeps struct {
	// Workspace is the open project. Required.
	Workspace ExportWorkspace
	// Preflight runs RunPreFlight and RunPreFlightAllEnabled. Required for those methods.
	Preflight PreflightRunner
	// Pipelines maps targetFormat to a pipeline (exporter.RegisterBuiltinPipelines). The app
	// leaves exporter.PDFDeps.TrustConfirmed nil until LW-164: at sandbox level none, custom
	// TeX then fails closed (ADR-0002 ruling 1). Required for RunBatchExport.
	Pipelines *exporter.PipelineRegistry
	// Hub receives preflight:diagnostics, export:* and project:manifest-updated. Nil
	// publishes nothing.
	Hub exporter.Publisher
	// NewID returns batch ids. Nil uses ids.New.
	NewID func() string
	// Context is the app context: RunPreFlight and RunPreFlightAllEnabled run under it, so a
	// preflight in progress stops when the app shuts down. Nil means context.Background().
	Context context.Context
	// CancelWait bounds how long CancelActiveBatchExport waits for the cancelled batch to
	// finish. Zero means DefaultCancelWait.
	CancelWait time.Duration
	// Reveal shows an absolute path in the file manager. Nil uses filemanager.Reveal.
	Reveal func(path string) error
}

// DefaultCancelWait is the default ExportDeps.CancelWait.
const DefaultCancelWait = 10 * time.Second

// cancelledMessage is the message of the export:failed error of a cancelled profile.
const cancelledMessage = "the export was cancelled"

// preflightCancelledMessage is the message of a preflight cancelled by app shutdown.
const preflightCancelledMessage = "the preflight was cancelled"

// ExportBridge is the Wails-bound export service (references/06 §ExportBridge): export
// profiles, preflight, and one background batch export at a time.
//
// ClonePluginExportPreset is not implemented yet: it needs the plugin preset registry and
// is added by LW-069.
type ExportBridge struct {
	deps  ExportDeps
	batch *exporter.BatchExporter

	mu        sync.Mutex
	active    *activeBatch
	pendingID string
	// holds counts the project switches in progress (HoldBatchExports).
	holds int
}

// activeBatch is the batch running in the background.
type activeBatch struct {
	id     string
	cancel context.CancelFunc
	done   chan struct{}
}

var registerExportErrorsOnce sync.Once

// registerExportErrors maps the sentinel errors an export can return to bridge codes. It
// runs once per process, whatever the number of ExportBridges built.
func registerExportErrors() {
	registerSharedErrors()
	registerExportErrorsOnce.Do(func() {
		for _, r := range []struct {
			err  error
			code ErrorCode
		}{
			{exporter.ErrPreflightBlocked, ErrPreFlightFailed},
			{exporter.ErrEngineUnavailable, ErrEngineNotFound},
			{exporter.ErrTexUntrusted, ErrPermissionDenied},
			{exporter.ErrBatchProject, ErrProjectNotOpen},
			{exporter.ErrProfileNotFound, ErrValidationFailed},
			{exporter.ErrUnsupportedFormat, ErrValidationFailed},
			{exporter.ErrUnsupportedImage, ErrValidationFailed},
			{exporter.ErrNothingToExport, ErrValidationFailed},
			{exporter.ErrInvalidProfile, ErrValidationFailed},
			{exporter.ErrUnknownToken, ErrValidationFailed},
			{exporter.ErrMissingNodeSlugToken, ErrValidationFailed},
			{exporter.ErrInvalidOutputPattern, ErrValidationFailed},
			{preflight.ErrInvalidProfile, ErrValidationFailed},
			{workspace.ErrCompositionNotFound, ErrValidationFailed},
			{workspace.ErrInvalidComposition, ErrValidationFailed},
			{domain.ErrInvalidPageGeometry, ErrValidationFailed},
		} {
			Register(r.err, r.code)
		}
	})
}

// NewExportBridge returns an ExportBridge over deps. It builds the BatchExporter with
// MapExportError, so every export:failed payload carries a *BridgeError.
func NewExportBridge(deps ExportDeps) *ExportBridge {
	registerExportErrors()
	b := &ExportBridge{deps: deps}
	bd := exporter.BatchDeps{
		Pipelines: deps.Pipelines,
		Hub:       deps.Hub,
		MapError:  MapExportError,
		NewID:     b.takePendingID,
	}
	if deps.Workspace != nil {
		bd.Manifest = deps.Workspace
		bd.Root = deps.Workspace.Root
	}
	b.batch = exporter.NewBatchExporter(bd)
	return b
}

// takePendingID hands the id RunBatchExport reserved to BatchExporter.RunBatch, which asks
// for it once, at its start. Only one batch runs at a time, so the id cannot be mixed up.
func (b *ExportBridge) takePendingID() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.pendingID
}

func (b *ExportBridge) newID() string {
	if b.deps.NewID != nil {
		return b.deps.NewID()
	}
	return ids.New()
}

// MapExportError is MapError for export errors. On top of the registered sentinels it
// maps a cancelled run to ERR_INTERNAL "the export was cancelled" (details.cancelled=true),
// workspace.ValidationErrors to ERR_VALIDATION_FAILED with details.problems, and a TeX run
// failure to ERR_INTERNAL with its user-facing diagnostic and log tail, paths redacted.
func MapExportError(err error) error {
	if err == nil {
		return nil
	}
	var be *BridgeError
	if errors.As(err, &be) && be != nil {
		return be
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return &BridgeError{Code: ErrInternal, Message: cancelledMessage, Details: map[string]any{"cancelled": true}}
	}
	var ves domain.ValidationErrors
	if errors.As(err, &ves) {
		problems := make([]map[string]string, len(ves))
		for i, ve := range ves {
			problems[i] = map[string]string{"path": ve.Path, "message": redactPaths(ve.Message)}
		}
		return &BridgeError{Code: ErrValidationFailed, Message: sanitizeMessage(err.Error()),
			Details: map[string]any{"problems": problems}}
	}
	mapped := MapError(err)
	var te *exporter.TexError
	if errors.As(mapped, &be) && be.Code == ErrInternal && errors.As(err, &te) {
		msg := "the TeX run failed"
		if te.Diagnostic != "" {
			msg += ": " + sanitizeMessage(te.Diagnostic)
		}
		details := map[string]any{"pass": te.Pass}
		if te.LogTail != "" {
			details["logTail"] = redactPaths(te.LogTail)
		}
		return &BridgeError{Code: ErrInternal, Message: msg, Details: details}
	}
	return mapped
}

// redactPaths replaces the project root, the home directory and other absolute paths in a
// multi-line text, keeping its lines (sanitizeMessage would drop some of them).
func redactPaths(s string) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	root := currentProjectRoot()
	home, _ := os.UserHomeDir()
	for i, l := range lines {
		l = redactRoot(l, root, projectPlaceholder)
		l = redactRoot(l, home, homePlaceholder)
		lines[i] = absPathPattern.ReplaceAllString(l, "${1}"+pathPlaceholder)
	}
	return strings.Join(lines, "\n")
}

func (b *ExportBridge) publish(topic string, payload any) {
	if b.deps.Hub != nil {
		b.deps.Hub.Publish(topic, "", payload)
	}
}

func (b *ExportBridge) manifest() (*domain.ProjectManifest, error) {
	if b.deps.Workspace == nil {
		return nil, MapExportError(workspace.ErrProjectNotOpen)
	}
	m, err := b.deps.Workspace.Active()
	if err != nil {
		return nil, MapExportError(err)
	}
	if m == nil {
		return nil, MapExportError(workspace.ErrProjectNotOpen)
	}
	return m, nil
}

// SaveExportProfiles replaces the export profiles of the open project. Each profile is
// checked with exporter.ValidateProfile (outputPattern tokens included) and the manifest
// with workspace.ValidateManifest before the atomic write; any problem is
// ERR_VALIDATION_FAILED and nothing is saved. On success project:manifest-updated is
// published with the saved manifest.
func (b *ExportBridge) SaveExportProfiles(profiles []domain.ExportProfile) error {
	m, err := b.manifest()
	if err != nil {
		return err
	}
	var errs []error
	for i, p := range profiles {
		if err := exporter.ValidateProfile(p, m.Compositions); err != nil {
			errs = append(errs, fmt.Errorf("exportProfiles[%d]: %w", i, err))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return MapExportError(err)
	}
	if err := b.deps.Workspace.SaveExportProfiles(profiles); err != nil {
		return MapExportError(err)
	}
	if saved, err := b.deps.Workspace.Active(); err == nil && saved != nil {
		b.publish(events.TopicProjectManifestUpdated, saved)
	}
	return nil
}

// PreflightDiagnosticsPayload is the payload of preflight:diagnostics.
type PreflightDiagnosticsPayload struct {
	ProfileID   string                          `json:"profileId"`
	Diagnostics []preflight.PreFlightDiagnostic `json:"diagnostics"`
}

// RunPreFlight runs the preflight rules of profile profileID, publishes the result on
// preflight:diagnostics and returns the diagnostics (never nil). An unknown profile is
// ERR_VALIDATION_FAILED.
func (b *ExportBridge) RunPreFlight(profileID string) ([]preflight.PreFlightDiagnostic, error) {
	m, err := b.manifest()
	if err != nil {
		return nil, err
	}
	for _, p := range m.ExportProfiles {
		if p.ID == profileID {
			return b.preflight(b.appContext(), p)
		}
	}
	return nil, MapExportError(fmt.Errorf("%w: %q", exporter.ErrProfileNotFound, profileID))
}

// RunPreFlightAllEnabled runs RunPreFlight on every enabledInBatch profile and returns the
// diagnostics by profile id (an empty map when none is enabled). It stops at the first
// profile whose preflight cannot run.
func (b *ExportBridge) RunPreFlightAllEnabled() (map[string][]preflight.PreFlightDiagnostic, error) {
	m, err := b.manifest()
	if err != nil {
		return nil, err
	}
	out := map[string][]preflight.PreFlightDiagnostic{}
	for _, p := range m.ExportProfiles {
		if !p.EnabledInBatch {
			continue
		}
		diags, err := b.preflight(b.appContext(), p)
		if err != nil {
			return nil, err
		}
		out[p.ID] = diags
	}
	return out, nil
}

// appContext returns ExportDeps.Context, or context.Background() when it is nil.
func (b *ExportBridge) appContext() context.Context {
	if b.deps.Context != nil {
		return b.deps.Context
	}
	return context.Background()
}

func (b *ExportBridge) preflight(ctx context.Context, p domain.ExportProfile) ([]preflight.PreFlightDiagnostic, error) {
	if b.deps.Preflight == nil {
		return nil, MapExportError(errors.New("bridge: export: no preflight runner"))
	}
	rep, err := b.deps.Preflight.Run(ctx, p)
	if err != nil {
		err = MapExportError(err)
		var be *BridgeError
		if errors.As(err, &be) && be.Message == cancelledMessage {
			return nil, &BridgeError{Code: be.Code, Message: preflightCancelledMessage, Details: be.Details}
		}
		return nil, err
	}
	diags := rep.Diagnostics
	if diags == nil {
		diags = []preflight.PreFlightDiagnostic{}
	}
	b.publish(events.TopicPreflightDiagnostics, PreflightDiagnosticsPayload{ProfileID: p.ID, Diagnostics: diags})
	return diags, nil
}

// RunBatchExport starts exporting profileIDs, or every enabledInBatch profile when the list
// is empty, and returns the batch id at once; the batch runs in the background and reports
// through export:started, export:progress, export:preflight, export:completed and
// export:failed, each carrying the batch id as buildId. export:batch-finished ends it: exactly
// one per started batch, after all the others, when a new batch may start (D-45).
//
// Errors, and no batch started: no project open (ERR_PROJECT_NOT_OPEN); a batch already
// running (ERR_VALIDATION_FAILED, details.activeBatchId); a project being opened, created or
// closed (ERR_VALIDATION_FAILED, HoldBatchExports); no profile given and none enabled
// in batch (ERR_VALIDATION_FAILED). An unknown profile id does not fail the call: that
// profile gets export:failed, the others run.
func (b *ExportBridge) RunBatchExport(profileIDs []string) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.holds > 0 {
		return "", &BridgeError{Code: ErrValidationFailed, Message: "a project is being opened or closed; try again when it is done"}
	}
	if b.active != nil {
		return "", &BridgeError{Code: ErrValidationFailed, Message: "an export batch is already running",
			Details: map[string]any{"activeBatchId": b.active.id}}
	}
	m, err := b.manifest()
	if err != nil {
		return "", err
	}
	if len(profileIDs) == 0 && !anyEnabled(m.ExportProfiles) {
		return "", &BridgeError{Code: ErrValidationFailed, Message: "no export profile is enabled in batch"}
	}
	if b.deps.Pipelines == nil {
		return "", MapExportError(errors.New("bridge: export: no pipeline registry"))
	}

	id := b.newID()
	// From the app context: shutdown cancels the batch even without CancelActiveBatchExport.
	ctx, cancel := context.WithCancel(b.appContext())
	a := &activeBatch{id: id, cancel: cancel, done: make(chan struct{})}
	b.active = a
	b.pendingID = id
	ids := append([]string(nil), profileIDs...)
	go b.run(ctx, a, ids)
	return id, nil
}

func (b *ExportBridge) run(ctx context.Context, a *activeBatch, profileIDs []string) {
	// Last, so CancelActiveBatchExport returns after export:batch-finished was published.
	defer close(a.done)
	defer func() {
		if r := recover(); r != nil {
			slog.Error("bridge: export batch panicked", "batchId", a.id, "panic", r)
		}
		b.mu.Lock()
		if b.active == a {
			b.active = nil
		}
		b.mu.Unlock()
		cancelled := ctx.Err() != nil
		a.cancel()
		b.publish(events.TopicExportBatchFinished, exporter.ExportBatchFinishedPayload{BuildID: a.id, Cancelled: cancelled})
	}()
	b.batch.RunBatch(ctx, profileIDs)
}

// RevealExport shows an exported file in the file manager of the operating system (D-45).
// outputPath is BuildCompletedEvent.OutputPath: project-relative, so no absolute path crosses
// the bridge (I-01). The file is never opened or run.
//
// Errors: no project open is ERR_PROJECT_NOT_OPEN; a path that leaves the project is
// ERR_PATH_TRAVERSAL; an empty path, or a file that no longer exists, is ERR_VALIDATION_FAILED;
// a file manager that does not start is ERR_INTERNAL.
func (b *ExportBridge) RevealExport(outputPath string) error {
	if b.deps.Workspace == nil {
		return MapExportError(workspace.ErrProjectNotOpen)
	}
	root, err := b.deps.Workspace.Root()
	if err != nil {
		return MapExportError(err)
	}
	if outputPath == "" {
		return &BridgeError{Code: ErrValidationFailed, Message: "no exported file was given"}
	}
	path, err := fsutil.SafeJoin(root, outputPath)
	if err != nil {
		return MapExportError(err)
	}
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return &BridgeError{Code: ErrValidationFailed, Message: "the exported file no longer exists"}
		}
		return MapExportError(err)
	}
	reveal := b.deps.Reveal
	if reveal == nil {
		reveal = filemanager.Reveal
	}
	if err := reveal(path); err != nil {
		slog.Error("bridge: reveal export", "error", err)
		return &BridgeError{Code: ErrInternal, Message: "the file manager could not be opened"}
	}
	return nil
}

func anyEnabled(ps []domain.ExportProfile) bool {
	for _, p := range ps {
		if p.EnabledInBatch {
			return true
		}
	}
	return false
}

// HoldBatchExports makes b refuse new batches, then cancels the running one as
// CancelActiveBatchExport does, so that no batch starts between that and the end of a project
// switch (LW-226). Batches may start again once release was called for every hold; calling one
// release more than once is harmless. It is a function, not a method, so Wails does not bind it.
func HoldBatchExports(b *ExportBridge) (release func()) {
	b.mu.Lock()
	b.holds++
	b.mu.Unlock()
	if err := b.CancelActiveBatchExport(); err != nil {
		slog.Warn("bridge: cancel batch export on project switch", "error", err)
	}
	return sync.OnceFunc(func() {
		b.mu.Lock()
		b.holds--
		b.mu.Unlock()
	})
}

// CancelActiveBatchExport cancels the running batch: running profiles are stopped through
// their context and queued ones are not started; each gets export:failed with
// ERR_INTERNAL "the export was cancelled". It waits up to ExportDeps.CancelWait for the
// batch to finish, so a new batch can start right after. With no batch running it is a
// no-op and returns nil.
func (b *ExportBridge) CancelActiveBatchExport() error {
	b.mu.Lock()
	a := b.active
	b.mu.Unlock()
	if a == nil {
		return nil
	}
	a.cancel()
	wait := b.deps.CancelWait
	if wait <= 0 {
		wait = DefaultCancelWait
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-a.done:
	case <-t.C:
		slog.Warn("bridge: cancelled export batch is still finishing", "batchId", a.id)
	}
	return nil
}
