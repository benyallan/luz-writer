package exporter

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/benyallan/luz-writer/internal/compiler/engines"
)

// This file implements step 4 of the pdf pipeline (spec04 §3.1, invariant I-04) under the runtime
// restrictions of ADR-0002: the TeX run itself is the security boundary (D-22).
//
//   - §1 the fixed command line, run from the build directory;
//   - §2 an environment built from an allowlist, never inherited;
//   - §5 per-pass deadlines, RLIMIT_AS and RLIMIT_FSIZE through the engines trampoline, and a
//     watchdog on the bytes TeX writes;
//   - §6 a per-run luaotfload cache, layered over the read-only app cache of luacache.go when
//     TexRunOptions.LuaCache is set, and a read-only luaotfload.conf for lualatex;
//   - §9 results are read back without following anything the run planted.

const (
	// MaxTexPasses is the most engine passes one RunTex makes (I-04).
	MaxTexPasses = 3
	// DefaultTexPassTimeout bounds each pass (ADR-0002 §5, ruling 4).
	DefaultTexPassTimeout = 120 * time.Second
	// DefaultTexAddressSpace is the default memory limit of the engine (ruling 4).
	DefaultTexAddressSpace uint64 = 4 << 30
	// DefaultTexWriteBudget is the default number of bytes a run may add to the build directory
	// over its baseline (ADR-0002 §5).
	DefaultTexWriteBudget int64 = 1 << 30
	// minTexFileSize is the floor of the default per-file cap, max(1 GiB, 2 × asset bytes).
	minTexFileSize uint64 = 1 << 30
	// defaultTexWatchInterval is how often the watchdog measures the build directory.
	defaultTexWatchInterval = 500 * time.Millisecond
	// texLogTailLines is how many log lines a TexError carries.
	texLogTailLines = 40
	// maxTexLogBytes is how much of the end of the .log RunTex keeps.
	maxTexLogBytes = 16 << 20
	// maxTexAuxBytes bounds the .aux and .toc files RunTex hashes to decide on a rerun.
	maxTexAuxBytes = 64 << 20
	// texRerunMarker is the LaTeX warning that asks for another pass.
	texRerunMarker = "Rerun to get cross-references right"
)

// Per-run directories inside the build directory (ADR-0002 §2).
const (
	texVarDirName    = engines.TexVarDir
	texConfigDirName = engines.TexConfigDir
	texTmpDirName    = engines.TexTmpDir
	luaotfloadConf   = "luaotfload.conf"
)

// luaotfloadConfData restricts luaotfload to the TEXMF trees (ADR-0002 §6, E18). It is the
// config of a warm-up run and of a run without an app cache. It does not set
// `update-live = false`: with a cold per-run cache luaotfload then has no names database and may
// not build one. A run seeded from the app cache uses luaotfloadSeededConfData instead.
const luaotfloadConfData = "[db]\nlocation-precedence = texmf\n"

// texEngineArgs are the engine flags of ADR-0002 §1, before the main file. Never add --safer,
// --nosocket/--no-socket, -output-directory or -recorder.
var texEngineArgs = []string{"-no-shell-escape", "-interaction=nonstopmode", "-halt-on-error"}

var (
	// ErrTexFailed is wrapped by every error of a TeX run that started and did not produce a
	// usable PDF. The error is a *TexError, which carries the diagnostic and the last 40 log
	// lines. The more specific errors below are wrapped as well when they apply.
	ErrTexFailed = errors.New("exporter: tex run failed")
	// ErrTexTimeout: a pass exceeded TexRunOptions.PassTimeout.
	ErrTexTimeout = errors.New("exporter: tex pass timed out")
	// ErrTexFileTooLarge: the engine or its driver hit the per-file cap (SIGXFSZ, or a file
	// truncated at the cap).
	ErrTexFileTooLarge = errors.New("exporter: tex output exceeded the per-file limit")
	// ErrTexOutOfMemory: the engine ran out of memory, or of its memory limit where it has one.
	ErrTexOutOfMemory = errors.New("exporter: tex engine ran out of memory")
	// ErrTexWriteBudget: the watchdog killed the run because it wrote more than the budget.
	ErrTexWriteBudget = errors.New("exporter: tex run exceeded the write budget")
	// ErrTexReadBack: a result file failed the ADR-0002 §9 checks (not a regular file, a link,
	// too large, swapped while opened) or the PDF is incomplete.
	ErrTexReadBack = errors.New("exporter: tex result refused")

	// ErrTexUntrusted is returned, before any engine starts, when the profile has custom TeX
	// or imported fonts, no OS sandbox is available, and the project was not confirmed as trusted
	// (ADR-0002 ruling 1, D-38, R-9).
	ErrTexUntrusted = errors.New("exporter: custom TeX or imported fonts need the project trust confirmation")
	// ErrTexRunner is returned when the CommandRunner cannot pass an explicit environment
	// (it is not an engines.EnvRunner). RunTex never falls back to an inherited environment.
	ErrTexRunner = errors.New("exporter: command runner cannot pass an explicit environment")
	// ErrTexMainFile is returned for a main file that is not a plain .tex base name present
	// in the build directory.
	ErrTexMainFile = errors.New("exporter: invalid tex main file")
	// ErrTexLimits is returned, before any engine starts, for TexRunOptions limits that cannot
	// work, such as a FileSizeBytes smaller than the largest placed asset.
	ErrTexLimits = errors.New("exporter: invalid tex run limits")
)

