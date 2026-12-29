package events_test

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/benyallan/luz-writer/internal/events"
)

const waitTimeout = 5 * time.Second

// recorder is an Emitter that keeps every envelope it receives.
type recorder struct {
	mu   sync.Mutex
	envs []events.Envelope
	got  chan struct{}
}

func newRecorder() *recorder { return &recorder{got: make(chan struct{}, 1<<16)} }

func (r *recorder) Emit(topic string, env events.Envelope) {
	if topic != env.Topic {
		panic("Emit topic argument differs from envelope topic")
	}
	r.mu.Lock()
	r.envs = append(r.envs, env)
	r.mu.Unlock()
	r.got <- struct{}{}
}

func (r *recorder) snapshot() []events.Envelope {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]events.Envelope(nil), r.envs...)
}

func (r *recorder) waitFor(t *testing.T, n int) []events.Envelope {
	t.Helper()
	deadline := time.After(waitTimeout)
	for {
		if s := r.snapshot(); len(s) >= n {
			return s
		}
		select {
		case <-r.got:
		case <-deadline:
			t.Fatalf("emitter got %d envelopes, want %d", len(r.snapshot()), n)
		}
	}
}

// blocker is an Emitter whose Emit blocks until release is closed.
type blocker struct {
	entered chan struct{}
	release chan struct{}
	calls   atomic.Int64
}

func newBlocker() *blocker {
	return &blocker{entered: make(chan struct{}, 1<<16), release: make(chan struct{})}
}

func (b *blocker) Emit(string, events.Envelope) {
	b.calls.Add(1)
	b.entered <- struct{}{}
	<-b.release
}

func assertIncreasing(t *testing.T, envs []events.Envelope) {
	t.Helper()
	for i := 1; i < len(envs); i++ {
		if envs[i].Seq <= envs[i-1].Seq {
			t.Fatalf("Seq not increasing at %d: %d then %d", i, envs[i-1].Seq, envs[i].Seq)
		}
	}
}

