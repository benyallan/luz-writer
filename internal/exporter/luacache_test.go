package exporter

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/benyallan/luz-writer/internal/compiler/engines"
)

// fakeLuaBinary is a real file named like a LuaTeX engine, so the cache key can stat it.
func fakeLuaBinary(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "bin", "lualatex")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Dir(p), "lualatex", "#!/bin/false\n")
	return p
}

func isWarmupDir(dir string) bool {
	return strings.Contains(filepath.ToSlash(dir), "/build/"+luaWarmupProfile+"-")
}

// luaPass plays lualatex: a warm-up run fills its per-run cache like luaotfload does.
func luaPass(t testing.TB, warmups *int) func(context.Context, int, string) error {
	return func(ctx context.Context, n int, dir string) error {
		if isWarmupDir(dir) {
			*warmups++
			names := filepath.Join(dir, texVarDirName, filepath.FromSlash(luaNamesDir))
			otl := filepath.Join(dir, texVarDirName, "luatex-cache", "generic", "fonts", "otl")
			for _, d := range []string{names, otl} {
				if err := os.MkdirAll(d, 0o755); err != nil {
					return err
				}
			}
			put(t, names, "luaotfload-names.luc.gz", "NAMES-DB")
			put(t, otl, "texgyrepagella-regular.luc", "FONT")
		}
		return okPass(t)(ctx, n, dir)
	}
}

// luaEntries lists the published entries (32 hex characters) of a cache root.
func luaEntries(root string) ([]string, error) {
	ents, err := os.ReadDir(root)
	var out []string
	for _, e := range ents {
		if len(e.Name()) == 32 && strings.Trim(e.Name(), "0123456789abcdef") == "" {
			out = append(out, filepath.Join(root, e.Name()))
		}
	}
	return out, err
}

func envMap(env []string) map[string]string {
	m := map[string]string{}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		m[k] = v
	}
	return m
}

func newTestLuaCache(t *testing.T) *LuaCache {
	t.Helper()
	c, err := NewLuaCache(filepath.Join(t.TempDir(), "luz-writer", "texmf-var"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = chmodTreeWritable(c.Root) })
	return c
}

// chmodTreeWritable lets t.TempDir remove a published, read-only entry.
func chmodTreeWritable(dir string) error {
	return filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err == nil && info.IsDir() {
			_ = os.Chmod(p, 0o755)
		}
		return nil
	})
}

func TestAppLuaCacheDir_UnderUserCacheDir(t *testing.T) {
	d, err := AppLuaCacheDir()
	if err != nil {
		t.Skipf("no user cache dir: %v", err)
	}
	uc, _ := os.UserCacheDir()
	if want := filepath.Join(uc, "luz-writer", "texmf-var"); d != want {
		t.Fatalf("AppLuaCacheDir = %q, want %q (ADR-0002 §6; engines.appCacheExemptDir uses the same)", d, want)
	}
}

func TestNewLuaCache_RejectsRelativeRoot(t *testing.T) {
	if _, err := NewLuaCache("rel/cache"); err == nil {
		t.Fatal("relative root accepted")
	}
}

func TestCheckLuaFontSet(t *testing.T) {
	good := LuaFontSet{Names: []string{"TeX Gyre Pagella", "Noto Serif CJK SC"}, Files: []string{"assets/fonts/Inter-Regular.otf", "x.ttf"}}
	if err := checkLuaFontSet(good); err != nil {
		t.Fatalf("valid set refused: %v", err)
	}
	for _, bad := range []LuaFontSet{
		{Names: []string{`Evil}\input{/etc/passwd}`}},
		{Names: []string{""}},
		{Names: []string{"a%b"}},
		{Files: []string{"../x.otf"}},
		{Files: []string{"/abs/x.otf"}},
		{Files: []string{"a//x.otf"}},
		{Files: []string{`a\x.otf`}},
		{Files: []string{"fonts/x.pfb"}},
		{Files: []string{"fonts/a}b.otf"}},
	} {
		if err := checkLuaFontSet(bad); !errors.Is(err, ErrLuaFontSet) {
			t.Errorf("%+v: err = %v, want ErrLuaFontSet", bad, err)
		}
	}
}

