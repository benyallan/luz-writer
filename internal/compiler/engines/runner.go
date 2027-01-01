package engines

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// CommandRunner runs external programs. It exists so that code which starts
// TeX binaries can be tested with a fake (luz-context EXTERNAL_PROCS).
type CommandRunner interface {
	// LookPath resolves a program name to an absolute path.
	LookPath(name string) (string, error)
	// Run starts name with args in dir and waits for it to exit. It returns
	// what the program wrote to stdout and stderr.
	Run(ctx context.Context, dir string, name string, args ...string) (stdout, stderr []byte, err error)
}

// RunOptions configures one RunWith call (ADR-0002 R-2, R-4).
type RunOptions struct {
	// Dir is the working directory. Empty means the caller's.
	Dir string
	// Env is the complete environment of the program, as "KEY=value"
	// entries. It is used as is and never merged with the parent's: nil and
	// empty both mean an empty environment.
	Env []string
	// Limits, when non-nil, runs the program through the sandbox trampoline
	// (TrampolineSupported), which applies them before it execs the program.
	// Where the trampoline is not supported the program runs directly and
	// the limits are not applied, except AddressSpace on Windows; callers
	// report that (ADR-0002 R-9).
	Limits *Limits
	// SandboxLevel is the lowest OS sandbox level the caller's trust gate
	// accepted for this run (ruling 1, LW-175): one of the SandboxLevel*
	// names, or empty. Empty accepts nothing below the machine level
	// (SandboxLevel()): a run whose grants cannot be derived is refused.
	// Only an explicit SandboxLevelNone lets such a run go on without a
	// Landlock ruleset. It is a floor, never a request to weaken the
	// sandbox: when the grants can be derived the machine-level ruleset is
	// always applied. Any other value is an error. Used with Limits only.
	SandboxLevel string
	// OnSandboxLevel, when set, is called once the trampoline exec'd the
	// program, with the level it reported having reached. It is not called
	// when the trampoline is not used or the run was refused.
	OnSandboxLevel func(level string)
	// OnNoMemoryLimit, when set, is called once the program has ended, when
	// it ran without Limits.AddressSpace although MemoryLimitSupported is
	// true: on Windows, when it could not be put in a Job Object.
	OnNoMemoryLimit func()
}

// Limits are the per-process resource limits the trampoline applies with
// setrlimit before exec (ADR-0002 §5). Zero means not limited.
type Limits struct {
	// AddressSpace is RLIMIT_AS, in bytes. On Windows it is the memory that
	// each process of the Job Object may commit. It is ignored where
	// MemoryLimitSupported is false.
	AddressSpace uint64
	// FileSize is RLIMIT_FSIZE, in bytes: the largest file the program (and
	// its children) may write. Going past it raises SIGXFSZ.
	FileSize uint64
}

// MemoryLimitSupported reports whether Limits.AddressSpace is applied on this
// platform. macOS refuses RLIMIT_AS with EINVAL (seen on 26 arm64 and 15 Intel), so
// programs run there without a memory limit; the other limits still apply
// (ADR-0002 §5).
func MemoryLimitSupported() bool {
	return runtime.GOOS == "windows" || TrampolineSupported() && runtime.GOOS != "darwin"
}

// EnvRunner is a CommandRunner that can also run a program with an explicit
// environment and, optionally, under the sandbox trampoline. It is separate
// from CommandRunner so that existing fakes keep compiling; code that must
// not inherit the parent environment (the TeX runner) requires it.
type EnvRunner interface {
	CommandRunner
	// RunWith is Run with the options in opts. The program never inherits
	// the parent environment.
	RunWith(ctx context.Context, opts RunOptions, name string, args ...string) (stdout, stderr []byte, err error)
}

var _ EnvRunner = ExecRunner{}

// Per-run directories of the TeX environment, relative to the directory a run
// uses as HOME (ADR-0002 §2).
const (
	TexVarDir    = ".texmf-var"
	TexConfigDir = ".texmf-config"
	TexTmpDir    = ".tmp"
)

// TexEnv builds the complete TeX engine environment of ADR-0002 §2, for
// RunOptions.Env. Nothing comes from the parent except SystemRoot and WINDIR
// on Windows, read through getenv. In particular TEXMFOUTPUT, every *INPUTS
// variable, TEXMFCNF, LUA_PATH, the user's PATH and the locale are never set
// (R-3). homeDir is the run's build directory: HOME, the per-run caches and
// the temp dir point into it. appCache, when not empty, is a read-only
// luaotfload cache layered behind the per-run cache in TEXMFCACHE (§6).
// TEXMFVAR is always the per-run cache. Both the TeX runner and the engine
// version probe use it, so the two can never drift apart.
func TexEnv(binary, homeDir, appCache, goos string, getenv func(string) string) []string {
	texVar := filepath.Join(homeDir, TexVarDir)
	texCache := texVar
	if appCache != "" {
		texCache += string(filepath.ListSeparator) + appCache
	}
	tmp := filepath.Join(homeDir, TexTmpDir)
	env := []string{
		"openout_any=p",
		"openin_any=p",
		"shell_escape=f",
		"shell_escape_commands=",
		"MKTEXTFM=0",
		"MKTEXPK=0",
		"MKTEXMF=0",
		"MKTEXTEX=0",
		"MKTEXFMT=0",
		"PATH=" + filepath.Dir(binary),
		"HOME=" + homeDir,
		"TEXMFVAR=" + texVar,
		"TEXMFCACHE=" + texCache,
		"TEXMFCONFIG=" + filepath.Join(homeDir, TexConfigDir),
	}
	if goos == "windows" {
		env = append(env, "USERPROFILE="+homeDir, "TMP="+tmp, "TEMP="+tmp)
		for _, k := range []string{"SystemRoot", "WINDIR"} {
			if v := getenv(k); v != "" {
				env = append(env, k+"="+v)
			}
		}
	} else {
		env = append(env, "TMPDIR="+tmp)
	}
	return env
}

