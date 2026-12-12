//go:build linux

package engines

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// The Linux Landlock sandbox of the TeX trampoline (ADR-0002 §7, R-5).
//
// The parent (planSandbox) derives the grants of one run: the engine's bin
// dir, the system library dirs, the TEXMF trees the engine's own kpsewhich
// expands, and the build dir. It sends them in the trampoline spec. The
// trampoline (applySandbox) builds a Landlock ruleset from them, restricts
// itself, checks that the restriction is effective, and reports the level
// it reached before it execs the engine.
//
// The syscall numbers, the struct layouts and O_PATH are hard-coded: package
// syscall has none of them and no dependency may be added (ADR-0002 §10,
// E12). The numbers are the same on every architecture.

const (
	sysLandlockCreateRuleset = 444
	sysLandlockAddRule       = 445
	sysLandlockRestrictSelf  = 446

	// landlockCreateRulesetVersion makes landlock_create_ruleset return the
	// ABI version instead of creating a ruleset.
	landlockCreateRulesetVersion = 1 << 0
	// landlockRulePathBeneath is the rule type of a struct
	// landlock_path_beneath_attr.
	landlockRulePathBeneath = 1

	// oPath is O_PATH, which syscall does not define on linux/amd64.
	oPath = 0x200000
)

// Filesystem access rights (LANDLOCK_ACCESS_FS_*).
const (
	llExecute uint64 = 1 << iota
	llWriteFile
	llReadFile
	llReadDir
	llRemoveDir
	llRemoveFile
	llMakeChar
	llMakeDir
	llMakeReg
	llMakeSock
	llMakeFifo
	llMakeBlock
	llMakeSym
	llRefer    // ABI 2
	llTruncate // ABI 3
	llIoctlDev // ABI 5
)

const (
	// llFSv1 are the filesystem rights of ABI 1.
	llFSv1 = llMakeSym<<1 - 1
	// llFileRights are the only rights a rule on a non-directory may carry;
	// a directory right on a file makes landlock_add_rule fail with EINVAL
	// (E12, B3).
	llFileRights = llExecute | llWriteFile | llReadFile | llTruncate | llIoctlDev
	// llNetTCP is LANDLOCK_ACCESS_NET_BIND_TCP | CONNECT_TCP (ABI 4).
	llNetTCP uint64 = 1<<0 | 1<<1
	// llScopeAll is LANDLOCK_SCOPE_ABSTRACT_UNIX_SOCKET | SIGNAL (ABI 6).
	llScopeAll uint64 = 1<<0 | 1<<1
)

// Grant classes, the first byte of each sandboxPlan grant.
const (
	// grantExec is read and execute: system and TeX trees, the engine dir.
	grantExec = 'x'
	// grantRead is read only: fontconfig, the app cache, single files.
	// The app luaotfload cache is the only read grant allowed under home
	// (exemptAppCacheRoot).
	grantRead = 'r'
	// grantBuild is the build dir: every right but execute and the
	// creation of symlinks and special files (E14).
	grantBuild = 'w'
)

// sandboxPlan is what the parent tells the trampoline about the OS sandbox
// of one run. It travels in the trampoline spec.
type sandboxPlan struct {
	// required is the level the parent's trust gate assumed (SandboxLevel).
	// Empty means no sandbox is applied. The trampoline refuses to exec when
	// it reaches less.
	required string
	// grants are the path rules, each a grant class byte followed by an
	// absolute, symlink-free path.
	grants []string
}

// landlockABI returns the kernel's Landlock ABI version, or 0 when Landlock
// is missing or disabled.
func landlockABI() int {
	v, _, errno := syscall.RawSyscall(sysLandlockCreateRuleset, 0, 0, landlockCreateRulesetVersion)
	if errno != 0 || int(v) < 1 {
		return 0
	}
	return int(v)
}