func TestLuaCacheKey_StableAndSensitive(t *testing.T) {
	bin := fakeLuaBinary(t)
	ws := texWS(t)
	if err := ws.WriteFile("assets/fonts/A.otf", []byte("font-a")); err != nil {
		t.Fatal(err)
	}
	root, _ := ws.rootHandle()
	version := "2023/08/31 v3.26"
	key := func(set LuaFontSet) string {
		t.Helper()
		k, err := luaCacheKey(bin, version, root, set)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	base := key(LuaFontSet{Names: []string{"B", "A"}, Files: []string{"assets/fonts/A.otf"}})
	if k := key(LuaFontSet{Names: []string{"A", "B", "A"}, Files: []string{"assets/fonts/A.otf"}}); k != base {
		t.Errorf("key depends on order or duplicates")
	}
	if k := key(LuaFontSet{Names: []string{"A"}, Files: []string{"assets/fonts/A.otf"}}); k == base {
		t.Errorf("key ignores the names")
	}
	if err := ws.WriteFile("assets/fonts/A.otf", []byte("font-a2")); err != nil {
		t.Fatal(err)
	}
	if k := key(LuaFontSet{Names: []string{"A", "B"}, Files: []string{"assets/fonts/A.otf"}}); k == base {
		t.Errorf("key ignores the imported font content")
	}
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(bin, later, later); err != nil {
		t.Fatal(err)
	}
	k1 := key(LuaFontSet{Names: []string{"A"}})
	if err := os.Chtimes(bin, later.Add(time.Hour), later.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if k2 := key(LuaFontSet{Names: []string{"A"}}); k1 == k2 {
		t.Errorf("key ignores an engine update")
	}
	k1 = key(LuaFontSet{Names: []string{"A"}})
	version = "2024/02/14 v3.28"
	if k2 := key(LuaFontSet{Names: []string{"A"}}); k1 == k2 {
		t.Errorf("key ignores a luaotfload update")
	}
}

// kpseRunner answers kpsewhich with the path in sty and gives every other call to EnvRunner.
type kpseRunner struct {
	engines.EnvRunner
	sty  string
	err  error
	runs []engines.RunOptions
}

func (k *kpseRunner) RunWith(ctx context.Context, opts engines.RunOptions, name string, args ...string) ([]byte, []byte, error) {
	if !strings.HasPrefix(filepath.Base(name), "kpsewhich") {
		return k.EnvRunner.RunWith(ctx, opts, name, args...)
	}
	k.runs = append(k.runs, opts)
	return []byte(k.sty + "\n"), nil, k.err
}

// fakeKpsewhich puts a file named like kpsewhich next to binary.
func fakeKpsewhich(t *testing.T, binary string) {
	t.Helper()
	name := "kpsewhich"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	put(t, filepath.Dir(binary), name, "")
}

// LW-184: a luaotfload update gets a new entry, although the engine and the font set are the same.
func TestRunTex_LuaotfloadUpdateMakesANewEntry(t *testing.T) {
	cache, bin, warmups := newTestLuaCache(t), fakeLuaBinary(t), 0
	fakeKpsewhich(t, bin)
	dir := t.TempDir()
	k := &kpseRunner{EnvRunner: &fakeTexRunner{pass: luaPass(t, &warmups)}, sty: filepath.Join(dir, "luaotfload.sty")}
	run := func(version string) {
		t.Helper()
		put(t, dir, "luaotfload.sty", "\\ifdefined\\ProvidesPackage\n  \\ProvidesPackage{luaotfload}%\n    ["+version+"  OpenType layout system]\n\\fi\n")
		ws := texWS(t)
		if _, err := RunTex(context.Background(), k, bin, ws, "main.tex", TexRunOptions{LuaCache: cache}); err != nil {
			t.Fatal(err)
		}
	}
	run("2023/08/31 v3.26")
	run("2023/08/31 v3.26")
	if warmups != 1 {
		t.Fatalf("%d warm-ups for one luaotfload version, want 1", warmups)
	}
	run("2024/02/14 v3.28")
	if entries, _ := luaEntries(cache.Root); warmups != 2 || len(entries) != 2 {
		t.Errorf("%d warm-ups and entries %q after the update, want 2 of each", warmups, entries)
	}
	for _, o := range k.runs {
		if o.Dir != cache.Root || envMap(o.Env)["HOME"] != cache.Root {
			t.Errorf("kpsewhich ran in %s with HOME %s, want the cache root %s", o.Dir, envMap(o.Env)["HOME"], cache.Root)
		}
	}
}

func TestLuaCache_LuaotfloadVersion(t *testing.T) {
	cache, bin, dir := newTestLuaCache(t), fakeLuaBinary(t), t.TempDir()
	k := &kpseRunner{sty: filepath.Join(dir, "luaotfload.sty")}
	check := func(what, want string) {
		t.Helper()
		if got := cache.luaotfloadVersion(context.Background(), k, bin); got != want {
			t.Errorf("%s: version %q, want %q", what, got, want)
		}
	}
	put(t, dir, "luaotfload.sty", "\\ProvidesPackage{luaotfload}[2020/01/01 v3.1 x]")
	check("no kpsewhich next to the engine", "")
	if len(k.runs) != 0 {
		t.Errorf("a missing kpsewhich was run")
	}
	fakeKpsewhich(t, bin)
	check("version on the same line", "2020/01/01 v3.1 x")
	k.err = errors.New("exit status 1")
	check("kpsewhich fails", "")
	k.err = nil
	put(t, dir, "luaotfload.sty", "\\ProvidesPackage{other}[2020/01/01 v3.1 x]")
	check("no version", "")
	k.sty = filepath.Join(dir, "missing.sty")
	check("missing file", "")
}

func TestLuaWarmupTeX(t *testing.T) {
	tex := luaWarmupTeX(LuaFontSet{Names: []string{"TeX Gyre Pagella"}, Files: []string{"assets/fonts/Inter.otf", "top.ttf"}})
	for _, want := range []string{
		`\usepackage{fontspec}`,
		`\IfFontExistsTF{TeX Gyre Pagella}{{\fontspec{TeX Gyre Pagella}\luzshapes}}{\luzmissing}`,
		`\typeout{LUZ-WARMUP-\detokenize{MISSING}-FONT}`,
		`{\fontspec{Inter.otf}[Path=assets/fonts/]\luzshapes}`,
		`{\fontspec{top.ttf}[Path=./]\luzshapes}`,
	} {
		if !strings.Contains(tex, want) {
			t.Errorf("warm-up TeX lacks %q:\n%s", want, tex)
		}
	}
	// An error context echoes source lines into the log; the marker must not be among them.
	if strings.Contains(tex, luaWarmupMissingMarker) {
		t.Errorf("the warm-up source spells the marker literally:\n%s", tex)
	}
}

func TestRunTex_LuaCacheWarmsOnceThenSeedsAndLayers(t *testing.T) {
	bin := fakeLuaBinary(t)
	cache := newTestLuaCache(t)
	warmups := 0
	f := &fakeTexRunner{pass: luaPass(t, &warmups)}
	opts := TexRunOptions{LuaCache: cache, FontSet: LuaFontSet{Names: []string{"TeX Gyre Pagella"}}}

	for run := 1; run <= 2; run++ {
		ws := texWS(t)
		calls := f.count()
		if _, err := RunTex(context.Background(), f, bin, ws, "main.tex", opts); err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
		if warmups != 1 {
			t.Fatalf("run %d: %d warm-ups, want exactly 1 per font set", run, warmups)
		}
		last := f.calls[len(f.calls)-1]
		if run == 1 && len(f.calls)-calls != 2 {
			t.Fatalf("run 1: %d engine calls, want the warm-up and the pass", len(f.calls)-calls)
		}
		if run == 2 && len(f.calls)-calls != 1 {
			t.Fatalf("run 2: %d engine calls, want only the pass", len(f.calls)-calls)
		}
		env := envMap(last.opts.Env)
		entries, _ := luaEntries(cache.Root)
		if len(entries) != 1 {
			t.Fatalf("cache entries %q, want one", entries)
		}
		entry := entries[0]
		texVar := filepath.Join(ws.Dir, texVarDirName)
		if env["TEXMFVAR"] != texVar {
			t.Errorf("TEXMFVAR = %q, want the per-run cache %q", env["TEXMFVAR"], texVar)
		}
		if want := texVar + string(filepath.ListSeparator) + entry; env["TEXMFCACHE"] != want {
			t.Errorf("TEXMFCACHE = %q, want %q", env["TEXMFCACHE"], want)
		}
		conf, _ := os.ReadFile(filepath.Join(ws.Dir, luaotfloadConf))
		if string(conf) != luaotfloadSeededConfData {
			t.Errorf("luaotfload.conf = %q, want update-live = false", conf)
		}
		seeded, err := os.ReadFile(filepath.Join(texVar, filepath.FromSlash(luaNamesDir), "luaotfload-names.luc.gz"))
		if err != nil || string(seeded) != "NAMES-DB" {
			t.Errorf("names DB not seeded into the per-run cache: %q %v", seeded, err)
		}
	}
	// The warm-up's own workspace is gone; only the entry and the empty build dir remain.
	if left, _ := filepath.Glob(filepath.Join(cache.Root, "build", "*")); len(left) != 0 {
		t.Errorf("warm-up workspaces left: %q", left)
	}
}

func TestRunTex_WarmupRunsLikeANormalRun(t *testing.T) {
	bin := fakeLuaBinary(t)
	cache := newTestLuaCache(t)
	warmups := 0
	f := &fakeTexRunner{pass: luaPass(t, &warmups)}
	opts := TexRunOptions{
		LuaCache: cache, FontSet: LuaFontSet{Names: []string{"X"}},
		AddressSpaceBytes: 3 << 30, FileSizeBytes: 2 << 30, HasCustomTeX: true,
		TrustConfirmed: func(string) bool { return true },
	}
	if _, err := RunTex(context.Background(), f, bin, texWS(t), "main.tex", opts); err != nil {
		t.Fatal(err)
	}
	warm, run := f.calls[0], f.calls[1]
	if !isWarmupDir(warm.opts.Dir) || !strings.HasPrefix(warm.opts.Dir, cache.Root+string(filepath.Separator)) {
		t.Fatalf("warm-up dir %q is not a staging dir inside the app cache", warm.opts.Dir)
	}
	if warm.name != run.name || strings.Join(warm.args, " ") != strings.Join(run.args, " ") {
		t.Errorf("warm-up command %q %q differs from the run's %q %q", warm.name, warm.args, run.name, run.args)
	}
	if *warm.opts.Limits != *run.opts.Limits {
		t.Errorf("warm-up limits %+v differ from the run's %+v", *warm.opts.Limits, *run.opts.Limits)
	}
	// Same §2 environment, built for its own build dir; the app cache is not layered into it.
	we := envMap(warm.opts.Env)
	if we["TEXMFVAR"] != filepath.Join(warm.opts.Dir, texVarDirName) || we["TEXMFCACHE"] != we["TEXMFVAR"] {
		t.Errorf("warm-up TEXMFVAR %q TEXMFCACHE %q", we["TEXMFVAR"], we["TEXMFCACHE"])
	}
	if len(we) != len(envMap(run.opts.Env)) {
		t.Errorf("warm-up env %q and run env %q differ in keys", warm.opts.Env, run.opts.Env)
	}
}

func TestRunTex_PublishedEntryIsReadOnly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX modes")
	}
	bin := fakeLuaBinary(t)
	cache := newTestLuaCache(t)
	warmups := 0
	f := &fakeTexRunner{pass: luaPass(t, &warmups)}
	if _, err := RunTex(context.Background(), f, bin, texWS(t), "main.tex",
		TexRunOptions{LuaCache: cache, FontSet: LuaFontSet{Names: []string{"X"}}}); err != nil {
		t.Fatal(err)
	}
	entries, _ := luaEntries(cache.Root)
	if len(entries) != 1 {
		t.Fatalf("entries %q", entries)
	}
	err := filepath.Walk(entries[0], func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		want := luaEntryFilePerm
		if info.IsDir() {
			want = luaEntryDirPerm
		}
		if info.Mode().Perm() != want {
			t.Errorf("%s: mode %v, want %v", p, info.Mode().Perm(), want)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() != 0 {
		names := filepath.Join(entries[0], filepath.FromSlash(luaNamesDir))
		if err := os.WriteFile(filepath.Join(names, "planted.luc"), []byte("x"), 0o644); err == nil {
			t.Error("a write into the published entry succeeded")
		}
		if err := os.WriteFile(filepath.Join(names, "luaotfload-names.luc.gz"), []byte("x"), 0o644); err == nil {
			t.Error("the names DB of the entry could be overwritten")
		}
	}
}

func TestRunTex_WarmupFailureFallsBackToColdCache(t *testing.T) {
	bin := fakeLuaBinary(t)
	cache := newTestLuaCache(t)
	f := &fakeTexRunner{pass: func(ctx context.Context, n int, dir string) error {
		if isWarmupDir(dir) {
			put(t, dir, "main.log", "! Emergency stop.\n")
			return errors.New("engine crashed")
		}
		return okPass(t)(ctx, n, dir)
	}}
	ws := texWS(t)
	if _, err := RunTex(context.Background(), f, bin, ws, "main.tex",
		TexRunOptions{LuaCache: cache, FontSet: LuaFontSet{Names: []string{"X"}}}); err != nil {
		t.Fatalf("RunTex: %v", err)
	}
	env := envMap(f.calls[len(f.calls)-1].opts.Env)
	if env["TEXMFCACHE"] != filepath.Join(ws.Dir, texVarDirName) {
		t.Errorf("TEXMFCACHE = %q, want the cold per-run cache only", env["TEXMFCACHE"])
	}
	if conf, _ := os.ReadFile(filepath.Join(ws.Dir, luaotfloadConf)); string(conf) != luaotfloadConfData {
		t.Errorf("luaotfload.conf = %q, want the cold config (no update-live = false)", conf)
	}
	if entries, _ := luaEntries(cache.Root); len(entries) != 0 {
		t.Errorf("a failed warm-up published %q", entries)
	}
}

func TestRunTex_LuaCacheIgnoredForOtherEngines(t *testing.T) {
	cache := newTestLuaCache(t)
	f := &fakeTexRunner{pass: okPass(t)}
	ws := texWS(t)
	if _, err := RunTex(context.Background(), f, absPath("/opt/texlive/bin/xelatex"), ws, "main.tex",
		TexRunOptions{LuaCache: cache, FontSet: LuaFontSet{Names: []string{"X"}}}); err != nil {
		t.Fatal(err)
	}
	if f.count() != 1 {
		t.Fatalf("%d calls, want no warm-up for xelatex", f.count())
	}
	if _, err := os.Lstat(filepath.Join(ws.Dir, luaotfloadConf)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("luaotfload.conf written for xelatex")
	}
}

func TestRunTex_InvalidFontSetRefused(t *testing.T) {
	f := &fakeTexRunner{pass: okPass(t)}
	_, err := RunTex(context.Background(), f, fakeLuaBinary(t), texWS(t), "main.tex",
		TexRunOptions{LuaCache: newTestLuaCache(t), FontSet: LuaFontSet{Names: []string{`x}\input{/etc/passwd`}}})
	if !errors.Is(err, ErrLuaFontSet) || f.count() != 0 {
		t.Fatalf("err = %v after %d calls, want ErrLuaFontSet before any engine run", err, f.count())
	}
}

func TestPublishLuaEntry_RefusesLinksAndKeepsExisting(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks")
	}
	mk := func(t *testing.T) string {
		src := filepath.Join(t.TempDir(), "var")
		names := filepath.Join(src, filepath.FromSlash(luaNamesDir))
		if err := os.MkdirAll(names, 0o755); err != nil {
			t.Fatal(err)
		}
		put(t, names, "luaotfload-names.luc.gz", "DB")
		return src
	}
	t.Run("symlink", func(t *testing.T) {
		src := mk(t)
		if err := os.Symlink("/etc/passwd", filepath.Join(src, "luatex-cache", "evil.luc")); err != nil {
			t.Fatal(err)
		}
		entry := filepath.Join(t.TempDir(), "entry")
		if err := new(LuaCache).publish(src, entry); !errors.Is(err, errReadBackRefused) {
			t.Fatalf("err = %v, want a refusal", err)
		}
		if _, err := os.Lstat(entry); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("entry published")
		}
	})
	t.Run("no names DB", func(t *testing.T) {
		src := filepath.Join(t.TempDir(), "var")
		if err := os.MkdirAll(src, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := new(LuaCache).publish(src, filepath.Join(t.TempDir(), "entry")); err == nil {
			t.Fatal("an empty warm-up cache was published")
		}
	})
	t.Run("existing entry wins", func(t *testing.T) {
		entry := filepath.Join(t.TempDir(), "entry")
		first := mk(t)
		if err := new(LuaCache).publish(first, entry); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = chmodTreeWritable(entry) })
		if err := new(LuaCache).publish(mk(t), entry); err != nil {
			t.Fatalf("second publish: %v", err)
		}
	})
}

