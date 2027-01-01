package exporter

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/benyallan/luz-writer/internal/compiler/engines"
)

// TestMain lets this test binary act as the engines sandbox trampoline, which RunTex starts on
// Unix through engines.ExecRunner (the LUZ_TEX_SMOKE tests).
func TestMain(m *testing.M) {
	engines.RunTrampolineIfRequested()
	os.Exit(m.Run())
}

// texCall is one RunWith call seen by fakeTexRunner.
type texCall struct {
	name string
	args []string
	opts engines.RunOptions
}

// fakeTexRunner is an engines.EnvRunner that never starts a process. pass is called for each
// RunWith with the 1-based call number and the build directory; it plays the engine by writing
// files there, and its error is RunWith's.
type fakeTexRunner struct {
	mu    sync.Mutex
	calls []texCall
	pass  func(ctx context.Context, n int, dir string) error
}

func (f *fakeTexRunner) LookPath(name string) (string, error) { return "", errors.New("not used") }

func (f *fakeTexRunner) Run(context.Context, string, string, ...string) ([]byte, []byte, error) {
	return nil, nil, errors.New("RunTex must not use Run, which inherits the environment")
}

func (f *fakeTexRunner) RunWith(ctx context.Context, opts engines.RunOptions, name string, args ...string) ([]byte, []byte, error) {
	f.mu.Lock()
	f.calls = append(f.calls, texCall{name: name, args: slices.Clone(args), opts: opts})
	n := len(f.calls)
	f.mu.Unlock()
	if f.pass == nil {
		return nil, nil, nil
	}
	return nil, nil, f.pass(ctx, n, opts.Dir)
}

func (f *fakeTexRunner) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

// envOnlyRunner is a CommandRunner that cannot pass an environment.
type envOnlyRunner struct{ engines.CommandRunner }

// absPath gives the absolute path p ("/a/b") the form of this OS.
func absPath(p string) string {
	if runtime.GOOS == "windows" {
		return "C:" + filepath.FromSlash(p)
	}
	return p
}

var fakeBinary = absPath("/opt/texlive/bin/lualatex")

const (
	fakePDF     = "%PDF-1.5\n1 0 obj\n<<>>\nendobj\ntrailer\n<<>>\n%%EOF\n"
	fakeLogDone = "This is LuaHBTeX\nOutput written on main.pdf (1 page).\n"
)