// ErrFileSizeLimit is wrapped by RunWith's error when the program was
// killed by SIGXFSZ: it tried to write a file larger than Limits.FileSize.
var ErrFileSizeLimit = errors.New("engines: program exceeded the file size limit (SIGXFSZ)")

// ErrCrashed is wrapped by RunWith's error when the program died from a
// crash signal (SIGSEGV, SIGBUS, SIGABRT), or on Windows from an exception
// that it did not handle. Under a memory limit this usually means it ran out of memory.
var ErrCrashed = errors.New("engines: program crashed")

// StatusError is in RunWith's error when Windows ended the program with an
// error that is no crash (see classifyExit).
type StatusError struct {
	Code uint32 // the NTSTATUS
	// Reason completes "the program ...".
	Reason string
	// NotLoaded is set when the program never ran: its installation is broken.
	NotLoaded bool
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("engines: the program %s (0x%X)", e.Reason, e.Code)
}

// ErrTrampoline is wrapped by RunWith's error when the sandbox trampoline
// could not set up the run (a limit, no_new_privs, the sandbox hook or the
// exec itself failed). The program never started in that case.
var ErrTrampoline = errors.New("engines: sandbox trampoline failed")

// TrampolineArg is the hidden first argument that makes the Luz Writer
// executable act as the sandbox trampoline (see RunTrampolineIfRequested).
const TrampolineArg = "__luz-tex-exec"

// The sandbox levels a run can reach (ADR-0002 §7): Landlock on Linux
// (landlock-fs, or landlock-fs-net from Landlock ABI 4), none elsewhere.
const (
	SandboxLevelNone          = "none"
	SandboxLevelLandlockFS    = "landlock-fs"
	SandboxLevelLandlockFSNet = "landlock-fs-net"
)

// SandboxLevel reports the OS sandbox level RunWith with Limits reaches on
// this machine. On Linux it is probed once per process: the kernel's
// Landlock ABI, then a self-check that a restricted thread really cannot
// open an ungranted path. It is SandboxLevelNone when Landlock is missing,
// disabled or ineffective, and on every other platform. A run that cannot
// reach this level is refused, never run below it (ErrTrampoline), unless
// its caller accepted a lower one (RunOptions.SandboxLevel). SandboxLevelFor
// is the level of one given run.
func SandboxLevel() string { return sandboxLevel() }

// validAcceptedLevel reports whether level may be passed as
// RunOptions.SandboxLevel: empty or one of the SandboxLevel* names.
func validAcceptedLevel(level string) bool {
	switch level {
	case "", SandboxLevelNone, SandboxLevelLandlockFS, SandboxLevelLandlockFSNet:
		return true
	}
	return false
}

// DefaultMaxOutputBytes is how much stdout and how much stderr ExecRunner
// keeps when MaxOutputBytes is zero. Anything past it is discarded.
const DefaultMaxOutputBytes = 1 << 20 // 1 MiB

// ErrRelativePath is returned when a program would be resolved from, or run
// by, a relative path (a relative PATH entry or the current directory).
var ErrRelativePath = errors.New("relative program path refused")

// ExecRunner is the CommandRunner backed by os/exec. It never uses a shell:
// arguments go to the program as a slice. The zero value is ready to use.
type ExecRunner struct {
	// MaxOutputBytes bounds what is kept from stdout and, separately, from
	// stderr. Zero means DefaultMaxOutputBytes.
	MaxOutputBytes int
}

// LookPath resolves name on PATH. Unlike exec.LookPath it refuses any result
// that is not absolute, so a binary found through a relative PATH entry or
// the current directory is never returned.
func (ExecRunner) LookPath(name string) (string, error) {
	p, err := exec.LookPath(name)
	if err != nil {
		if errors.Is(err, exec.ErrDot) {
			return "", fmt.Errorf("engines: look up %q: %w", name, ErrRelativePath)
		}
		return "", err
	}
	if !filepath.IsAbs(p) {
		return "", fmt.Errorf("engines: look up %q: %w", name, ErrRelativePath)
	}
	return p, nil
}

