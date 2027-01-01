package marketplace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/benyallan/luz-writer/internal/plugins"
)

// serve starts a marketplace over HTTPS, and keeps temporary files in a directory of the test.
func serve(t *testing.T, h http.HandlerFunc) (c *Client, tmp string) {
	t.Helper()
	s := httptest.NewTLSServer(h)
	t.Cleanup(s.Close)
	tmp = t.TempDir()
	for _, k := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(k, tmp)
	}
	return &Client{BaseURL: s.URL + "/shop/", HTTP: s.Client()}, tmp
}

func text(s string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, s) }
}

func files(t *testing.T, dir string) int {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	return len(es)
}

func TestClient_Search(t *testing.T) {
	var got string
	c, _ := serve(t, func(w http.ResponseWriter, r *http.Request) {
		got = r.Method + " " + r.URL.String()
		fmt.Fprint(w, `{"items":[
			{"id":"org.a","name":"A","description":"d","publisher":"P","latestVersion":"1.2.0","pricingModel":"free","extra":1},
			{"id":"../x","latestVersion":"1.0.0"}, {"id":"org.b","latestVersion":"../1"}], "page":9, "hasMore":true}`)
	})
	page, err := c.Search(context.Background(), "capa & ação", 2)
	if err != nil {
		t.Fatal(err)
	}
	want := &CatalogPage{Items: []CatalogEntry{{"org.a", "A", "d", "P", "1.2.0", "free"}}, Page: 2, HasMore: true}
	if !reflect.DeepEqual(page, want) {
		t.Errorf("page = %+v, want %+v", page, want)
	}
	if want := "GET /shop/v1/plugins?page=2&q=capa+%26+a%C3%A7%C3%A3o"; got != want {
		t.Errorf("request = %s, want %s", got, want)
	}

	c, _ = serve(t, text(`{"items":null}`))
	if page, err := c.Search(context.Background(), "", -1); err != nil || page.Items == nil || page.Page != 1 {
		t.Errorf("empty page = %+v, %v", page, err)
	}
}

func TestClient_Versions(t *testing.T) {
	var got string
	c, _ := serve(t, func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.String()
		fmt.Fprint(w, `{"versions":["1.2.0","1.0.0-rc.1"]}`)
	})
	vs, err := c.Versions(context.Background(), "org.a")
	if err != nil || !reflect.DeepEqual(vs, []string{"1.2.0", "1.0.0-rc.1"}) || got != "/shop/v1/plugins/org.a/versions" {
		t.Errorf("versions = %v, %v, from %s", vs, err, got)
	}
	got = ""
	if _, err := c.Versions(context.Background(), "../org.a"); !errors.Is(err, plugins.ErrInvalidSource) || got != "" {
		t.Errorf("a bad id: %v, request %q", err, got)
	}
	c, _ = serve(t, text(`{"versions":["../1.0.0"]}`))
	if _, err := c.Versions(context.Background(), "org.a"); !errors.Is(err, ErrBadResponse) {
		t.Errorf("a bad version: %v", err)
	}
}

func TestClient_Fetch(t *testing.T) {
	var got string
	c, tmp := serve(t, func(w http.ResponseWriter, r *http.Request) { got = r.URL.Path; fmt.Fprint(w, "package") })
	p, err := c.Fetch(context.Background(), "org.a@1.0.0+b.1")
	if err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(p); err != nil || string(b) != "package" || !strings.HasSuffix(p, plugins.PackageExt) {
		t.Errorf("%s has %q, %v", p, b, err)
	}
	if got != "/shop/v1/plugins/org.a/1.0.0+b.1/download" {
		t.Errorf("request = %s", got)
	}
	c.Release(p)
	if n := files(t, tmp); n != 0 {
		t.Errorf("%d files are left", n)
	}

	got = ""
	for _, ref := range []string{"", "org.a", "org.a@", "@1.0.0", "org.a@1", "org.a@1.0.0/../../x", "org.a@1.0.0@1.0.0", "a/b.c@1.0.0", "org.a@v1.0.0"} {
		if _, err := c.Fetch(context.Background(), ref); !errors.Is(err, plugins.ErrInvalidSource) || got != "" {
			t.Errorf("%q: %v, request %q", ref, err, got)
		}
	}
}

func TestClient_TooLarge(t *testing.T) {
	c, tmp := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Has("q") {
			_, _ = w.Write([]byte(`{"items":[` + strings.Repeat(" ", maxCatalog) + `]}`))
			return
		}
		if strings.Contains(r.URL.Path, "1.0.1") { // says so at once
			w.Header().Set("Content-Length", fmt.Sprint(maxDownload+1))
		}
		b := make([]byte, 1<<20)
		n := maxDownload / len(b)
		for range n {
			if _, err := w.Write(b); err != nil {
				return
			}
		}
		if !strings.Contains(r.URL.Path, "1.0.2") { // that one is as large as it may be
			_, _ = w.Write(b[:1])
		}
	})
	for _, v := range []string{"1.0.0", "1.0.1"} {
		if _, err := c.Fetch(context.Background(), "org.a@"+v); !errors.Is(err, ErrBadResponse) {
			t.Errorf("%s: %v", v, err)
		}
	}
	if _, err := c.Search(context.Background(), "x", 1); !errors.Is(err, ErrBadResponse) {
		t.Errorf("catalog: %v", err)
	}
	if n := files(t, tmp); n != 0 {
		t.Errorf("%d files are left", n)
	}
	if _, err := c.Fetch(context.Background(), "org.a@1.0.2"); err != nil {
		t.Errorf("the largest package: %v", err)
	}
}

