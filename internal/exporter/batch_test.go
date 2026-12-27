package exporter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/events"
	"github.com/benyallan/luz-writer/internal/preflight"
)

// --- fakes -----------------------------------------------------------------------------------

type fakeManifest struct {
	m   *workspace.ProjectManifest
	err error
}

func (f fakeManifest) Active() (*workspace.ProjectManifest, error) { return f.m, f.err }

type published struct {
	topic   string
	payload any
}

type recordingHub struct {
	mu  sync.Mutex
	evs []published
}

func (h *recordingHub) Publish(topic, _ string, payload any) {
	h.mu.Lock()
	h.evs = append(h.evs, published{topic, payload})
	h.mu.Unlock()
}

func (h *recordingHub) all() []published {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.evs)
}

// topicsFor returns the topics published for profileID, in publication order.
func (h *recordingHub) topicsFor(profileID string) []string {
	var out []string
	for _, e := range h.all() {
		if payloadProfile(e.payload) == profileID {
			out = append(out, e.topic)
		}
	}
	return out
}

func payloadProfile(p any) string {
	switch v := p.(type) {
	case ExportStartedPayload:
		return v.ProfileID
	case ExportPreflightPayload:
		return v.ProfileID
	case ExportProgressPayload:
		return v.ProfileID
	case ExportFailedPayload:
		return v.ProfileID
	case BuildCompletedEvent:
		return v.ProfileID
	}
	return ""
}

// funcPipeline is a Pipeline built from a function.
type funcPipeline func(ctx context.Context, p workspace.ExportProfile, progress func(string, int)) ProfileResult

func (f funcPipeline) Run(ctx context.Context, p workspace.ExportProfile, progress func(string, int)) ProfileResult {
	return f(ctx, p, progress)
}

func profile(id, format string, enabled bool) workspace.ExportProfile {
	return workspace.ExportProfile{
		ID: id, Name: "Profile " + id, Slug: "p-" + id, EnabledInBatch: enabled, TargetFormat: format,
		PageGeometry: workspace.PageGeometry{TrimWidthMm: 140, TrimHeightMm: 210, BleedMm: 3},
	}
}

func manifestWith(ps ...workspace.ExportProfile) fakeManifest {
	return fakeManifest{m: &workspace.ProjectManifest{ProjectID: "01PROJECT0000000000000000A", ExportProfiles: ps}}
}

func okResult(p workspace.ExportProfile, n int) ProfileResult {
	res := ProfileResult{ProfileID: p.ID}
	for i := range n {
		res.Artifacts = append(res.Artifacts, ArtifactResult{
			OutputPath: absPath(fmt.Sprintf("/proj/exports/%s-%d.pdf", p.Slug, i)), PageCount: 10 + i, DurationMs: 5,
		})
	}
	return res
}

func newTestBatch(t *testing.T, m ManifestReader, hub Publisher, cpus int, pls map[string]Pipeline) *BatchExporter {
	t.Helper()
	reg := NewPipelineRegistry()
	for f, p := range pls {
		if err := reg.Register(f, p); err != nil {
			t.Fatal(err)
		}
	}
	b := NewBatchExporter(BatchDeps{Manifest: m, Root: func() (string, error) { return absPath("/proj"), nil }, Pipelines: reg, Hub: hub, NewID: func() string { return "01BATCH00000000000000000AA" }})
	b.numCPU = func() int { return cpus }
	return b
}

func resultIDs(rs []ProfileResult) []string {
	out := make([]string, len(rs))
	for i, r := range rs {
		out[i] = r.ProfileID
	}
	return out
}

// --- pool ------------------------------------------------------------------------------------

