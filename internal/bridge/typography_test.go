package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/benyallan/luz-writer/internal/compiler/engines"
	"github.com/benyallan/luz-writer/internal/compiler/solver"
	"github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/events"
	wsvc "github.com/benyallan/luz-writer/internal/workspace"
)

type fakeProbe struct{ statuses []engines.EngineStatus }

func (p fakeProbe) ProbeAll(context.Context) []engines.EngineStatus { return p.statuses }
func (p fakeProbe) Refresh(context.Context) []engines.EngineStatus  { return p.statuses }

// recorder collects the project:manifest-updated events a hub publishes.
type recorder struct {
	mu   sync.Mutex
	envs []events.Envelope
}

func (r *recorder) got() []events.Envelope {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.envs)
}

const pluginNS = "com.example.typo"

// pluginToggle is a valid plugin option, active by default.
func pluginToggle(name string, requires ...string) solver.PreambleOption {
	return solver.PreambleOption{
		ID:           pluginNS + "." + name,
		Namespace:    pluginNS,
		Category:     "domain",
		Label:        name,
		Control:      solver.ControlToggle,
		DefaultValue: true,
		Weight:       550,
		Requires:     requires,
		EmitByEngine: map[string]string{"*": `\usepackage{` + name + `}`},
	}
}

func withPlugins(opts ...solver.PreambleOption) CatalogProvider {
	return func() []solver.PreambleOption {
		out := CoreCatalog()
		for _, o := range opts {
			o.Requires = slices.Clone(o.Requires)
			out = append(out, o)
		}
		return out
	}
}

type fixture struct {
	b   *TypographyBridge
	ws  *wsvc.Service
	dir string
	rec *recorder
}

// newFixture returns a bridge over a real workspace service with a freshly created project
// (open=true) or no project open.
func newFixture(t *testing.T, open bool, catalog CatalogProvider) *fixture {
	t.Helper()
	ws := wsvc.NewService(nil, nil)
	dir := filepath.Join(t.TempDir(), "book")
	t.Cleanup(func() { _ = ws.Close() }) // after TempDir, so it runs first: Windows keeps a folder in use
	if open {
		if _, err := ws.Create(dir, "Book", ""); err != nil {
			t.Fatalf("Create: %v", err)
		}
	}
	hub := events.NewHub()
	rec := &recorder{}
	hub.Subscribe(events.TopicProjectManifestUpdated, func(e events.Envelope) {
		rec.mu.Lock()
		defer rec.mu.Unlock()
		rec.envs = append(rec.envs, e)
	})
	b, err := NewTypographyBridge(TypographyDeps{
		Workspace: ws,
		Events:    hub,
		Probe:     fakeProbe{},
		Catalog:   catalog,
	})
	if err != nil {
		t.Fatalf("NewTypographyBridge: %v", err)
	}
	return &fixture{b: b, ws: ws, dir: dir, rec: rec}
}

func wantCode(t *testing.T, err error, code ErrorCode) *BridgeError {
	t.Helper()
	var be *BridgeError
	if !errors.As(err, &be) {
		t.Fatalf("err = %v (%T), want *BridgeError %s", err, err, code)
	}
	if be.Code != code {
		t.Fatalf("code = %s (%q), want %s", be.Code, be.Message, code)
	}
	return be
}

func TestTypographyBridge_BoundMethodsMatchContract(t *testing.T) {
	t.Parallel()
	typ := reflect.TypeFor[*TypographyBridge]()
	var got []string
	for m := range typ.Methods() {
		got = append(got, m.Name)
	}
	want := []string{"GetPreambleCatalog", "ListEngines", "RefreshEngines", "SaveEngineConfig", "SolvePreamble"}
	if !slices.Equal(got, want) {
		t.Fatalf("exported methods = %v, want exactly %v (06-ipc §TypographyBridge)", got, want)
	}

	sigs := map[string]any{
		"ListEngines":        (*TypographyBridge).ListEngines,
		"RefreshEngines":     (*TypographyBridge).RefreshEngines,
		"GetPreambleCatalog": (*TypographyBridge).GetPreambleCatalog,
		"SolvePreamble":      (*TypographyBridge).SolvePreamble,
		"SaveEngineConfig":   (*TypographyBridge).SaveEngineConfig,
	}
	wantSigs := map[string]reflect.Type{
		"ListEngines":        reflect.TypeOf(func(*TypographyBridge) ([]engines.EngineStatus, error) { return nil, nil }),
		"RefreshEngines":     reflect.TypeOf(func(*TypographyBridge) ([]engines.EngineStatus, error) { return nil, nil }),
		"GetPreambleCatalog": reflect.TypeOf(func(*TypographyBridge) ([]solver.PreambleOption, error) { return nil, nil }),
		"SolvePreamble":      reflect.TypeOf(func(*TypographyBridge, string, map[string]any) (*solver.SolveResult, error) { return nil, nil }),
		"SaveEngineConfig":   reflect.TypeOf(func(*TypographyBridge, workspace.EngineConfiguration) error { return nil }),
	}
	for name, fn := range sigs {
		if got := reflect.TypeOf(fn); got != wantSigs[name] {
			t.Errorf("%s has type %v, want %v", name, got, wantSigs[name])
		}
	}
}

