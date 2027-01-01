package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	"github.com/benyallan/luz-writer/internal/compiler/solver"
	domain "github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/events"
	"github.com/benyallan/luz-writer/internal/exporter"
	"github.com/benyallan/luz-writer/internal/preflight"
	"github.com/benyallan/luz-writer/internal/workspace"
)

// Compile-time checks: the app's real collaborators satisfy the bridge's interfaces.
var (
	_ ExportWorkspace    = (*workspace.Service)(nil)
	_ PreflightRunner    = (*preflight.Runner)(nil)
	_ exporter.Publisher = (*events.Hub)(nil)
)

const (
	tProject = "01JD0000000000000000000000"
	tNode    = "01JD0000000000000000000N01"
	tComp    = "01JD000000000000000000CA01"
	tProfA   = "01JD000000000000000000PF0A"
	tProfB   = "01JD000000000000000000PF0B"
	tProfOff = "01JD000000000000000000PF0C"
	tMissing = "01JD0000000000000000000ZZZ"
	tBatch1  = "01JD00000000000000000BATC1"
	tBatch2  = "01JD00000000000000000BATC2"
)

// ---- fakes -------------------------------------------------------------------------------

// fakeWorkspace is an in-memory ExportWorkspace.
type fakeWorkspace struct {
	mu      sync.Mutex
	m       *domain.ProjectManifest
	saveErr error
	saved   int
	// panicAtCall, when > 0, makes that Active call panic. RunBatchExport calls Active once on
	// the caller's goroutine; the second call is the batch's own (BatchExporter.selectProfiles),
	// outside the exporter's per-pipeline recover, so the panic reaches ExportBridge.run (LW-190).
	panicAtCall int
	calls       int
	root        string // Root's result; "" means no project is open
}

func (f *fakeWorkspace) Root() (string, error) {
	if f.root == "" {
		return "", workspace.ErrProjectNotOpen
	}
	return f.root, nil
}

func (f *fakeWorkspace) Active() (*domain.ProjectManifest, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.panicAtCall > 0 && f.calls == f.panicAtCall {
		panic("fakeWorkspace: boom")
	}
	if f.m == nil {
		return nil, workspace.ErrProjectNotOpen
	}
	c := *f.m
	c.ExportProfiles = append([]domain.ExportProfile(nil), f.m.ExportProfiles...)
	return &c, nil
}

func (f *fakeWorkspace) SaveExportProfiles(p []domain.ExportProfile) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.m == nil {
		return workspace.ErrProjectNotOpen
	}
	if f.saveErr != nil {
		return f.saveErr
	}
	f.m.ExportProfiles = append([]domain.ExportProfile{}, p...)
	f.saved++
	return nil
}

func profile(id, slug string, enabled bool) domain.ExportProfile {
	p := domain.NewDefaultPDFProfile(id, "Profile "+slug, slug, tComp)
	p.EnabledInBatch = enabled
	return p
}

func fakeManifest(profiles ...domain.ExportProfile) *domain.ProjectManifest {
	return &domain.ProjectManifest{
		SchemaVersion:   domain.SchemaVersion,
		ProjectID:       tProject,
		Title:           "Book",
		DefaultLanguage: "pt-BR",
		Tree:            []domain.NodeItem{{ID: tNode, Title: "One", Slug: "one", HasContent: true}},
		Compositions: []domain.BuildComposition{{ID: tComp, Name: "All", Mode: domain.ModeMerged,
			Selection: domain.CompositionSelection{Strategy: domain.StrategyAll}}},
		ExportProfiles: profiles,
	}
}

// exportRecorder is an events.Emitter that records every envelope.
type exportRecorder struct {
	mu   sync.Mutex
	envs []events.Envelope
	ch   chan struct{}
}

func newExportRecorder() *exportRecorder { return &exportRecorder{ch: make(chan struct{}, 1)} }

func (r *exportRecorder) Emit(_ string, env events.Envelope) {
	r.mu.Lock()
	r.envs = append(r.envs, env)
	r.mu.Unlock()
	select {
	case r.ch <- struct{}{}:
	default:
	}
}

func (r *exportRecorder) snapshot() []events.Envelope {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]events.Envelope(nil), r.envs...)
}

func (r *exportRecorder) count(topic string) int {
	n := 0
	for _, e := range r.snapshot() {
		if e.Topic == topic {
			n++
		}
	}
	return n
}

// waitFor waits until at least n envelopes of topic were emitted.
func (r *exportRecorder) waitFor(t *testing.T, topic string, n int) []events.Envelope {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		var got []events.Envelope
		for _, e := range r.snapshot() {
			if e.Topic == topic {
				got = append(got, e)
			}
		}
		if len(got) >= n {
			return got
		}
		select {
		case <-r.ch:
		case <-time.After(10 * time.Millisecond):
		case <-deadline:
			t.Fatalf("timed out waiting for %d %s events; got %v", n, topic, topics(r.snapshot()))
		}
	}
}