func put(t testing.TB, dir, name, data string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

// okPass writes a clean log and a complete PDF.
func okPass(t testing.TB) func(context.Context, int, string) error {
	return func(_ context.Context, _ int, dir string) error {
		put(t, dir, "main.log", fakeLogDone)
		put(t, dir, "main.pdf", fakePDF)
		return nil
	}
}

// texWS returns a workspace holding main.tex.
func texWS(t *testing.T) *BuildWorkspace {
	t.Helper()
	ws := newWS(t, t.TempDir(), "pdf")
	if err := ws.WriteFile("main.tex", []byte(`\documentclass{article}\begin{document}x\end{document}`)); err != nil {
		t.Fatal(err)
	}
	return ws
}

func TestRunTex_ExactCommandLineAndDir(t *testing.T) {
	ws := texWS(t)
	f := &fakeTexRunner{pass: okPass(t)}
	res, err := RunTex(context.Background(), f, fakeBinary, ws, "main.tex", TexRunOptions{})
	if err != nil {
		t.Fatalf("RunTex: %v", err)
	}
	if len(f.calls) != 1 || res.Passes != 1 {
		t.Fatalf("%d calls, %d passes; want 1 for a log that asks for no rerun", len(f.calls), res.Passes)
	}
	c := f.calls[0]
	want := []string{"-no-shell-escape", "-interaction=nonstopmode", "-halt-on-error", "main.tex"}
	if c.name != fakeBinary || !slices.Equal(c.args, want) {
		t.Fatalf("ran %q %q, want %q %q", c.name, c.args, fakeBinary, want)
	}
	if c.opts.Dir != ws.Dir {
		t.Fatalf("dir %q, want the build dir %q", c.opts.Dir, ws.Dir)
	}
	for _, a := range c.args {
		for _, bad := range []string{"--safer", "-safer", "--nosocket", "--no-socket", "-output-directory", "-recorder", "-shell-escape"} {
			if strings.HasPrefix(a, bad) && a != "-no-shell-escape" {
				t.Fatalf("forbidden flag %q in %q", a, c.args)
			}
		}
	}
	if c.opts.Limits == nil || c.opts.Limits.AddressSpace != DefaultTexAddressSpace || c.opts.Limits.FileSize != minTexFileSize {
		t.Fatalf("limits %+v, want AS %d and FSIZE %d", c.opts.Limits, DefaultTexAddressSpace, minTexFileSize)
	}
	if res.PDFPath != filepath.Join(ws.Dir, "main.pdf") || res.Log != fakeLogDone {
		t.Fatalf("result %+v", res)
	}
	// fakeBinary does not exist, so no grants can be derived: the run is at level none
	// (LW-175), and that is the level the gate passed on as accepted.
	if res.SandboxLevel != engines.SandboxLevelNone || c.opts.SandboxLevel != engines.SandboxLevelNone {
		t.Fatalf("sandbox level %q, accepted %q; want none for both", res.SandboxLevel, c.opts.SandboxLevel)
	}
	wantLimits := TexLimits{PassTimeout: DefaultTexPassTimeout, MaxPasses: 3, AddressSpaceBytes: DefaultTexAddressSpace,
		FileSizeBytes: minTexFileSize, WriteBudgetBytes: DefaultTexWriteBudget}
	if !engines.TrampolineSupported() {
		wantLimits.FileSizeBytes = 0
	}
	if !engines.MemoryLimitSupported() {
		wantLimits.AddressSpaceBytes = 0
	}
	if res.Limits != wantLimits {
		t.Fatalf("reported limits %+v, want %+v", res.Limits, wantLimits)
	}
}

// deniedEnv are names ADR-0002 §2 forbids in the engine environment.
var deniedEnv = []string{
	"TEXMFOUTPUT", "TEXINPUTS", "BIBINPUTS", "BSTINPUTS", "LUAINPUTS", "TFMFONTS", "OPENTYPEFONTS",
	"TEXFONTS", "T1FONTS", "TEXMFCNF", "TEXMFHOME", "TEXMFLOCAL", "TEXMFDIST", "TEXMF", "TEXMFSYSVAR",
	"LUA_PATH", "LUA_CPATH", "KPATHSEA_DEBUG", "SELFAUTOPARENT", "SELFAUTOLOC", "SELFAUTODIR",
	"OSFONTDIR", "LANG", "LC_ALL", "LC_CTYPE", "SOURCE_DATE_EPOCH", "FORCE_SOURCE_DATE", "XDG_CONFIG_HOME",
	"SHELL", "USER",
}

func envKeys(env []string) []string {
	keys := make([]string, 0, len(env))
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func TestRunTex_EnvIsTheAllowlistOnly(t *testing.T) {
	for _, k := range deniedEnv {
		t.Setenv(k, "/tmp/leak-"+k)
	}
	t.Setenv("PATH", "/home/someone/.local/bin:/usr/bin")
	ws := texWS(t)
	f := &fakeTexRunner{pass: okPass(t)}
	if _, err := RunTex(context.Background(), f, fakeBinary, ws, "main.tex", TexRunOptions{}); err != nil {
		t.Fatalf("RunTex: %v", err)
	}
	env := f.calls[0].opts.Env
	if env == nil {
		t.Fatal("Env is nil; it must be explicit")
	}
	got := map[string]string{}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		if _, dup := got[k]; dup {
			t.Fatalf("duplicate %s in env", k)
		}
		got[k] = v
	}
	for _, k := range deniedEnv {
		if _, ok := got[k]; ok {
			t.Errorf("denied variable %s is in the engine env", k)
		}
	}
	want := map[string]string{
		"openout_any": "p", "openin_any": "p", "shell_escape": "f", "shell_escape_commands": "",
		"MKTEXTFM": "0", "MKTEXPK": "0", "MKTEXMF": "0", "MKTEXTEX": "0", "MKTEXFMT": "0",
		"PATH": filepath.Dir(fakeBinary), "HOME": ws.Dir,
		"TEXMFVAR":    filepath.Join(ws.Dir, ".texmf-var"),
		"TEXMFCACHE":  filepath.Join(ws.Dir, ".texmf-var"),
		"TEXMFCONFIG": filepath.Join(ws.Dir, ".texmf-config"),
	}
	if runtime.GOOS == "windows" {
		want["USERPROFILE"] = ws.Dir
		want["TMP"] = filepath.Join(ws.Dir, ".tmp")
		want["TEMP"] = filepath.Join(ws.Dir, ".tmp")
		delete(got, "SystemRoot")
		delete(got, "WINDIR")
	} else {
		want["TMPDIR"] = filepath.Join(ws.Dir, ".tmp")
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("engine env\n got %v\nwant %v", got, want)
	}
}

func TestTexEnv_Windows(t *testing.T) {
	getenv := func(k string) string {
		switch k {
		case "SystemRoot", "WINDIR":
			return `C:\Windows`
		}
		return "/leak"
	}
	env := engines.TexEnv(`/x/bin/xelatex`, "/b", "", "windows", getenv)
	keys := envKeys(env)
	for _, k := range []string{"USERPROFILE", "TMP", "TEMP", "SystemRoot", "WINDIR", "HOME"} {
		if !slices.Contains(keys, k) {
			t.Errorf("windows env lacks %s: %q", k, env)
		}
	}
	if slices.Contains(keys, "TMPDIR") {
		t.Errorf("windows env has TMPDIR: %q", env)
	}
	for _, k := range deniedEnv {
		if slices.Contains(keys, k) {
			t.Errorf("windows env has denied %s", k)
		}
	}
}

func TestRunTex_RerunMarkerGivesSecondPass(t *testing.T) {
	ws := texWS(t)
	f := &fakeTexRunner{pass: func(_ context.Context, n int, dir string) error {
		log := fakeLogDone
		if n == 1 {
			log = "LaTeX Warning: Label(s) may have changed. Rerun to get cross-references right.\n" + log
		}
		put(t, dir, "main.log", log)
		put(t, dir, "main.pdf", fakePDF)
		return nil
	}}
	res, err := RunTex(context.Background(), f, fakeBinary, ws, "main.tex", TexRunOptions{})
	if err != nil || res.Passes != 2 || f.count() != 2 {
		t.Fatalf("passes %d, calls %d, err %v; want 2", res.Passes, f.count(), err)
	}
}

func TestRunTex_AlwaysRerunStopsAtThree(t *testing.T) {
	ws := texWS(t)
	f := &fakeTexRunner{pass: func(_ context.Context, _ int, dir string) error {
		put(t, dir, "main.log", "Rerun to get cross-references right.\n")
		put(t, dir, "main.pdf", fakePDF)
		return nil
	}}
	res, err := RunTex(context.Background(), f, fakeBinary, ws, "main.tex", TexRunOptions{})
	if err != nil || res.Passes != MaxTexPasses || f.count() != MaxTexPasses {
		t.Fatalf("passes %d, calls %d, err %v; want %d", res.Passes, f.count(), err, MaxTexPasses)
	}
}

func TestRunTex_AuxOrTocChangeGivesRerun(t *testing.T) {
	for _, ext := range []string{".aux", ".toc"} {
		t.Run(ext, func(t *testing.T) {
			ws := texWS(t)
			f := &fakeTexRunner{pass: func(_ context.Context, n int, dir string) error {
				put(t, dir, "main.log", fakeLogDone)
				put(t, dir, "main.pdf", fakePDF)
				// Pass 1 creates the file, pass 2 writes it unchanged: stable after 2.
				put(t, dir, "main"+ext, "stable")
				return nil
			}}
			res, err := RunTex(context.Background(), f, fakeBinary, ws, "main.tex", TexRunOptions{})
			if err != nil || res.Passes != 2 {
				t.Fatalf("passes %d, err %v; want 2", res.Passes, err)
			}
		})
	}
	t.Run("changing every pass", func(t *testing.T) {
		ws := texWS(t)
		f := &fakeTexRunner{pass: func(_ context.Context, n int, dir string) error {
			put(t, dir, "main.log", fakeLogDone)
			put(t, dir, "main.pdf", fakePDF)
			put(t, dir, "main.aux", fmt.Sprint("pass ", n))
			return nil
		}}
		res, err := RunTex(context.Background(), f, fakeBinary, ws, "main.tex", TexRunOptions{})
		if err != nil || res.Passes != 3 {
			t.Fatalf("passes %d, err %v; want 3", res.Passes, err)
		}
	})
}

func TestRunTex_NonZeroExitCarriesLogTail(t *testing.T) {
	var lines []string
	for i := 1; i <= 100; i++ {
		lines = append(lines, fmt.Sprintf("log line %03d", i))
	}
	ws := texWS(t)
	engineErr := errors.New("exit status 1")
	f := &fakeTexRunner{pass: func(_ context.Context, _ int, dir string) error {
		put(t, dir, "main.log", strings.Join(lines, "\n")+"\n")
		return engineErr
	}}
	res, err := RunTex(context.Background(), f, fakeBinary, ws, "main.tex", TexRunOptions{})
	if !errors.Is(err, ErrTexFailed) || !errors.Is(err, engineErr) {
		t.Fatalf("err = %v, want ErrTexFailed wrapping the engine error", err)
	}
	var te *TexError
	if !errors.As(err, &te) {
		t.Fatalf("err is %T, want *TexError", err)
	}
	want := strings.Join(lines[60:], "\n")
	if te.LogTail != want || te.Pass != 1 || !strings.Contains(err.Error(), "log line 100") ||
		strings.Contains(err.Error(), "log line 060") {
		t.Fatalf("tail/pass wrong: pass %d\n%s", te.Pass, te.LogTail)
	}
	if res.Passes != 1 || f.count() != 1 {
		t.Fatalf("a failed pass must stop the run: passes %d, calls %d", res.Passes, f.count())
	}
}

func TestRunTex_RejectsBadMainFile(t *testing.T) {
	ws := texWS(t)
	for _, name := range []string{"sub/main.tex", "../main.tex", `sub\main.tex`, "/abs/main.tex", "-main.tex",
		"main", ".tex", "main.tex\x00", "missing.tex", ""} {
		f := &fakeTexRunner{}
		_, err := RunTex(context.Background(), f, fakeBinary, ws, name, TexRunOptions{})
		if !errors.Is(err, ErrTexMainFile) || f.count() != 0 {
			t.Errorf("RunTex(%q): err %v, %d calls; want ErrTexMainFile and no run", name, err, f.count())
		}
	}
	// A directory named like a .tex file is not a main file either.
	if err := os.Mkdir(filepath.Join(ws.Dir, "dir.tex"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := RunTex(context.Background(), &fakeTexRunner{}, fakeBinary, ws, "dir.tex", TexRunOptions{}); !errors.Is(err, ErrTexMainFile) {
		t.Errorf("dir.tex: err %v", err)
	}
}

func TestRunTex_RejectsRelativeBinaryAndPlainRunner(t *testing.T) {
	ws := texWS(t)
	if _, err := RunTex(context.Background(), &fakeTexRunner{}, "lualatex", ws, "main.tex", TexRunOptions{}); !errors.Is(err, engines.ErrRelativePath) {
		t.Errorf("bare binary: err %v", err)
	}
	if _, err := RunTex(context.Background(), envOnlyRunner{&fakeTexRunner{}}, fakeBinary, ws, "main.tex", TexRunOptions{}); !errors.Is(err, ErrTexRunner) {
		t.Errorf("plain CommandRunner: err %v, want ErrTexRunner", err)
	}
	if _, err := RunTex(context.Background(), &fakeTexRunner{}, fakeBinary, nil, "main.tex", TexRunOptions{}); !errors.Is(err, ErrWorkspaceClosed) {
		t.Errorf("nil workspace: err %v", err)
	}
	_ = ws.Cleanup()
	if _, err := RunTex(context.Background(), &fakeTexRunner{}, fakeBinary, ws, "main.tex", TexRunOptions{}); !errors.Is(err, ErrWorkspaceClosed) {
		t.Errorf("closed workspace: err %v", err)
	}
}

// withSandboxLevelFor makes RunTex's gate see level until the test ends, as if
// engines.SandboxLevelFor returned it (none: a failed Landlock grant derivation).
func withSandboxLevelFor(t *testing.T, level string) {
	t.Helper()
	old := sandboxLevelFor
	sandboxLevelFor = func(string, string, []string) string { return level }
	t.Cleanup(func() { sandboxLevelFor = old })
}

func TestRunTex_TrustConfirmation(t *testing.T) {
	// Level none: no Landlock, or the grants cannot be derived (LW-175). Both go to the gate.
	withSandboxLevelFor(t, engines.SandboxLevelNone)
	var asked []string
	confirm := func(answer bool) func(string) bool {
		return func(level string) bool { asked = append(asked, level); return answer }
	}
	for _, tc := range []struct {
		name    string
		opts    TexRunOptions
		blocked bool
	}{
		{"custom, no callback", TexRunOptions{HasCustomTeX: true}, true},
		{"custom, declined", TexRunOptions{HasCustomTeX: true, TrustConfirmed: confirm(false)}, true},
		{"custom, confirmed", TexRunOptions{HasCustomTeX: true, TrustConfirmed: confirm(true)}, false},
		{"generated only", TexRunOptions{TrustConfirmed: confirm(false)}, false},
		{"system fonts", TexRunOptions{FontSet: LuaFontSet{Names: []string{"Noto Serif"}}, TrustConfirmed: confirm(false)}, false},
		{"imported fonts, no callback", TexRunOptions{HasImportedFonts: true}, true},
		{"imported fonts, declined", TexRunOptions{HasImportedFonts: true, TrustConfirmed: confirm(false)}, true},
		{"imported fonts, confirmed", TexRunOptions{HasImportedFonts: true, TrustConfirmed: confirm(true)}, false},
		{"imported font file, flag not set", TexRunOptions{FontSet: LuaFontSet{Files: []string{"assets/a.otf"}}, TrustConfirmed: confirm(false)}, true},
		{"custom and imported fonts, declined", TexRunOptions{HasCustomTeX: true, HasImportedFonts: true, TrustConfirmed: confirm(false)}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			asked = nil
			ws := texWS(t)
			f := &fakeTexRunner{pass: okPass(t)}
			res, err := RunTex(context.Background(), f, fakeBinary, ws, "main.tex", tc.opts)
			if tc.blocked {
				if !errors.Is(err, ErrTexUntrusted) || f.count() != 0 || !strings.Contains(err.Error(), "trust") {
					t.Fatalf("err %v, %d calls; want ErrTexUntrusted before any run", err, f.count())
				}
				if res.SandboxLevel != engines.SandboxLevelNone {
					t.Fatalf("level %q not reported on block", res.SandboxLevel)
				}
				for word, want := range map[string]bool{"project's custom TeX": tc.opts.HasCustomTeX, "imported fonts could": tc.opts.hasImportedFonts()} {
					if strings.Contains(err.Error(), word) != want {
						t.Errorf("error %q: contains %q = %v, want %v", err, word, !want, want)
					}
				}
				return
			}
			if err != nil || f.count() != 1 {
				t.Fatalf("err %v, %d calls; want one run", err, f.count())
			}
			if got := f.calls[0].opts.SandboxLevel; got != engines.SandboxLevelNone {
				t.Fatalf("accepted level %q passed to the run, want none", got)
			}
			if res.SandboxLevel != engines.SandboxLevelNone {
				t.Fatalf("level %q, want none", res.SandboxLevel)
			}
			untrusted := tc.opts.HasCustomTeX || tc.opts.hasImportedFonts()
			if untrusted && !slices.Equal(asked, []string{engines.SandboxLevelNone}) {
				t.Fatalf("callback asked %q, want once with level none", asked)
			}
			if !untrusted && len(asked) != 0 {
				t.Fatalf("generated content and system fonts must not ask for trust, asked %q", asked)
			}
		})
	}
}

// TestRunTex_SandboxedRunNeedsNoTrust checks that with a Landlock level custom TeX and imported
// fonts run without asking, and that this level is passed on as the accepted one, so a derivation that fails
// between the gate and the run is refused by engines instead of running below it.
func TestRunTex_SandboxedRunNeedsNoTrust(t *testing.T) {
	withSandboxLevelFor(t, engines.SandboxLevelLandlockFSNet)
	ws := texWS(t)
	f := &fakeTexRunner{pass: okPass(t)}
	asked := false
	res, err := RunTex(context.Background(), f, fakeBinary, ws, "main.tex",
		TexRunOptions{HasCustomTeX: true, HasImportedFonts: true, TrustConfirmed: func(string) bool { asked = true; return false }})
	if err != nil || asked {
		t.Fatalf("err %v, asked %v; want a run without the trust question", err, asked)
	}
	if got := f.calls[0].opts.SandboxLevel; got != engines.SandboxLevelLandlockFSNet {
		t.Fatalf("accepted level %q, want landlock-fs-net", got)
	}
	if res.SandboxLevel != engines.SandboxLevelLandlockFSNet {
		t.Fatalf("level %q, want landlock-fs-net", res.SandboxLevel)
	}
}

// TestRunTex_ReportsTheReachedLevel checks that RunTex reports the level the trampoline said it
// reached (the lowest over the passes), not the one the gate predicted.
func TestRunTex_ReportsTheReachedLevel(t *testing.T) {
	withSandboxLevelFor(t, engines.SandboxLevelNone)
	ws := texWS(t)
	levels := []string{engines.SandboxLevelLandlockFSNet, engines.SandboxLevelLandlockFS}
	f := &reachedRunner{fakeTexRunner: fakeTexRunner{pass: func(_ context.Context, n int, dir string) error {
		log := fakeLogDone
		if n == 1 {
			log = texRerunMarker + "\n" + fakeLogDone
		}
		put(t, dir, "main.log", log)
		put(t, dir, "main.pdf", fakePDF)
		return nil
	}}, levels: levels}
	res, err := RunTex(context.Background(), f, fakeBinary, ws, "main.tex", TexRunOptions{})
	if err != nil || res.Passes != 2 {
		t.Fatalf("err %v, %d passes; want 2", err, res.Passes)
	}
	if res.SandboxLevel != engines.SandboxLevelLandlockFS {
		t.Fatalf("level %q, want the lowest reached, landlock-fs", res.SandboxLevel)
	}
}

// reachedRunner is a fakeTexRunner that reports levels[n-1] as reached on its nth call.
type reachedRunner struct {
	fakeTexRunner
	levels []string
}

func (r *reachedRunner) RunWith(ctx context.Context, opts engines.RunOptions, name string, args ...string) ([]byte, []byte, error) {
	o, e, err := r.fakeTexRunner.RunWith(ctx, opts, name, args...)
	if n := r.count(); err == nil && opts.OnSandboxLevel != nil && n <= len(r.levels) {
		opts.OnSandboxLevel(r.levels[n-1])
	}
	return o, e, err
}

// TestRunTex_MissingLevelLineFailsTheRun checks that a trampoline failure such as a missing
// level line fails the run: no PDF path is reported, even though the engine left a PDF.
func TestRunTex_MissingLevelLineFailsTheRun(t *testing.T) {
	ws := texWS(t)
	f := &fakeTexRunner{pass: func(ctx context.Context, n int, dir string) error {
		_ = okPass(t)(ctx, n, dir)
		return fmt.Errorf("%w: the trampoline reported no sandbox level", engines.ErrTrampoline)
	}}
	res, err := RunTex(context.Background(), f, fakeBinary, ws, "main.tex", TexRunOptions{})
	if !errors.Is(err, ErrTexFailed) || !errors.Is(err, engines.ErrTrampoline) ||
		!strings.Contains(err.Error(), "no sandbox level") {
		t.Fatalf("err = %v, want a tex failure wrapping ErrTrampoline", err)
	}
	if res.PDFPath != "" {
		t.Fatalf("PDF path %q reported for a failed run", res.PDFPath)
	}
}

// fakeTeXBin writes a pdflatex script that plays a clean single pass, and a kpsewhich next to it
// that always fails, so no Landlock grant can be derived. It returns the engine path.
func fakeTeXBin(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	engine := filepath.Join(bin, "pdflatex")
	script := fmt.Sprintf("#!/bin/sh\nprintf '%%s' %q > main.log\nprintf '%%s' %q > main.pdf\n",
		fakeLogDone, fakePDF)
	if err := os.WriteFile(engine, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "kpsewhich"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return engine
}

// TestRunTex_GrantDerivationFailureGoesToTheTrustGate is the LW-175 acceptance run through the
// real trampoline: with a kpsewhich that fails, a solver profile compiles at level none, and a
// custom-TeX profile is blocked unless trust is confirmed.
func TestRunTex_GrantDerivationFailureGoesToTheTrustGate(t *testing.T) {
	if !engines.TrampolineSupported() {
		t.Skip("no trampoline on this platform")
	}
	engine := fakeTeXBin(t)

	ws := texWS(t)
	res, err := RunTex(context.Background(), engines.ExecRunner{}, engine, ws, "main.tex", TexRunOptions{})
	if err != nil {
		t.Fatalf("solver profile: %v", err)
	}
	if res.SandboxLevel != engines.SandboxLevelNone || res.PDFPath == "" {
		t.Fatalf("solver profile: level %q, PDF %q; want level none and a PDF", res.SandboxLevel, res.PDFPath)
	}

	ws = texWS(t)
	asked := []string{}
	res, err = RunTex(context.Background(), engines.ExecRunner{}, engine, ws, "main.tex",
		TexRunOptions{HasCustomTeX: true, TrustConfirmed: func(l string) bool { asked = append(asked, l); return false }})
	if !errors.Is(err, ErrTexUntrusted) || res.SandboxLevel != engines.SandboxLevelNone {
		t.Fatalf("custom TeX, declined: err %v, level %q; want ErrTexUntrusted at level none", err, res.SandboxLevel)
	}
	if _, serr := os.Stat(filepath.Join(ws.Dir, "main.log")); !errors.Is(serr, os.ErrNotExist) {
		t.Fatalf("custom TeX, declined: the engine ran (stat main.log: %v)", serr)
	}

	ws = texWS(t)
	res, err = RunTex(context.Background(), engines.ExecRunner{}, engine, ws, "main.tex",
		TexRunOptions{HasCustomTeX: true, TrustConfirmed: func(l string) bool { asked = append(asked, l); return true }})
	if err != nil || res.SandboxLevel != engines.SandboxLevelNone || res.PDFPath == "" {
		t.Fatalf("custom TeX, confirmed: err %v, level %q, PDF %q", err, res.SandboxLevel, res.PDFPath)
	}
	if !slices.Equal(asked, []string{engines.SandboxLevelNone, engines.SandboxLevelNone}) {
		t.Fatalf("trust asked %q, want twice with level none", asked)
	}
}

func TestRunTex_PassTimeout(t *testing.T) {
	ws := texWS(t)
	f := &fakeTexRunner{pass: func(ctx context.Context, _ int, dir string) error {
		put(t, dir, "main.log", "busy\n")
		<-ctx.Done()
		return ctx.Err()
	}}
	_, err := RunTex(context.Background(), f, fakeBinary, ws, "main.tex", TexRunOptions{PassTimeout: 50 * time.Millisecond})
	if !errors.Is(err, ErrTexTimeout) || !errors.Is(err, ErrTexFailed) || !strings.Contains(err.Error(), "pass 1 exceeded 50ms") {
		t.Fatalf("err = %v, want ErrTexTimeout naming the pass", err)
	}
}

func TestRunTex_WatchdogKillsOverBudget(t *testing.T) {
	big := strings.Repeat("x", 2<<20)
	t.Run("slow writer", func(t *testing.T) {
		ws := texWS(t)
		f := &fakeTexRunner{pass: func(ctx context.Context, _ int, dir string) error {
			put(t, dir, "fill.out", big)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(10 * time.Second):
				return errors.New("watchdog never fired")
			}
		}}
		_, err := RunTex(context.Background(), f, fakeBinary, ws, "main.tex",
			TexRunOptions{WriteBudgetBytes: 1 << 20, WatchdogInterval: 10 * time.Millisecond})
		if !errors.Is(err, ErrTexWriteBudget) || !strings.Contains(err.Error(), "wrote more than 1048576 bytes") {
			t.Fatalf("err = %v, want ErrTexWriteBudget", err)
		}
	})
	t.Run("fast writer", func(t *testing.T) {
		ws := texWS(t)
		f := &fakeTexRunner{pass: func(_ context.Context, _ int, dir string) error {
			put(t, dir, "fill.out", big)
			put(t, dir, "main.pdf", fakePDF)
			return nil
		}}
		_, err := RunTex(context.Background(), f, fakeBinary, ws, "main.tex",
			TexRunOptions{WriteBudgetBytes: 1 << 20, WatchdogInterval: time.Hour})
		if !errors.Is(err, ErrTexWriteBudget) {
			t.Fatalf("err = %v, want ErrTexWriteBudget after the pass", err)
		}
	})
	t.Run("baseline excludes placed files", func(t *testing.T) {
		ws := texWS(t)
		if err := ws.WriteFile("assets/big.bin", []byte(big)); err != nil {
			t.Fatal(err)
		}
		f := &fakeTexRunner{pass: okPass(t)}
		if _, err := RunTex(context.Background(), f, fakeBinary, ws, "main.tex",
			TexRunOptions{WriteBudgetBytes: 1 << 20, WatchdogInterval: time.Millisecond}); err != nil {
			t.Fatalf("pre-run files counted against the budget: %v", err)
		}
	})
}

func TestRunTex_FileSizeLimit(t *testing.T) {
	if !engines.TrampolineSupported() {
		t.Skip("RLIMIT_FSIZE is not applied on this platform")
	}
	t.Run("SIGXFSZ", func(t *testing.T) {
		ws := texWS(t)
		f := &fakeTexRunner{pass: func(context.Context, int, string) error {
			return fmt.Errorf("%w: signal: file size limit exceeded", engines.ErrFileSizeLimit)
		}}
		_, err := RunTex(context.Background(), f, fakeBinary, ws, "main.tex", TexRunOptions{})
		if !errors.Is(err, ErrTexFileTooLarge) || !strings.Contains(err.Error(), "per-file limit") {
			t.Fatalf("err = %v, want ErrTexFileTooLarge", err)
		}
	})
	t.Run("driver truncated at the cap", func(t *testing.T) {
		// xelatex: xdvipdfmx is killed by SIGXFSZ and xelatex itself only exits 1.
		ws := texWS(t)
		f := &fakeTexRunner{pass: func(_ context.Context, _ int, dir string) error {
			put(t, dir, "main.pdf", strings.Repeat("x", 4096))
			return errors.New("exit status 1")
		}}
		_, err := RunTex(context.Background(), f, fakeBinary, ws, "main.tex", TexRunOptions{FileSizeBytes: 4096})
		if !errors.Is(err, ErrTexFileTooLarge) {
			t.Fatalf("err = %v, want ErrTexFileTooLarge", err)
		}
	})
	t.Run("pdf at the cap after a clean exit", func(t *testing.T) {
		ws := texWS(t)
		f := &fakeTexRunner{pass: func(_ context.Context, _ int, dir string) error {
			put(t, dir, "main.pdf", strings.Repeat("x", 100))
			return nil
		}}
		_, err := RunTex(context.Background(), f, fakeBinary, ws, "main.tex", TexRunOptions{FileSizeBytes: 100})
		if !errors.Is(err, ErrTexFileTooLarge) {
			t.Fatalf("err = %v, want ErrTexFileTooLarge", err)
		}
	})
}

func TestResolveTexLimits_FileCapScalesWithAssets(t *testing.T) {
	if got := resolveTexLimits(TexRunOptions{}, 100).FileSizeBytes; got != 1<<30 {
		t.Errorf("small assets: %d, want 1 GiB", got)
	}
	if got := resolveTexLimits(TexRunOptions{}, 3<<29).FileSizeBytes; got != 3<<30 {
		t.Errorf("1.5 GiB assets: %d, want 3 GiB", got)
	}
	got := resolveTexLimits(TexRunOptions{PassTimeout: time.Second, AddressSpaceBytes: 5, FileSizeBytes: 6, WriteBudgetBytes: 7}, 1<<40)
	if got != (TexLimits{PassTimeout: time.Second, MaxPasses: 3, AddressSpaceBytes: 5, FileSizeBytes: 6, WriteBudgetBytes: 7}) {
		t.Errorf("explicit limits not kept: %+v", got)
	}
}

// withMemoryLimit makes RunTex believe that the platform applies the memory limit, or not.
func withMemoryLimit(t *testing.T, supported bool) {
	t.Helper()
	old := memoryLimitSupported
	memoryLimitSupported = func() bool { return supported }
	t.Cleanup(func() { memoryLimitSupported = old })
}

func TestRunTex_OutOfMemory(t *testing.T) {
	luaLog := func(_ context.Context, _ int, dir string) error {
		if err := os.WriteFile(filepath.Join(dir, "main.log"), []byte("! error: (lua): not enough memory\n"), 0o644); err != nil {
			return err
		}
		return errors.New("exit status 1")
	}
	crash := func(context.Context, int, string) error {
		return fmt.Errorf("%w (aborted): signal: aborted", engines.ErrCrashed)
	}
	for _, tc := range []struct {
		name    string
		limited bool
		pass    func(context.Context, int, string) error
		oom     bool
		diag    string
	}{
		{"lua log", true, luaLog, true, "ran out of its memory limit (4294967296 bytes)"},
		{"crash", true, crash, true, "ran out of its memory limit (4294967296 bytes)"},
		// macOS (LW-290): no limit to name, and a crash is just a crash.
		{"lua log, no limit", false, luaLog, true, "the engine ran out of memory"},
		{"crash, no limit", false, crash, false, "the engine crashed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withMemoryLimit(t, tc.limited)
			ws := texWS(t)
			res, err := RunTex(context.Background(), &fakeTexRunner{pass: tc.pass}, fakeBinary, ws, "main.tex", TexRunOptions{})
			if !errors.Is(err, ErrTexFailed) || errors.Is(err, ErrTexOutOfMemory) != tc.oom || !strings.Contains(err.Error(), tc.diag) {
				t.Fatalf("err = %v, want ErrTexOutOfMemory %v and %q", err, tc.oom, tc.diag)
			}
			want := uint64(0)
			if tc.limited {
				want = DefaultTexAddressSpace
			}
			if res.Limits.AddressSpaceBytes != want {
				t.Fatalf("reported memory limit %d, want %d", res.Limits.AddressSpaceBytes, want)
			}
		})
	}
}

// unlimitedRunner is a fakeTexRunner whose runs got no memory limit, as on Windows without a job.
type unlimitedRunner struct{ fakeTexRunner }

func (r *unlimitedRunner) RunWith(ctx context.Context, opts engines.RunOptions, name string, args ...string) ([]byte, []byte, error) {
	o, e, err := r.fakeTexRunner.RunWith(ctx, opts, name, args...)
	opts.OnNoMemoryLimit()
	return o, e, err
}

func TestRunTex_MissingMemoryLimitIsReported(t *testing.T) {
	withMemoryLimit(t, true)
	f := &unlimitedRunner{fakeTexRunner{pass: func(context.Context, int, string) error {
		return fmt.Errorf("%w (0xC0000005)", engines.ErrCrashed)
	}}}
	res, err := RunTex(context.Background(), f, fakeBinary, texWS(t), "main.tex", TexRunOptions{})
	if errors.Is(err, ErrTexOutOfMemory) || err == nil || !strings.Contains(err.Error(), "the engine crashed") {
		t.Errorf("err = %v, want a plain crash", err)
	}
	if res.Limits.AddressSpaceBytes != 0 {
		t.Errorf("reported memory limit %d, want 0", res.Limits.AddressSpaceBytes)
	}
}

// What Windows says of an engine that it ended (LW-352).
func TestRunTex_StatusError(t *testing.T) {
	dll := engines.StatusError{Code: 0xC0000135, Reason: "could not start: a DLL is missing", NotLoaded: true}
	for _, tc := range []struct {
		name   string
		status engines.StatusError
		log    string
		diag   string
	}{
		{"not loaded", dll, "", "the engine could not start: a DLL is missing (0xC0000135). Repair or install the TeX distribution again"},
		{"stopped", engines.StatusError{Code: 0xC000013A, Reason: "was stopped with Ctrl+C"}, "", "the engine was stopped with Ctrl+C (0xC000013A)"},
		{"error in the log", dll, "! Undefined control sequence.\n", "Undefined control sequence."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withMemoryLimit(t, true)
			f := &fakeTexRunner{pass: func(_ context.Context, _ int, dir string) error {
				if tc.log != "" {
					if err := os.WriteFile(filepath.Join(dir, "main.log"), []byte(tc.log), 0o644); err != nil {
						return err
					}
				}
				return fmt.Errorf("%w: %w", &tc.status, &exec.ExitError{ProcessState: &os.ProcessState{}})
			}}
			_, err := RunTex(context.Background(), f, fakeBinary, texWS(t), "main.tex", TexRunOptions{})
			var te *TexError
			if !errors.As(err, &te) || te.Diagnostic != tc.diag || errors.Is(err, ErrTexOutOfMemory) {
				t.Fatalf("err = %v, want the message %q", err, tc.diag)
			}
		})
	}
}