// landlockHandled returns the rights a ruleset handles at ABI abi: the
// filesystem rights the ABI knows, TCP bind and connect from ABI 4, and
// signal and abstract-socket scoping from ABI 6. This is the downgrade by
// ABI version (ADR-0002 §7).
func landlockHandled(abi int) (fs, net, scoped uint64) {
	if abi < 1 {
		return 0, 0, 0
	}
	fs = llFSv1
	if abi >= 2 {
		fs |= llRefer
	}
	if abi >= 3 {
		fs |= llTruncate
	}
	if abi >= 4 {
		net = llNetTCP
	}
	if abi >= 5 {
		fs |= llIoctlDev
	}
	if abi >= 6 {
		scoped = llScopeAll
	}
	return fs, net, scoped
}

// landlockLevel is the sandbox level a working ruleset reaches at ABI abi.
func landlockLevel(abi int) string {
	switch {
	case abi >= 4:
		return SandboxLevelLandlockFSNet
	case abi >= 1:
		return SandboxLevelLandlockFS
	}
	return SandboxLevelNone
}

// grantAccess returns the rights of a rule of class on a directory or a
// file, limited to the handled rights fs.
func grantAccess(class byte, isDir bool, fs uint64) uint64 {
	var a uint64
	switch class {
	case grantExec:
		a = llExecute | llReadFile | llReadDir
	case grantRead:
		a = llReadFile | llReadDir
	case grantBuild:
		a = fs &^ (llExecute | llMakeSym | llMakeChar | llMakeBlock | llMakeFifo | llMakeSock)
	}
	a &= fs
	if !isDir {
		a &= llFileRights
	}
	return a
}

// newLandlockRuleset creates a ruleset that handles everything ABI abi
// knows. The attr size grows with the ABI, so an older kernel never sees a
// field it does not know.
func newLandlockRuleset(abi int) (int, error) {
	fs, net, scoped := landlockHandled(abi)
	var attr [24]byte
	binary.NativeEndian.PutUint64(attr[0:], fs)
	binary.NativeEndian.PutUint64(attr[8:], net)
	binary.NativeEndian.PutUint64(attr[16:], scoped)
	size := 8
	if abi >= 4 {
		size = 16
	}
	if abi >= 6 {
		size = 24
	}
	fd, _, errno := syscall.RawSyscall(sysLandlockCreateRuleset, uintptr(unsafe.Pointer(&attr[0])), uintptr(size), 0)
	if errno != 0 {
		return -1, fmt.Errorf("landlock_create_ruleset: %w", errno)
	}
	return int(fd), nil
}