func topics(envs []events.Envelope) []string {
	out := make([]string, len(envs))
	for i, e := range envs {
		out[i] = e.Topic
	}
	return out
}

// fakePipeline reports progress, then waits for release (or ctx) before returning result.
type fakePipeline struct {
	release chan struct{} // nil: return at once
	started chan string   // receives the profile id when Run starts, if non-nil
	result  func(p domain.ExportProfile) exporter.ProfileResult
}

func (fp *fakePipeline) Run(ctx context.Context, p domain.ExportProfile, progress func(string, int)) exporter.ProfileResult {
	if fp.started != nil {
		fp.started <- p.ID
	}
	progress(exporter.StagePreflight, 10)
	if fp.release != nil {
		select {
		case <-fp.release:
		case <-ctx.Done():
			return exporter.ProfileResult{ProfileID: p.ID, Preflight: preflight.Report{ProfileID: p.ID},
				Err: fmt.Errorf("exporter: tex run cancelled in pass 1: %w", context.Cause(ctx))}
		}
	}
	progress(exporter.StageCopy, 100)
	if fp.result != nil {
		return fp.result(p)
	}
	return exporter.ProfileResult{
		ProfileID: p.ID,
		Preflight: preflight.Report{ProfileID: p.ID, Diagnostics: []preflight.PreFlightDiagnostic{}},
		Artifacts: []exporter.ArtifactResult{{OutputPath: "/out/" + p.Slug + ".pdf", PageCount: 3, DurationMs: 5}},
	}
}

type fakePreflight struct {
	mu    sync.Mutex
	calls []string
	diags map[string][]preflight.PreFlightDiagnostic
	err   error
	ctxs  []context.Context
}

func (f *fakePreflight) Run(ctx context.Context, p domain.ExportProfile) (preflight.Report, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, p.ID)
	f.ctxs = append(f.ctxs, ctx)
	if err := ctx.Err(); err != nil {
		return preflight.Report{}, err
	}
	if f.err != nil {
		return preflight.Report{}, f.err
	}
	return preflight.Report{ProfileID: p.ID, Diagnostics: f.diags[p.ID]}, nil
}

type harness struct {
	b   *ExportBridge
	ws  *fakeWorkspace
	rec *exportRecorder
	pf  *fakePreflight
}

func newHarness(t *testing.T, pl exporter.Pipeline, m *domain.ProjectManifest, batchIDs ...string) *harness {
	t.Helper()
	hub := events.NewHub()
	rec := newExportRecorder()
	hub.AddEmitter("test", rec)
	t.Cleanup(func() { hub.RemoveEmitter("test") })
	reg := exporter.NewPipelineRegistry()
	if err := reg.Register(domain.FormatPDF, pl); err != nil {
		t.Fatal(err)
	}
	ws := &fakeWorkspace{m: m}
	pf := &fakePreflight{}
	var idMu sync.Mutex
	next := 0
	newID := func() string {
		idMu.Lock()
		defer idMu.Unlock()
		if next >= len(batchIDs) {
			t.Errorf("unexpected batch id request")
			return "extra"
		}
		next++
		return batchIDs[next-1]
	}
	b := NewExportBridge(ExportDeps{Workspace: ws, Preflight: pf, Pipelines: reg, Hub: hub, NewID: newID})
	return &harness{b: b, ws: ws, rec: rec, pf: pf}
}

func asBridgeError(t *testing.T, err error, code ErrorCode) *BridgeError {
	t.Helper()
	var be *BridgeError
	if !errors.As(err, &be) {
		t.Fatalf("err = %#v, want *BridgeError %s", err, code)
	}
	if be.Code != code {
		t.Fatalf("code = %s (%q), want %s", be.Code, be.Message, code)
	}
	return be
}