func TestNewTypographyBridge_RequiresDeps(t *testing.T) {
	t.Parallel()
	ws := wsvc.NewService(nil, nil)
	full := TypographyDeps{Workspace: ws, Events: events.NewHub(), Probe: fakeProbe{}}
	for name, edit := range map[string]func(*TypographyDeps){
		"workspace": func(d *TypographyDeps) { d.Workspace = nil },
		"events":    func(d *TypographyDeps) { d.Events = nil },
		"probe":     func(d *TypographyDeps) { d.Probe = nil },
	} {
		d := full
		edit(&d)
		if b, err := NewTypographyBridge(d); err == nil || b != nil {
			t.Errorf("missing %s: got (%v, %v), want an error", name, b, err)
		}
	}
	if _, err := NewTypographyBridge(full); err != nil {
		t.Fatalf("full deps: %v", err)
	}
}

func TestListEngines(t *testing.T) {
	t.Parallel()
	statuses := []engines.EngineStatus{
		{EngineID: "lualatex", DisplayName: "LuaLaTeX", IsDefault: true, Available: true, BinaryPath: "/x/lualatex", Version: "1.0", Capabilities: []string{"lua_scripting"}},
		{EngineID: "xelatex", DisplayName: "XeLaTeX", Capabilities: []string{}},
	}
	b, err := NewTypographyBridge(TypographyDeps{Workspace: wsvc.NewService(nil, nil), Events: events.NewHub(), Probe: fakeProbe{statuses}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := b.ListEngines()
	if err != nil || !reflect.DeepEqual(got, statuses) {
		t.Fatalf("ListEngines = %+v, %v", got, err)
	}

	empty, _ := NewTypographyBridge(TypographyDeps{Workspace: wsvc.NewService(nil, nil), Events: events.NewHub(), Probe: fakeProbe{}})
	got, err = empty.ListEngines()
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("ListEngines with no statuses = %#v, %v; want an empty non-nil slice", got, err)
	}
	data, _ := json.Marshal(got)
	if string(data) != "[]" {
		t.Fatalf("JSON = %s, want []", data)
	}
}

// installRunner finds the engines only once they are "installed".
type installRunner struct {
	failingRunner
	dir       string
	installed atomic.Bool
}

func (r *installRunner) LookPath(name string) (string, error) {
	if !r.installed.Load() {
		return r.failingRunner.LookPath(name)
	}
	return filepath.Join(r.dir, name), nil
}

// LW-189: TeX installed while the app runs shows up after RefreshEngines, and only then.
func TestRefreshEngines(t *testing.T) {
	t.Parallel()
	r := &installRunner{dir: t.TempDir()}
	b, err := NewTypographyBridge(TypographyDeps{Workspace: wsvc.NewService(nil, nil), Events: events.NewHub(), Probe: engines.NewEngineProbe(r)})
	if err != nil {
		t.Fatal(err)
	}
	found := func(call func() ([]engines.EngineStatus, error)) bool {
		t.Helper()
		st, err := call()
		if err != nil || len(st) != len(engines.DefaultRegistry().All()) {
			t.Fatalf("statuses = %+v, %v", st, err)
		}
		return st[0].BinaryPath != ""
	}
	if found(b.ListEngines) {
		t.Fatal("setup: an engine was found before it was installed")
	}
	r.installed.Store(true)
	if found(b.ListEngines) {
		t.Error("ListEngines probed again; it must return the cached result")
	}
	if !found(b.RefreshEngines) {
		t.Error("RefreshEngines did not find the installed engine")
	}
	if !found(b.ListEngines) {
		t.Error("ListEngines does not return the refreshed result")
	}

	empty, _ := NewTypographyBridge(TypographyDeps{Workspace: wsvc.NewService(nil, nil), Events: events.NewHub(), Probe: fakeProbe{}})
	if got, err := empty.RefreshEngines(); err != nil || got == nil {
		t.Errorf("RefreshEngines with no statuses = %#v, %v; want an empty non-nil slice", got, err)
	}
}

func TestListEngines_RealProbeOverDefaultRegistry(t *testing.T) {
	t.Parallel()
	// A runner that fails every call: every engine is reported, none available.
	probe := engines.NewEngineProbe(failingRunner{})
	b, err := NewTypographyBridge(TypographyDeps{Workspace: wsvc.NewService(nil, nil), Events: events.NewHub(), Probe: probe})
	if err != nil {
		t.Fatal(err)
	}
	got, err := b.ListEngines()
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, s := range got {
		ids = append(ids, s.EngineID)
	}
	var want []string
	for _, e := range engines.DefaultRegistry().All() {
		want = append(want, e.ID)
	}
	if !slices.Equal(ids, want) {
		t.Fatalf("engine ids = %v, want %v", ids, want)
	}
}

type failingRunner struct{}

func (failingRunner) LookPath(string) (string, error) { return "", errors.New("not found in tests") }

func (failingRunner) Run(context.Context, string, string, ...string) ([]byte, []byte, error) {
	return nil, nil, errors.New("not run in tests")
}

func TestGetPreambleCatalog_DefaultsToCore(t *testing.T) {
	t.Parallel()
	f := newFixture(t, false, nil)
	got, err := f.b.GetPreambleCatalog()
	if err != nil {
		t.Fatal(err)
	}
	cat := solver.NewCatalog()
	if err := cat.Register(append(solver.CoreOptionsA(), solver.CoreOptionsB()...)...); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, cat.All()) {
		t.Fatal("default catalog differs from the core options sorted by (weight, id)")
	}
	for _, o := range got {
		if o.Namespace != "core" {
			t.Errorf("default catalog holds non-core option %q", o.ID)
		}
	}
}