// addLandlockRule adds one path-beneath rule. path must exist.
func addLandlockRule(ruleset int, class byte, path string, fs uint64) error {
	pfd, err := syscall.Open(path, oPath|syscall.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	defer syscall.Close(pfd)
	var st syscall.Stat_t
	if err := syscall.Fstat(pfd, &st); err != nil {
		return fmt.Errorf("stat %s: %w", path, err)
	}
	access := grantAccess(class, st.Mode&syscall.S_IFMT == syscall.S_IFDIR, fs)
	if access == 0 {
		return nil
	}
	// struct landlock_path_beneath_attr is packed: u64 allowed_access,
	// s32 parent_fd.
	var attr [12]byte
	binary.NativeEndian.PutUint64(attr[0:], access)
	binary.NativeEndian.PutUint32(attr[8:], uint32(int32(pfd)))
	_, _, errno := syscall.RawSyscall6(sysLandlockAddRule, uintptr(ruleset), landlockRulePathBeneath,
		uintptr(unsafe.Pointer(&attr[0])), 0, 0, 0)
	if errno != 0 {
		return fmt.Errorf("landlock_add_rule %s: %w", path, errno)
	}
	return nil
}

// restrictSelf enforces ruleset on the calling thread. no_new_privs must
// already be set.
func restrictSelf(ruleset int) error {
	if _, _, errno := syscall.RawSyscall(sysLandlockRestrictSelf, uintptr(ruleset), 0, 0); errno != 0 {
		return fmt.Errorf("landlock_restrict_self: %w", errno)
	}
	return nil
}

// selfCheckPath is the known path the self-check opens. It always exists
// and is never granted: the B4 filter refuses "/".
const selfCheckPath = "/"

// landlockSelfCheck reports whether the calling thread is really confined:
// opening a path that no rule grants must fail with EACCES.
func landlockSelfCheck() bool {
	fd, err := syscall.Open(selfCheckPath, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
	if err == nil {
		_ = syscall.Close(fd)
		return false
	}
	return errors.Is(err, syscall.EACCES)
}

// applySandbox runs in the trampoline after no_new_privs: it enforces the
// plan's ruleset on the calling thread, which then execs the engine. It
// returns the level reached and the kernel's Landlock ABI. A plan without a
// required level applies nothing. When the self-check finds the ruleset
// ineffective the level is SandboxLevelNone.
func applySandbox(plan sandboxPlan) (level string, abi int, err error) {
	if plan.required == "" {
		return SandboxLevelNone, 0, nil
	}
	abi = landlockABI()
	if abi < 1 {
		return SandboxLevelNone, 0, nil
	}
	fs, _, _ := landlockHandled(abi)
	ruleset, err := newLandlockRuleset(abi)
	if err != nil {
		return SandboxLevelNone, abi, err
	}
	defer syscall.Close(ruleset)
	for _, g := range plan.grants {
		if len(g) < 2 {
			return SandboxLevelNone, abi, fmt.Errorf("malformed grant %q", g)
		}
		if err := addLandlockRule(ruleset, g[0], g[1:], fs); err != nil {
			return SandboxLevelNone, abi, err
		}
	}
	if err := restrictSelf(ruleset); err != nil {
		return SandboxLevelNone, abi, err
	}
	if !landlockSelfCheck() {
		return SandboxLevelNone, abi, nil
	}
	return landlockLevel(abi), abi, nil
}

// sandboxLevel is the level a trampoline run reaches on this machine,
// probed once per process.
var sandboxLevel = sync.OnceValue(probeSandboxLevel)

// probeSandboxLevel restricts a throw-away OS thread with a ruleset that
// grants nothing and runs the self-check on it. The goroutine never unlocks
// its thread, so the runtime terminates the thread, and its Landlock domain
// and no_new_privs with it, when the goroutine returns. While it is locked
// the runtime starts no new thread from it (they come from the template
// thread), so nothing else inherits the restriction.
func probeSandboxLevel() string {
	abi := landlockABI()
	if abi < 1 {
		return SandboxLevelNone
	}
	ok := make(chan bool, 1)
	go func() {
		runtime.LockOSThread()
		ok <- probeThisThread(abi)
	}()
	if !<-ok {
		return SandboxLevelNone
	}
	return landlockLevel(abi)
}

func probeThisThread(abi int) bool {
	if setNoNewPrivs() != nil {
		return false
	}
	ruleset, err := newLandlockRuleset(abi)
	if err != nil {
		return false
	}
	defer syscall.Close(ruleset)
	if restrictSelf(ruleset) != nil {
		return false
	}
	return landlockSelfCheck()
}

// SandboxLevelFor reports the OS sandbox level a RunWith with Limits of
// engine in buildDir, with env as its environment, reaches on this machine:
// SandboxLevel(), or SandboxLevelNone when the run's grants cannot be
// derived (kpsewhich missing or broken, an unsafe build dir). The caller's
// trust gate (ruling 1) decides on this level before any engine starts and
// passes it as RunOptions.SandboxLevel, so a derivation failure is routed to
// the gate instead of refusing the run (LW-175). The derivation is cached
// per engine path and modification time, so the run reuses it.
func SandboxLevelFor(engine, buildDir string, env []string) string {
	level := SandboxLevel()
	if level == SandboxLevelNone {
		return level
	}
	cmd := &exec.Cmd{Path: engine, Args: []string{engine}, Dir: buildDir, Env: env}
	if _, err := planSandbox(cmd); err != nil {
		slog.Warn("tex sandbox: grants cannot be derived; the run is at level none", "engine", engine, "error", err)
		return SandboxLevelNone
	}
	return level
}

// planSandbox derives the sandbox plan of the run cmd describes (cmd.Path
// the engine, cmd.Dir the build dir, cmd.Env its §2 environment). It is a
// variable so that tests can replace it. An error means no safe grant set
// could be derived; the run then reaches level none, and goes on without a
// ruleset only when the caller's trust gate accepted that (admitSandbox).
var planSandbox func(cmd *exec.Cmd) (sandboxPlan, error)

// The derivation itself runs kpsewhich through RunWith, so planSandbox is
// set here rather than in its declaration (an initialization cycle).
func init() { planSandbox = defaultPlanSandbox }

func defaultPlanSandbox(cmd *exec.Cmd) (sandboxPlan, error) {
	level := SandboxLevel()
	if level == SandboxLevelNone {
		return sandboxPlan{}, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return sandboxPlan{}, fmt.Errorf("locate the home dir: %w", err)
	}
	grants, err := texGrants(cmd.Path, cmd.Dir, cmd.Env, home)
	if err != nil {
		return sandboxPlan{}, err
	}
	return sandboxPlan{required: level, grants: grants}, nil
}

// systemExecDirs are the library dirs every dynamically linked engine needs
// (ADR-0002 §7). Each is resolved, and skipped when missing.
var systemExecDirs = []string{"/usr/lib", "/usr/lib64", "/lib", "/lib32", "/lib64", "/libx32"}

// systemReadFiles are single files granted read only (§7).
var systemReadFiles = []string{"/etc/ld.so.cache", "/dev/null", "/dev/urandom"}

// systemReadDirs are granted read only: fontconfig's configuration, which
// xelatex needs (§7).
var systemReadDirs = []string{"/etc/fonts"}

// shellPath is the shell xelatex starts its driver with (popen, E10). It is
// granted as a file only, so its directory is not.
const shellPath = "/bin/sh"

// texGrants builds the grants of one run of engine in buildDir, with env as
// the engine's environment and home as the user's home dir. Every grant but
// the build dir goes through the B4 filter (filterGrant). It fails when the
// build dir is unsafe or when no TEXMF tree survives the derivation and the
// filter, so a run never gets an empty or an over-broad grant set.
func texGrants(engine, buildDir string, env []string, home string) ([]string, error) {
	if !filepath.IsAbs(engine) {
		return nil, fmt.Errorf("engine path %q is not absolute", engine)
	}
	if buildDir == "" || !filepath.IsAbs(buildDir) {
		return nil, fmt.Errorf("build dir %q is not an absolute path", buildDir)
	}
	build, err := filepath.EvalSymlinks(buildDir)
	if err != nil {
		return nil, fmt.Errorf("resolve the build dir: %w", err)
	}
	homeR := resolveOrClean(home)
	if build == "/" || isAncestorOrSelf(build, homeR) {
		return nil, fmt.Errorf("build dir %s is / or contains the home dir", build)
	}
	texmf, err := cachedTexmf(engine, buildDir, env)
	if err != nil {
		return nil, err
	}
	appCaches := appCacheDirs(env, build)

	var grants []string
	seen := map[string]bool{}
	add := func(class byte, path string, protected []string) bool {
		if ok, why := filterGrant(path, protected, homeR, texmf.installRoot); !ok {
			slog.Warn("tex sandbox: read grant refused", "path", path, "reason", why)
			return false
		}
		if seen[path] {
			return true
		}
		seen[path] = true
		grants = append(grants, string(class)+path)
		return true
	}
	protected := append([]string{homeR, build}, appCaches...)

	if real, err := filepath.EvalSymlinks(engine); err == nil {
		add(grantExec, filepath.Dir(real), protected)
	} else {
		return nil, fmt.Errorf("resolve the engine: %w", err)
	}
	for _, d := range systemExecDirs {
		if r, err := filepath.EvalSymlinks(d); err == nil {
			add(grantExec, r, protected)
		}
	}
	if r, err := filepath.EvalSymlinks(shellPath); err == nil {
		add(grantExec, r, protected)
	}
	for _, d := range systemReadDirs {
		if r, err := filepath.EvalSymlinks(d); err == nil {
			add(grantRead, r, protected)
		}
	}
	for _, f := range systemReadFiles {
		if r, err := filepath.EvalSymlinks(f); err == nil {
			add(grantRead, r, protected)
		}
	}
	trees := 0
	for _, d := range texmf.trees {
		if add(grantExec, d, protected) {
			trees++
		}
	}
	if trees == 0 {
		return nil, errors.New("no TEXMF tree survived the grant filter")
	}
	exempt := exemptAppCacheRoot(homeR)
	for _, c := range appCaches {
		if exempt != "" && isAncestorOrSelf(exempt, c) {
			// The app luaotfload cache (§6, LW-162) is the one read grant
			// allowed under home: the exempt root itself or an entry in
			// it, read only. The home check is skipped for it alone; the
			// ancestor checks still apply.
			if ok, why := filterGrant(c, []string{homeR, build}, "", ""); !ok {
				slog.Warn("tex sandbox: read grant refused", "path", c, "reason", why)
				continue
			}
			if !seen[c] {
				seen[c] = true
				grants = append(grants, string(rune(grantRead))+c)
			}
			continue
		}
		add(grantRead, c, []string{homeR, build})
	}
	grants = append(grants, string(rune(grantBuild))+build)
	return grants, nil
}

// filterGrant is the B4 filter of ADR-0002 §7 for one read grant. It
// refuses "/", any path that is an ancestor of or equal to one of
// protected (the home dir, the build dir, the app cache), and any path
// under home that is not under the engine's own install root. It returns
// why a path is refused.
func filterGrant(path string, protected []string, home, installRoot string) (bool, string) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return false, "not a clean absolute path"
	}
	if path == "/" {
		return false, "the root dir"
	}
	for _, p := range protected {
		if p != "" && isAncestorOrSelf(path, p) {
			return false, "contains " + p
		}
	}
	// The install root counts only when it is a real TeX tree, never home
	// itself or one of its ancestors.
	if installRoot != "" && home != "" && isAncestorOrSelf(installRoot, home) {
		installRoot = ""
	}
	if home != "" && isAncestorOrSelf(home, path) &&
		(installRoot == "" || !isAncestorOrSelf(installRoot, path)) {
		return false, "under the home dir"
	}
	return true, ""
}