// failedJSON marshals the payload of an export:failed envelope.
func failedJSON(t *testing.T, env events.Envelope) map[string]any {
	t.Helper()
	data, err := json.Marshal(env.Payload)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// waitIdle waits until the bridge has no active batch.
func waitIdle(t *testing.T, b *ExportBridge) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		b.mu.Lock()
		idle := b.active == nil
		b.mu.Unlock()
		if idle {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("batch still active")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// ---- RunBatchExport ----------------------------------------------------------------------

func TestRunBatchExport_ReturnsImmediatelyAndEmitsInOrder(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	h := newHarness(t, &fakePipeline{release: release}, fakeManifest(profile(tProfA, "print", true)), tBatch1)

	heard := make(chan exporter.BuildCompletedEvent, 1)
	OnBuildCompleted(h.b, func(ev exporter.BuildCompletedEvent) { heard <- ev })
	id, err := h.b.RunBatchExport([]string{tProfA})
	if err != nil {
		t.Fatalf("RunBatchExport: %v", err)
	}
	if id != tBatch1 {
		t.Fatalf("batch id = %q, want %q", id, tBatch1)
	}
	// The call returned while the pipeline is still blocked: nothing has completed yet.
	h.rec.waitFor(t, events.TopicExportProgress, 1)
	if n := h.rec.count(events.TopicExportCompleted); n != 0 {
		t.Fatalf("export:completed before the pipeline returned (%d)", n)
	}
	close(release)
	fin := h.rec.waitFor(t, events.TopicExportBatchFinished, 1)[0].Payload
	if want := (exporter.ExportBatchFinishedPayload{BuildID: tBatch1}); fin != want {
		t.Fatalf("batch-finished = %+v, want %+v", fin, want)
	}

	var got []string
	for _, e := range h.rec.snapshot() {
		if strings.HasPrefix(e.Topic, "export:") {
			got = append(got, e.Topic)
		}
		data, _ := json.Marshal(e.Payload)
		if !strings.Contains(string(data), `"buildId":"`+tBatch1+`"`) {
			t.Errorf("%s payload %s does not carry buildId %s", e.Topic, data, tBatch1)
		}
	}
	want := []string{events.TopicExportStarted, events.TopicExportProgress, events.TopicExportProgress,
		events.TopicExportPreflight, events.TopicExportCompleted, events.TopicExportBatchFinished}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
	ev := h.rec.waitFor(t, events.TopicExportCompleted, 1)[0].Payload.(exporter.BuildCompletedEvent)
	if ev.ProfileID != tProfA || ev.ProjectID != tProject || ev.PageCount != 3 {
		t.Fatalf("completed event = %+v", ev)
	}
	if got := <-heard; !reflect.DeepEqual(got, ev) { // called before the batch ends
		t.Errorf("OnBuildCompleted got %+v", got)
	}
}

func TestRunBatchExport_EmptyListRunsEnabledProfiles(t *testing.T) {
	t.Parallel()
	h := newHarness(t, &fakePipeline{}, fakeManifest(profile(tProfA, "a", true), profile(tProfOff, "off", false), profile(tProfB, "b", true)), tBatch1)
	if _, err := h.b.RunBatchExport(nil); err != nil {
		t.Fatal(err)
	}
	done := h.rec.waitFor(t, events.TopicExportCompleted, 2)
	waitIdle(t, h.b)
	seen := map[string]bool{}
	for _, e := range done {
		seen[e.Payload.(exporter.BuildCompletedEvent).ProfileID] = true
	}
	if !seen[tProfA] || !seen[tProfB] || seen[tProfOff] || h.rec.count(events.TopicExportCompleted) != 2 {
		t.Fatalf("completed profiles = %v", seen)
	}
}

func TestRunBatchExport_SecondWhileActiveIsRejected(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	started := make(chan string, 4)
	h := newHarness(t, &fakePipeline{release: release, started: started}, fakeManifest(profile(tProfA, "a", true)), tBatch1, tBatch2)

	id, err := h.b.RunBatchExport([]string{tProfA})
	if err != nil {
		t.Fatal(err)
	}
	<-started
	_, err = h.b.RunBatchExport([]string{tProfA})
	be := asBridgeError(t, err, ErrValidationFailed)
	if d, _ := be.Details.(map[string]any); d["activeBatchId"] != id {
		t.Fatalf("details = %#v, want activeBatchId %s", be.Details, id)
	}
	close(release)
	h.rec.waitFor(t, events.TopicExportCompleted, 1)
	waitIdle(t, h.b)
	if n := h.rec.count(events.TopicExportStarted); n != 1 {
		t.Fatalf("export:started count = %d, want 1 (no second batch)", n)
	}
	select {
	case id := <-started:
		t.Fatalf("a second pipeline run started for %s", id)
	default:
	}

	// Once the batch is over a new one starts, with a new id.
	id2, err := h.b.RunBatchExport([]string{tProfA})
	if err != nil || id2 != tBatch2 {
		t.Fatalf("new batch = %q, %v; want %q", id2, err, tBatch2)
	}
	h.rec.waitFor(t, events.TopicExportCompleted, 2)
	waitIdle(t, h.b)
}

func TestCancelActiveBatchExport_StopsBatchAndEmitsCancelledFailure(t *testing.T) {
	t.Parallel()
	started := make(chan string, 4)
	// release is never closed: only cancellation ends the run.
	h := newHarness(t, &fakePipeline{release: make(chan struct{}), started: started},
		fakeManifest(profile(tProfA, "a", true), profile(tProfB, "b", true)), tBatch1, tBatch2)

	id, err := h.b.RunBatchExport(nil)
	if err != nil {
		t.Fatal(err)
	}
	<-started
	if err := h.b.CancelActiveBatchExport(); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	// Cancel waited for the batch: it is over and every profile failed as cancelled.
	h.b.mu.Lock()
	active := h.b.active
	h.b.mu.Unlock()
	if active != nil {
		t.Fatal("batch still active after CancelActiveBatchExport returned")
	}
	failed := h.rec.waitFor(t, events.TopicExportFailed, 2)
	for _, e := range failed {
		got := failedJSON(t, e)
		if got["buildId"] != id {
			t.Errorf("buildId = %v, want %s", got["buildId"], id)
		}
		want := map[string]any{"code": string(ErrInternal), "message": cancelledMessage, "details": map[string]any{"cancelled": true}}
		if !reflect.DeepEqual(got["error"], want) {
			t.Errorf("error = %#v, want %#v", got["error"], want)
		}
	}
	if n := h.rec.count(events.TopicExportCompleted); n != 0 {
		t.Fatalf("export:completed = %d after cancel", n)
	}
	fin := h.rec.waitFor(t, events.TopicExportBatchFinished, 1)
	if want := (exporter.ExportBatchFinishedPayload{BuildID: id, Cancelled: true}); len(fin) != 1 || fin[0].Payload != want {
		t.Errorf("batch-finished = %+v, want one %+v", fin, want)
	}
	// A new batch can start right away.
	if _, err := h.b.RunBatchExport([]string{tProfA}); err != nil {
		t.Fatalf("RunBatchExport after cancel: %v", err)
	}
	<-started
	if err := h.b.CancelActiveBatchExport(); err != nil {
		t.Fatal(err)
	}
}

func TestCancelActiveBatchExport_NoActiveBatchIsNoop(t *testing.T) {
	t.Parallel()
	h := newHarness(t, &fakePipeline{}, fakeManifest(profile(tProfA, "a", true)))
	if err := h.b.CancelActiveBatchExport(); err != nil {
		t.Fatalf("Cancel with no batch = %v, want nil", err)
	}
	if envs := h.rec.snapshot(); len(envs) != 0 {
		t.Fatalf("events = %v, want none", topics(envs))
	}
}

func TestRunBatchExport_RefusedWithoutStartingABatch(t *testing.T) {
	t.Parallel()
	t.Run("no project", func(t *testing.T) {
		h := newHarness(t, &fakePipeline{}, nil)
		_, err := h.b.RunBatchExport([]string{tProfA})
		asBridgeError(t, err, ErrProjectNotOpen)
	})
	t.Run("nothing enabled", func(t *testing.T) {
		h := newHarness(t, &fakePipeline{}, fakeManifest(profile(tProfOff, "off", false)))
		_, err := h.b.RunBatchExport(nil)
		asBridgeError(t, err, ErrValidationFailed)
	})
}

// ---- export:failed carries the BridgeError shape ----------------------------------------

func TestExportFailedPayload_MarshalsBridgeErrorShape(t *testing.T) {
	t.Parallel()
	errBoom := errors.New("boom at /home/someone/secret/file.tex")
	cases := []struct {
		name    string
		ids     []string
		result  error
		code    ErrorCode
		message string // substring
	}{
		{"unknown profile", []string{tMissing}, nil, ErrValidationFailed, "export profile not found"},
		{"preflight blocked", []string{tProfA}, fmt.Errorf("%w: 1 error", exporter.ErrPreflightBlocked), ErrPreFlightFailed, "preflight blocked"},
		{"nothing to export", []string{tProfA}, exporter.ErrNothingToExport, ErrValidationFailed, "nothing to export"},
		{"engine missing", []string{tProfA}, fmt.Errorf("%w: lualatex", exporter.ErrEngineUnavailable), ErrEngineNotFound, "not available"},
		{"untrusted custom tex", []string{tProfA}, &exporter.TexError{Kind: exporter.ErrTexUntrusted, Err: exporter.ErrTexUntrusted}, ErrPermissionDenied, ""},
		{"tex failure", []string{tProfA}, &exporter.TexError{Pass: 2, Diagnostic: "Undefined control sequence",
			LogTail: "! Undefined control sequence.\nl.3 \\foo /home/someone/x.tex"}, ErrInternal, "the TeX run failed: Undefined control sequence"},
		{"tex error with a path", []string{tProfA}, &exporter.TexError{Diagnostic: "LaTeX Error: File `/home/someone/My Secret Book/zz.sty' not found."},
			ErrInternal, "the TeX run failed: LaTeX Error: File `<path>' not found."},
		{"font", []string{tProfA}, &exporter.TexError{Kind: exporter.ErrTexFont, Diagnostic: `the main font "Zz" was not found`},
			ErrInternal, `the TeX run failed: the main font "Zz" was not found`},
		{"unexpected", []string{tProfA}, errBoom, ErrInternal, internalMessage},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			pl := &fakePipeline{result: func(p domain.ExportProfile) exporter.ProfileResult {
				return exporter.ProfileResult{ProfileID: p.ID, Err: c.result}
			}}
			h := newHarness(t, pl, fakeManifest(profile(tProfA, "a", true)), tBatch1)
			if _, err := h.b.RunBatchExport(c.ids); err != nil {
				t.Fatal(err)
			}
			env := h.rec.waitFor(t, events.TopicExportFailed, 1)[0]
			waitIdle(t, h.b)
			got := failedJSON(t, env)
			e, ok := got["error"].(map[string]any)
			if !ok {
				t.Fatalf("error = %#v, want a JSON object", got["error"])
			}
			if e["code"] != string(c.code) {
				t.Fatalf("code = %v, want %s (payload %v)", e["code"], c.code, got)
			}
			msg, _ := e["message"].(string)
			if msg == "" || !strings.Contains(msg, c.message) {
				t.Fatalf("message = %q, want it to contain %q", msg, c.message)
			}
			if data, _ := json.Marshal(env.Payload); strings.Contains(string(data), "/home/someone") {
				t.Fatalf("payload leaks an absolute path: %s", data)
			}
			if c.name == "tex failure" {
				d := e["details"].(map[string]any)
				if d["pass"] != float64(2) || !strings.Contains(d["logTail"].(string), "Undefined control sequence.\nl.3") {
					t.Fatalf("details = %#v", d)
				}
			}
		})
	}
}