// errReadBackRefused marks a §9 refusal inside this file.
var errReadBackRefused = errors.New("refused")

// openReadBackNoFollow, when set by the platform (Linux, texrun_linux.go), opens a read-back file
// with O_NOFOLLOW relative to its parent opened through the root. Elsewhere openReadBack uses
// root.OpenFile, which never leaves the root but resolves symlinks inside it; the Lstat and
// same-file checks then refuse a link.
var openReadBackNoFollow func(root *os.Root, name string) (*os.File, error)

// TexRunOptions are the per-profile settings of one RunTex call (ADR-0002 ruling 4). A zero
// field means its default.
type TexRunOptions struct {
	// PassTimeout bounds each engine pass. Default DefaultTexPassTimeout.
	PassTimeout time.Duration
	// AddressSpaceBytes is the engine's memory limit (engines.Limits). Default DefaultTexAddressSpace. It has no
	// effect where engines.MemoryLimitSupported is false.
	AddressSpaceBytes uint64
	// FileSizeBytes caps each file the engine or its driver writes (RLIMIT_FSIZE), including
	// the PDF. Default max(1 GiB, 2 × the bytes under assets/ in the build directory). An
	// explicit value smaller than the largest file under assets/ is refused with ErrTexLimits.
	FileSizeBytes uint64
	// WriteBudgetBytes is how much the build directory may grow over its size just before the
	// first pass. Placed assets and generated .tex files are part of that baseline and do not
	// count. Default DefaultTexWriteBudget.
	WriteBudgetBytes int64
	// WatchdogInterval is how often the write budget is checked. Default 500 ms.
	WatchdogInterval time.Duration

	// HasCustomTeX is true when the profile includes TeX the app did not generate: a custom
	// preamble, user TeX, or plugin TeX that is not part of a signed solver preset.
	HasCustomTeX bool
	// HasImportedFonts is true when the run may load font files that the project brought in, not
	// those of TeX Live or the system (D-38). FontSet.Files counts as well, so a caller that sets
	// it need not set this.
	HasImportedFonts bool
	// TrustConfirmed is asked, with the sandbox level, when there is custom TeX or an imported
	// font and the level is engines.SandboxLevelNone. It returns whether the user confirmed that
	// they trust this project's TeX and fonts (ruling 1; the UI is LW-164). A nil callback counts
	// as "not confirmed". One export may ask more than once: for each unit, and for the warm-up.
	TrustConfirmed func(sandboxLevel string) bool

	// LuaCache, when set, layers the read-only app luaotfload cache under lualatex runs
	// (ADR-0002 §6). Nil keeps a cold per-run cache.
	LuaCache *LuaCache
	// FontSet is the profile's font set (the solver's font choices plus the imported fonts).
	// A lualatex run with LuaCache warms its entry up first when it is missing.
	FontSet LuaFontSet
}

// hasImportedFonts reports whether a run with o may load a font file of the project.
func (o TexRunOptions) hasImportedFonts() bool { return o.HasImportedFonts || len(o.FontSet.Files) > 0 }

// untrusted names, for the user, what of the project a run with o parses that the app did not
// make. It is empty when there is nothing.
func (o TexRunOptions) untrusted() string {
	switch custom, fonts := o.HasCustomTeX, o.hasImportedFonts(); {
	case custom && fonts:
		return "this project's custom TeX and imported fonts"
	case custom:
		return "this project's custom TeX"
	case fonts:
		return "this project's imported fonts"
	}
	return ""
}

