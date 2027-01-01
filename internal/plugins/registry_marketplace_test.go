package plugins_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/benyallan/luz-writer/internal/plugins"
	"github.com/benyallan/luz-writer/internal/plugins/marketplace"
)

// TestRegistry_InstallFromMarketplace: the package must be the one that was asked for, and the
// downloaded file goes away in every case.
func TestRegistry_InstallFromMarketplace(t *testing.T) {
	good := pkgVersion(t, "org.example.a", "1.1.0")
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "9.9.9") {
			_, _ = w.Write([]byte("no package"))
			return
		}
		http.ServeFile(w, r, good) // whatever was asked for
	}))
	defer s.Close()
	dir, tmp := t.TempDir(), t.TempDir()
	r := newRegistry(t, dir)
	for _, k := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(k, tmp)
	}
	c := &marketplace.Client{BaseURL: s.URL, HTTP: s.Client()}

	for ref, want := range map[string]error{
		"org.example.b@1.1.0": marketplace.ErrBadResponse, "org.example.a@1.2.0": marketplace.ErrBadResponse,
		"org.example.a@9.9.9": plugins.ErrPluginSignature,
	} {
		if _, err := r.Install(context.Background(), c, ref); !errors.Is(err, want) || len(r.List()) != 0 {
			t.Errorf("%s: %v, installed %v", ref, err, r.List())
		}
	}
	info, err := r.Install(context.Background(), c, "org.example.a@1.1.0")
	if err != nil || info.Source != marketplace.SourceID || info.Version != "1.1.0" {
		t.Errorf("info = %+v, %v", info, err)
	}
	if es, err := os.ReadDir(tmp); err != nil || len(es) != 0 {
		t.Errorf("left in the temporary directory: %v, %v", es, err)
	}
}