func TestMapExportError(t *testing.T) {
	t.Parallel()
	be := &BridgeError{Code: ErrPathTraversal, Message: "x"}
	if got := MapExportError(be); got != be {
		t.Fatalf("a *BridgeError is not returned unchanged: %v", got)
	}
	if MapExportError(nil) != nil {
		t.Fatal("nil is not mapped to nil")
	}
	ves := domain.ValidateManifest(domain.ProjectManifest{})
	got := asBridgeError(t, MapExportError(fmt.Errorf("save: %w", ves)), ErrValidationFailed)
	if probs, _ := got.Details.(map[string]any)["problems"].([]map[string]string); len(probs) == 0 || probs[0]["path"] == "" {
		t.Fatalf("details = %#v, want problems with paths", got.Details)
	}
	asBridgeError(t, MapExportError(context.DeadlineExceeded), ErrInternal)
	asBridgeError(t, MapExportError(fmt.Errorf("x: %w", workspace.ErrProjectNotOpen)), ErrProjectNotOpen)
}

// Not parallel: other tests of this package may call Register, which would change the count.
func TestNewExportBridge_RegistersErrorsOnce(t *testing.T) {
	NewExportBridge(ExportDeps{})
	registry.mu.RLock()
	n := len(registry.entries)
	registry.mu.RUnlock()
	NewExportBridge(ExportDeps{})
	registry.mu.RLock()
	n2 := len(registry.entries)
	registry.mu.RUnlock()
	if n2 != n {
		t.Fatalf("registry grew from %d to %d entries on a second construction", n, n2)
	}
	asBridgeError(t, MapExportError(exporter.ErrPreflightBlocked), ErrPreFlightFailed)
	asBridgeError(t, MapExportError(exporter.ErrProfileNotFound), ErrValidationFailed)
	asBridgeError(t, MapExportError(exporter.ErrUnsupportedImage), ErrValidationFailed)
	asBridgeError(t, MapExportError(exporter.ErrNothingToExport), ErrValidationFailed)
	conflict := asBridgeError(t, MapExportError(fmt.Errorf("%q and %q would both write to %q: %w", "Print", "Screen", "exports/book.pdf", exporter.ErrOutputConflict)), ErrValidationFailed)
	if want := `"Print" and "Screen" would both write to "exports/book.pdf": two profiles cannot share an output; change the output pattern of one of them`; conflict.Message != want {
		t.Errorf("message = %q, want %q", conflict.Message, want)
	}
	inUse := asBridgeError(t, MapExportError(fmt.Errorf("cannot write %q: %w", "exports/book.pdf", exporter.ErrOutputInUse)), ErrPermissionDenied)
	if want := `cannot write "exports/book.pdf": it is open in another program or write-protected; close it there and export again`; inUse.Message != want {
		t.Errorf("message = %q, want %q", inUse.Message, want)
	}
}

