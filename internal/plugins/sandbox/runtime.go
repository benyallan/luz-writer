package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/benyallan/luz-writer/internal/plugins"
)

// Errors of a Runtime. What the script throws is a *ScriptError instead.
var (
	// ErrTimeout: the script ran longer than Limits.CallTimeout.
	ErrTimeout = errors.New("sandbox: the plugin took too long")
	// ErrMemory: the script used more than Limits.MaxMemoryHint. Its process is ended, as it may keep
	// what it has.
	ErrMemory = errors.New("sandbox: the plugin used too much memory")
	// ErrStackDepth: the script called functions too deep, as in endless recursion.
	ErrStackDepth = errors.New("sandbox: the plugin called functions too deep")
	// ErrNoFunction: the script has no global function of the given name.
	ErrNoFunction = errors.New("sandbox: the plugin has no such function")
	// ErrPending: the function returned a promise that nothing can settle any more.
	ErrPending = errors.New("sandbox: the plugin returned a promise that never settles")
	// ErrCrashed: the process of the script ended during the call.
	ErrCrashed = errors.New("sandbox: the plugin crashed")
	// ErrClosed: the runtime was closed, or its process ended in an earlier call.
	ErrClosed = errors.New("sandbox: the plugin is not running")
)

const (
	defaultCallTimeout = 5 * time.Second
	defaultMaxMemory   = 256 << 20
	// baseMemory is what the process may use besides the heap of the script.
	baseMemory = 128 << 20
	// startWait is how long the process may take to start, before the script runs. An antivirus may
	// look at it first.
	startWait = 30 * time.Second
	// stopGrace is how long an interrupted script may take to stop. It is longer than regexpTimeout.
	stopGrace = 2 * time.Second
	// maxStderr is how much is kept of what the process writes when it crashes.
	maxStderr = 4096
)

// Method is a function of a Namespace. args are the arguments of the script; undefined is null, and an
// ArrayBuffer, Uint8Array or Uint8ClampedArray is what DecodeBytes reads. The
// result goes back through JSON. The script gets an error as an exception with its text, and when it
// does not catch it, errors.As finds the error in that of Runtime.Call.
//
// ctx ends with the call, also when a limit is reached. A Method that then does not return soon ends the
// script for good. The methods of one Runtime run one at a time, and must not call that Runtime.
type Method func(ctx context.Context, pluginID string, args []json.RawMessage) (any, error)

// Namespace is one member of the luz object, such as luz.metadata.
type Namespace struct {
	Name string
	// Permission is what the user must have approved for the namespace to exist.
	Permission plugins.PluginPermission
	Methods    map[string]Method
	// Events are functions that take a callback, such as onCompleted. Runtime.Emit calls what the script
	// gave them.
	Events []string
}

// DecodeBytes returns the bytes that the script gave as an argument. ok is false for any other value.
func DecodeBytes(arg json.RawMessage) (b []byte, ok bool) {
	var v map[string]*[]byte
	if json.Unmarshal(arg, &v) != nil || len(v) != 1 || v[bytesKey] == nil {
		return nil, false
	}
	return *v[bytesKey], true
}

// Limits bound a run of the script: its first run in NewRuntime, and every Call and Emit.
type Limits struct {
	// CallTimeout is 5 s when it is zero. The time in the queue does not count, that in a Method does.
	CallTimeout time.Duration
	// MaxMemoryHint is how many bytes the script may keep; 256 MiB when it is zero. Beyond it the call
	// gets ErrMemory. The process may use somewhat more than twice as much before it is ended.
	MaxMemoryHint int
}

// ScriptError is an exception that the script did not catch, or a syntax error in it.
type ScriptError struct {
	Message string
	Stack   string // one frame a line, or empty
	cause   error
}

func (e *ScriptError) Error() string { return "sandbox: the plugin failed: " + e.Message }

// Unwrap returns the error of the Method that the script did not catch, or nil.
func (e *ScriptError) Unwrap() error { return e.cause }