// TexLimits are the limits a run applied (ADR-0002 R-9). A limit the platform could not enforce
// is zero: AddressSpaceBytes where engines.MemoryLimitSupported is false (macOS) or when a pass ran
// without it (engines.RunOptions.OnNoMemoryLimit), and FileSizeBytes where
// engines.TrampolineSupported is false (Windows).
type TexLimits struct {
	PassTimeout       time.Duration
	MaxPasses         int
	AddressSpaceBytes uint64
	FileSizeBytes     uint64
	WriteBudgetBytes  int64
}

// TexRunResult is the outcome of RunTex. On error the fields that were known are still set.
type TexRunResult struct {
	// PDFPath is the absolute path of the PDF in the build directory. Read it only through
	// BuildWorkspace.OpenTexOutput (ADR-0002 §9).
	PDFPath string
	// Passes is the number of engine passes that ran.
	Passes int
	// Log is the end (at most 16 MiB) of the last pass's .log.
	Log string
	// SandboxLevel is the OS sandbox level of the run (engines.SandboxLevel*): the level the
	// trampoline reported having reached (the lowest over the passes), or, before any pass ran or
	// where there is no trampoline, the level the trust gate decided on (engines.SandboxLevelFor).
	// It is engines.SandboxLevelNone when the Landlock grants cannot be derived (LW-175).
	SandboxLevel string
	// Limits are the limits applied.
	Limits TexLimits
}

// TexError is the error of a failed TeX run. It wraps ErrTexFailed, Kind (one of the ErrTex*
// errors above, or nil) and the underlying cause.
type TexError struct {
	// Pass is the pass that failed (1-based); 0 when it happened after the last pass.
	Pass int
	// Kind is the specific failure, or nil for a plain engine error.
	Kind error
	// Diagnostic is the user-facing explanation.
	Diagnostic string
	// LogTail is the last 40 lines of the .log, when there is one.
	LogTail string
	// Err is the underlying cause, if any.
	Err error
}

func (e *TexError) Error() string {
	var b strings.Builder
	b.WriteString("exporter: tex run failed")
	if e.Pass > 0 {
		fmt.Fprintf(&b, " in pass %d", e.Pass)
	}
	b.WriteString(": ")
	b.WriteString(e.Diagnostic)
	if e.Err != nil {
		b.WriteString(": ")
		b.WriteString(e.Err.Error())
	}
	if e.LogTail != "" {
		b.WriteString("\n--- last log lines ---\n")
		b.WriteString(e.LogTail)
	}
	return b.String()
}

// Unwrap lets errors.Is match ErrTexFailed, Kind and the cause.
func (e *TexError) Unwrap() []error {
	errs := []error{ErrTexFailed}
	if e.Kind != nil {
		errs = append(errs, e.Kind)
	}
	if e.Err != nil {
		errs = append(errs, e.Err)
	}
	return errs
}