// ---- SaveExportProfiles ------------------------------------------------------------------

func TestSaveExportProfiles_SavesAndPublishesManifest(t *testing.T) {
	t.Parallel()
	h := newHarness(t, &fakePipeline{}, fakeManifest())
	if err := h.b.SaveExportProfiles([]domain.ExportProfile{profile(tProfA, "a", true)}); err != nil {
		t.Fatalf("SaveExportProfiles: %v", err)
	}
	env := h.rec.waitFor(t, events.TopicProjectManifestUpdated, 1)[0]
	m := env.Payload.(*domain.ProjectManifest)
	if len(m.ExportProfiles) != 1 || m.ExportProfiles[0].ID != tProfA {
		t.Fatalf("published profiles = %+v", m.ExportProfiles)
	}
}

func TestSaveExportProfiles_RejectsInvalidProfiles(t *testing.T) {
	t.Parallel()
	badPattern := profile(tProfA, "a", true)
	badPattern.OutputPattern = "exports/{nope}.pdf"
	badComp := profile(tProfB, "b", true)
	badComp.CompositionID = tMissing

	h := newHarness(t, &fakePipeline{}, fakeManifest())
	err := h.b.SaveExportProfiles([]domain.ExportProfile{badPattern, badComp})
	be := asBridgeError(t, err, ErrValidationFailed)
	for _, want := range []string{"exportProfiles[0]", "outputPattern", "exportProfiles[1]", "compositionId"} {
		if !strings.Contains(be.Message, want) {
			t.Errorf("message %q does not name %q", be.Message, want)
		}
	}
	if h.ws.saved != 0 {
		t.Fatal("invalid profiles were saved")
	}
	if n := h.rec.count(events.TopicProjectManifestUpdated); n != 0 {
		t.Fatal("manifest-updated published after a rejected save")
	}

	t.Run("workspace validation errors", func(t *testing.T) {
		h := newHarness(t, &fakePipeline{}, fakeManifest())
		h.ws.saveErr = domain.ValidateManifest(domain.ProjectManifest{})
		asBridgeError(t, h.b.SaveExportProfiles(nil), ErrValidationFailed)
	})
	t.Run("no project", func(t *testing.T) {
		h := newHarness(t, &fakePipeline{}, nil)
		asBridgeError(t, h.b.SaveExportProfiles(nil), ErrProjectNotOpen)
	})
}

