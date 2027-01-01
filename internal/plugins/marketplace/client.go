package marketplace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/benyallan/luz-writer/internal/domain/namespace"
	"github.com/benyallan/luz-writer/internal/plugins"
)

// SourceID is the ID of this source in the plugin registry.
const SourceID = "cloud-marketplace"

const (
	// requestTimeout bounds a catalog request. For a download it bounds the wait for the next bytes: a
	// large package may take longer over a slow connection.
	requestTimeout = 30 * time.Second
	// maxDownload is the size of the largest package, and maxCatalog that of a catalog response.
	maxDownload  = 50 << 20
	maxCatalog   = 4 << 20
	maxRedirects = 5
)

var (
	// ErrUnavailable: there is no answer, or an error of the server.
	ErrUnavailable = errors.New("marketplace: not available")
	// ErrNotFound: the marketplace has no such plugin or version.
	ErrNotFound = errors.New("marketplace: not found")
	// ErrBadResponse: the answer is not what the marketplace should send.
	ErrBadResponse = errors.New("marketplace: unexpected response")
)

// CatalogEntry is a plugin as the search lists it. Its texts come from the marketplace: nothing in them
// is verified before Registry.Install checks the package.
type CatalogEntry struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Description   string `json:"description"`
	Publisher     string `json:"publisher"`
	LatestVersion string `json:"latestVersion"`
	PricingModel  string `json:"pricingModel"`
}

// CatalogPage is one page of a search.
type CatalogPage struct {
	Items   []CatalogEntry `json:"items"`
	Page    int            `json:"page"`
	HasMore bool           `json:"hasMore"`
}

// Client talks to the marketplace, over HTTPS only. It is a plugins.PluginSourceProvider, and safe for
// concurrent use.
//
// The address and the paths of the real marketplace are not decided (gap G-06). These are placeholders:
//
//	GET <BaseURL>/v1/plugins?q=<text>&page=<n>             CatalogPage
//	GET <BaseURL>/v1/plugins/<id>/versions                 {"versions": ["1.2.0", ...]}
//	GET <BaseURL>/v1/plugins/<id>/<version>/download       the .luzplugin file
type Client struct {
	BaseURL string
	// HTTP is used with its own transport; nil is the default one. Redirects are limited to HTTPS.
	HTTP *http.Client

	timeout time.Duration // requestTimeout when zero; for tests
}

var _ plugins.PluginSourceProvider = (*Client)(nil)

// ID returns SourceID.
func (c *Client) ID() string { return SourceID }

// Search returns a page, from 1, of the plugins that match q. Entries with an invalid id or version are
// left out.
func (c *Client) Search(ctx context.Context, q string, page int) (*CatalogPage, error) {
	query := url.Values{"q": {q}, "page": {strconv.Itoa(max(page, 1))}}
	var out CatalogPage
	if err := c.getJSON(ctx, &out, query, "v1", "plugins"); err != nil {
		return nil, err
	}
	items := make([]CatalogEntry, 0, len(out.Items)) // never null for the page of the app
	for _, e := range out.Items {
		if !namespace.ValidPluginID(e.ID) || !plugins.ValidVersion(e.LatestVersion) {
			continue
		}
		items = append(items, e)
	}
	if n := len(out.Items) - len(items); n > 0 {
		slog.Warn("marketplace: the catalog has invalid entries", "count", n)
	}
	out.Items, out.Page = items, max(page, 1)
	return &out, nil
}

// Versions returns the versions of the plugin id, in the order of the marketplace.
func (c *Client) Versions(ctx context.Context, id string) ([]string, error) {
	if !namespace.ValidPluginID(id) {
		return nil, fmt.Errorf("%w: %q is not a plugin id", plugins.ErrInvalidSource, id)
	}
	var out struct {
		Versions []string `json:"versions"`
	}
	if err := c.getJSON(ctx, &out, nil, "v1", "plugins", id, "versions"); err != nil {
		return nil, err
	}
	for _, v := range out.Versions {
		if !plugins.ValidVersion(v) {
			return nil, fmt.Errorf("%w: %q is not a version", ErrBadResponse, v)
		}
	}
	return append([]string{}, out.Versions...), nil
}

