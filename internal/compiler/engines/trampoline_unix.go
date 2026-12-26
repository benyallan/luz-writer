//go:build unix

package engines

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"runtime"
	"syscall"
)

// The sandbox trampoline (ADR-0002 §5, R-4).
//
// RunWith with Limits does not start the program itself. It starts this
// executable again (os.Executable) with the single argument TrampolineArg
// and two inherited pipes:
//
//   - fd 3, the spec pipe: the parent writes the marker, the limits, the
//     program path, its argv, its environment and the sandbox plan, then
//     closes it;
//   - fd 4, the status pipe: once the sandbox is applied the trampoline
//     writes the level line ("level=<level> abi=<n>"), and when it fails
//     before exec it writes a message. It is close-on-exec, so a successful
//     exec closes it after the level line.
//
// main() calls RunTrampolineIfRequested before anything else (before
// wails.Run). In the trampoline, on one locked OS thread and in this order,
// it applies RLIMIT_AS (not on macOS, see MemoryLimitSupported) and
// RLIMIT_FSIZE, sets no_new_privs, applies the
// sandbox (Landlock on Linux, LW-161), reports the level it reached and
// calls syscall.Exec. It refuses to exec when the level is below the one
// the parent's trust gate assumed. Without a
// valid marker on fd 3 it refuses to run, so starting the app with the
// argument by accident does nothing.

const (
	// specFD and statusFD are the trampoline's inherited pipes
	// (exec.Cmd.ExtraFiles start at fd 3).
	specFD   = 3
	statusFD = 4
	// maxSpecBytes bounds what the trampoline reads from the spec pipe.
	maxSpecBytes = 1 << 20
	// maxStatusBytes bounds the failure message read from the status pipe.
	maxStatusBytes = 4 << 10
	// trampolineRefused is the trampoline's exit code when it was started
	// without a valid spec (accidental invocation).
	trampolineRefused = 2
	// trampolineSetupFailed is its exit code when a setup step failed.
	trampolineSetupFailed = 126
	// trampolineExecFailed is its exit code when the exec itself failed.
	trampolineExecFailed = 127
	// statusLevelPrefix starts the level line on the status pipe.
	statusLevelPrefix = "level="
)

// specMagic starts every spec; it is the marker that tells the trampoline it
// was started by RunWith.
var specMagic = [8]byte{'L', 'U', 'Z', 'T', 'E', 'X', '1', 0}

// TrampolineSupported reports whether RunWith can apply Limits on this
// platform. It is true on Unix.
func TrampolineSupported() bool { return true }

// RunTrampolineIfRequested runs the sandbox trampoline and never returns when
// the process was started as one (os.Args[1] == TrampolineArg). Otherwise it
// returns at once. Call it first thing in main, and from TestMain in tests
// that use RunWith with Limits.
func RunTrampolineIfRequested() {
	if len(os.Args) < 2 || os.Args[1] != TrampolineArg {
		return
	}
	// no_new_privs and the Landlock restriction apply to the calling thread
	// only, so everything up to and including exec happens on this one.
	// Never unlocked: the process image is replaced or the process exits.
	runtime.LockOSThread()
	os.Exit(trampolineMain(os.Stderr))
}

// trampolineSpec is what the parent sends over the spec pipe.
type trampolineSpec struct {
	limits Limits
	path   string
	argv   []string
	env    []string
	// sandbox is the OS sandbox to apply (landlock_*.go).
	sandbox sandboxPlan
}