// Four profiles run at the same time on four CPUs, finish in reverse order, one fails, and
// the results still come back in input order with the others successful.
func TestRunBatch_ConcurrentOrderedAndIsolated(t *testing.T) {
	ps := []workspace.ExportProfile{profile("A", "pdf", true), profile("B", "pdf", true), profile("C", "pdf", true), profile("D", "pdf", true)}
	var started sync.WaitGroup
	started.Add(len(ps))
	allStarted := make(chan struct{})
	go func() { started.Wait(); close(allStarted) }()

	delay := map[string]time.Duration{"A": 40 * time.Millisecond, "B": 30 * time.Millisecond, "C": 20 * time.Millisecond, "D": 0}
	var mu sync.Mutex
	var finished []string
	pl := funcPipeline(func(ctx context.Context, p workspace.ExportProfile, _ func(string, int)) ProfileResult {
		started.Done()
		select {
		case <-allStarted: // proves all four run concurrently
		case <-time.After(5 * time.Second):
			return ProfileResult{Err: errors.New("profiles did not run concurrently")}
		}
		time.Sleep(delay[p.ID])
		mu.Lock()
		finished = append(finished, p.ID)
		mu.Unlock()
		if p.ID == "B" {
			return ProfileResult{Err: errors.New("boom")}
		}
		return okResult(p, 1)
	})

	b := newTestBatch(t, manifestWith(ps...), &recordingHub{}, 4, map[string]Pipeline{"pdf": pl})
	id, rs := b.RunBatch(context.Background(), []string{"A", "B", "C", "D"})
	if id != "01BATCH00000000000000000AA" {
		t.Fatalf("batch id = %q", id)
	}
	if got := resultIDs(rs); !slices.Equal(got, []string{"A", "B", "C", "D"}) {
		t.Fatalf("result order = %v", got)
	}
	if slices.Equal(finished, []string{"A", "B", "C", "D"}) {
		t.Fatalf("completion order equals input order; the test proves nothing: %v", finished)
	}
	for _, r := range rs {
		if r.ProfileID == "B" {
			if r.Err == nil || r.Err.Error() != "boom" {
				t.Fatalf("B err = %v", r.Err)
			}
			continue
		}
		if r.Err != nil || len(r.Artifacts) != 1 {
			t.Fatalf("%s: err=%v artifacts=%d", r.ProfileID, r.Err, len(r.Artifacts))
		}
	}
}