// RunTex compiles mainFile in ws with the engine at binary, re-running until references are
// stable, at most MaxTexPasses times (spec04 §3.1 step 4, ADR-0002 R-1..R-10).
//
// binary must be an absolute path (EngineStatus.BinaryPath). mainFile must be a plain base name
// ending in .tex, already written into ws. r must be an engines.EnvRunner, or ErrTexRunner is
// returned: the engine gets only the ADR-0002 §2 environment, never the parent's. On Unix each
// pass starts through the engines sandbox trampoline with RLIMIT_AS and RLIMIT_FSIZE.
//
// A pass is followed by another only when its log asks for one ("Rerun to get cross-references
// right") or the .aux or .toc changed during it. Every failure returns a *TexError wrapping
// ErrTexFailed with a clear diagnostic; it concerns this profile only, and the caller goes on
// with the rest of the batch (BLOCK_POLICY). Cancelling ctx stops the run and returns an error
// wrapping ctx's error instead.
func RunTex(ctx context.Context, r engines.CommandRunner, binary string, ws *BuildWorkspace, mainFile string, opts TexRunOptions) (TexRunResult, error) {
	res := TexRunResult{SandboxLevel: engines.SandboxLevel()}
	if ws == nil {
		return res, ErrWorkspaceClosed
	}
	if !filepath.IsAbs(binary) {
		return res, fmt.Errorf("exporter: tex engine %q: %w", binary, engines.ErrRelativePath)
	}
	stem, err := checkMainFile(mainFile)
	if err != nil {
		return res, err
	}
	er, ok := r.(engines.EnvRunner)
	if !ok {
		return res, ErrTexRunner
	}

	// The level this run reaches, before any engine starts: none when the Landlock grants cannot
	// be derived (LW-175). The app cache only adds a read grant, so the gate derives without it;
	// each pass then passes this level on as the one accepted, so a derivation that fails later
	// is refused rather than run below it.
	res.SandboxLevel = sandboxLevelFor(binary, ws.Dir, engines.TexEnv(binary, ws.Dir, "", runtime.GOOS, os.Getenv))
	gateLevel := res.SandboxLevel

	// Ruling 1: without an OS sandbox, custom TeX and imported fonts (D-38) are used only once
	// the user trusts them.
	if what := opts.untrusted(); what != "" && res.SandboxLevel == engines.SandboxLevelNone &&
		(opts.TrustConfirmed == nil || !opts.TrustConfirmed(res.SandboxLevel)) {
		return res, fmt.Errorf("%w: no OS sandbox is available for TeX on this system, and %s could read "+
			"any file you can read; confirm that you trust this project to export it", ErrTexUntrusted, what)
	}

	root, err := ws.rootHandle()
	if err != nil {
		return res, err
	}
	if info, err := root.Lstat(mainFile); err != nil || !info.Mode().IsRegular() {
		return res, fmt.Errorf("%w: %q is not a regular file in the build directory", ErrTexMainFile, mainFile)
	}
	assetBytes := treeSize(root, assetsDirName)
	if err := checkFileCap(root, opts.FileSizeBytes); err != nil {
		return res, err
	}
	appCache, err := prepareTexRun(ctx, er, binary, root, opts)
	if err != nil {
		return res, fmt.Errorf("exporter: prepare tex run: %w", err)
	}

	baseline := treeSize(root, ".")
	lim := resolveTexLimits(opts, assetBytes)
	res.Limits = lim
	if !engines.TrampolineSupported() {
		res.Limits.FileSizeBytes = 0
	}
	if !memoryLimitSupported() {
		res.Limits.AddressSpaceBytes = 0
	}

	p := texPass{
		runner:   er,
		binary:   binary,
		args:     append(append([]string{}, texEngineArgs...), mainFile),
		ws:       ws,
		root:     root,
		run:      engines.RunOptions{Dir: ws.Dir, Env: engines.TexEnv(binary, ws.Dir, appCache, runtime.GOOS, os.Getenv)},
		lim:      lim,
		baseline: baseline,
		before:   snapshotTree(root),
		interval: opts.WatchdogInterval,
		stem:     stem,

		memoryLimited: memoryLimitSupported(),
	}
	if p.interval <= 0 {
		p.interval = defaultTexWatchInterval
	}
	p.run.Limits = &engines.Limits{AddressSpace: lim.AddressSpaceBytes, FileSize: lim.FileSizeBytes}
	p.run.SandboxLevel = gateLevel
	p.run.OnNoMemoryLimit = func() { res.Limits.AddressSpaceBytes, p.memoryLimited = 0, false }
	reached := ""
	p.run.OnSandboxLevel = func(level string) {
		if reached == "" || texSandboxRank(level) < texSandboxRank(reached) {
			reached = level
		}
		res.SandboxLevel = reached
	}

	for pass := 1; pass <= MaxTexPasses; pass++ {
		res.Passes = pass
		before, err := p.auxState()
		if err != nil {
			return res, p.fail(pass, ErrTexReadBack, "an auxiliary file of the previous pass was refused", "", err)
		}
		log, err := p.runPass(ctx, pass)
		res.Log = log
		if err != nil {
			return res, err
		}
		after, err := p.auxState()
		if err != nil {
			return res, p.fail(pass, ErrTexReadBack, "an auxiliary file written by the engine was refused", log, err)
		}
		if !strings.Contains(log, texRerunMarker) && before == after {
			break
		}
	}

	if err := p.checkPDF(); err != nil {
		return res, err
	}
	res.PDFPath = filepath.Join(ws.Dir, stem+".pdf")
	return res, nil
}

// sandboxLevelFor is engines.SandboxLevelFor; tests replace it to play a failed derivation.
var sandboxLevelFor = engines.SandboxLevelFor

// texSandboxRank orders the sandbox levels, so that the lowest one reached is reported.
func texSandboxRank(level string) int {
	switch level {
	case engines.SandboxLevelLandlockFS:
		return 1
	case engines.SandboxLevelLandlockFSNet:
		return 2
	}
	return 0
}

