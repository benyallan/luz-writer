package engines

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeRunner is a CommandRunner that never starts a process. paths maps a
// program name to what LookPath returns (missing => not found); runs maps an
// absolute path to the result of running it.
type fakeRunner struct {
	paths map[string]string
	runs  map[string]fakeRun
	// block, if set, makes Run wait until ctx is done.
	block bool
	// delay, if set, makes Run sleep first so concurrent callers overlap.
	delay time.Duration

	mu        sync.Mutex
	opts      []RunOptions // one per RunWith call
	runCalls  map[string]int
	args      [][]string
	deadlines []time.Duration
	lookups   atomic.Int64
}

type fakeRun struct {
	stdout, stderr string
	err            error
	panics         bool
}

func (f *fakeRunner) LookPath(name string) (string, error) {
	f.lookups.Add(1)
	if p, ok := f.paths[name]; ok {
		return p, nil
	}
	return "", errors.New("executable file not found in $PATH")
}

func (f *fakeRunner) Run(ctx context.Context, dir, name string, args ...string) ([]byte, []byte, error) {
	f.mu.Lock()
	if f.runCalls == nil {
		f.runCalls = map[string]int{}
	}
	f.runCalls[name]++
	f.args = append(f.args, append([]string{name}, args...))
	if dl, ok := ctx.Deadline(); ok {
		f.deadlines = append(f.deadlines, time.Until(dl))
	}
	r := f.runs[name]
	f.mu.Unlock()

	if f.block {
		<-ctx.Done()
		return nil, nil, ctx.Err()
	}
	if f.delay > 0 {
		time.Sleep(f.delay)
	}
	if r.panics {
		panic("runner exploded")
	}
	return []byte(r.stdout), []byte(r.stderr), r.err
}

// RunWith records opts and then behaves like Run. While it runs, the probe's
// working directory must exist.
func (f *fakeRunner) RunWith(ctx context.Context, opts RunOptions, name string, args ...string) ([]byte, []byte, error) {
	f.mu.Lock()
	f.opts = append(f.opts, opts)
	f.mu.Unlock()
	if info, err := os.Stat(opts.Dir); err != nil || !info.IsDir() {
		return nil, nil, errors.New("probe working directory missing")
	}
	return f.Run(ctx, opts.Dir, name, args...)
}

// plainRunner is a CommandRunner with no RunWith: it cannot pass an
// explicit environment.
type plainRunner struct{ f *fakeRunner }

func (p plainRunner) LookPath(name string) (string, error) { return p.f.LookPath(name) }
func (p plainRunner) Run(ctx context.Context, dir, name string, args ...string) ([]byte, []byte, error) {
	return p.f.Run(ctx, dir, name, args...)
}

func (f *fakeRunner) totalRuns() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.runCalls {
		n += c
	}
	return n
}

func (f *fakeRunner) runsOf(name string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.runCalls[name]
}

// absPath gives the absolute path p ("/a/b") the form of this OS.
func absPath(p string) string {
	if runtime.GOOS == "windows" {
		return "C:" + filepath.FromSlash(p)
	}
	return p
}

var (
	luaPath = absPath("/usr/bin/lualatex")
	xePath  = absPath("/usr/bin/xelatex")
	pdfPath = absPath("/usr/bin/pdflatex")
)

// allFound returns a runner where every engine is installed and works.
func allFound() *fakeRunner {
	return &fakeRunner{
		paths: map[string]string{"lualatex": luaPath, "xelatex": xePath, "pdflatex": pdfPath},
		runs: map[string]fakeRun{
			luaPath: {stdout: "This is LuaHBTeX, Version 1.17.0 (TeX Live 2023)\nmore\n"},
			xePath:  {stdout: "XeTeX 3.141592653-2.6-0.999995 (TeX Live 2023)\n"},
			pdfPath: {stdout: "pdfTeX 3.141592653-2.6-1.40.25 (TeX Live 2023)\n"},
		},
	}
}

func byID(t *testing.T, sts []EngineStatus, id string) EngineStatus {
	t.Helper()
	for _, s := range sts {
		if s.EngineID == id {
			return s
		}
	}
	t.Fatalf("engine %q missing from %+v", id, sts)
	return EngineStatus{}
}

func ids(sts []EngineStatus) []string {
	out := make([]string, len(sts))
	for i, s := range sts {
		out[i] = s.EngineID
	}
	return out
}

