package companion

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/benyallan/luz-writer/internal/events"
	"github.com/benyallan/luz-writer/internal/platform/ids"
)

const (
	tokenBytes = 32
	// tokenHeader may carry the token of a window in place of ?token= (specs/01 §4.2).
	tokenHeader = "X-Luz-Session-Token"
	// assetCookie is followed by the window id. See window.assetToken.
	assetCookie = "luz_asset_"

	indexFile    = "index.html"
	pluginPrefix = "plugins/"

	readHeaderTimeout = 5 * time.Second
	idleTimeout       = 2 * time.Minute
	// maxHeaderBytes is far below the 1 MiB default: a page sends a short URL and one cookie for
	// each window.
	maxHeaderBytes = 32 << 10

	// writeTimeout bounds the sending of one message. A page that does not read is disconnected.
	writeTimeout = 10 * time.Second
	// maxQueuedEvents is how many events may wait for a page that reads too slowly. The hub drops
	// none by itself, so the page is disconnected beyond that.
	maxQueuedEvents = 4096
	// closeWait is how long RequestClose waits for the page to save its pending edits. It is less
	// than the time the main window has before the app quits.
	closeWait = 2 * time.Second
	// goneWait is how long a window stays open after its page went away: a page that is reloaded, or
	// that lost its connection, comes back sooner. The page tries for 8 s (transport.ts).
	goneWait = 10 * time.Second
	// openWait is how long a window waits for its page to connect at all. A browser that has to start
	// first takes much less.
	openWait = 2 * time.Minute
	// reuseWait is how long after its first use an open token that comes again closes the window. It
	// leaves time for a browser that has to start, when another program was faster. Later, the address
	// is just an old one.
	reuseWait = 30 * time.Second
)

// CallHandler runs a bridge call of a companion window. method is "<Service>.<Method>", as in
// "ProjectBridge.CreateNode", and args is a JSON array. originWindowID is the window that calls, as
// the server knows it: a window id inside args is the client's claim, and must not be trusted.
//
// An error whose JSON form has a "code", such as a *bridge.BridgeError, is sent to the window as it
// is. Any other error is logged, and the window gets ERR_INTERNAL without its text.
//
// ctx ends when the server stops, not when the window closes, so that closing a window does not cut
// a save in two. Calls run at the same time as each other.
type CallHandler func(ctx context.Context, method string, args json.RawMessage, originWindowID string) (any, error)

// Server serves the built frontend to the companion windows on 127.0.0.1, and carries their bridge
// calls and the events of the hub over a WebSocket each. Its methods may be called at any time and
// from any goroutine.
//
// Who may do what:
//   - Only requests to 127.0.0.1:<port> itself are served, which stops DNS rebinding, and none
//     from a page of another origin. There are no CORS headers.
//   - The WebSocket needs the token of an open window. The address of the page does not hold it, as
//     other programs can see that address and the browser keeps it. It holds an open token, which
//     opens one WebSocket; the page then gets the token of the window as the first message. When it
//     comes again within reuseWait, two programs have it, and the window is closed.
//   - The page needs one of these tokens, or the cookie that came with it before, as for a reload.
//   - The other files need that cookie, because the browser asks for them without a token. The
//     cookie does not open the WebSocket: browsers send cookies of 127.0.0.1 to the servers on its
//     other ports too.
type Server struct {
	assets fs.FS
	hub    *events.Hub
	call   CallHandler

	// Set by NewServer; tests change them before Start.
	writeTimeout    time.Duration
	maxQueuedEvents int
	closeWait       time.Duration
	goneWait        time.Duration
	openWait        time.Duration
	reuseWait       time.Duration
	onClosed        func(windowID string)

	mu      sync.Mutex
	run     *running // nil while stopped
	windows map[string]*window
	plugins func(pluginID string) (fs.FS, bool)
}

// running is what lives from Start to Stop.
type running struct {
	host   string // 127.0.0.1:<port>
	port   int
	http   *http.Server
	ctx    context.Context // of the bridge calls
	cancel context.CancelFunc
	calls  sync.WaitGroup // bridge calls; Add only with Server.mu held and run set

	unusedMu sync.Mutex
	unused   map[net.Conn]struct{} // connections that have sent nothing yet; nil once it stops
}

// connState keeps unused. Browsers open connections in advance, and http.Server.Shutdown waits up to
// 5 s for a request on them.
func (r *running) connState(c net.Conn, state http.ConnState) {
	r.unusedMu.Lock()
	defer r.unusedMu.Unlock()
	switch {
	case state != http.StateNew:
		delete(r.unused, c)
	case r.unused == nil:
		_ = c.Close()
	default:
		r.unused[c] = struct{}{}
	}
}