func TestGetPreambleCatalog_IncludesInjectedPluginOptions(t *testing.T) {
	t.Parallel()
	f := newFixture(t, false, withPlugins(pluginToggle("alpha")))
	got, err := f.b.GetPreambleCatalog()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(CoreCatalog())+1 {
		t.Fatalf("catalog has %d options, want core + 1", len(got))
	}
	i := slices.IndexFunc(got, func(o solver.PreambleOption) bool { return o.ID == pluginNS+".alpha" })
	if i < 0 {
		t.Fatal("plugin option missing from the catalog")
	}
	// Sorted by (Weight, ID).
	if !slices.IsSortedFunc(got, func(a, b solver.PreambleOption) int {
		if a.Weight != b.Weight {
			return a.Weight - b.Weight
		}
		return strings.Compare(a.ID, b.ID)
	}) {
		t.Fatal("catalog is not sorted by (weight, id)")
	}

	// The DTO carries the 03-solver JSON tags.
	data, err := json.Marshal(got[i])
	if err != nil {
		t.Fatal(err)
	}
	var keys map[string]any
	_ = json.Unmarshal(data, &keys)
	for _, k := range []string{"id", "namespace", "category", "label", "control", "defaultValue", "weight", "emitByEngine"} {
		if _, ok := keys[k]; !ok {
			t.Errorf("JSON of PreambleOption lacks %q: %s", k, data)
		}
	}
}

func TestGetPreambleCatalog_InvalidProviderIsInternal(t *testing.T) {
	t.Parallel()
	dup := pluginToggle("dup")
	f := newFixture(t, false, withPlugins(dup, dup))
	_, err := f.b.GetPreambleCatalog()
	wantCode(t, err, ErrInternal)
}

