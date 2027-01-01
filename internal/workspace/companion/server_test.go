package companion

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/coder/websocket"

	"github.com/benyallan/luz-writer/internal/events"
)

const waitTime = 10 * time.Second

// codedError has the JSON form of a *bridge.BridgeError.
type codedError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *codedError) Error() string { return e.Message }

func testAssets() fstest.MapFS {
	return fstest.MapFS{
		"index.html":       {Data: []byte("<title>Luz</title>")},
		"assets/app.js":    {Data: []byte("app()")},
		"assets/style.css": {Data: []byte("a{}")},
	}
}

func startServer(t *testing.T, call CallHandler, edit ...func(*Server)) (*Server, *events.Hub, string) {
	t.Helper()
	hub := events.NewHub()
	s := NewServer(testAssets(), hub, call)
	for _, e := range edit {
		e(s)
	}
	port, err := s.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), waitTime)
		defer cancel()
		_ = s.Stop(ctx)
	})
	return s, hub, fmt.Sprintf("http://127.0.0.1:%d", port)
}

// get sends a GET request as edited by edit, and returns the status, the headers and the body.
func get(t *testing.T, c *http.Client, target string, edit func(*http.Request)) (int, http.Header, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, target, nil)
	if err != nil {
		t.Fatal(err)
	}
	if edit != nil {
		edit(req)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, resp.Header, string(b)
}

// browser is a client with cookies that does not follow redirects.
func browser(t *testing.T) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Client{Jar: jar, Timeout: waitTime, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func wsURL(page string) string {
	u, err := url.Parse(page)
	if err != nil {
		panic(err)
	}
	u.Scheme, u.Path = "ws", "/ws"
	return u.String()
}

// tokens has the token that a page got when it connected first, by the URL of the page.
var tokens sync.Map

// withToken is the URL of a page that has its own token by now.
func withToken(page, token string) string {
	u, _ := url.Parse(page)
	q := u.Query()
	q.Set("token", token)
	u.RawQuery = q.Encode()
	return u.String()
}

// dial connects as the page does: first with its URL, and then with the token that it got.
func dial(t *testing.T, page string) *websocket.Conn {
	t.Helper()
	token, again := tokens.Load(page)
	if again {
		page = withToken(page, token.(string))
	}
	ctx, cancel := context.WithTimeout(context.Background(), waitTime)
	defer cancel()
	c, _, err := websocket.Dial(ctx, wsURL(page), nil)
	if err != nil {
		t.Fatal(err)
	}
	c.SetReadLimit(maxMessageBytes)
	t.Cleanup(func() { _ = c.CloseNow() })
	if !again {
		var m tokenMessage
		if first := receive(t, c); json.Unmarshal([]byte(first), &m) != nil || m.Type != "token" || len(m.Token) != 43 {
			t.Fatalf("first message %s, want a token", first)
		}
		tokens.Store(page, m.Token)
	}
	return c
}

// dialStatus returns the HTTP status of a refused WebSocket request.
func dialStatus(t *testing.T, target string, header http.Header) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), waitTime)
	defer cancel()
	c, resp, err := websocket.Dial(ctx, target, &websocket.DialOptions{HTTPHeader: header})
	if err == nil {
		_ = c.CloseNow()
		return http.StatusSwitchingProtocols
	}
	if resp == nil {
		t.Fatal(err)
	}
	return resp.StatusCode
}

func send(t *testing.T, c *websocket.Conn, msg string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), waitTime)
	defer cancel()
	if err := c.Write(ctx, websocket.MessageText, []byte(msg)); err != nil {
		t.Fatal(err)
	}
}

func receive(t *testing.T, c *websocket.Conn) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), waitTime)
	defer cancel()
	_, b, err := c.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// closed waits for the server to close c and returns the reason.
func closed(t *testing.T, c *websocket.Conn) websocket.CloseError {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), waitTime)
	defer cancel()
	for {
		_, _, err := c.Read(ctx)
		var ce websocket.CloseError
		if errors.As(err, &ce) {
			return ce
		}
		if err != nil {
			t.Fatalf("connection ended without a close message: %v", err)
		}
	}
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(waitTime); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("not reached: %s", what)
}

func connected(hub *events.Hub, id string) func() bool {
	return func() bool { _, ok := hub.EmitterQueueDepth(id); return ok }
}