// ---- Preflight ---------------------------------------------------------------------------

func TestRunPreFlight_PublishesDiagnostics(t *testing.T) {
	t.Parallel()
	h := newHarness(t, &fakePipeline{}, fakeManifest(profile(tProfA, "a", true), profile(tProfOff, "off", false)))
	diag := preflight.PreFlightDiagnostic{RuleCode: "PF-SYN-003", Severity: preflight.SeverityError, FilePath: "x.tex", Message: "m"}
	h.pf.diags = map[string][]preflight.PreFlightDiagnostic{tProfA: {diag}}

	got, err := h.b.RunPreFlight(tProfA)
	if err != nil || !reflect.DeepEqual(got, []preflight.PreFlightDiagnostic{diag}) {
		t.Fatalf("RunPreFlight = %v, %v", got, err)
	}
	env := h.rec.waitFor(t, events.TopicPreflightDiagnostics, 1)[0]
	data, _ := json.Marshal(env.Payload)
	if !strings.Contains(string(data), `"profileId":"`+tProfA+`"`) || !strings.Contains(string(data), `"ruleCode":"PF-SYN-003"`) {
		t.Fatalf("payload = %s", data)
	}

	// No diagnostics: an empty list, never nil, in the result and the event.
	got, err = h.b.RunPreFlight(tProfOff)
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("RunPreFlight(off) = %#v, %v", got, err)
	}
	env = h.rec.waitFor(t, events.TopicPreflightDiagnostics, 2)[1]
	if data, _ := json.Marshal(env.Payload); !strings.Contains(string(data), `"diagnostics":[]`) {
		t.Fatalf("payload = %s", data)
	}

	_, err = h.b.RunPreFlight(tMissing)
	asBridgeError(t, err, ErrValidationFailed)

	h.pf.err = fmt.Errorf("x: %w", preflight.ErrInvalidProfile)
	_, err = h.b.RunPreFlight(tProfA)
	asBridgeError(t, err, ErrValidationFailed)
}

func TestRunPreFlightAllEnabled(t *testing.T) {
	t.Parallel()
	h := newHarness(t, &fakePipeline{}, fakeManifest(profile(tProfA, "a", true), profile(tProfOff, "off", false), profile(tProfB, "b", true)))
	got, err := h.b.RunPreFlightAllEnabled()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[tProfA] == nil || got[tProfB] == nil {
		t.Fatalf("result = %#v", got)
	}
	if !reflect.DeepEqual(h.pf.calls, []string{tProfA, tProfB}) {
		t.Fatalf("preflight calls = %v", h.pf.calls)
	}
	h.rec.waitFor(t, events.TopicPreflightDiagnostics, 2)

	h2 := newHarness(t, &fakePipeline{}, fakeManifest(profile(tProfOff, "off", false)))
	if got, err := h2.b.RunPreFlightAllEnabled(); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("none enabled = %#v, %v", got, err)
	}
	h3 := newHarness(t, &fakePipeline{}, nil)
	_, err = h3.b.RunPreFlightAllEnabled()
	asBridgeError(t, err, ErrProjectNotOpen)
}

// ---- Integration: real workspace, preflight and tex-bundle pipeline ----------------------