func TestClient_OnlyHTTPS(t *testing.T) {
	asked := false
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { asked = true; fmt.Fprint(w, `{}`) }))
	defer plain.Close()
	for _, base := range []string{plain.URL, "", "https://", "ftp://x", "//x", ":"} {
		if _, err := (&Client{BaseURL: base}).Search(context.Background(), "", 1); !errors.Is(err, ErrUnavailable) {
			t.Errorf("%q: %v", base, err)
		}
	}
	c, _ := serve(t, func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, plain.URL, http.StatusFound) })
	if _, err := c.Fetch(context.Background(), "org.a@1.0.0"); !errors.Is(err, ErrUnavailable) || !strings.Contains(err.Error(), "without HTTPS") {
		t.Errorf("redirect to http: %v", err)
	}
	if asked {
		t.Error("a request went out without HTTPS")
	}

	c, _ = serve(t, func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, r.URL.Path, http.StatusFound) })
	if _, err := c.Fetch(context.Background(), "org.a@1.0.0"); !errors.Is(err, ErrUnavailable) || !strings.Contains(err.Error(), "too often") {
		t.Errorf("endless redirects: %v", err)
	}
	c, _ = serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/file" {
			fmt.Fprint(w, "package")
			return
		}
		http.Redirect(w, r, "/file", http.StatusFound)
	})
	if _, err := c.Fetch(context.Background(), "org.a@1.0.0"); err != nil {
		t.Errorf("redirect over HTTPS: %v", err)
	}
	// The certificate is checked: this client does not know that of the test.
	c.HTTP = nil
	if _, err := c.Search(context.Background(), "private", 1); !errors.Is(err, ErrUnavailable) || strings.Contains(err.Error(), "private") {
		t.Errorf("unknown certificate: %v", err)
	}
}

func TestClient_Errors(t *testing.T) {
	for status, want := range map[int]error{404: ErrNotFound, 500: ErrUnavailable, 503: ErrUnavailable, 429: ErrUnavailable, 403: ErrBadResponse, 204: ErrBadResponse} {
		c, tmp := serve(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) })
		if _, err := c.Search(context.Background(), "", 1); !errors.Is(err, want) {
			t.Errorf("%d: %v", status, err)
		}
		if _, err := c.Fetch(context.Background(), "org.a@1.0.0"); !errors.Is(err, want) || files(t, tmp) != 0 {
			t.Errorf("download, %d: %v", status, err)
		}
	}
	for _, body := range []string{"", "<html>", `{"items":{}}`, `[]`} {
		c, _ := serve(t, text(body))
		if _, err := c.Search(context.Background(), "", 1); !errors.Is(err, ErrBadResponse) {
			t.Errorf("%q: %v", body, err)
		}
	}
	// The connection ends in the middle of the file.
	c, tmp := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "100")
		fmt.Fprint(w, "half")
	})
	if _, err := c.Fetch(context.Background(), "org.a@1.0.0"); !errors.Is(err, ErrUnavailable) || files(t, tmp) != 0 {
		t.Errorf("half a file: %v", err)
	}
}

// endsWithCancel is a transport whose response ends as if it were complete when its request is
// cancelled.
type endsWithCancel struct{}

func (endsWithCancel) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK, ContentLength: -1, Body: io.NopCloser(waitFor(r.Context().Done()))}, nil
}

type waitFor <-chan struct{}

func (w waitFor) Read([]byte) (int, error) {
	<-w
	return 0, io.EOF
}

func TestClient_EndsWhileItGivesUp(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	c := &Client{BaseURL: "https://shop.test", HTTP: &http.Client{Transport: endsWithCancel{}}, timeout: 20 * time.Millisecond}
	if p, err := c.Fetch(context.Background(), "org.a@1.0.0"); !errors.Is(err, context.DeadlineExceeded) || p != "" {
		t.Errorf("Fetch = %q, %v", p, err)
	}
}

func TestClient_Time(t *testing.T) {
	// Sends 8 parts, and stops before the last for a request that should not get it.
	c, tmp := serve(t, func(w http.ResponseWriter, r *http.Request) {
		for i := range 8 {
			if i == 7 && !strings.Contains(r.URL.Path, "1.0.0") {
				<-r.Context().Done()
				return
			}
			fmt.Fprint(w, "part")
			w.(http.Flusher).Flush()
			time.Sleep(100 * time.Millisecond)
		}
	})
	c.timeout = 500 * time.Millisecond
	// It takes longer than the timeout, but something comes all the time.
	p, err := c.Fetch(context.Background(), "org.a@1.0.0")
	if err != nil {
		t.Fatalf("slow download: %v", err)
	}
	c.Release(p)
	if _, err := c.Fetch(context.Background(), "org.a@1.0.1"); !errors.Is(err, ErrUnavailable) || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a download that stops: %v", err)
	}
	if _, err := c.Search(context.Background(), "", 1); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("slow search: %v", err)
	}
	c.timeout = 0
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, err := c.Fetch(ctx, "org.a@1.0.1"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("the caller stops: %v", err)
	}
	if n := files(t, tmp); n != 0 {
		t.Errorf("%d files are left", n)
	}
}
