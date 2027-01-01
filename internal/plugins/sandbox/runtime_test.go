package sandbox

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dop251/goja"

	"github.com/benyallan/luz-writer/internal/plugins"
)

const testID = "dev.example.test"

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

// namespace has one function, do, that runs f.
func namespace(name string, p plugins.PluginPermission, f func(goja.FunctionCall) (goja.Value, error)) Namespace {
	return Namespace{Name: name, Permission: p, Build: func(vm *goja.Runtime, _ string) *goja.Object {
		o := vm.NewObject()
		_ = o.Set("do", f)
		return o
	}}
}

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
	built := map[string]string{}
	ns := func(name string, p plugins.PluginPermission) Namespace {
		n := namespace(name, p, func(goja.FunctionCall) (goja.Value, error) { return nil, nil })
		build := n.Build
		n.Build = func(vm *goja.Runtime, id string) *goja.Object { built[name] = id; return build(vm, id) }
		return n
	}
	src := `function f() { return [Object.keys(luz), typeof luz.workspace.do, typeof luz.metadata] }`
	all := []Namespace{ns("workspace", plugins.PermWorkspaceRead), ns("metadata", plugins.PermWorkspaceMetadata)}
	r, err := NewRuntime(testID, []byte(src), gate, all, Limits{})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if got := fmt.Sprint(call(t, r, "f")); got != "[[workspace] function undefined]" {
		t.Errorf("luz = %s", got)
	}
	if want := map[string]string{"workspace": testID}; !reflect.DeepEqual(built, want) {
		t.Errorf("built %v, want %v", built, want)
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
	ok := namespace("a", plugins.PermWorkspaceRead, func(goja.FunctionCall) (goja.Value, error) { return nil, nil })
	noName, noPerm, noBuild, noObject := ok, ok, ok, ok
	noName.Name, noPerm.Permission, noBuild.Build = "", "", nil
	noObject.Build = func(*goja.Runtime, string) *goja.Object { return nil }
	gate := newGate(t, plugins.PermWorkspaceRead)
	for name, ns := range map[string][]Namespace{
		"no name": {noName}, "no permission": {noPerm}, "no Build": {noBuild}, "no object": {noObject}, "twice": {ok, ok},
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
		namespace("files", plugins.PermWorkspaceRead, func(goja.FunctionCall) (goja.Value, error) { return nil, boom }))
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

// TestRuntime_Limits: whatever the script does, the call ends, and the next one works.
func TestRuntime_Limits(t *testing.T) {
	t.Parallel()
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
			t.Parallel()
			limits := Limits{CallTimeout: 300 * time.Millisecond}
			if tc.want == ErrMemory {
				limits = Limits{CallTimeout: 20 * time.Second, MaxMemoryHint: 64 << 20}
			}
			r := start(t, `var after = false; function f() { `+tc.body+` } function state() { return after }`, limits)
			if _, err := r.Call(context.Background(), "f"); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if got := call(t, r, "state"); got != false {
				t.Errorf("a finally block ran after the interrupt")
			}
		})
	}
}

// TestRuntime_SlowRegexp: one search ends by itself, as an interrupt does not reach it.
func TestRuntime_SlowRegexp(t *testing.T) {
	t.Parallel()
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
		namespace("a", plugins.PermWorkspaceRead, func(goja.FunctionCall) (goja.Value, error) {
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

// TestRuntime_LateInterrupt: a limit that is reached as a job ends does not stop the next one.
func TestRuntime_LateInterrupt(t *testing.T) {
	r := start(t, `function f() { return 1 }`, Limits{})
	for i := range 2000 {
		ctx, cancel := context.WithCancel(context.Background())
		_, _ = r.do(ctx, func() (any, error) {
			cancel()
			if i%100 == 0 {
				time.Sleep(time.Millisecond) // the interrupt comes before the end of the job
			}
			return nil, nil
		})
		if _, err := r.Call(context.Background(), "f"); err != nil {
			t.Fatalf("the call after job %d: %v", i, err)
		}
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
	t.Parallel()
	release := make(chan struct{})
	defer close(release)
	r := start(t, `function stuck() { luz.a.do() } function f() {}`, Limits{CallTimeout: 50 * time.Millisecond},
		namespace("a", plugins.PermWorkspaceRead, func(goja.FunctionCall) (goja.Value, error) { <-release; return nil, nil }))
	if _, err := r.Call(context.Background(), "stuck"); !errors.Is(err, ErrTimeout) {
		t.Errorf("err = %v", err)
	}
	if _, err := r.Call(context.Background(), "f"); !errors.Is(err, ErrClosed) {
		t.Errorf("the next call: %v", err)
	}
}

func TestRuntime_PanicDoesNotEndTheApp(t *testing.T) {
	r := start(t, `function f() { luz.a.do() }`, Limits{},
		namespace("a", plugins.PermWorkspaceRead, func(goja.FunctionCall) (goja.Value, error) { var m map[string]int; m["x"] = 1; return nil, nil }))
	if _, err := r.Call(context.Background(), "f"); err == nil || !strings.Contains(err.Error(), "nil map") {
		t.Errorf("err = %v", err)
	}
	if _, err := r.Call(context.Background(), "f"); !errors.Is(err, ErrClosed) {
		t.Errorf("the next call: %v", err)
	}
}
