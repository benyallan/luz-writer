package plugins_test

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/benyallan/luz-writer/internal/plugins"
)

const (
	gateID  = "com.example.gate"
	otherID = "com.example.other"
)

func newGate(t *testing.T, dir string) *plugins.PermissionGate {
	t.Helper()
	g, err := plugins.NewPermissionGate(dir)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func declaring(id string, perms ...plugins.PluginPermission) plugins.PluginManifest {
	return plugins.PluginManifest{ID: id, Permissions: perms}
}

func approve(t *testing.T, g *plugins.PermissionGate, m plugins.PluginManifest, perms ...plugins.PluginPermission) {
	t.Helper()
	if err := g.Approve(m, perms); err != nil {
		t.Fatal(err)
	}
}

// wantApproved checks every known permission of id: exactly perms are
// approved, and Require agrees with Has.
func wantApproved(t *testing.T, g *plugins.PermissionGate, id string, perms ...plugins.PluginPermission) {
	t.Helper()
	want := map[plugins.PluginPermission]bool{}
	for _, p := range perms {
		want[p] = true
	}
	for _, p := range plugins.KnownPermissions() {
		if got := g.Has(id, p); got != want[p] {
			t.Errorf("Has(%s, %s) = %v, want %v", id, p, got, want[p])
		}
		err := g.Require(id, p)
		if want[p] && err != nil || !want[p] && !errors.Is(err, plugins.ErrPermissionDenied) {
			t.Errorf("Require(%s, %s) = %v, approved %v", id, p, err, want[p])
		}
	}
}

func approvalsPath(dir string) string { return filepath.Join(dir, "plugins", "approvals.json") }

func TestPermissionGate_ApproveRevokePersist(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	g := newGate(t, dir)
	wantApproved(t, g, gateID)
	m := declaring(gateID, plugins.PermNetworkHTTPS, plugins.PermWorkspaceRead, plugins.PermFSExportWrite)
	approve(t, g, m, plugins.PermNetworkHTTPS, plugins.PermWorkspaceRead, plugins.PermWorkspaceRead)
	approve(t, g, declaring(otherID, plugins.PermWorkspaceAnnotate), plugins.PermWorkspaceAnnotate)

	for _, gate := range []*plugins.PermissionGate{g, newGate(t, dir)} {
		wantApproved(t, gate, gateID, plugins.PermWorkspaceRead, plugins.PermNetworkHTTPS)
		wantApproved(t, gate, otherID, plugins.PermWorkspaceAnnotate)
	}
	raw, err := os.ReadFile(approvalsPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	compact := strings.Join(strings.Fields(string(raw)), "")
	want := `{"schemaVersion":"1.0.0","approvals":{"com.example.gate":["workspace:read","network:https"],"com.example.other":["workspace:annotate"]}}`
	if compact != want {
		t.Errorf("approvals.json = %s\nwant %s", compact, want)
	}

	if err := g.Revoke(gateID); err != nil {
		t.Fatal(err)
	}
	if err := g.Revoke("com.example.absent"); err != nil {
		t.Errorf("Revoke of an unknown id: %v", err)
	}
	for _, gate := range []*plugins.PermissionGate{g, newGate(t, dir)} {
		wantApproved(t, gate, gateID)
		wantApproved(t, gate, otherID, plugins.PermWorkspaceAnnotate)
	}
}

func TestPermissionGate_OnlyDeclared(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	g := newGate(t, dir)
	for _, m := range []plugins.PluginManifest{
		declaring(gateID, plugins.PermWorkspaceRead),
		declaring(gateID, plugins.PermWorkspaceRead, "os:exec"),
	} {
		for _, extra := range []plugins.PluginPermission{plugins.PermNetworkHTTPS, "os:exec", ""} {
			err := g.Approve(m, []plugins.PluginPermission{plugins.PermWorkspaceRead, extra})
			if !errors.Is(err, plugins.ErrPermissionNotDeclared) {
				t.Errorf("Approve(%v, %q) = %v", m.Permissions, extra, err)
			}
		}
	}
	if err := g.Approve(declaring("../x", plugins.PermWorkspaceRead), []plugins.PluginPermission{plugins.PermWorkspaceRead}); err == nil {
		t.Error("an invalid id was approved")
	}
	wantApproved(t, g, gateID)
	if _, err := os.Stat(approvalsPath(dir)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("approvals.json written by a refused approval: %v", err)
	}
}

// TestPermissionGate_NewVersion covers the contract rule: what a new
// version adds is denied until it is approved.
func TestPermissionGate_NewVersion(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	g := newGate(t, dir)
	read, net, build := plugins.PermWorkspaceRead, plugins.PermNetworkHTTPS, plugins.PermBuildPostprocess
	approve(t, g, declaring(gateID, read, build), read, build)

	v2 := declaring(gateID, read, net)
	wantApproved(t, g, gateID, read, build) // net is not approved
	approve(t, g, v2, net)
	wantApproved(t, g, gateID, read, net) // read is kept, build was dropped

	approve(t, g, declaring(gateID, read, net, build))
	wantApproved(t, g, gateID, read, net)
	approve(t, g, declaring(gateID))
	wantApproved(t, newGate(t, dir), gateID)
}

func TestPermissionGate_LoadsOnlyValidEntries(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write := func(s string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(approvalsPath(dir)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(approvalsPath(dir), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"schemaVersion":"1.0.0","approvals":{"com.example.gate":["os:exec","network:https"],"../x":["workspace:read"],"com.example.other":null}}`)
	g := newGate(t, dir)
	wantApproved(t, g, gateID, plugins.PermNetworkHTTPS)
	wantApproved(t, g, otherID)
	if g.Has(gateID, "os:exec") || g.Has("../x", plugins.PermWorkspaceRead) {
		t.Error("an invalid entry was loaded")
	}

	for _, bad := range []string{``, `{`, `{"schemaVersion":"2.0.0","approvals":{}}`, `{"approvals":{}}`, `[]`} {
		write(bad)
		if _, err := plugins.NewPermissionGate(dir); !errors.Is(err, plugins.ErrApprovalState) {
			t.Errorf("%q: err = %v, want ErrApprovalState", bad, err)
		}
		if raw, _ := os.ReadFile(approvalsPath(dir)); string(raw) != bad {
			t.Errorf("%q was changed to %q", bad, raw)
		}
	}
}

// TestPermissionGate_FailedSave checks that what the gate answers is what
// it saved: a failed save changes nothing.
func TestPermissionGate_FailedSave(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a read-only directory")
	}
	dir := t.TempDir()
	g := newGate(t, dir)
	m := declaring(gateID, plugins.PermWorkspaceRead, plugins.PermNetworkHTTPS)
	approve(t, g, m, plugins.PermWorkspaceRead)
	sub := filepath.Join(dir, "plugins")
	if err := os.Chmod(sub, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(sub, 0o755) })
	if err := g.Approve(m, []plugins.PluginPermission{plugins.PermNetworkHTTPS}); err == nil {
		t.Error("Approve did not report the failed save")
	}
	if err := g.Revoke(gateID); err == nil {
		t.Error("Revoke did not report the failed save")
	}
	if err := g.Approve(declaring(otherID, plugins.PermWorkspaceRead), []plugins.PluginPermission{plugins.PermWorkspaceRead}); err == nil {
		t.Error("Approve did not report the failed save")
	}
	wantApproved(t, g, gateID, plugins.PermWorkspaceRead)
	wantApproved(t, g, otherID)
}

// TestPermissionGate_WithRegistry checks that the gate and the registry
// share <dataDir>/plugins: a registry load keeps approvals.json.
func TestPermissionGate_WithRegistry(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	r := newRegistry(t, dir)
	install(t, r, pkgVersion(t, gateID, "1.0.0", string(plugins.PermWorkspaceRead)))
	if err := r.SetEnabled(gateID, true); err != nil {
		t.Fatal(err)
	}
	approve(t, newGate(t, dir), r.ActiveManifests()[0], plugins.PermWorkspaceRead)
	newRegistry(t, dir)
	wantApproved(t, newGate(t, dir), gateID, plugins.PermWorkspaceRead)
}

func TestPermissionGate_Concurrent(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	g := newGate(t, dir)
	m := declaring(gateID, plugins.KnownPermissions()...)
	var wg sync.WaitGroup
	for _, p := range plugins.KnownPermissions() {
		wg.Go(func() {
			if err := g.Approve(m, []plugins.PluginPermission{p}); err != nil {
				t.Error(err)
			}
			if !g.Has(gateID, p) {
				t.Errorf("%s not approved", p)
			}
			_ = g.Require(otherID, p)
			_ = g.Revoke(otherID)
		})
	}
	wg.Wait()
	wantApproved(t, newGate(t, dir), gateID, plugins.KnownPermissions()...)
}