func TestServer_PageAndAssets(t *testing.T) {
	t.Parallel()
	s, _, base := startServer(t, nil)
	id, page := s.NewWindow(json.RawMessage(`{"id":"t1"}`))
	u, _ := url.Parse(page)
	if q := u.Query(); !strings.HasPrefix(page, base+"/?") || q.Get("companion") != "true" || q.Get("windowId") != id || len(q.Get("token")) != 43 {
		t.Fatalf("page URL %q", page)
	}
	if tab, ok := s.Tab(id); !ok || string(tab) != `{"id":"t1"}` {
		t.Errorf("Tab = %s, %v", tab, ok)
	}

	b := browser(t)
	if code, _, _ := get(t, b, base+"/assets/app.js", nil); code != http.StatusUnauthorized {
		t.Errorf("asset before the page: %d, want 401", code)
	}
	code, h, body := get(t, b, page, nil)
	if code != http.StatusOK || body != "<title>Luz</title>" || h.Get("Content-Type") != "text/html; charset=utf-8" {
		t.Errorf("page: %d %q %q", code, h.Get("Content-Type"), body)
	}
	for k, want := range map[string]string{
		"Referrer-Policy": "no-referrer", "X-Content-Type-Options": "nosniff", "Cache-Control": "no-store",
		"Cross-Origin-Resource-Policy": "same-origin", "Content-Security-Policy": "frame-ancestors 'self'", "Access-Control-Allow-Origin": "",
	} {
		if h.Get(k) != want {
			t.Errorf("header %s = %q, want %q", k, h.Get(k), want)
		}
	}
	cookie := h.Get("Set-Cookie")
	if !strings.Contains(cookie, "HttpOnly") || !strings.Contains(cookie, "SameSite=Strict") || strings.Contains(cookie, u.Query().Get("token")) {
		t.Errorf("cookie %q", cookie)
	}
	for name, want := range map[string]struct {
		code int
		typ  string
	}{
		"assets/app.js": {200, "text/javascript; charset=utf-8"}, "assets/style.css": {200, "text/css; charset=utf-8"},
		"assets/none.js": {404, ""}, "assets": {404, ""}, "assets/": {404, ""}, "plugins/p/x.js": {404, ""},
	} {
		code, h, _ := get(t, b, base+"/"+name, nil)
		if code != want.code || want.typ != "" && h.Get("Content-Type") != want.typ {
			t.Errorf("%s: %d %q, want %d %q", name, code, h.Get("Content-Type"), want.code, want.typ)
		}
	}
	// The token may come in the header instead.
	code, _, _ = get(t, browser(t), base+"/?windowId="+id, func(r *http.Request) { r.Header.Set(tokenHeader, u.Query().Get("token")) })
	if code != http.StatusOK {
		t.Errorf("token in the header: %d", code)
	}

	s.CloseWindow(id)
	if code, _, _ := get(t, b, base+"/assets/app.js", nil); code != http.StatusUnauthorized {
		t.Errorf("asset of a closed window: %d, want 401", code)
	}
	if _, ok := s.Tab(id); ok {
		t.Error("a closed window still has a tab")
	}
}

func TestServer_Refuses(t *testing.T) {
	t.Parallel()
	s, _, base := startServer(t, nil)
	idA, pageA := s.NewWindow(nil)
	idB, pageB := s.NewWindow(nil)
	idC, pageC := s.NewWindow(nil)
	s.CloseWindow(idC)
	tok := func(page string) string { u, _ := url.Parse(page); return u.Query().Get("token") }
	if tok(pageA) == tok(pageB) || idA == idB {
		t.Fatal("two windows share a token or an id")
	}
	query := func(id, token string) string { return url.Values{"windowId": {id}, "token": {token}}.Encode() }
	b := browser(t)
	get(t, b, pageA, nil)
	origin, _ := url.Parse(base)
	assetToken := b.Jar.Cookies(origin)[0].Value

	for name, q := range map[string]string{
		"nothing": "", "no token": "windowId=" + idA, "empty token": query(idA, ""), "wrong token": query(idA, strings.Repeat("A", 43)),
		"token of another window": query(idA, tok(pageB)), "unknown window": query("x", tok(pageA)), "closed window": query(idC, tok(pageC)),
		"asset cookie as token": query(idA, assetToken),
	} {
		for _, p := range []string{"/", "/index.html"} {
			if code, _, body := get(t, browser(t), base+p+"?"+q, nil); code != http.StatusUnauthorized || strings.Contains(body, "Luz") {
				t.Errorf("%s %s: %d %q, want 401", p, name, code, body)
			}
		}
		h := http.Header{"Cookie": {assetCookie + idA + "=" + assetToken}}
		if code := dialStatus(t, strings.Replace(base, "http", "ws", 1)+"/ws?"+q, h); code != http.StatusUnauthorized {
			t.Errorf("ws %s: %d, want 401", name, code)
		}
	}

	for name, cookie := range map[string]string{
		"wrong value": assetCookie + idA + "=" + strings.Repeat("A", 43), "value of another window": assetCookie + idB + "=" + assetToken,
		"unknown window": assetCookie + "x=" + assetToken, "other name": "x=" + assetToken,
	} {
		if code, _, _ := get(t, browser(t), base+"/assets/app.js", func(r *http.Request) { r.Header.Set("Cookie", cookie) }); code != http.StatusUnauthorized {
			t.Errorf("asset, cookie with %s: %d, want 401", name, code)
		}
	}

	port := origin.Port()
	for _, o := range []string{"https://evil.example", "null", "http://127.0.0.1", "http://localhost:" + port, "https://127.0.0.1:" + port, "http://127.0.0.1:1"} {
		if code, _, _ := get(t, b, pageA, func(r *http.Request) { r.Header.Set("Origin", o) }); code != http.StatusForbidden {
			t.Errorf("page, origin %s: %d, want 403", o, code)
		}
		if code := dialStatus(t, wsURL(pageA), http.Header{"Origin": {o}}); code != http.StatusForbidden {
			t.Errorf("ws, origin %s: %d, want 403", o, code)
		}
	}
	if code := dialStatus(t, wsURL(pageA), http.Header{"Origin": {base}}); code != http.StatusSwitchingProtocols {
		t.Errorf("ws, own origin: %d", code)
	}
	for _, two := range [][]string{{base, base}, {base, "https://evil.example"}, {"https://evil.example", base}} {
		if code, _, _ := get(t, b, pageA, func(r *http.Request) { r.Header["Origin"] = two }); code != http.StatusForbidden {
			t.Errorf("page, origins %v: %d, want 403", two, code)
		}
	}
	for _, host := range []string{"evil.example:" + port, "localhost:" + port, "127.0.0.1"} {
		if code, _, _ := get(t, b, pageA, func(r *http.Request) { r.Host = host }); code != http.StatusForbidden {
			t.Errorf("host %s: %d, want 403", host, code)
		}
	}
	if code, _, _ := get(t, b, pageA, func(r *http.Request) { r.Header.Set("Connection", strings.Repeat(",", 64<<10)) }); code != http.StatusRequestHeaderFieldsTooLarge {
		t.Errorf("64 KiB header: %d, want 431", code)
	}
	if code, h, _ := get(t, b, pageA, func(r *http.Request) { r.Method = http.MethodPost }); code != http.StatusMethodNotAllowed || h.Get("Allow") == "" {
		t.Errorf("POST: %d", code)
	}
}