// Runtime is the running script of one plugin. Its methods may be called from any goroutine; the
// calls run one at a time. Close it when the plugin is disabled, updated or uninstalled.
type Runtime struct {
	pluginID string
	gate     *plugins.PermissionGate
	limits   Limits
	mounted  map[string]Namespace

	cmd    *exec.Cmd
	in     io.WriteCloser
	out    chan []byte // frames to the worker; not full as long as the two take turns
	frames chan frame  // from the worker
	stderr tail

	turn   chan struct{} // holds one value while a job runs
	lastID uint64        // of a job; this and the next are only for the one that has the turn
	errors int           // how many errors the methods returned; the script may throw one again later

	stopOnce sync.Once
	stopped  chan struct{} // closed by Close
	died     bool          // the process ended by itself; may be read once exited is closed
	exited   chan struct{} // closed once the process is gone; stderr is complete then
}

// NewRuntime starts a process and runs src in it, the backend script of the plugin. luz has those of ns
// whose permission gate has for the plugin.
func NewRuntime(pluginID string, src []byte, gate *plugins.PermissionGate, ns []Namespace, limits Limits) (*Runtime, error) {
	if gate == nil {
		return nil, errors.New("sandbox: NewRuntime: nil gate")
	}
	if limits.CallTimeout <= 0 {
		limits.CallTimeout = defaultCallTimeout
	}
	if limits.MaxMemoryHint <= 0 {
		limits.MaxMemoryHint = defaultMaxMemory
	}
	r := &Runtime{pluginID: pluginID, gate: gate, limits: limits, mounted: map[string]Namespace{},
		out: make(chan []byte, 8), frames: make(chan frame), turn: make(chan struct{}, 1), stopped: make(chan struct{}), exited: make(chan struct{})}
	start := &startFrame{Source: string(src), Namespaces: map[string][]string{}, Events: map[string][]string{}, MaxMemory: uint64(limits.MaxMemoryHint)}
	seen := map[string]bool{}
	for _, n := range ns {
		if n.Name == "" || seen[n.Name] || !n.Permission.IsKnown() {
			return nil, fmt.Errorf("sandbox: invalid or repeated namespace %q", n.Name)
		}
		seen[n.Name] = true
		if gate.Has(pluginID, n.Permission) {
			r.mounted[n.Name] = n
			start.Namespaces[n.Name] = slices.Collect(maps.Keys(n.Methods))
			start.Events[n.Name] = n.Events
		}
	}
	if err := r.startProcess(); err != nil {
		return nil, err
	}
	if _, err := r.do(context.Background(), frame{Kind: kindStart, Start: start}); err != nil {
		r.Close()
		return nil, err
	}
	return r, nil
}

func (r *Runtime) startProcess() error {
	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("sandbox: locate own executable: %w", err)
	}
	r.cmd = exec.Command(self, WorkerArg)
	r.cmd.Dir = os.TempDir()
	r.cmd.Env = []string{}
	for _, k := range []string{"SystemRoot", "WINDIR"} { // Windows needs them
		if v := os.Getenv(k); v != "" {
			r.cmd.Env = append(r.cmd.Env, k+"="+v)
		}
	}
	r.cmd.Stderr = &r.stderr
	if r.in, err = r.cmd.StdinPipe(); err != nil {
		return fmt.Errorf("sandbox: start: %w", err)
	}
	out, err := r.cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("sandbox: start: %w", err)
	}
	if err := r.cmd.Start(); err != nil {
		return fmt.Errorf("sandbox: start: %w", err)
	}
	go func() {
		for {
			select {
			case b := <-r.out:
				if _, err := r.in.Write(b); err != nil { // the process is gone: read ends too
					return
				}
			case <-r.stopped:
				return
			}
		}
	}()
	go func() {
		r.read(out)
		select {
		case <-r.stopped:
		default:
			r.died = true
		}
		r.Close() // also when it sent something else than frames
		_ = r.cmd.Wait()
		close(r.exited)
	}()
	select {
	case f := <-r.frames:
		if f.Kind == kindReady {
			return nil
		}
	case <-r.stopped:
	case <-time.After(startWait):
	}
	r.Close()
	<-r.exited
	return fmt.Errorf("sandbox: the process of the plugin did not start: %s", r.stderr.text())
}

