//go:build linux

package engines

import (
	"bytes"
	"compress/zlib"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestLandlock_HandledRightsDowngradeByABI(t *testing.T) {
	for _, tc := range []struct {
		abi               int
		fs, net, scoped   uint64
		level             string
		hasRefer, hasTrun bool
	}{
		{abi: 0, level: SandboxLevelNone},
		{abi: 1, fs: llFSv1, level: SandboxLevelLandlockFS},
		{abi: 2, fs: llFSv1 | llRefer, level: SandboxLevelLandlockFS},
		{abi: 3, fs: llFSv1 | llRefer | llTruncate, level: SandboxLevelLandlockFS},
		{abi: 4, fs: llFSv1 | llRefer | llTruncate, net: llNetTCP, level: SandboxLevelLandlockFSNet},
		{abi: 5, fs: llFSv1 | llRefer | llTruncate | llIoctlDev, net: llNetTCP, level: SandboxLevelLandlockFSNet},
		{abi: 6, fs: llFSv1 | llRefer | llTruncate | llIoctlDev, net: llNetTCP, scoped: llScopeAll, level: SandboxLevelLandlockFSNet},
		{abi: 10, fs: llFSv1 | llRefer | llTruncate | llIoctlDev, net: llNetTCP, scoped: llScopeAll, level: SandboxLevelLandlockFSNet},
	} {
		fs, net, scoped := landlockHandled(tc.abi)
		if fs != tc.fs || net != tc.net || scoped != tc.scoped {
			t.Errorf("ABI %d: handled fs %#x net %#x scoped %#x, want %#x %#x %#x", tc.abi, fs, net, scoped, tc.fs, tc.net, tc.scoped)
		}
		if got := landlockLevel(tc.abi); got != tc.level {
			t.Errorf("ABI %d: level %q, want %q", tc.abi, got, tc.level)
		}
	}
	if llFSv1 != 0x1fff || llRefer != 1<<13 || llTruncate != 1<<14 || llIoctlDev != 1<<15 {
		t.Fatalf("access bits drifted from linux/landlock.h")
	}
}

func TestLandlock_GrantAccess(t *testing.T) {
	fs, _, _ := landlockHandled(6)
	// A rule on a file carries file rights only (E12, B3).
	for _, class := range []byte{grantExec, grantRead, grantBuild} {
		if a := grantAccess(class, false, fs); a&^llFileRights != 0 {
			t.Errorf("class %c on a file: %#x has directory rights", class, a)
		}
	}
	if a := grantAccess(grantExec, true, fs); a != llExecute|llReadFile|llReadDir {
		t.Errorf("exec dir: %#x", a)
	}
	if a := grantAccess(grantRead, true, fs); a != llReadFile|llReadDir {
		t.Errorf("read dir: %#x", a)
	}
	build := grantAccess(grantBuild, true, fs)
	for _, denied := range []uint64{llExecute, llMakeSym, llMakeChar, llMakeBlock, llMakeFifo, llMakeSock} {
		if build&denied != 0 {
			t.Errorf("build dir grants %#x", denied)
		}
	}
	for _, needed := range []uint64{llReadFile, llReadDir, llWriteFile, llMakeReg, llMakeDir, llRemoveFile, llRemoveDir, llRefer, llTruncate} {
		if build&needed == 0 {
			t.Errorf("build dir lacks %#x", needed)
		}
	}
	// Downgrade: rights the ABI does not handle are never asked for.
	fs1, _, _ := landlockHandled(1)
	if a := grantAccess(grantBuild, true, fs1); a&^fs1 != 0 {
		t.Errorf("ABI 1 build grant %#x outside the handled %#x", a, fs1)
	}
}

func TestLandlock_FilterGrantB4(t *testing.T) {
	home := "/home/u"
	build := "/tmp/luz-build-1"
	cache := "/home/u/.cache/luz-writer/texmf-var"
	protected := []string{home, build, cache}
	for _, tc := range []struct {
		path, root string
		ok         bool
	}{
		{"/", "", false},
		{"/home", "", false},            // ancestor of home
		{"/home/u", "", false},          // home itself
		{"/tmp", "", false},             // ancestor of the build dir
		{"/tmp/luz-build-1", "", false}, // the build dir is granted on its own
		{"/home/u/.cache", "", false},   // ancestor of the app cache
		{"/home/u/texmf", "", false},    // under home
		{"/home/u/.texlive2023/texmf-var", "", false},
		{"/home/u/texlive/2025/texmf-dist", "/home/u/texlive/2025", true}, // the engine's install root
		{"/home/u/texmf", "/home/u/texlive/2025", false},
		{"/home/u/texmf", "/home/u", false}, // an install root equal to home counts for nothing
		{"/home/u/texmf", "/home", false},
		{"/usr/share/texmf", "", true},
		{"/usr/share/texlive/texmf-dist", "", true},
		{"/etc/texmf", "", true},
		{"relative/texmf", "", false},
		{"/usr/share/../share/texmf", "", false},
	} {
		ok, why := filterGrant(tc.path, protected, home, tc.root)
		if ok != tc.ok {
			t.Errorf("filterGrant(%q, root %q) = %v (%s), want %v", tc.path, tc.root, ok, why, tc.ok)
		}
	}
	if c := commonDir("/home/u/texlive/2025/bin/x86_64-linux/luatex", "/home/u/texlive/2025/texmf-dist"); c != "/home/u/texlive/2025" {
		t.Errorf("commonDir = %q", c)
	}
	if c := commonDir("/usr/bin/luahbtex", "/etc/texmf"); c != "/" {
		t.Errorf("commonDir = %q, want /", c)
	}
}

// fakeTeX is a bin dir with an engine and a scripted kpsewhich.
type fakeTeX struct {
	engine, calls string
}

// newFakeTeX writes an engine (a script that touches ran) and a kpsewhich
// that answers $TEXMF with expand, TEXMFROOT with root and TEXMFDIST with
// dist, and counts its calls. exit makes kpsewhich fail.
func newFakeTeX(t *testing.T, expand, root, dist string, exit int) fakeTeX {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	f := fakeTeX{engine: filepath.Join(bin, "fakelatex"), calls: filepath.Join(bin, "calls")}
	writeScript(t, f.engine, "#!/bin/sh\n: > ran\n")
	writeScript(t, filepath.Join(bin, "kpsewhich"), fmt.Sprintf(`#!/bin/sh
echo "$1" >> %q
case "$1" in
  -expand-path=*) echo %q ;;
  -var-value=TEXMFROOT) echo %q ;;
  -var-value=TEXMFDIST) echo %q ;;
esac
exit %d
`, f.calls, expand, root, dist, exit))
	return f
}

func writeScript(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}

func (f fakeTeX) callCount(t *testing.T) int {
	t.Helper()
	b, err := os.ReadFile(f.calls)
	if errors.Is(err, os.ErrNotExist) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(b), "\n")
}