func TestEngineProbe_MixedResults_OneFailureDoesNotAffectOthers(t *testing.T) {
	t.Parallel()
	f := &fakeRunner{
		paths: map[string]string{"lualatex": luaPath, "pdflatex": pdfPath}, // xelatex missing
		runs: map[string]fakeRun{
			luaPath: {stdout: "  This is LuaHBTeX, Version 1.17.0 (TeX Live 2023)  \r\nRestricted \\write18 enabled.\n"},
			pdfPath: {err: errors.New("exit status 1"), stdout: "pdfTeX 3.14\n"},
		},
	}
	got := NewEngineProbe(f).ProbeAll(context.Background())

	if want := []string{"lualatex", "xelatex", "pdflatex"}; !slices.Equal(ids(got), want) {
		t.Fatalf("order = %v, want %v", ids(got), want)
	}

	lua := byID(t, got, "lualatex")
	if !lua.Available || lua.BinaryPath != luaPath || lua.Version != "This is LuaHBTeX, Version 1.17.0 (TeX Live 2023)" {
		t.Errorf("lualatex = %+v", lua)
	}
	if !lua.IsDefault || lua.DisplayName != "LuaLaTeX" || len(lua.Capabilities) != 6 {
		t.Errorf("lualatex registry fields = %+v", lua)
	}

	xe := byID(t, got, "xelatex")
	if xe.Available || xe.BinaryPath != "" || xe.Version != "" {
		t.Errorf("xelatex (missing) = %+v, want unavailable with no path", xe)
	}
	if want := []string{"opentype_fonts", "margin_protrusion", "native_utf8", "bidi_rtl"}; !slices.Equal(xe.Capabilities, want) {
		t.Errorf("xelatex caps = %v, want %v", xe.Capabilities, want)
	}

	pdf := byID(t, got, "pdflatex")
	if pdf.Available || pdf.Version != "" {
		t.Errorf("pdflatex (--version error) = %+v, want unavailable", pdf)
	}
	if pdf.BinaryPath != pdfPath {
		t.Errorf("pdflatex BinaryPath = %q, want %q (found but broken)", pdf.BinaryPath, pdfPath)
	}
}

func TestEngineProbe_RunsOnlyVersionWithAbsolutePath(t *testing.T) {
	t.Parallel()
	f := allFound()
	NewEngineProbe(f).ProbeAll(context.Background())
	if len(f.args) != 3 {
		t.Fatalf("runs = %v, want 3", f.args)
	}
	for _, a := range f.args {
		if len(a) != 2 || a[1] != "--version" || !filepath.IsAbs(a[0]) {
			t.Errorf("run %v: want [<abs path> --version]", a)
		}
	}
}

func TestEngineProbe_VersionParsing(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name           string
		stdout, stderr string
		want           string
	}{
		{"first line trimmed", "  v1.0  \nline2\n", "", "v1.0"},
		{"crlf", "v2\r\nx", "", "v2"},
		{"leading blank lines", "\n\n  v3\n", "", "v3"},
		{"no newline", "v4", "", "v4"},
		{"empty stdout falls back to stderr", "", "v5 on stderr\n", "v5 on stderr"},
		{"no output at all", "", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := allFound()
			f.runs[luaPath] = fakeRun{stdout: tc.stdout, stderr: tc.stderr}
			lua := byID(t, NewEngineProbe(f).ProbeAll(context.Background()), "lualatex")
			if !lua.Available || lua.Version != tc.want {
				t.Errorf("got %+v, want available with version %q", lua, tc.want)
			}
		})
	}
}

