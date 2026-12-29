package events

import (
	"log/slog"
	"runtime/debug"
	"sync"
	"sync/atomic"
)

// Canonical event topics (spec06 §4, D-07).
const (
	TopicProjectManifestUpdated = "project:manifest-updated"
	TopicDocumentUpdated        = "document:updated"
	TopicPreflightDiagnostics   = "preflight:diagnostics"
	TopicExportStarted          = "export:started"
	TopicExportPreflight        = "export:preflight"
	TopicExportProgress         = "export:progress"
	TopicExportCompleted        = "export:completed"
	TopicExportFailed           = "export:failed"
	TopicExportBatchFinished    = "export:batch-finished"
	TopicPluginProposalAdded    = "plugin:proposal-added"
	TopicCompanionClosed        = "companion:closed"
)

// Envelope is what every subscriber and emitter receives for one published event.
//
// OriginWindowID names the window whose UI action caused the event ("" for
// events the Core raised on its own). A window that sees its own ID here must
// ignore the event: that is the echo-prevention contract.
type Envelope struct {
	Topic          string `json:"topic"`
	OriginWindowID string `json:"originWindowId,omitempty"`
	Seq            uint64 `json:"seq"`
	Payload        any    `json:"payload"`
}

// Emitter forwards envelopes out of the process: the Wails runtime adapter for
// the main window and the WebSocket adapter for companion windows.
//
// The Hub calls Emit from one goroutine per emitter, in Seq order, never from
// the publishing goroutine. A slow or blocked emitter only delays itself. A
// panic in Emit is logged and loses that envelope only: the emitter stays
// registered and gets the next ones.
type Emitter interface {
	Emit(topic string, env Envelope)
}

// Hub is the in-process pub/sub used by every Go service.
//
// Publish assigns a monotonic Seq, calls the topic's Go subscribers
// synchronously in subscription order, and queues the envelope for every
// emitter without blocking. The zero value is not usable; call NewHub.
type Hub struct {
	mu       sync.RWMutex
	seq      uint64
	subs     map[string][]*subscription // copy-on-write per topic
	emitters map[string]*emitterWorker
}

type subscription struct {
	fn     func(Envelope)
	active atomic.Bool
}

// NewHub returns an empty Hub.
func NewHub() *Hub {
	return &Hub{
		subs:     make(map[string][]*subscription),
		emitters: make(map[string]*emitterWorker),
	}
}

// AddEmitter registers e under id. Registering an id that already exists
// replaces the previous emitter, which is stopped as by RemoveEmitter.
// A nil emitter is ignored.
func (h *Hub) AddEmitter(id string, e Emitter) {
	if e == nil {
		return
	}
	w := newEmitterWorker(id, e)
	h.mu.Lock()
	old := h.emitters[id]
	h.emitters[id] = w
	h.mu.Unlock()
	if old != nil {
		old.stop()
	}
}

// RemoveEmitter unregisters the emitter with the given id and discards its
// queued envelopes. Once it returns, the emitter gets no further envelopes
// beyond at most one already dequeued (in progress or about to start), which is
// allowed to finish. Unknown ids are ignored.
// It never waits on the emitter, so it is safe to call from inside Emit.
func (h *Hub) RemoveEmitter(id string) {
	h.mu.Lock()
	w := h.emitters[id]
	delete(h.emitters, id)
	h.mu.Unlock()
	if w != nil {
		w.stop()
	}
}

// EmitterQueueDepth returns how many envelopes wait for the emitter with the
// given id, not counting the one it is handling. ok is false for an unknown id.
//
// The Hub never drops envelopes by itself, so the queue of a stuck emitter
// grows without limit: the adapter that owns it watches the depth and calls
// RemoveEmitter. Like RemoveEmitter it never waits on the emitter.
func (h *Hub) EmitterQueueDepth(id string) (depth int, ok bool) {
	h.mu.RLock()
	w := h.emitters[id]
	h.mu.RUnlock()
	if w == nil {
		return 0, false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.queue), true
}

// Publish sends payload on topic. origin is the originating window ID, or ""
// for Core-originated events.
//
// Go subscribers of topic run synchronously on the caller's goroutine, in
// subscription order; they may call Publish, Subscribe or unsubscribe. Emitters
// receive the envelope asynchronously; Publish never waits for them.
func (h *Hub) Publish(topic string, origin string, payload any) {
	h.mu.Lock()
	h.seq++
	env := Envelope{Topic: topic, OriginWindowID: origin, Seq: h.seq, Payload: payload}
	// Enqueue under the lock so every emitter sees envelopes in Seq order.
	for _, w := range h.emitters {
		w.enqueue(env)
	}
	subs := h.subs[topic]
	h.mu.Unlock()

	for _, s := range subs {
		if s.active.Load() {
			s.fn(env)
		}
	}
}

// Subscribe registers fn for topic and returns a function that removes it.
// The returned function is idempotent; once it returns, no Publish that starts
// afterwards calls fn, and in-flight Publishes skip fn unless they are already
// invoking it. A nil fn is ignored and yields a no-op unsubscribe.
func (h *Hub) Subscribe(topic string, fn func(Envelope)) (unsubscribe func()) {
	if fn == nil {
		return func() {}
	}
	s := &subscription{fn: fn}
	s.active.Store(true)

	h.mu.Lock()
	cur := h.subs[topic]
	next := make([]*subscription, len(cur), len(cur)+1)
	copy(next, cur)
	h.subs[topic] = append(next, s)
	h.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			s.active.Store(false)
			h.mu.Lock()
			defer h.mu.Unlock()
			cur := h.subs[topic]
			next := make([]*subscription, 0, len(cur))
			for _, c := range cur {
				if c != s {
					next = append(next, c)
				}
			}
			if len(next) == 0 {
				delete(h.subs, topic)
			} else {
				h.subs[topic] = next
			}
		})
	}
}

// emitterWorker owns an unbounded FIFO and one goroutine that drains it into
// an Emitter, so enqueue never blocks and per-emitter order is preserved.
type emitterWorker struct {
	id     string // for the log
	e      Emitter
	mu     sync.Mutex
	queue  []Envelope
	closed bool
	wake   chan struct{} // capacity 1: "queue may be non-empty or closed"
}

func newEmitterWorker(id string, e Emitter) *emitterWorker {
	w := &emitterWorker{id: id, e: e, wake: make(chan struct{}, 1)}
	go w.run()
	return w
}

func (w *emitterWorker) enqueue(env Envelope) {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.queue = append(w.queue, env)
	w.mu.Unlock()
	w.signal()
}

func (w *emitterWorker) stop() {
	w.mu.Lock()
	w.closed = true
	w.queue = nil
	w.mu.Unlock()
	w.signal()
}

func (w *emitterWorker) signal() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

func (w *emitterWorker) run() {
	for range w.wake {
		for {
			w.mu.Lock()
			if w.closed {
				w.mu.Unlock()
				return
			}
			if len(w.queue) == 0 {
				w.mu.Unlock()
				break
			}
			env := w.queue[0]
			w.queue[0] = Envelope{} // release payload for GC
			w.queue = w.queue[1:]
			w.mu.Unlock()
			w.emit(env)
		}
	}
}

// emit hands env to the emitter. A panic there would end the process, as
// nothing else recovers on this goroutine. The payload is not logged: it can
// hold the author's text.
func (w *emitterWorker) emit(env Envelope) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("events: emitter panicked", "emitter", w.id, "topic", env.Topic, "seq", env.Seq,
				"panic", r, "stack", string(debug.Stack()))
		}
	}()
	w.e.Emit(env.Topic, env)
}