func (r *Runtime) read(out io.Reader) {
	for {
		f, err := readFrame(out)
		if err != nil {
			return
		}
		select {
		case r.frames <- f:
		case <-r.stopped:
			return
		}
	}
}

// send gives f to the process. It does not wait for it, so the limits hold while it is written. A
// process that does not read is ended.
func (r *Runtime) send(f frame) error {
	b, err := encodeFrame(f)
	if err != nil {
		return err
	}
	select {
	case r.out <- b:
	default:
		r.Close()
	}
	return nil
}

// Call runs the global function fn of the script. args and the result pass through JSON; undefined is
// nil. A result has at most maxValues values. A promise is waited for, which takes no time: without timers it settles at once or never.
//
// The error is that of ctx when ctx ends first. After an error the script goes on with the state that
// it has, except when its process ended (ErrMemory, ErrCrashed, or a limit that it did not stop at): then every
// later call is ErrClosed, and only a new Runtime helps. A call is refused with
// plugins.ErrPermissionDenied once the user withdraws a permission that the script started with.
func (r *Runtime) Call(ctx context.Context, fn string, args ...any) (any, error) {
	in, err := marshalArgs(fn, args)
	if err != nil {
		return nil, err
	}
	value, err := r.do(ctx, frame{Kind: kindCall, Name: fn, Args: in})
	if err != nil || value == nil {
		return nil, err
	}
	if tooManyValues(value) {
		return nil, errTooMany
	}
	var out any
	if err := json.Unmarshal(value, &out); err != nil {
		return nil, fmt.Errorf("sandbox: result of %s: %w", fn, err)
	}
	return out, nil
}

// Emit calls every callback that the script gave to the event luz.<namespace>.<event>, in their order,
// each with its own copy of args. It does nothing when the script does not have the namespace.
//
// All of them run within one Limits.CallTimeout. One that throws does not stop the others; the error is the
// first. Otherwise errors are as in Call.
func (r *Runtime) Emit(ctx context.Context, namespace, event string, args ...any) error {
	if _, ok := r.mounted[namespace]; !ok {
		return nil
	}
	in, err := marshalArgs(namespace+"."+event, args)
	if err != nil {
		return err
	}
	_, err = r.do(ctx, frame{Kind: kindEmit, Name: namespace, Method: event, Args: in})
	return err
}

func marshalArgs(of string, args []any) ([]json.RawMessage, error) {
	out := make([]json.RawMessage, len(args))
	for i, a := range args {
		b, err := marshal(a)
		if err != nil {
			return nil, fmt.Errorf("sandbox: argument %d of %s: %w", i+1, of, err)
		}
		out[i] = b
	}
	return out, nil
}

// Close ends the process. A running call and the waiting ones get ErrClosed. It does not wait for them,
// so a Method may still be running when it returns.
func (r *Runtime) Close() {
	r.stopOnce.Do(func() {
		close(r.stopped)
		_ = r.cmd.Process.Kill()
	})
}

// reply is what a Method returned.
type reply struct {
	value any
	err   error
}

