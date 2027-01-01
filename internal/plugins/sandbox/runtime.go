package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"runtime/metrics"
	"strings"
	"sync"
	"time"

	"github.com/dlclark/regexp2/v2"
	"github.com/dop251/goja"
	"github.com/dop251/goja/parser"

	"github.com/benyallan/luz-writer/internal/plugins"
)

// Errors of a Runtime. What the script throws is a *ScriptError instead.
var (
	// ErrTimeout: the script ran longer than Limits.CallTimeout.
	ErrTimeout = errors.New("sandbox: the plugin took too long")
	// ErrMemory: the heap grew by more than Limits.MaxMemoryHint.
	ErrMemory = errors.New("sandbox: the plugin used too much memory")
	// ErrStackDepth: the script called functions too deep, as in endless recursion.
	ErrStackDepth = errors.New("sandbox: the plugin called functions too deep")
	// ErrNoFunction: the script has no global function of the given name.
	ErrNoFunction = errors.New("sandbox: the plugin has no such function")
	// ErrPending: the function returned a promise that nothing can settle any more.
	ErrPending = errors.New("sandbox: the plugin returned a promise that never settles")
	// ErrClosed: the runtime was closed, or stopped for good after an error.
	ErrClosed = errors.New("sandbox: the plugin is not running")
)

const (
	defaultCallTimeout = 5 * time.Second
	defaultMaxMemory   = 256 << 20
	// maxCallDepth keeps the stack of Go far from its limit, which would end the app.
	maxCallDepth = 1024
	// regexpTimeout bounds one search of a regular expression, which an interrupt does not stop. The
	// script gets a RangeError.
	regexpTimeout = time.Second
	// stopGrace is how long an interrupted script may take to stop. It is longer than regexpTimeout.
	stopGrace = 3 * time.Second
	// memoryPoll is how often the heap is measured while a script runs.
	memoryPoll = 10 * time.Millisecond
	// maxErrorText bounds the message and the stack of a ScriptError, in bytes.
	maxErrorText = 4096

	scriptName = "backend.js"
)

func init() {
	// goja has no option for it, and nothing else in the app uses regexp2.
	regexp2.DefaultMatchTimeout = regexpTimeout
}

// Limits bound a run of the script: its first run in NewRuntime, and every Call.
type Limits struct {
	// CallTimeout is 5 s when it is zero. The time in the queue does not count.
	CallTimeout time.Duration
	// MaxMemoryHint is by how many bytes the heap of the app may grow during a run; 256 MiB when it is
	// zero. It is a hint: the growth is measured every few milliseconds, and includes what the rest of
	// the app keeps meanwhile.
	MaxMemoryHint int
}

// ScriptError is an exception that the script did not catch, or a syntax error in it.
type ScriptError struct {
	Message string
	Stack   string // one frame a line, or empty
	cause   error
}

func (e *ScriptError) Error() string { return "sandbox: the plugin failed: " + e.Message }

// Unwrap returns the Go error when a function of a Namespace returned it.
func (e *ScriptError) Unwrap() error { return e.cause }

// Runtime is the running script of one plugin. Its methods may be called from any goroutine; the
// calls run one at a time. Close it when the plugin is disabled, updated or uninstalled.
type Runtime struct {
	pluginID string
	gate     *plugins.PermissionGate
	limits   Limits
	jobs     chan *job

	stopOnce sync.Once
	stopped  chan struct{} // closed by stop
	stopErr  error         // may be read once stopped is closed

	// Only for the goroutine of the runtime.
	vm        *goja.Runtime
	mounted   []plugins.PluginPermission
	parse     goja.Callable // JSON.parse and the others, as they were before the script ran
	stringify goja.Callable
	toString  goja.Callable
	global    goja.Callable // the global of a name; reading one may run code of the script
}

type job struct {
	ctx  context.Context
	run  func() (any, error)
	done chan struct{}
	// May be read once done is closed.
	result any
	err    error
}