func TestEnvelope_JSONTags(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		env  events.Envelope
		want string
	}{
		{"with origin", events.Envelope{Topic: "document:updated", OriginWindowID: "W1", Seq: 7, Payload: map[string]int{"revision": 3}},
			`{"topic":"document:updated","originWindowId":"W1","seq":7,"payload":{"revision":3}}`},
		{"core origin omitted", events.Envelope{Topic: "export:started", Seq: 1},
			`{"topic":"export:started","seq":1,"payload":null}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			b, err := json.Marshal(tc.env)
			if err != nil {
				t.Fatal(err)
			}
			if string(b) != tc.want {
				t.Fatalf("got %s, want %s", b, tc.want)
			}
		})
	}
}

func TestTopics_MatchSpec(t *testing.T) {
	t.Parallel()
	got := map[string]string{
		events.TopicProjectManifestUpdated: "project:manifest-updated",
		events.TopicDocumentUpdated:        "document:updated",
		events.TopicPreflightDiagnostics:   "preflight:diagnostics",
		events.TopicExportStarted:          "export:started",
		events.TopicExportPreflight:        "export:preflight",
		events.TopicExportProgress:         "export:progress",
		events.TopicExportCompleted:        "export:completed",
		events.TopicExportFailed:           "export:failed",
		events.TopicExportBatchFinished:    "export:batch-finished",
		events.TopicPluginProposalAdded:    "plugin:proposal-added",
		events.TopicCompanionClosed:        "companion:closed",
	}
	if len(got) != 11 {
		t.Fatalf("topic constants are not distinct: %d unique of 11", len(got))
	}
	for k, v := range got {
		if k != v {
			t.Errorf("topic %q, want %q", k, v)
		}
	}
}

func TestHub_Publish_SubscribersInOrderWithOriginAndSeq(t *testing.T) {
	t.Parallel()
	h := events.NewHub()
	var calls []string
	var envs []events.Envelope
	h.Subscribe(events.TopicDocumentUpdated, func(e events.Envelope) { calls = append(calls, "a"); envs = append(envs, e) })
	h.Subscribe(events.TopicDocumentUpdated, func(events.Envelope) { calls = append(calls, "b") })
	h.Subscribe(events.TopicExportFailed, func(events.Envelope) { calls = append(calls, "other-topic") })

	h.Publish(events.TopicDocumentUpdated, "W1", "p1")
	h.Publish(events.TopicDocumentUpdated, "", "p2")

	if want := []string{"a", "b", "a", "b"}; !slices.Equal(calls, want) {
		t.Fatalf("calls %v, want %v", calls, want)
	}
	if envs[0].OriginWindowID != "W1" || envs[0].Payload != "p1" || envs[0].Topic != events.TopicDocumentUpdated {
		t.Fatalf("bad first envelope %+v", envs[0])
	}
	if envs[1].OriginWindowID != "" || envs[1].Payload != "p2" {
		t.Fatalf("bad second envelope %+v", envs[1])
	}
	assertIncreasing(t, envs)
}

func TestHub_Publish_SeqSharedAcrossTopics(t *testing.T) {
	t.Parallel()
	h := events.NewHub()
	r := newRecorder()
	h.AddEmitter("main", r)
	h.Publish(events.TopicExportStarted, "", nil)
	h.Publish(events.TopicExportProgress, "", nil)
	h.Publish(events.TopicExportCompleted, "", nil)
	envs := r.waitFor(t, 3)
	for i, want := range []string{events.TopicExportStarted, events.TopicExportProgress, events.TopicExportCompleted} {
		if envs[i].Topic != want || envs[i].Seq != uint64(i+1) {
			t.Fatalf("envelope %d = %+v, want topic %s seq %d", i, envs[i], want, i+1)
		}
	}
}

func TestHub_Publish_NoSubscribersNoEmitters(t *testing.T) {
	t.Parallel()
	events.NewHub().Publish(events.TopicDocumentUpdated, "W1", nil) // must not panic
}

func TestHub_Publish_ReachesEveryEmitterInSeqOrder(t *testing.T) {
	t.Parallel()
	h := events.NewHub()
	main, ws := newRecorder(), newRecorder()
	h.AddEmitter("wails", main)
	h.AddEmitter("ws", ws)
	const n = 500
	for i := 0; i < n; i++ {
		h.Publish(events.TopicExportProgress, "W2", i)
	}
	for _, r := range []*recorder{main, ws} {
		envs := r.waitFor(t, n)
		if len(envs) != n {
			t.Fatalf("got %d envelopes, want %d", len(envs), n)
		}
		assertIncreasing(t, envs)
		for i, e := range envs {
			if e.Payload != i || e.OriginWindowID != "W2" {
				t.Fatalf("envelope %d = %+v", i, e)
			}
		}
	}
}

func TestHub_Unsubscribe_StopsDeliveryAndIsIdempotent(t *testing.T) {
	t.Parallel()
	h := events.NewHub()
	var a, b int
	unA := h.Subscribe(events.TopicDocumentUpdated, func(events.Envelope) { a++ })
	h.Subscribe(events.TopicDocumentUpdated, func(events.Envelope) { b++ })

	h.Publish(events.TopicDocumentUpdated, "", nil)
	unA()
	unA()
	h.Publish(events.TopicDocumentUpdated, "", nil)

	if a != 1 || b != 2 {
		t.Fatalf("a=%d b=%d, want 1 and 2", a, b)
	}
}

func TestHub_Unsubscribe_LaterSubscriberDuringDispatchIsSkipped(t *testing.T) {
	t.Parallel()
	h := events.NewHub()
	var unB func()
	var bCalls int
	h.Subscribe(events.TopicDocumentUpdated, func(events.Envelope) { unB() })
	unB = h.Subscribe(events.TopicDocumentUpdated, func(events.Envelope) { bCalls++ })

	h.Publish(events.TopicDocumentUpdated, "", nil)
	if bCalls != 0 {
		t.Fatalf("subscriber removed earlier in the same Publish was still called")
	}
}

func TestHub_Subscribe_ReentrantPublishAndSubscribe(t *testing.T) {
	t.Parallel()
	h := events.NewHub()
	var seen []string
	h.Subscribe(events.TopicExportStarted, func(events.Envelope) {
		seen = append(seen, "started")
		h.Subscribe(events.TopicExportProgress, func(events.Envelope) { seen = append(seen, "late") })
		h.Publish(events.TopicExportProgress, "", nil)
	})
	h.Subscribe(events.TopicExportProgress, func(events.Envelope) { seen = append(seen, "progress") })

	done := make(chan struct{})
	go func() { h.Publish(events.TopicExportStarted, "", nil); close(done) }()
	select {
	case <-done:
	case <-time.After(waitTimeout):
		t.Fatal("re-entrant Publish deadlocked")
	}
	if want := []string{"started", "progress", "late"}; !slices.Equal(seen, want) {
		t.Fatalf("seen %v, want %v", seen, want)
	}
}

func TestHub_NilArgumentsIgnored(t *testing.T) {
	t.Parallel()
	h := events.NewHub()
	h.AddEmitter("nil", nil)
	un := h.Subscribe(events.TopicDocumentUpdated, nil)
	un()
	h.RemoveEmitter("unknown")
	h.Publish(events.TopicDocumentUpdated, "", nil)
}

func TestHub_BlockedEmitterNeverBlocksPublish(t *testing.T) {
	t.Parallel()
	h := events.NewHub()
	blk := newBlocker()
	ok := newRecorder()
	h.AddEmitter("stuck", blk)
	h.AddEmitter("healthy", ok)
	var subCalls int
	h.Subscribe(events.TopicExportProgress, func(events.Envelope) { subCalls++ })

	const n = 10000
	done := make(chan struct{})
	go func() {
		for i := 0; i < n; i++ {
			h.Publish(events.TopicExportProgress, "", i)
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(waitTimeout):
		t.Fatal("Publish blocked behind a stuck emitter")
	}
	if subCalls != n {
		t.Fatalf("subscriber calls %d, want %d", subCalls, n)
	}
	assertIncreasing(t, ok.waitFor(t, n))

	// The stuck emitter is inside its first Emit; once released it drains in order.
	<-blk.entered
	if c := blk.calls.Load(); c != 1 {
		t.Fatalf("stuck emitter calls %d, want 1", c)
	}
	close(blk.release)
	deadline := time.After(waitTimeout)
	for blk.calls.Load() < n {
		select {
		case <-blk.entered:
		case <-deadline:
			t.Fatalf("released emitter drained %d of %d", blk.calls.Load(), n)
		}
	}
}

func TestHub_RemoveEmitter_BlockedEmitterGetsNothingMore(t *testing.T) {
	t.Parallel()
	h := events.NewHub()
	blk := newBlocker()
	h.AddEmitter("ws", blk)
	for i := 0; i < 100; i++ {
		h.Publish(events.TopicDocumentUpdated, "", i)
	}
	<-blk.entered

	removed := make(chan struct{})
	go func() { h.RemoveEmitter("ws"); close(removed) }()
	select {
	case <-removed:
	case <-time.After(waitTimeout):
		t.Fatal("RemoveEmitter waited on a stuck emitter")
	}
	h.Publish(events.TopicDocumentUpdated, "", "after")
	close(blk.release)
	time.Sleep(50 * time.Millisecond)
	if c := blk.calls.Load(); c != 1 {
		t.Fatalf("removed emitter got %d Emit calls, want only the in-flight 1", c)
	}
}

func TestHub_RemoveEmitter_FromInsideEmit(t *testing.T) {
	t.Parallel()
	h := events.NewHub()
	var calls atomic.Int64
	done := make(chan struct{})
	h.AddEmitter("self", emitFunc(func(string, events.Envelope) {
		if calls.Add(1) == 1 {
			h.RemoveEmitter("self")
			close(done)
		}
	}))
	for i := 0; i < 50; i++ {
		h.Publish(events.TopicDocumentUpdated, "", i)
	}
	select {
	case <-done:
	case <-time.After(waitTimeout):
		t.Fatal("RemoveEmitter inside Emit deadlocked")
	}
	time.Sleep(50 * time.Millisecond)
	if c := calls.Load(); c != 1 {
		t.Fatalf("emitter got %d calls after removing itself, want 1", c)
	}
}

func TestHub_AddEmitter_SameIDReplaces(t *testing.T) {
	t.Parallel()
	h := events.NewHub()
	first, second := newRecorder(), newRecorder()
	h.AddEmitter("main", first)
	h.Publish(events.TopicDocumentUpdated, "", 1)
	first.waitFor(t, 1)
	h.AddEmitter("main", second)
	h.Publish(events.TopicDocumentUpdated, "", 2)
	envs := second.waitFor(t, 1)
	if envs[0].Payload != 2 || envs[0].Seq != 2 {
		t.Fatalf("replacement got %+v", envs[0])
	}
	time.Sleep(50 * time.Millisecond)
	if n := len(first.snapshot()); n != 1 {
		t.Fatalf("replaced emitter got %d envelopes, want 1", n)
	}
}

func TestHub_RemoveEmitterMidPublish_Concurrent(t *testing.T) {
	t.Parallel()
	h := events.NewHub()
	keep := newRecorder()
	h.AddEmitter("keep", keep)

	const publishers, per = 8, 200
	stop := make(chan struct{})
	var churn sync.WaitGroup
	churn.Add(1)
	go func() {
		defer churn.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			h.AddEmitter("churn", newRecorder())
			h.RemoveEmitter("churn")
		}
	}()

	var wg sync.WaitGroup
	for p := 0; p < publishers; p++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < per; i++ {
				h.Publish(events.TopicExportProgress, "", i)
			}
		}()
	}
	wg.Wait()
	close(stop)
	churn.Wait()

	assertIncreasing(t, keep.waitFor(t, publishers*per))
}

// TestHub_Concurrent50 runs 50 goroutines publishing, subscribing and
// unsubscribing at once; run it with -race.
func TestHub_Concurrent50(t *testing.T) {
	t.Parallel()
	h := events.NewHub()
	r := newRecorder()
	h.AddEmitter("main", r)

	var stable atomic.Int64
	h.Subscribe(events.TopicDocumentUpdated, func(events.Envelope) { stable.Add(1) })

	const goroutines, publishers, per = 50, 25, 100
	var wg sync.WaitGroup
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			if g < publishers {
				for i := 0; i < per; i++ {
					h.Publish(events.TopicDocumentUpdated, "W", g*per+i)
				}
				return
			}
			for i := 0; i < per; i++ {
				un := h.Subscribe(events.TopicDocumentUpdated, func(e events.Envelope) {
					if e.Seq == 0 {
						t.Errorf("zero Seq delivered")
					}
				})
				un()
			}
		}(g)
	}
	wg.Wait()

	if got := stable.Load(); got != publishers*per {
		t.Fatalf("stable subscriber got %d, want %d", got, publishers*per)
	}
	envs := r.waitFor(t, publishers*per)
	if len(envs) != publishers*per {
		t.Fatalf("emitter got %d, want %d", len(envs), publishers*per)
	}
	assertIncreasing(t, envs)
	if envs[len(envs)-1].Seq != publishers*per {
		t.Fatalf("last Seq %d, want %d (gap or duplicate)", envs[len(envs)-1].Seq, publishers*per)
	}
}

// A panic in Emit is logged and costs one envelope: the emitter gets the later ones in order, and
// the others miss nothing. Not parallel: it replaces the default logger.
func TestHub_PanickingEmitterKeepsServing(t *testing.T) {
	var log bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	h := events.NewHub()
	bad, good := newRecorder(), newRecorder()
	h.AddEmitter("shaky", emitFunc(func(topic string, env events.Envelope) {
		if env.Seq == 1 || env.Seq == 3 {
			panic("socket gone")
		}
		bad.Emit(topic, env)
	}))
	h.AddEmitter("healthy", good)
	for range 5 {
		h.Publish(events.TopicDocumentUpdated, "", "the author's text")
	}

	var seqs []uint64
	for _, env := range bad.waitFor(t, 3) {
		seqs = append(seqs, env.Seq)
	}
	if !slices.Equal(seqs, []uint64{2, 4, 5}) {
		t.Fatalf("after the panics the emitter got %v, want [2 4 5]", seqs)
	}
	if envs := good.waitFor(t, 5); len(envs) != 5 {
		t.Fatalf("the other emitter got %d envelopes, want 5", len(envs))
	}
	out := log.String()
	if n := strings.Count(out, "events: emitter panicked"); n != 2 {
		t.Fatalf("%d panics logged, want 2:\n%s", n, out)
	}
	for _, want := range []string{"emitter=shaky", "topic=" + events.TopicDocumentUpdated, "seq=1 ", "seq=3 ", "socket gone", "hub_test.go"} {
		if !strings.Contains(out, want) {
			t.Errorf("log lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "the author's text") {
		t.Errorf("log holds the payload:\n%s", out)
	}
}

func TestHub_EmitterQueueDepth(t *testing.T) {
	t.Parallel()
	h := events.NewHub()
	depth := func(want int, wantOK bool) {
		t.Helper()
		if n, ok := h.EmitterQueueDepth("ws"); n != want || ok != wantOK {
			t.Fatalf("EmitterQueueDepth = %d, %v, want %d, %v", n, ok, want, wantOK)
		}
	}
	depth(0, false)

	blk := newBlocker()
	h.AddEmitter("ws", blk)
	depth(0, true)
	h.Publish(events.TopicDocumentUpdated, "", 0)
	<-blk.entered // in Emit now: no longer waiting
	depth(0, true)
	for i := range 7 {
		h.Publish(events.TopicDocumentUpdated, "", i)
	}
	depth(7, true)

	h.RemoveEmitter("ws")
	depth(0, false)
	close(blk.release)
}

type emitFunc func(string, events.Envelope)

func (f emitFunc) Emit(topic string, env events.Envelope) { f(topic, env) }