func TestRunBatch_PoolBoundedByNumCPU(t *testing.T) {
	for _, tc := range []struct {
		name           string
		profiles, cpus int
		want           int32
	}{
		{"cpus below profiles", 4, 2, 2},
		{"profiles below cpus", 2, 8, 2},
		{"one cpu", 3, 1, 1},
		{"zero cpus treated as one", 2, 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var ps []workspace.ExportProfile
			for i := range tc.profiles {
				ps = append(ps, profile(fmt.Sprint(i), "pdf", true))
			}
			var cur, peak atomic.Int32
			pl := funcPipeline(func(_ context.Context, p workspace.ExportProfile, _ func(string, int)) ProfileResult {
				n := cur.Add(1)
				for {
					old := peak.Load()
					if n <= old || peak.CompareAndSwap(old, n) {
						break
					}
				}
				time.Sleep(20 * time.Millisecond)
				cur.Add(-1)
				return okResult(p, 1)
			})
			b := newTestBatch(t, manifestWith(ps...), nil, tc.cpus, map[string]Pipeline{"pdf": pl})
			_, rs := b.RunBatch(context.Background(), nil)
			if len(rs) != tc.profiles {
				t.Fatalf("results = %d", len(rs))
			}
			if got := peak.Load(); got != tc.want {
				t.Fatalf("peak concurrency = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestRunBatch_EmptyListRunsEnabledInBatchOnly(t *testing.T) {
	ps := []workspace.ExportProfile{profile("A", "pdf", true), profile("B", "pdf", false), profile("C", "tex-bundle", true)}
	var ran sync.Map
	pl := funcPipeline(func(_ context.Context, p workspace.ExportProfile, _ func(string, int)) ProfileResult {
		ran.Store(p.ID, true)
		return okResult(p, 1)
	})
	b := newTestBatch(t, manifestWith(ps...), nil, 4, map[string]Pipeline{"pdf": pl, "tex-bundle": pl})
	_, rs := b.RunBatch(context.Background(), nil)
	if got := resultIDs(rs); !slices.Equal(got, []string{"A", "C"}) {
		t.Fatalf("results = %v", got)
	}
	if _, ok := ran.Load("B"); ok {
		t.Fatal("disabled profile B ran")
	}

	// An explicit list runs a disabled profile too.
	_, rs = b.RunBatch(context.Background(), []string{"B"})
	if len(rs) != 1 || rs[0].Err != nil {
		t.Fatalf("explicit B: %+v", rs)
	}
}

func TestRunBatch_NoProfiles(t *testing.T) {
	b := newTestBatch(t, manifestWith(profile("A", "pdf", false)), nil, 4, nil)
	id, rs := b.RunBatch(context.Background(), nil)
	if id == "" || len(rs) != 0 {
		t.Fatalf("id=%q results=%v", id, rs)
	}
}

// --- per-profile failures ------------------------------------------------------------------

func TestRunBatch_UnregisteredFormatFailsOnlyThatProfile(t *testing.T) {
	hub := &recordingHub{}
	ps := []workspace.ExportProfile{profile("E", workspace.FormatEPUB, true), profile("P", "pdf", true)}
	pl := funcPipeline(func(_ context.Context, p workspace.ExportProfile, _ func(string, int)) ProfileResult {
		return okResult(p, 1)
	})
	b := newTestBatch(t, manifestWith(ps...), hub, 4, map[string]Pipeline{"pdf": pl})
	_, rs := b.RunBatch(context.Background(), nil)
	if !errors.Is(rs[0].Err, ErrUnsupportedFormat) {
		t.Fatalf("epub err = %v", rs[0].Err)
	}
	if rs[1].Err != nil {
		t.Fatalf("pdf err = %v", rs[1].Err)
	}
	if got := hub.topicsFor("E"); !slices.Equal(got, []string{events.TopicExportFailed}) {
		t.Fatalf("epub topics = %v", got)
	}
	fp := findFailed(t, hub, "E")
	if ee, ok := fp.Error.(*ExportError); !ok || ee.Code != "ERR_VALIDATION_FAILED" {
		t.Fatalf("failed payload error = %#v", fp.Error)
	}
}

func TestRunBatch_UnknownProfileAndManifestError(t *testing.T) {
	hub := &recordingHub{}
	pl := funcPipeline(func(_ context.Context, p workspace.ExportProfile, _ func(string, int)) ProfileResult {
		return okResult(p, 1)
	})
	b := newTestBatch(t, manifestWith(profile("A", "pdf", true)), hub, 4, map[string]Pipeline{"pdf": pl})
	_, rs := b.RunBatch(context.Background(), []string{"missing", "A"})
	if !errors.Is(rs[0].Err, ErrProfileNotFound) || rs[0].ProfileID != "missing" || rs[1].Err != nil {
		t.Fatalf("results = %+v", rs)
	}

	notOpen := errors.New("no project open")
	b = newTestBatch(t, fakeManifest{err: notOpen}, hub, 4, map[string]Pipeline{"pdf": pl})
	_, rs = b.RunBatch(context.Background(), []string{"A"})
	if len(rs) != 1 || !errors.Is(rs[0].Err, ErrBatchProject) || !errors.Is(rs[0].Err, notOpen) {
		t.Fatalf("results = %+v", rs)
	}
	_, rs = b.RunBatch(context.Background(), nil)
	if len(rs) != 0 {
		t.Fatalf("empty list without project: %+v", rs)
	}
}

func TestRunBatch_PanickingPipelineFailsOnlyItsProfile(t *testing.T) {
	ps := []workspace.ExportProfile{profile("X", "pdf", true), profile("Y", "tex-bundle", true)}
	bad := funcPipeline(func(context.Context, workspace.ExportProfile, func(string, int)) ProfileResult { panic("kaboom") })
	good := funcPipeline(func(_ context.Context, p workspace.ExportProfile, _ func(string, int)) ProfileResult {
		return okResult(p, 1)
	})
	b := newTestBatch(t, manifestWith(ps...), &recordingHub{}, 2, map[string]Pipeline{"pdf": bad, "tex-bundle": good})
	_, rs := b.RunBatch(context.Background(), nil)
	if rs[0].Err == nil || rs[0].ProfileID != "X" || rs[1].Err != nil {
		t.Fatalf("results = %+v", rs)
	}
}

// --- events --------------------------------------------------------------------------------

func findFailed(t *testing.T, hub *recordingHub, profileID string) ExportFailedPayload {
	t.Helper()
	for _, e := range hub.all() {
		if fp, ok := e.payload.(ExportFailedPayload); ok && fp.ProfileID == profileID {
			return fp
		}
	}
	t.Fatalf("no export:failed for %s", profileID)
	return ExportFailedPayload{}
}

func TestRunBatch_PublishesTopicsAndOneCompletedPerArtifact(t *testing.T) {
	hub := &recordingHub{}
	ps := []workspace.ExportProfile{profile("OK", "pdf", true), profile("BAD", "pdf", true), profile("BLK", "pdf", true)}
	pl := funcPipeline(func(_ context.Context, p workspace.ExportProfile, progress func(string, int)) ProfileResult {
		progress(StagePreflight, 0)
		switch p.ID {
		case "BAD":
			return ProfileResult{Err: fmt.Errorf("build failed in /secret/build/dir: %w", ErrEngineUnavailable)}
		case "BLK":
			return ProfileResult{
				Preflight: preflight.Report{ProfileID: p.ID, Blocked: true, Diagnostics: []preflight.PreFlightDiagnostic{{RuleCode: "PF-SYN-001", Message: "x"}}},
				Err:       fmt.Errorf("profile %s: %w", p.ID, ErrPreflightBlocked),
			}
		}
		progress(StageTex, 50)
		progress(StageCopy, 100)
		return okResult(p, 2) // split_per_node: two artifacts
	})
	b := newTestBatch(t, manifestWith(ps...), hub, 3, map[string]Pipeline{"pdf": pl})
	var hooked []BuildCompletedEvent
	var hmu sync.Mutex
	b.OnBuildCompleted(func(ev BuildCompletedEvent) { hmu.Lock(); hooked = append(hooked, ev); hmu.Unlock() })
	b.OnBuildCompleted(func(BuildCompletedEvent) { panic("plugin hook bug") }) // must not break the batch
	b.OnBuildCompleted(nil)

	_, rs := b.RunBatch(context.Background(), nil)
	if rs[0].Err != nil || rs[1].Err == nil || rs[2].Err == nil {
		t.Fatalf("results = %+v", rs)
	}

	want := map[string][]string{
		"OK": {events.TopicExportStarted, events.TopicExportProgress, events.TopicExportProgress, events.TopicExportProgress,
			events.TopicExportPreflight, events.TopicExportCompleted, events.TopicExportCompleted},
		"BAD": {events.TopicExportStarted, events.TopicExportProgress, events.TopicExportPreflight, events.TopicExportFailed},
		"BLK": {events.TopicExportStarted, events.TopicExportProgress, events.TopicExportPreflight, events.TopicExportFailed},
	}
	for id, w := range want {
		if got := hub.topicsFor(id); !slices.Equal(got, w) {
			t.Errorf("%s topics = %v\nwant %v", id, got, w)
		}
	}

	if len(hooked) != 2 {
		t.Fatalf("OnBuildCompleted calls = %d, want 2", len(hooked))
	}
	for i, ev := range hooked {
		if ev.BuildID != "01BATCH00000000000000000AA" || ev.ProjectID != "01PROJECT0000000000000000A" ||
			ev.ProfileID != "OK" || ev.ProfileName != "Profile OK" || ev.TargetFormat != "pdf" ||
			ev.PageCount != 10+i || ev.TrimWidthMm != 140 || ev.TrimHeightMm != 210 || ev.BleedMm != 3 || ev.DurationMs != 5 {
			t.Errorf("event %d = %+v", i, ev)
		}
	}

	for _, e := range hub.all() {
		switch v := e.payload.(type) {
		case ExportProgressPayload:
			if v.BuildID == "" || v.Stage == "" {
				t.Errorf("progress payload = %+v", v)
			}
		case ExportPreflightPayload:
			if v.Diagnostics == nil {
				t.Errorf("preflight diagnostics must be [] not null: %+v", v)
			}
			if v.ProfileID == "BLK" && (!v.Blocked || len(v.Diagnostics) != 1) {
				t.Errorf("BLK preflight payload = %+v", v)
			}
		}
	}

	bad := findFailed(t, hub, "BAD")
	raw, _ := json.Marshal(bad)
	if string(raw) != `{"buildId":"01BATCH00000000000000000AA","profileId":"BAD","error":{"code":"ERR_ENGINE_NOT_FOUND","message":"the TeX engine is not available"}}` {
		t.Errorf("BAD failed JSON = %s", raw)
	}
	if ee := findFailed(t, hub, "BLK").Error.(*ExportError); ee.Code != "ERR_PREFLIGHT_FAILED" {
		t.Errorf("BLK code = %s", ee.Code)
	}
}

func TestRunBatch_MapErrorIsUsed(t *testing.T) {
	hub := &recordingHub{}
	sentinel := errors.New("mapped")
	pl := funcPipeline(func(context.Context, workspace.ExportProfile, func(string, int)) ProfileResult {
		return ProfileResult{Err: errors.New("raw")}
	})
	b := newTestBatch(t, manifestWith(profile("A", "pdf", true)), hub, 1, map[string]Pipeline{"pdf": pl})
	b.deps.MapError = func(error) error { return sentinel }
	b.RunBatch(context.Background(), nil)
	if fp := findFailed(t, hub, "A"); fp.Error != sentinel {
		t.Fatalf("error = %v", fp.Error)
	}
}

func TestRunBatch_WithRealHub(t *testing.T) {
	hub := events.NewHub()
	var got []string
	var mu sync.Mutex
	for _, topic := range []string{events.TopicExportStarted, events.TopicExportPreflight, events.TopicExportProgress, events.TopicExportCompleted, events.TopicExportFailed} {
		hub.Subscribe(topic, func(env events.Envelope) { mu.Lock(); got = append(got, env.Topic); mu.Unlock() })
	}
	pl := funcPipeline(func(_ context.Context, p workspace.ExportProfile, progress func(string, int)) ProfileResult {
		progress(StageBody, 10)
		if p.ID == "F" {
			return ProfileResult{Err: errors.New("x")}
		}
		return okResult(p, 1)
	})
	b := newTestBatch(t, manifestWith(profile("A", "pdf", true), profile("F", "pdf", true)), hub, 1, map[string]Pipeline{"pdf": pl})
	b.RunBatch(context.Background(), nil)
	want := []string{
		events.TopicExportStarted, events.TopicExportProgress, events.TopicExportPreflight, events.TopicExportCompleted,
		events.TopicExportStarted, events.TopicExportProgress, events.TopicExportPreflight, events.TopicExportFailed,
	}
	if !slices.Equal(got, want) {
		t.Fatalf("topics = %v\nwant %v", got, want)
	}
}

// buildCompletedGolden is the wire form of BuildCompletedEvent (references/04 §BuildCompletedEvent).
const buildCompletedGolden = `{"buildId":"01BATCH00000000000000000AA","projectId":"01PROJECT0000000000000000A","profileId":"01PROFILE0000000000000000A","profileName":"Print A5","targetFormat":"pdf","outputPath":"exports/book.pdf","pageCount":128,"trimWidthMm":148,"trimHeightMm":210,"bleedMm":3.5,"durationMs":4210}`

func TestBuildCompletedEvent_JSONGolden(t *testing.T) {
	ev := BuildCompletedEvent{
		BuildID: "01BATCH00000000000000000AA", ProjectID: "01PROJECT0000000000000000A", ProfileID: "01PROFILE0000000000000000A",
		ProfileName: "Print A5", TargetFormat: "pdf", OutputPath: "exports/book.pdf", PageCount: 128,
		TrimWidthMm: 148, TrimHeightMm: 210, BleedMm: 3.5, DurationMs: 4210,
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != buildCompletedGolden {
		t.Fatalf("JSON =\n%s\nwant\n%s", raw, buildCompletedGolden)
	}

	ev.PluginData = workspace.PluginDataMap{"com.example.x": {"k": "v"}}
	raw, _ = json.Marshal(ev)
	want := buildCompletedGolden[:len(buildCompletedGolden)-1] + `,"pluginData":{"com.example.x":{"k":"v"}}}`
	if string(raw) != want {
		t.Fatalf("JSON with pluginData =\n%s\nwant\n%s", raw, want)
	}
	var back BuildCompletedEvent
	if err := json.Unmarshal(raw, &back); err != nil || back.BleedMm != 3.5 || back.PluginData["com.example.x"]["k"] != "v" {
		t.Fatalf("round trip = %+v, %v", back, err)
	}
}

// --- cancellation --------------------------------------------------------------------------

func TestRunBatch_CancelStopsQueuedProfiles(t *testing.T) {
	hub := &recordingHub{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var ran []string
	var mu sync.Mutex
	pl := funcPipeline(func(ctx context.Context, p workspace.ExportProfile, _ func(string, int)) ProfileResult {
		mu.Lock()
		ran = append(ran, p.ID)
		mu.Unlock()
		cancel() // the user cancels while the first profile is running
		<-ctx.Done()
		return ProfileResult{Err: ctx.Err()}
	})
	ps := []workspace.ExportProfile{profile("1", "pdf", true), profile("2", "pdf", true), profile("3", "pdf", true)}
	b := newTestBatch(t, manifestWith(ps...), hub, 1, map[string]Pipeline{"pdf": pl})
	_, rs := b.RunBatch(ctx, nil)

	if !slices.Equal(ran, []string{"1"}) {
		t.Fatalf("ran = %v, want only the running profile", ran)
	}
	if got := resultIDs(rs); !slices.Equal(got, []string{"1", "2", "3"}) {
		t.Fatalf("result order = %v", got)
	}
	for _, r := range rs {
		if !errors.Is(r.Err, context.Canceled) {
			t.Errorf("%s err = %v", r.ProfileID, r.Err)
		}
	}
	for _, id := range []string{"2", "3"} {
		if got := hub.topicsFor(id); !slices.Equal(got, []string{events.TopicExportFailed}) {
			t.Errorf("%s topics = %v", id, got)
		}
		if ee := findFailed(t, hub, id).Error.(*ExportError); ee.Message != "the export was cancelled" {
			t.Errorf("%s message = %q", id, ee.Message)
		}
	}
}

func TestRunBatch_AlreadyCancelledRunsNothing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var calls atomic.Int32
	pl := funcPipeline(func(_ context.Context, p workspace.ExportProfile, _ func(string, int)) ProfileResult {
		calls.Add(1)
		return okResult(p, 1)
	})
	b := newTestBatch(t, manifestWith(profile("1", "pdf", true), profile("2", "pdf", true)), nil, 2, map[string]Pipeline{"pdf": pl})
	_, rs := b.RunBatch(ctx, nil)
	if calls.Load() != 0 || len(rs) != 2 || !errors.Is(rs[0].Err, context.Canceled) || !errors.Is(rs[1].Err, context.Canceled) {
		t.Fatalf("calls=%d results=%+v", calls.Load(), rs)
	}
}

// --- registry ------------------------------------------------------------------------------

func TestPipelineRegistry(t *testing.T) {
	r := NewPipelineRegistry()
	pl := funcPipeline(func(context.Context, workspace.ExportProfile, func(string, int)) ProfileResult {
		return ProfileResult{}
	})
	if err := r.Register("", pl); err == nil {
		t.Error("empty format accepted")
	}
	if err := r.Register("pdf", nil); err == nil {
		t.Error("nil pipeline accepted")
	}
	if err := r.Register("pdf", pl); err != nil {
		t.Fatal(err)
	}
	if err := r.Register("pdf", pl); err == nil {
		t.Error("duplicate format accepted")
	}
	if _, ok := r.Lookup("epub"); ok {
		t.Error("epub found")
	}

	r = NewPipelineRegistry()
	if err := RegisterBuiltinPipelines(r, PDFDeps{}, TexBundleDeps{}); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{workspace.FormatPDF, workspace.FormatTexBundle} {
		if _, ok := r.Lookup(f); !ok {
			t.Errorf("%s not registered", f)
		}
	}
	if _, ok := r.Lookup(workspace.FormatEPUB); ok {
		t.Error("epub must be registered by LW-056, not here")
	}
	var _ Publisher = events.NewHub()
}

func TestRunBatch_NilRegistryAndManifest(t *testing.T) {
	b := NewBatchExporter(BatchDeps{Manifest: manifestWith(profile("A", "pdf", true))})
	_, rs := b.RunBatch(context.Background(), nil)
	if len(rs) != 1 || !errors.Is(rs[0].Err, ErrUnsupportedFormat) {
		t.Fatalf("results = %+v", rs)
	}
	b = NewBatchExporter(BatchDeps{})
	id, rs := b.RunBatch(context.Background(), []string{"A"})
	if !errors.Is(rs[0].Err, ErrBatchProject) || len(id) != 26 {
		t.Fatalf("id=%q results=%+v", id, rs)
	}
}

// LW-207: a pipeline that succeeds without producing a file (every unit empty, PF-RUN-000)
// must still end its profile with exactly one terminal event: export:failed, mapped to a
// validation error, and no export:completed. Other profiles are not affected.
func TestRunBatch_NoArtifactEndsWithFailed(t *testing.T) {
	hub := &recordingHub{}
	ps := []workspace.ExportProfile{profile("EMPTY", "pdf", true), profile("FULL", "pdf", true)}
	pl := funcPipeline(func(_ context.Context, p workspace.ExportProfile, progress func(string, int)) ProfileResult {
		if p.ID == "EMPTY" {
			progress(StageCopy, 100)
			return ProfileResult{ProfileID: p.ID}
		}
		return okResult(p, 1)
	})
	b := newTestBatch(t, manifestWith(ps...), hub, 2, map[string]Pipeline{"pdf": pl})
	_, rs := b.RunBatch(context.Background(), nil)

	if !errors.Is(rs[0].Err, ErrNothingToExport) || len(rs[0].Artifacts) != 0 {
		t.Fatalf("empty profile result = %+v", rs[0])
	}
	if rs[1].Err != nil || len(rs[1].Artifacts) != 1 {
		t.Fatalf("full profile result = %+v", rs[1])
	}

	terminal := func(id string) (completed, failed int) {
		for _, topic := range hub.topicsFor(id) {
			switch topic {
			case events.TopicExportCompleted:
				completed++
			case events.TopicExportFailed:
				failed++
			}
		}
		return completed, failed
	}
	if c, f := terminal("EMPTY"); c != 0 || f != 1 {
		t.Fatalf("EMPTY: %d completed, %d failed events; want 0 and 1 (topics %v)", c, f, hub.topicsFor("EMPTY"))
	}
	if c, f := terminal("FULL"); c != 1 || f != 0 {
		t.Fatalf("FULL: %d completed, %d failed events; want 1 and 0 (topics %v)", c, f, hub.topicsFor("FULL"))
	}
	topics := hub.topicsFor("EMPTY")
	if topics[len(topics)-1] != events.TopicExportFailed {
		t.Fatalf("EMPTY: export:failed is not the last event: %v", topics)
	}
	fp := findFailed(t, hub, "EMPTY")
	if ee, ok := fp.Error.(*ExportError); !ok || ee.Code != "ERR_VALIDATION_FAILED" || !strings.Contains(ee.Message, "nothing to export") {
		t.Fatalf("failed payload error = %#v", fp.Error)
	}
}

// LW-187: a profile id given more than once runs once, at its first position, so two runs never
// race on the same output files; unknown ids and a missing project are deduped the same way.
func TestRunBatch_RepeatedIDRunsOnce(t *testing.T) {
	hub := &recordingHub{}
	var mu sync.Mutex
	runs := map[string]int{}
	pl := funcPipeline(func(_ context.Context, p workspace.ExportProfile, _ func(string, int)) ProfileResult {
		mu.Lock()
		runs[p.ID]++
		mu.Unlock()
		return okResult(p, 1)
	})
	b := newTestBatch(t, manifestWith(profile("A", "pdf", true), profile("B", "pdf", true)), hub, 4, map[string]Pipeline{"pdf": pl})
	_, rs := b.RunBatch(context.Background(), []string{"B", "A", "B", "missing", "A", "missing"})
	if got := resultIDs(rs); !slices.Equal(got, []string{"B", "A", "missing"}) {
		t.Fatalf("results = %v, want [B A missing]", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if runs["A"] != 1 || runs["B"] != 1 {
		t.Fatalf("runs = %v, want each profile once", runs)
	}
	for _, id := range []string{"A", "B"} {
		got := hub.topicsFor(id)
		if n := len(slices.DeleteFunc(slices.Clone(got), func(t string) bool { return t != events.TopicExportStarted })); n != 1 {
			t.Fatalf("%s started more than once: %v", id, got)
		}
	}
	if got := hub.topicsFor("missing"); !slices.Equal(got, []string{events.TopicExportFailed}) {
		t.Fatalf("missing topics = %v, want one export:failed", got)
	}

	b = newTestBatch(t, fakeManifest{err: errors.New("no project open")}, hub, 4, map[string]Pipeline{"pdf": pl})
	_, rs = b.RunBatch(context.Background(), []string{"A", "A"})
	if len(rs) != 1 {
		t.Fatalf("without a project: %d results, want 1", len(rs))
	}
}

// LW-210 (I-01): an output path leaves the exporter project-relative, never absolute.
func TestProjectRelative(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ root, out, want string }{
		{"/proj", "/proj/exports/a b.pdf", "exports/a b.pdf"},
		{"/proj/", "/proj/book.pdf", "book.pdf"},
		{"/proj", "/elsewhere/exports/book.pdf", "book.pdf"},
		{"/proj", "/project/book.pdf", "book.pdf"},
		{"", "/proj/exports/book.pdf", "book.pdf"},
	} {
		root := c.root
		if root != "" {
			root = absPath(root)
		}
		if got := projectRelative(root, absPath(c.out)); got != c.want {
			t.Errorf("projectRelative(%q, %q) = %q, want %q", c.root, c.out, got, c.want)
		}
	}
}

// LW-210: the event and the plugins hook carry the same relative path.
func TestRunBatch_OutputPathIsProjectRelative(t *testing.T) {
	t.Parallel()
	hub := events.NewHub()
	var published, hooked []string
	var mu sync.Mutex
	hub.Subscribe(events.TopicExportCompleted, func(e events.Envelope) {
		mu.Lock()
		defer mu.Unlock()
		published = append(published, e.Payload.(BuildCompletedEvent).OutputPath)
	})
	b := newTestBatch(t, manifestWith(profile("A", "pdf", true)), hub, 1, map[string]Pipeline{"pdf": funcPipeline(
		func(_ context.Context, p workspace.ExportProfile, _ func(string, int)) ProfileResult {
			return okResult(p, 2)
		})})
	b.OnBuildCompleted(func(e BuildCompletedEvent) { hooked = append(hooked, e.OutputPath) })
	b.RunBatch(context.Background(), nil)
	want := []string{"exports/p-A-0.pdf", "exports/p-A-1.pdf"}
	if !slices.Equal(published, want) || !slices.Equal(hooked, want) {
		t.Errorf("published %v, hooked %v, want %v", published, hooked, want)
	}
}

// Profiles of one batch that would write to the same output are refused, and only they (LW-303).
func TestRunBatch_RefusesProfilesWithTheSameOutput(t *testing.T) {
	s, _ := plProject(t, nil)
	m, err := s.Active()
	if err != nil {
		t.Fatal(err)
	}
	type prof struct{ id, format, comp, pattern string }
	cases := []struct {
		name    string
		profs   []prof
		refused map[string]string // profile id -> the output its error names
	}{
		{"same file", []prof{
			{"A", "pdf", plCompMerged, "exports/book.pdf"}, {"B", "pdf", plCompMerged, "exports/book.pdf"}, {"C", "pdf", plCompMerged, "exports/other.pdf"},
		}, map[string]string{"A": "exports/book.pdf", "B": "exports/book.pdf"}},
		{"three of them", []prof{
			{"A", "pdf", plCompMerged, "exports/book.pdf"}, {"B", "pdf", plCompMerged, "exports/book.pdf"}, {"C", "pdf", plCompMerged, "exports/book.pdf"},
		}, map[string]string{"A": "exports/book.pdf", "B": "exports/book.pdf", "C": "exports/book.pdf"}},
		{"other case", []prof{
			{"A", "pdf", plCompMerged, "exports/Book.pdf"}, {"B", "pdf", plCompMerged, "exports/book.pdf"},
		}, map[string]string{"A": "exports/Book.pdf", "B": "exports/book.pdf"}},
		{"file inside a bundle directory", []prof{
			{"A", "tex-bundle", plCompMerged, "exports/tex"}, {"B", "pdf", plCompMerged, "exports/tex/book.pdf"},
		}, map[string]string{"A": "exports/tex", "B": "exports/tex/book.pdf"}},
		{"one unit of a split composition", []prof{
			{"A", "pdf", plCompSplit, "exports/{nodeSlug}.pdf"}, {"B", "pdf", plCompMerged, "exports/two.pdf"},
		}, map[string]string{"A": "exports/two.pdf", "B": "exports/two.pdf"}},
		{"tokens tell them apart", []prof{
			{"A", "pdf", plCompMerged, "exports/{profileSlug}.pdf"}, {"B", "pdf", plCompMerged, "exports/{profileSlug}.pdf"},
		}, nil},
		{"same name, other extension", []prof{
			{"A", "pdf", plCompMerged, "exports/book.pdf"}, {"B", "epub", plCompMerged, "exports/book.epub"},
		}, nil},
		{"outputs that cannot be told", []prof{
			{"A", "pdf", plCompMerged, "exports/{nope}.pdf"}, {"B", "pdf", "unknown", "exports/{nope}.pdf"},
		}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			mm := *m
			mm.ExportProfiles = nil
			var ids []string
			for _, p := range c.profs {
				ep := profile(p.id, p.format, true)
				ep.CompositionID, ep.OutputPattern = p.comp, p.pattern
				mm.ExportProfiles = append(mm.ExportProfiles, ep)
				ids = append(ids, p.id)
			}
			var ran sync.Map
			pl := funcPipeline(func(_ context.Context, p workspace.ExportProfile, _ func(string, int)) ProfileResult {
				ran.Store(p.ID, true)
				return okResult(p, 1)
			})
			hub := &recordingHub{}
			b := newTestBatch(t, fakeManifest{m: &mm}, hub, 4, map[string]Pipeline{"pdf": pl, "epub": pl, "tex-bundle": pl})
			_, rs := b.RunBatch(context.Background(), ids)
			for _, r := range rs {
				_, started := ran.Load(r.ProfileID)
				out, refused := c.refused[r.ProfileID]
				if started == refused || errors.Is(r.Err, ErrOutputConflict) != refused {
					t.Errorf("profile %s: started %t, err %v, want refused %t", r.ProfileID, started, r.Err, refused)
				}
				if !refused {
					continue
				}
				if msg := r.Err.Error(); !strings.Contains(msg, fmt.Sprintf("%q", out)) || strings.Count(msg, `"Profile `) != 2 {
					t.Errorf("profile %s: message %s", r.ProfileID, msg)
				}
				if got := hub.topicsFor(r.ProfileID); !slices.Equal(got, []string{events.TopicExportFailed}) {
					t.Errorf("profile %s: events %v", r.ProfileID, got)
				}
			}
		})
	}
}