// NewRuntime starts a VM and runs src in it, the backend script of the plugin. luz has those of ns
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
	r := &Runtime{pluginID: pluginID, gate: gate, limits: limits, jobs: make(chan *job), stopped: make(chan struct{})}
	r.vm = goja.New()
	r.vm.SetMaxCallStackSize(maxCallDepth)
	// Otherwise the parser opens the file that a sourceMappingURL comment names.
	r.vm.SetParserOptions(parser.WithDisableSourceMaps)
	r.vm.SetFieldNameMapper(jsonNames{})
	go r.loop()

	_, err := r.do(context.Background(), func() (any, error) { return nil, r.start(string(src), ns) })
	if err != nil {
		r.stop(ErrClosed)
		return nil, err
	}
	return r, nil
}

func (r *Runtime) start(src string, ns []Namespace) error {
	for expr, f := range map[string]*goja.Callable{
		"JSON.parse": &r.parse, "JSON.stringify": &r.stringify, "String": &r.toString, "(g => n => g[n])(globalThis)": &r.global,
	} {
		v, err := r.vm.RunString(expr)
		if err != nil {
			return err
		}
		*f, _ = goja.AssertFunction(v)
	}
	var err error
	if r.mounted, err = mountLuz(r.vm, r.pluginID, r.gate, ns); err != nil {
		return err
	}
	_, err = r.vm.RunScript(scriptName, src)
	return r.explain(err)
}

// Call runs the global function fn of the script. args and the result pass through JSON, so the script
// never shares memory with the app; undefined is nil. A promise is waited for, which takes no time:
// without timers it settles at once or never.
//
// The error is that of ctx when ctx ends first. After an error the script goes on with the state that
// it has, except when it could not be stopped: then every later call is ErrClosed. A call is refused
// with plugins.ErrPermissionDenied once the user withdraws a permission that the script started with.
func (r *Runtime) Call(ctx context.Context, fn string, args ...any) (any, error) {
	texts := make([]string, len(args))
	for i, a := range args {
		b, err := json.Marshal(a)
		if err != nil {
			return nil, fmt.Errorf("sandbox: argument %d of %s: %w", i+1, fn, err)
		}
		texts[i] = string(b)
	}
	return r.do(ctx, func() (any, error) { return r.call(fn, texts) })
}

func (r *Runtime) call(fn string, args []string) (any, error) {
	for _, p := range r.mounted {
		if err := r.gate.Require(r.pluginID, p); err != nil {
			return nil, err
		}
	}
	member, err := r.global(goja.Undefined(), r.vm.ToValue(fn))
	if err != nil {
		return nil, r.explain(err)
	}
	f, ok := goja.AssertFunction(member)
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrNoFunction, fn)
	}
	values := make([]goja.Value, len(args))
	for i, a := range args {
		v, err := r.parse(goja.Undefined(), r.vm.ToValue(a))
		if err != nil {
			return nil, r.explain(err)
		}
		values[i] = v
	}
	v, err := f(goja.Undefined(), values...)
	if err != nil {
		return nil, r.explain(err)
	}
	// Export is only for a promise: it runs the getters of other objects.
	if o, ok := v.(*goja.Object); ok && o.ExportType() == reflect.TypeFor[*goja.Promise]() {
		p := o.Export().(*goja.Promise)
		switch v = p.Result(); p.State() {
		case goja.PromiseStatePending:
			return nil, ErrPending
		case goja.PromiseStateRejected:
			return nil, r.scriptError(v, "", nil)
		}
	}
	text, err := r.stringify(goja.Undefined(), v)
	if err != nil {
		return nil, r.explain(err)
	}
	if goja.IsUndefined(text) {
		return nil, nil
	}
	var out any
	if err := json.Unmarshal([]byte(text.String()), &out); err != nil {
		return nil, fmt.Errorf("sandbox: result of %s: %w", fn, err)
	}
	return out, nil
}

// Close stops the script: a running call is interrupted, and it and the waiting ones get ErrClosed. It
// does not wait for them, so a function of a Namespace may still be running when it returns.
func (r *Runtime) Close() { r.stop(ErrClosed) }

func (r *Runtime) stop(err error) {
	r.stopOnce.Do(func() {
		r.stopErr = err
		close(r.stopped)
	})
}