// --- Opt-in real engine runs (LUZ_TEX_SMOKE=1) ---

const luaFontDoc = `\documentclass{article}
\usepackage{fontspec}
\setmainfont{TeX Gyre Pagella}
\begin{document}
Hello \textbf{bold} \textit{italic} \textbf{\textit{both}}.
\end{document}
`

// smokeLuaCache returns a LuaCache at the default location of Linux, with XDG_CACHE_HOME pointed at a
// fresh dir under home, so the root lies under home like in production and the Landlock grant
// needs the app cache exemption.
func smokeLuaCache(t *testing.T) *LuaCache {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home dir")
	}
	base := filepath.Join(home, ".cache")
	if err := os.MkdirAll(base, 0o700); err != nil {
		t.Skip(err)
	}
	xdg, err := os.MkdirTemp(base, "luz-lw162-smoke-")
	if err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() {
		_ = chmodTreeWritable(xdg)
		_ = os.RemoveAll(xdg)
	})
	t.Setenv("XDG_CACHE_HOME", xdg)
	// The default root on Linux. macOS ignores XDG_CACHE_HOME, and the default there is the real
	// cache of the user, which a test must not touch (LW-292).
	c, err := NewLuaCache(filepath.Join(xdg, luaCacheAppDir, luaCacheVarDir))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(c.Root, home+string(filepath.Separator)) {
		t.Fatalf("cache root %s is not under home", c.Root)
	}
	return c
}

func TestLuaCacheSmoke_SecondRunFasterFromAppCache(t *testing.T) {
	bin := texSmoke(t, "lualatex")
	cache := smokeLuaCache(t)
	opts := TexRunOptions{LuaCache: cache, FontSet: LuaFontSet{Names: []string{"TeX Gyre Pagella"}}}

	start := time.Now()
	_, cold, err := smokeRun(t, bin, luaFontDoc, TexRunOptions{})
	if err != nil {
		t.Fatalf("cold run without app cache: %v", err)
	}
	coldDur := time.Since(start)

	start = time.Now()
	_, first, err := smokeRun(t, bin, luaFontDoc, opts)
	if err != nil {
		t.Fatalf("first run (warm-up): %v", err)
	}
	firstDur := time.Since(start)

	start = time.Now()
	ws2, second, err := smokeRun(t, bin, luaFontDoc, opts)
	if err != nil {
		t.Fatalf("second run: %v", err)
	}
	secondDur := time.Since(start)

	t.Logf("cold (no app cache) %v in %d passes; first export incl. warm-up %v in %d passes; second export %v in %d passes; sandbox %s / %s / %s",
		coldDur.Round(time.Millisecond), cold.Passes, firstDur.Round(time.Millisecond), first.Passes,
		secondDur.Round(time.Millisecond), second.Passes, cold.SandboxLevel, first.SandboxLevel, second.SandboxLevel)
	// The second export skips the names DB build (E15). Each pass still loads the fonts, so
	// the gain is the build time, not a ratio: require at least a quarter off both runs.
	if secondDur*4 > firstDur*3 {
		t.Errorf("second export %v is not measurably faster than the first %v", secondDur, firstDur)
	}
	if secondDur*4 > coldDur*3 {
		t.Errorf("second export %v is not measurably faster than a cold run %v", secondDur, coldDur)
	}
	// The per-font tables came from the read-only layer: luaotfload wrote none into the
	// per-run cache, which holds only the seeded names DB.
	otl := filepath.Join(ws2.Dir, texVarDirName, "luatex-cache", "generic", "fonts", "otl")
	if ents, _ := os.ReadDir(otl); len(ents) != 0 {
		t.Errorf("the second run rebuilt %d font tables instead of reading the app cache", len(ents))
	}
	if !strings.Contains(second.Log, "Output written on main.pdf") {
		t.Errorf("no PDF in the log:\n%s", lastLines(second.Log, 20))
	}
}

