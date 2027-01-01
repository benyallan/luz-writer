package sandbox

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"reflect"
	"runtime/debug"
	"runtime/metrics"
	"strings"
	"sync"
	"time"

	"github.com/dlclark/regexp2/v2"
	"github.com/dop251/goja"
	"github.com/dop251/goja/parser"
)

// WorkerArg is the hidden first argument that makes the Luz Writer executable run the script of a
// plugin (see RunWorkerIfRequested).
const WorkerArg = "__luz-plugin"

const (
	// maxCallDepth is the number of nested calls. maxStackBytes ends the process when the stack of Go
	// grows further all the same, as in a very deep JSON.parse.
	maxCallDepth  = 1024
	maxStackBytes = 128 << 20
	// regexpTimeout bounds one search of a regular expression, which an interrupt does not stop. The
	// script gets a RangeError.
	regexpTimeout = time.Second
	// memoryPoll is how often the heap is measured while a script runs.
	memoryPoll = 10 * time.Millisecond
	// maxErrorText bounds the message and the stack of a ScriptError, in bytes.
	maxErrorText = 4096

	scriptName = "backend.js"
)

// memoryFactor is more than 1 only in tests with the race detector.
var memoryFactor uint64 = 1

// RunWorkerIfRequested runs the script of a plugin and never returns when the process was started for
// that (os.Args[1] == WorkerArg). Otherwise it returns at once. main calls it before anything else, and
// so must the TestMain of a package whose tests start a Runtime.
func RunWorkerIfRequested() {
	if len(os.Args) < 2 || os.Args[1] != WorkerArg {
		return
	}
	signal.Ignore(os.Interrupt) // a Ctrl+C in a terminal is for the app, which ends this process
	debug.SetMaxStack(maxStackBytes)
	regexp2.DefaultMatchTimeout = regexpTimeout // goja has no option for it
	w := &worker{out: os.Stdout, jobs: make(chan frame), replies: make(chan frame), callbacks: map[string][]goja.Callable{}}
	go func() {
		w.read(os.Stdin)
		os.Exit(0) // the app has closed the pipe, or is gone
	}()
	w.newVM()
	_ = w.send(frame{Kind: kindReady})
	for f := range w.jobs {
		w.run(f)
	}
}

// worker has the VM. Only the main goroutine uses it, except for interrupt.
type worker struct {
	out     io.Writer
	jobs    chan frame // start and call
	replies chan frame

	vm        *goja.Runtime
	parse     goja.Callable // JSON.parse and the others, as they were before the script ran
	stringify goja.Callable
	toString  goja.Callable
	global    goja.Callable // the global of a name; reading one may run code of the script
	goValue   goja.Callable // the value of a GoError, or undefined; the same holds

	callbacks map[string][]goja.Callable // by event, see eventFunction

	maxMemory uint64
	maxTotal  uint64 // of the process

	mu  sync.Mutex
	job uint64 // that runs, or 0
}

func (w *worker) read(in io.Reader) {
	for {
		f, err := readFrame(in)
		if err != nil {
			return
		}
		switch f.Kind {
		case kindCancel:
			w.interrupt(f.ID, errCancelled)
		case kindReply:
			w.replies <- f
		default:
			w.mu.Lock()
			w.job = f.ID // here, or a cancel that follows at once would find no job
			w.mu.Unlock()
			w.jobs <- f
		}
	}
}

// send returns an error when f cannot be sent because of a value of the script in it.
func (w *worker) send(f frame) error {
	b, err := encodeFrame(f)
	if err != nil {
		return err
	}
	if _, err := w.out.Write(b); err != nil {
		fmt.Fprintln(os.Stderr, "sandbox: send:", err)
		os.Exit(1)
	}
	return nil
}

// interrupt stops the job id, if it still runs.
func (w *worker) interrupt(id uint64, cause error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.job == id {
		w.vm.Interrupt(cause)
	}
}