func TestRunTex_TrampolineFailure(t *testing.T) {
	ws := texWS(t)
	f := &fakeTexRunner{pass: func(context.Context, int, string) error {
		return fmt.Errorf("%w: set RLIMIT_AS: operation not permitted", engines.ErrTrampoline)
	}}
	_, err := RunTex(context.Background(), f, fakeBinary, ws, "main.tex", TexRunOptions{})
	if !errors.Is(err, ErrTexFailed) || !errors.Is(err, engines.ErrTrampoline) || !strings.Contains(err.Error(), "sandbox could not be set up") {
		t.Fatalf("err = %v", err)
	}
}

func TestRunTex_CancelIsNotAProfileFailure(t *testing.T) {
	ws := texWS(t)
	ctx, cancel := context.WithCancel(context.Background())
	f := &fakeTexRunner{pass: func(c context.Context, _ int, _ string) error {
		cancel()
		<-c.Done()
		return c.Err()
	}}
	_, err := RunTex(ctx, f, fakeBinary, ws, "main.tex", TexRunOptions{})
	if !errors.Is(err, context.Canceled) || errors.Is(err, ErrTexFailed) {
		t.Fatalf("err = %v, want context.Canceled and not ErrTexFailed", err)
	}
}

func TestRunTex_ReadBackRefusals(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "secret.txt")
	writeTestFile(t, outside, "%PDF-1.5 OUTSIDE-SECRET %%EOF\n")
	for _, tc := range []struct {
		name string
		pass func(t *testing.T, dir string)
		diag string
	}{
		{"no pdf", func(t *testing.T, dir string) {}, "produced no PDF"},
		{"pdf symlink out", func(t *testing.T, dir string) {
			symlinkOrSkip(t, outside, filepath.Join(dir, "main.pdf"))
		}, "not a regular file"},
		{"pdf symlink in", func(t *testing.T, dir string) {
			put(t, dir, "real.pdf", fakePDF)
			symlinkOrSkip(t, "real.pdf", filepath.Join(dir, "main.pdf"))
		}, "not a regular file"},
		{"pdf hard link", func(t *testing.T, dir string) {
			if runtime.GOOS == "windows" {
				t.Skip("link count not checked on Windows")
			}
			if err := os.Link(outside, filepath.Join(dir, "main.pdf")); err != nil {
				t.Skipf("hard link: %v", err)
			}
		}, "2 hard links"},
		{"pdf fifo", func(t *testing.T, dir string) {
			mkfifoOrSkip(t, filepath.Join(dir, "main.pdf"))
		}, "not a regular file"},
		{"incomplete pdf", func(t *testing.T, dir string) {
			put(t, dir, "main.pdf", "%PDF-1.5\n1 0 obj")
		}, "no %%EOF"},
		{"log symlink", func(t *testing.T, dir string) {
			put(t, dir, "main.pdf", fakePDF)
			symlinkOrSkip(t, outside, filepath.Join(dir, "main.log"))
		}, "log was refused"},
		{"aux symlink", func(t *testing.T, dir string) {
			put(t, dir, "main.pdf", fakePDF)
			symlinkOrSkip(t, outside, filepath.Join(dir, "main.aux"))
		}, "auxiliary file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ws := texWS(t)
			f := &fakeTexRunner{pass: func(_ context.Context, _ int, dir string) error {
				tc.pass(t, dir)
				return nil
			}}
			res, err := RunTex(context.Background(), f, fakeBinary, ws, "main.tex", TexRunOptions{})
			if !errors.Is(err, ErrTexReadBack) || !errors.Is(err, ErrTexFailed) || !strings.Contains(err.Error(), tc.diag) {
				t.Fatalf("err = %v, want ErrTexReadBack mentioning %q", err, tc.diag)
			}
			if strings.Contains(res.Log, "OUTSIDE-SECRET") || strings.Contains(err.Error(), "OUTSIDE-SECRET") {
				t.Fatal("the outside file was read back")
			}
			if res.PDFPath != "" {
				t.Fatalf("PDFPath set on failure: %q", res.PDFPath)
			}
		})
	}
}