func TestExportBridge_RealWorkspaceTexBundle(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "book")
	ws := workspace.NewService(nil, nil)
	m, err := ws.Create(dir, "My Book", "pt-BR")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.Close() })
	// A new chapter is empty, and an export with nothing to print fails (LW-261).
	doc := ast.NewEmptyDocument(m.Tree[0].ID)
	doc.Doc.Content[0].Content = []ast.Node{{Type: ast.NodeText, Text: "Some text."}}
	if _, err := ws.Docs().Save(doc); err != nil {
		t.Fatal(err)
	}

	cat := solver.NewCatalog()
	if err := cat.Register(append(solver.CoreOptionsA(), solver.CoreOptionsB()...)...); err != nil {
		t.Fatal(err)
	}
	sol := solver.NewSolver(cat, nil)
	reg := exporter.NewPipelineRegistry()
	if err := exporter.RegisterBuiltinPipelines(reg,
		exporter.PDFDeps{Workspace: ws, Solver: sol},
		exporter.TexBundleDeps{Workspace: ws, Solver: sol}); err != nil {
		t.Fatal(err)
	}
	hub := events.NewHub()
	rec := newExportRecorder()
	hub.AddEmitter("test", rec)
	t.Cleanup(func() { hub.RemoveEmitter("test") })
	b := NewExportBridge(ExportDeps{Workspace: ws, Preflight: preflight.NewRunner(ws, nil), Pipelines: reg, Hub: hub})

	p := domain.NewDefaultPDFProfile(tProfA, "Bundle", "bundle", m.Compositions[0].ID)
	p.TargetFormat = domain.FormatTexBundle
	p.OutputPattern = "exports/{projectSlug}-{profileSlug}.zip"
	if err := b.SaveExportProfiles([]domain.ExportProfile{p}); err != nil {
		t.Fatalf("SaveExportProfiles: %v", err)
	}
	if diags, err := b.RunPreFlight(tProfA); err != nil || len(diags) != 0 {
		t.Fatalf("RunPreFlight = %+v, %v", diags, err)
	}
	id, err := b.RunBatchExport(nil)
	if err != nil {
		t.Fatal(err)
	}
	env := rec.waitFor(t, events.TopicExportCompleted, 1)[0]
	waitIdle(t, b)
	ev := env.Payload.(exporter.BuildCompletedEvent)
	if ev.BuildID != id || ev.ProfileID != tProfA || ev.TargetFormat != domain.FormatTexBundle {
		t.Fatalf("completed = %+v", ev)
	}
	if _, err := os.Stat(filepath.Join(dir, "exports", "my-book-bundle.zip")); err != nil {
		t.Fatalf("bundle not written: %v (event output %s)", err, ev.OutputPath)
	}
	if n := rec.count(events.TopicExportFailed); n != 0 {
		t.Fatalf("export:failed = %d", n)
	}

	// LW-210: the event's path is what RevealExport takes, and Go alone makes it absolute.
	if ev.OutputPath != "exports/my-book-bundle.zip" {
		t.Errorf("output path = %q, want it project-relative", ev.OutputPath)
	}
	var revealed string
	b.deps.Reveal = func(p string) error { revealed = p; return nil }
	if err := b.RevealExport(ev.OutputPath); err != nil || revealed != filepath.Join(dir, "exports", "my-book-bundle.zip") {
		t.Errorf("RevealExport = %v, revealed %q", err, revealed)
	}

	// A failing profile: its file name is taken by a directory.
	if err := os.Remove(revealed); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(revealed, "in-the-way"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := b.RunBatchExport(nil); err != nil {
		t.Fatal(err)
	}
	rec.waitFor(t, events.TopicExportBatchFinished, 2)
	rec.waitFor(t, events.TopicExportFailed, 1)
	// I-01: no payload of either batch carries an absolute path.
	for _, e := range rec.snapshot() {
		data, err := json.Marshal(e.Payload)
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(e.Topic, "export:") && strings.Contains(string(data), filepath.Dir(dir)) {
			t.Errorf("%s carries an absolute path: %s", e.Topic, data)
		}
	}
}

func TestRevealExport(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "exports"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "exports", "a b.pdf"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "out")); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, &fakePipeline{}, fakeManifest())
	h.ws.root = root
	var got []string
	var revealErr error
	h.b.deps.Reveal = func(p string) error { got = append(got, p); return revealErr }

	for path, code := range map[string]ErrorCode{
		"../secret":                            ErrPathTraversal,
		"exports/../../secret":                 ErrPathTraversal,
		filepath.Join(root, "exports/a b.pdf"): ErrPathTraversal,
		"out/x.pdf":                            ErrPathTraversal,
		"":                                     ErrValidationFailed,
		"exports/gone.pdf":                     ErrValidationFailed,
	} {
		be := asBridgeError(t, h.b.RevealExport(path), code)
		if strings.Contains(be.Message, root) {
			t.Errorf("RevealExport(%q) message holds the project path: %s", path, be.Message)
		}
	}
	if len(got) != 0 {
		t.Fatalf("revealed %v for refused paths", got)
	}
	if err := h.b.RevealExport("exports/a b.pdf"); err != nil || !reflect.DeepEqual(got, []string{filepath.Join(root, "exports", "a b.pdf")}) {
		t.Fatalf("RevealExport = %v, revealed %v", err, got)
	}
	revealErr = fmt.Errorf("no file manager for %s", root)
	if be := asBridgeError(t, h.b.RevealExport("exports/a b.pdf"), ErrInternal); strings.Contains(be.Message, root) {
		t.Errorf("message holds the project path: %s", be.Message)
	}
	h.ws.root = ""
	asBridgeError(t, h.b.RevealExport("exports/a b.pdf"), ErrProjectNotOpen)
}