// isAncestorOrSelf reports whether dir is p or one of its ancestors. Both
// are clean absolute paths.
func isAncestorOrSelf(dir, p string) bool {
	if dir == p || dir == "/" {
		return true
	}
	return strings.HasPrefix(p, dir+"/")
}

// resolveOrClean resolves p's symlinks, or cleans it when it cannot.
func resolveOrClean(p string) string {
	if p == "" {
		return ""
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return filepath.Clean(p)
}

// appCacheExemptDir returns the app luaotfload cache root of ADR-0002 §6,
// <os.UserCacheDir()>/luz-writer/texmf-var. It must stay the same path as
// exporter.AppLuaCacheDir. It is a variable so that tests can replace it.
var appCacheExemptDir = func() string {
	d, err := os.UserCacheDir()
	if err != nil || !filepath.IsAbs(d) {
		return ""
	}
	return filepath.Join(d, "luz-writer", "texmf-var")
}

// exemptAppCacheRoot returns the resolved app cache root that may be granted
// under home, or "" when there is none or it is unsafe: it must be an
// absolute path that exists and is neither "/" nor home nor an ancestor of
// home.
func exemptAppCacheRoot(home string) string {
	d := appCacheExemptDir()
	if d == "" || !filepath.IsAbs(d) {
		return ""
	}
	r, err := filepath.EvalSymlinks(d)
	if err != nil || r == "/" || (home != "" && isAncestorOrSelf(r, home)) {
		return ""
	}
	return r
}

// appCacheDirs returns the TEXMFCACHE entries of env that lie outside the
// build dir: the read-only app luaotfload cache (§6). Missing ones are
// skipped.
func appCacheDirs(env []string, build string) []string {
	var out []string
	for _, kv := range env {
		v, ok := strings.CutPrefix(kv, "TEXMFCACHE=")
		if !ok {
			continue
		}
		for _, e := range filepath.SplitList(v) {
			if !filepath.IsAbs(e) {
				continue
			}
			r, err := filepath.EvalSymlinks(e)
			if err != nil || isAncestorOrSelf(build, r) {
				continue
			}
			out = append(out, r)
		}
	}
	return out
}

// texmfInfo is what kpsewhich tells about one engine's trees.
type texmfInfo struct {
	// trees are the expanded $TEXMF entries plus TEXMFROOT, resolved,
	// existing, deduplicated, and outside the build dir they were derived in.
	trees []string
	// installRoot is the common prefix of the engine's real path and
	// TEXMFDIST (for example ~/texlive/2025), or "" when that is "/".
	installRoot string
}

// kpsewhichTimeout bounds each kpsewhich call of the derivation.
const kpsewhichTimeout = 10 * time.Second

type texmfKey struct {
	engine string
	mtime  time.Time
}

var (
	texmfMu    sync.Mutex
	texmfCache = map[texmfKey]texmfInfo{}
)

// cachedTexmf returns the TEXMF trees of engine, deriving them on the first
// call for the engine's path and modification time, so a TeX update
// invalidates the cache. Failures are not cached.
func cachedTexmf(engine, buildDir string, env []string) (texmfInfo, error) {
	st, err := os.Stat(engine)
	if err != nil {
		return texmfInfo{}, fmt.Errorf("stat the engine: %w", err)
	}
	key := texmfKey{engine: engine, mtime: st.ModTime()}
	texmfMu.Lock()
	defer texmfMu.Unlock()
	if info, ok := texmfCache[key]; ok {
		return info, nil
	}
	info, err := deriveTexmf(engine, buildDir, env)
	if err != nil {
		return texmfInfo{}, err
	}
	texmfCache[key] = info
	return info, nil
}

// deriveTexmf asks the kpsewhich next to engine, by its absolute path and
// with the run's own environment (never the parent's), for the expanded
// $TEXMF list, TEXMFROOT and TEXMFDIST (ADR-0002 §7, E17). No SELFAUTO*
// value is ever asked for.
func deriveTexmf(engine, buildDir string, env []string) (texmfInfo, error) {
	kpse := filepath.Join(filepath.Dir(engine), "kpsewhich")
	query := func(arg string) (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), kpsewhichTimeout)
		defer cancel()
		out, _, err := ExecRunner{MaxOutputBytes: 64 << 10}.RunWith(ctx,
			RunOptions{Dir: buildDir, Env: env}, kpse, arg)
		if err != nil {
			return "", fmt.Errorf("derive the TEXMF read grants: %s %s: %w", kpse, arg, err)
		}
		return strings.TrimSpace(string(out)), nil
	}
	expanded, err := query("-expand-path=$TEXMF")
	if err != nil {
		return texmfInfo{}, err
	}
	root, err := query("-var-value=TEXMFROOT")
	if err != nil {
		return texmfInfo{}, err
	}
	dist, err := query("-var-value=TEXMFDIST")
	if err != nil {
		return texmfInfo{}, err
	}
	build := resolveOrClean(buildDir)
	var info texmfInfo
	for _, e := range append(strings.Split(expanded, ":"), root) {
		e = strings.TrimSpace(e)
		if e == "" || !filepath.IsAbs(e) {
			continue
		}
		r, err := filepath.EvalSymlinks(e)
		if err != nil {
			continue // a missing tree needs no grant
		}
		if isAncestorOrSelf(build, r) || slices.Contains(info.trees, r) {
			continue // the build dir is granted on its own
		}
		info.trees = append(info.trees, r)
	}
	if len(info.trees) == 0 {
		return texmfInfo{}, fmt.Errorf("derive the TEXMF read grants: %s listed no existing tree", kpse)
	}
	if realEngine, err := filepath.EvalSymlinks(engine); err == nil && filepath.IsAbs(dist) {
		if d, err := filepath.EvalSymlinks(dist); err == nil {
			if c := commonDir(realEngine, d); c != "/" {
				info.installRoot = c
			}
		}
	}
	return info, nil
}

// commonDir is the longest common directory prefix of two clean absolute
// paths.
func commonDir(a, b string) string {
	as := strings.Split(a, "/")
	bs := strings.Split(b, "/")
	n := 0
	for n < len(as) && n < len(bs) && as[n] == bs[n] {
		n++
	}
	if c := strings.Join(as[:n], "/"); c != "" {
		return c
	}
	return "/"
}
