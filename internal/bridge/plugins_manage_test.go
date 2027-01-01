package bridge_test

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/benyallan/luz-writer/internal/bridge"
	"github.com/benyallan/luz-writer/internal/compiler/ast"
	"github.com/benyallan/luz-writer/internal/plugins"
	"github.com/benyallan/luz-writer/internal/plugins/marketplace"
	"github.com/benyallan/luz-writer/internal/workspace"
)

// A key for these tests only, from a fixed seed.
var pluginKey = ed25519.NewKeyFromSeed(bytes.Repeat([]byte{0x33}, ed25519.SeedSize))

type trustOne struct{}

func (trustOne) PublicKey(fp string) (ed25519.PublicKey, bool) {
	k := pluginKey.Public().(ed25519.PublicKey)
	return k, fp == plugins.KeyFingerprint(k)
}

// pluginPackage writes a signed package of org.example.psalms with a role and a property.
func pluginPackage(t *testing.T, version, pricing string, perms ...string) string {
	t.Helper()
	const id = "org.example.psalms"
	m, err := json.Marshal(map[string]any{
		"schemaVersion": "1.0.0", "id": id, "name": "Psalms", "version": version, "description": "d",
		"publisher":   map[string]any{"id": "example", "name": "Example", "publicKeyFingerprint": plugins.KeyFingerprint(pluginKey.Public().(ed25519.PublicKey))},
		"pricing":     map[string]any{"model": pricing, "sku": "s"},
		"permissions": append([]string{}, perms...),
		"contributes": map[string]any{
			"exportPresets": []any{}, "preambleOptions": []any{}, "panels": []any{},
			"structuralRoles": []string{id + ".psalm"},
			"propertySchemas": []any{map[string]any{"key": "tone", "namespace": id, "target": "block", "group": "Psalm", "label": "Tone", "control": "text", "defaultValue": ""}},
		},
		"entrypoints": map[string]any{},
	})
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{plugins.ManifestFile: m, "assets/a.txt": []byte(version)}
	d := plugins.PackageDigest(files)
	files[plugins.SignatureFile] = ed25519.Sign(pluginKey, d[:])
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, n := range []string{plugins.ManifestFile, "assets/a.txt", plugins.SignatureFile} {
		f, err := w.Create(n)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write(files[n]); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "p"+plugins.PackageExt)
	if err := os.WriteFile(p, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

type fakeLicenses struct {
	valid bool
	err   error
	why   string
}

func (f *fakeLicenses) Activate(_ context.Context, id, _ string) (plugins.EntitlementStatus, error) {
	f.valid = f.err == nil
	return plugins.EntitlementStatus{PluginID: id, Licensed: f.valid, Reason: f.why}, f.err
}

func (f *fakeLicenses) Check(id string, p plugins.Pricing) (plugins.EntitlementStatus, error) {
	if p.Model == plugins.PricingFree || f.valid {
		return plugins.EntitlementStatus{PluginID: id, Licensed: true}, nil
	}
	return plugins.EntitlementStatus{PluginID: id}, plugins.ErrLicenseRequired
}

type fakeMarket struct {
	file, ref string
	err       error
}

func (f *fakeMarket) ID() string { return "fake" }
func (f *fakeMarket) Fetch(_ context.Context, ref string) (string, error) {
	f.ref = ref
	return f.file, f.err
}

func (f *fakeMarket) Search(_ context.Context, q string, page int) (*marketplace.CatalogPage, error) {
	if f.err != nil {
		return nil, f.err
	}
	return &marketplace.CatalogPage{Items: []marketplace.CatalogEntry{{Name: q}}, Page: page}, nil
}

func pluginBridge(t *testing.T, change func(d *bridge.PluginAndWindowDeps)) *bridge.PluginAndWindowBridge {
	t.Helper()
	reg, err := plugins.NewRegistry(t.TempDir(), trustOne{})
	if err != nil {
		t.Fatal(err)
	}
	d := bridge.PluginAndWindowDeps{Workspace: workspace.NewService(nil, nil), Windows: &fakeWindows{}, Plugins: reg}
	if change != nil {
		change(&d)
	}
	b, err := bridge.NewPluginAndWindowBridge(d)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func wantCode(t *testing.T, what string, err error, code bridge.ErrorCode, text string) *bridge.BridgeError {
	t.Helper()
	var be *bridge.BridgeError
	if !errors.As(err, &be) {
		t.Fatalf("%s: err = %v, want %s", what, err, code)
	}
	if be.Code != code || !strings.Contains(be.Message, text) {
		t.Errorf("%s: %v, want %s with %q", what, err, code, text)
	}
	return be
}

const psalms = "org.example.psalms"

func schemaKeys(t *testing.T, b *bridge.PluginAndWindowBridge) []string {
	t.Helper()
	ds, err := b.GetInspectorSchema()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, d := range ds[len(ast.CoreProperties()):] {
		out = append(out, d.Namespace+"/"+d.Target+"/"+d.Key)
	}
	return out
}

func TestPlugins_InstallApproveUpdateRemove(t *testing.T) {
	b := pluginBridge(t, nil)
	files := bridge.PluginFiles(b)
	if ps, err := b.ListInstalledPlugins(); err != nil || ps == nil || len(ps) != 0 {
		t.Errorf("no plugin: %v, %v", ps, err)
	}
	info, err := b.InstallLocalPlugin(pluginPackage(t, "1.0.0", "free", "workspace:read"))
	if err != nil || info.ID != psalms || info.Enabled {
		t.Fatalf("install = %+v, %v", info, err)
	}
	if got := schemaKeys(t, b); got != nil {
		t.Errorf("a disabled plugin is in the Inspector: %v", got)
	}
	if _, ok := files(psalms); ok {
		t.Error("the files of a disabled plugin are served")
	}

	for _, approved := range [][]plugins.PluginPermission{nil, {"network:https"}} {
		be := wantCode(t, "not approved", b.SetPluginEnabled(psalms, true, approved), bridge.ErrPermissionDenied, "not approved")
		if !reflect.DeepEqual(be.Details, bridge.UnapprovedPermissions{Permissions: []plugins.PluginPermission{"workspace:read"}}) {
			t.Errorf("details = %+v", be.Details)
		}
	}
	if ps, _ := b.ListInstalledPlugins(); ps[0].Enabled || len(ps[0].ApprovedPermissions) != 0 {
		t.Errorf("after a refusal: %+v", ps)
	}
	if err := b.SetPluginEnabled(psalms, true, []plugins.PluginPermission{"workspace:read"}); err != nil {
		t.Fatal(err)
	}
	if got, want := schemaKeys(t, b), []string{"core/span/role", psalms + "/block/tone"}; !slices.Equal(got, want) {
		t.Errorf("schema = %v, want %v", got, want)
	}
	fsys, ok := files(psalms)
	if !ok {
		t.Fatal("no files")
	}
	if got, err := fs.ReadFile(fsys, "assets/a.txt"); err != nil || string(got) != "1.0.0" {
		t.Errorf("file = %q, %v", got, err)
	}
	for _, name := range []string{"../1.0.0/plugin.json", "../../plugins.json", "/etc/passwd"} {
		if f, err := fsys.Open(name); err == nil {
			f.Close()
			t.Errorf("%s was opened", name)
		}
	}
	// Approved once: no question the next time.
	if err := errors.Join(b.SetPluginEnabled(psalms, false, nil), b.SetPluginEnabled(psalms, true, nil)); err != nil {
		t.Errorf("off and on: %v", err)
	}

	// An update that asks for more is off until that is approved too.
	info, err = b.InstallLocalPlugin(pluginPackage(t, "1.1.0", "free", "workspace:read", "network:https"))
	if err != nil || info.Enabled {
		t.Fatalf("update = %+v, %v", info, err)
	}
	be := wantCode(t, "update", b.SetPluginEnabled(psalms, true, nil), bridge.ErrPermissionDenied, "")
	if !reflect.DeepEqual(be.Details, bridge.UnapprovedPermissions{Permissions: []plugins.PluginPermission{"network:https"}}) {
		t.Errorf("details = %+v", be.Details)
	}
	_, err = b.InstallLocalPlugin(pluginPackage(t, "1.0.0", "free"))
	wantCode(t, "downgrade", err, bridge.ErrValidationFailed, "newer version")

	if err := b.UninstallPlugin(psalms); err != nil {
		t.Fatal(err)
	}
	if ps, _ := b.ListInstalledPlugins(); len(ps) != 0 || schemaKeys(t, b) != nil {
		t.Errorf("after uninstall: %+v", ps)
	}
	for _, err := range []error{b.UninstallPlugin(psalms), b.SetPluginEnabled(psalms, true, nil), b.SetPluginEnabled(psalms, false, nil)} {
		wantCode(t, "not installed", err, bridge.ErrValidationFailed, "not installed")
	}
}

func TestPlugins_BadPackages(t *testing.T) {
	b := pluginBridge(t, nil)
	good := pluginPackage(t, "1.0.0", "free")
	raw, err := os.ReadFile(good)
	if err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(t.TempDir(), "bad"+plugins.PackageExt)
	if err := os.WriteFile(bad, bytes.Replace(raw, []byte("assets/a.txt"), []byte("../ets/a.txt"), -1), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = b.InstallLocalPlugin(bad)
	if be := wantCode(t, "an entry outside", err, bridge.ErrPluginSignature, ""); strings.Contains(be.Message, filepath.Dir(bad)) {
		t.Errorf("the message has the path: %s", be.Message)
	}
	for _, p := range []string{"", "x.luzplugin", filepath.Join(t.TempDir(), "none.luzplugin"), filepath.Join(t.TempDir(), "a.zip")} {
		_, err := b.InstallLocalPlugin(p)
		wantCode(t, p, err, bridge.ErrValidationFailed, "not a plugin package")
	}

	nobody, err := plugins.NewRegistry(t.TempDir(), trustNone{})
	if err != nil {
		t.Fatal(err)
	}
	b = pluginBridge(t, func(d *bridge.PluginAndWindowDeps) { d.Plugins = nobody })
	_, err = b.InstallLocalPlugin(good)
	wantCode(t, "unknown publisher", err, bridge.ErrPluginSignature, "")
}

type trustNone struct{}

func (trustNone) PublicKey(string) (ed25519.PublicKey, bool) { return nil, false }

func TestPlugins_Interactive(t *testing.T) {
	var path string
	var pickErr error
	b := pluginBridge(t, func(d *bridge.PluginAndWindowDeps) {
		d.PickPackage = func(string) (string, error) { return path, pickErr }
	})
	if info, err := b.InstallLocalPluginInteractive(); info != nil || err != nil {
		t.Errorf("cancelled: %v, %v", info, err)
	}
	path = pluginPackage(t, "1.0.0", "free")
	if info, err := b.InstallLocalPluginInteractive(); err != nil || info.ID != psalms {
		t.Errorf("chosen: %v, %v", info, err)
	}
	pickErr = io.ErrUnexpectedEOF
	_, err := b.InstallLocalPluginInteractive()
	wantCode(t, "dialog error", err, bridge.ErrInternal, "")
	_, err = pluginBridge(t, nil).InstallLocalPluginInteractive()
	wantCode(t, "no dialog", err, bridge.ErrInternal, "")
}

func TestPlugins_Licenses(t *testing.T) {
	lic := &fakeLicenses{}
	b := pluginBridge(t, func(d *bridge.PluginAndWindowDeps) { d.Licenses = lic })
	_, err := b.ActivatePluginLicense(psalms, "t")
	wantCode(t, "not installed", err, bridge.ErrValidationFailed, "not installed")
	pkg := pluginPackage(t, "1.0.0", "paid")
	if _, err := b.InstallLocalPlugin(pkg); err != nil {
		t.Fatal(err)
	}
	wantCode(t, "no license", b.SetPluginEnabled(psalms, true, nil), bridge.ErrLicenseRequired, "")
	lic.err, lic.why = plugins.ErrLicenseRequired, "no license"
	_, err = b.ActivatePluginLicense(psalms, "t")
	wantCode(t, "bad token", err, bridge.ErrLicenseRequired, "")
	lic.err, lic.why = errors.New("dial 10.0.0.1"), "the license could not be validated"
	_, err = b.ActivatePluginLicense(psalms, "t")
	wantCode(t, "no answer", err, bridge.ErrValidationFailed, lic.why)
	lic.err, lic.why = nil, ""
	if st, err := b.ActivatePluginLicense(psalms, "t"); err != nil || !st.Licensed {
		t.Fatalf("activate = %+v, %v", st, err)
	}
	if err := b.SetPluginEnabled(psalms, true, nil); err != nil || schemaKeys(t, b) == nil {
		t.Errorf("licensed: %v", err)
	}
	lic.valid = false // it ended
	if _, ok := bridge.PluginFiles(b)(psalms); ok || schemaKeys(t, b) != nil {
		t.Error("the plugin is active with no license")
	}

	b = pluginBridge(t, nil) // cannot check any
	if _, err := b.InstallLocalPlugin(pkg); err != nil {
		t.Fatal(err)
	}
	wantCode(t, "no manager", b.SetPluginEnabled(psalms, true, nil), bridge.ErrLicenseRequired, "")
	_, err = b.ActivatePluginLicense(psalms, "t")
	wantCode(t, "no manager", err, bridge.ErrValidationFailed, "cannot check licenses")
}

func TestPlugins_Marketplace(t *testing.T) {
	m := &fakeMarket{file: pluginPackage(t, "1.0.0", "free")}
	b := pluginBridge(t, func(d *bridge.PluginAndWindowDeps) { d.Marketplace = m })
	if p, err := b.SearchMarketplace("psalm", 2); err != nil || p.Page != 2 || p.Items[0].Name != "psalm" {
		t.Errorf("search = %+v, %v", p, err)
	}
	if info, err := b.InstallFromMarketplace(psalms, "1.0.0"); err != nil || info.Source != "fake" || m.ref != psalms+"@1.0.0" {
		t.Errorf("install = %+v, %v, ref %q", info, err, m.ref)
	}
	for e, text := range map[error]string{
		marketplace.ErrUnavailable: "does not answer", marketplace.ErrNotFound: "does not have", marketplace.ErrBadResponse: "unexpected",
	} {
		m.err = e
		_, err := b.SearchMarketplace("q", 1)
		wantCode(t, "search", err, bridge.ErrValidationFailed, text)
		_, err = b.InstallFromMarketplace(psalms, "1.0.0")
		wantCode(t, "install", err, bridge.ErrValidationFailed, text)
	}
	b = pluginBridge(t, nil)
	_, err := b.SearchMarketplace("q", 1)
	wantCode(t, "none", err, bridge.ErrValidationFailed, "no marketplace")
	_, err = b.InstallFromMarketplace(psalms, "1.0.0")
	wantCode(t, "none", err, bridge.ErrValidationFailed, "no marketplace")
}

func TestPlugins_NotAvailable(t *testing.T) {
	b := pluginBridge(t, func(d *bridge.PluginAndWindowDeps) { d.Plugins, d.Marketplace = nil, &fakeMarket{} })
	if ps, err := b.ListInstalledPlugins(); err != nil || ps == nil || len(ps) != 0 || schemaKeys(t, b) != nil {
		t.Errorf("list = %v, %v", ps, err)
	}
	_, e1 := b.InstallLocalPlugin("/x.luzplugin")
	_, e2 := b.InstallLocalPluginInteractive()
	_, e3 := b.InstallFromMarketplace(psalms, "1.0.0")
	_, e4 := b.ActivatePluginLicense(psalms, "t")
	for _, err := range []error{e1, e2, e3, e4, b.SetPluginEnabled(psalms, true, nil), b.UninstallPlugin(psalms)} {
		wantCode(t, "no registry", err, bridge.ErrValidationFailed, "plugins are not available")
	}
}