func TestEngineProbe_ProbeAllIsCached_RefreshReruns(t *testing.T) {
	t.Parallel()
	f := allFound()
	p := NewEngineProbe(f)
	ctx := context.Background()

	first := p.ProbeAll(ctx)
	second := p.ProbeAll(ctx)
	if got := f.totalRuns(); got != 3 {
		t.Fatalf("runs after 2 ProbeAll = %d, want 3 (one per engine)", got)
	}
	if f.runsOf(luaPath) != 1 {
		t.Fatalf("lualatex runs = %d, want 1", f.runsOf(luaPath))
	}
	if !slices.EqualFunc(first, second, statusEqual) {
		t.Fatalf("cached result differs:\n%+v\n%+v", first, second)
	}

	// Engine gets upgraded; only Refresh sees it.
	f.mu.Lock()
	f.runs[luaPath] = fakeRun{stdout: "LuaHBTeX 2.0\n"}
	f.mu.Unlock()
	if v := byID(t, p.ProbeAll(ctx), "lualatex").Version; v == "LuaHBTeX 2.0" {
		t.Fatalf("ProbeAll bypassed the cache")
	}
	if v := byID(t, p.Refresh(ctx), "lualatex").Version; v != "LuaHBTeX 2.0" {
		t.Fatalf("Refresh version = %q, want new version", v)
	}
	if f.runsOf(luaPath) != 2 {
		t.Fatalf("lualatex runs after Refresh = %d, want 2", f.runsOf(luaPath))
	}
	// Refresh updated the cache.
	if v := byID(t, p.ProbeAll(ctx), "lualatex").Version; v != "LuaHBTeX 2.0" {
		t.Fatalf("ProbeAll after Refresh = %q, want refreshed value", v)
	}
	if f.runsOf(luaPath) != 2 {
		t.Fatalf("ProbeAll after Refresh re-ran the probe")
	}
}