// TestServer_AddressWorksOnce: what others may have read from the address of a page is of no use once
// the page has connected, and the page itself goes on.
func TestServer_AddressWorksOnce(t *testing.T) {
	t.Parallel()
	s, hub, base := startServer(t, nil, func(s *Server) { s.reuseWait = 0 }) // as if opened again later
	id, page := s.NewWindow(nil)
	other, _ := s.NewWindow(nil)
	b := browser(t)
	for range 2 { // a browser may load the page twice
		if code, _, _ := get(t, b, page, nil); code != http.StatusOK {
			t.Fatalf("page: %d", code)
		}
	}
	c := dial(t, page)
	eventually(t, "connected", connected(hub, id))

	if code := dialStatus(t, wsURL(page), nil); code != http.StatusUnauthorized {
		t.Errorf("the address opened a second connection: %d", code)
	}
	if code, _, _ := get(t, browser(t), page, nil); code != http.StatusUnauthorized {
		t.Errorf("the address in another browser: %d, want 401", code)
	}
	if code := dialStatus(t, strings.Replace(base, "http", "ws", 1)+"/ws?token=&windowId="+id, nil); code != http.StatusUnauthorized {
		t.Errorf("an empty token after the open token was used: %d, want 401", code)
	}
	send(t, c, `{"type":"close-ready"}`) // still connected
	if !connected(hub, id)() {
		t.Error("the page was disconnected")
	}

	// A reload: the cookie brings the page, without a token in the address, and its own token connects.
	plain := base + "/?companion=true&windowId="
	if code, _, body := get(t, b, plain+id, nil); code != http.StatusOK || body != "<title>Luz</title>" {
		t.Errorf("reload: %d %q", code, body)
	}
	if code, _, _ := get(t, browser(t), plain+id, nil); code != http.StatusUnauthorized {
		t.Errorf("no token and no cookie: %d, want 401", code)
	}
	if code, _, _ := get(t, browser(t), plain+id, func(r *http.Request) {
		r.Header.Set("Cookie", assetCookie+id+"="+strings.Repeat("A", 43))
	}); code != http.StatusUnauthorized {
		t.Errorf("a cookie with a wrong value: %d, want 401", code)
	}
	if code, _, _ := get(t, b, plain+other, nil); code != http.StatusUnauthorized {
		t.Errorf("the cookie of one window for the page of another: %d, want 401", code)
	}
	dial(t, page)
	s.CloseWindow(id)
	if code, _, _ := get(t, b, plain+id, nil); code != http.StatusUnauthorized {
		t.Errorf("reload of a closed window: %d, want 401", code)
	}
}

// TestServer_AddressUsedTwiceClosesTheWindow: two programs had it, and either may be the wrong one.
func TestServer_AddressUsedTwiceClosesTheWindow(t *testing.T) {
	t.Parallel()
	load := func(t *testing.T, b *http.Client, page string) int {
		t.Helper()
		code, _, _ := get(t, b, page, nil)
		return code
	}
	for _, tc := range []struct {
		name   string
		closes bool
		second func(t *testing.T, b *http.Client, page string) int
	}{
		{"connection", true, func(t *testing.T, _ *http.Client, page string) int { return dialStatus(t, wsURL(page), nil) }},
		{"page", true, func(t *testing.T, _ *http.Client, page string) int { return load(t, browser(t), page) }},
		{"page again in the same browser", false, load},
		{"wrong token", false, func(t *testing.T, _ *http.Client, page string) int {
			return dialStatus(t, wsURL(withToken(page, "x")), nil)
		}},
		{"no token", false, func(t *testing.T, _ *http.Client, page string) int { return load(t, browser(t), withToken(page, "")) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ch := make(chan string, 8)
			s, hub, _ := startServer(t, nil, closeEvents(ch))
			id, page := s.NewWindow(nil)
			other, otherPage := s.NewWindow(nil)
			dial(t, otherPage)
			b := browser(t)
			load(t, b, page)
			c := dial(t, page)
			eventually(t, "connected", connected(hub, id))

			want := http.StatusUnauthorized
			if tc.name == "page again in the same browser" {
				want = http.StatusOK
			}
			if code := tc.second(t, b, page); code != want {
				t.Errorf("status %d, want %d", code, want)
			}
			if _, open := s.Tab(id); open == tc.closes {
				t.Fatalf("the window is open: %v", open)
			}
			if _, open := s.Tab(other); !open {
				t.Error("the other window was closed")
			}
			if !tc.closes {
				return
			}
			if got := nextClosed(t, ch); got != id {
				t.Errorf("closed %q, want %q", got, id)
			}
			if e := closed(t, c); e.Code != statusWindowClosed {
				t.Errorf("the connected page got %v", e)
			}
			if code := dialStatus(t, wsURL(withToken(page, mustToken(t, page))), nil); code != http.StatusUnauthorized {
				t.Errorf("the token of the window still works: %d", code)
			}
		})
	}
}