func (w *worker) run(f frame) {
	if f.Kind == kindStart {
		w.maxMemory = f.Start.MaxMemory
		// The collector lets the heap grow to twice what is alive.
		w.maxTotal = 2*w.maxMemory + baseMemory
		if err := limitMemory(memoryFactor * w.maxTotal); err != nil {
			fmt.Fprintln(os.Stderr, "sandbox: no memory limit:", err)
		}
	}
	end := make(chan struct{})
	go w.watchMemory(f.ID, end)

	var value json.RawMessage
	var err error
	switch f.Kind {
	case kindStart:
		err = w.start(f.Start)
	case kindEmit:
		err = w.emit(f.Name+"."+f.Method, f.Args)
	default:
		value, err = w.call(f.Name, f.Args)
	}

	close(end)
	w.measureMemory() // a system may grant a huge request at once, before the first poll
	w.mu.Lock()
	w.job = 0 // no interrupt comes after this, so the next job does not get one
	w.vm.ClearInterrupt()
	w.mu.Unlock()

	done := frame{Kind: kindDone, Value: value}
	if err == nil && len(value) > maxFrameBytes/2 {
		err = errFrameTooLarge
	}
	if err != nil {
		done.Value, done.Error = nil, toErrorFrame(err)
	}
	if err := w.send(done); err != nil {
		_ = w.send(frame{Kind: kindDone, Error: toErrorFrame(err)})
	}
}

// watchMemory interrupts the job once what the script keeps is too large. When the process takes too much
// before the collector has measured that, it ends here or by its own limit, which macOS does not have.
func (w *worker) watchMemory(id uint64, end <-chan struct{}) {
	poll := time.NewTicker(memoryPoll)
	defer poll.Stop()
	for {
		select {
		case <-end:
			return
		case <-poll.C:
			if w.measureMemory() > w.maxMemory {
				w.interrupt(id, ErrMemory)
			}
		}
	}
}

// measureMemory ends the process when it has too much memory, and otherwise returns what the script keeps.
func (w *worker) measureMemory() uint64 {
	live, total := memoryUse()
	if total > w.maxTotal {
		fmt.Fprintln(os.Stderr, "sandbox: out of memory")
		os.Exit(2)
	}
	return live
}

// memoryUse returns the size of the heap that the last garbage collection kept, and all the memory that
// Go has from the system.
func memoryUse() (live, total uint64) {
	s := []metrics.Sample{
		{Name: "/gc/heap/live:bytes"}, {Name: "/memory/classes/total:bytes"}, {Name: "/memory/classes/heap/released:bytes"},
	}
	metrics.Read(s)
	return s[0].Value.Uint64(), s[1].Value.Uint64() - s[2].Value.Uint64()
}

func (w *worker) newVM() {
	w.vm = goja.New()
	w.vm.SetMaxCallStackSize(maxCallDepth)
	// Otherwise the parser opens the file that a sourceMappingURL comment names.
	w.vm.SetParserOptions(parser.WithDisableSourceMaps)
	w.vm.SetFieldNameMapper(jsonNames{})
}

func (w *worker) start(s *startFrame) error {
	for expr, f := range map[string]*goja.Callable{
		"JSON.parse": &w.parse, "JSON.stringify": &w.stringify, "String": &w.toString, "(g => n => g[n])(globalThis)": &w.global,
		"(E => e => e instanceof E ? e.value : undefined)(GoError)": &w.goValue,
	} {
		v, err := w.vm.RunString(expr)
		if err != nil {
			return err
		}
		*f, _ = goja.AssertFunction(v)
	}
	luz := w.vm.NewObject()
	for name, methods := range s.Namespaces {
		o := w.vm.NewObject()
		for _, m := range methods {
			if err := o.Set(m, w.hostFunction(name, m)); err != nil {
				return err
			}
		}
		for _, event := range s.Events[name] {
			if err := o.Set(event, w.eventFunction(name+"."+event)); err != nil {
				return err
			}
		}
		if err := luz.Set(name, o); err != nil {
			return err
		}
	}
	if err := w.vm.Set("luz", luz); err != nil {
		return err
	}
	_, err := w.vm.RunScript(scriptName, s.Source)
	return w.explain(err)
}