// closeUnused closes the connections that have sent nothing, and those still to come.
func (r *running) closeUnused() {
	r.unusedMu.Lock()
	defer r.unusedMu.Unlock()
	for c := range r.unused {
		_ = c.Close()
	}
	r.unused = nil
}

type window struct {
	token string
	// openToken is in the address of the page. It opens one WebSocket, at usedAt.
	openToken string
	usedAt    time.Time // zero before
	// assetToken lets the page load files, and nothing else.
	assetToken string
	tab        json.RawMessage
	conn       *conn // nil while the page is not connected
	conns      int   // connections so far

	closing *closeRequest // the one being answered, or nil
}

// closeRequest is a running RequestClose. err may be read once done is closed.
type closeRequest struct {
	done chan struct{}
	err  error
}

// HeldError is the error of RequestClose when the page keeps its window open.
type HeldError struct {
	// Reason is a sentence of the page for the author, at most maxReason characters.
	Reason string
}

func (e *HeldError) Error() string { return "companion: the window stays open: " + e.Reason }

// NewServer returns a stopped server. assets is the built frontend with index.html at its root.
func NewServer(assets fs.FS, hub *events.Hub, call CallHandler) *Server {
	return &Server{
		assets: assets, hub: hub, call: call, windows: map[string]*window{},
		writeTimeout: writeTimeout, maxQueuedEvents: maxQueuedEvents, closeWait: closeWait, goneWait: goneWait, openWait: openWait, reuseWait: reuseWait,
		onClosed: func(string) {},
	}
}

// OnClosed sets what is called after a window was closed, or its page went away for good; not when
// the server stops. Call it before Start.
func (s *Server) OnClosed(f func(windowID string)) { s.onClosed = f }

// SetPluginAssets sets where the files under /plugins/<id>/ come from (D-14). files returns the
// frontend files of an enabled plugin, and must not follow a symlink out of them (os.Root.FS does
// not). Without it every such path is not found.
func (s *Server) SetPluginAssets(files func(pluginID string) (fs.FS, bool)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.plugins = files
}

// Start listens on a free port of 127.0.0.1 and returns it. A server that is already running keeps
// its port. A stopped server can start again.
func (s *Server) Start() (port int, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.run != nil {
		return s.run.port, nil
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("companion: listen: %w", err)
	}
	run := &running{host: ln.Addr().String(), port: ln.Addr().(*net.TCPAddr).Port, unused: map[net.Conn]struct{}{}}
	run.ctx, run.cancel = context.WithCancel(context.Background())
	run.http = &http.Server{
		Handler:           http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s.serve(run, w, r) }),
		ReadHeaderTimeout: readHeaderTimeout,
		IdleTimeout:       idleTimeout,
		ConnState:         run.connState,
		MaxHeaderBytes:    maxHeaderBytes,
		ErrorLog:          slog.NewLogLogger(slog.Default().Handler(), slog.LevelWarn),
	}
	s.run = run
	go func() {
		if err := run.http.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
			slog.Error("companion: serve", "err", err)
		}
	}()
	return run.port, nil
}

// Stop closes every window and stops listening. It waits for the bridge calls in progress, such as
// a save, until ctx ends; then it cancels them and returns the error of ctx. It does not wait for
// connections that have sent nothing.
func (s *Server) Stop(ctx context.Context) error {
	s.mu.Lock()
	run := s.run
	if run == nil {
		s.mu.Unlock()
		return nil
	}
	s.run = nil
	for id := range s.windows {
		s.closeWindowLocked(id)
	}
	s.mu.Unlock()

	defer run.cancel()
	run.closeUnused()
	err := run.http.Shutdown(ctx)
	if err != nil {
		_ = run.http.Close()
	}
	done := make(chan struct{})
	go func() { run.calls.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
		err = ctx.Err()
	}
	if err != nil {
		return fmt.Errorf("companion: stop: %w", err)
	}
	return nil
}

// NewWindow registers a window that shows tab, and returns its id and the URL to open. The URL
// holds a token that works once: do not log it. Both are empty when the server is not running. The
// window is closed when no page connects within openWait.
func (s *Server) NewWindow(tab json.RawMessage) (windowID, pageURL string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.run == nil {
		return "", ""
	}
	windowID = ids.New()
	w := &window{token: newToken(), openToken: newToken(), assetToken: newToken(), tab: bytes.Clone(tab)}
	s.windows[windowID] = w
	time.AfterFunc(s.openWait, func() { s.closeIfGone(w, windowID, 0) })
	q := url.Values{"companion": {"true"}, "windowId": {windowID}, "token": {w.openToken}}
	return windowID, "http://" + s.run.host + "/?" + q.Encode()
}

// Tab returns the tab that NewWindow was given for an open window.
func (s *Server) Tab(windowID string) (tab json.RawMessage, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.windows[windowID]
	if w == nil {
		return nil, false
	}
	return bytes.Clone(w.tab), true
}