func TestRunTex_LuaPreparesCacheAndConfig(t *testing.T) {
	ws := texWS(t)
	if err := ws.WriteFile("second.tex", []byte("x")); err != nil {
		t.Fatal(err)
	}
	f := &fakeTexRunner{pass: func(_ context.Context, n int, dir string) error {
		stem := "main"
		if n == 2 {
			stem = "second"
		}
		put(t, dir, stem+".pdf", fakePDF)
		return nil
	}}
	// Two runs in one workspace (split_per_node) both work.
	for _, main := range []string{"main.tex", "second.tex"} {
		if _, err := RunTex(context.Background(), f, fakeBinary, ws, main, TexRunOptions{}); err != nil {
			t.Fatalf("RunTex(%s): %v", main, err)
		}
	}
	info, err := os.Lstat(filepath.Join(ws.Dir, "luaotfload.conf"))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o444 {
		t.Errorf("luaotfload.conf mode %v, want 0444", info.Mode().Perm())
	}
	data, _ := os.ReadFile(filepath.Join(ws.Dir, "luaotfload.conf"))
	if !strings.Contains(string(data), "[db]") || !strings.Contains(string(data), "location-precedence = texmf") {
		t.Errorf("luaotfload.conf = %q", data)
	}
	for _, d := range []string{".texmf-var", ".texmf-config", ".tmp"} {
		if info, err := os.Lstat(filepath.Join(ws.Dir, d)); err != nil || !info.IsDir() {
			t.Errorf("%s not created: %v", d, err)
		}
	}

	// Other engines get the directories but no luaotfload.conf.
	ws2 := texWS(t)
	if _, err := RunTex(context.Background(), &fakeTexRunner{pass: okPass(t)}, absPath("/usr/bin/xelatex"), ws2, "main.tex", TexRunOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(ws2.Dir, "luaotfload.conf")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("xelatex run has a luaotfload.conf: %v", err)
	}
}