// eventFunction is luz.<event>: it keeps the callback.
func (w *worker) eventFunction(event string) func(goja.FunctionCall) goja.Value {
	return func(c goja.FunctionCall) goja.Value {
		f, ok := goja.AssertFunction(c.Argument(0))
		if !ok {
			panic(w.vm.NewTypeError("luz.%s needs a function", event))
		}
		w.callbacks[event] = append(w.callbacks[event], f)
		return goja.Undefined()
	}
}

// emit runs the callbacks of event. The error is the first; only one that is not an exception of the
// script, such as an interrupt, stops it.
func (w *worker) emit(event string, args []json.RawMessage) error {
	var first error
	for _, f := range w.callbacks[event] { // those added meanwhile wait for the next time
		_, err := w.invoke(f, args)
		if _, ok := err.(*ScriptError); err != nil && !ok && err != ErrPending {
			return err
		}
		if first == nil {
			first = err
		}
	}
	return first
}

// hostError is an error of a Method, as the script sees it.
type hostError struct {
	number  int
	message string
}

func (e *hostError) Error() string { return e.message }

// hostFunction is luz.<namespace>.<method>: it asks the app, and waits for the reply. An interrupt
// takes effect after the reply.
func (w *worker) hostFunction(namespace, method string) func(goja.FunctionCall) goja.Value {
	return func(c goja.FunctionCall) goja.Value {
		v, err := w.askHost(namespace, method, c.Arguments)
		switch err := err.(type) { // not errors.As, see explain
		case nil:
			return v
		case *goja.Exception: // thrown by the script, in a toJSON
			panic(err.Value())
		case *hostError:
			panic(w.vm.NewGoError(err))
		default:
			if err == errFrameTooLarge || err == errTooDeep || err == errTooMany {
				panic(w.vm.NewGoError(err))
			}
			panic(err) // an interrupt
		}
	}
}

func (w *worker) askHost(namespace, method string, args []goja.Value) (goja.Value, error) {
	if len(args) > maxArgs {
		return nil, errTooMany
	}
	f := frame{Kind: kindHost, Name: namespace, Method: method, Args: make([]json.RawMessage, len(args))}
	size := 0
	for i, a := range args {
		if b, ok := w.exportBytes(a); ok {
			if base64.StdEncoding.EncodedLen(len(b)) > maxFrameBytes/2 {
				return nil, errFrameTooLarge
			}
			f.Args[i] = json.RawMessage(`{"` + bytesKey + `":"` + base64.StdEncoding.EncodeToString(b) + `"}`)
		} else if text, err := w.stringify(goja.Undefined(), a); err != nil {
			return nil, err
		} else if goja.IsUndefined(text) {
			f.Args[i] = json.RawMessage("null")
		} else {
			f.Args[i] = json.RawMessage(text.String())
		}
		if size += len(f.Args[i]); size > maxFrameBytes/2 {
			return nil, errFrameTooLarge
		}
	}
	if err := w.send(f); err != nil {
		return nil, err
	}
	r := <-w.replies
	if r.Error != nil {
		return nil, &hostError{number: r.Error.Host, message: r.Error.Message}
	}
	if r.Value == nil {
		return goja.Undefined(), nil
	}
	return w.parse(goja.Undefined(), w.vm.ToValue(string(r.Value)))
}

func (w *worker) call(fn string, args []json.RawMessage) (json.RawMessage, error) {
	member, err := w.global(goja.Undefined(), w.vm.ToValue(fn))
	if err != nil {
		return nil, w.explain(err)
	}
	f, ok := goja.AssertFunction(member)
	if !ok {
		return nil, ErrNoFunction
	}
	v, err := w.invoke(f, args)
	if err != nil {
		return nil, err
	}
	text, err := w.stringify(goja.Undefined(), v)
	if err != nil {
		return nil, w.explain(err)
	}
	if goja.IsUndefined(text) {
		return nil, nil
	}
	return json.RawMessage(text.String()), nil
}

// bytesKey is the only member of an object that stands for bytes, in base64 (see DecodeBytes).
const bytesKey = "$bytes"