// mustToken is the token that the page got when it connected.
func mustToken(t *testing.T, page string) string {
	t.Helper()
	token, ok := tokens.Load(page)
	if !ok {
		t.Fatal("the page never connected")
	}
	return token.(string)
}

// TestServer_WindowEndsWhenItsPageNeverConnects: and one whose page did connect stays.
func TestServer_WindowEndsWhenItsPageNeverConnects(t *testing.T) {
	ch := make(chan string, 8)
	s, _, _ := startServer(t, nil, closeEvents(ch), func(s *Server) { s.openWait = 300 * time.Millisecond })
	_, page := s.NewWindow(nil)
	dial(t, page)
	never, _ := s.NewWindow(nil)
	if got := nextClosed(t, ch); got != never {
		t.Errorf("closed %q, want %q", got, never)
	}
	select {
	case id := <-ch:
		t.Errorf("closed %q too", id)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestServer_PluginAssets(t *testing.T) {
	t.Parallel()
	s, _, base := startServer(t, nil)
	files := fstest.MapFS{"dist/panel.js": {Data: []byte("panel()")}, "secret": {Data: []byte("s")}}
	sub, err := fs.Sub(files, "dist")
	if err != nil {
		t.Fatal(err)
	}
	s.SetPluginAssets(func(id string) (fs.FS, bool) {
		if id == "" || id == ".." {
			t.Errorf("asked for the files of plugin %q", id)
		}
		return sub, id == "dev.example"
	})
	_, page := s.NewWindow(nil)
	b := browser(t)
	get(t, b, page, nil)

	host := strings.TrimPrefix(base, "http://")
	for p, want := range map[string]int{
		"/plugins/dev.example/panel.js":                200,
		"/plugins/other/panel.js":                      404,
		"/plugins/dev.example":                         404,
		"/plugins/dev.example/":                        404,
		"/plugins/":                                    404,
		"/plugins//panel.js":                           404,
		"/plugins/dev.example/../dev.example/panel.js": 404,
		"/plugins/dev.example/../secret":               404,
		"/plugins/dev.example/%2e%2e/secret":           404,
		"/plugins/dev.example/..%2fsecret":             404,
		"/plugins/dev.example/..%5csecret":             404,
		"/plugins/dev.example/C:%5csecret":             404,
		"/plugins/dev.example/%2fetc/passwd":           404,
		"/plugins/../index.html":                       404,
		"/plugins/..":                                  404,
		"/assets/../index.html":                        404,
		"//assets/app.js":                              404,
	} {
		// An opaque URL reaches the server as it is written.
		code, _, _ := get(t, b, base, func(r *http.Request) {
			for _, c := range b.Jar.Cookies(r.URL) {
				r.AddCookie(c)
			}
			u := *r.URL
			u.Opaque = "//" + host + p
			r.URL = &u
		})
		if code != want {
			t.Errorf("%s: %d, want %d", p, code, want)
		}
	}
	if code, _, _ := get(t, browser(t), base+"/plugins/dev.example/panel.js", nil); code != http.StatusUnauthorized {
		t.Errorf("plugin asset without a cookie: %d, want 401", code)
	}
}

func TestValidName(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]bool{
		"a": true, "a/b.js": true, ".vite/x": true, "": false, ".": false, "..": false, "../a": false, "a/../b": false,
		"/a": false, "a/": false, "a//b": false, `a\b`: false, "C:a": false, "a\x00": false,
	} {
		if validName(name) != want {
			t.Errorf("validName(%q) = %v", name, !want)
		}
	}
}

func TestServer_ListensOnLoopbackOnly(t *testing.T) {
	t.Parallel()
	s, _, base := startServer(t, nil)
	port := base[strings.LastIndex(base, ":")+1:]
	if again, err := s.Start(); err != nil || fmt.Sprint(again) != port {
		t.Errorf("second Start = %d, %v; want port %s", again, err, port)
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range addrs {
		ip := a.(*net.IPNet).IP
		if ip.IsLoopback() && ip.To4() != nil || ip.IsLinkLocalUnicast() {
			continue
		}
		if c, err := net.DialTimeout("tcp", net.JoinHostPort(ip.String(), port), time.Second); err == nil {
			_ = c.Close()
			t.Errorf("the server answers on %s", ip)
		}
	}
}

func TestServer_Calls(t *testing.T) {
	t.Parallel()
	s, _, _ := startServer(t, func(_ context.Context, method string, args json.RawMessage, origin string) (any, error) {
		switch method {
		case "Svc.Echo":
			return map[string]any{"args": args, "origin": origin}, nil
		case "Svc.Nothing":
			return nil, nil
		case "Svc.Coded":
			return nil, fmt.Errorf("wrapped: %w", &codedError{"ERR_VALIDATION_FAILED", "no"})
		case "Svc.Plain":
			return nil, errors.New("secret text")
		case "Svc.Panic":
			panic("secret text")
		case "Svc.BadResult":
			return func() {}, nil
		}
		return nil, errors.New("unknown")
	})
	id, page := s.NewWindow(nil)
	c := dial(t, page)
	const internal = `"error":{"code":"ERR_INTERNAL","message":"an unexpected internal error occurred"}}`
	for _, tc := range []struct{ msg, want string }{
		{`{"type":"call","id":1,"method":"Svc.Echo","args":["é",{"originWindowID":"main"}]}`,
			`{"type":"result","id":1,"result":{"args":["é",{"originWindowID":"main"}],"origin":"` + id + `"}}`},
		{`{"type":"call","id":0,"method":"Svc.Echo"}`, `{"type":"result","id":0,"result":{"args":[],"origin":"` + id + `"}}`},
		{`{"type":"call","id":2,"method":"Svc.Nothing","args":[]}`, `{"type":"result","id":2,"result":null}`},
		{`{"type":"call","id":3,"method":"Svc.Coded","args":[]}`, `{"type":"error","id":3,"error":{"code":"ERR_VALIDATION_FAILED","message":"no"}}`},
		{`{"type":"call","id":4,"method":"Svc.Plain","args":[]}`, `{"type":"error","id":4,` + internal},
		{`{"type":"call","id":5,"method":"Svc.Panic","args":[]}`, `{"type":"error","id":5,` + internal},
		{`{"type":"call","id":6,"method":"Svc.BadResult","args":[]}`, `{"type":"error","id":6,` + internal},
		{`{"type":"call","id":7,"method":"Svc","args":[]}`, `{"type":"error","id":7,"error":{"code":"ERR_INTERNAL","message":"invalid bridge call"}}`},
		{`{"type":"call","id":8,"method":"Svc.Echo","args":{}}`, `{"type":"error","id":8,"error":{"code":"ERR_INTERNAL","message":"invalid bridge call"}}`},
	} {
		send(t, c, tc.msg)
		if got := receive(t, c); got != tc.want {
			t.Errorf("%s\n got %s\nwant %s", tc.msg, got, tc.want)
		}
	}
	big := strings.Repeat("x", 4<<20) // a large document
	send(t, c, `{"type":"call","id":9,"method":"Svc.Echo","args":["`+big+`"]}`)
	if got := receive(t, c); !strings.Contains(got, big) {
		t.Errorf("a 4 MiB call came back as %.80s", got)
	}
	for _, msg := range []string{`{`, `{"type":"other","id":1}`, `{"type":"call","method":"Svc.Echo"}`, `[]`} {
		c := dial(t, page)
		send(t, c, msg)
		if ce := closed(t, c); ce.Code != websocket.StatusPolicyViolation {
			t.Errorf("%s: closed with %v", msg, ce)
		}
	}
}

func TestServer_Events(t *testing.T) {
	t.Parallel()
	s, hub, _ := startServer(t, nil)
	idA, pageA := s.NewWindow(nil)
	idB, pageB := s.NewWindow(nil)
	a, b := dial(t, pageA), dial(t, pageB)
	eventually(t, "both windows connected", func() bool { return connected(hub, idA)() && connected(hub, idB)() })

	hub.Publish("document:updated", idA, map[string]any{"n": 1}) // A caused it, so only B gets it
	hub.Publish("export:started", "", "x")
	hub.Publish("bad", "", func() {}) // cannot be encoded: skipped
	hub.Publish("last", "main", nil)
	const second = `{"type":"event","envelope":{"topic":"export:started","seq":2,"payload":"x"}}`
	const last = `{"type":"event","envelope":{"topic":"last","originWindowId":"main","seq":4,"payload":null}}`
	first := `{"type":"event","envelope":{"topic":"document:updated","originWindowId":"` + idA + `","seq":1,"payload":{"n":1}}}`
	for _, want := range []string{second, last} {
		if got := receive(t, a); got != want {
			t.Errorf("window A got %s, want %s", got, want)
		}
	}
	for _, want := range []string{first, second, last} {
		if got := receive(t, b); got != want {
			t.Errorf("window B got %s, want %s", got, want)
		}
	}

	_ = a.CloseNow()
	eventually(t, "emitter of a lost page removed", func() bool { return !connected(hub, idA)() })
	a = dial(t, pageA) // the page may come back
	eventually(t, "reconnected", connected(hub, idA))

	s.CloseWindow(idA)
	if connected(hub, idA)() {
		t.Error("CloseWindow left the emitter")
	}
	if ce := closed(t, a); ce.Code != statusWindowClosed {
		t.Errorf("closed with %v", ce)
	}
	if !connected(hub, idB)() {
		t.Error("closing A disconnected B")
	}
}

func TestServer_ReloadReplacesTheConnection(t *testing.T) {
	t.Parallel()
	s, hub, _ := startServer(t, nil)
	id, page := s.NewWindow(nil)
	old := dial(t, page)
	eventually(t, "connected", connected(hub, id))
	next := dial(t, page)
	if ce := closed(t, old); ce.Code != websocket.StatusPolicyViolation {
		t.Errorf("old connection closed with %v", ce)
	}
	// The end of the old connection must not end the events of the new one.
	for i := range 20 {
		hub.Publish("t", "", i)
		if got := receive(t, next); !strings.Contains(got, fmt.Sprintf(`"payload":%d}`, i)) {
			t.Fatalf("event %d: %s", i, got)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// TestServer_StopWaitsForCalls: a save in progress ends also when its window is closed.
func TestServer_StopWaitsForCalls(t *testing.T) {
	t.Parallel()
	started, release := make(chan struct{}), make(chan struct{})
	var saved, cancelled atomic.Bool
	s, hub, base := startServer(t, func(ctx context.Context, _ string, _ json.RawMessage, _ string) (any, error) {
		started <- struct{}{}
		select {
		case <-release:
			saved.Store(ctx.Err() == nil)
		case <-ctx.Done():
			cancelled.Store(true)
		}
		return nil, nil
	})
	id, page := s.NewWindow(nil)
	c := dial(t, page)
	send(t, c, `{"type":"call","id":1,"method":"Svc.Save","args":[]}`)
	<-started
	s.CloseWindow(id)
	closed(t, c)
	stopped := make(chan error, 1)
	go func() { stopped <- s.Stop(context.Background()) }()
	select {
	case err := <-stopped:
		t.Fatalf("Stop returned %v before the call ended", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	if err := <-stopped; err != nil || !saved.Load() {
		t.Errorf("Stop = %v, saved = %v", err, saved.Load())
	}
	if _, err := net.DialTimeout("tcp", strings.TrimPrefix(base, "http://"), time.Second); err == nil {
		t.Error("the server still listens")
	}
	if id, page := s.NewWindow(nil); id != "" || page != "" {
		t.Errorf("a stopped server gave window %q %q", id, page)
	}
	if err := s.Stop(context.Background()); err != nil {
		t.Errorf("second Stop: %v", err)
	}

	// It can start again. A call that does not end is cancelled when the time of Stop is over.
	if _, err := s.Start(); err != nil {
		t.Fatal(err)
	}
	release = make(chan struct{})
	id, page = s.NewWindow(nil)
	c = dial(t, page)
	send(t, c, `{"type":"call","id":1,"method":"Svc.Save","args":[]}`)
	<-started
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := s.Stop(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Stop = %v, want the error of the context", err)
	}
	eventually(t, "call cancelled", cancelled.Load)
	if connected(hub, id)() {
		t.Error("Stop left the emitter")
	}
}

// TestServer_StuckPageIsDisconnected: a page that does not read, or reads too slowly, cannot make
// the queue of the hub grow without end.
func TestServer_StuckPageIsDisconnected(t *testing.T) {
	t.Parallel()
	big := strings.Repeat("x", 1<<20)
	for name, limits := range map[string]func(*Server){
		"stuck": func(s *Server) { s.writeTimeout, s.maxQueuedEvents = 100*time.Millisecond, 1<<30 },
		"slow":  func(s *Server) { s.writeTimeout, s.maxQueuedEvents = time.Hour, 10 },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, hub, _ := startServer(t, nil, limits)
			id, page := s.NewWindow(nil)
			c := dial(t, page)
			eventually(t, "connected", connected(hub, id))
			for range 60 {
				hub.Publish("t", "", big)
			}
			if name == "slow" {
				if ce := closed(t, c); ce.Code != websocket.StatusTryAgainLater {
					t.Errorf("closed with %v", ce)
				}
			}
			eventually(t, "disconnected", func() bool { return !connected(hub, id)() })
			c = dial(t, page) // the window itself is still open
			eventually(t, "reconnected", connected(hub, id))
			hub.Publish("t", "", "y")
			if got := receive(t, c); !strings.Contains(got, `"y"`) {
				t.Errorf("after reconnecting: %.80s", got)
			}
		})
	}
}

// TestServer_AttachAfterClose: a window that closes, or a server that stops, between the check of
// the token and the end of the handshake gets no connection.
func TestServer_AttachAfterClose(t *testing.T) {
	t.Parallel()
	s, hub, _ := startServer(t, nil)
	run := s.run
	gone, _ := s.NewWindow(nil)
	s.CloseWindow(gone)
	open, _ := s.NewWindow(nil)
	if s.attach(run, &conn{windowID: gone}) || s.attach(&running{}, &conn{windowID: open}) {
		t.Error("attached")
	}
	if connected(hub, gone)() || connected(hub, open)() {
		t.Error("an emitter was added")
	}
}

// TestServer_CallsAtATime: the calls of one window beyond maxCalls wait for their turn.
func TestServer_CallsAtATime(t *testing.T) {
	t.Parallel()
	var running atomic.Int32
	release := make(chan struct{})
	s, _, _ := startServer(t, func(context.Context, string, json.RawMessage, string) (any, error) {
		running.Add(1)
		<-release
		return nil, nil
	})
	_, page := s.NewWindow(nil)
	c := dial(t, page)
	for i := range maxCalls + 1 {
		send(t, c, fmt.Sprintf(`{"type":"call","id":%d,"method":"Svc.Wait"}`, i))
	}
	eventually(t, "as many calls as may run", func() bool { return running.Load() >= maxCalls })
	time.Sleep(50 * time.Millisecond)
	if n := running.Load(); n != maxCalls {
		t.Errorf("%d calls run at a time, want %d", n, maxCalls)
	}
	release <- struct{}{}
	eventually(t, "the call that waited", func() bool { return running.Load() == maxCalls+1 })
	close(release)
}

// TestServer_NoCallsOfAReplacedConnection: what the page before a reload still sends is not run.
func TestServer_NoCallsOfAReplacedConnection(t *testing.T) {
	t.Parallel()
	s, hub, _ := startServer(t, nil)
	id, page := s.NewWindow(nil)
	conn := func() *conn { s.mu.Lock(); defer s.mu.Unlock(); return s.windows[id].conn }
	dial(t, page)
	eventually(t, "connected", connected(hub, id))
	old := conn()
	dial(t, page)
	eventually(t, "replaced", func() bool { return conn() != old })
	if s.beginCall(s.run, old) {
		s.run.calls.Done()
		t.Error("a call of the replaced connection began")
	}
	if !s.beginCall(s.run, conn()) {
		t.Fatal("a call of the new connection was refused")
	}
	s.run.calls.Done()
}

// TestServer_StopDropsUnusedConnections: a browser opens connections in advance; Stop does not wait
// for a request on them.
func TestServer_StopDropsUnusedConnections(t *testing.T) {
	t.Parallel()
	s, _, base := startServer(t, nil)
	unused := func() int { s.run.unusedMu.Lock(); defer s.run.unusedMu.Unlock(); return len(s.run.unused) }
	c, err := net.Dial("tcp", strings.TrimPrefix(base, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	eventually(t, "connection accepted", func() bool { return unused() == 1 })
	_, page := s.NewWindow(nil)
	get(t, browser(t), page, nil)
	if n := unused(); n != 1 {
		t.Errorf("%d connections count as unused, want 1", n)
	}
	run := s.run
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second) // less than the 5 s of http.Server
	defer cancel()
	if err := s.Stop(ctx); err != nil {
		t.Errorf("Stop waited for it: %v", err)
	}

	// One that was accepted just before the server stopped to listen.
	late, client := net.Pipe()
	run.connState(late, http.StateNew)
	_ = client.SetReadDeadline(time.Now().Add(waitTime))
	if _, err := client.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Errorf("a late connection: %v, want it closed", err)
	}
}

func TestServer_ConcurrentUse(t *testing.T) {
	t.Parallel()
	var running, most atomic.Int64
	s, hub, _ := startServer(t, func(context.Context, string, json.RawMessage, string) (any, error) {
		n := running.Add(1)
		defer running.Add(-1)
		for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
		}
		time.Sleep(time.Millisecond)
		return 1, nil
	})
	var wg sync.WaitGroup
	for range 4 {
		id, page := s.NewWindow(nil)
		c := dial(t, page)
		wg.Go(func() {
			for i := range 100 {
				send(t, c, fmt.Sprintf(`{"type":"call","id":%d,"method":"Svc.X","args":[]}`, i))
				hub.Publish("t", id, i)
			}
		})
		wg.Go(func() {
			for n := 0; n < 100; {
				if strings.Contains(receive(t, c), `"type":"result"`) {
					n++
				}
			}
			s.CloseWindow(id)
		})
	}
	wg.Wait()
	if m := most.Load(); m > 4*maxCalls || m < 2 {
		t.Errorf("%d calls ran at a time", m)
	}
}

// closeEvents makes the server report closed windows on the channel.
func closeEvents(ch chan string) func(*Server) {
	return func(s *Server) { s.OnClosed(func(id string) { ch <- id }) }
}

func nextClosed(t *testing.T, ch chan string) string {
	t.Helper()
	select {
	case id := <-ch:
		return id
	case <-time.After(10 * time.Second):
		t.Fatal("no window was reported as closed")
		return ""
	}
}

func TestServer_RequestClose(t *testing.T) {
	ch := make(chan string, 8)
	s, hub, _ := startServer(t, nil, closeEvents(ch))
	id, page := s.NewWindow(nil)
	c := dial(t, page)
	eventually(t, "connected", connected(hub, id))

	result := make(chan error, 1)
	ask := func() {
		t.Helper()
		go func() { result <- s.RequestClose(id) }()
		if got := receive(t, c); got != `{"type":"close-request"}` {
			t.Fatalf("the page got %s", got)
		}
	}
	ask()
	send(t, c, `{"type":"close-held","reason":"`+strings.Repeat("é", maxReason+1)+`"}`)
	var held *HeldError
	if err := <-result; !errors.As(err, &held) || held.Reason != strings.Repeat("é", maxReason) {
		t.Fatalf("held: %v", err)
	}
	if _, ok := s.Tab(id); !ok || len(ch) != 0 {
		t.Fatal("a held window was closed")
	}

	send(t, c, `{"type":"close-held","reason":"nobody asked"}`)
	time.Sleep(50 * time.Millisecond) // it must not answer the next request
	ask()
	select {
	case err := <-result:
		t.Fatalf("closed before the page answered: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	send(t, c, `{"type":"close-ready"}`)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if got := closed(t, c); got.Code != statusWindowClosed {
		t.Errorf("close code %d", got.Code)
	}
	if got := nextClosed(t, ch); got != id {
		t.Errorf("closed %q, want %q", got, id)
	}

	if err := s.RequestClose("unknown"); err != nil {
		t.Error(err)
	}
	never, _ := s.NewWindow(nil) // its page was never loaded
	if err := s.RequestClose(never); err != nil || nextClosed(t, ch) != never {
		t.Errorf("a window without a page: %v", err)
	}
}

func TestServer_RequestCloseDoesNotWaitForever(t *testing.T) {
	ch := make(chan string, 8)
	s, hub, _ := startServer(t, nil, closeEvents(ch), func(s *Server) { s.closeWait = 50 * time.Millisecond })
	id, page := s.NewWindow(nil)
	dial(t, page)
	eventually(t, "connected", connected(hub, id))
	if err := s.RequestClose(id); err != nil || nextClosed(t, ch) != id {
		t.Errorf("a silent page: %v", err)
	}
}

func TestServer_WindowEndsWhenItsPageIsGone(t *testing.T) {
	ch := make(chan string, 8)
	s, hub, _ := startServer(t, nil, closeEvents(ch), func(s *Server) { s.goneWait = 300 * time.Millisecond })
	id, page := s.NewWindow(nil)
	c := dial(t, page)
	eventually(t, "connected", connected(hub, id))
	_ = c.CloseNow()
	eventually(t, "disconnected", func() bool { return !connected(hub, id)() })
	c = dial(t, page) // a reload
	eventually(t, "connected again", connected(hub, id))
	select {
	case <-ch:
		t.Fatal("a reloaded window was closed")
	case <-time.After(500 * time.Millisecond):
	}
	_ = c.CloseNow()
	if got := nextClosed(t, ch); got != id {
		t.Errorf("closed %q, want %q", got, id)
	}
	if _, ok := s.Tab(id); ok {
		t.Error("the window is still open")
	}
}

// TestServer_RequestCloseWaitsForAPageThatComesBack: its text may not be saved yet.
func TestServer_RequestCloseWaitsForAPageThatComesBack(t *testing.T) {
	ch := make(chan string, 8)
	s, hub, _ := startServer(t, nil, closeEvents(ch), func(s *Server) { s.closeWait = 10 * time.Second })
	id, page := s.NewWindow(nil)
	c := dial(t, page)
	eventually(t, "connected", connected(hub, id))
	_ = c.CloseNow()
	eventually(t, "disconnected", func() bool { return !connected(hub, id)() })
	result := make(chan error, 1)
	go func() { result <- s.RequestClose(id) }()
	select {
	case <-ch:
		t.Fatal("closed without the page")
	case <-time.After(100 * time.Millisecond):
	}
	c = dial(t, page)
	if got := receive(t, c); got != `{"type":"close-request"}` {
		t.Fatalf("the page got %s", got)
	}
	send(t, c, `{"type":"close-held","reason":"not saved"}`)
	var held *HeldError
	if err := <-result; !errors.As(err, &held) {
		t.Errorf("err = %v, want a *HeldError", err)
	}
}

// TestServer_GoneTimerIsThatOfTheLastConnection: the timer of an earlier reload closes nothing.
func TestServer_GoneTimerIsThatOfTheLastConnection(t *testing.T) {
	ch := make(chan string, 8)
	s, hub, _ := startServer(t, nil, closeEvents(ch), func(s *Server) { s.goneWait = time.Second })
	id, page := s.NewWindow(nil)
	for range 2 {
		c := dial(t, page)
		eventually(t, "connected", connected(hub, id))
		time.Sleep(700 * time.Millisecond)
		_ = c.CloseNow()
		eventually(t, "disconnected", func() bool { return !connected(hub, id)() })
	}
	select {
	case <-ch:
		t.Fatal("closed by the timer of the first connection")
	case <-time.After(600 * time.Millisecond):
	}
	if got := nextClosed(t, ch); got != id {
		t.Errorf("closed %q, want %q", got, id)
	}
}

// TestServer_RequestCloseWhenTheConnectionDrops: the page is asked again if it comes back in time.
func TestServer_RequestCloseWhenTheConnectionDrops(t *testing.T) {
	ch := make(chan string, 8)
	s, hub, _ := startServer(t, nil, closeEvents(ch), func(s *Server) { s.closeWait = 500 * time.Millisecond })
	id, page := s.NewWindow(nil)
	result := make(chan error, 1)
	drop := func() {
		t.Helper()
		c := dial(t, page)
		eventually(t, "connected", connected(hub, id))
		go func() { result <- s.RequestClose(id) }()
		receive(t, c)
		_ = c.CloseNow()
		select {
		case <-result:
			t.Fatal("the request ended with the connection")
		case <-time.After(100 * time.Millisecond):
		}
	}
	drop()
	c := dial(t, page)
	if got := receive(t, c); got != `{"type":"close-request"}` {
		t.Fatalf("the page got %s", got)
	}
	send(t, c, `{"type":"close-held","reason":"not saved"}`)
	var held *HeldError
	if err := <-result; !errors.As(err, &held) || len(ch) != 0 {
		t.Fatalf("err = %v, want a *HeldError", err)
	}
	_ = c.CloseNow()
	eventually(t, "disconnected", func() bool { return !connected(hub, id)() })

	drop()
	select {
	case err := <-result:
		if err != nil || nextClosed(t, ch) != id {
			t.Errorf("a page that did not come back: %v", err)
		}
	case <-time.After(3 * time.Second): // less than goneWait
		t.Error("the request did not end at closeWait")
	}
}

// TestServer_RequestCloseTwice: a second request must not close a window that says it cannot save.
func TestServer_RequestCloseTwice(t *testing.T) {
	ch := make(chan string, 8)
	s, hub, _ := startServer(t, nil, closeEvents(ch))
	id, page := s.NewWindow(nil)
	c := dial(t, page)
	eventually(t, "connected", connected(hub, id))
	for _, answer := range []string{"close-held", "close-ready"} {
		result := make(chan error, 2)
		go func() { result <- s.RequestClose(id) }()
		receive(t, c)
		go func() { result <- s.RequestClose(id) }()
		time.Sleep(50 * time.Millisecond) // the second one is waiting now
		send(t, c, `{"type":"`+answer+`","reason":"not saved"}`)
		for range 2 {
			select {
			case err := <-result:
				var held *HeldError
				if errors.As(err, &held) != (answer == "close-held") {
					t.Errorf("%s: %v", answer, err)
				}
			case <-time.After(time.Second): // less than closeWait
				t.Fatalf("%s: a request got no result", answer)
			}
		}
	}
	if got := nextClosed(t, ch); got != id || len(ch) != 0 {
		t.Errorf("closed %q and %d more, want %q once", got, len(ch), id)
	}
}