func TestRunTex_RefusesPlantedCacheDir(t *testing.T) {
	ws := texWS(t)
	symlinkOrSkip(t, t.TempDir(), filepath.Join(ws.Dir, ".texmf-var"))
	f := &fakeTexRunner{pass: okPass(t)}
	if _, err := RunTex(context.Background(), f, fakeBinary, ws, "main.tex", TexRunOptions{}); err == nil || f.count() != 0 {
		t.Fatalf("err %v, %d calls; want a refusal before any run", err, f.count())
	}
}

func TestOpenTexOutput(t *testing.T) {
	ws := texWS(t)
	put(t, ws.Dir, "main.pdf", fakePDF)
	f, err := ws.OpenTexOutput("main.pdf", 0)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(f)
	f.Close()
	if string(b) != fakePDF {
		t.Fatalf("read %q", b)
	}
	if _, err := ws.OpenTexOutput("main.pdf", 10); !errors.Is(err, errReadBackRefused) {
		t.Errorf("over maxSize: %v", err)
	}
	if _, err := ws.OpenTexOutput("../x.pdf", 0); err == nil {
		t.Error("path accepted")
	}
	symlinkOrSkip(t, filepath.Join(ws.Dir, "main.pdf"), filepath.Join(ws.Dir, "link.pdf"))
	if _, err := ws.OpenTexOutput("link.pdf", 0); !errors.Is(err, errReadBackRefused) {
		t.Errorf("symlink: %v", err)
	}
	_ = ws.Cleanup()
	if _, err := ws.OpenTexOutput("main.pdf", 0); !errors.Is(err, ErrWorkspaceClosed) {
		t.Errorf("closed: %v", err)
	}
}