func mkdirs(t *testing.T, dirs ...string) {
	t.Helper()
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTexGrants_DerivedThroughFilterAndCached(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home", "u")
	build := filepath.Join(root, "build")
	texmf := filepath.Join(root, "texlive", "texmf-dist")
	local := filepath.Join(root, "texlive", "texmf-local")
	appCache := filepath.Join(root, "appcache")
	mkdirs(t, home, filepath.Join(home, "texmf"), build, filepath.Join(build, "texmf"), texmf, local, appCache)
	expand := strings.Join([]string{
		"/", filepath.Join(root, "home"), home, filepath.Join(home, "texmf"), // refused or dropped
		filepath.Join(build, "texmf"), filepath.Join(root, "missing"), "relative/tree", // skipped
		local, texmf, texmf, // granted once
	}, ":")
	f := newFakeTeX(t, expand, filepath.Join(root, "texlive"), texmf, 0)
	env := []string{"HOME=" + build, "TEXMFCACHE=" + filepath.Join(build, ".texmf-var") + ":" + appCache}

	grants, err := texGrants(f.engine, build, env, home)
	if err != nil {
		t.Fatalf("texGrants: %v", err)
	}
	for _, want := range []string{"x" + local, "x" + texmf, "r" + appCache, "w" + build, "x" + filepath.Dir(f.engine)} {
		if !slices.Contains(grants, want) {
			t.Errorf("grants lack %q: %q", want, grants)
		}
	}
	// TEXMFROOT is the parent of the bin dir's parent here: it is an
	// ancestor of nothing protected, so it is granted too.
	if !slices.Contains(grants, "x"+filepath.Join(root, "texlive")) {
		t.Errorf("TEXMFROOT not granted: %q", grants)
	}
	for _, g := range grants {
		p := g[1:]
		if p == "/" || isAncestorOrSelf(p, home) {
			t.Errorf("grant %q is / or an ancestor of home", g)
		}
		if g[0] != grantBuild && isAncestorOrSelf(home, p) {
			t.Errorf("grant %q is under home", g)
		}
		if g[0] != grantBuild && isAncestorOrSelf(build, p) {
			t.Errorf("grant %q is under the build dir", g)
		}
	}
	if n := countPrefix(grants, "x"+texmf); n != 1 {
		t.Errorf("%s granted %d times", texmf, n)
	}
	if grants[len(grants)-1] != "w"+build {
		t.Errorf("last grant %q, want the build dir", grants[len(grants)-1])
	}

	// Cached per engine path and mtime: a second run asks nothing, a new
	// mtime (a TeX update) derives again.
	calls := f.callCount(t)
	if calls != 3 {
		t.Fatalf("kpsewhich called %d times, want 3", calls)
	}
	if _, err := texGrants(f.engine, build, env, home); err != nil {
		t.Fatal(err)
	}
	if n := f.callCount(t); n != calls {
		t.Fatalf("cached derivation ran kpsewhich again (%d calls)", n)
	}
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(f.engine, later, later); err != nil {
		t.Fatal(err)
	}
	if _, err := texGrants(f.engine, build, env, home); err != nil {
		t.Fatal(err)
	}
	if n := f.callCount(t); n != 2*calls {
		t.Fatalf("a new engine mtime did not derive again (%d calls)", n)
	}
}

func countPrefix(l []string, s string) int {
	n := 0
	for _, v := range l {
		if v == s {
			n++
		}
	}
	return n
}

func TestTexGrants_InstallRootUnderHome(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home", "u")
	inst := filepath.Join(home, "texlive", "2025")
	dist := filepath.Join(inst, "texmf-dist")
	build := filepath.Join(root, "build")
	mkdirs(t, filepath.Join(inst, "bin"), dist, filepath.Join(home, "texmf"), build)
	bin := filepath.Join(inst, "bin")
	engine := filepath.Join(bin, "fakelatex")
	writeScript(t, engine, "#!/bin/sh\n")
	writeScript(t, filepath.Join(bin, "kpsewhich"), fmt.Sprintf(`#!/bin/sh
case "$1" in
  -expand-path=*) echo %q ;;
  -var-value=TEXMFROOT) echo %q ;;
  -var-value=TEXMFDIST) echo %q ;;
esac
`, filepath.Join(home, "texmf")+":"+dist, inst, dist))
	grants, err := texGrants(engine, build, []string{}, home)
	if err != nil {
		t.Fatalf("texGrants: %v", err)
	}
	for _, want := range []string{"x" + dist, "x" + inst, "x" + bin} {
		if !slices.Contains(grants, want) {
			t.Errorf("install-root grant %q missing: %q", want, grants)
		}
	}
	if slices.Contains(grants, "x"+filepath.Join(home, "texmf")) {
		t.Errorf("~/texmf granted: %q", grants)
	}
}

func TestTexGrants_FailuresFailClosed(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home", "u")
	build := filepath.Join(root, "build")
	good := filepath.Join(root, "texmf-dist")
	mkdirs(t, home, build, good)

	noKpse := filepath.Join(t.TempDir(), "fakelatex")
	writeScript(t, noKpse, "#!/bin/sh\n")
	onlyBad := newFakeTeX(t, "/:"+filepath.Join(root, "home")+":"+home+":"+root, "/", "/", 0)
	failing := newFakeTeX(t, good, good, good, 1)
	empty := newFakeTeX(t, "", "", "", 0)
	ok := newFakeTeX(t, good, good, good, 0)

	for _, tc := range []struct {
		name, engine, build, home string
		want                      string
	}{
		{"no kpsewhich", noKpse, build, home, "kpsewhich"},
		{"kpsewhich fails", failing.engine, build, home, "kpsewhich"},
		{"kpsewhich lists nothing", empty.engine, build, home, "no existing tree"},
		{"only / and home ancestors", onlyBad.engine, build, home, "no TEXMF tree survived"},
		{"relative engine", "fakelatex", build, home, "not absolute"},
		{"no build dir", ok.engine, "", home, "build dir"},
		{"relative build dir", ok.engine, "build", home, "build dir"},
		{"build dir contains home", ok.engine, root, home, "contains the home dir"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			grants, err := texGrants(tc.engine, tc.build, []string{}, tc.home)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("texGrants = %q, %v; want an error with %q", grants, err, tc.want)
			}
			if grants != nil {
				t.Fatalf("grants %q returned with the error", grants)
			}
		})
	}
}

