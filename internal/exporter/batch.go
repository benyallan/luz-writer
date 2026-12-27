package exporter

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/events"
	"github.com/benyallan/luz-writer/internal/platform/ids"
	"github.com/benyallan/luz-writer/internal/preflight"
	wsvc "github.com/benyallan/luz-writer/internal/workspace"
)

// Batch errors. Each one concerns a single profile and is reported in its ProfileResult.Err.
var (
	// ErrProfileNotFound: a requested profile id is not in the open project's exportProfiles.
	ErrProfileNotFound = errors.New("exporter: export profile not found")
	// ErrUnsupportedFormat: no pipeline is registered for the profile's targetFormat (epub
	// until LW-056 registers it).
	ErrUnsupportedFormat = errors.New("exporter: no pipeline for target format")
	// ErrBatchProject: the open project's manifest could not be read.
	ErrBatchProject = errors.New("exporter: cannot read the open project")
	// ErrNothingToExport: the pipeline finished without error but produced no file, because
	// every unit of the profile's composition is empty (PF-RUN-000). It is reported so every
	// started profile ends with exactly one terminal event (export:completed or export:failed).
	ErrNothingToExport = errors.New("exporter: nothing to export: the composition has no content")
)

// ErrOutputConflict: another profile of the batch writes to the same output, so one export would
// overwrite the other. None of the profiles in conflict runs. The error text is meant for the user.
var ErrOutputConflict = errors.New("two profiles cannot share an output; change the output pattern of one of them")

// PipelineRegistry holds one Pipeline per targetFormat. It is safe for concurrent use.
type PipelineRegistry struct {
	mu sync.RWMutex
	m  map[string]Pipeline
}

// NewPipelineRegistry returns an empty registry.
func NewPipelineRegistry() *PipelineRegistry {
	return &PipelineRegistry{m: map[string]Pipeline{}}
}

// Register adds p for format. An empty format, a nil pipeline or a format that is already
// registered is an error.
func (r *PipelineRegistry) Register(format string, p Pipeline) error {
	if format == "" || p == nil {
		return fmt.Errorf("exporter: register pipeline: empty format or nil pipeline")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.m[format]; ok {
		return fmt.Errorf("exporter: register pipeline: format %q already registered", format)
	}
	r.m[format] = p
	return nil
}

// Lookup returns the pipeline registered for format.
func (r *PipelineRegistry) Lookup(format string) (Pipeline, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.m[format]
	return p, ok
}

// RegisterBuiltinPipelines registers the Core pipelines this package ships: pdf and
// tex-bundle. The epub pipeline (NewEPUBPipeline, LW-056) is registered by the app next to them.
func RegisterBuiltinPipelines(r *PipelineRegistry, pdf PDFDeps, texBundle TexBundleDeps) error {
	if err := r.Register(workspace.FormatPDF, NewPDFPipeline(pdf)); err != nil {
		return err
	}
	return r.Register(workspace.FormatTexBundle, NewTexBundlePipeline(texBundle))
}

// ManifestReader is the profile store a BatchExporter reads. *workspace.Service satisfies it.
type ManifestReader interface {
	Active() (*workspace.ProjectManifest, error)
}

// Publisher is the part of *events.Hub a BatchExporter needs.
type Publisher interface {
	Publish(topic string, origin string, payload any)
}

// BatchDeps are the dependencies of a BatchExporter.
type BatchDeps struct {
	// Manifest is the profile store: the open project's manifest. Required.
	Manifest ManifestReader
	// Root returns the open project's directory. BuildCompletedEvent.OutputPath is relative to
	// it; without it, only the file name of an output is published.
	Root func() (string, error)
	// Pipelines maps targetFormat to a Pipeline. Required.
	Pipelines *PipelineRegistry
	// Hub receives the export:* events. Nil publishes nothing.
	Hub Publisher
	// MapError turns a profile's error into the error value of export:failed. The app passes
	// bridge.MapError. Nil uses a fallback that yields an *ExportError with a generic message.
	MapError func(error) error
	// NewID returns the batch id. Nil uses ids.New.
	NewID func() string
}

// BatchExporter runs export profiles on a worker pool (references/04 §BATCH).
// It is safe for concurrent use; concurrent batches are independent.
type BatchExporter struct {
	deps BatchDeps

	// numCPU returns the CPU bound of the pool; runtime.NumCPU unless a test overrides it.
	numCPU func() int

	mu        sync.RWMutex
	listeners []func(BuildCompletedEvent)
}

// NewBatchExporter returns a BatchExporter over deps.
func NewBatchExporter(deps BatchDeps) *BatchExporter {
	return &BatchExporter{deps: deps, numCPU: runtime.NumCPU}
}

// OnBuildCompleted registers fn to receive every BuildCompletedEvent, after it is published
// on export:completed. fn is called from the worker goroutine that produced the artifact, so
// it may run concurrently with itself; a panic in fn is recovered and logged. This is the
// seam of the onBuildCompleted plugin hook (LW-071).
func (b *BatchExporter) OnBuildCompleted(fn func(BuildCompletedEvent)) {
	if fn == nil {
		return
	}
	b.mu.Lock()
	b.listeners = append(b.listeners, fn)
	b.mu.Unlock()
}

// RunBatch exports profileIDs, or every enabledInBatch profile of the open project when
// profileIDs is empty, on a pool of min(len(profiles), runtime.NumCPU()) workers.
//
// It returns the batch id (the buildId of every event of this batch) and one ProfileResult
// per profile, in input order whatever the completion order. A profile id given more than
// once runs once, at its first position (LW-187): two runs of one profile would race on the
// same output files. For the same reason, profiles that write to the same output are refused with
// ErrOutputConflict (LW-303). Profiles are independent otherwise: one failure never stops the
// others. When ctx is cancelled, profiles not yet started are not
// run: their Err wraps ctx.Err(). Every failure is also published on export:failed.
func (b *BatchExporter) RunBatch(ctx context.Context, profileIDs []string) (batchID string, results []ProfileResult) {
	batchID = b.newID()
	profiles, errs, projectID := b.selectProfiles(profileIDs)
	root := b.root()
	b.refuseSharedOutputs(root, profiles, errs)
	results = make([]ProfileResult, len(profiles))
	if len(profiles) == 0 {
		return batchID, results
	}

	workers := min(len(profiles), max(1, b.numCPU()))
	jobs := make(chan int)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				results[i] = b.runOne(ctx, batchID, projectID, root, profiles[i], errs[i])
			}
		}()
	}

	next := 0