// trampolineMain is the trampoline body. It returns an exit code only when
// it did not exec.
func trampolineMain(stderr io.Writer) int {
	specFile, ok := inheritedPipe(specFD, "luz-tex-spec")
	if !ok {
		return refuse(stderr)
	}
	statusFile, ok := inheritedPipe(statusFD, "luz-tex-status")
	if !ok {
		return refuse(stderr)
	}
	// Neither pipe may reach the engine.
	syscall.CloseOnExec(specFD)
	syscall.CloseOnExec(statusFD)

	raw, err := io.ReadAll(io.LimitReader(specFile, maxSpecBytes+1))
	_ = specFile.Close()
	if err != nil || len(raw) > maxSpecBytes {
		return refuse(stderr)
	}
	spec, err := decodeSpec(raw)
	if err != nil {
		return refuse(stderr)
	}

	fail := func(code int, stage string, err error) int {
		_, _ = fmt.Fprintf(statusFile, "%s: %v", stage, err)
		return code
	}
	if MemoryLimitSupported() {
		if err := applyLimit(syscall.RLIMIT_AS, spec.limits.AddressSpace); err != nil {
			return fail(trampolineSetupFailed, "set RLIMIT_AS", err)
		}
	}
	if err := applyLimit(syscall.RLIMIT_FSIZE, spec.limits.FileSize); err != nil {
		return fail(trampolineSetupFailed, "set RLIMIT_FSIZE", err)
	}
	if err := setNoNewPrivs(); err != nil {
		return fail(trampolineSetupFailed, "set no_new_privs", err)
	}
	level, abi, err := applySandbox(spec.sandbox)
	if err != nil {
		return fail(trampolineSetupFailed, "sandbox", err)
	}
	if req := spec.sandbox.required; req != "" && sandboxRank(level) < sandboxRank(req) {
		// The parent's trust gate assumed req; running below it would run
		// custom TeX unconfined without the user's confirmation.
		return fail(trampolineSetupFailed, "sandbox",
			fmt.Errorf("reached level %s (landlock ABI %d), below the required %s", level, abi, req))
	}
	_, _ = fmt.Fprintf(statusFile, "%s%s abi=%d\n", statusLevelPrefix, level, abi)
	err = syscall.Exec(spec.path, spec.argv, spec.env)
	return fail(trampolineExecFailed, "exec "+spec.path, err)
}

// sandboxRank orders the sandbox levels; an unknown level ranks lowest.
func sandboxRank(level string) int {
	switch level {
	case SandboxLevelNone:
		return 0
	case SandboxLevelLandlockFS:
		return 1
	case SandboxLevelLandlockFSNet:
		return 2
	}
	return -1
}

// refuse reports an accidental invocation and returns its exit code.
func refuse(stderr io.Writer) int {
	_, _ = fmt.Fprintf(stderr, "%s is internal to Luz Writer and cannot be run directly\n", TrampolineArg)
	return trampolineRefused
}

// inheritedPipe returns fd as a file when it is an open pipe.
func inheritedPipe(fd uintptr, name string) (*os.File, bool) {
	var st syscall.Stat_t
	if err := syscall.Fstat(int(fd), &st); err != nil {
		return nil, false
	}
	if st.Mode&syscall.S_IFMT != syscall.S_IFIFO {
		return nil, false
	}
	return os.NewFile(fd, name), true
}

// applyLimit sets both the soft and the hard value of resource to v, so the
// engine cannot raise it again. Zero leaves the resource alone. A hard limit
// that is already lower is kept.
func applyLimit(resource int, v uint64) error {
	if v == 0 {
		return nil
	}
	var cur syscall.Rlimit
	if err := syscall.Getrlimit(resource, &cur); err != nil {
		return err
	}
	if cur.Max < v {
		v = cur.Max
	}
	return syscall.Setrlimit(resource, &syscall.Rlimit{Cur: v, Max: v})
}

// encodeSpec serialises a spec: specMagic, the two limits as uint64, then
// the path, argv, env, the required sandbox level and the sandbox grants as
// length-prefixed strings (big endian).
func encodeSpec(s trampolineSpec) []byte {
	var b bytes.Buffer
	b.Write(specMagic[:])
	_ = binary.Write(&b, binary.BigEndian, s.limits.AddressSpace)
	_ = binary.Write(&b, binary.BigEndian, s.limits.FileSize)
	writeStr := func(v string) {
		_ = binary.Write(&b, binary.BigEndian, uint32(len(v)))
		b.WriteString(v)
	}
	writeList := func(l []string) {
		_ = binary.Write(&b, binary.BigEndian, uint32(len(l)))
		for _, v := range l {
			writeStr(v)
		}
	}
	writeStr(s.path)
	writeList(s.argv)
	writeList(s.env)
	writeStr(s.sandbox.required)
	writeList(s.sandbox.grants)
	return b.Bytes()
}

