package sandbox

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/benyallan/luz-writer/internal/plugins"
)

const testID = "dev.example.test"

var raceEnabled bool

func TestMain(m *testing.M) {
	RunWorkerIfRequested()
	os.Exit(m.Run())
}

func newGate(t *testing.T, perms ...plugins.PluginPermission) *plugins.PermissionGate {
	t.Helper()
	g, err := plugins.NewPermissionGate(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Approve(plugins.PluginManifest{ID: testID, Permissions: perms}, perms); err != nil {
		t.Fatal(err)
	}
	return g
}

func start(t *testing.T, src string, limits Limits, ns ...Namespace) *Runtime {
	t.Helper()
	r, err := NewRuntime(testID, []byte(src), newGate(t, plugins.KnownPermissions()...), ns, limits)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	return r
}

func call(t *testing.T, r *Runtime, fn string, args ...any) any {
	t.Helper()
	v, err := r.Call(context.Background(), fn, args...)
	if err != nil {
		t.Fatalf("%s: %v", fn, err)
	}
	return v
}

// namespace has one method, do, that runs f.
func namespace(name string, p plugins.PluginPermission, f func(ctx context.Context, args []json.RawMessage) (any, error)) Namespace {
	return Namespace{Name: name, Permission: p, Methods: map[string]Method{
		"do": func(ctx context.Context, _ string, args []json.RawMessage) (any, error) { return f(ctx, args) },
	}}
}

func nothing(context.Context, []json.RawMessage) (any, error) { return nil, nil }

// TestRuntime_Globals lists every global, so that an upgrade of goja that adds one is noticed.
func TestRuntime_Globals(t *testing.T) {
	r := start(t, `
		function names() { return Object.getOwnPropertyNames(globalThis).filter(n => n !== "names" && n !== "types").sort() }
		function types(list) { return list.map(n => typeof globalThis[n]) }`, Limits{})
	want := strings.Fields(`AggregateError Array ArrayBuffer BigInt BigInt64Array BigUint64Array Boolean DataView Date Error
		EvalError Float16Array Float32Array Float64Array Function GoError Infinity Int16Array Int32Array Int8Array Iterator JSON
		Map Math NaN Number Object Promise Proxy RangeError ReferenceError Reflect RegExp Set String Symbol SyntaxError TypeError
		URIError Uint16Array Uint32Array Uint8Array Uint8ClampedArray WeakMap WeakSet decodeURI decodeURIComponent encodeURI
		encodeURIComponent escape eval globalThis isFinite isNaN luz parseFloat parseInt undefined unescape`)
	if got := fmt.Sprint(call(t, r, "names")); got != fmt.Sprint(want) {
		t.Errorf("globals:\n%s\nwant\n%s", got, want)
	}
	absent := []string{"require", "process", "fetch", "fs", "net", "os", "setTimeout", "setInterval", "console", "module", "XMLHttpRequest", "WebSocket"}
	for i, typ := range call(t, r, "types", absent).([]any) {
		if typ != "undefined" {
			t.Errorf("%s is a %v", absent[i], typ)
		}
	}
}

func TestRuntime_NamespacesNeedTheirPermission(t *testing.T) {
	gate := newGate(t, plugins.PermWorkspaceRead)
	src := `function f() { return [Object.keys(luz), typeof luz.workspace.do, typeof luz.metadata] }`
	all := []Namespace{namespace("workspace", plugins.PermWorkspaceRead, nothing), namespace("metadata", plugins.PermWorkspaceMetadata, nothing)}
	r, err := NewRuntime(testID, []byte(src), gate, all, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if got := fmt.Sprint(call(t, r, "f")); got != "[[workspace] function undefined]" {
		t.Errorf("luz = %s", got)
	}

	// Approvals are those of the plugin itself.
	other, err := NewRuntime("dev.example.other", []byte(`function f() { return Object.keys(luz) }`), gate, all, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if got := fmt.Sprint(call(t, other, "f")); got != "[]" {
		t.Errorf("another plugin has luz = %s", got)
	}

	if err := gate.Revoke(testID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Call(context.Background(), "f"); !errors.Is(err, plugins.ErrPermissionDenied) {
		t.Errorf("after the permission was withdrawn: %v", err)
	}
	call(t, other, "f") // needs none
}

func TestNewRuntime_Refuses(t *testing.T) {
	ok := namespace("a", plugins.PermWorkspaceRead, nothing)
	noName, noPerm := ok, ok
	noName.Name, noPerm.Permission = "", ""
	gate := newGate(t, plugins.PermWorkspaceRead)
	for name, ns := range map[string][]Namespace{
		"no name": {noName}, "no permission": {noPerm}, "twice": {ok, ok},
	} {
		if r, err := NewRuntime(testID, nil, gate, ns, Limits{}); err == nil || r != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := NewRuntime(testID, nil, nil, nil, Limits{}); err == nil {
		t.Error("nil gate")
	}
	var se *ScriptError
	if _, err := NewRuntime(testID, []byte("function ("), gate, nil, Limits{}); !errors.As(err, &se) || !strings.Contains(se.Message, "SyntaxError") {
		t.Errorf("syntax error: %v", err)
	}
	if _, err := NewRuntime(testID, []byte("throw new Error('no')"), gate, nil, Limits{}); !errors.As(err, &se) || se.Message != "Error: no" {
		t.Errorf("exception: %v", err)
	}
	if _, err := NewRuntime(testID, []byte("for(;;);"), gate, nil, Limits{CallTimeout: 50 * time.Millisecond}); !errors.Is(err, ErrTimeout) {
		t.Errorf("endless script: %v", err)
	}
}

func TestRuntime_Values(t *testing.T) {
	r := start(t, `
		function id(x) { return x }
		function count() { return arguments.length }
		function nothing() {}
		function kind(x) { return Object.prototype.toString.call(x) + Object.getPrototypeOf(x).constructor.name }
		function cyclic() { const o = {}; o.o = o; return o }
		function big() { return 1n }
		var state = 0
		function next() { return ++state }
		async function later(x) { const y = await x; await null; return y + 1 }
		async function fails() { await null; throw new TypeError("late") }
		function never() { return new Promise(() => {}) }
		JSON.parse = JSON.stringify = String = () => { throw new Error("replaced") }`, Limits{})
	in := map[string]any{"a": []any{1.5, "é <b>", nil, true}, "__proto__": "x"}
	if got := call(t, r, "id", in); !reflect.DeepEqual(got, in) {
		t.Errorf("id = %v, want %v", got, in)
	}
	if got := call(t, r, "kind", in); got != "[object Object]Object" {
		t.Errorf("an argument is a %v", got)
	}
	for _, tc := range []struct {
		fn   string
		args []any
		want any
	}{
		{"count", nil, 0.0}, {"count", []any{1, nil}, 2.0}, {"nothing", nil, nil}, {"next", nil, 1.0}, {"next", nil, 2.0}, {"later", []any{1}, 2.0},
	} {
		if got := call(t, r, tc.fn, tc.args...); got != tc.want {
			t.Errorf("%s(%v) = %v, want %v", tc.fn, tc.args, got, tc.want)
		}
	}
	var se *ScriptError
	for fn, msg := range map[string]string{"cyclic": "TypeError", "big": "TypeError", "fails": "TypeError: late"} {
		if _, err := r.Call(context.Background(), fn); !errors.As(err, &se) || !strings.HasPrefix(se.Message, msg) {
			t.Errorf("%s: %v, want %s", fn, err, msg)
		}
	}
	if _, err := r.Call(context.Background(), "never"); !errors.Is(err, ErrPending) {
		t.Errorf("never: %v", err)
	}
	for _, fn := range []string{"state", "missing", ""} {
		if _, err := r.Call(context.Background(), fn); !errors.Is(err, ErrNoFunction) {
			t.Errorf("%q: %v", fn, err)
		}
	}
	if _, err := r.Call(context.Background(), "id", make(chan int)); err == nil {
		t.Error("an argument that JSON does not have")
	}
}

func TestRuntime_Exceptions(t *testing.T) {
	boom := &fs.PathError{Op: "open", Path: "/home/secret", Err: fs.ErrPermission}
	r := start(t, `
		function plain() { null.x }
		function text() { throw "just text" }
		function evil() { throw { toString() { throw 1 } } }
		function slow() { throw { toString() { for(;;); } } }
		function long() { throw new Error("é".repeat(1e5)) }
		function host() { luz.files.do() }
		function hostCaught() { try { luz.files.do() } catch (e) { return [typeof e.value.Path, typeof e.value.Error, Object.keys(e.value)] } }
		Object.defineProperty(globalThis, "getter", { get() { throw new Error("from a getter") } })
		function fine() { return 1 }`,
		Limits{CallTimeout: 300 * time.Millisecond},
		namespace("files", plugins.PermWorkspaceRead, func(context.Context, []json.RawMessage) (any, error) { return nil, boom }))
	for fn, want := range map[string]string{
		"plain": "TypeError: ", "text": "just text", "evil": "an exception without a text", "host": "GoError: open", "getter": "Error: from a getter", "long": "Error: éé",
	} {
		_, err := r.Call(context.Background(), fn)
		var se *ScriptError
		if !errors.As(err, &se) || !strings.HasPrefix(se.Message, want) || len(se.Message) > maxErrorText+10 {
			t.Errorf("%s: %.200v, want %q", fn, err, want)
		}
		if fn == "plain" && !strings.Contains(se.Stack, "plain (backend.js:2:") {
			t.Errorf("stack %q", se.Stack)
		}
		var pe *fs.PathError
		if got := errors.As(err, &pe); got != (fn == "host") {
			t.Errorf("%s: has the Go error: %v", fn, got)
		}
	}
	if got := fmt.Sprint(call(t, r, "hostCaught")); got != "[undefined undefined []]" {
		t.Errorf("the script sees the members of a Go error: %s", got)
	}
	if _, err := r.Call(context.Background(), "slow"); !errors.Is(err, ErrTimeout) {
		t.Errorf("slow: %v", err)
	}
	call(t, r, "fine")
}

// TestRuntime_ForgedGoError: code of the script that runs while its exception is read.
func TestRuntime_ForgedGoError(t *testing.T) {
	r := start(t, `
		function forge(get) { const e = Object.create(GoError.prototype); Object.defineProperty(e, "value", { get }); throw e }
		function throws() { forge(() => { throw new Error("x".repeat(1e6)) }) }
		function loops() { forge(() => { for(;;); }) }
		function lies() { forge(() => ({ number: 1 })) }
		function fine() { return 1 }
		function names() { const o = { ["n".repeat(1e6)](n) { if (n) Object.values(o)[0](n - 1); else throw "deep" } }; Object.values(o)[0](400) }`,
		Limits{CallTimeout: 2 * time.Second})
	for _, fn := range []string{"throws", "lies", "names"} {
		_, err := r.Call(context.Background(), fn)
		var se *ScriptError
		if !errors.As(err, &se) || len(se.Message) > maxErrorText+10 || len(se.Stack) > maxErrorText+10 || se.cause != nil {
			t.Errorf("%s: %.200v", fn, err)
		}
	}
	if _, err := r.Call(context.Background(), "loops"); !errors.Is(err, ErrTimeout) {
		t.Errorf("loops: %.200v", err)
	}
	call(t, r, "fine")
}

// TestRuntime_Limits: whatever the script does, the call ends. The next one works, unless it was memory.
func TestRuntime_Limits(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		want       error
	}{
		{"loop", `for(;;);`, ErrTimeout},
		{"loop that catches", `for(;;) { try { for(;;); } catch (e) {} finally { after = true } }`, ErrTimeout},
		{"promises", `function g() { Promise.resolve().then(g) } g()`, ErrTimeout},
		{"async", `return (async () => { for(;;) await null })()`, ErrTimeout},
		{"getter of the result", `return { get a() { for(;;); } }`, ErrTimeout},
		{"toJSON of the result", `return { toJSON() { for(;;); } }`, ErrTimeout},
		{"regular expressions", `for(;;) { try { /^(a+)+$/.test("a".repeat(40) + "!") } catch (e) {} }`, ErrTimeout},
		{"recursion", `function g() { g() } g()`, ErrStackDepth},
		{"native recursion", `function g() { [1].forEach(g) } g()`, ErrStackDepth},
		{"sort recursion", `function g() { [2, 1].sort(g); return 0 } g()`, ErrStackDepth},
		{"toString recursion", `const o = { toString() { return "" + o } }; return "" + o`, ErrStackDepth},
		{"memory", `const a = []; for(;;) a.push("x".repeat(1e5) + a.length)`, ErrMemory},
	} {
		t.Run(tc.name, func(t *testing.T) {
			limits := Limits{CallTimeout: 300 * time.Millisecond}
			if tc.want == ErrMemory {
				limits = Limits{CallTimeout: time.Minute, MaxMemoryHint: 16 << 20}
			}
			r := start(t, `var after = false; function f() { `+tc.body+` } function state() { return after }`, limits)
			if _, err := r.Call(context.Background(), "f"); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if tc.want == ErrMemory {
				if _, err := r.Call(context.Background(), "state"); !errors.Is(err, ErrClosed) {
					t.Errorf("the next call: %v", err)
				}
				if text := r.stderr.text(); text != "" && !raceEnabled {
					t.Errorf("the process crashed before the script was stopped: %s", text)
				}
				return
			}
			if got := call(t, r, "state"); got != false {
				t.Errorf("a finally block ran after the interrupt")
			}
		})
	}
}

// TestRuntime_SlowRegexp: one search ends by itself, as an interrupt does not reach it.
func TestRuntime_SlowRegexp(t *testing.T) {
	r := start(t, `function f() { return /^(a+)+$/.test("a".repeat(40) + "!") }`, Limits{})
	_, err := r.Call(context.Background(), "f")
	var se *ScriptError
	if !errors.As(err, &se) || !strings.HasPrefix(se.Message, "RangeError") {
		t.Errorf("err = %v, want a RangeError", err)
	}
}

// TestRuntime_ReadsNoSourceMap: goja opens the file that a sourceMappingURL comment names, and the
// stack then has the names in it.
func TestRuntime_ReadsNoSourceMap(t *testing.T) {
	const sourceMap = `{"version":3,"sources":["leaked.js"],"names":[],"mappings":"AAEA,gCAAgC;AACA"}`
	file := filepath.Join(t.TempDir(), "x.map")
	if err := os.WriteFile(file, []byte(sourceMap), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, url := range map[string]string{
		"file":   "file://" + filepath.ToSlash(file),
		"path":   filepath.ToSlash(file),
		"inline": "data:application/json;base64," + base64.StdEncoding.EncodeToString([]byte(sourceMap)),
	} {
		code := "throw new Error('x')\n//# sourceMappingURL=" + url
		r := start(t, fmt.Sprintf("function f() { eval(%q) }", code), Limits{})
		_, err1 := r.Call(context.Background(), "f")
		_, err2 := NewRuntime(testID, []byte(code), newGate(t), nil, Limits{})
		for _, err := range []error{err1, err2} {
			var se *ScriptError
			if !errors.As(err, &se) || se.Stack == "" || strings.Contains(se.Stack, "leaked") {
				t.Errorf("%s: err = %v, stack %q", name, err, se.Stack)
			}
		}
	}
}

func TestRuntime_CallsRunOneAtATime(t *testing.T) {
	var mu sync.Mutex
	running, most := 0, 0
	r := start(t, `var n = 0; function f(x) { const was = n; luz.a.do(); n = was + 1; return x }; function total() { return n }`, Limits{},
		namespace("a", plugins.PermWorkspaceRead, func(context.Context, []json.RawMessage) (any, error) {
			mu.Lock()
			running++
			most = max(most, running)
			mu.Unlock()
			time.Sleep(time.Millisecond)
			mu.Lock()
			running--
			mu.Unlock()
			return nil, nil
		}))
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			if got, err := r.Call(context.Background(), "f", i); err != nil || got != float64(i) {
				t.Errorf("f(%d) = %v, %v", i, got, err)
			}
		})
	}
	wg.Wait()
	if got := call(t, r, "total"); got != 20.0 || most != 1 {
		t.Errorf("total %v, at most %d at a time", got, most)
	}
}

func TestRuntime_ContextEnds(t *testing.T) {
	r := start(t, `function loop() { for(;;); } function f() { return 1 }`, Limits{CallTimeout: time.Minute})
	ctx, cancel := context.WithCancel(context.Background())
	running := make(chan error, 1)
	go func() { _, err := r.Call(ctx, "loop"); running <- err }()
	time.Sleep(20 * time.Millisecond)

	waiting, cancelWaiting := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancelWaiting()
	if _, err := r.Call(waiting, "f"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a waiting call: %v", err)
	}
	cancel()
	if err := <-running; !errors.Is(err, context.Canceled) {
		t.Errorf("a running call: %v", err)
	}
	if _, err := r.Call(ctx, "f"); !errors.Is(err, context.Canceled) {
		t.Errorf("a call with an ended context: %v", err)
	}
	call(t, r, "f")
}

// TestRuntime_LateInterrupt: a cancel that comes as a job ends does not stop the next one.
func TestRuntime_LateInterrupt(t *testing.T) {
	var cancel context.CancelFunc
	r := start(t, `function f() { return 1 } function g() { luz.a.do() }`, Limits{},
		namespace("a", plugins.PermWorkspaceRead, func(context.Context, []json.RawMessage) (any, error) { cancel(); return nil, nil }))
	for i := range 1000 {
		ctx, stop := context.WithCancel(context.Background())
		cancel = stop
		_, err := r.Call(ctx, "g")
		stop()
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if _, err := r.Call(context.Background(), "f"); err != nil {
			t.Fatalf("the call after job %d: %v", i, err)
		}
		_ = r.send(frame{Kind: kindCancel, ID: r.lastID}) // of a job that has ended
	}
}

func TestRuntime_Close(t *testing.T) {
	r := start(t, `function loop() { for(;;); } function f() {}`, Limits{CallTimeout: time.Minute})
	errs := make(chan error, 3)
	for range cap(errs) { // one runs, the others wait
		go func() { _, err := r.Call(context.Background(), "loop"); errs <- err }()
	}
	time.Sleep(20 * time.Millisecond)
	r.Close()
	r.Close()
	for range cap(errs) {
		if err := <-errs; !errors.Is(err, ErrClosed) {
			t.Errorf("err = %v", err)
		}
	}
	for range 50 {
		if _, err := r.Call(context.Background(), "f"); !errors.Is(err, ErrClosed) {
			t.Fatalf("after Close: %v", err)
		}
	}
}

// TestRuntime_StuckIsGivenUp: a function of the app that does not return cannot be interrupted.
func TestRuntime_StuckIsGivenUp(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	r := start(t, `function stuck() { luz.a.do() } function f() {}`, Limits{CallTimeout: 50 * time.Millisecond},
		namespace("a", plugins.PermWorkspaceRead, func(context.Context, []json.RawMessage) (any, error) { <-release; return nil, nil }))
	if _, err := r.Call(context.Background(), "stuck"); !errors.Is(err, ErrTimeout) {
		t.Errorf("err = %v", err)
	}
	if _, err := r.Call(context.Background(), "f"); !errors.Is(err, ErrClosed) {
		t.Errorf("the next call: %v", err)
	}
}

// TestRuntime_Methods: what a method gets and returns, and that its panic ends neither side.
func TestRuntime_Methods(t *testing.T) {
	boom := errors.New("boom")
	ns := Namespace{Name: "a", Permission: plugins.PermWorkspaceRead, Methods: map[string]Method{
		"echo": func(_ context.Context, id string, args []json.RawMessage) (any, error) {
			return map[string]any{"id": id, "args": args}, nil
		},
		"fail":  func(context.Context, string, []json.RawMessage) (any, error) { return nil, boom },
		"panic": func(context.Context, string, []json.RawMessage) (any, error) { panic("secret") },
		"chan":  func(context.Context, string, []json.RawMessage) (any, error) { return make(chan int), nil },
		"none":  func(context.Context, string, []json.RawMessage) (any, error) { return nil, nil },
		"wait": func(ctx context.Context, _ string, _ []json.RawMessage) (any, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}}
	r := start(t, `
		function echo() { return luz.a.echo(1, undefined, { a: "<é>" }) }
		function none() { return typeof luz.a.none() }
		function second() { try { luz.a.panic() } catch (e) {} luz.a.fail() }
		let kept
		function keep() { try { luz.a.fail() } catch (e) { kept = e } }
		function again() { try { luz.a.panic() } catch (e) {} throw kept }
		function text(name) { try { luz.a[name]() } catch (e) { return String(e) } }
		function wait() { try { luz.a.wait() } catch (e) {} return 1 }
		function cyclic() { const o = {}; o.o = o; luz.a.echo(o) }
		function endless() { luz.a.echo({ toJSON() { for(;;); } }) }
		function forged() { const o = { toJSON() { throw new Error("mine") } }; luz.a.echo(o) }`,
		Limits{CallTimeout: 400 * time.Millisecond}, ns)
	if got, want := fmt.Sprint(call(t, r, "echo")), "map[args:[1 <nil> map[a:<é>]] id:"+testID+"]"; got != want {
		t.Errorf("echo = %s, want %s", got, want)
	}
	if got := call(t, r, "none"); got != "undefined" {
		t.Errorf("no result is %v", got)
	}
	if _, err := r.Call(context.Background(), "second"); !errors.Is(err, boom) {
		t.Errorf("the second error of a call: %v", err)
	}
	call(t, r, "keep")
	if _, err := r.Call(context.Background(), "again"); err == nil || errors.Unwrap(err) != nil {
		t.Errorf("an error of an earlier call has the cause %v", errors.Unwrap(err))
	}
	for name, want := range map[string]string{"panic": "internal error", "fail": "boom", "chan": "unsupported type"} {
		if got := fmt.Sprint(call(t, r, "text", name)); !strings.Contains(got, want) {
			t.Errorf("%s: %s", name, got)
		}
	}
	for fn, want := range map[string]string{"cyclic": "TypeError", "forged": "Error: mine"} {
		if _, err := r.Call(context.Background(), fn); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", fn, err)
		}
	}
	for _, fn := range []string{"wait", "endless"} {
		if _, err := r.Call(context.Background(), fn); !errors.Is(err, ErrTimeout) {
			t.Errorf("%s: %v", fn, err)
		}
	}
	call(t, r, "none")

	// The process may ask for anything; only what was mounted is there.
	for _, f := range []frame{{Name: "b", Method: "echo"}, {Name: "a", Method: "x"}} {
		if got := r.runMethod(context.Background(), f); got.err == nil {
			t.Errorf("%s.%s ran", f.Name, f.Method)
		}
	}
	if err := r.gate.Revoke(testID); err != nil {
		t.Fatal(err)
	}
	if got := r.runMethod(context.Background(), frame{Name: "a", Method: "none"}); !errors.Is(got.err, plugins.ErrPermissionDenied) {
		t.Errorf("after the permission was withdrawn: %v", got.err)
	}
}

// TestRuntime_CrashEndsOnlyThePlugin: Go cannot recover from any of these.
func TestRuntime_CrashEndsOnlyThePlugin(t *testing.T) {
	for name, tc := range map[string]struct {
		body string
		want error
	}{
		"repeat":      {`return "a".repeat(2**33).length`, ErrMemory},
		"ArrayBuffer": {`return new ArrayBuffer(2**36).byteLength`, ErrMemory},
		"fill":        {`return new Array(2**32 - 1).fill(0).length`, ErrMemory},
		"deep JSON":   {`return JSON.parse("[".repeat(3e6))`, ErrCrashed},
	} {
		t.Run(name, func(t *testing.T) {
			limits := Limits{CallTimeout: time.Minute}
			if tc.want == ErrMemory {
				limits.MaxMemoryHint = 16 << 20 // the less there is to fill, the sooner it ends
			}
			r := start(t, `function f() { `+tc.body+` }`, limits)
			if _, err := r.Call(context.Background(), "f"); !errors.Is(err, tc.want) && !(raceEnabled && errors.Is(err, ErrCrashed)) {
				t.Errorf("err = %v, want %v", err, tc.want)
			}
			if _, err := r.Call(context.Background(), "f"); !errors.Is(err, ErrClosed) {
				t.Errorf("the next call: %v", err)
			}
		})
	}
}

// TestRuntime_ProcessEnds: with Close, and when the app is gone, even during an endless loop.
func TestRuntime_ProcessEnds(t *testing.T) {
	ended := func(r *Runtime) {
		t.Helper()
		select {
		case <-r.exited:
		case <-time.After(10 * time.Second):
			t.Fatal("the process is still there")
		}
	}
	r := start(t, "", Limits{})
	r.Close()
	ended(r)

	r = start(t, `function loop() { for(;;); }`, Limits{CallTimeout: time.Minute})
	go func() { _, _ = r.Call(context.Background(), "loop") }()
	time.Sleep(50 * time.Millisecond)
	_ = r.in.Close() // as the system does when the app ends
	ended(r)
}

// TestRuntime_TwoRequestsAtOnce: a process that does not follow the protocol is ended.
func TestRuntime_TwoRequestsAtOnce(t *testing.T) {
	started := make(chan struct{})
	r := start(t, `function f() { luz.a.do() }`, Limits{},
		namespace("a", plugins.PermWorkspaceRead, func(ctx context.Context, _ []json.RawMessage) (any, error) {
			close(started)
			<-ctx.Done()
			return nil, nil
		}))
	go func() {
		<-started
		r.frames <- frame{Kind: kindHost, Name: "a", Method: "do"}
	}()
	if _, err := r.Call(context.Background(), "f"); !errors.Is(err, ErrClosed) {
		t.Errorf("err = %v, want %v", err, ErrClosed)
	}
}

func TestRuntime_TooDeep(t *testing.T) {
	ns := namespace("a", plugins.PermWorkspaceRead, nothing)
	ns.Methods["back"] = func(_ context.Context, _ string, args []json.RawMessage) (any, error) {
		n, err := strconv.Atoi(string(args[0]))
		return json.RawMessage(nested(n)), err
	}
	r := start(t, `
		function deep(n) { let a = []; for (let i = 1; i < n; i++) a = [a]; return a }
		function g(n) { luz.a.do(deep(n)) }
		function back(n) { luz.a.back(n) }
		function take() {}
		function fine() { return 1 }`, Limits{CallTimeout: time.Minute}, ns)
	// The frame of a result has one more level, and that of arguments two.
	for _, n := range []int{9997, 9998, 9999, 10000, 10001} {
		for fn, most := range map[string]int{"deep": 9999, "g": 9998, "back": 9999} {
			_, err := r.Call(context.Background(), fn, n)
			if n <= most && err != nil || n > most && (err == nil || !isTooDeep(err)) {
				t.Errorf("%s, %d levels: %.200v", fn, n, err)
			}
		}
		if _, err := r.Call(context.Background(), "take", json.RawMessage(nested(n))); (n <= 9998) != (err == nil) || err != nil && !isTooDeep(err) {
			t.Errorf("argument of %d levels: %.200v", n, err)
		}
	}
	call(t, r, "fine")
}

// isTooDeep also knows the error for a Go value, in which encoding/json finds the depth first.
func isTooDeep(err error) bool {
	return strings.Contains(err.Error(), errTooDeep.Error()) || strings.Contains(err.Error(), "exceeded max depth")
}

func nested(levels int) string { return strings.Repeat("[", levels) + strings.Repeat("]", levels) }

func TestRuntime_TooMany(t *testing.T) {
	r := start(t, `
		function f(n) { return Array(n).fill({}) }
		function text() { return ["[,{\\\"[,".repeat(1e5)] }
		function g(n) { luz.a.do.apply(null, Array(n).fill(0)) }`, Limits{CallTimeout: time.Minute},
		namespace("a", plugins.PermWorkspaceRead, nothing))
	call(t, r, "text")
	call(t, r, "g", maxArgs)
	if _, err := r.Call(context.Background(), "g", maxArgs+1); err == nil || !strings.Contains(err.Error(), errTooMany.Error()) {
		t.Errorf("arguments of a method: %v", err)
	}
	if got := call(t, r, "f", maxValues/2-1).([]any); len(got) != maxValues/2-1 {
		t.Errorf("%d values", len(got))
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, err := r.Call(context.Background(), "f", 5_000_000)
	runtime.ReadMemStats(&after)
	if !errors.Is(err, errTooMany) {
		t.Errorf("result: %v", err)
	}
	if got := (after.TotalAlloc - before.TotalAlloc) >> 20; got > 100 {
		t.Errorf("the result of 15 MB cost the app %d MiB", got)
	}
}

func TestRuntime_TooLarge(t *testing.T) {
	r := start(t, `function f(x) { return x === undefined ? "x".repeat(2e7) : 1 } function g() { luz.a.do("x".repeat(2e7)) }`,
		Limits{CallTimeout: time.Minute}, namespace("a", plugins.PermWorkspaceRead, nothing))
	if _, err := r.Call(context.Background(), "f", strings.Repeat("x", maxFrameBytes)); !errors.Is(err, errFrameTooLarge) {
		t.Errorf("arguments: %v", err)
	}
	if _, err := r.Call(context.Background(), "f"); !errors.Is(err, errFrameTooLarge) {
		t.Errorf("result: %v", err)
	}
	if _, err := r.Call(context.Background(), "g"); err == nil || !strings.Contains(err.Error(), errFrameTooLarge.Error()) {
		t.Errorf("arguments of a method: %v", err)
	}
	if got := call(t, r, "f", strings.Repeat("<", maxFrameBytes/4)); got != 1.0 {
		t.Errorf("f = %v", got)
	}
}