// Run starts name directly (no shell) and waits for it. name must be an
// absolute path or a bare program name; a bare name is resolved with
// LookPath. Output beyond MaxOutputBytes is dropped. When ctx is done the
// process and all of its descendants are killed (see newProcessTree for how
// each platform does it).
//
// The program inherits the parent environment. Use RunWith to pass an
// explicit one.
func (r ExecRunner) Run(ctx context.Context, dir string, name string, args ...string) ([]byte, []byte, error) {
	return r.run(ctx, runSpec{dir: dir, inheritEnv: true}, name, args)
}

// RunWith is like Run, but the program gets exactly opts.Env (an empty,
// non-nil environment when opts.Env is empty) and, when opts.Limits is set
// and the platform supports it, starts through the sandbox trampoline
// (ADR-0002 R-2, R-4). Its error wraps ErrFileSizeLimit, ErrCrashed or
// ErrTrampoline when one of those applies.
func (r ExecRunner) RunWith(ctx context.Context, opts RunOptions, name string, args ...string) ([]byte, []byte, error) {
	env := make([]string, len(opts.Env))
	copy(env, opts.Env)
	if !validAcceptedLevel(opts.SandboxLevel) {
		return nil, nil, fmt.Errorf("%w: unknown accepted sandbox level %q", ErrTrampoline, opts.SandboxLevel)
	}
	return r.run(ctx, runSpec{dir: opts.Dir, env: env, limits: opts.Limits,
		accepted: opts.SandboxLevel, onLevel: opts.OnSandboxLevel, onNoMemoryLimit: opts.OnNoMemoryLimit}, name, args)
}

// runSpec is what run needs besides the program and its arguments.
type runSpec struct {
	dir        string
	env        []string // used when inheritEnv is false; never nil then
	inheritEnv bool
	limits     *Limits
	accepted   string             // RunOptions.SandboxLevel
	onLevel    func(level string) // RunOptions.OnSandboxLevel

	onNoMemoryLimit func() // RunOptions.OnNoMemoryLimit
}

func (r ExecRunner) run(ctx context.Context, spec runSpec, name string, args []string) ([]byte, []byte, error) {
	if !filepath.IsAbs(name) {
		if strings.ContainsRune(name, filepath.Separator) || strings.ContainsRune(name, '/') {
			return nil, nil, fmt.Errorf("engines: run %q: %w", name, ErrRelativePath)
		}
		p, err := r.LookPath(name)
		if err != nil {
			return nil, nil, err
		}
		name = p
	}
	limit := r.MaxOutputBytes
	if limit <= 0 {
		limit = DefaultMaxOutputBytes
	}
	stdout := &cappedBuffer{limit: limit}
	stderr := &cappedBuffer{limit: limit}

	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = spec.dir
	if !spec.inheritEnv {
		// Never nil: a nil Env would make os/exec inherit the parent's.
		cmd.Env = spec.env
		if cmd.Env == nil {
			cmd.Env = []string{}
		}
	}
	var tramp *trampolineRun
	if spec.limits != nil && TrampolineSupported() {
		var err error
		if tramp, err = newTrampolineRun(cmd, *spec.limits, spec.accepted); err != nil {
			return nil, nil, err
		}
		defer tramp.close()
	}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	// If the program leaves children holding the pipes open after it is
	// killed, stop waiting for them shortly after.
	cmd.WaitDelay = time.Second

	// The program and everything it spawns form one process tree. When ctx
	// is done the whole tree is killed, not only the direct child, and any
	// descendant still alive once the program has exited is killed too.
	var memory uint64
	if spec.limits != nil && MemoryLimitSupported() {
		memory = spec.limits.AddressSpace
	}
	tree := newProcessTree(cmd, memory)
	if err := tree.start(); err != nil {
		return stdout.Bytes(), stderr.Bytes(), err
	}
	if tramp != nil {
		tramp.started()
	}
	err := cmd.Wait()
	tree.release()
	if memory > 0 && !tree.limitsMemory() && spec.onNoMemoryLimit != nil {
		spec.onNoMemoryLimit()
	}
	if tramp != nil {
		if terr := tramp.wait(); terr != nil {
			if ctx.Err() != nil && err != nil {
				// Killed by the context before the trampoline reported a
				// level: the cancellation is the cause, not the trampoline.
				return stdout.Bytes(), stderr.Bytes(), errors.Join(err, terr)
			}
			return stdout.Bytes(), stderr.Bytes(), terr
		}
		if spec.onLevel != nil {
			spec.onLevel(tramp.reachedLevel())
		}
	}
	if err != nil && !spec.inheritEnv {
		err = classifyExit(err)
	}
	return stdout.Bytes(), stderr.Bytes(), err
}

// cappedBuffer keeps the first limit bytes written to it and silently drops
// the rest. It always reports a full write so the producer is not blocked.
type cappedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if room := b.limit - b.buf.Len(); room > 0 {
		if len(p) > room {
			b.buf.Write(p[:room])
		} else {
			b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *cappedBuffer) Bytes() []byte { return b.buf.Bytes() }