feed:
	for ; next < len(profiles); next++ {
		select {
		case jobs <- next:
		case <-ctx.Done():
			break feed
		}
	}
	close(jobs)
	wg.Wait()

	// Queued profiles that no worker picked up before ctx was cancelled.
	for i := next; i < len(profiles); i++ {
		results[i] = b.fail(batchID, profiles[i].ID, fmt.Errorf("exporter: batch cancelled: %w", ctx.Err()))
	}
	return batchID, results
}

// root returns the open project's directory, or "" when it is not known.
func (b *BatchExporter) root() string {
	if b.deps.Root == nil {
		return ""
	}
	root, err := b.deps.Root()
	if err != nil {
		return ""
	}
	return root
}

// projectRelative returns the absolute path out relative to root, with "/" separators. An out
// that is not inside root gives its file name only: an absolute path never leaves Go (I-01).
func projectRelative(root, out string) string {
	if root != "" {
		if abs, err := filepath.Abs(root); err == nil {
			if rel, err := filepath.Rel(abs, out); err == nil && filepath.IsLocal(rel) {
				return filepath.ToSlash(rel)
			}
		}
	}
	return filepath.Base(out)
}

func (b *BatchExporter) newID() string {
	if b.deps.NewID != nil {
		return b.deps.NewID()
	}
	return ids.New()
}

// selectProfiles resolves profileIDs against the manifest. errs[i] is non-nil when
// profiles[i] cannot run (only its ID is then meaningful).
func (b *BatchExporter) selectProfiles(profileIDs []string) (profiles []workspace.ExportProfile, errs []error, projectID string) {
	var m *workspace.ProjectManifest
	var err error
	if b.deps.Manifest == nil {
		err = errors.New("no profile store")
	} else {
		m, err = b.deps.Manifest.Active()
	}
	if err == nil && m == nil {
		err = errors.New("no manifest")
	}
	if err != nil {
		err = fmt.Errorf("%w: %w", ErrBatchProject, err)
		seen := make(map[string]bool, len(profileIDs))
		for _, id := range profileIDs {
			if seen[id] {
				continue
			}
			seen[id] = true
			profiles = append(profiles, workspace.ExportProfile{ID: id})
			errs = append(errs, err)
		}
		return profiles, errs, ""
	}

	if len(profileIDs) == 0 {
		for _, p := range m.ExportProfiles {
			if p.EnabledInBatch {
				profiles = append(profiles, p)
				errs = append(errs, nil)
			}
		}
		return profiles, errs, m.ProjectID
	}

	byID := make(map[string]workspace.ExportProfile, len(m.ExportProfiles))
	for _, p := range m.ExportProfiles {
		if _, dup := byID[p.ID]; !dup {
			byID[p.ID] = p
		}
	}
	seen := make(map[string]bool, len(profileIDs))
	for _, id := range profileIDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		p, ok := byID[id]
		if !ok {
			profiles = append(profiles, workspace.ExportProfile{ID: id})
			errs = append(errs, fmt.Errorf("%w: %q", ErrProfileNotFound, id))
			continue
		}
		profiles = append(profiles, p)
		errs = append(errs, nil)
	}
	return profiles, errs, m.ProjectID
}