func TestLuaCacheSmoke_NormalRunCannotWriteAppCache(t *testing.T) {
	bin := texSmoke(t, "lualatex")
	cache := smokeLuaCache(t)
	opts := TexRunOptions{LuaCache: cache, FontSet: LuaFontSet{Names: []string{"TeX Gyre Pagella"}}}
	if _, _, err := smokeRun(t, bin, luaFontDoc, opts); err != nil {
		t.Fatalf("warm-up run: %v", err)
	}
	entries, _ := luaEntries(cache.Root)
	if len(entries) != 1 {
		t.Fatalf("entries %q", entries)
	}
	entry := entries[0]
	names := filepath.Join(entry, filepath.FromSlash(luaNamesDir))
	// Document Lua (E5) tries to plant a file, overwrite the names DB, remove it and create a
	// dir in the app cache entry, then reports what worked.
	doc := `\documentclass{article}
\usepackage{fontspec}
\setmainfont{TeX Gyre Pagella}
\begin{document}
\directlua{
  local res = {}
  local f = io.open("` + entry + `/planted.luc", "w")
  if f then f:write("x") f:close() res[\string#res+1] = "PLANT-OK" end
  local g = io.open("` + names + `/luaotfload-names.luc.gz", "w")
  if g then g:close() res[\string#res+1] = "OVERWRITE-OK" end
  if os.remove("` + names + `/luaotfload-lookup-cache.lua") then res[\string#res+1] = "REMOVE-OK" end
  if lfs.mkdir("` + entry + `/newdir") then res[\string#res+1] = "MKDIR-OK" end
  texio.write_nl("LUZRESULT:" .. table.concat(res, ",") .. ":END")
}
x
\end{document}
`
	_, res, err := smokeRun(t, bin, doc, opts)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if !strings.Contains(res.Log, "LUZRESULT::END") {
		t.Errorf("a normal run wrote to the app cache: %s", between(res.Log, "LUZRESULT:", ":END"))
	}
	for _, p := range []string{filepath.Join(entry, "planted.luc"), filepath.Join(entry, "newdir")} {
		if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s exists after the run", p)
		}
	}
	if info, err := os.Stat(filepath.Join(names, "luaotfload-names.luc.gz")); err != nil || info.Size() == 0 {
		t.Errorf("names DB damaged: %v", err)
	}
	t.Logf("sandbox %s; app cache entry under home: %s", res.SandboxLevel, entry)
}

// flatFontspec joins the lines of the fontspec messages in log: TeX Live 2026 breaks them at other
// places than older versions.
func flatFontspec(log string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(log, "(fontspec)", "")), " ")
}

func between(s, a, b string) string {
	_, rest, ok := strings.Cut(s, a)
	if !ok {
		return "(marker missing)"
	}
	out, _, _ := strings.Cut(rest, b)
	return out
}

func TestLuaCacheSmoke_MissingFontIsCleanFontspecError(t *testing.T) {
	bin := texSmoke(t, "lualatex")
	cache := smokeLuaCache(t)
	doc := strings.Replace(luaFontDoc, "TeX Gyre Pagella", "ZzLuzNoSuchFont", 1)
	_, res, err := smokeRun(t, bin, doc, TexRunOptions{LuaCache: cache, FontSet: LuaFontSet{Names: []string{"ZzLuzNoSuchFont"}}})
	if !errors.Is(err, ErrTexFailed) {
		t.Fatalf("err = %v, want a failed run", err)
	}
	if want := `Package fontspec Error: The font "ZzLuzNoSuchFont" cannot be found`; !strings.Contains(flatFontspec(res.Log), want) {
		t.Fatalf("log lacks %q:\n%s", want, lastLines(res.Log, 30))
	}
	for _, bad := range []string{"Permission denied", "attempt to index a nil value"} {
		if strings.Contains(res.Log, bad) {
			t.Errorf("log has %q, not a clean fontspec error", bad)
		}
	}
	// LW-177: a set with a missing font is never published, so installing it later works.
	if entries, _ := luaEntries(cache.Root); len(entries) != 0 {
		t.Errorf("the warm-up published the set with a missing font: %q", entries)
	}
	t.Logf("sandbox %s", res.SandboxLevel)
	if lvl := engines.SandboxLevel(); res.SandboxLevel != lvl {
		t.Errorf("run level %s, machine level %s", res.SandboxLevel, lvl)
	}
}

// --- LW-177: invalidation, sealing, eviction and orphans ---

// luaPassMissing is luaPass whose warm-up reports a missing font while *missing is true.
func luaPassMissing(t testing.TB, warmups *int, missing *bool) func(context.Context, int, string) error {
	inner := luaPass(t, warmups)
	return func(ctx context.Context, n int, dir string) error {
		if err := inner(ctx, n, dir); err != nil {
			return err
		}
		if isWarmupDir(dir) && *missing {
			put(t, dir, "main.log", luaWarmupMissingMarker+"\n"+fakeLogDone)
		}
		return nil
	}
}

func TestRunTex_WarmupWithMissingFontPublishesNothingThenFindsTheInstalledFont(t *testing.T) {
	bin := fakeLuaBinary(t)
	cache := newTestLuaCache(t)
	warmups, missing := 0, true
	f := &fakeTexRunner{pass: luaPassMissing(t, &warmups, &missing)}
	// The same font set both times: the key does not change when the font is installed.
	opts := TexRunOptions{LuaCache: cache, FontSet: LuaFontSet{Names: []string{"Late Font"}}}

	ws := texWS(t)
	if _, err := RunTex(context.Background(), f, bin, ws, "main.tex", opts); err != nil {
		t.Fatalf("run 1: %v", err)
	}
	if entries, _ := luaEntries(cache.Root); len(entries) != 0 {
		t.Fatalf("a warm-up with a missing font published %q", entries)
	}
	if conf, _ := os.ReadFile(filepath.Join(ws.Dir, luaotfloadConf)); string(conf) != luaotfloadConfData {
		t.Errorf("run 1 luaotfload.conf = %q, want the cold config (live update on)", conf)
	}
	if left, _ := filepath.Glob(filepath.Join(cache.Root, ".stage-*")); len(left) != 0 {
		t.Errorf("stage dirs left: %q", left)
	}

	missing = false // the user installs the font
	ws = texWS(t)
	if _, err := RunTex(context.Background(), f, bin, ws, "main.tex", opts); err != nil {
		t.Fatalf("run 2: %v", err)
	}
	if warmups != 2 {
		t.Errorf("%d warm-ups, want a new one after the font was installed", warmups)
	}
	if entries, _ := luaEntries(cache.Root); len(entries) != 1 {
		t.Fatalf("entries %q, want one once the font exists", entries)
	}
	if conf, _ := os.ReadFile(filepath.Join(ws.Dir, luaotfloadConf)); string(conf) != luaotfloadSeededConfData {
		t.Errorf("run 2 luaotfload.conf = %q, want the seeded config", conf)
	}
}

// runFontSets runs one export per font set name and returns the entry count after each.
func runFontSets(t *testing.T, cache *LuaCache, names ...string) []int {
	t.Helper()
	bin := fakeLuaBinary(t)
	warmups := 0
	f := &fakeTexRunner{pass: luaPass(t, &warmups)}
	var counts []int
	for _, n := range names {
		opts := TexRunOptions{LuaCache: cache, FontSet: LuaFontSet{Names: []string{n}}}
		if _, err := RunTex(context.Background(), f, bin, texWS(t), "main.tex", opts); err != nil {
			t.Fatalf("font set %q: %v", n, err)
		}
		entries, _ := luaEntries(cache.Root)
		counts = append(counts, len(entries))
	}
	return counts
}

func TestLuaCache_StaysUnderTheCapLRU(t *testing.T) {
	cache := newTestLuaCache(t)
	cache.MaxEntries = 3
	cache.inUseGrace = time.Nanosecond // nothing counts as in use
	counts := runFontSets(t, cache, "A", "B", "C", "D", "E", "F", "G")
	for i, n := range counts {
		if n > 3 {
			t.Errorf("after font set %d: %d entries, cap 3", i+1, n)
		}
	}
	if counts[len(counts)-1] != 3 {
		t.Errorf("final entries %d, want 3", counts[len(counts)-1])
	}
	// Which entries survive is covered by TestLuaCache_EvictsLeastRecentlyUsed.
	if left, _ := filepath.Glob(filepath.Join(cache.Root, luaTombPrefix+"*")); len(left) != 0 {
		t.Errorf("tombs left: %q", left)
	}
}