// Fetch downloads the package ref, "<id>@<version>", to a temporary file, and returns its path.
// Release deletes it. Nothing in the file is verified here.
func (c *Client) Fetch(ctx context.Context, ref string) (_ string, err error) {
	id, version, err := parseRef(ref)
	if err != nil {
		return "", err
	}
	// The time starts again with each read.
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	idle := time.AfterFunc(c.wait(), func() { cancel(context.DeadlineExceeded) })
	defer idle.Stop()

	resp, err := c.get(ctx, nil, "v1", "plugins", id, version, "download")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.ContentLength > maxDownload {
		return "", fmt.Errorf("%w: the package has %d bytes, more than %d", ErrBadResponse, resp.ContentLength, maxDownload)
	}

	f, err := os.CreateTemp("", "luz-*"+plugins.PackageExt)
	if err != nil {
		return "", fmt.Errorf("marketplace: download %s: %w", ref, err)
	}
	defer func() {
		if cerr := f.Close(); err == nil && cerr != nil {
			err = fmt.Errorf("marketplace: download %s: %w", ref, cerr)
		}
		if err != nil {
			_ = os.Remove(f.Name())
		}
	}()
	body := &progress{resp.Body, func() { idle.Reset(c.wait()) }}
	from := &source{r: io.LimitReader(body, maxDownload+1)}
	n, err := io.Copy(f, from)
	switch {
	case from.err != nil || context.Cause(ctx) != nil:
		// A server may end its answer properly when the client gives up: then nothing says that the
		// file is not complete.
		return "", unavailable(ctx, from.err)
	case err != nil: // of the file
		return "", fmt.Errorf("marketplace: download %s: %w", ref, err)
	case n > maxDownload:
		return "", fmt.Errorf("%w: the package has more than %d bytes", ErrBadResponse, maxDownload)
	}
	return f.Name(), nil
}

// Release deletes a file that Fetch returned.
func (c *Client) Release(path string) { _ = os.Remove(path) }

// CheckPackage refuses a package that is not the one of ref. Its signature only says who made it: the
// marketplace could send another plugin, or an old version.
func (c *Client) CheckPackage(ref string, m plugins.PluginManifest) error {
	if got := m.ID + "@" + m.Version; got != ref {
		return fmt.Errorf("%w: asked for %s, got %s", ErrBadResponse, ref, got)
	}
	return nil
}

func parseRef(ref string) (id, version string, err error) {
	id, version, _ = strings.Cut(ref, "@")
	if !namespace.ValidPluginID(id) || !plugins.ValidVersion(version) {
		return "", "", fmt.Errorf("%w: %q is not <plugin id>@<version>", plugins.ErrInvalidSource, ref)
	}
	return id, version, nil
}

// progress calls read after each read that got something.
type progress struct {
	io.Reader
	read func()
}

func (p *progress) Read(b []byte) (int, error) {
	n, err := p.Reader.Read(b)
	if n > 0 {
		p.read()
	}
	return n, err
}

// source keeps the error of r, to tell it from that of the file.
type source struct {
	r   io.Reader
	err error
}

func (s *source) Read(b []byte) (int, error) {
	n, err := s.r.Read(b)
	if err != nil && err != io.EOF {
		s.err = err
	}
	return n, err
}

func (c *Client) wait() time.Duration {
	if c.timeout > 0 {
		return c.timeout
	}
	return requestTimeout
}

func (c *Client) getJSON(ctx context.Context, out any, query url.Values, path ...string) error {
	ctx, cancel := context.WithTimeout(ctx, c.wait())
	defer cancel()
	resp, err := c.get(ctx, query, path...)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxCatalog+1))
	if err != nil {
		return unavailable(ctx, err)
	}
	if len(b) > maxCatalog {
		return fmt.Errorf("%w: more than %d bytes", ErrBadResponse, maxCatalog)
	}
	if err := json.Unmarshal(b, out); err != nil {
		return fmt.Errorf("%w: %w", ErrBadResponse, err)
	}
	return nil
}

// get sends a request and returns a response with the status 200.
func (c *Client) get(ctx context.Context, query url.Values, path ...string) (*http.Response, error) {
	u, err := url.Parse(c.BaseURL)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return nil, fmt.Errorf("%w: the address of the marketplace must start with https://", ErrUnavailable)
	}
	u = u.JoinPath(path...) // ids and versions have no character that it would read in another way
	u.RawQuery = query.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}

	var client http.Client
	if c.HTTP != nil {
		client = *c.HTTP
	}
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		switch {
		case req.URL.Scheme != "https":
			return errors.New("redirected to an address without HTTPS")
		case len(via) > maxRedirects:
			return errors.New("redirected too often")
		}
		return nil
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, unavailable(ctx, err)
	}
	if resp.StatusCode == http.StatusOK {
		return resp, nil
	}
	_ = resp.Body.Close()
	kind := ErrBadResponse
	switch {
	case resp.StatusCode == http.StatusNotFound:
		kind = ErrNotFound
	case resp.StatusCode >= 500, resp.StatusCode == http.StatusTooManyRequests:
		kind = ErrUnavailable
	}
	return nil, fmt.Errorf("%w: %s", kind, resp.Status)
}

// unavailable is the error of a request that failed with err, or that ctx ended. It does not have the
// address, which holds what the author searched for.
func unavailable(ctx context.Context, err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	if cause := context.Cause(ctx); cause != nil {
		err = cause
	}
	return fmt.Errorf("%w: %w", ErrUnavailable, err)
}