// do runs the job f and returns its value.
func (r *Runtime) do(ctx context.Context, f frame) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case r.turn <- struct{}{}:
		defer func() { <-r.turn }()
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-r.stopped:
		return nil, ErrClosed
	}
	select {
	case <-r.stopped:
		return nil, ErrClosed
	default:
	}
	for _, n := range r.mounted {
		if err := r.gate.Require(r.pluginID, n.Permission); err != nil {
			return nil, err
		}
	}
	r.lastID++
	f.ID = r.lastID
	if err := r.send(f); err != nil {
		return nil, err
	}

	hostCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	timeout := time.NewTimer(r.limits.CallTimeout)
	defer timeout.Stop()
	var (
		replies  = make(chan reply, 1)
		asking   bool              // a method runs
		errs     = map[int]error{} // of the methods, by number
		cause    error             // why the job was cancelled
		giveUp   <-chan time.Time
		ctxEnded = ctx.Done()
	)
	stop := func(err error) {
		if cause == nil {
			cause, giveUp, ctxEnded = err, time.After(stopGrace), nil
			cancel()
			_ = r.send(frame{Kind: kindCancel, ID: f.ID})
		}
	}
	for {
		select {
		case m := <-r.frames:
			switch m.Kind {
			case kindHost:
				if asking { // the script waits for the reply, so this is not our worker any more
					r.Close()
					continue
				}
				asking = true
				go func() { replies <- r.runMethod(hostCtx, m) }()
			case kindDone:
				if m.Error != nil && codes[m.Error.Code] == ErrMemory {
					r.Close()
				}
				return m.Value, r.jobError(m.Error, cause, errs)
			}
		case v := <-replies:
			asking = false
			out := frame{Kind: kindReply}
			err := v.err
			if err == nil && v.value != nil {
				out.Value, err = marshal(v.value)
			}
			if err == nil && len(out.Value) > maxFrameBytes/2 {
				err = errFrameTooLarge
			}
			if err != nil {
				r.errors++
				errs[r.errors] = err
				out.Value, out.Error = nil, &errorFrame{Message: cut(err.Error()), Host: r.errors}
			}
			if err := r.send(out); err != nil { // the value is nested too deep
				r.errors++
				errs[r.errors] = err
				_ = r.send(frame{Kind: kindReply, Error: &errorFrame{Message: err.Error(), Host: r.errors}})
			}
		case <-timeout.C:
			stop(ErrTimeout)
		case <-ctxEnded:
			stop(ctx.Err())
		case <-giveUp:
			r.Close()
			return nil, cause
		case <-r.stopped:
			if cause != nil {
				return nil, cause
			}
			return nil, r.crashed()
		}
	}
}

// runMethod answers a host frame. The worker is not trusted to ask only for what it was given.
func (r *Runtime) runMethod(ctx context.Context, f frame) (out reply) {
	defer func() {
		if x := recover(); x != nil {
			slog.Error("sandbox: a method failed", "plugin", r.pluginID, "method", f.Name+"."+f.Method, "panic", x)
			out = reply{err: errors.New("internal error")}
		}
	}()
	n := r.mounted[f.Name]
	m := n.Methods[f.Method]
	if m == nil {
		return reply{err: fmt.Errorf("luz.%s.%s does not exist", f.Name, f.Method)}
	}
	if err := r.gate.Require(r.pluginID, n.Permission); err != nil {
		return reply{err: err}
	}
	v, err := m(ctx, r.pluginID, f.Args)
	return reply{value: v, err: err}
}

// jobError is the error of a job that ended with e, after it was cancelled for cause, if that is set.
func (r *Runtime) jobError(e *errorFrame, cause error, errs map[int]error) error {
	if e == nil {
		return nil
	}
	if err := codes[e.Code]; err == errCancelled && cause != nil {
		return cause
	} else if err != nil {
		return err
	}
	return &ScriptError{Message: e.Message, Stack: e.Stack, cause: errs[e.Host]}
}

// crashed is the error of the job during which the process ended or the runtime was closed.
func (r *Runtime) crashed() error {
	<-r.exited // soon: Close has killed it
	if !r.died {
		return ErrClosed
	}
	text := r.stderr.text()
	slog.Warn("sandbox: the process of a plugin crashed", "plugin", r.pluginID, "stderr", text)
	if strings.Contains(text, "out of memory") || strings.Contains(text, "cannot allocate memory") {
		return ErrMemory
	}
	return ErrCrashed
}

// tail keeps the first maxStderr bytes: a crash of Go says why first.
type tail struct {
	mu  sync.Mutex
	buf []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p[:min(len(p), maxStderr-len(t.buf))]...)
	return len(p), nil
}

func (t *tail) text() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}