var errBadSpec = errors.New("engines: malformed trampoline spec")

// decodeSpec parses what encodeSpec wrote. Any trailing byte, short read or
// missing marker is an error.
func decodeSpec(raw []byte) (trampolineSpec, error) {
	var s trampolineSpec
	r := bytes.NewReader(raw)
	var magic [8]byte
	if _, err := io.ReadFull(r, magic[:]); err != nil || magic != specMagic {
		return s, errBadSpec
	}
	if binary.Read(r, binary.BigEndian, &s.limits.AddressSpace) != nil ||
		binary.Read(r, binary.BigEndian, &s.limits.FileSize) != nil {
		return s, errBadSpec
	}
	readStr := func() (string, error) {
		var n uint32
		if err := binary.Read(r, binary.BigEndian, &n); err != nil || int64(n) > int64(r.Len()) {
			return "", errBadSpec
		}
		buf := make([]byte, n)
		if _, err := io.ReadFull(r, buf); err != nil {
			return "", errBadSpec
		}
		return string(buf), nil
	}
	readList := func() ([]string, error) {
		var n uint32
		if err := binary.Read(r, binary.BigEndian, &n); err != nil || int64(n)*4 > int64(r.Len()) {
			return nil, errBadSpec
		}
		l := make([]string, 0, n)
		for range n {
			v, err := readStr()
			if err != nil {
				return nil, err
			}
			l = append(l, v)
		}
		return l, nil
	}
	var err error
	if s.path, err = readStr(); err != nil {
		return s, err
	}
	if s.argv, err = readList(); err != nil {
		return s, err
	}
	if s.env, err = readList(); err != nil {
		return s, err
	}
	if s.sandbox.required, err = readStr(); err != nil {
		return s, err
	}
	if s.sandbox.grants, err = readList(); err != nil {
		return s, err
	}
	if r.Len() != 0 || s.path == "" || len(s.argv) == 0 {
		return s, errBadSpec
	}
	if s.env == nil {
		s.env = []string{}
	}
	return s, nil
}

// trampolineRun is the parent side of one trampoline start.
type trampolineRun struct {
	payload []byte
	specR   *os.File // child's end of the spec pipe
	specW   *os.File
	statusR *os.File
	statusW *os.File // child's end of the status pipe
	status  chan []byte
	// required is the sandbox level the run must reach ("" for none).
	required string
	// level is the level the trampoline reported, once wait returned.
	level string
}

// newTrampolineRun rewrites cmd, already built for the program with its
// final environment, to start the trampoline instead, and prepares the
// pipes. cmd.Env must be non-nil; the trampoline runs with the same
// environment it hands to the program. accepted is RunOptions.SandboxLevel:
// the lowest level the caller's trust gate accepted, empty for the machine
// level.
func newTrampolineRun(cmd *exec.Cmd, limits Limits, accepted string) (*trampolineRun, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("%w: locate own executable: %v", ErrTrampoline, err)
	}
	plan, err := admitSandbox(cmd, accepted)
	if err != nil {
		return nil, err
	}
	t := &trampolineRun{
		payload: encodeSpec(trampolineSpec{limits: limits, path: cmd.Path, argv: cmd.Args, env: cmd.Env,
			sandbox: plan}),
		status:   make(chan []byte, 1),
		required: plan.required,
	}
	if len(t.payload) > maxSpecBytes {
		return nil, fmt.Errorf("%w: arguments and environment too large", ErrTrampoline)
	}
	if t.specR, t.specW, err = os.Pipe(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrTrampoline, err)
	}
	if t.statusR, t.statusW, err = os.Pipe(); err != nil {
		t.close()
		return nil, fmt.Errorf("%w: %v", ErrTrampoline, err)
	}
	cmd.Path = self
	cmd.Args = []string{self, TrampolineArg}
	cmd.ExtraFiles = []*os.File{t.specR, t.statusW}
	return t, nil
}