func TestSolvePreamble(t *testing.T) {
	t.Parallel()
	f := newFixture(t, false, withPlugins(pluginToggle("alpha")))

	t.Run("default engine", func(t *testing.T) {
		res, err := f.b.SolvePreamble("", nil)
		if err != nil {
			t.Fatal(err)
		}
		if res.EngineID != engines.DefaultRegistry().Default().ID {
			t.Errorf("engineId = %q", res.EngineID)
		}
		if !strings.Contains(res.PreambleTex, `\usepackage{alpha}`) {
			t.Errorf("plugin option not rendered:\n%s", res.PreambleTex)
		}
		if !slices.Contains(res.OrderedIDs, pluginNS+".alpha") {
			t.Errorf("orderedIds = %v", res.OrderedIDs)
		}
	})

	t.Run("engine filter", func(t *testing.T) {
		res, err := f.b.SolvePreamble("xelatex", map[string]any{"core.babel": "english"})
		if err != nil {
			t.Fatal(err)
		}
		for _, o := range res.Options {
			if o.ID == solver.CoreLegacyEncodingID && !o.DisabledByEngine {
				t.Error("core.legacy_encoding is not disabled on xelatex")
			}
		}
		if res.EngineID != "xelatex" {
			t.Errorf("engineId = %q", res.EngineID)
		}
	})

	t.Run("invalid value is an issue, not an error", func(t *testing.T) {
		res, err := f.b.SolvePreamble("lualatex", map[string]any{"core.babel": 42})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(res.Issues, func(i solver.ValidationIssue) bool { return i.Code == solver.IssueInvalidValue }) {
			t.Errorf("issues = %+v, want an INVALID_VALUE warning", res.Issues)
		}
	})

	t.Run("unknown engine", func(t *testing.T) {
		res, err := f.b.SolvePreamble("context", nil)
		wantCode(t, err, ErrEngineNotFound)
		if res != nil {
			t.Errorf("result = %+v, want nil", res)
		}
	})

	t.Run("result JSON arrays", func(t *testing.T) {
		res, err := f.b.SolvePreamble("pdflatex", map[string]any{})
		if err != nil {
			t.Fatal(err)
		}
		data, _ := json.Marshal(res)
		for _, k := range []string{`"engineId":"pdflatex"`, `"options":[`, `"issues":[`, `"orderedIds":[`, `"preambleTex":`} {
			if !bytes.Contains(data, []byte(k)) {
				t.Errorf("SolveResult JSON lacks %s", k)
			}
		}
	})
}

func TestSolvePreamble_CycleIsCyclicDependencyWithNodes(t *testing.T) {
	t.Parallel()
	f := newFixture(t, false, withPlugins(pluginToggle("a", pluginNS+".b"), pluginToggle("b", pluginNS+".a")))
	_, err := f.b.SolvePreamble("", nil)
	be := wantCode(t, err, ErrCyclicDependency)
	want := map[string][]string{"nodes": {pluginNS + ".a", pluginNS + ".b"}}
	if !reflect.DeepEqual(be.Details, want) {
		t.Fatalf("details = %#v, want %#v", be.Details, want)
	}
}

func validConfig() workspace.EngineConfiguration {
	custom := "preambles/custom.tex"
	return workspace.EngineConfiguration{
		DefaultEngine: "xelatex",
		PreambleOptions: map[string]any{
			"core.babel":     "english",
			"core.microtype": false,
			"core.tocdepth":  float64(3),
			"core.main_font": "Libertinus Serif",
			"core.fancyhdr":  nil,
		},
		CustomPreambleFile: &custom,
	}
}

func TestSaveEngineConfig_PersistsAndPublishes(t *testing.T) {
	t.Parallel()
	f := newFixture(t, true, nil)
	cfg := validConfig()
	cfg.PreambleOptions[pluginNS+".disabled"] = "kept as is" // a plugin that is not active

	if err := f.b.SaveEngineConfig(cfg); err != nil {
		t.Fatalf("SaveEngineConfig: %v", err)
	}

	active, err := f.ws.Active()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(active.EngineConfig, cfg) {
		t.Fatalf("stored engineConfig = %+v, want %+v", active.EngineConfig, cfg)
	}

	data, err := os.ReadFile(filepath.Join(f.dir, "project.luz.json"))
	if err != nil {
		t.Fatal(err)
	}
	var onDisk workspace.ProjectManifest
	if err := json.Unmarshal(data, &onDisk); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(onDisk.EngineConfig, cfg) {
		t.Fatalf("engineConfig on disk = %+v", onDisk.EngineConfig)
	}

	envs := f.rec.got()
	if len(envs) != 1 {
		t.Fatalf("%d manifest-updated events, want 1", len(envs))
	}
	if envs[0].Topic != "project:manifest-updated" || envs[0].OriginWindowID != "" {
		t.Errorf("envelope = %+v", envs[0])
	}
	m, ok := envs[0].Payload.(*workspace.ProjectManifest)
	if !ok || !reflect.DeepEqual(m, active) {
		t.Fatalf("payload = %#v, want the saved manifest", envs[0].Payload)
	}
}