// checkMainFile accepts a plain base name ending in .tex and returns it without the extension.
func checkMainFile(name string) (string, error) {
	stem, ok := strings.CutSuffix(name, ".tex")
	if !ok || stem == "" || strings.HasPrefix(name, "-") || strings.ContainsAny(name, "/\\\x00") ||
		filepath.Base(name) != name || !filepath.IsLocal(name) {
		return "", fmt.Errorf("%w: %q must be a .tex base name with no path separators", ErrTexMainFile, name)
	}
	return stem, nil
}

// isLuaEngine reports whether binary is a LuaTeX engine (lualatex, luahblatex, ...).
func isLuaEngine(binary string) bool {
	base := strings.ToLower(strings.TrimSuffix(filepath.Base(binary), ".exe"))
	return strings.HasPrefix(base, "lua")
}

// resolveTexLimits fills the defaults of opts. assetBytes is the size of the placed assets.
func resolveTexLimits(opts TexRunOptions, assetBytes int64) TexLimits {
	l := TexLimits{
		PassTimeout:       opts.PassTimeout,
		MaxPasses:         MaxTexPasses,
		AddressSpaceBytes: opts.AddressSpaceBytes,
		FileSizeBytes:     opts.FileSizeBytes,
		WriteBudgetBytes:  opts.WriteBudgetBytes,
	}
	if l.PassTimeout <= 0 {
		l.PassTimeout = DefaultTexPassTimeout
	}
	if l.AddressSpaceBytes == 0 {
		l.AddressSpaceBytes = DefaultTexAddressSpace
	}
	if l.FileSizeBytes == 0 {
		l.FileSizeBytes = max(minTexFileSize, 2*uint64(max(assetBytes, 0)))
	}
	if l.WriteBudgetBytes <= 0 {
		l.WriteBudgetBytes = DefaultTexWriteBudget
	}
	return l
}

// checkFileCap refuses an explicit per-file cap below the largest placed asset (ADR-0002 §5): the
// assets are read, not written, by the run, but a cap that small could never hold a PDF that
// embeds them, and it is almost certainly a profile mistake. Zero (the default) always passes.
func checkFileCap(root *os.Root, fileCap uint64) error {
	if fileCap == 0 {
		return nil
	}
	name, size := largestFile(root, assetsDirName)
	if size > 0 && fileCap < uint64(size) {
		return fmt.Errorf("%w: the per-file limit of %d bytes is smaller than the placed asset %s (%d bytes); "+
			"set it to at least %d bytes, or to 0 for the default of max(1 GiB, 2 × asset bytes)",
			ErrTexLimits, fileCap, name, size, size)
	}
	return nil
}

// prepareTexRun is the cache preparation hook of a run. It creates the per-run directories of
// the §2 environment and, for lualatex, the read-only luaotfload.conf (R-8). With
// opts.LuaCache it also gets the app cache entry of opts.FontSet (warming it up when missing),
// seeds the names database into the per-run cache and returns the entry, which texEnv layers
// into TEXMFCACHE (§6, E15). It can run again on the same workspace (split_per_node).
func prepareTexRun(ctx context.Context, r engines.EnvRunner, binary string, root *os.Root, opts TexRunOptions) (string, error) {
	if err := makeRunDirs(root); err != nil {
		return "", err
	}
	if !isLuaEngine(binary) {
		return "", nil
	}
	conf, entry := luaotfloadConfData, ""
	if opts.LuaCache != nil {
		e, ok, err := opts.LuaCache.entryFor(ctx, r, binary, root, opts)
		if err != nil {
			return "", err
		}
		if ok {
			if err := seedLuaNames(root, e); err != nil {
				return "", fmt.Errorf("seed the luaotfload names database: %w", err)
			}
			conf, entry = luaotfloadSeededConfData, e
		}
	}
	return entry, writeLuaotfloadConf(root, conf)
}

// makeRunDirs creates the per-run directories of the §2 environment.
func makeRunDirs(root *os.Root) error {
	for _, d := range []string{texVarDirName, texConfigDirName, texTmpDirName} {
		if err := root.Mkdir(d, buildDirPerm); err != nil {
			if !errors.Is(err, fs.ErrExist) {
				return err
			}
			if info, err := root.Lstat(d); err != nil || !info.IsDir() {
				return fmt.Errorf("%s exists and is not a directory", d)
			}
		}
	}
	return nil
}