// exportBytes returns the bytes of an ArrayBuffer, a Uint8Array or a Uint8ClampedArray, which JSON does not have.
// One whose buffer was transferred has none.
func (w *worker) exportBytes(v goja.Value) (b []byte, ok bool) {
	o, isObject := v.(*goja.Object)
	if !isObject {
		return nil, false
	}
	if t := o.ExportType(); t != reflect.TypeFor[[]byte]() && t != reflect.TypeFor[goja.ArrayBuffer]() {
		return nil, false
	}
	defer func() {
		if recover() != nil { // ExportTo does not check for a transferred buffer
			b, ok = nil, true
		}
	}()
	// Not Export, which reads memory of others after a transfer.
	return b, w.vm.ExportTo(v, &b) == nil
}

// invoke calls f, and waits for its promise. The error is for the app.
func (w *worker) invoke(f goja.Callable, args []json.RawMessage) (goja.Value, error) {
	values := make([]goja.Value, len(args))
	for i, a := range args {
		var err error
		if values[i], err = w.parse(goja.Undefined(), w.vm.ToValue(string(a))); err != nil {
			return nil, w.explain(err)
		}
	}
	v, err := f(goja.Undefined(), values...)
	if err != nil {
		return nil, w.explain(err)
	}
	// Export is only for a promise: it runs the getters of other objects.
	if o, ok := v.(*goja.Object); ok && o.ExportType() == reflect.TypeFor[*goja.Promise]() {
		p := o.Export().(*goja.Promise)
		switch v = p.Result(); p.State() {
		case goja.PromiseStatePending:
			return nil, ErrPending
		case goja.PromiseStateRejected:
			return nil, w.scriptError(v, "", nil)
		}
	}
	return v, nil
}

// explain turns an error of goja into one of this package. It may run code of the script, so it
// belongs inside a job.
//
// It must not use errors.As or errors.Is: they call Exception.Unwrap, which reads a property of the
// thrown value, and a getter of the script would run where goja does not expect it.
func (w *worker) explain(err error) error {
	switch err := err.(type) {
	case nil:
		return nil
	case *goja.InterruptedError:
		if cause := err.Unwrap(); cause != nil {
			return cause
		}
		return errCancelled
	case *goja.StackOverflowError:
		return ErrStackDepth
	case *goja.Exception:
		var cause error
		if v, err := w.goValue(goja.Undefined(), err.Value()); err != nil {
			if _, ok := err.(*goja.InterruptedError); ok {
				return w.explain(err)
			}
		} else if o, ok := v.(*goja.Object); ok && o.ExportType() == reflect.TypeFor[*hostError]() {
			cause = o.Export().(*hostError)
		}
		var stack strings.Builder
		for _, f := range err.Stack() {
			if stack.Len() > maxErrorText { // the script chooses the names, and they may be long
				break
			}
			p := f.Position()
			fmt.Fprintf(&stack, "%s (%s:%d:%d)\n", f.FuncName(), p.Filename, p.Line, p.Column)
		}
		return w.scriptError(err.Value(), stack.String(), cause)
	}
	return &ScriptError{Message: cut(err.Error())} // a syntax error
}

// scriptError describes the thrown value v, as String(v) does.
func (w *worker) scriptError(v goja.Value, stack string, cause error) error {
	e := &ScriptError{Message: "an exception without a text", Stack: cut(stack), cause: cause}
	text, err := w.toString(goja.Undefined(), v)
	if err == nil {
		e.Message = cut(text.String())
	} else if _, ok := err.(*goja.InterruptedError); ok {
		return w.explain(err)
	}
	return e
}

func cut(s string) string {
	if len(s) > maxErrorText {
		s = s[:maxErrorText] + "…"
	}
	return strings.ToValidUTF8(s, "")
}

// jsonNames hides the members of a Go value from the script, except the fields with a JSON name. The
// script sees one in the value of a GoError.
type jsonNames struct{}

func (jsonNames) FieldName(_ reflect.Type, f reflect.StructField) string {
	name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
	if name == "-" {
		return ""
	}
	return name
}

func (jsonNames) MethodName(reflect.Type, reflect.Method) string { return "" }