func TestSaveEngineConfig_NullCustomPreamble(t *testing.T) {
	t.Parallel()
	f := newFixture(t, true, nil)
	cfg := workspace.EngineConfiguration{DefaultEngine: "pdflatex", PreambleOptions: map[string]any{}}
	if err := f.b.SaveEngineConfig(cfg); err != nil {
		t.Fatalf("SaveEngineConfig: %v", err)
	}
	active, _ := f.ws.Active()
	if !reflect.DeepEqual(active.EngineConfig, cfg) {
		t.Fatalf("engineConfig = %+v", active.EngineConfig)
	}
}

func TestSaveEngineConfig_RejectsInvalidWithoutWriting(t *testing.T) {
	t.Parallel()
	str := func(s string) *string { return &s }
	tests := []struct {
		name    string
		catalog CatalogProvider
		edit    func(*workspace.EngineConfiguration)
		field   string
	}{
		{"unknown engine", nil, func(c *workspace.EngineConfiguration) { c.DefaultEngine = "context" }, "defaultEngine"},
		{"empty engine", nil, func(c *workspace.EngineConfiguration) { c.DefaultEngine = "" }, "defaultEngine"},
		{"select value not a choice", nil, func(c *workspace.EngineConfiguration) { c.PreambleOptions["core.babel"] = "klingon" }, "preambleOptions.core.babel"},
		{"toggle value not a bool", nil, func(c *workspace.EngineConfiguration) { c.PreambleOptions["core.microtype"] = "yes" }, "preambleOptions.core.microtype"},
		{"stored level outside the choices", nil, func(c *workspace.EngineConfiguration) { c.PreambleOptions["core.tocdepth"] = 2.5 }, "preambleOptions.core.tocdepth"},
		{"hidden option", nil, func(c *workspace.EngineConfiguration) { c.PreambleOptions[solver.CoreGeometryID] = "a4paper" }, "preambleOptions.core.geometry"},
		{"unknown core option", nil, func(c *workspace.EngineConfiguration) { c.PreambleOptions["core.nope"] = true }, "preambleOptions.core.nope"},
		{"cycle", withPlugins(pluginToggle("a", pluginNS+".b"), pluginToggle("b", pluginNS+".a")), func(*workspace.EngineConfiguration) {}, "preambleOptions"},
		{"custom file traversal", nil, func(c *workspace.EngineConfiguration) { c.CustomPreambleFile = str("../outside.tex") }, "customPreambleFile"},
		{"custom file absolute", nil, func(c *workspace.EngineConfiguration) { c.CustomPreambleFile = str("/etc/preamble.tex") }, "customPreambleFile"},
		{"custom file windows absolute", nil, func(c *workspace.EngineConfiguration) { c.CustomPreambleFile = str(`C:\preamble.tex`) }, "customPreambleFile"},
		{"custom file not .tex", nil, func(c *workspace.EngineConfiguration) { c.CustomPreambleFile = str("preambles/custom.sty") }, "customPreambleFile"},
		{"custom file bare extension", nil, func(c *workspace.EngineConfiguration) { c.CustomPreambleFile = str("preambles/.tex") }, "customPreambleFile"},
		{"custom file empty", nil, func(c *workspace.EngineConfiguration) { c.CustomPreambleFile = str("  ") }, "customPreambleFile"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, true, tc.catalog)
			path := filepath.Join(f.dir, "project.luz.json")
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			memBefore, _ := f.ws.Active()

			cfg := validConfig()
			tc.edit(&cfg)
			be := wantCode(t, f.b.SaveEngineConfig(cfg), ErrValidationFailed)

			problems, ok := be.Details.([]FieldProblem)
			if !ok || !slices.ContainsFunc(problems, func(p FieldProblem) bool { return p.Field == tc.field }) {
				t.Fatalf("details = %#v, want a problem on %q", be.Details, tc.field)
			}
			if strings.Contains(be.Message, f.dir) {
				t.Errorf("message leaks the project path: %q", be.Message)
			}
			after, _ := os.ReadFile(path)
			if !bytes.Equal(after, before) {
				t.Error("project.luz.json changed after a rejected save")
			}
			memAfter, _ := f.ws.Active()
			if !reflect.DeepEqual(memAfter, memBefore) {
				t.Error("in-memory manifest changed after a rejected save")
			}
			if n := len(f.rec.got()); n != 0 {
				t.Errorf("%d events published after a rejected save", n)
			}
		})
	}
}