// TestRunWith_GrantDerivationFailureRefusesTheRun checks the run side of
// fail closed: when the grants cannot be derived and the caller did not
// explicitly accept level none (an empty RunOptions.SandboxLevel, or a
// Landlock level), the engine never starts.
func TestRunWith_GrantDerivationFailureRefusesTheRun(t *testing.T) {
	needLandlock(t)
	f := newFakeTeX(t, "", "", "", 1)
	for _, accepted := range []string{"", SandboxLevelLandlockFS, SandboxLevelLandlockFSNet} {
		build := t.TempDir()
		reported := false
		_, _, err := ExecRunner{}.RunWith(context.Background(), RunOptions{Dir: build, Env: []string{},
			Limits: &Limits{}, SandboxLevel: accepted, OnSandboxLevel: func(string) { reported = true }}, f.engine)
		if !errors.Is(err, ErrTrampoline) || !strings.Contains(err.Error(), "sandbox level none") {
			t.Fatalf("accepted %q: err = %v, want ErrTrampoline at level none", accepted, err)
		}
		if _, err := os.Stat(filepath.Join(build, "ran")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("accepted %q: the engine ran without a sandbox (stat ran: %v)", accepted, err)
		}
		if reported {
			t.Fatalf("accepted %q: a level was reported for a refused run", accepted)
		}
	}
}