// writeLuaotfloadConf writes ./luaotfload.conf with mode 0444 (§6).
func writeLuaotfloadConf(root *os.Root, conf string) error {
	if err := root.Remove(luaotfloadConf); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	f, err := root.OpenFile(luaotfloadConf, os.O_WRONLY|os.O_CREATE|os.O_EXCL, copiedAssetPerm)
	if err != nil {
		return err
	}
	_, werr := f.WriteString(conf)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	return werr
}

// treeSize returns the total size of the regular files under dir (in root), not following
// symlinks. Entries that vanish during the walk are skipped. A missing dir has size 0.
func treeSize(root *os.Root, dir string) (total int64) {
	_ = fs.WalkDir(root.FS(), dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			total += info.Size()
		}
		return nil
	})
	return total
}

// largestFile returns the slash path (relative to root) and size of the largest regular file under
// dir, not following symlinks. It returns "", 0 when there is none.
func largestFile(root *os.Root, dir string) (name string, size int64) {
	_ = fs.WalkDir(root.FS(), dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		if info, err := d.Info(); err == nil && info.Size() > size {
			name, size = p, info.Size()
		}
		return nil
	})
	return name, size
}

// fileStamp identifies the content of a file well enough to tell whether a run rewrote it.
type fileStamp struct {
	size    int64
	modTime time.Time
}

// snapshotTree records the regular files in root before the first pass: placed assets, the
// generated .tex, seeded caches and anything an earlier run on the workspace left.
func snapshotTree(root *os.Root) map[string]fileStamp {
	snap := map[string]fileStamp{}
	_ = fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			snap[p] = fileStamp{size: info.Size(), modTime: info.ModTime()}
		}
		return nil
	})
	return snap
}

// largestWritten returns the size of the largest regular file in root that is not in before, or
// whose size or modification time changed since: the largest file the run itself wrote (R-7).
func largestWritten(root *os.Root, before map[string]fileStamp) int64 {
	var largest int64
	_ = fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		if old, ok := before[p]; ok && old.size == info.Size() && old.modTime.Equal(info.ModTime()) {
			return nil
		}
		largest = max(largest, info.Size())
		return nil
	})
	return largest
}

// texPass holds what every pass of one RunTex shares.
type texPass struct {
	runner   engines.EnvRunner
	binary   string
	args     []string
	ws       *BuildWorkspace
	root     *os.Root
	run      engines.RunOptions
	lim      TexLimits
	baseline int64
	before   map[string]fileStamp // files present before the first pass; not TeX-written
	interval time.Duration
	stem     string

	memoryLimited bool // every pass so far had the memory limit
}

var (
	errPassTimeout    = errors.New("pass deadline")
	errOverTexBudget  = errors.New("write budget")
	texOutOfMemoryLog = []string{"not enough memory", "out of memory", "memory allocation failed", "cannot allocate memory"}
)

