package sandbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/benyallan/luz-writer/internal/plugins"
)

func TestRuntime_Emit(t *testing.T) {
	var ended []string
	ns := namespace("build", plugins.PermBuildPostprocess, func(_ context.Context, args []json.RawMessage) (any, error) {
		ended = append(ended, string(args[0]))
		return nil, nil
	})
	ns.Events = []string{"onCompleted", "onOther"}
	r := start(t, `
		const on = luz.build.onCompleted
		on(e => { e.n++; luz.build.do("a" + e.n); on(() => luz.build.do("late")) })
		on(() => { throw new Error("first") })
		on(async e => { await null; luz.build.do("b" + e.n) })
		on(async () => { throw new Error("second") })
		on(() => new Promise(() => {}))
		luz.build.onOther(() => { while (true) {} })
		luz.build.onOther(() => luz.build.do("never"))
		function register(f) { on(f) }`, Limits{CallTimeout: 300 * time.Millisecond}, ns)
	emit := func(event string) error { return r.Emit(context.Background(), "build", event, map[string]any{"n": 1}) }

	var s *ScriptError
	if err := emit("onCompleted"); !errors.As(err, &s) || s.Message != "Error: first" {
		t.Errorf("the first error = %v", err)
	}
	if got := fmt.Sprint(ended); got != `["a2" "b1"]` {
		t.Errorf("callbacks: %s", got)
	}
	ended = nil
	_ = emit("onCompleted")
	if got := fmt.Sprint(ended); got != `["a2" "b1" "late"]` {
		t.Errorf("the second time: %s", got)
	}
	ended = nil
	if err := emit("onOther"); !errors.Is(err, ErrTimeout) {
		t.Errorf("an endless callback: %v", err)
	}
	if err := emit("onNothing"); err != nil || len(ended) != 0 {
		t.Errorf("no callback: %v, %v", err, ended)
	}
	if err := r.Emit(context.Background(), "absent", "onCompleted"); err != nil {
		t.Errorf("no namespace: %v", err)
	}
	if _, err := r.Call(context.Background(), "register", 3); err == nil || !strings.Contains(err.Error(), "TypeError: luz.build.onCompleted needs a function") {
		t.Errorf("not a function: %v", err)
	}
	r.Close()
	if err := emit("onCompleted"); !errors.Is(err, ErrClosed) {
		t.Errorf("closed: %v", err)
	}
}

func TestRuntime_Bytes(t *testing.T) {
	var got json.RawMessage
	r := start(t, `
		const u8 = () => new Uint8Array([0, 1, 254, 255])
		const values = {
			array: () => u8(), part: () => u8().subarray(1, 3), buffer: () => u8().buffer, clamped: () => new Uint8ClampedArray(u8()),
			empty: () => new Uint8Array(0),
			gone: () => { const a = u8(); a.buffer.transfer(); return a },
			gonePart: () => { const a = u8().subarray(1, 3); a.buffer.transfer(); return a },
			goneBuffer: () => { const a = u8(); a.buffer.transfer(); return a.buffer },
			list: () => [0, 1], words: () => new Uint16Array(1), text: () => "$bytes", none: () => undefined, object: () => ({$bytes: "AAH+/w==", more: "AA=="}),
			notBase64: () => ({$bytes: "?"}), nothing: () => ({$bytes: null}),
			large: () => new Uint8Array(12 << 20), tooLarge: () => new Uint8Array((12 << 20) + 1),
		}
		function send(name) { luz.build.do(values[name]()) }`, Limits{},
		namespace("build", plugins.PermBuildPostprocess, func(_ context.Context, args []json.RawMessage) (any, error) { got = args[0]; return nil, nil }))
	all := []byte{0, 1, 254, 255}
	for name, want := range map[string][]byte{"array": all, "part": all[1:3], "buffer": all, "clamped": all, "empty": {}, "gone": {}, "gonePart": {}, "goneBuffer": {},
		"list": nil, "words": nil, "text": nil, "none": nil, "object": nil, "notBase64": nil, "nothing": nil} {
		call(t, r, "send", name)
		if b, ok := DecodeBytes(got); ok != (want != nil) || !bytes.Equal(b, want) {
			t.Errorf("%s: %s = %v, %v", name, got, b, ok)
		}
	}
	// 12 MiB is 16 MiB in base64, and the braces are too much.
	if _, err := r.Call(context.Background(), "send", "large"); err == nil {
		t.Error("12 MiB were sent")
	}
	if _, err := r.Call(context.Background(), "send", "tooLarge"); err == nil || !strings.Contains(err.Error(), errFrameTooLarge.Error()) {
		t.Errorf("too large: %v", err)
	}
}