func TestEngineProbe_ConcurrentProbeAll_RunsOnce(t *testing.T) {
	t.Parallel()
	f := allFound()
	f.delay = 20 * time.Millisecond // make the 20 callers overlap the first run
	p := NewEngineProbe(f)

	const n = 20
	results := make([][]EngineStatus, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range n {
		wg.Go(func() {
			<-start
			results[i] = p.ProbeAll(context.Background())
		})
	}
	close(start)
	wg.Wait()

	if got := f.totalRuns(); got != 3 {
		t.Fatalf("runs for %d concurrent ProbeAll = %d, want 3 (single flight)", n, got)
	}
	for i, r := range results {
		if !slices.EqualFunc(r, results[0], statusEqual) {
			t.Errorf("result %d differs: %+v", i, r)
		}
		if !byID(t, r, "lualatex").Available {
			t.Errorf("result %d: lualatex unavailable", i)
		}
	}
}

func TestEngineProbe_RefreshDuringProbeAll_IsSafe(t *testing.T) {
	t.Parallel()
	f := allFound()
	f.delay = 5 * time.Millisecond
	p := NewEngineProbe(f)

	var wg sync.WaitGroup
	for i := range 40 {
		wg.Go(func() {
			var got []EngineStatus
			if i%4 == 0 {
				got = p.Refresh(context.Background())
			} else {
				got = p.ProbeAll(context.Background())
			}
			if want := []string{"lualatex", "xelatex", "pdflatex"}; !slices.Equal(ids(got), want) {
				t.Errorf("order = %v", ids(got))
			}
			for _, s := range got {
				if !s.Available {
					t.Errorf("%s unavailable", s.EngineID)
				}
				s.Capabilities = append(s.Capabilities[:0], "mutated")
			}
		})
	}
	wg.Wait()

	// Mutation by callers above never reached the cache.
	for _, s := range p.ProbeAll(context.Background()) {
		if slices.Contains(s.Capabilities, "mutated") {
			t.Fatalf("cache aliased by a caller: %+v", s)
		}
	}
}

func TestEngineProbe_ReturnedSlicesDoNotAliasCache(t *testing.T) {
	t.Parallel()
	p := NewEngineProbe(allFound())
	ctx := context.Background()

	a := p.ProbeAll(ctx)
	a[0].Capabilities[0] = "hacked"
	a[0].Capabilities = append(a[0].Capabilities, "extra")
	a[1].Available = false
	a[2] = EngineStatus{}

	b := p.ProbeAll(ctx)
	if b[0].Capabilities[0] != string(CapOpenTypeFonts) || len(b[0].Capabilities) != 6 {
		t.Errorf("lualatex caps changed through returned slice: %v", b[0].Capabilities)
	}
	if !b[1].Available || b[2].EngineID != "pdflatex" {
		t.Errorf("cache changed through returned slice: %+v", b)
	}
	// The registry is untouched too.
	if e, _ := DefaultRegistry().Get("lualatex"); e.Capabilities[0] != CapOpenTypeFonts {
		t.Errorf("registry changed: %v", e.Capabilities)
	}
}

func TestEngineProbe_Timeout(t *testing.T) {
	t.Parallel()
	f := allFound()
	f.block = true
	p := NewEngineProbe(f)
	p.timeout = 50 * time.Millisecond

	start := time.Now()
	got := p.ProbeAll(context.Background())
	if el := time.Since(start); el > 2*time.Second {
		t.Fatalf("ProbeAll took %v with a blocking runner; engines must be probed concurrently with a timeout", el)
	}
	for _, s := range got {
		if s.Available || s.Version != "" {
			t.Errorf("%s = %+v, want unavailable after timeout", s.EngineID, s)
		}
	}
}

func TestEngineProbe_DefaultTimeoutIsFiveSeconds(t *testing.T) {
	t.Parallel()
	f := allFound()
	NewEngineProbe(f).ProbeAll(context.Background())
	if len(f.deadlines) != 3 {
		t.Fatalf("deadlines = %v, want one per engine", f.deadlines)
	}
	for _, d := range f.deadlines {
		if d <= 4*time.Second || d > 5*time.Second {
			t.Errorf("per-engine deadline = %v, want ~5s", d)
		}
	}
}

func TestEngineProbe_CallerContextCancelled(t *testing.T) {
	t.Parallel()
	f := allFound()
	f.delay = 200 * time.Millisecond
	p := NewEngineProbe(f)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	got := p.ProbeAll(ctx)
	for _, s := range got {
		if s.Available {
			t.Errorf("%s available for a cancelled caller", s.EngineID)
		}
		if s.Capabilities == nil {
			t.Errorf("%s capabilities nil", s.EngineID)
		}
	}
	// The shared run was not cut short: a later caller gets the real result.
	if !byID(t, p.ProbeAll(context.Background()), "lualatex").Available {
		t.Fatal("cancelled caller poisoned the shared probe run")
	}
	if got := f.totalRuns(); got != 3 {
		t.Fatalf("runs = %d, want 3 (the second caller joined the first run)", got)
	}
}

func TestEngineProbe_RunnerPanicIsContained(t *testing.T) {
	t.Parallel()
	f := allFound()
	f.runs[xePath] = fakeRun{panics: true}
	got := NewEngineProbe(f).ProbeAll(context.Background())
	if byID(t, got, "xelatex").Available {
		t.Error("xelatex available although its runner panicked")
	}
	if !byID(t, got, "lualatex").Available || !byID(t, got, "pdflatex").Available {
		t.Errorf("a panic for xelatex affected other engines: %+v", got)
	}
}

func TestEngineProbe_RejectsRelativeLookPathResult(t *testing.T) {
	t.Parallel()
	f := allFound()
	f.paths["lualatex"] = "bin/lualatex"
	f.paths["xelatex"] = "./xelatex"
	got := NewEngineProbe(f).ProbeAll(context.Background())
	for _, id := range []string{"lualatex", "xelatex"} {
		if s := byID(t, got, id); s.Available || s.BinaryPath != "" {
			t.Errorf("%s = %+v, want a relative path refused", id, s)
		}
	}
	if f.runsOf("bin/lualatex") != 0 || f.runsOf("./xelatex") != 0 {
		t.Error("a relative binary was executed")
	}
	if !byID(t, got, "pdflatex").Available {
		t.Error("pdflatex affected")
	}
}

// writeExe creates dir/name with the given mode and returns its path.
func writeExe(t *testing.T, dir, name string, mode os.FileMode) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"), mode); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestEngineProbe_ExtraDirsSearchedBeforePATH(t *testing.T) {
	t.Parallel()
	portable := t.TempDir()
	second := t.TempDir()
	luaPortable := writeExe(t, portable, "lualatex", 0o755)
	xeSecond := writeExe(t, second, "xelatex", 0o755)

	f := allFound()
	f.runs[luaPortable] = fakeRun{stdout: "portable lua\n"}
	f.runs[xeSecond] = fakeRun{stdout: "portable xe\n"}

	got := NewEngineProbe(f, portable, second).ProbeAll(context.Background())
	if s := byID(t, got, "lualatex"); s.BinaryPath != luaPortable || s.Version != "portable lua" {
		t.Errorf("lualatex = %+v, want portable binary", s)
	}
	if s := byID(t, got, "xelatex"); s.BinaryPath != xeSecond || s.Version != "portable xe" {
		t.Errorf("xelatex = %+v, want binary from second extra dir", s)
	}
	if s := byID(t, got, "pdflatex"); s.BinaryPath != pdfPath {
		t.Errorf("pdflatex = %+v, want PATH fallback", s)
	}
}