// admitSandbox derives the sandbox plan of cmd and checks it against the
// level the caller accepted (ruling 1, LW-175). A derivation failure means
// the run would reach level none: it goes on with no ruleset at all (never
// an empty or a broad grant set) only when the caller explicitly accepted
// SandboxLevelNone, and is refused otherwise. When the plan is derived it is
// always used, whatever was accepted: the accepted level is a floor.
func admitSandbox(cmd *exec.Cmd, accepted string) (sandboxPlan, error) {
	if !validAcceptedLevel(accepted) {
		return sandboxPlan{}, fmt.Errorf("%w: unknown accepted sandbox level %q", ErrTrampoline, accepted)
	}
	floor := accepted
	if floor == "" {
		floor = SandboxLevel()
	}
	plan, err := planSandbox(cmd)
	if err != nil {
		if floor != SandboxLevelNone {
			// Fail closed: the gate assumed floor, and this run cannot
			// reach it.
			return sandboxPlan{}, fmt.Errorf("%w: sandbox level %s (the grants cannot be derived), "+
				"below the accepted %s: %v", ErrTrampoline, SandboxLevelNone, floor, err)
		}
		slog.Warn("tex sandbox: grants cannot be derived; running at level none as accepted", "error", err)
		return sandboxPlan{}, nil
	}
	if planned := plannedLevel(plan); sandboxRank(planned) < sandboxRank(floor) {
		return sandboxPlan{}, fmt.Errorf("%w: sandbox level %s, below the accepted %s", ErrTrampoline, planned, floor)
	}
	return plan, nil
}

// plannedLevel is the level plan asks the trampoline to reach.
func plannedLevel(plan sandboxPlan) string {
	if plan.required == "" {
		return SandboxLevelNone
	}
	return plan.required
}

// started is called once the trampoline process exists: it drops the
// child's pipe ends, sends the spec and collects the status.
func (t *trampolineRun) started() {
	_ = t.specR.Close()
	_ = t.statusW.Close()
	t.specR, t.statusW = nil, nil
	specW := t.specW
	t.specW = nil
	go func() {
		// A trampoline that died early makes this fail with EPIPE; the
		// status or exit code reports why.
		_, _ = specW.Write(t.payload)
		_ = specW.Close()
	}()
	statusR := t.statusR
	go func() {
		msg, _ := io.ReadAll(io.LimitReader(statusR, maxStatusBytes))
		t.status <- msg
	}()
}

// wait records the level the trampoline reported and returns its failure,
// if it reported one. It is called after the process was waited for, so the
// status pipe is at EOF. A run is trusted only when the status starts with a
// well-formed level line naming a known level no lower than the required
// one, and nothing follows it: a missing level line is an error, never an
// assumed level.
func (t *trampolineRun) wait() error {
	msg := <-t.status
	rest, ok := bytes.CutPrefix(msg, []byte(statusLevelPrefix))
	if !ok {
		if len(msg) == 0 {
			return fmt.Errorf("%w: the trampoline reported no sandbox level", ErrTrampoline)
		}
		return fmt.Errorf("%w: %s", ErrTrampoline, msg)
	}
	line, after, complete := bytes.Cut(rest, []byte("\n"))
	level, _, _ := bytes.Cut(line, []byte(" "))
	if !complete || sandboxRank(string(level)) < 0 {
		return fmt.Errorf("%w: malformed sandbox level line %q", ErrTrampoline, msg)
	}
	if len(after) != 0 {
		return fmt.Errorf("%w: %s", ErrTrampoline, after)
	}
	if t.required != "" && sandboxRank(string(level)) < sandboxRank(t.required) {
		return fmt.Errorf("%w: sandbox reached level %s, below the required %s", ErrTrampoline, level, t.required)
	}
	t.level = string(level)
	return nil
}

// reachedLevel is the level the trampoline reported; empty until wait
// returned nil.
func (t *trampolineRun) reachedLevel() string { return t.level }

// close releases whatever pipe ends are still open.
func (t *trampolineRun) close() {
	for _, f := range []*os.File{t.specR, t.specW, t.statusR, t.statusW} {
		if f != nil {
			_ = f.Close()
		}
	}
}