// refuseSharedOutputs sets errs[i] for every profile that would write to the same output as
// another one of the batch, or inside it. A profile whose outputs cannot be told is left to its
// pipeline, which reports why.
func (b *BatchExporter) refuseSharedOutputs(root string, profiles []workspace.ExportProfile, errs []error) {
	if root == "" || len(profiles) < 2 || b.deps.Manifest == nil {
		return
	}
	m, err := b.deps.Manifest.Active()
	if err != nil || m == nil {
		return
	}
	now := time.Now()
	outs := make([][]string, len(profiles))
	for i, p := range profiles {
		if errs[i] == nil {
			outs[i] = profileOutputs(*m, root, p, now)
		}
	}
	for i, c := range outputConflicts(outs) {
		errs[i] = fmt.Errorf("%q and %q would both write to %q: %w",
			profiles[i].Name, profiles[c.with].Name, projectRelative(root, outs[i][c.out]), ErrOutputConflict)
	}
}

// outputConflict says that a profile shares its output number out with the profile with.
type outputConflict struct{ with, out int }

// outputConflicts returns, for every profile of outs with an output that is also one of another
// profile, or that is inside or around one (a tex-bundle can be a directory), the first such
// profile and the first such output. Paths are compared without case, as in overlappingOutputs.
// Each path is looked up with its parent directories, so the time grows with the number of paths.
func outputConflicts(outs [][]string) map[int]outputConflict {
	type owner struct{ profile, out int }
	owners := map[string][]owner{}
	for i, paths := range outs {
		for n, p := range paths {
			p = strings.ToLower(p)
			owners[p] = append(owners[p], owner{i, n})
		}
	}
	found := map[int]outputConflict{}
	note := func(a, b owner) {
		c, ok := found[a.profile]
		if !ok || b.profile < c.with || b.profile == c.with && a.out < c.out {
			found[a.profile] = outputConflict{with: b.profile, out: a.out}
		}
	}
	for path, inner := range owners {
		for dir := path; ; dir = filepath.Dir(dir) {
			for _, a := range owners[dir] {
				for _, b := range inner {
					if a.profile != b.profile {
						note(a, b)
						note(b, a)
					}
				}
			}
			if dir == filepath.Dir(dir) {
				break
			}
		}
	}
	return found
}

// profileOutputs returns the output paths of p, one per unit of its composition, or nil when they
// cannot be resolved.
func profileOutputs(m workspace.ProjectManifest, root string, p workspace.ExportProfile, now time.Time) []string {
	units, err := wsvc.ResolveComposition(m, p.CompositionID)
	if err != nil {
		return nil
	}
	var outs []string
	for _, u := range units {
		if len(u.Nodes) == 0 {
			continue // nothing is written for it
		}
		out, err := ResolveOutputPath(root, p.OutputPattern, PatternVars{
			ProjectSlug: ProjectSlug(m.Title), ProfileSlug: p.Slug, NodeSlug: u.RootSlug, Date: now,
		})
		if err != nil {
			return nil
		}
		outs = append(outs, out)
	}
	return outs
}