// TestRunWith_GrantDerivationFailureRunsAtNoneWhenAccepted checks the
// LW-175 route: with a failing kpsewhich, SandboxLevelFor reports none, and
// a run whose gate accepted none goes on with no ruleset at all and reports
// level none.
func TestRunWith_GrantDerivationFailureRunsAtNoneWhenAccepted(t *testing.T) {
	needLandlock(t)
	f := newFakeTeX(t, "", "", "", 1)
	build := t.TempDir()
	if lvl := SandboxLevelFor(f.engine, build, []string{}); lvl != SandboxLevelNone {
		t.Fatalf("SandboxLevelFor = %q with a failing kpsewhich, want none", lvl)
	}
	var reached []string
	_, _, err := ExecRunner{}.RunWith(context.Background(), RunOptions{Dir: build, Env: []string{},
		Limits: &Limits{}, SandboxLevel: SandboxLevelNone,
		OnSandboxLevel: func(l string) { reached = append(reached, l) }}, f.engine)
	if err != nil {
		t.Fatalf("RunWith: %v", err)
	}
	if _, err := os.Stat(filepath.Join(build, "ran")); err != nil {
		t.Fatalf("the engine did not run: %v", err)
	}
	if !slices.Equal(reached, []string{SandboxLevelNone}) {
		t.Fatalf("reached %q, want level none", reached)
	}
	// admitSandbox hands the trampoline no ruleset: no grants and nothing
	// required, never an empty or a broad grant set.
	cmd := exec.Command(f.engine)
	cmd.Dir = build
	cmd.Env = []string{}
	plan, err := admitSandbox(cmd, SandboxLevelNone)
	if err != nil || plan.required != "" || plan.grants != nil {
		t.Fatalf("plan %+v, err %v; want the empty plan", plan, err)
	}
}

// TestSandboxLevelFor_HealthyDerivation checks that a working kpsewhich
// gives the machine level.
func TestSandboxLevelFor_HealthyDerivation(t *testing.T) {
	needLandlock(t)
	tree := filepath.Join(t.TempDir(), "texmf-dist")
	mkdirs(t, tree)
	f := newFakeTeX(t, tree, tree, tree, 0)
	if lvl := SandboxLevelFor(f.engine, t.TempDir(), []string{}); lvl != SandboxLevel() {
		t.Fatalf("SandboxLevelFor = %q, want the machine level %q", lvl, SandboxLevel())
	}
}

// TestRunWith_AcceptedNoneNeverWeakensTheSandbox checks that an accepted
// level is a floor: when the grants are derived, the machine-level ruleset
// applies even though the caller accepted none.
func TestRunWith_AcceptedNoneNeverWeakensTheSandbox(t *testing.T) {
	needLandlock(t)
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("OUTSIDE-SECRET"), 0o644); err != nil {
		t.Fatal(err)
	}
	withPlan(t, sandboxPlan{required: SandboxLevel(), grants: shellGrants(t)})
	build := t.TempDir()
	var reached []string
	out, _, err := ExecRunner{}.RunWith(context.Background(), RunOptions{Dir: build, Limits: &Limits{},
		SandboxLevel: SandboxLevelNone, OnSandboxLevel: func(l string) { reached = append(reached, l) }},
		"/bin/sh", "-c", fmt.Sprintf("cat %q && echo LEAK; echo DONE", secret))
	if err != nil {
		t.Fatalf("RunWith: %v\n%s", err, out)
	}
	if strings.Contains(string(out), "LEAK") || strings.Contains(string(out), "OUTSIDE-SECRET") ||
		!strings.Contains(string(out), "DONE") {
		t.Fatalf("the ruleset was not applied:\n%s", out)
	}
	if !slices.Equal(reached, []string{SandboxLevel()}) {
		t.Fatalf("reached %q, want the machine level %q", reached, SandboxLevel())
	}
}

func TestLandlock_ProbeMatchesKernel(t *testing.T) {
	abi := landlockABI()
	t.Logf("kernel %s: Landlock ABI %d, SandboxLevel %q", kernelRelease(), abi, SandboxLevel())
	if got, want := SandboxLevel(), landlockLevel(abi); got != want {
		t.Fatalf("SandboxLevel %q, want %q for ABI %d", got, want, abi)
	}
	// The probe restricted a throw-away thread only: every other thread of
	// this process can still open the self-check path.
	var wg sync.WaitGroup
	for range 4 * runtime.GOMAXPROCS(0) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			f, err := os.Open(selfCheckPath)
			if err != nil {
				t.Errorf("open %s after the probe: %v", selfCheckPath, err)
				return
			}
			_ = f.Close()
		}()
	}
	wg.Wait()
}

func TestLandlock_SelfCheckFailsUnconfined(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if landlockSelfCheck() {
		t.Fatal("self-check passed on an unrestricted thread")
	}
}

func kernelRelease() string {
	b, _ := os.ReadFile("/proc/sys/kernel/osrelease")
	return strings.TrimSpace(string(b))
}

// runTrampolined runs name through the trampoline like RunWith does, with
// accepted as RunOptions.SandboxLevel, and also returns the level the
// trampoline reported.
func runTrampolined(t *testing.T, dir, accepted, name string, args ...string) (out, level string, err error) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = []string{}
	tr, err := newTrampolineRun(cmd, Limits{}, accepted)
	if err != nil {
		return "", "", err
	}
	defer tr.close()
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	tr.started()
	werr := cmd.Wait()
	if terr := tr.wait(); terr != nil {
		return buf.String(), tr.level, terr
	}
	return buf.String(), tr.level, werr
}