// runPass runs one engine pass under its deadline and the watchdog, and returns its log.
func (p *texPass) runPass(ctx context.Context, pass int) (string, error) {
	passCtx, cancelPass := context.WithTimeoutCause(ctx, p.lim.PassTimeout, errPassTimeout)
	defer cancelPass()
	runCtx, kill := context.WithCancelCause(passCtx)
	defer kill(nil)

	done := make(chan struct{})
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		t := time.NewTicker(p.interval)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				if p.overBudget() {
					kill(errOverTexBudget)
					return
				}
			}
		}
	}()
	_, _, runErr := p.runner.RunWith(runCtx, p.run, p.binary, p.args...)
	close(done)
	<-watched
	// A writer faster than the watchdog interval is caught here.
	if runErr == nil && p.overBudget() {
		kill(errOverTexBudget)
		runErr = errOverTexBudget
	}

	log, logErr := p.readLog()
	if logErr != nil {
		return "", p.fail(pass, ErrTexReadBack, "the engine log was refused", "", logErr)
	}
	// Only files the run wrote can have hit RLIMIT_FSIZE; placed assets and other files present
	// before the first pass do not count, as for the write budget.
	atFileCap := p.limitsEnforced() && uint64(largestWritten(p.root, p.before)) >= p.lim.FileSizeBytes
	if runErr == nil && !atFileCap {
		return log, nil
	}

	switch {
	case context.Cause(runCtx) == errOverTexBudget:
		return log, p.fail(pass, ErrTexWriteBudget,
			fmt.Sprintf("the run wrote more than %d bytes and was stopped", p.lim.WriteBudgetBytes), log, nil)
	case ctx.Err() != nil:
		return log, fmt.Errorf("exporter: tex run cancelled in pass %d: %w", pass, context.Cause(ctx))
	case context.Cause(passCtx) == errPassTimeout:
		return log, p.fail(pass, ErrTexTimeout,
			fmt.Sprintf("pass %d exceeded %s", pass, p.lim.PassTimeout), log, nil)
	case errors.Is(runErr, engines.ErrFileSizeLimit) || atFileCap:
		return log, p.fail(pass, ErrTexFileTooLarge,
			fmt.Sprintf("a file exceeded the per-file limit of %d bytes", p.lim.FileSizeBytes), log, runErr)
	case errors.Is(runErr, engines.ErrTrampoline):
		return log, p.fail(pass, nil, "the TeX sandbox could not be set up", log, runErr)
	case outOfMemory(log, runErr, p.memoryLimited):
		diag := "the engine ran out of memory"
		if p.memoryLimited {
			diag = fmt.Sprintf("the engine ran out of its memory limit (%d bytes)", p.lim.AddressSpaceBytes)
		}
		return log, p.fail(pass, ErrTexOutOfMemory, diag, log, runErr)
	case errors.Is(runErr, engines.ErrCrashed):
		return log, p.fail(pass, nil, "the engine crashed", log, runErr)
	}
	var ee *exec.ExitError
	if errors.As(runErr, &ee) {
		diag := firstLogError(log)
		var status *engines.StatusError
		if diag == "" && errors.As(runErr, &status) {
			diag = fmt.Sprintf("the engine %s (0x%X)", status.Reason, status.Code)
			if status.NotLoaded {
				diag += ". Repair or install the TeX distribution again"
			}
		}
		if diag == "" {
			diag = fmt.Sprintf("the engine stopped with exit code %d", ee.ExitCode())
		}
		return log, p.fail(pass, nil, diag, log, runErr)
	}
	return log, p.fail(pass, nil, "the engine could not be run", log, runErr)
}

// memoryLimitSupported reports whether a memory limit is applied on this platform. Tests replace it.
var memoryLimitSupported = engines.MemoryLimitSupported

// limitsEnforced reports whether RLIMIT_FSIZE is applied on this platform.
func (p *texPass) limitsEnforced() bool { return engines.TrampolineSupported() }

// overBudget reports whether the build directory grew by more than the write budget.
func (p *texPass) overBudget() bool {
	size := treeSize(p.root, ".")
	return size-p.baseline > p.lim.WriteBudgetBytes
}

// outOfMemory reports whether a failure looks like the engine running out of memory. A crash
// counts only when the engine has a memory limit.
func outOfMemory(log string, err error, limited bool) bool {
	if limited && errors.Is(err, engines.ErrCrashed) {
		return true
	}
	lower := strings.ToLower(log)
	for _, s := range texOutOfMemoryLog {
		if strings.Contains(lower, s) {
			return true
		}
	}
	return false
}

// fail builds the *TexError of a pass.
func (p *texPass) fail(pass int, kind error, diag, log string, err error) error {
	return &TexError{Pass: pass, Kind: kind, Diagnostic: diag, LogTail: lastLines(log, texLogTailLines), Err: err}
}

// readLog reads the end of <stem>.log through the §9 checks. A missing log is empty.
func (p *texPass) readLog() (string, error) {
	f, info, err := openReadBack(p.root, p.stem+".log", 0)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer f.Close()
	off := max(info.Size()-maxTexLogBytes, 0)
	b, err := io.ReadAll(io.NewSectionReader(f, off, info.Size()-off))
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// auxState hashes <stem>.aux and <stem>.toc. A missing file hashes as empty.
func (p *texPass) auxState() (string, error) {
	var state strings.Builder
	for _, ext := range []string{".aux", ".toc"} {
		f, _, err := openReadBack(p.root, p.stem+ext, maxTexAuxBytes)
		if errors.Is(err, fs.ErrNotExist) {
			state.WriteString(ext + ":-;")
			continue
		}
		if err != nil {
			return "", err
		}
		h := sha256.New()
		_, err = io.Copy(h, f)
		f.Close()
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&state, "%s:%x;", ext, h.Sum(nil))
	}
	return state.String(), nil
}