func TestSaveEngineConfig_ReportsEveryProblemSorted(t *testing.T) {
	t.Parallel()
	f := newFixture(t, true, nil)
	bad := "x.txt"
	err := f.b.SaveEngineConfig(workspace.EngineConfiguration{
		DefaultEngine:      "nope",
		PreambleOptions:    map[string]any{"core.babel": 1, "core.microtype": "no"},
		CustomPreambleFile: &bad,
	})
	be := wantCode(t, err, ErrValidationFailed)
	var fields []string
	for _, p := range be.Details.([]FieldProblem) {
		fields = append(fields, p.Field)
	}
	want := []string{"customPreambleFile", "defaultEngine", "preambleOptions.core.babel", "preambleOptions.core.microtype"}
	if !slices.Equal(fields, want) {
		t.Fatalf("fields = %v, want %v", fields, want)
	}
}

func TestSaveEngineConfig_NoProjectOpen(t *testing.T) {
	t.Parallel()
	f := newFixture(t, false, nil)
	wantCode(t, f.b.SaveEngineConfig(validConfig()), ErrProjectNotOpen)
	if n := len(f.rec.got()); n != 0 {
		t.Errorf("%d events published", n)
	}
}

// failingStore is an open project whose save fails with a manifest validation error or an
// I/O error.
type failingStore struct{ err error }

func (failingStore) Root() (string, error)                       { return os.TempDir(), nil }
func (failingStore) Active() (*workspace.ProjectManifest, error) { return nil, os.ErrInvalid }
func (s failingStore) SaveEngineConfig(workspace.EngineConfiguration) (*workspace.ProjectManifest, error) {
	return nil, s.err
}

func TestSaveEngineConfig_StoreErrors(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		err  error
		code ErrorCode
	}{
		"manifest validation": {workspace.ValidationErrors{{Path: "engineConfig", Message: "bad"}}, ErrValidationFailed},
		"io":                  {errors.New("disk full at /home/someone/book"), ErrInternal},
		"closed meanwhile":    {wsvc.ErrProjectNotOpen, ErrProjectNotOpen},
	} {
		hub := events.NewHub()
		published := 0
		hub.Subscribe(events.TopicProjectManifestUpdated, func(events.Envelope) { published++ })
		b, err := NewTypographyBridge(TypographyDeps{Workspace: failingStore{tc.err}, Events: hub, Probe: fakeProbe{}})
		if err != nil {
			t.Fatal(err)
		}
		cfg := validConfig()
		cfg.CustomPreambleFile = nil
		be := wantCode(t, b.SaveEngineConfig(cfg), tc.code)
		if strings.Contains(be.Message, "/home/") {
			t.Errorf("%s: message leaks a path: %q", name, be.Message)
		}
		if published != 0 {
			t.Errorf("%s: event published after a failed save", name)
		}
	}
}

// ctxProbe records the context ListEngines hands to the probe.
type ctxProbe struct{ got context.Context }

func (p *ctxProbe) ProbeAll(ctx context.Context) []engines.EngineStatus {
	p.got = ctx
	return nil
}

func (p *ctxProbe) Refresh(ctx context.Context) []engines.EngineStatus { return p.ProbeAll(ctx) }