func TestLastLines(t *testing.T) {
	for _, tc := range []struct {
		in   string
		n    int
		want string
	}{
		{"", 3, ""},
		{"a\nb\nc\n", 2, "b\nc"},
		{"a\nb", 5, "a\nb"},
		{"a\r\nb\r\n", 1, "b"},
	} {
		if got := lastLines(tc.in, tc.n); got != tc.want {
			t.Errorf("lastLines(%q, %d) = %q, want %q", tc.in, tc.n, got, tc.want)
		}
	}
}

// putSized writes a file of size bytes at the slash path name under dir.
func putSized(t testing.TB, dir, name string, size int) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, make([]byte, size), 0o644); err != nil {
		t.Fatal(err)
	}
}

// An explicit per-file cap below the largest placed asset is refused before any engine starts;
// a cap above it compiles (LW-173, ADR-0002 §5).
func TestRunTex_FileCapBelowLargestAssetIsRefused(t *testing.T) {
	ws := texWS(t)
	putSized(t, ws.Dir, "assets/img/photo.png", 2<<20)
	putSized(t, ws.Dir, "assets/small.png", 10)
	f := &fakeTexRunner{pass: okPass(t)}
	_, err := RunTex(context.Background(), f, fakeBinary, ws, "main.tex", TexRunOptions{FileSizeBytes: 1 << 20})
	if !errors.Is(err, ErrTexLimits) || errors.Is(err, ErrTexFailed) {
		t.Fatalf("err = %v, want ErrTexLimits (a validation error, not a failed run)", err)
	}
	for _, want := range []string{"1048576", "assets/img/photo.png", "2097152"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name %s", err, want)
		}
	}
	if f.count() != 0 {
		t.Fatalf("%d engine runs, want none", f.count())
	}
	if _, err := os.Lstat(filepath.Join(ws.Dir, texVarDirName)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the run was prepared (%v) before the limits were validated", err)
	}

	res, err := RunTex(context.Background(), f, fakeBinary, ws, "main.tex", TexRunOptions{FileSizeBytes: 3 << 20})
	if err != nil {
		t.Fatalf("cap of 3 MiB: %v", err)
	}
	if engines.TrampolineSupported() && res.Limits.FileSizeBytes != 3<<20 {
		t.Errorf("FileSizeBytes = %d, want 3 MiB", res.Limits.FileSizeBytes)
	}
	// The default cap (0) always passes validation.
	if _, err := RunTex(context.Background(), f, fakeBinary, ws, "main.tex", TexRunOptions{}); err != nil {
		t.Fatalf("default cap: %v", err)
	}
}