// CloseWindow disconnects the window and ends its token. A bridge call in progress goes on. Unknown
// ids are ignored.
func (s *Server) CloseWindow(windowID string) {
	s.mu.Lock()
	closed := s.closeWindowLocked(windowID)
	s.mu.Unlock()
	if closed {
		s.onClosed(windowID)
	}
}

// RequestClose asks the page to save its pending edits, and then closes the window. The error is a
// *HeldError when the page could not save them: the window stays open. A page that lost its
// connection, before or while it is asked, may come back within closeWait. One that does not, or
// does not answer in time, cannot save anything, and its window is closed. A second request during
// the first gets the same result.
func (s *Server) RequestClose(windowID string) error {
	s.mu.Lock()
	w := s.windows[windowID]
	if w == nil {
		s.mu.Unlock()
		return nil
	}
	if r := w.closing; r != nil {
		s.mu.Unlock()
		<-r.done
		return r.err
	}
	r := &closeRequest{done: make(chan struct{})}
	w.closing = r
	s.mu.Unlock()

	r.err = s.askToClose(windowID)
	if r.err == nil {
		s.CloseWindow(windowID)
	}
	s.mu.Lock()
	w.closing = nil
	s.mu.Unlock()
	close(r.done)
	return r.err
}

// askToClose returns a *HeldError when the page wants to stay open.
func (s *Server) askToClose(windowID string) error {
	deadline := time.Now().Add(s.closeWait)
	for {
		c, lost := s.pageOf(windowID)
		if c != nil {
			m, gone := c.requestClose(deadline)
			if m.Type == "close-held" {
				return &HeldError{Reason: m.Reason}
			}
			lost = gone
		}
		if !lost || !time.Now().Before(deadline) {
			return nil
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// pageOf returns the connection of a window. lost is true when its page was connected before, and is
// not now.
func (s *Server) pageOf(windowID string) (c *conn, lost bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.windows[windowID]
	if w == nil {
		return nil, false
	}
	return w.conn, w.conn == nil && w.conns > 0
}

// closeIfGone closes a window whose page did not connect again after its conns-th connection; 0 is for
// one that never connected.
func (s *Server) closeIfGone(w *window, windowID string, conns int) {
	s.mu.Lock()
	closed := s.windows[windowID] == w && w.conn == nil && w.conns == conns && s.closeWindowLocked(windowID)
	s.mu.Unlock()
	if closed {
		s.onClosed(windowID)
	}
}

// closeWindowLocked reports whether the window was open.
func (s *Server) closeWindowLocked(windowID string) bool {
	w := s.windows[windowID]
	if w == nil {
		return false
	}
	delete(s.windows, windowID)
	if w.conn != nil {
		s.hub.RemoveEmitter(windowID)
		w.conn.close(statusWindowClosed, "window closed")
	}
	return true
}

func newToken() string {
	b := make([]byte, tokenBytes)
	_, _ = rand.Read(b) // never fails: it ends the program instead
	return base64.RawURLEncoding.EncodeToString(b)
}

func sameToken(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

// serve answers every request. It does not use http.ServeMux, which redirects a path with "..".
func (s *Server) serve(run *running, w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer") // the URL of the page holds a token
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Content-Security-Policy", "frame-ancestors 'self'")
	h.Set("Cache-Control", "no-store")

	if r.Host != run.host {
		http.Error(w, "forbidden host", http.StatusForbidden)
		return
	}
	if o := r.Header.Values("Origin"); len(o) > 1 || len(o) == 1 && o[0] != "http://"+run.host {
		http.Error(w, "forbidden origin", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		h.Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	switch r.URL.Path {
	case "/ws":
		id, token, ok, reused := s.authConnection(r)
		if ok {
			s.serveWS(run, w, r, id, token)
			return
		}
		if reused {
			s.closeReused(id)
		}
	case "/", "/" + indexFile:
		id, assetToken, ok, reused := s.authPage(r)
		if ok {
			http.SetCookie(w, &http.Cookie{
				Name: assetCookie + id, Value: assetToken, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode,
			})
			serveFile(w, r, s.assets, indexFile)
			return
		}
		if reused {
			s.closeReused(id)
		}
	default:
		if s.authAsset(r) {
			s.serveAsset(w, r)
			return
		}
	}
	http.Error(w, "unauthorized", http.StatusUnauthorized)
}

// credentials returns the window id and the token that r claims to have.
func credentials(r *http.Request) (windowID, token string) {
	q := r.URL.Query()
	if token = r.Header.Get(tokenHeader); token == "" {
		token = q.Get("token")
	}
	return q.Get("windowId"), token
}

// open reports whether token is the open token and has not been used.
func (w *window) open(token string) bool { return w.usedAt.IsZero() && sameToken(token, w.openToken) }

// reused reports whether token is the open token and was used less than wait ago.
func (w *window) reused(token string, wait time.Duration) bool {
	return !w.usedAt.IsZero() && time.Since(w.usedAt) < wait && sameToken(token, w.openToken)
}

// closeReused closes a window whose open token came a second time. Either of the two programs may be
// the page of the author, so the one that is connected is not asked first.
func (s *Server) closeReused(windowID string) {
	slog.Warn("companion: the address of a window was used twice; closing it", "window", windowID)
	s.CloseWindow(windowID)
}

// authConnection checks that r may open the WebSocket of a window. When it has the open token, which
// then works no more, newToken is the token for the page to use from now on. reused is set when the
// open token came again too soon.
func (s *Server) authConnection(r *http.Request) (windowID, newToken string, ok, reused bool) {
	windowID, token := credentials(r)
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.windows[windowID]
	switch {
	case w == nil:
		return windowID, "", false, false
	case sameToken(token, w.token):
		return windowID, "", true, false
	case w.open(token):
		w.usedAt = time.Now()
		return windowID, w.token, true, false
	}
	return windowID, "", false, w.reused(token, s.reuseWait)
}

// authPage checks that r may load the page of a window. It uses up nothing: a browser may load a page
// more than once before it runs. reused is set when the open token came again too soon, and not from
// the browser that has the cookie.
func (s *Server) authPage(r *http.Request) (windowID, assetToken string, ok, reused bool) {
	windowID, token := credentials(r)
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.windows[windowID]
	if w == nil {
		return windowID, "", false, false
	}
	if sameToken(token, w.token) || w.open(token) {
		return windowID, w.assetToken, true, false
	}
	if c, err := r.Cookie(assetCookie + windowID); err == nil && sameToken(c.Value, w.assetToken) {
		return windowID, w.assetToken, true, false
	}
	return windowID, "", false, w.reused(token, s.reuseWait)
}

// authAsset checks that r has the cookie of an open window.
func (s *Server) authAsset(r *http.Request) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range r.Cookies() {
		id, ok := strings.CutPrefix(c.Name, assetCookie)
		if w := s.windows[id]; ok && w != nil && sameToken(c.Value, w.assetToken) {
			return true
		}
	}
	return false
}

func (s *Server) serveAsset(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/")
	files := s.assets
	if rest, ok := strings.CutPrefix(name, pluginPrefix); ok {
		var id string
		id, name, _ = strings.Cut(rest, "/")
		s.mu.Lock()
		plugins := s.plugins
		s.mu.Unlock()
		if plugins == nil || !validName(id) {
			http.NotFound(w, r)
			return
		}
		if files, ok = plugins(id); !ok || files == nil {
			http.NotFound(w, r)
			return
		}
	}
	serveFile(w, r, files, name)
}

// validName reports whether name is a relative slash path that means the same on every system: no
// "..", no empty part, and no backslash or colon, which Windows reads as a separator or a drive.
func validName(name string) bool {
	return fs.ValidPath(name) && name != "." && !strings.ContainsAny(name, "\\:\x00")
}

// serveFile sends a regular file of files; anything else is not found.
func serveFile(w http.ResponseWriter, r *http.Request, files fs.FS, name string) {
	if !validName(name) {
		http.NotFound(w, r)
		return
	}
	f, err := files.Open(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	content, ok := f.(io.ReadSeeker)
	if !ok {
		b, err := io.ReadAll(f)
		if err != nil {
			http.Error(w, "read error", http.StatusInternalServerError)
			return
		}
		content = bytes.NewReader(b)
	}
	if t := contentTypes[strings.ToLower(path.Ext(name))]; t != "" {
		w.Header().Set("Content-Type", t)
	}
	http.ServeContent(w, r, "", time.Time{}, content)
}

// contentTypes are fixed here because Go asks the registry on Windows, where another program may
// have made .js "text/plain"; with nosniff the browser would then refuse the script.
var contentTypes = map[string]string{
	".css":   "text/css; charset=utf-8",
	".gif":   "image/gif",
	".html":  "text/html; charset=utf-8",
	".ico":   "image/x-icon",
	".jpeg":  "image/jpeg",
	".jpg":   "image/jpeg",
	".js":    "text/javascript; charset=utf-8",
	".json":  "application/json",
	".map":   "application/json",
	".mjs":   "text/javascript; charset=utf-8",
	".otf":   "font/otf",
	".png":   "image/png",
	".svg":   "image/svg+xml",
	".ttf":   "font/ttf",
	".txt":   "text/plain; charset=utf-8",
	".wasm":  "application/wasm",
	".webp":  "image/webp",
	".woff":  "font/woff",
	".woff2": "font/woff2",
}