// runOne runs one profile on the calling worker. It never panics: a panicking pipeline fails
// this profile only.
func (b *BatchExporter) runOne(ctx context.Context, batchID, projectID, root string, p workspace.ExportProfile, pre error) (res ProfileResult) {
	if pre != nil {
		return b.fail(batchID, p.ID, pre)
	}
	if err := ctx.Err(); err != nil {
		return b.fail(batchID, p.ID, fmt.Errorf("exporter: batch cancelled: %w", err))
	}
	var pl Pipeline
	ok := false
	if b.deps.Pipelines != nil {
		pl, ok = b.deps.Pipelines.Lookup(p.TargetFormat)
	}
	if !ok {
		return b.fail(batchID, p.ID, fmt.Errorf("%w %q (profile %q)", ErrUnsupportedFormat, p.TargetFormat, p.ID))
	}

	b.publish(events.TopicExportStarted, ExportStartedPayload{
		BuildID: batchID, ProfileID: p.ID, ProfileName: p.Name, TargetFormat: p.TargetFormat,
	})
	progress := func(stage string, _ int) {
		b.publish(events.TopicExportProgress, ExportProgressPayload{BuildID: batchID, ProfileID: p.ID, Stage: stage})
	}

	res = b.runPipeline(ctx, pl, p, progress)
	res.ProfileID = p.ID
	if res.Err == nil && len(res.Artifacts) == 0 {
		res.Err = ErrNothingToExport
	}

	diags := res.Preflight.Diagnostics
	if diags == nil {
		diags = []preflight.PreFlightDiagnostic{}
	}
	b.publish(events.TopicExportPreflight, ExportPreflightPayload{
		BuildID: batchID, ProfileID: p.ID, Blocked: res.Preflight.Blocked, Diagnostics: diags,
	})

	// Artifacts can be non-empty alongside Err (a build-dir cleanup failure after the outputs
	// were written): each produced file still gets its BuildCompletedEvent.
	for _, a := range res.Artifacts {
		b.completed(BuildCompletedEvent{
			BuildID:      batchID,
			ProjectID:    projectID,
			ProfileID:    p.ID,
			ProfileName:  p.Name,
			TargetFormat: p.TargetFormat,
			OutputPath:   projectRelative(root, a.OutputPath),
			PageCount:    a.PageCount,
			TrimWidthMm:  p.PageGeometry.TrimWidthMm,
			TrimHeightMm: p.PageGeometry.TrimHeightMm,
			BleedMm:      p.PageGeometry.BleedMm,
			DurationMs:   a.DurationMs,
		})
	}
	if res.Err != nil {
		b.publishFailed(batchID, p.ID, res.Err)
	}
	return res
}

func (b *BatchExporter) runPipeline(ctx context.Context, pl Pipeline, p workspace.ExportProfile, progress func(string, int)) (res ProfileResult) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("exporter: pipeline panicked", "profileId", p.ID, "panic", r)
			res = ProfileResult{ProfileID: p.ID, Err: fmt.Errorf("exporter: pipeline for %q panicked: %v", p.TargetFormat, r)}
		}
	}()
	return pl.Run(ctx, p, progress)
}

func (b *BatchExporter) fail(batchID, profileID string, err error) ProfileResult {
	b.publishFailed(batchID, profileID, err)
	return ProfileResult{ProfileID: profileID, Err: err}
}

func (b *BatchExporter) publishFailed(batchID, profileID string, err error) {
	mapped := b.mapError(err)
	b.publish(events.TopicExportFailed, ExportFailedPayload{BuildID: batchID, ProfileID: profileID, Error: mapped})
}

func (b *BatchExporter) mapError(err error) error {
	if b.deps.MapError != nil {
		if m := b.deps.MapError(err); m != nil {
			return m
		}
	}
	return fallbackExportError(err)
}

// fallbackExportError maps err to a BridgeError-shaped value with a generic message, so no
// path or internal detail leaks into an event.
func fallbackExportError(err error) *ExportError {
	switch {
	case errors.Is(err, ErrPreflightBlocked):
		return &ExportError{Code: "ERR_PREFLIGHT_FAILED", Message: "preflight blocked the export"}
	case errors.Is(err, ErrEngineUnavailable):
		return &ExportError{Code: "ERR_ENGINE_NOT_FOUND", Message: "the TeX engine is not available"}
	case errors.Is(err, ErrProfileNotFound):
		return &ExportError{Code: "ERR_VALIDATION_FAILED", Message: "export profile not found"}
	case errors.Is(err, ErrUnsupportedFormat):
		return &ExportError{Code: "ERR_VALIDATION_FAILED", Message: "no pipeline for the profile's target format"}
	case errors.Is(err, ErrOutputConflict):
		return &ExportError{Code: "ERR_VALIDATION_FAILED", Message: ErrOutputConflict.Error()}
	case errors.Is(err, ErrNothingToExport):
		return &ExportError{Code: "ERR_VALIDATION_FAILED", Message: "nothing to export: the composition has no content"}
	case errors.Is(err, ErrBatchProject):
		return &ExportError{Code: "ERR_PROJECT_NOT_OPEN", Message: "no project is open"}
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return &ExportError{Code: "ERR_INTERNAL", Message: "the export was cancelled"}
	default:
		return &ExportError{Code: "ERR_INTERNAL", Message: "the export failed"}
	}
}

func (b *BatchExporter) completed(ev BuildCompletedEvent) {
	b.publish(events.TopicExportCompleted, ev)
	b.mu.RLock()
	ls := b.listeners
	b.mu.RUnlock()
	for _, fn := range ls {
		callListener(fn, ev)
	}
}

func callListener(fn func(BuildCompletedEvent), ev BuildCompletedEvent) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("exporter: onBuildCompleted listener panicked", "profileId", ev.ProfileID, "panic", r)
		}
	}()
	fn(ev)
}

func (b *BatchExporter) publish(topic string, payload any) {
	if b.deps.Hub != nil {
		b.deps.Hub.Publish(topic, "", payload)
	}
}