// The per-file cap check looks only at files the run wrote: a large file present before the
// first pass (an imported font, a seeded cache, an earlier run's output) is not a cap hit
// (LW-173, R-7).
func TestRunTex_FileCapCountsOnlyTeXWrittenFiles(t *testing.T) {
	if !engines.TrampolineSupported() {
		t.Skip("RLIMIT_FSIZE is not applied on this platform")
	}
	t.Run("pre-existing large file", func(t *testing.T) {
		ws := texWS(t)
		putSized(t, ws.Dir, "fonts/Big.otf", 8192)
		putSized(t, ws.Dir, "old-output.bin", 8192)
		f := &fakeTexRunner{pass: okPass(t)}
		if _, err := RunTex(context.Background(), f, fakeBinary, ws, "main.tex", TexRunOptions{FileSizeBytes: 4096}); err != nil {
			t.Fatalf("RunTex: %v", err)
		}
	})
	t.Run("pre-existing file rewritten at the cap", func(t *testing.T) {
		ws := texWS(t)
		putSized(t, ws.Dir, "main.aux", 10)
		f := &fakeTexRunner{pass: func(ctx context.Context, n int, dir string) error {
			putSized(t, dir, "main.aux", 4096)
			return okPass(t)(ctx, n, dir)
		}}
		_, err := RunTex(context.Background(), f, fakeBinary, ws, "main.tex", TexRunOptions{FileSizeBytes: 4096})
		if !errors.Is(err, ErrTexFileTooLarge) {
			t.Fatalf("err = %v, want ErrTexFileTooLarge", err)
		}
	})
}