func TestEngineProbe_ExtraDirsOnlyRegularExecutables(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("execute bits are not used on Windows")
	}
	dir := t.TempDir()
	writeExe(t, dir, "lualatex", 0o644) // not executable
	if err := os.Mkdir(filepath.Join(dir, "xelatex"), 0o755); err != nil {
		t.Fatal(err) // a directory, not a file
	}
	target := writeExe(t, t.TempDir(), "real-pdflatex", 0o755)
	if err := os.Symlink(target, filepath.Join(dir, "pdflatex")); err != nil {
		t.Fatal(err) // symlink to an executable: accepted (TinyTeX uses them)
	}

	f := allFound()
	link := filepath.Join(dir, "pdflatex")
	f.runs[link] = fakeRun{stdout: "linked pdftex\n"}
	got := NewEngineProbe(f, dir).ProbeAll(context.Background())

	if s := byID(t, got, "lualatex"); s.BinaryPath != luaPath {
		t.Errorf("non-executable file used: %+v", s)
	}
	if s := byID(t, got, "xelatex"); s.BinaryPath != xePath {
		t.Errorf("directory used as binary: %+v", s)
	}
	if s := byID(t, got, "pdflatex"); s.BinaryPath != link || s.Version != "linked pdftex" {
		t.Errorf("symlinked executable not used: %+v", s)
	}
}

func TestEngineProbe_RelativeExtraDirsIgnored(t *testing.T) {
	t.Parallel()
	p := NewEngineProbe(allFound(), "", ".", "bin", "relative/dir", absPath("/abs/dir/../dir"))
	if want := []string{absPath("/abs/dir")}; !slices.Equal(p.extraDirs, want) {
		t.Fatalf("extraDirs = %v, want %v", p.extraDirs, want)
	}
}

func TestEngineStatus_JSONShape(t *testing.T) {
	t.Parallel()
	f := &fakeRunner{} // nothing installed
	got := NewEngineProbe(f).ProbeAll(context.Background())
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var decoded []map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	for _, m := range decoded {
		if _, ok := m["capabilities"].([]any); !ok {
			t.Errorf("capabilities is %T (%v), want JSON array", m["capabilities"], m["capabilities"])
		}
		for _, k := range []string{"binaryPath", "version"} {
			if _, ok := m[k]; ok {
				t.Errorf("%s present for unavailable engine: %v", k, m)
			}
		}
		for _, k := range []string{"engineId", "displayName", "isDefault", "available"} {
			if _, ok := m[k]; !ok {
				t.Errorf("%s missing: %v", k, m)
			}
		}
	}

	// A zero-capability status still encodes an array, not null.
	b, _ := json.Marshal(baseStatus(Engine{ID: "x"}))
	if !strings.Contains(string(b), `"capabilities":[]`) {
		t.Errorf("zero caps encoded as %s", b)
	}

	full, _ := json.Marshal(byID(t, NewEngineProbe(allFound()).ProbeAll(context.Background()), "pdflatex"))
	path, _ := json.Marshal(pdfPath)
	want := `{"engineId":"pdflatex","displayName":"pdfLaTeX","isDefault":false,"available":true,` +
		`"binaryPath":` + string(path) + `,"version":"pdfTeX 3.141592653-2.6-1.40.25 (TeX Live 2023)",` +
		`"capabilities":["margin_protrusion","font_expansion"]}`
	if string(full) != want {
		t.Errorf("JSON =\n%s\nwant\n%s", full, want)
	}
}

func TestCappedBuffer_DropsOverflow(t *testing.T) {
	t.Parallel()
	b := &cappedBuffer{limit: 5}
	for _, s := range []string{"abc", "defg", "hij"} {
		if n, err := b.Write([]byte(s)); n != len(s) || err != nil {
			t.Fatalf("Write(%q) = %d, %v", s, n, err)
		}
	}
	if got := string(b.Bytes()); got != "abcde" {
		t.Fatalf("buffer = %q, want %q", got, "abcde")
	}
}

func TestExecRunner_RefusesRelativeNames(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"./lualatex", "bin/lualatex", "../x"} {
		_, _, err := ExecRunner{}.Run(context.Background(), "", name, "--version")
		if !errors.Is(err, ErrRelativePath) {
			t.Errorf("Run(%q) err = %v, want ErrRelativePath", name, err)
		}
	}
}