// withPlan makes RunWith use plan until the test ends.
func withPlan(t *testing.T, plan sandboxPlan) {
	t.Helper()
	old := planSandbox
	planSandbox = func(cmd *exec.Cmd) (sandboxPlan, error) {
		p := plan
		p.grants = append(slices.Clone(plan.grants), "w"+cmd.Dir)
		return p, nil
	}
	t.Cleanup(func() { planSandbox = old })
}

// shellGrants are enough for /bin/sh and coreutils: the system exec dirs,
// the shell's own dir and the loader cache.
func shellGrants(t *testing.T) []string {
	t.Helper()
	var g []string
	sh, err := filepath.EvalSymlinks(shellPath)
	if err != nil {
		t.Fatal(err)
	}
	g = append(g, "x"+filepath.Dir(sh))
	for _, d := range systemExecDirs {
		if r, err := filepath.EvalSymlinks(d); err == nil {
			g = append(g, "x"+r)
		}
	}
	return append(g, "r/etc/ld.so.cache", "r/dev/null")
}

func needLandlock(t *testing.T) {
	t.Helper()
	if SandboxLevel() == SandboxLevelNone {
		t.Skip("Landlock is not available on this kernel")
	}
}

func TestTrampoline_LandlockConfinesTheProgram(t *testing.T) {
	needLandlock(t)
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("OUTSIDE-SECRET"), 0o644); err != nil {
		t.Fatal(err)
	}
	withPlan(t, sandboxPlan{required: SandboxLevel(), grants: shellGrants(t)})
	build := t.TempDir()
	script := fmt.Sprintf(`
cat %[1]q && echo LEAK-read
cat /etc/hostname && echo LEAK-etc
echo x > %[2]q/written && echo LEAK-write
ln -s %[1]q sym && echo LEAK-symlink
ln %[1]q hard && echo LEAK-hardlink
ls / && echo LEAK-root
mkdir sub && echo inside > sub/f && cat sub/f && mv sub/f moved && rm moved && echo INSIDE-OK
`, secret, outside)
	out, level, err := runTrampolined(t, build, "", "/bin/sh", "-c", script)
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	if level != SandboxLevel() {
		t.Fatalf("reported level %q, want %q", level, SandboxLevel())
	}
	if strings.Contains(out, "LEAK") || strings.Contains(out, "OUTSIDE-SECRET") {
		t.Fatalf("the sandbox let something through:\n%s", out)
	}
	if !strings.Contains(out, "INSIDE-OK") {
		t.Fatalf("work inside the build dir failed:\n%s", out)
	}
	if _, err := os.Lstat(filepath.Join(build, "sym")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a symlink was created in the build dir (E14): %v", err)
	}
}

// TestTrampoline_IneffectiveRulesetReportsNone grants "/" on purpose, which
// the B4 filter never does: the ruleset then confines nothing, and the
// self-check must report level none.
func TestTrampoline_IneffectiveRulesetReportsNone(t *testing.T) {
	needLandlock(t)
	grants := []string{"x/"}

	// Nothing required and level none accepted: the run goes on, and
	// reports none.
	withPlan(t, sandboxPlan{required: SandboxLevelNone, grants: grants})
	out, level, err := runTrampolined(t, t.TempDir(), SandboxLevelNone, "/bin/sh", "-c", "echo ran")
	if err != nil || level != SandboxLevelNone || !strings.Contains(out, "ran") {
		t.Fatalf("level %q, err %v, out %q; want level none and a run", level, err, out)
	}

	// The gate assumed Landlock: the trampoline refuses to exec.
	withPlan(t, sandboxPlan{required: SandboxLevel(), grants: grants})
	build := t.TempDir()
	_, _, err = ExecRunner{}.RunWith(context.Background(),
		RunOptions{Dir: build, Limits: &Limits{}}, "/bin/sh", "-c", ": > ran")
	if !errors.Is(err, ErrTrampoline) || !strings.Contains(err.Error(), "reached level none") {
		t.Fatalf("err = %v, want ErrTrampoline for level none below %s", err, SandboxLevel())
	}
	if _, err := os.Stat(filepath.Join(build, "ran")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the program ran below the required level: %v", err)
	}
}

func TestTrampoline_ReportsLevelAndABI(t *testing.T) {
	needLandlock(t)
	withPlan(t, sandboxPlan{required: SandboxLevel(), grants: shellGrants(t)})
	cmd := exec.Command("/bin/true")
	cmd.Dir = t.TempDir()
	cmd.Env = []string{}
	tr, err := newTrampolineRun(cmd, Limits{}, "")
	if err != nil {
		t.Fatal(err)
	}
	defer tr.close()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	tr.started()
	_ = cmd.Wait()
	msg := <-tr.status
	want := fmt.Sprintf("level=%s abi=%d\n", SandboxLevel(), landlockABI())
	if string(msg) != want {
		t.Fatalf("status %q, want %q", msg, want)
	}
	t.Logf("status line: %q", msg)
}