// writeNoisePNG writes an opaque w×h PNG of random pixels, which does not compress.
func writeNoisePNG(t *testing.T, path string, w, h int) int64 {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	rnd := rand.New(rand.NewPCG(1, 2))
	for i := range img.Pix {
		img.Pix[i] = byte(rnd.Uint32())
		if i%4 == 3 {
			img.Pix[i] = 0xff
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Size()
}

// The card's acceptance case with a real engine: a document embedding a 2 MiB asset is refused
// with a 1 MiB cap and compiles with a 3 MiB cap (LUZ_TEX_SMOKE=1).
func TestRunTexSmoke_AssetAwareFileCap(t *testing.T) {
	bin := texSmoke(t, "pdflatex")
	ws := newWS(t, t.TempDir(), "smoke")
	size := writeNoisePNG(t, filepath.Join(ws.Dir, "assets", "noise.png"), 1000, 720)
	if size < 2<<20 || size >= 3<<20 {
		t.Fatalf("noise.png is %d bytes, want about 2 MiB", size)
	}
	doc := "\\documentclass{article}\n\\usepackage{graphicx}\n\\begin{document}\n" +
		"\\includegraphics[width=\\linewidth]{assets/noise.png}\n\\end{document}\n"
	if err := ws.WriteFile("main.tex", []byte(doc)); err != nil {
		t.Fatal(err)
	}
	_, err := RunTex(context.Background(), engines.ExecRunner{}, bin, ws, "main.tex", TexRunOptions{FileSizeBytes: 1 << 20})
	if !errors.Is(err, ErrTexLimits) {
		t.Fatalf("1 MiB cap: err = %v, want ErrTexLimits", err)
	}
	res, err := RunTex(context.Background(), engines.ExecRunner{}, bin, ws, "main.tex", TexRunOptions{FileSizeBytes: 3 << 20})
	if err != nil {
		t.Fatalf("3 MiB cap: %v", err)
	}
	f, err := ws.OpenTexOutput(filepath.Base(res.PDFPath), 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() < size {
		t.Errorf("PDF is %d bytes, smaller than the %d byte image it embeds", info.Size(), size)
	}
}