func TestLuaCache_EvictsLeastRecentlyUsed(t *testing.T) {
	cache := newTestLuaCache(t)
	cache.MaxEntries = 2
	cache.inUseGrace = time.Nanosecond
	bin := fakeLuaBinary(t)
	warmups := 0
	f := &fakeTexRunner{pass: luaPass(t, &warmups)}
	run := func(n string) {
		t.Helper()
		if _, err := RunTex(context.Background(), f, bin, texWS(t), "main.tex",
			TexRunOptions{LuaCache: cache, FontSet: LuaFontSet{Names: []string{n}}}); err != nil {
			t.Fatal(err)
		}
	}
	run("A")
	run("B")
	run("A") // A is now more recent than B
	run("C") // evicts B
	if warmups != 3 {
		t.Fatalf("%d warm-ups, want 3", warmups)
	}
	run("A")
	if warmups != 3 {
		t.Errorf("A was evicted although it was used more recently than B")
	}
	run("B")
	if warmups != 4 {
		t.Errorf("B, the least recently used, was not evicted")
	}
}

func TestLuaCache_EvictionSparesEntriesInUse(t *testing.T) {
	cache := newTestLuaCache(t) // default in-use grace: one hour
	cache.MaxEntries = 2
	counts := runFontSets(t, cache, "A", "B", "C", "D")
	if counts[3] != 4 {
		t.Fatalf("entries %v: entries used within the grace were evicted", counts)
	}
	// Age one entry past the grace: the next publish evicts it, and only it, because the
	// other entries are still in use.
	entries, _ := luaEntries(cache.Root)
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(entries[0], old, old); err != nil {
		t.Fatal(err)
	}
	if got := runFontSets(t, cache, "E"); got[0] != 4 {
		t.Errorf("entries %d after the publish, want 4 (5 minus the one out of use)", got[0])
	}
	if _, err := os.Lstat(entries[0]); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the entry out of use was kept: %v", err)
	}
}

// LW-184: the grace grows with the time limits of the run that uses the entry, whatever the limits
// of the run that evicts.
func TestLuaCache_GraceScalesWithTheRunLimits(t *testing.T) {
	const passes = MaxTexPasses
	for _, tc := range []struct{ pass, want time.Duration }{
		{0, 0},
		{time.Second, 0},
		{DefaultTexPassTimeout, 0},
		{time.Hour, passes * (time.Hour - DefaultTexPassTimeout)},
		{24 * time.Hour, passes * (24*time.Hour - DefaultTexPassTimeout)},
		{1<<63 - 1, maxLuaClaim},
	} {
		if got := luaClaim(TexRunOptions{PassTimeout: tc.pass}); got != tc.want {
			t.Errorf("pass timeout %v: claim %v, want %v", tc.pass, got, tc.want)
		}
	}

	cache := newTestLuaCache(t)
	cache.MaxEntries = 1
	bin, warmups := fakeLuaBinary(t), 0
	f := &fakeTexRunner{pass: luaPass(t, &warmups)}
	run := func(font string, pass time.Duration) {
		t.Helper()
		opts := TexRunOptions{LuaCache: cache, PassTimeout: pass, FontSet: LuaFontSet{Names: []string{font}}}
		if _, err := RunTex(context.Background(), f, bin, texWS(t), "main.tex", opts); err != nil {
			t.Fatal(err)
		}
	}
	// ageAll makes every entry look as if its run had started d earlier.
	ageAll := func(d time.Duration) {
		t.Helper()
		entries, _ := luaEntries(cache.Root)
		for _, e := range entries {
			info, err := os.Lstat(e)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(e, time.Time{}, info.ModTime().Add(-d)); err != nil {
				t.Fatal(err)
			}
		}
	}
	run("Long", 2*time.Hour) // may take 6 h, with the entry it has just made
	run("Long", 0)           // a shorter run of the same entry does not shorten that
	run("Cached", 0)
	run("Cached", 2*time.Hour) // may take 6 h, with an entry of an earlier run
	ageAll(5 * time.Hour)
	run("Short", 0)
	if entries, _ := luaEntries(cache.Root); len(entries) != 3 {
		t.Fatalf("%d entries, want 3: a run that may take 6 h lost its entry after 5 h", len(entries))
	}
	ageAll(2*time.Hour + time.Minute)
	run("Other", 0)
	if entries, _ := luaEntries(cache.Root); len(entries) != 1 {
		t.Errorf("%d entries, want only the new one once the grace is over", len(entries))
	}
}

// LW-318: a run keeps the later claim of a longer run, unless no run can have made it.
func TestTouchLuaEntry_KeepsTheLongerClaim(t *testing.T) {
	long := TexRunOptions{PassTimeout: 2 * time.Hour}
	for _, tc := range []struct {
		name  string
		ahead time.Duration // of the time already on the entry
		opts  TexRunOptions
		want  time.Duration
	}{
		{"old entry", -48 * time.Hour, TexRunOptions{}, 0},
		{"claim of a longer run", luaClaim(long), TexRunOptions{}, luaClaim(long)},
		{"claim of a shorter run", time.Hour, long, luaClaim(long)},
		{"longest claim", maxLuaClaim - time.Minute, long, maxLuaClaim - time.Minute},
		{"clock was wrong", maxLuaClaim + time.Hour, TexRunOptions{}, 0},
		{"clock was wrong, long run", 10 * maxLuaClaim, long, luaClaim(long)},
	} {
		entry := t.TempDir()
		start := time.Now()
		if err := os.Chtimes(entry, time.Time{}, start.Add(tc.ahead)); err != nil {
			t.Fatal(err)
		}
		touchLuaEntry(entry, tc.opts)
		info, err := os.Lstat(entry)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.ModTime().Sub(start); (got - tc.want).Abs() > 30*time.Second {
			t.Errorf("%s: the entry is used until %v ahead, want %v", tc.name, got, tc.want)
		}
	}
	touchLuaEntry(filepath.Join(t.TempDir(), "absent"), long) // ignored
}

func TestLuaCache_BuryPutsBackAClaimedEntry(t *testing.T) {
	cache := newTestLuaCache(t)
	runFontSets(t, cache, "A")
	entries, _ := luaEntries(cache.Root)
	touchLuaEntry(entries[0], TexRunOptions{}) // a concurrent run claims it while the eviction decides
	if err := cache.bury(entries[0], true); !errors.Is(err, errLuaEntryInUse) {
		t.Fatalf("bury = %v, want errLuaEntryInUse", err)
	}
	if !luaEntryReady(entries[0]) || !luaEntrySealed(entries[0]) {
		t.Error("the claimed entry was not put back whole")
	}
	if left, _ := filepath.Glob(filepath.Join(cache.Root, luaTombPrefix+"*")); len(left) != 0 {
		t.Errorf("tombs left: %q", left)
	}
}

func TestLuaCache_SeedRetriesWhileAnEntryIsPutBack(t *testing.T) {
	cache := newTestLuaCache(t)
	runFontSets(t, cache, "A")
	entries, _ := luaEntries(cache.Root)
	entry := entries[0]
	tomb := filepath.Join(cache.Root, luaTombPrefix+"x")
	if err := renameLuaEntry(os.Rename, entry, tomb); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		time.Sleep(luaSeedRetryDelay / 2)
		done <- renameLuaEntry(os.Rename, tomb, entry)
	}()
	ws := texWS(t)
	root, err := os.OpenRoot(ws.Dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := makeRunDirs(root); err != nil {
		t.Fatal(err)
	}
	if err := seedLuaNames(root, entry); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestNewLuaCache_RemovesOrphans(t *testing.T) {
	cache := newTestLuaCache(t)
	old := time.Now().Add(-48 * time.Hour)
	mk := func(rel string, readOnly bool, mtime time.Time) string {
		t.Helper()
		p := filepath.Join(cache.Root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Join(p, "sub"), 0o755); err != nil {
			t.Fatal(err)
		}
		put(t, filepath.Join(p, "sub"), "f", "x")
		if readOnly {
			if err := makeTreeReadOnly(p); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Chtimes(p, mtime, mtime); err != nil {
			t.Fatal(err)
		}
		return p
	}
	oldWarm := mk("build/warmup-20261201T000000Z-aaaaaa", false, old)
	newWarm := mk("build/warmup-20261213T000000Z-bbbbbb", false, time.Now())
	otherBuild := mk("build/pdf-20261201T000000Z-cccccc", false, old)
	oldStage := mk(".stage-old", true, old)
	newStage := mk(".stage-new", true, time.Now())
	oldTomb := mk(".evict-old", true, old)
	if _, err := NewLuaCache(cache.Root); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{oldWarm, oldStage, oldTomb} {
		if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("orphan %s kept", p)
		}
	}
	for _, p := range []string{newWarm, newStage, otherBuild} {
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("%s removed: %v", p, err)
		}
	}
}