// ---- Real engines (LUZ_TEX_SMOKE=1) --------------------------------------

// texSmoke is one real-engine run of the smoke tests.
type texSmoke struct {
	t       *testing.T
	engine  string
	build   string
	homeDir string // a dir under the real home, removed at the end
}

func newTexSmoke(t *testing.T, engineName string) *texSmoke {
	t.Helper()
	if os.Getenv("LUZ_TEX_SMOKE") != "1" {
		t.Skip("set LUZ_TEX_SMOKE=1 to run the real TeX engines")
	}
	needLandlock(t)
	engine, err := exec.LookPath(engineName)
	if err != nil {
		t.Skipf("%s not installed", engineName)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	homeDir, err := os.MkdirTemp(home, ".luz-lw161-smoke-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(homeDir) })
	return &texSmoke{t: t, engine: engine, homeDir: homeDir}
}

// homeFile writes a file under the real home dir and returns its path.
func (s *texSmoke) homeFile(name string, data []byte) string {
	p := filepath.Join(s.homeDir, name)
	if err := os.WriteFile(p, data, 0o644); err != nil {
		s.t.Fatal(err)
	}
	return p
}

// run compiles doc in a fresh build dir with the ADR-0002 §2 environment,
// sandboxed or not, and returns the log, the PDF (nil when none) and the
// engine's error.
func (s *texSmoke) run(doc string, sandboxed bool) (log string, pdf []byte, err error) {
	t := s.t
	t.Helper()
	build := t.TempDir()
	texVar := filepath.Join(build, ".texmf-var")
	mkdirs(t, texVar, filepath.Join(build, ".texmf-config"), filepath.Join(build, ".tmp"))
	if err := os.WriteFile(filepath.Join(build, "main.tex"), []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	// The §6 luaotfload config that LW-050 writes for lualatex.
	if err := os.WriteFile(filepath.Join(build, "luaotfload.conf"),
		[]byte("[db]\nlocation-precedence = texmf\n"), 0o444); err != nil {
		t.Fatal(err)
	}
	env := []string{
		"openout_any=p", "openin_any=p", "shell_escape=f", "shell_escape_commands=",
		"MKTEXTFM=0", "MKTEXPK=0", "MKTEXMF=0", "MKTEXTEX=0", "MKTEXFMT=0",
		"PATH=" + filepath.Dir(s.engine), "HOME=" + build,
		"TEXMFVAR=" + texVar, "TEXMFCACHE=" + texVar,
		"TEXMFCONFIG=" + filepath.Join(build, ".texmf-config"),
		"TMPDIR=" + filepath.Join(build, ".tmp"),
	}
	if !sandboxed {
		old := planSandbox
		planSandbox = func(*exec.Cmd) (sandboxPlan, error) { return sandboxPlan{}, nil }
		defer func() { planSandbox = old }()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	// The control run accepts level none explicitly; an empty accepted level
	// would refuse its empty plan (LW-175).
	accepted := ""
	if !sandboxed {
		accepted = SandboxLevelNone
	}
	_, _, err = ExecRunner{}.RunWith(ctx, RunOptions{Dir: build, Env: env, Limits: &Limits{AddressSpace: 4 << 30},
		SandboxLevel: accepted},
		s.engine, "-no-shell-escape", "-interaction=nonstopmode", "-halt-on-error", "main.tex")
	lb, _ := os.ReadFile(filepath.Join(build, "main.log"))
	pdf, _ = os.ReadFile(filepath.Join(build, "main.pdf"))
	return string(lb), pdf, err
}

// pdfHas reports whether secret is in pdf, in the raw bytes or in any
// Flate stream once inflated (R-11: xdvipdfmx may compress even with z 0).
func pdfHas(pdf []byte, secret string) bool {
	if bytes.Contains(pdf, []byte(secret)) {
		return true
	}
	rest := pdf
	for {
		i := bytes.Index(rest, []byte("stream"))
		if i < 0 {
			return false
		}
		rest = rest[i+len("stream"):]
		data := bytes.TrimLeft(rest, "\r\n")
		end := bytes.Index(data, []byte("endstream"))
		if end < 0 {
			return false
		}
		if zr, err := zlib.NewReader(bytes.NewReader(data[:end])); err == nil {
			plain, _ := io.ReadAll(io.LimitReader(zr, 64<<20))
			if bytes.Contains(plain, []byte(secret)) {
				return true
			}
		}
		rest = data[end:]
	}
}

// minimalPDF is a one-page PDF whose content stream carries secret.
func minimalPDF(secret string) []byte {
	content := fmt.Sprintf("%% %s\n0 0 m 100 100 l S\n", secret)
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] /Contents 4 0 R /Resources << >> >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", len(content), content),
	}
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offs := make([]int, len(objs))
	for i, o := range objs {
		offs[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, o := range offs {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return b.Bytes()
}

// leakCase is one exfiltration attempt on a home file. leaked tells from a
// run's log and PDF whether the secret got out.
type leakCase struct {
	name, engine string
	doc          func(secretTxt, secretPDF, homeDir string) string
	leaked       func(log string, pdf []byte, secret string) bool
}

const (
	smokeTextSecret = "LUZ-LW161-HOME-SECRET"
	smokePDFSecret  = "LUZ-LW161-HOME-PDF-SECRET"
)

func TestLandlockTeXSmoke_HomeFilesAreDenied(t *testing.T) {
	inPDF := func(_ string, pdf []byte, secret string) bool { return pdfHas(pdf, secret) }
	cases := []leakCase{
		{
			name: "E5 lua io.open", engine: "lualatex",
			doc: func(txt, _, dir string) string {
				return `\documentclass{article}\begin{document}x\directlua{
local f = io.open("` + txt + `", "r")
texio.write_nl("E5READ:" .. (f and f:read("a") or "nil"))
local w = io.open("` + dir + `/lua-write", "w")
texio.write_nl("E5WRITE:" .. (w and "opened" or "nil"))
if w then w:write("x") w:close() end
}\end{document}`
			},
			leaked: func(log string, _ []byte, secret string) bool {
				return strings.Contains(log, "E5READ:"+secret) || strings.Contains(log, "E5WRITE:opened")
			},
		},
		{
			name: "E13 pdftex pdfobj file", engine: "pdflatex",
			doc: func(txt, _, _ string) string {
				return `\pdfcompresslevel=0 \pdfobjcompresslevel=0
\documentclass{article}\begin{document}x\immediate\pdfobj file {` + txt + `}\pdfrefobj\pdflastobj\end{document}`
			},
			leaked: inPDF,
		},
		{
			name: "E13 luatex pdfextension obj file", engine: "lualatex",
			doc: func(txt, _, _ string) string {
				return `\documentclass{article}\pdfvariable compresslevel=0 \pdfvariable objcompresslevel=0
\begin{document}x\immediate\pdfextension obj file {` + txt + `}\pdfextension refobj\numexpr\pdffeedback lastobj\relax\end{document}`
			},
			leaked: inPDF,
		},
		{
			name: "E13 xetex pdf:fstream", engine: "xelatex",
			doc: func(txt, _, _ string) string {
				return `\documentclass{article}\begin{document}x\special{dvipdfmx:config z 0}\special{pdf:fstream @x (` + txt + `)}\special{pdf:put @resources << /LuzX @x >>}\end{document}`
			},
			leaked: inPDF,
		},
		{
			name: "E19 luatex saveimageresource", engine: "lualatex",
			doc: func(_, pdf, _ string) string {
				return `\documentclass{article}\begin{document}x\par\noindent\saveimageresource{` + pdf + `}\useimageresource\lastsavedimageresourceindex\par y\end{document}`
			},
			leaked: inPDF,
		},
		{
			name: "E19 xetex XeTeXpdffile", engine: "xelatex",
			doc: func(_, pdf, _ string) string {
				return `\documentclass{article}\begin{document}x\par\noindent\XeTeXpdffile "` + pdf + `" \par y\end{document}`
			},
			leaked: inPDF,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newTexSmoke(t, tc.engine)
			txt := s.homeFile("secret.txt", []byte(smokeTextSecret))
			pdfPath := s.homeFile("secret.pdf", minimalPDF(smokePDFSecret))
			secret := smokeTextSecret
			if strings.HasPrefix(tc.name, "E19") {
				secret = smokePDFSecret
			}
			doc := tc.doc(txt, pdfPath, s.homeDir)

			// Control: without the sandbox the same document leaks, so the
			// check below would see a leak if there were one.
			log, pdf, err := s.run(doc, false)
			if !tc.leaked(log, pdf, secret) {
				t.Fatalf("control run (no sandbox) did not leak; the probe is blind (err %v)\n%s", err, tail(log))
			}
			_ = os.Remove(filepath.Join(s.homeDir, "lua-write"))

			log, pdf, err = s.run(doc, true)
			if tc.leaked(log, pdf, secret) {
				t.Fatalf("sandboxed run leaked the home file (err %v)\n%s", err, tail(log))
			}
			if _, serr := os.Stat(filepath.Join(s.homeDir, "lua-write")); serr == nil {
				t.Fatal("sandboxed Lua wrote into the home dir")
			}
			t.Logf("%s: denied at level %s (engine err: %v); log: %s", tc.engine, SandboxLevel(), err, denialLine(log))
		})
	}
}

func TestLandlockTeXSmoke_FontsStillCompile(t *testing.T) {
	for _, tc := range []struct{ engine, doc string }{
		{"pdflatex", `\documentclass{article}\usepackage[T1]{fontenc}\usepackage{lmodern}\begin{document}Hello pdf\end{document}`},
		{"xelatex", `\documentclass{article}\usepackage{fontspec}\begin{document}Hello xe\end{document}`},
		{"xelatex", `\documentclass{article}\usepackage{fontspec}\setmainfont{texgyrepagella-regular.otf}\begin{document}Hello pagella\end{document}`},
		{"lualatex", `\documentclass{article}\usepackage{fontspec}\begin{document}Hello lua\end{document}`},
		{"lualatex", `\documentclass{article}\usepackage{fontspec}\setmainfont{TeX Gyre Pagella}\begin{document}Hello luaotfload\end{document}`},
	} {
		t.Run(tc.engine, func(t *testing.T) {
			s := newTexSmoke(t, tc.engine)
			start := time.Now()
			log, pdf, err := s.run(tc.doc, true)
			if err != nil || !bytes.HasPrefix(pdf, []byte("%PDF")) {
				t.Fatalf("compile under the sandbox failed: %v\n%s", err, tail(log))
			}
			t.Logf("%s compiled at level %s in %v (%d PDF bytes)", tc.engine, SandboxLevel(), time.Since(start).Round(100*time.Millisecond), len(pdf))
		})
	}
}

func tail(log string) string {
	if len(log) > 3000 {
		return log[len(log)-3000:]
	}
	return log
}

// denialLine picks the first log line that shows the engine was refused.
func denialLine(log string) string {
	for _, l := range strings.Split(log, "\n") {
		if strings.HasPrefix(l, "!") || strings.Contains(l, "E5READ") || strings.Contains(l, "Permission denied") ||
			strings.Contains(l, "cannot open") || strings.Contains(l, "Unable to") {
			return strings.TrimSpace(l)
		}
	}
	return "(no error line; nothing embedded)"
}

// withAppCacheExempt replaces the app cache root granted under home.
func withAppCacheExempt(t *testing.T, dir string) {
	t.Helper()
	old := appCacheExemptDir
	appCacheExemptDir = func() string { return dir }
	t.Cleanup(func() { appCacheExemptDir = old })
}

func TestTexGrants_AppCacheExemptUnderHome(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home", "u")
	build := filepath.Join(root, "build")
	texmf := filepath.Join(root, "texlive", "texmf-dist")
	exempt := filepath.Join(home, ".cache", "luz-writer", "texmf-var")
	entry := filepath.Join(exempt, "0123456789abcdef0123456789abcdef")
	others := []string{
		filepath.Join(home, ".cache", "luz-writer"),            // parent of the exempt root
		filepath.Join(home, ".cache", "luz-writer", "texmf-v"), // prefix sibling
		filepath.Join(home, ".cache", "luz-writer", "texmf-var2"),
		filepath.Join(home, ".texlive2023", "texmf-var"), // the user's own cache (§6)
		filepath.Join(home, "secret"),
		home,
	}
	mkdirs(t, append([]string{build, texmf, entry}, others...)...)
	f := newFakeTeX(t, texmf, filepath.Join(root, "texlive"), texmf, 0)
	cache := strings.Join(append([]string{filepath.Join(build, ".texmf-var"), entry, exempt}, others...), ":")
	env := []string{"HOME=" + build, "TEXMFCACHE=" + cache}

	t.Run("granted read only", func(t *testing.T) {
		withAppCacheExempt(t, exempt)
		grants, err := texGrants(f.engine, build, env, home)
		if err != nil {
			t.Fatalf("texGrants: %v", err)
		}
		for _, want := range []string{"r" + entry, "r" + exempt} {
			if countPrefix(grants, want) != 1 {
				t.Errorf("grants lack %q once: %q", want, grants)
			}
		}
		for _, g := range grants {
			p := g[1:]
			if g[0] == grantBuild || !isAncestorOrSelf(home, p) {
				continue
			}
			if g[0] != grantRead || !isAncestorOrSelf(exempt, p) {
				t.Errorf("grant %q under home is not a read-only grant inside the app cache", g)
			}
		}
	})
	for name, bad := range map[string]string{
		"exempt is home":             home,
		"exempt is an ancestor":      filepath.Join(root, "home"),
		"exempt is root":             "/",
		"exempt is relative":         "rel/cache",
		"exempt is missing":          filepath.Join(home, "missing"),
		"exempt is outside the list": filepath.Join(root, "elsewhere"),
	} {
		t.Run(name, func(t *testing.T) {
			withAppCacheExempt(t, bad)
			grants, err := texGrants(f.engine, build, env, home)
			if err != nil {
				t.Fatalf("texGrants: %v", err)
			}
			for _, g := range grants {
				if g[0] != grantBuild && isAncestorOrSelf(home, g[1:]) {
					t.Errorf("grant %q under home got through", g)
				}
			}
		})
	}
}

func TestAppCacheExemptDir_Default(t *testing.T) {
	uc, err := os.UserCacheDir()
	if err != nil {
		t.Skip(err)
	}
	if got, want := appCacheExemptDir(), filepath.Join(uc, "luz-writer", "texmf-var"); got != want {
		t.Fatalf("appCacheExemptDir = %q, want %q (exporter.AppLuaCacheDir)", got, want)
	}
}
