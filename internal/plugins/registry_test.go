package plugins_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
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
	// Checked before any reload, whose sweep would hide a missing removal.
	if _, err := os.Lstat(filepath.Join(dir, "plugins", "org.example.a")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("plugin dir still there: %v", err)
	}
	if got := newRegistry(t, dir).List(); len(got) != 0 {
		t.Fatalf("after uninstall + reload: %+v", got)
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

// LW-244: load removes every directory no record points at.
func TestRegistry_LoadSweepsOrphans(t *testing.T) {
	dir := t.TempDir()
	r := newRegistry(t, dir)
	install(t, r, pkgVersion(t, "org.example.a", "1.0.0"))
	plug := filepath.Join(dir, "plugins")
	leftovers := []string{
		filepath.Join(plug, "org.example.gone", "1.0.0", "plugin.json"),      // id with no record
		filepath.Join(plug, "org.example.gone", ".staging-01J0", "x"),        // staging of it
		filepath.Join(plug, "org.example.a", "0.9.0", "plugin.json"),         // old version
		filepath.Join(plug, "org.example.a", "2.0.0", "plugin.json"),         // unrecorded new one
		filepath.Join(plug, "org.example.a", ".staging-01J1", "plugin.json"), // staging
	}
	for _, p := range leftovers {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tmp := filepath.Join(plug, "plugins.json.tmp.01J00000000000000000000000")
	if err := os.WriteFile(tmp, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}

	r2 := newRegistry(t, dir)
	if got := r2.List(); len(got) != 1 || got[0].Version != "1.0.0" {
		t.Fatalf("List = %+v", got)
	}
	es, _ := os.ReadDir(plug)
	var names []string
	for _, e := range es {
		names = append(names, e.Name())
	}
	if strings.Join(names, ",") != "org.example.a,plugins.json" {
		t.Fatalf("plugins/ = %v", names)
	}
	if d := versionDirs(t, dir, "org.example.a"); !slices.Equal(d, []string{"1.0.0"}) {
		t.Fatalf("version dirs = %v", d)
	}
}

// wantGate checks that the approvals of org.example.a are exactly perms, in the gate of r, in its
// List when it is installed, and after a reload.
func wantGate(t *testing.T, dir string, r *plugins.Registry, perms ...plugins.PluginPermission) {
	t.Helper()
	for _, reg := range []*plugins.Registry{r, newRegistry(t, dir)} {
		for _, p := range plugins.KnownPermissions() {
			if got := reg.Gate().Has("org.example.a", p); got != slices.Contains(perms, p) {
				t.Errorf("gate has %s: %v, want %v", p, got, perms)
			}
		}
		for _, info := range reg.List() {
			if info.ID == "org.example.a" && !slices.Equal(info.ApprovedPermissions, append([]plugins.PluginPermission{}, perms...)) {
				t.Errorf("List has %v, want %v", info.ApprovedPermissions, perms)
			}
		}
	}
}

// LW-067: the approvals are only in the gate, and follow what happens to the plugin.
func TestRegistry_KeepsTheGateUpToDate(t *testing.T) {
	const id, net = "org.example.a", plugins.PermNetworkHTTPS
	dir := t.TempDir()
	r := newRegistry(t, dir)
	install(t, r, pkgVersion(t, id, "1.0.0", readPerm, string(net)))
	wantGate(t, dir, r)
	if err := r.SetEnabled(id, true); err != nil {
		t.Fatal(err)
	}
	wantGate(t, dir, r, readPerm, net)
	if err := r.SetEnabled(id, false); err != nil {
		t.Fatal(err)
	}
	wantGate(t, dir, r, readPerm, net)
	if err := r.SetEnabled(id, true); err != nil {
		t.Fatal(err)
	}

	if info := install(t, r, pkgVersion(t, id, "1.1.0", readPerm)); !info.Enabled {
		t.Error("an update that asks for less was disabled")
	}
	wantGate(t, dir, r, readPerm)
	if info := install(t, r, pkgVersion(t, id, "1.2.0", readPerm, string(net))); info.Enabled {
		t.Error("the permission came back without an approval")
	}
	wantGate(t, dir, r, readPerm)

	if err := r.Uninstall(id); err != nil {
		t.Fatal(err)
	}
	wantGate(t, dir, r)
}

// LW-067: approvals that an uninstall cut short left behind are not those of a new install, and a
// plugin whose approvals are gone is not enabled.
func TestRegistry_ApprovalsAndStateDiffer(t *testing.T) {
	dir := t.TempDir()
	approve(t, newGate(t, dir), declaring("org.example.a", readPerm), readPerm)
	r := newRegistry(t, dir)
	install(t, r, pkgVersion(t, "org.example.a", "1.0.0", readPerm))
	wantGate(t, dir, r)

	if err := r.SetEnabled("org.example.a", true); err != nil {
		t.Fatal(err)
	}
	approvals := filepath.Join(dir, "plugins", "approvals.json")
	more := `{"schemaVersion":"1.0.0","approvals":{"org.example.a":["workspace:read","network:https"]}}`
	if err := os.WriteFile(approvals, []byte(more), 0o644); err != nil {
		t.Fatal(err)
	}
	wantGate(t, dir, newRegistry(t, dir), readPerm) // only what the manifest declares
	if err := os.Remove(approvals); err != nil {
		t.Fatal(err)
	}
	if got := newRegistry(t, dir); got.List()[0].Enabled || len(got.ActiveManifests()) != 0 {
		t.Error("enabled without its approvals")
	}
	if err := os.WriteFile(approvals, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := plugins.NewRegistry(dir, trustTestKey()); !errors.Is(err, plugins.ErrApprovalState) {
		t.Errorf("a broken approvals.json: %v", err)
	}
}

// LW-244: a version directory that never reached plugins.json is replaced, not merged into.
func TestRegistry_InstallReplacesAnOrphanVersionDir(t *testing.T) {
	dir := t.TempDir()
	r := newRegistry(t, dir)
	junk := filepath.Join(dir, "plugins", "org.example.a", "1.0.0", "junk.txt")
	if err := os.MkdirAll(filepath.Dir(junk), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(junk, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	install(t, r, pkgVersion(t, "org.example.a", "1.0.0"))
	if _, err := os.Lstat(junk); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("orphan file kept: %v", err)
	}
}

// breakState makes the next plugins.json write fail (a non-empty directory cannot be replaced
// by a rename) and returns a func that restores it.
func breakState(t *testing.T, dir string) func() {
	t.Helper()
	state := filepath.Join(dir, "plugins", "plugins.json")
	saved, err := os.ReadFile(state)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(state); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(state, "block"), 0o755); err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := os.RemoveAll(state); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(state, saved, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// LW-244: a failed save rolls back Install, SetEnabled and Uninstall.
func TestRegistry_SaveFailureRollsBack(t *testing.T) {
	dir := t.TempDir()
	r := newRegistry(t, dir)
	install(t, r, pkgVersion(t, "org.example.a", "1.0.0", readPerm))
	newPkg := pkgVersion(t, "org.example.b", "1.0.0")
	upPkg := pkgVersion(t, "org.example.a", "1.1.0", readPerm)
	before := fmt.Sprint(r.List())

	restore := breakState(t, dir)
	if _, err := r.Install(context.Background(), plugins.NewLocalFSSource(), newPkg); err == nil {
		t.Fatal("Install of a new plugin succeeded with a broken state file")
	}
	if _, err := os.Lstat(filepath.Join(dir, "plugins", "org.example.b", "1.0.0")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("new plugin dir kept: %v", err)
	}
	if _, err := r.Install(context.Background(), plugins.NewLocalFSSource(), upPkg); err == nil {
		t.Fatal("upgrade succeeded with a broken state file")
	}
	if d := versionDirs(t, dir, "org.example.a"); !slices.Equal(d, []string{"1.0.0"}) {
		t.Fatalf("version dirs after failed upgrade = %v", d)
	}
	if err := r.SetEnabled("org.example.a", true); err == nil {
		t.Fatal("SetEnabled succeeded with a broken state file")
	}
	if err := r.Uninstall("org.example.a"); err == nil {
		t.Fatal("Uninstall succeeded with a broken state file")
	}
	if got := fmt.Sprint(r.List()); got != before {
		t.Fatalf("List changed:\n%s\n%s", before, got)
	}
	if len(r.ActiveManifests()) != 0 {
		t.Fatal("failed SetEnabled left the plugin active")
	}
	if _, err := os.Lstat(filepath.Join(dir, "plugins", "org.example.a", "1.0.0", "plugin.json")); err != nil {
		t.Fatalf("failed Uninstall removed files: %v", err)
	}
	restore()
	if got := fmt.Sprint(newRegistry(t, dir).List()); got != before {
		t.Fatalf("after reload:\n%s\n%s", before, got)
	}
	wantGate(t, dir, r)

	if err := r.SetEnabled("org.example.a", true); err != nil {
		t.Fatal(err)
	}
	restore = breakState(t, dir)
	if _, err := r.Install(context.Background(), plugins.NewLocalFSSource(), pkgVersion(t, "org.example.a", "1.2.0")); err == nil {
		t.Fatal("upgrade succeeded with a broken state file")
	}
	if err := r.Uninstall("org.example.a"); err == nil {
		t.Fatal("Uninstall succeeded with a broken state file")
	}
	restore()
	wantGate(t, dir, r, readPerm)
}

// LW-244 review: Uninstall must not touch a staging dir an Install of the same id is extracting
// into outside the lock; otherwise the Install would commit a package with files missing.
func TestRegistry_UninstallLeavesAnInFlightStagingDir(t *testing.T) {
	dir := t.TempDir()
	r := newRegistry(t, dir)
	install(t, r, pkgVersion(t, "org.example.a", "1.0.0"))
	staged := filepath.Join(dir, "plugins", "org.example.a", ".staging-01J00000000000000000000000", "dist", "backend.js")
	if err := os.MkdirAll(filepath.Dir(staged), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(staged, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := r.Uninstall("org.example.a"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(staged); err != nil {
		t.Fatalf("Uninstall removed a staging file: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "plugins", "org.example.a", "1.0.0")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("recorded version kept: %v", err)
	}
}

// LW-067 review: when neither plugins.json nor the undo of the approvals can be saved, only what was
// approved before and after stays approved.
func TestRegistry_FailedUndoApprovesNothingNew(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a directory that cannot be written")
	}
	dir := t.TempDir()
	r := newRegistry(t, dir)
	install(t, r, pkgVersion(t, "org.example.a", "1.0.0", readPerm))
	plug := filepath.Join(dir, "plugins")
	undo, err := r.Gate().Replace(declaring("org.example.a", readPerm), []plugins.PluginPermission{readPerm})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(plug, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(plug, 0o755) })
	if err := undo(); err == nil {
		t.Fatal("the undo was saved")
	}
	if r.Gate().Has("org.example.a", readPerm) {
		t.Error("still approved")
	}
}

func TestRegistry_Files(t *testing.T) {
	r := newRegistry(t, t.TempDir())
	install(t, r, pkgVersion(t, "org.example.a", "1.0.0"))
	if _, ok := r.Files("org.example.a"); ok {
		t.Error("files of a disabled plugin")
	}
	if _, ok := r.Files("org.example.b"); ok {
		t.Error("files of no plugin")
	}
	if err := r.Enable("org.example.a", nil, nil); err != nil {
		t.Fatal(err)
	}
	fsys, ok := r.Files("org.example.a")
	if !ok {
		t.Fatal("no files")
	}
	if b, err := fs.ReadFile(fsys, "assets/version.txt"); err != nil || string(b) != "1.0.0" {
		t.Errorf("file = %q, %v", b, err)
	}
}