func TestNewLuaCache_TightensAnExistingRoot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX modes")
	}
	root := filepath.Join(t.TempDir(), "texmf-var")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(root, 0o777); err != nil {
		t.Fatal(err)
	}
	if _, err := NewLuaCache(root); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != luaCacheDirPerm {
		t.Errorf("root mode %v, want %v", info.Mode().Perm(), luaCacheDirPerm)
	}
}

func TestRunTex_WritableEntryIsDiscardedAndRebuilt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX modes")
	}
	bin := fakeLuaBinary(t)
	cache := newTestLuaCache(t)
	warmups := 0
	f := &fakeTexRunner{pass: luaPass(t, &warmups)}
	opts := TexRunOptions{LuaCache: cache, FontSet: LuaFontSet{Names: []string{"X"}}}
	if _, err := RunTex(context.Background(), f, bin, texWS(t), "main.tex", opts); err != nil {
		t.Fatal(err)
	}
	entries, _ := luaEntries(cache.Root)
	// An older build crashed between its rename and its chmod: the entry is writable, and a
	// run planted a file in it.
	if err := chmodTreeWritable(entries[0]); err != nil {
		t.Fatal(err)
	}
	planted := filepath.Join(entries[0], "planted.luc")
	put(t, entries[0], "planted.luc", "x")
	if _, err := RunTex(context.Background(), f, bin, texWS(t), "main.tex", opts); err != nil {
		t.Fatal(err)
	}
	if warmups != 2 {
		t.Errorf("%d warm-ups, want the writable entry rebuilt", warmups)
	}
	if _, err := os.Lstat(planted); !errors.Is(err, os.ErrNotExist) {
		t.Error("the planted file survived")
	}
	if !luaEntrySealed(entries[0]) {
		t.Error("the rebuilt entry is not read-only")
	}
}

func TestPublishLuaEntry_NeverVisibleWritable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX modes")
	}
	src := filepath.Join(t.TempDir(), "var")
	names := filepath.Join(src, filepath.FromSlash(luaNamesDir))
	if err := os.MkdirAll(names, 0o755); err != nil {
		t.Fatal(err)
	}
	put(t, names, "luaotfload-names.luc.gz", "DB")
	parent := t.TempDir()
	entry := filepath.Join(parent, "0123456789abcdef0123456789abcdef")
	t.Cleanup(func() { _ = chmodTreeWritable(parent) })
	if err := new(LuaCache).publish(src, entry); err != nil {
		t.Fatal(err)
	}
	if !luaEntrySealed(entry) {
		t.Error("published entry is writable")
	}
	if left, _ := filepath.Glob(filepath.Join(parent, luaStagePrefix+"*")); len(left) != 0 {
		t.Errorf("stage dirs left: %q", left)
	}
}

// TestLuaCacheSmoke_MissingFontThenImportedFontSucceeds is the acceptance flow of LW-177: an
// export whose font is missing fails cleanly and caches nothing; the user then imports the font
// into the project, and the next export succeeds with no manual cache clear, and is cached.
func TestLuaCacheSmoke_MissingFontThenImportedFontSucceeds(t *testing.T) {
	bin := texSmoke(t, "lualatex")
	cache := smokeLuaCache(t)
	const missing = "ZzLuzLateFont"

	doc := strings.Replace(luaFontDoc, "TeX Gyre Pagella", missing, 1)
	_, res, err := smokeRun(t, bin, doc, TexRunOptions{LuaCache: cache, FontSet: LuaFontSet{Names: []string{missing}}})
	if !errors.Is(err, ErrTexFailed) || !strings.Contains(flatFontspec(res.Log), `The font "`+missing+`" cannot be found`) {
		t.Fatalf("missing font: err = %v, want a clean fontspec error:\n%s", err, lastLines(res.Log, 20))
	}
	if entries, _ := luaEntries(cache.Root); len(entries) != 0 {
		t.Fatalf("the set with a missing font was published: %q", entries)
	}

	// Install: the project imports the font file, and the profile's main font refers to it.
	font, err := exec.Command("kpsewhich", "Comfortaa-Regular.ttf").Output()
	if err != nil || len(strings.TrimSpace(string(font))) == 0 {
		t.Skip("no Comfortaa-Regular.ttf in the TeX trees to import")
	}
	data, err := os.ReadFile(strings.TrimSpace(string(font)))
	if err != nil {
		t.Fatal(err)
	}
	const rel = "assets/fonts/LateFont.ttf"
	set := LuaFontSet{Files: []string{rel}}
	docImported := strings.Replace(luaFontDoc, `\setmainfont{TeX Gyre Pagella}`,
		`\setmainfont{LateFont.ttf}[Path=assets/fonts/]`, 1)
	for run := 1; run <= 2; run++ {
		ws := newWS(t, t.TempDir(), "smoke")
		if err := ws.WriteFile("main.tex", []byte(docImported)); err != nil {
			t.Fatal(err)
		}
		if err := ws.WriteFile(filepath.FromSlash(rel), data); err != nil {
			t.Fatal(err)
		}
		res, err := RunTex(context.Background(), engines.ExecRunner{}, bin, ws, "main.tex",
			TexRunOptions{LuaCache: cache, FontSet: set})
		if err != nil {
			t.Fatalf("export %d after the import: %v\n%s", run, err, lastLines(res.Log, 30))
		}
		if !strings.Contains(res.Log, "Output written on main.pdf") {
			t.Fatalf("export %d: no PDF:\n%s", run, lastLines(res.Log, 20))
		}
		conf, _ := os.ReadFile(filepath.Join(ws.Dir, luaotfloadConf))
		if string(conf) != luaotfloadSeededConfData {
			t.Errorf("export %d: luaotfload.conf = %q, want the run seeded from the app cache", run, conf)
		}
		t.Logf("export %d: sandbox %s", run, res.SandboxLevel)
		if lvl := engines.SandboxLevel(); res.SandboxLevel != lvl {
			t.Errorf("run level %s, machine level %s", res.SandboxLevel, lvl)
		}
	}
	if entries, _ := luaEntries(cache.Root); len(entries) != 1 {
		t.Errorf("entries %q, want the imported set cached once", entries)
	}
}

// refuseSealed is os.Rename on a system that, like macOS 15, does not rename a read-only directory.
func refuseSealed(from, to string) error {
	if luaEntrySealed(from) {
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: fs.ErrPermission}
	}
	return os.Rename(from, to)
}

// sealedTree makes a sealed cache tree at p.
func sealedTree(t *testing.T, p string) {
	t.Helper()
	names := filepath.Join(p, filepath.FromSlash(luaNamesDir))
	if err := os.MkdirAll(names, 0o755); err != nil {
		t.Fatal(err)
	}
	put(t, names, luaNamesDBFiles[0], "DB")
	if err := makeTreeReadOnly(p); err != nil {
		t.Fatal(err)
	}
}