func statusEqual(a, b EngineStatus) bool {
	return a.EngineID == b.EngineID && a.DisplayName == b.DisplayName && a.IsDefault == b.IsDefault &&
		a.Available == b.Available && a.BinaryPath == b.BinaryPath && a.Version == b.Version &&
		slices.Equal(a.Capabilities, b.Capabilities)
}

// TestExecRunner_LookPathRefusesRelativePATHEntry puts an executable in a
// relative PATH entry and in the current directory; neither may be returned.
func TestExecRunner_LookPathRefusesRelativePATHEntry(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("PATH semantics differ on Windows")
	}
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.Mkdir("relbin", 0o755); err != nil {
		t.Fatal(err)
	}
	writeExe(t, "relbin", "luz-fake-tex", 0o755)
	writeExe(t, ".", "luz-fake-cwd", 0o755)
	t.Setenv("PATH", "relbin:.:")

	for _, name := range []string{"luz-fake-tex", "luz-fake-cwd"} {
		p, err := ExecRunner{}.LookPath(name)
		if err == nil {
			t.Errorf("LookPath(%q) = %q, want an error", name, p)
		}
		if _, _, err := (ExecRunner{}).Run(context.Background(), "", name); err == nil {
			t.Errorf("Run(%q) succeeded, want refusal", name)
		}
	}
}

// helperEnv makes the test binary act as a child process for ExecRunner tests.
const helperEnv = "LUZ_ENGINES_HELPER"

func TestExecRunner_HelperProcess(t *testing.T) {
	switch os.Getenv(helperEnv) {
	case "flood":
		chunk := []byte(strings.Repeat("x", 4096))
		for range 1024 { // 4 MiB on each stream
			os.Stdout.Write(chunk)
			os.Stderr.Write(chunk)
		}
		os.Exit(0)
	case "sleep":
		time.Sleep(30 * time.Second)
		os.Exit(0)
	case "args":
		os.Stdout.WriteString(strings.Join(os.Args[1:], "|"))
		os.Exit(0)
	}
}

func TestExecRunner_BoundsOutput(t *testing.T) {
	t.Setenv(helperEnv, "flood")
	out, errOut, err := ExecRunner{MaxOutputBytes: 1000}.Run(context.Background(), "", os.Args[0], "-test.run=^TestExecRunner_HelperProcess$")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(out) != 1000 || len(errOut) != 1000 {
		t.Fatalf("kept %d stdout / %d stderr bytes, want 1000 each", len(out), len(errOut))
	}
}

func TestExecRunner_ArgsPassedWithoutShell(t *testing.T) {
	t.Setenv(helperEnv, "args")
	arg := "$(touch pwned); echo `x` | ;&"
	out, _, err := ExecRunner{}.Run(context.Background(), t.TempDir(), os.Args[0], "-test.run=^TestExecRunner_HelperProcess$", arg)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.HasSuffix(string(out), "|"+arg) {
		t.Fatalf("child saw args %q, want the literal %q last", out, arg)
	}
}

func TestExecRunner_KilledWhenContextEnds(t *testing.T) {
	t.Setenv(helperEnv, "sleep")
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, _, err := ExecRunner{}.Run(ctx, "", os.Args[0], "-test.run=^TestExecRunner_HelperProcess$")
	if err == nil {
		t.Fatal("Run returned nil error for a killed process")
	}
	if el := time.Since(start); el > 5*time.Second {
		t.Fatalf("Run took %v after the context ended", el)
	}
}

// probeDeniedEnv are parent variables the probe child must never see
// (ADR-0002 §2).
var probeDeniedEnv = []string{
	"TEXMFOUTPUT", "TEXINPUTS", "BIBINPUTS", "LUAINPUTS", "TEXMFCNF", "TEXMFHOME", "LUA_PATH",
	"LUA_CPATH", "KPATHSEA_DEBUG", "SELFAUTOLOC", "OSFONTDIR", "LANG", "LC_ALL", "SHELL", "USER",
	"LUZ_PROBE_CANARY",
}

func setDeniedEnv(t *testing.T) {
	for _, k := range probeDeniedEnv {
		t.Setenv(k, "/tmp/leak-"+k)
	}
	t.Setenv("PATH", "/home/someone/.local/bin:"+os.Getenv("PATH"))
}

