package companion

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"runtime/debug"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/benyallan/luz-writer/internal/events"
)

// The wire format is that of CompanionWsTransport in frontend/src/bridge/transport.ts. One JSON
// object per text message:
//
//	client -> server  {"type":"call","id":<n>,"method":"<Service>.<Method>","args":[...]}
//	server -> client  {"type":"result","id":<n>,"result":<any>}
//	                  {"type":"error","id":<n>,"error":{"code","message","details"?}}
//	                  {"type":"event","envelope":{"topic","originWindowId"?,"seq","payload"}}
//	                  {"type":"close-request"}
//	                  {"type":"token","token":"..."}   replaces the one of the page's address
//	client -> server  {"type":"close-ready"}                   nothing is left to save
//	                  {"type":"close-held","reason":"..."}     keep the window open

const (
	// maxMessageBytes bounds one message of a window: a whole document is one.
	maxMessageBytes = 64 << 20
	// maxCalls bounds the calls of one window that run at a time; the next ones wait.
	maxCalls = 32

	// maxReason bounds the reason of a close-held message, in characters.
	maxReason = 500

	// The page does not connect again after statusWindowClosed or StatusPolicyViolation.
	statusWindowClosed = websocket.StatusGoingAway
)

var methodName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*\.[A-Za-z][A-Za-z0-9_]*$`)

// internalError is what a window gets for an error without a code of its own.
var internalError = json.RawMessage(`{"code":"ERR_INTERNAL","message":"an unexpected internal error occurred"}`)

type callMessage struct {
	Type   string          `json:"type"`
	ID     *int64          `json:"id"`
	Method string          `json:"method"`
	Args   json.RawMessage `json:"args"`
	Reason string          `json:"reason"` // of close-held
}

type resultMessage struct {
	Type   string `json:"type"` // "result"
	ID     int64  `json:"id"`
	Result any    `json:"result"`
}

type errorMessage struct {
	Type  string          `json:"type"` // "error"
	ID    int64           `json:"id"`
	Error json.RawMessage `json:"error"`
}

type tokenMessage struct {
	Type  string `json:"type"` // "token"
	Token string `json:"token"`
}

type eventMessage struct {
	Type     string          `json:"type"` // "event"
	Envelope events.Envelope `json:"envelope"`
}

// conn is the WebSocket of one window. It is the emitter of that window in the hub.
type conn struct {
	windowID string
	ws       *websocket.Conn
	hub      *events.Hub
	closing  atomic.Bool

	answers chan callMessage // to the close request; holds one
	gone    chan struct{}    // closed when the page has gone

	writeTimeout    time.Duration
	maxQueuedEvents int
}

// serveWS connects the page of an authenticated window and reads its calls until it goes away. A
// second connection, as after a reload of the page, replaces the first. The page gets newToken first,
// unless it is empty.
func (s *Server) serveWS(run *running, w http.ResponseWriter, r *http.Request, windowID, newToken string) {
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		return // Accept has answered
	}
	ws.SetReadLimit(maxMessageBytes)
	c := &conn{windowID: windowID, ws: ws, hub: s.hub, writeTimeout: s.writeTimeout, maxQueuedEvents: s.maxQueuedEvents,
		answers: make(chan callMessage, 1), gone: make(chan struct{})}
	defer close(c.gone)
	if newToken != "" {
		b, _ := json.Marshal(tokenMessage{Type: "token", Token: newToken})
		c.send(b)
	}
	if !s.attach(run, c) {
		c.close(statusWindowClosed, "window closed")
		return
	}
	defer s.detach(c)
	c.close(s.readCalls(run, c))
}

// attach makes c the connection of its window, unless the window was closed meanwhile.
func (s *Server) attach(run *running, c *conn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.windows[c.windowID]
	if w == nil || s.run != run {
		return false
	}
	if w.conn != nil {
		w.conn.close(websocket.StatusPolicyViolation, "replaced by a new connection")
	}
	w.conn = c
	w.conns++
	s.hub.AddEmitter(c.windowID, c) // replaces that of the old connection
	return true
}

// detach ends the events of c, unless another connection took its place. The window closes when no
// page connects in time.
func (s *Server) detach(c *conn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if w := s.windows[c.windowID]; w != nil && w.conn == c {
		w.conn = nil
		s.hub.RemoveEmitter(c.windowID)
		conns := w.conns
		time.AfterFunc(s.goneWait, func() { s.closeIfGone(w, c.windowID, conns) })
	}
}

// readCalls starts the calls that c sends until it is closed, and returns why it ended.
func (s *Server) readCalls(run *running, c *conn) (websocket.StatusCode, string) {
	slots := make(chan struct{}, maxCalls)
	for {
		typ, data, err := c.ws.Read(context.Background()) // close ends it
		if err != nil {
			return websocket.StatusNormalClosure, ""
		}
		var m callMessage
		if typ != websocket.MessageText || json.Unmarshal(data, &m) != nil {
			return websocket.StatusPolicyViolation, "invalid message"
		}
		if m.Type == "close-ready" || m.Type == "close-held" {
			select {
			case c.answers <- m:
			default: // nobody asked twice
			}
			continue
		}
		if m.Type != "call" || m.ID == nil {
			return websocket.StatusPolicyViolation, "invalid message"
		}
		slots <- struct{}{}
		if !s.beginCall(run, c) {
			return statusWindowClosed, "window closed"
		}
		go func() {
			defer func() { <-slots; run.calls.Done() }()
			c.send(s.answer(run.ctx, c.windowID, m))
		}()
	}
}

// beginCall counts a call that Stop must wait for. It is false once the window is closed or has
// another connection.
func (s *Server) beginCall(run *running, c *conn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.windows[c.windowID]
	if s.run != run || w == nil || w.conn != c {
		return false
	}
	run.calls.Add(1)
	return true
}

// answer runs the call m and returns the message that answers it.
func (s *Server) answer(ctx context.Context, windowID string, m callMessage) (msg []byte) {
	fail := func(e json.RawMessage) []byte {
		b, _ := json.Marshal(errorMessage{Type: "error", ID: *m.ID, Error: e})
		return b
	}
	defer func() {
		if p := recover(); p != nil {
			// The value may hold the author's text, so only its type is logged.
			slog.Error("companion: bridge call panicked", "method", m.Method, "panic", fmt.Sprintf("%T", p), "stack", string(debug.Stack()))
			msg = fail(internalError)
		}
	}()
	args := m.Args
	if len(args) == 0 {
		args = json.RawMessage("[]")
	}
	if !methodName.MatchString(m.Method) || args[0] != '[' {
		return fail(json.RawMessage(`{"code":"ERR_INTERNAL","message":"invalid bridge call"}`))
	}
	result, err := s.call(ctx, m.Method, args, windowID)
	if err != nil {
		return fail(errorJSON(m.Method, err))
	}
	b, err := json.Marshal(resultMessage{Type: "result", ID: *m.ID, Result: result})
	if err != nil {
		return fail(errorJSON(m.Method, err))
	}
	return b
}

// errorJSON is the JSON form of the first error in the chain of err that has a "code" there.
func errorJSON(method string, err error) json.RawMessage {
	for e := err; e != nil; e = errors.Unwrap(e) {
		b, jerr := json.Marshal(e)
		var coded struct {
			Code string `json:"code"`
		}
		if jerr == nil && json.Unmarshal(b, &coded) == nil && coded.Code != "" {
			return b
		}
	}
	slog.Error("companion: bridge call failed", "method", method, "err", err)
	return internalError
}

// Emit sends an event to the page. It does not send the window its own events (echo prevention).
// The hub calls it from one goroutine, so waiting here delays only this window.
func (c *conn) Emit(topic string, env events.Envelope) {
	if env.OriginWindowID == c.windowID || c.closing.Load() {
		return
	}
	if n, ok := c.hub.EmitterQueueDepth(c.windowID); ok && n > c.maxQueuedEvents {
		slog.Warn("companion: the window reads its events too slowly; disconnecting it", "window", c.windowID, "waiting", n)
		c.close(websocket.StatusTryAgainLater, "too slow")
		return
	}
	b, err := json.Marshal(eventMessage{Type: "event", Envelope: env})
	if err != nil {
		slog.Error("companion: encode event", "topic", topic, "seq", env.Seq, "errType", fmt.Sprintf("%T", err))
		return
	}
	c.send(b)
}

// send writes one message. When that fails or takes too long the connection is of no more use, and
// readCalls sees it closed.
func (c *conn) send(msg []byte) {
	ctx, cancel := context.WithTimeout(context.Background(), c.writeTimeout)
	defer cancel()
	if err := c.ws.Write(ctx, websocket.MessageText, msg); err != nil {
		_ = c.ws.CloseNow()
	}
}

// requestClose asks the page to get ready to close, and returns its answer. It has no Type when none
// came in time. gone is true when the page disconnected instead. One call runs at a time.
func (c *conn) requestClose(deadline time.Time) (answer callMessage, gone bool) {
	select {
	case <-c.answers: // too late for the request before
	default:
	}
	timeout := time.After(time.Until(deadline))
	go c.send([]byte(`{"type":"close-request"}`)) // may wait for a page that does not read
	select {
	case m := <-c.answers:
		if r := []rune(m.Reason); len(r) > maxReason {
			m.Reason = string(r[:maxReason])
		}
		return m, false
	case <-c.gone:
		return callMessage{}, true
	case <-timeout:
		slog.Warn("companion: the window did not answer; closing it", "window", c.windowID)
		return callMessage{}, false
	}
}

// close ends the connection without waiting for the page.
func (c *conn) close(code websocket.StatusCode, reason string) {
	if c.closing.CompareAndSwap(false, true) {
		go func() { _ = c.ws.Close(code, reason) }() // waits up to 5 s for the page to answer
	}
}