// LW-292
func TestRenameLuaEntry_WhereASealedDirectoryIsNotRenamed(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX modes")
	}
	root := t.TempDir()
	t.Cleanup(func() { _ = chmodTreeWritable(root) })
	from, to := filepath.Join(root, "from"), filepath.Join(root, "to")
	sealedTree(t, from)

	busy := errors.New("busy")
	calls := 0
	err := renameLuaEntry(func(a, b string) error {
		if calls++; calls == 1 {
			return refuseSealed(a, b)
		}
		if info, err := os.Lstat(filepath.Join(a, "luatex-cache")); err != nil || info.Mode().Perm() != luaEntryDirPerm {
			t.Errorf("below the top during the rename: %v, %v, want it sealed", info, err)
		}
		return busy
	}, from, to)
	if !errors.Is(err, busy) || calls != 2 || !luaEntrySealed(from) {
		t.Errorf("second rename fails: %v after %d calls, sealed %v; want its error and the entry sealed", err, calls, luaEntrySealed(from))
	}

	if err := renameLuaEntry(refuseSealed, from, to); err != nil {
		t.Fatal(err)
	}
	if !luaEntryReady(to) || !luaEntrySealed(to) {
		t.Error("the entry did not arrive whole and sealed")
	}

	calls = 0
	if err := renameLuaEntry(func(string, string) error { calls++; return busy }, to, from); !errors.Is(err, busy) || calls != 1 {
		t.Errorf("another failure: %v after %d calls, want it at once", err, calls)
	}
}

// LW-292: a crash after the rename and before the seal leaves an entry that no run uses.
func TestLuaCache_CrashBeforeTheSealLeavesNoUsableEntry(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX modes")
	}
	bin := fakeLuaBinary(t)
	cache := newTestLuaCache(t)
	warmups := 0
	f := &fakeTexRunner{pass: luaPass(t, &warmups)}
	opts := TexRunOptions{LuaCache: cache, FontSet: LuaFontSet{Names: []string{"X"}}}
	run := func() {
		t.Helper()
		if _, err := RunTex(context.Background(), f, bin, texWS(t), "main.tex", opts); err != nil {
			t.Fatal(err)
		}
	}
	run()
	entries, _ := luaEntries(cache.Root)
	entry, stage := entries[0], filepath.Join(cache.Root, luaStagePrefix+"x")
	if err := renameLuaEntry(os.Rename, entry, stage); err != nil {
		t.Fatal(err)
	}
	func() {
		defer func() { _ = recover() }()
		_ = renameLuaEntry(func(a, b string) error {
			if err := refuseSealed(a, b); err != nil {
				return err
			}
			panic("crash")
		}, stage, entry)
	}()
	if !luaEntryReady(entry) || luaEntrySealed(entry) {
		t.Fatal("the crash did not leave a writable entry; the test proves nothing")
	}
	put(t, entry, "planted.luc", "x")
	run()
	if warmups != 2 {
		t.Errorf("%d warm-ups, want the writable entry rebuilt", warmups)
	}
	if _, err := os.Lstat(filepath.Join(entry, "planted.luc")); !errors.Is(err, fs.ErrNotExist) || !luaEntrySealed(entry) {
		t.Errorf("planted file: %v, sealed %v; want a new sealed entry", err, luaEntrySealed(entry))
	}
}

// LW-292: another process may be between the rename and the seal; its entry is not discarded.
func TestLuaCache_WaitsForAnEntryBeingSealed(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX modes")
	}
	entry := filepath.Join(t.TempDir(), "entry")
	sealedTree(t, entry)
	t.Cleanup(func() { _ = chmodTreeWritable(entry) })
	if err := os.Chmod(entry, luaEntryMovePerm); err != nil {
		t.Fatal(err)
	}
	if waitLuaEntrySealed(entry) {
		t.Error("an entry that stays writable counts as sealed")
	}
	time.AfterFunc(luaSeedRetryDelay/2, func() { _ = os.Chmod(entry, luaEntryDirPerm) })
	if !waitLuaEntrySealed(entry) {
		t.Error("an entry sealed a moment later was refused")
	}
}

// refusingRename makes cache rename like macOS 15 (refuseSealed) and returns the kinds of the
// moves that were refused and then done, as "stage>entry". A move done past the hook is not in it.
func refusingRename(cache *LuaCache) *[]string {
	kind := func(p string) string {
		switch name := filepath.Base(p); {
		case strings.HasPrefix(name, luaStagePrefix):
			return "stage"
		case strings.HasPrefix(name, luaTombPrefix):
			return "tomb"
		default:
			return "entry"
		}
	}
	var moves []string
	refused := ""
	cache.rename = func(from, to string) error {
		err := refuseSealed(from, to)
		if err != nil {
			refused = from
		} else if refused == from {
			moves = append(moves, kind(from)+">"+kind(to))
		}
		return err
	}
	return &moves
}

// LW-294: every move of an entry works where a sealed directory is not renamed.
func TestLuaCache_MovesEntriesWhereASealedDirectoryIsNotRenamed(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX modes")
	}
	cache := newTestLuaCache(t)
	moves := refusingRename(cache)
	check := func(step string, want ...string) {
		t.Helper()
		if !slices.Equal(*moves, want) {
			t.Errorf("%s: moves %q, want %q", step, *moves, want)
		}
		*moves = nil
		entries, _ := luaEntries(cache.Root)
		for _, e := range entries {
			if !luaEntryReady(e) || !luaEntrySealed(e) {
				t.Errorf("%s: entry %s is not whole and sealed", step, e)
			}
		}
	}

	runFontSets(t, cache, "A")
	check("publish", "stage>entry")

	entries, _ := luaEntries(cache.Root)
	touchLuaEntry(entries[0], TexRunOptions{})
	if err := cache.bury(entries[0], true); !errors.Is(err, errLuaEntryInUse) {
		t.Fatalf("bury = %v, want errLuaEntryInUse", err)
	}
	check("put back", "entry>tomb", "tomb>entry")

	cache.MaxEntries, cache.inUseGrace = 1, time.Nanosecond
	if got := runFontSets(t, cache, "B"); got[0] != 1 {
		t.Errorf("%d entries after the eviction, want 1", got[0])
	}
	check("evict", "stage>entry", "entry>tomb")
}

// LW-294: the second try of a publish, after a failure that is not a refusal.
func TestLuaCache_PublishTriesAgainWhereASealedDirectoryIsNotRenamed(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX modes")
	}
	cache := newTestLuaCache(t)
	moves := refusingRename(cache)
	refuse, calls := cache.rename, 0
	cache.rename = func(from, to string) error {
		if calls++; calls == 1 {
			return errors.New("busy")
		}
		return refuse(from, to)
	}
	if got := runFontSets(t, cache, "A"); got[0] != 1 || !slices.Equal(*moves, []string{"stage>entry"}) {
		t.Errorf("%d entries, moves %q; want the entry published by the second try", got[0], *moves)
	}
}

// writableEntry publishes the entry of font set X and unseals its top directory, as another
// process does while it moves the entry. entryFor asks for the entry again.
func writableEntry(t *testing.T, warmups *int) (cache *LuaCache, entry string, entryFor func() (string, bool)) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX modes")
	}
	cache = newTestLuaCache(t)
	bin, ws := fakeLuaBinary(t), texWS(t)
	root, err := os.OpenRoot(ws.Dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	f := &fakeTexRunner{pass: luaPass(t, warmups)}
	entryFor = func() (string, bool) {
		t.Helper()
		got, ok, err := cache.entryFor(context.Background(), f, bin, root, TexRunOptions{LuaCache: cache, FontSet: LuaFontSet{Names: []string{"X"}}})
		if err != nil {
			t.Fatal(err)
		}
		return got, ok
	}
	entry, ok := entryFor()
	if !ok || *warmups != 1 {
		t.Fatalf("no entry after %d warm-ups", *warmups)
	}
	if err := os.Chmod(entry, luaEntryMovePerm); err != nil {
		t.Fatal(err)
	}
	return cache, entry, entryFor
}

// LW-294: a run waits for an entry that another process seals a moment later.
func TestLuaCache_EntryForWaitsForTheSeal(t *testing.T) {
	warmups := 0
	_, entry, entryFor := writableEntry(t, &warmups)
	sealed := make(chan error, 1)
	time.AfterFunc(luaSeedRetryDelay/2, func() { sealed <- os.Chmod(entry, luaEntryDirPerm) })
	if got, ok := entryFor(); !ok || got != entry || warmups != 1 {
		t.Errorf("entry %q, ok %v after %d warm-ups; want the same entry without a new one", got, ok, warmups)
	}
	if err := <-sealed; err != nil {
		t.Error(err)
	}
}

// LW-294: another process discards the writable entry first.
func TestLuaCache_EntryForWarmsUpWhenTheWritableEntryIsGone(t *testing.T) {
	warmups := 0
	cache, entry, entryFor := writableEntry(t, &warmups)
	cache.rename = func(from, to string) error {
		if from == entry {
			if err := removeLuaTree(entry); err != nil {
				return err
			}
		}
		return os.Rename(from, to)
	}
	if got, ok := entryFor(); !ok || got != entry || warmups != 2 {
		t.Errorf("entry %q, ok %v after %d warm-ups; want it built again", got, ok, warmups)
	}
}