// wantProbeEnv is the §2 environment of a probe of binary with HOME home.
func wantProbeEnv(binary, home string) map[string]string {
	want := map[string]string{
		"openout_any": "p", "openin_any": "p", "shell_escape": "f", "shell_escape_commands": "",
		"MKTEXTFM": "0", "MKTEXPK": "0", "MKTEXMF": "0", "MKTEXTEX": "0", "MKTEXFMT": "0",
		"PATH": filepath.Dir(binary), "HOME": home,
		"TEXMFVAR":    filepath.Join(home, ".texmf-var"),
		"TEXMFCACHE":  filepath.Join(home, ".texmf-var"),
		"TEXMFCONFIG": filepath.Join(home, ".texmf-config"),
	}
	if runtime.GOOS == "windows" {
		want["USERPROFILE"] = home
		want["TMP"] = filepath.Join(home, ".tmp")
		want["TEMP"] = filepath.Join(home, ".tmp")
		for _, k := range []string{"SystemRoot", "WINDIR"} {
			if v := os.Getenv(k); v != "" {
				want[k] = v
			}
		}
	} else {
		want["TMPDIR"] = filepath.Join(home, ".tmp")
	}
	return want
}

func envMap(t *testing.T, env []string) map[string]string {
	t.Helper()
	got := map[string]string{}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		if _, dup := got[k]; dup {
			t.Fatalf("duplicate %s in env %q", k, env)
		}
		got[k] = v
	}
	return got
}

// The version probe runs each engine through RunWith with exactly the
// ADR-0002 §2 environment, in a fresh temp HOME that is removed afterwards
// (LW-173).
func TestEngineProbe_RunsUnderTexEnv(t *testing.T) {
	setDeniedEnv(t)
	f := allFound()
	got := NewEngineProbe(f).ProbeAll(context.Background())
	for _, st := range got {
		if !st.Available {
			t.Errorf("%s unavailable: %+v", st.EngineID, st)
		}
	}
	if len(f.opts) != 3 {
		t.Fatalf("%d RunWith calls, want 3", len(f.opts))
	}
	homes := map[string]bool{}
	for i, o := range f.opts {
		if o.Env == nil {
			t.Fatal("Env is nil; it must be explicit")
		}
		if o.Limits != nil {
			t.Errorf("probe run %d has limits %+v, want none", i, o.Limits)
		}
		if !filepath.IsAbs(o.Dir) || homes[o.Dir] {
			t.Errorf("probe dir %q: want a distinct absolute temp dir per engine", o.Dir)
		}
		homes[o.Dir] = true
		if _, err := os.Stat(o.Dir); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("probe dir %q not removed: %v", o.Dir, err)
		}
		bin := f.args[i][0]
		if g, w := envMap(t, o.Env), wantProbeEnv(bin, o.Dir); fmt.Sprint(g) != fmt.Sprint(w) {
			t.Errorf("probe env of %s\n got %v\nwant %v", bin, g, w)
		}
	}
}

// A runner that cannot pass an explicit environment never gets to run the
// engine with an inherited one: the engine is found but unavailable.
func TestEngineProbe_PlainRunnerNeverInheritsEnv(t *testing.T) {
	t.Parallel()
	f := allFound()
	got := NewEngineProbe(plainRunner{f}).ProbeAll(context.Background())
	for _, st := range got {
		if st.Available || st.Version != "" || st.BinaryPath == "" {
			t.Errorf("%s = %+v, want found but unavailable", st.EngineID, st)
		}
	}
	if n := f.totalRuns(); n != 0 {
		t.Fatalf("%d runs through the inheriting Run, want 0", n)
	}
}