// do runs f on the goroutine of the runtime.
func (r *Runtime) do(ctx context.Context, f func() (any, error)) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select { // or a closed runtime might still take the job
	case <-r.stopped:
		return nil, ErrClosed
	default:
	}
	j := &job{ctx: ctx, run: f, done: make(chan struct{})}
	select {
	case r.jobs <- j:
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-r.stopped:
		return nil, ErrClosed
	}
	select {
	case <-j.done:
		return j.result, j.err
	case <-r.stopped:
		return nil, r.stopErr
	}
}

func (r *Runtime) loop() {
	for {
		select {
		case <-r.stopped:
			return
		case j := <-r.jobs:
			j.result, j.err = r.guard(j)
			close(j.done)
		}
	}
}

// guard runs j within the limits.
func (r *Runtime) guard(j *job) (result any, err error) {
	end, watched := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(watched)
		r.watch(j.ctx, end)
	}()
	defer func() {
		if x := recover(); x != nil { // a bug in goja or in a Namespace; the VM may be broken
			result, err = nil, fmt.Errorf("sandbox: the plugin runtime failed: %v", x)
			r.stop(err)
		}
		close(end)
		<-watched // no interrupt comes after this, so the next job does not get one
		r.vm.ClearInterrupt()
	}()
	return j.run()
}

// watch interrupts the script when a limit is reached, ctx ends or the runtime stops, and returns once
// end is closed. A script that does not stop in time is given up: its goroutine is left alone.
func (r *Runtime) watch(ctx context.Context, end <-chan struct{}) {
	timeout := time.NewTimer(r.limits.CallTimeout)
	defer timeout.Stop()
	poll := time.NewTicker(memoryPoll)
	defer poll.Stop()
	start := liveHeap()

	var cause error
	for cause == nil {
		select {
		case <-end:
			return
		case <-timeout.C:
			cause = ErrTimeout
		case <-ctx.Done():
			cause = ctx.Err()
		case <-r.stopped:
			cause = ErrClosed
		case <-poll.C:
			if now := liveHeap(); now > start && now-start > uint64(r.limits.MaxMemoryHint) {
				cause = ErrMemory
			}
		}
	}
	r.vm.Interrupt(cause)
	select {
	case <-end:
	case <-time.After(stopGrace):
		r.stop(cause)
		<-end
	}
}

// liveHeap is the size of the heap that the last garbage collection kept.
func liveHeap() uint64 {
	s := []metrics.Sample{{Name: "/gc/heap/live:bytes"}}
	metrics.Read(s)
	return s[0].Value.Uint64()
}

// explain turns an error of goja into one of this package. It may run code of the script, so it
// belongs inside a job.
func (r *Runtime) explain(err error) error {
	var (
		interrupted *goja.InterruptedError
		overflow    *goja.StackOverflowError
		thrown      *goja.Exception
	)
	switch {
	case err == nil:
		return nil
	case errors.As(err, &interrupted):
		if cause := interrupted.Unwrap(); cause != nil {
			return cause
		}
		return ErrClosed
	case errors.As(err, &overflow):
		return ErrStackDepth
	case errors.As(err, &thrown):
		var stack strings.Builder
		for _, f := range thrown.Stack() {
			p := f.Position()
			fmt.Fprintf(&stack, "%s (%s:%d:%d)\n", f.FuncName(), p.Filename, p.Line, p.Column)
		}
		return r.scriptError(thrown.Value(), stack.String(), thrown.Unwrap())
	}
	return &ScriptError{Message: cut(err.Error())} // a syntax error
}

// scriptError describes the thrown value v, as String(v) does.
func (r *Runtime) scriptError(v goja.Value, stack string, cause error) error {
	e := &ScriptError{Message: "an exception without a text", Stack: cut(stack), cause: cause}
	text, err := r.toString(goja.Undefined(), v)
	var interrupted *goja.InterruptedError
	switch {
	case err == nil:
		e.Message = cut(text.String())
	case errors.As(err, &interrupted):
		return r.explain(err)
	}
	return e
}

func cut(s string) string {
	if len(s) > maxErrorText {
		s = s[:maxErrorText] + "…"
	}
	return strings.ToValidUTF8(s, "")
}