func TestTypographyBridge_ListEnginesUsesAppContext(t *testing.T) {
	t.Parallel()
	type key struct{}
	ctx := context.WithValue(context.Background(), key{}, "app")
	for name, tc := range map[string]struct {
		dep  context.Context
		want context.Context
	}{
		"given":   {ctx, ctx},
		"default": {nil, context.Background()},
	} {
		t.Run(name, func(t *testing.T) {
			probe := &ctxProbe{}
			b, err := NewTypographyBridge(TypographyDeps{
				Workspace: wsvc.NewService(nil, nil), Events: events.NewHub(), Probe: probe, Context: tc.dep,
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := b.ListEngines(); err != nil {
				t.Fatal(err)
			}
			if probe.got != tc.want {
				t.Fatalf("probe got context %v, want %v", probe.got, tc.want)
			}
		})
	}
}

// LW-189: a custom preamble path that SafeJoin cannot resolve for another reason than a
// traversal (a path part that is a file, a symlink loop) is a field problem, not ERR_INTERNAL;
// an upper-case extension is refused (D-39 "ending in .tex", case-sensitive by decision).
func TestSaveEngineConfig_UnresolvableCustomPreambleIsAFieldProblem(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		setup func(t *testing.T, dir string)
		path  string
	}{
		{"part of the path is a file", func(t *testing.T, dir string) {
			if err := os.WriteFile(filepath.Join(dir, "existing.tex"), []byte("%"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, "existing.tex/x.tex"},
		{"symlink loop", func(t *testing.T, dir string) {
			if err := os.Symlink("loop", filepath.Join(dir, "loop")); err != nil {
				t.Skip("symlinks unavailable:", err)
			}
		}, "loop/x.tex"},
		{"the file itself is a symlink loop", func(t *testing.T, dir string) {
			if err := os.Symlink("self.tex", filepath.Join(dir, "self.tex")); err != nil {
				t.Skip("symlinks unavailable:", err)
			}
		}, "self.tex"},
		{"upper-case extension", func(*testing.T, string) {}, "preambles/custom.TEX"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, true, nil)
			tc.setup(t, f.dir)
			cfg := validConfig()
			p := tc.path
			cfg.CustomPreambleFile = &p
			be := wantCode(t, f.b.SaveEngineConfig(cfg), ErrValidationFailed)
			problems, ok := be.Details.([]FieldProblem)
			if !ok || !slices.ContainsFunc(problems, func(p FieldProblem) bool { return p.Field == "customPreambleFile" }) {
				t.Fatalf("details = %#v, want a customPreambleFile problem", be.Details)
			}
			if strings.Contains(be.Message, f.dir) || strings.Contains(fmt.Sprint(be.Details), f.dir) {
				t.Errorf("the project path leaks: %q %v", be.Message, be.Details)
			}
		})
	}
}

// LW-229: a SafeJoin failure that is not about the path itself (here: a folder of the path that
// cannot be read) is not the field's fault: it stays an internal error, with no path in it.
func TestSaveEngineConfig_UnreadablePreambleFolderIsInternal(t *testing.T) {
	t.Parallel()
	f := newFixture(t, true, nil)
	locked := filepath.Join(f.dir, "locked")
	if err := os.Mkdir(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	if _, err := os.ReadDir(locked); err == nil {
		t.Skip("permissions are not enforced here (root, or Windows)")
	}
	cfg := validConfig()
	p := "locked/inner/x.tex"
	cfg.CustomPreambleFile = &p
	be := wantCode(t, f.b.SaveEngineConfig(cfg), ErrInternal)
	if strings.Contains(be.Message, f.dir) {
		t.Errorf("the project path leaks: %q", be.Message)
	}
}

// D-43: the preview uses the open project's language, like the export does.
func TestSolvePreamble_ProjectLanguage(t *testing.T) {
	t.Parallel()
	ws := wsvc.NewService(nil, nil)
	dir := filepath.Join(t.TempDir(), "book")
	t.Cleanup(func() { _ = ws.Close() }) // after TempDir, so it runs first
	b, err := NewTypographyBridge(TypographyDeps{Workspace: ws, Events: events.NewHub(), Probe: fakeProbe{}})
	if err != nil {
		t.Fatal(err)
	}
	babel := func() string {
		t.Helper()
		res, err := b.SolvePreamble("", nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, o := range res.Options {
			if o.ID == solver.CoreBabelID {
				v, _ := o.Value.(string)
				return v
			}
		}
		return ""
	}
	if got := babel(); got != "brazilian" {
		t.Errorf("no project: babel = %q, want the catalog default", got)
	}
	if _, err := ws.Create(dir, "Book", "en"); err != nil {
		t.Fatal(err)
	}
	if got := babel(); got != "english" {
		t.Errorf("English project: babel = %q, want english", got)
	}
}