// checkPDF verifies that <stem>.pdf passes the §9 checks, is within the per-file limit and is
// complete (it ends with %%EOF).
func (p *texPass) checkPDF() error {
	name := p.stem + ".pdf"
	var maxSize int64
	if p.limitsEnforced() {
		maxSize = int64(p.lim.FileSizeBytes)
	}
	f, info, err := openReadBack(p.root, name, maxSize)
	if err != nil {
		diag := "the PDF was refused"
		if errors.Is(err, fs.ErrNotExist) {
			diag = "the engine produced no PDF"
		}
		return p.fail(0, ErrTexReadBack, diag, "", err)
	}
	defer f.Close()
	if maxSize > 0 && info.Size() >= maxSize {
		return p.fail(0, ErrTexFileTooLarge,
			fmt.Sprintf("the PDF reached the per-file limit of %d bytes and is truncated", maxSize), "", nil)
	}
	const tailLen = 1024
	off := max(info.Size()-tailLen, 0)
	tail, err := io.ReadAll(io.NewSectionReader(f, off, info.Size()-off))
	if err != nil {
		return p.fail(0, ErrTexReadBack, "the PDF could not be read", "", err)
	}
	if !strings.Contains(string(tail), "%%EOF") {
		return p.fail(0, ErrTexReadBack, "the PDF is incomplete (no %%EOF trailer)", "", nil)
	}
	return nil
}

// openReadBack opens name in root for reading only if it is safe to (ADR-0002 §9): Lstat must
// show a regular file, not a symlink, with exactly one link and at most maxSize bytes (when
// maxSize > 0); the file is then opened without following links (O_NOFOLLOW on Linux) and the
// opened file, checked with Fstat, must be a regular file, that same file (same device and inode)
// and still have one link. A missing file returns an error wrapping fs.ErrNotExist; any refusal wraps
// errReadBackRefused.
func openReadBack(root *os.Root, name string, maxSize int64) (*os.File, fs.FileInfo, error) {
	li, err := root.Lstat(name)
	if err != nil {
		return nil, nil, err
	}
	if !li.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("%s: %w: not a regular file (mode %s)", name, errReadBackRefused, li.Mode().Type())
	}
	if n := linkCount(li); n != 1 {
		return nil, nil, fmt.Errorf("%s: %w: %d hard links", name, errReadBackRefused, n)
	}
	if maxSize > 0 && li.Size() > maxSize {
		return nil, nil, fmt.Errorf("%s: %w: %d bytes is over the %d byte limit", name, errReadBackRefused, li.Size(), maxSize)
	}
	var f *os.File
	if openReadBackNoFollow != nil {
		f, err = openReadBackNoFollow(root, name)
	} else {
		f, err = root.OpenFile(name, os.O_RDONLY|readBackOpenFlags, 0)
	}
	if err != nil {
		return nil, nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	if !fi.Mode().IsRegular() || !os.SameFile(li, fi) || linkCount(fi) != 1 {
		f.Close()
		return nil, nil, fmt.Errorf("%s: %w: changed while being opened", name, errReadBackRefused)
	}
	return f, fi, nil
}

// OpenTexOutput opens a file the TeX run wrote at the top of the workspace (such as the PDF of
// TexRunResult.PDFPath, given by base name) under the ADR-0002 §9 checks, for reading. Copying
// the PDF to its output path must read from this handle, never reopen the path. maxSize > 0
// refuses larger files. The caller closes the file.
func (b *BuildWorkspace) OpenTexOutput(name string, maxSize int64) (*os.File, error) {
	if err := checkSegment(name); err != nil {
		return nil, fmt.Errorf("exporter: open tex output: %w", err)
	}
	root, err := b.rootHandle()
	if err != nil {
		return nil, err
	}
	f, _, err := openReadBack(root, name, maxSize)
	if err != nil {
		return nil, fmt.Errorf("exporter: open tex output: %w", err)
	}
	return f, nil
}

// rootHandle returns the workspace root, or ErrWorkspaceClosed.
func (b *BuildWorkspace) rootHandle() (*os.Root, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.root == nil {
		return nil, ErrWorkspaceClosed
	}
	return b.root, nil
}

// lastLines returns the last n lines of s.
func lastLines(s string, n int) string {
	s = strings.TrimRight(s, "\r\n")
	if s == "" {
		return ""
	}
	i := len(s)
	for range n {
		j := strings.LastIndexByte(s[:i], '\n')
		if j < 0 {
			return s
		}
		i = j
	}
	return s[i+1:]
}