// localTexInstall is a TeX installation made of the real engine and an own local tree: a link to the
// engine and, next to it, a kpsewhich that runs the real one with TEXMFLOCAL set to the tree. The
// sandbox derives its read grants from this kpsewhich, so they cover the tree as in production.
// The engine must run with a localTreeRunner.
func localTexInstall(t *testing.T, bin string) (engine, tree string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell scripts")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	engine, tree = filepath.Join(dir, "bin", filepath.Base(bin)), filepath.Join(dir, "texmf-local")
	for _, d := range []string{filepath.Dir(engine), tree} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(bin, engine); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nTEXMFLOCAL='" + tree + "' exec '" + filepath.Join(filepath.Dir(bin), "kpsewhich") + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(filepath.Dir(engine), "kpsewhich"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return engine, tree
}

// localTreeRunner runs programs with TEXMFLOCAL set to tree.
type localTreeRunner struct {
	engines.ExecRunner
	tree string
}

func (l localTreeRunner) RunWith(ctx context.Context, opts engines.RunOptions, name string, args ...string) ([]byte, []byte, error) {
	opts.Env = append(slices.Clone(opts.Env), "TEXMFLOCAL="+l.tree)
	return l.ExecRunner.RunWith(ctx, opts, name, args...)
}

// LW-184: a font installed in the TeX trees between two exports is found by the second one, although
// the font set, and so the cache key, is the same.
func TestLuaCacheSmoke_FontInstalledUnderTheSameKey(t *testing.T) {
	bin, tree := localTexInstall(t, texSmoke(t, "lualatex"))
	cache := smokeLuaCache(t)

	// A font that no TeX installation has: Comfortaa with another name of the same length.
	const oldName, newName = "Comfortaa", "ZzLuzLate"
	src, err := exec.Command("kpsewhich", "Comfortaa-Regular.ttf").Output()
	if err != nil {
		t.Skip("no Comfortaa-Regular.ttf in the TeX trees")
	}
	font, err := os.ReadFile(strings.TrimSpace(string(src)))
	if err != nil {
		t.Fatal(err)
	}
	utf16 := func(s string) []byte { return []byte("\x00" + strings.Join(strings.Split(s, ""), "\x00")) }
	font = bytes.ReplaceAll(font, []byte(oldName), []byte(newName))
	font = bytes.ReplaceAll(font, utf16(oldName), utf16(newName))

	doc := strings.Replace(luaFontDoc, "TeX Gyre Pagella", newName, 1)
	opts := TexRunOptions{LuaCache: cache, FontSet: LuaFontSet{Names: []string{newName}}}
	key := func() string {
		t.Helper()
		version := cache.luaotfloadVersion(context.Background(), engines.ExecRunner{}, bin)
		if version == "" {
			t.Error("the real luaotfload has no version")
		}
		k, err := luaCacheKey(bin, version, nil, opts.FontSet)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	export := func() (TexRunResult, error) {
		t.Helper()
		ws := newWS(t, t.TempDir(), "smoke")
		if err := ws.WriteFile("main.tex", []byte(doc)); err != nil {
			t.Fatal(err)
		}
		return RunTex(context.Background(), localTreeRunner{tree: tree}, bin, ws, "main.tex", opts)
	}
	before := key()
	res, err := export()
	if !errors.Is(err, ErrTexFailed) || !strings.Contains(flatFontspec(res.Log), `The font "`+newName+`" cannot be found`) {
		t.Fatalf("before the installation: err = %v, want a clean fontspec error:\n%s", err, lastLines(res.Log, 20))
	}

	dir := filepath.Join(tree, "fonts", "truetype", "luz")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, newName+"-Regular.ttf"), font, 0o644); err != nil {
		t.Fatal(err)
	}
	// TeX finds files of this tree only through its index, which mktexlsr writes.
	index := "% ls-R -- filename database for kpathsea; do not change this line.\n./:\nfonts\n\n./fonts:\ntruetype\n\n" +
		"./fonts/truetype:\nluz\n\n./fonts/truetype/luz:\n" + newName + "-Regular.ttf\n"
	if err := os.WriteFile(filepath.Join(tree, "ls-R"), []byte(index), 0o644); err != nil {
		t.Fatal(err)
	}
	if after := key(); after != before {
		t.Fatalf("key %s after the installation, %s before", after, before)
	}
	res, err = export()
	if err != nil {
		t.Fatalf("after the installation: %v\n%s", err, lastLines(res.Log, 30))
	}
	entries, _ := luaEntries(cache.Root)
	if len(entries) != 1 || filepath.Base(entries[0]) != before {
		t.Errorf("entries %q, want only %s", entries, before)
	}
	t.Logf("sandbox %s", res.SandboxLevel)
	if lvl := engines.SandboxLevel(); res.SandboxLevel != lvl {
		t.Errorf("run level %s, machine level %s", res.SandboxLevel, lvl)
	}
}

// LW-181 (D-38): at level none the warm-up of an imported font needs the trust confirmation, also
// when the run itself is sandboxed. A font of the system needs none.
func TestLuaCache_WarmupOfImportedFontsNeedsTrust(t *testing.T) {
	const rel = "assets/fonts/Mine.otf"
	imported, system := LuaFontSet{Files: []string{rel}}, LuaFontSet{Names: []string{"Noto Serif"}}
	yes, no := func(string) bool { return true }, func(string) bool { return false }
	for _, tc := range []struct {
		name     string
		runLevel string // of the export; that of the warm-up is none
		set      LuaFontSet
		trust    func(string) bool
		warm     int  // warm-ups that reach the engine
		blocked  bool // the export too
	}{
		{"imported, no callback", engines.SandboxLevelNone, imported, nil, 0, true},
		{"imported, declined", engines.SandboxLevelNone, imported, no, 0, true},
		{"imported, confirmed", engines.SandboxLevelNone, imported, yes, 1, false},
		{"imported, declined, only the warm-up unsandboxed", engines.SandboxLevelLandlockFSNet, imported, no, 0, false},
		{"system font", engines.SandboxLevelNone, system, no, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			old := sandboxLevelFor
			sandboxLevelFor = func(_, dir string, _ []string) string {
				if isWarmupDir(dir) {
					return engines.SandboxLevelNone
				}
				return tc.runLevel
			}
			t.Cleanup(func() { sandboxLevelFor = old })
			cache, ws, warmups := newTestLuaCache(t), texWS(t), 0
			if err := ws.WriteFile(rel, []byte("font")); err != nil {
				t.Fatal(err)
			}
			f := &fakeTexRunner{pass: luaPass(t, &warmups)}
			opts := TexRunOptions{LuaCache: cache, FontSet: tc.set, TrustConfirmed: tc.trust}
			_, err := RunTex(context.Background(), f, fakeLuaBinary(t), ws, "main.tex", opts)
			if tc.blocked != errors.Is(err, ErrTexUntrusted) || !tc.blocked && err != nil {
				t.Errorf("err %v, want blocked = %v", err, tc.blocked)
			}
			if tc.blocked && f.count() != 0 {
				t.Errorf("%d engine calls of a blocked export", f.count())
			}
			entries, _ := luaEntries(cache.Root)
			if warmups != tc.warm || len(entries) != tc.warm {
				t.Errorf("%d warm-ups, %d entries, want %d", warmups, len(entries), tc.warm)
			}
		})
	}

	// The warm-up alone reports the same error as an export.
	withSandboxLevelFor(t, engines.SandboxLevelNone)
	cache, ws := newTestLuaCache(t), texWS(t)
	if err := ws.WriteFile(rel, []byte("font")); err != nil {
		t.Fatal(err)
	}
	root, err := ws.rootHandle()
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeTexRunner{pass: okPass(t)}
	err = cache.warmUp(context.Background(), f, fakeLuaBinary(t), root, filepath.Join(cache.Root, "entry"), TexRunOptions{FontSet: imported, TrustConfirmed: no})
	if !errors.Is(err, ErrTexUntrusted) || f.count() != 0 {
		t.Errorf("warm-up: err %v, %d engine calls; want ErrTexUntrusted and none", err, f.count())
	}
}