// Preflight runs under ExportDeps.Context, so it stops once the app context is cancelled (LW-198).
func TestExportBridge_PreflightUsesAppContext(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	m := &domain.ProjectManifest{ExportProfiles: []domain.ExportProfile{profile("p1", "one", true), profile("p2", "two", true)}}
	pf := &fakePreflight{}
	b := NewExportBridge(ExportDeps{Workspace: &fakeWorkspace{m: m}, Preflight: pf, Context: ctx})

	if _, err := b.RunPreFlight("p1"); err == nil {
		t.Fatal("RunPreFlight with a cancelled app context succeeded")
	} else if be := wantCode(t, err, ErrInternal); be != nil && be.Message != preflightCancelledMessage {
		t.Errorf("message = %q, want %q (LW-216)", be.Message, preflightCancelledMessage)
	}
	if _, err := b.RunPreFlightAllEnabled(); err == nil {
		t.Fatal("RunPreFlightAllEnabled with a cancelled app context succeeded")
	}
	pf.mu.Lock()
	defer pf.mu.Unlock()
	if len(pf.ctxs) != 2 {
		t.Fatalf("preflight ran %d times, want 2 (the batch stops at the first failure)", len(pf.ctxs))
	}
	for i, c := range pf.ctxs {
		if !errors.Is(c.Err(), context.Canceled) {
			t.Fatalf("call %d ran under a live context, want the cancelled app context", i)
		}
	}

	// A nil Context still runs preflight, under context.Background().
	pf2 := &fakePreflight{}
	b2 := NewExportBridge(ExportDeps{Workspace: &fakeWorkspace{m: m}, Preflight: pf2})
	if _, err := b2.RunPreFlight("p1"); err != nil {
		t.Fatalf("RunPreFlight with no app context: %v", err)
	}
}

// LW-216: the batch runs under ExportDeps.Context, so cancelling the app context stops it
// even without CancelActiveBatchExport.
func TestRunBatchExport_StopsWhenTheAppContextIsCancelled(t *testing.T) {
	t.Parallel()
	started := make(chan string, 2)
	h := newHarness(t, &fakePipeline{release: make(chan struct{}), started: started},
		fakeManifest(profile(tProfA, "a", true)), tBatch1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.b.deps.Context = ctx
	if _, err := h.b.RunBatchExport(nil); err != nil {
		t.Fatal(err)
	}
	<-started
	cancel()
	failed := h.rec.waitFor(t, events.TopicExportFailed, 1)
	if got := failedJSON(t, failed[0])["error"].(map[string]any)["message"]; got != cancelledMessage {
		t.Fatalf("export:failed message = %v, want %q", got, cancelledMessage)
	}
}

// LW-190: a panic inside a batch (outside the per-pipeline recover) is recovered by
// ExportBridge.run, which clears the active batch, so the app does not crash and the next
// batch is not refused as "already running".
func TestRunBatchExport_PanicClearsTheActiveBatch(t *testing.T) {
	t.Parallel()
	h := newHarness(t, &fakePipeline{}, fakeManifest(profile(tProfA, "a", true)), tBatch1, tBatch2)
	h.ws.mu.Lock()
	h.ws.panicAtCall = 2
	h.ws.mu.Unlock()

	if _, err := h.b.RunBatchExport([]string{tProfA}); err != nil {
		t.Fatal(err)
	}
	waitIdle(t, h.b)
	h.ws.mu.Lock()
	reached := h.ws.calls >= 2
	h.ws.mu.Unlock()
	if !reached {
		t.Fatal("the batch never reached its own Active call: the panic was not exercised")
	}
	if n := h.rec.count(events.TopicExportStarted); n != 0 {
		t.Fatalf("export:started count = %d after a panic before any profile, want 0", n)
	}
	// The batch still ends with its one event, so the UI never waits forever.
	if got := h.rec.waitFor(t, events.TopicExportBatchFinished, 1)[0].Payload; got != (exporter.ExportBatchFinishedPayload{BuildID: tBatch1}) {
		t.Errorf("batch-finished after a panic = %+v", got)
	}

	id, err := h.b.RunBatchExport([]string{tProfA})
	if err != nil || id != tBatch2 {
		t.Fatalf("batch after a panic = %q, %v; want %q", id, err, tBatch2)
	}
	h.rec.waitFor(t, events.TopicExportCompleted, 1)
	waitIdle(t, h.b)
}