// End to end through ExecRunner: a fake engine on disk dumps the environment
// it was started with. The child sees the §2 variables and nothing else.
func TestEngineProbe_ChildSeesOnlyTexEnv(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a /bin/sh script as the fake engine")
	}
	if _, err := os.Stat("/usr/bin/env"); err != nil {
		t.Skip("no /usr/bin/env")
	}
	setDeniedEnv(t)
	binDir := t.TempDir()
	out := filepath.Join(t.TempDir(), "env.txt")
	script := "#!/bin/sh\n/usr/bin/env > '" + out + "'\necho 'XeTeX 3.14 (fake)'\n"
	bin := filepath.Join(binDir, "xelatex")
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	p := NewEngineProbe(ExecRunner{}, binDir)
	xe := byID(t, p.ProbeAll(context.Background()), "xelatex")
	if !xe.Available || xe.Version != "XeTeX 3.14 (fake)" || xe.BinaryPath != bin {
		t.Fatalf("xelatex = %+v", xe)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	got := envMap(t, strings.Split(strings.TrimSpace(string(data)), "\n"))
	// /bin/sh itself exports PWD (its working directory, the probe HOME).
	home := got["HOME"]
	// On macOS the temp dir is behind a link (/var is /private/var) and PWD is the real path;
	// the probe HOME is gone by now, so resolve its parent.
	realParent, err := filepath.EvalSymlinks(filepath.Dir(home))
	if err != nil {
		t.Fatal(err)
	}
	if pwd, ok := got["PWD"]; ok && pwd != home && pwd != filepath.Join(realParent, filepath.Base(home)) {
		t.Errorf("PWD = %q, want the probe HOME %q", pwd, home)
	}
	delete(got, "PWD")
	// The /bin/sh of macOS is bash, which sets these two itself; SHLVL is 1 only when none came in.
	if got["SHLVL"] == "1" {
		delete(got, "SHLVL")
	}
	if got["_"] == "/usr/bin/env" {
		delete(got, "_")
	}
	if !strings.Contains(filepath.Base(home), "luz-engine-probe-") {
		t.Errorf("HOME = %q, want the probe temp dir", home)
	}
	if g, w := got, wantProbeEnv(bin, home); fmt.Sprint(g) != fmt.Sprint(w) {
		t.Fatalf("child env\n got %v\nwant %v", g, w)
	}
	if _, err := os.Stat(home); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("probe HOME %q not removed: %v", home, err)
	}
}

func TestTexEnv_AppCacheIsLayeredBehindTheRunCache(t *testing.T) {
	t.Parallel()
	env := envMap(t, TexEnv("/opt/tl/bin/lualatex", "/b", "/app/cache", "linux", func(string) string { return "/leak" }))
	if want := filepath.Join("/b", ".texmf-var") + string(filepath.ListSeparator) + "/app/cache"; env["TEXMFCACHE"] != want {
		t.Errorf("TEXMFCACHE = %q, want %q", env["TEXMFCACHE"], want)
	}
	if env["TEXMFVAR"] != filepath.Join("/b", ".texmf-var") {
		t.Errorf("TEXMFVAR = %q, want the per-run cache", env["TEXMFVAR"])
	}
	for k, v := range env {
		if strings.Contains(v, "/leak") {
			t.Errorf("%s = %q came from the parent on linux", k, v)
		}
	}
}

// tmpDirRunner records, while each probe runs, whether the temp dir its
// environment names exists as a directory and its permission bits.
type tmpDirRunner struct {
	*fakeRunner
	t     *testing.T
	mu    sync.Mutex
	perms []os.FileMode
}

func (r *tmpDirRunner) RunWith(ctx context.Context, opts RunOptions, name string, args ...string) ([]byte, []byte, error) {
	key := "TMPDIR"
	if runtime.GOOS == "windows" {
		key = "TMP"
	}
	env := envMap(r.t, opts.Env)
	if want := filepath.Join(opts.Dir, TexTmpDir); env[key] != want {
		return nil, nil, fmt.Errorf("%s = %q, want %q", key, env[key], want)
	}
	info, err := os.Stat(env[key])
	if err != nil || !info.IsDir() {
		return nil, nil, fmt.Errorf("%s %q is not a directory: %v", key, env[key], err)
	}
	r.mu.Lock()
	r.perms = append(r.perms, info.Mode().Perm())
	r.mu.Unlock()
	return r.fakeRunner.RunWith(ctx, opts, name, args...)
}

// The probe's TMPDIR (<home>/.tmp) exists, private to the user, while each
// engine runs.
func TestEngineProbe_TmpDirExistsDuringProbe(t *testing.T) {
	r := &tmpDirRunner{fakeRunner: allFound(), t: t}
	p := NewEngineProbe(r)
	for _, st := range p.ProbeAll(context.Background()) {
		if !st.Available {
			t.Errorf("%s unavailable: the probe's temp dir was missing", st.EngineID)
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.perms) != 3 {
		t.Fatalf("%d probes ran, want 3", len(r.perms))
	}
	if runtime.GOOS != "windows" {
		for _, perm := range r.perms {
			if perm != 0o700 {
				t.Errorf("temp dir mode = %v, want 0700", perm)
			}
		}
	}
}
