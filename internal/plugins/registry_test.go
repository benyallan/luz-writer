package plugins_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/benyallan/luz-writer/internal/platform/fsutil"
	"github.com/benyallan/luz-writer/internal/plugins"
)

// pkgVersion writes a signed .luzplugin for id at version declaring perms and
// returns its path.
func pkgVersion(t *testing.T, id, version string, perms ...string) string {
	t.Helper()
	files := validFiles(t)
	var m map[string]any
	if err := json.Unmarshal(files[plugins.ManifestFile], &m); err != nil {
		t.Fatal(err)
	}
	m["id"], m["version"] = id, version
	ps := []string{}
	ps = append(ps, perms...)
	m["permissions"] = ps
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	files[plugins.ManifestFile] = b
	files["assets/version.txt"] = []byte(version)
	raw := buildZip(t, entriesOf(files, sign(testKey, files)))
	p := filepath.Join(t.TempDir(), fmt.Sprintf("%s-%s.luzplugin", id, version))
	if err := os.WriteFile(p, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func newRegistry(t *testing.T, dir string) *plugins.Registry {
	t.Helper()
	r, err := plugins.NewRegistry(dir, trustTestKey())
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func install(t *testing.T, r *plugins.Registry, p string) plugins.InstalledPluginInfo {
	t.Helper()
	info, err := r.Install(context.Background(), plugins.NewLocalFSSource(), p)
	if err != nil {
		t.Fatal(err)
	}
	return info
}

func versionDirs(t *testing.T, dir, id string) []string {
	t.Helper()
	es, err := os.ReadDir(filepath.Join(dir, "plugins", id))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range es {
		out = append(out, e.Name())
	}
	return out
}

const readPerm = "workspace:read"

func TestRegistry_InstallListsDisabledAndPersists(t *testing.T) {
	dir := t.TempDir()
	r := newRegistry(t, dir)
	info := install(t, r, pkgVersion(t, "org.example.a", "1.0.0", readPerm))
	want := plugins.InstalledPluginInfo{
		ID: "org.example.a", Name: "Minimal", Version: "1.0.0", Publisher: "Example",
		Permissions: []plugins.PluginPermission{readPerm}, ApprovedPermissions: []plugins.PluginPermission{},
		Source: plugins.LocalFSSourceID,
	}
	if fmt.Sprint(info) != fmt.Sprint(want) {
		t.Fatalf("Install = %+v, want %+v", info, want)
	}
	if got := r.List(); len(got) != 1 || fmt.Sprint(got[0]) != fmt.Sprint(want) {
		t.Fatalf("List = %+v", got)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "plugins", "org.example.a", "1.0.0", "assets", "version.txt")); err != nil || string(b) != "1.0.0" {
		t.Fatalf("extracted file = %q, %v", b, err)
	}
	if len(r.ActiveManifests()) != 0 {
		t.Fatal("a disabled plugin is active")
	}

	// Enable approves the declared permissions; both survive a reload.
	if err := r.SetEnabled("org.example.a", true); err != nil {
		t.Fatal(err)
	}
	r2 := newRegistry(t, dir)
	got := r2.List()
	if len(got) != 1 || !got[0].Enabled || !slices.Equal(got[0].ApprovedPermissions, []plugins.PluginPermission{readPerm}) {
		t.Fatalf("after reload: %+v", got)
	}
	if am := r2.ActiveManifests(); len(am) != 1 || am[0].ID != "org.example.a" {
		t.Fatalf("ActiveManifests = %+v", am)
	}

	// Disable persists and keeps the approval.
	if err := r2.SetEnabled("org.example.a", false); err != nil {
		t.Fatal(err)
	}
	got = newRegistry(t, dir).List()
	if got[0].Enabled || len(got[0].ApprovedPermissions) != 1 {
		t.Fatalf("after disable + reload: %+v", got)
	}

	// Uninstall persists and removes the files.
	if err := r2.Uninstall("org.example.a"); err != nil {
		t.Fatal(err)
	}
	if got := newRegistry(t, dir).List(); len(got) != 0 {
		t.Fatalf("after uninstall + reload: %+v", got)
	}
	if _, err := os.Lstat(filepath.Join(dir, "plugins", "org.example.a")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("plugin dir still there: %v", err)
	}
}

func TestRegistry_ListSortedAndActiveOnlyEnabled(t *testing.T) {
	r := newRegistry(t, t.TempDir())
	for _, id := range []string{"org.example.c", "org.example.a", "org.example.b"} {
		install(t, r, pkgVersion(t, id, "1.0.0", readPerm))
	}
	var ids []string
	for _, p := range r.List() {
		ids = append(ids, p.ID)
	}
	if strings.Join(ids, ",") != "org.example.a,org.example.b,org.example.c" {
		t.Fatalf("List order = %v", ids)
	}
	for _, id := range []string{"org.example.c", "org.example.a"} {
		if err := r.SetEnabled(id, true); err != nil {
			t.Fatal(err)
		}
	}
	var active []string
	for _, m := range r.ActiveManifests() {
		active = append(active, m.ID)
	}
	if strings.Join(active, ",") != "org.example.a,org.example.c" {
		t.Fatalf("ActiveManifests = %v", active)
	}
	// List and ActiveManifests return copies.
	l := r.List()
	l[0].Permissions[0] = "x"
	if r.List()[0].Permissions[0] != readPerm {
		t.Fatal("List returned shared state")
	}
	am := r.ActiveManifests()
	am[0].Name = "changed"
	am[0].Permissions[0] = "x"
	if again := r.ActiveManifests()[0]; again.Name != "Minimal" || again.Permissions[0] != readPerm {
		t.Fatal("ActiveManifests returned shared state")
	}
}

func TestRegistry_UpgradeReplacesOlderVersion(t *testing.T) {
	dir := t.TempDir()
	r := newRegistry(t, dir)
	install(t, r, pkgVersion(t, "org.example.a", "1.0.0", readPerm))
	if err := r.SetEnabled("org.example.a", true); err != nil {
		t.Fatal(err)
	}

	// Same permissions: stays enabled, old dir removed.
	info := install(t, r, pkgVersion(t, "org.example.a", "1.2.0", readPerm))
	if info.Version != "1.2.0" || !info.Enabled {
		t.Fatalf("upgrade = %+v", info)
	}
	if d := versionDirs(t, dir, "org.example.a"); !slices.Equal(d, []string{"1.2.0"}) {
		t.Fatalf("version dirs = %v", d)
	}

	// A new permission: disabled until approved, old approval kept.
	info = install(t, r, pkgVersion(t, "org.example.a", "2.0.0", readPerm, "network:https"))
	if info.Enabled || !slices.Equal(info.ApprovedPermissions, []plugins.PluginPermission{readPerm}) {
		t.Fatalf("upgrade with new permission = %+v", info)
	}
	if len(r.ActiveManifests()) != 0 {
		t.Fatal("plugin with an unapproved permission is active")
	}
	if got := newRegistry(t, dir).List()[0]; got.Version != "2.0.0" || got.Enabled {
		t.Fatalf("after reload = %+v", got)
	}
}

func TestRegistry_SameVersionIsIdempotentAndOlderIsRefused(t *testing.T) {
	dir := t.TempDir()
	r := newRegistry(t, dir)
	install(t, r, pkgVersion(t, "org.example.a", "1.1.0"))
	if err := r.SetEnabled("org.example.a", true); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(filepath.Join(dir, "plugins", "plugins.json"))

	info := install(t, r, pkgVersion(t, "org.example.a", "1.1.0"))
	if !info.Enabled || info.Version != "1.1.0" {
		t.Fatalf("reinstall = %+v", info)
	}
	_, err := r.Install(context.Background(), plugins.NewLocalFSSource(), pkgVersion(t, "org.example.a", "1.0.9"))
	if !errors.Is(err, plugins.ErrPluginDowngrade) {
		t.Fatalf("downgrade err = %v", err)
	}
	// Pre-release orders below its release.
	_, err = r.Install(context.Background(), plugins.NewLocalFSSource(), pkgVersion(t, "org.example.a", "1.1.0-beta.1"))
	if !errors.Is(err, plugins.ErrPluginDowngrade) {
		t.Fatalf("pre-release err = %v", err)
	}
	after, _ := os.ReadFile(filepath.Join(dir, "plugins", "plugins.json"))
	if string(before) != string(after) {
		t.Fatalf("state changed:\n%s\n%s", before, after)
	}
	if d := versionDirs(t, dir, "org.example.a"); !slices.Equal(d, []string{"1.1.0"}) {
		t.Fatalf("version dirs = %v", d)
	}
}

func TestRegistry_BadPackageLeavesRegistryUnchanged(t *testing.T) {
	dir := t.TempDir()
	r := newRegistry(t, dir)
	install(t, r, pkgVersion(t, "org.example.a", "1.0.0"))
	before, _ := os.ReadFile(filepath.Join(dir, "plugins", "plugins.json"))

	// Signed by testKey, verified against an empty trust store.
	other, err := plugins.NewRegistry(dir, mapTrust{})
	if err != nil {
		t.Fatal(err)
	}
	_, err = other.Install(context.Background(), plugins.NewLocalFSSource(), pkgVersion(t, "org.example.b", "1.0.0"))
	if !errors.Is(err, plugins.ErrPluginSignature) {
		t.Fatalf("untrusted key err = %v", err)
	}
	// A tampered file after signing.
	files := validFiles(t)
	sig := sign(testKey, files)
	files["README.md"] = []byte("tampered")
	p := writePkg(t, buildZip(t, entriesOf(files, sig)))
	if _, err := r.Install(context.Background(), plugins.NewLocalFSSource(), p); !errors.Is(err, plugins.ErrPluginSignature) {
		t.Fatalf("tampered err = %v", err)
	}

	after, _ := os.ReadFile(filepath.Join(dir, "plugins", "plugins.json"))
	if string(before) != string(after) {
		t.Fatal("state changed")
	}
	if got := r.List(); len(got) != 1 {
		t.Fatalf("List = %+v", got)
	}
	es, _ := os.ReadDir(filepath.Join(dir, "plugins"))
	var names []string
	for _, e := range es {
		names = append(names, e.Name())
	}
	if strings.Join(names, ",") != "org.example.a,plugins.json" {
		t.Fatalf("plugins/ = %v", names)
	}
}

func TestRegistry_UnknownIDAndBadSource(t *testing.T) {
	r := newRegistry(t, t.TempDir())
	if err := r.SetEnabled("org.example.none", true); !errors.Is(err, plugins.ErrPluginNotFound) {
		t.Fatalf("SetEnabled = %v", err)
	}
	if err := r.Uninstall("org.example.none"); !errors.Is(err, plugins.ErrPluginNotFound) {
		t.Fatalf("Uninstall = %v", err)
	}
	dir := t.TempDir()
	notPkg := filepath.Join(dir, "x.zip")
	if err := os.WriteFile(notPkg, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{"relative.luzplugin", notPkg, filepath.Join(dir, "missing.luzplugin"), dir + string(filepath.Separator) + ".luzplugin"} {
		if _, err := r.Install(context.Background(), plugins.NewLocalFSSource(), ref); !errors.Is(err, plugins.ErrInvalidSource) {
			t.Errorf("Install(%q) = %v, want ErrInvalidSource", ref, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := r.Install(ctx, plugins.NewLocalFSSource(), pkgVersion(t, "org.example.a", "1.0.0")); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled Install = %v", err)
	}
	if len(r.List()) != 0 {
		t.Fatal("cancelled install was recorded")
	}
}

func TestRegistry_LoadDropsBrokenRecordsAndRejectsBadState(t *testing.T) {
	dir := t.TempDir()
	r := newRegistry(t, dir)
	install(t, r, pkgVersion(t, "org.example.a", "1.0.0"))
	install(t, r, pkgVersion(t, "org.example.b", "1.0.0"))
	// b's files disappear; a staging dir is left behind.
	if err := os.RemoveAll(filepath.Join(dir, "plugins", "org.example.b", "1.0.0")); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(dir, "plugins", "org.example.a", ".staging-01J000000000000000000000")
	if err := os.Mkdir(stale, 0o755); err != nil {
		t.Fatal(err)
	}
	// c's record claims a version its manifest does not have.
	install(t, r, pkgVersion(t, "org.example.c", "1.0.0"))
	cDir := filepath.Join(dir, "plugins", "org.example.c")
	if err := os.Rename(filepath.Join(cDir, "1.0.0"), filepath.Join(cDir, "2.0.0")); err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(dir, "plugins", "plugins.json")
	sb, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(sb, &doc); err != nil {
		t.Fatal(err)
	}
	for _, p := range doc["plugins"].([]any) {
		if rec := p.(map[string]any); rec["id"] == "org.example.c" {
			rec["version"] = "2.0.0"
		}
	}
	if sb, err = json.Marshal(doc); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(statePath, sb, 0o644); err != nil {
		t.Fatal(err)
	}
	got := newRegistry(t, dir).List()
	if len(got) != 1 || got[0].ID != "org.example.a" {
		t.Fatalf("List = %+v", got)
	}
	if _, err := os.Lstat(stale); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("staging dir kept: %v", err)
	}

	state := filepath.Join(dir, "plugins", "plugins.json")
	for _, bad := range []string{"{", `{"schemaVersion":"9.0.0","plugins":[]}`} {
		if err := os.WriteFile(state, []byte(bad), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := plugins.NewRegistry(dir, trustTestKey()); !errors.Is(err, plugins.ErrRegistryState) {
			t.Errorf("state %q: err = %v", bad, err)
		}
	}
}

func TestRegistry_SymlinkedPluginDirIsRefused(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "plugins"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "plugins", "org.example.a")); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	r := newRegistry(t, dir)
	_, err := r.Install(context.Background(), plugins.NewLocalFSSource(), pkgVersion(t, "org.example.a", "1.0.0"))
	if !errors.Is(err, fsutil.ErrPathTraversal) {
		t.Fatalf("err = %v, want ErrPathTraversal", err)
	}
	if es, _ := os.ReadDir(outside); len(es) != 0 {
		t.Fatalf("wrote outside the data dir: %v", es)
	}
}

func TestRegistry_ConcurrentUse(t *testing.T) {
	r := newRegistry(t, t.TempDir())
	ids := []string{"org.example.a", "org.example.b", "org.example.c"}
	for _, id := range ids {
		install(t, r, pkgVersion(t, id, "1.0.0", readPerm))
	}
	var wg sync.WaitGroup
	for i := range 24 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id := ids[i%len(ids)]
			switch i % 3 {
			case 0:
				if err := r.SetEnabled(id, i%2 == 0); err != nil {
					t.Error(err)
				}
			case 1:
				for _, p := range r.List() {
					_ = p.Permissions
				}
			default:
				_ = r.ActiveManifests()
			}
		}()
	}
	wg.Wait()
	if len(r.List()) != len(ids) {
		t.Fatal("lost a plugin")
	}
}
