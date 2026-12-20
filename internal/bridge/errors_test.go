package bridge_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/benyallan/luz-writer/internal/bridge"
	"github.com/benyallan/luz-writer/internal/exporter"
	"github.com/benyallan/luz-writer/internal/platform/fsutil"
)

// asBridgeError asserts that err is a *BridgeError and returns it.
func asBridgeError(t *testing.T, err error) *bridge.BridgeError {
	t.Helper()
	be, ok := err.(*bridge.BridgeError)
	if !ok {
		t.Fatalf("MapError returned %T (%v), want *bridge.BridgeError", err, err)
	}
	return be
}

func TestErrorCode_ConstantsMatchContract(t *testing.T) {
	t.Parallel()
	cases := []struct {
		got  bridge.ErrorCode
		want string
	}{
		{bridge.ErrProjectNotOpen, "ERR_PROJECT_NOT_OPEN"},
		{bridge.ErrLastNodeProtected, "ERR_LAST_NODE_PROTECTED"},
		{bridge.ErrPathTraversal, "ERR_PATH_TRAVERSAL"},
		{bridge.ErrCyclicDependency, "ERR_CYCLIC_DEPENDENCY"},
		{bridge.ErrPreFlightFailed, "ERR_PREFLIGHT_FAILED"},
		{bridge.ErrEngineNotFound, "ERR_ENGINE_NOT_FOUND"},
		{bridge.ErrPluginSignature, "ERR_PLUGIN_SIGNATURE"},
		{bridge.ErrLicenseRequired, "ERR_LICENSE_REQUIRED"},
		{bridge.ErrPermissionDenied, "ERR_PERMISSION_DENIED"},
		{bridge.ErrValidationFailed, "ERR_VALIDATION_FAILED"},
		{bridge.ErrRevisionConflict, "ERR_REVISION_CONFLICT"},
		{bridge.ErrInternal, "ERR_INTERNAL"},
	}
	if len(cases) != 12 {
		t.Fatalf("contract has 12 codes, table has %d", len(cases))
	}
	for _, c := range cases {
		if string(c.got) != c.want {
			t.Errorf("code = %q, want %q", c.got, c.want)
		}
	}
}

func TestBridgeError_JSONGolden(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		in   bridge.BridgeError
		want string
	}{
		{
			name: "without details omits field",
			in:   bridge.BridgeError{Code: bridge.ErrPathTraversal, Message: "path escapes project"},
			want: `{"code":"ERR_PATH_TRAVERSAL","message":"path escapes project"}`,
		},
		{
			name: "with details",
			in: bridge.BridgeError{
				Code:    bridge.ErrValidationFailed,
				Message: "invalid title",
				Details: map[string]any{"field": "title", "max": 200},
			},
			want: `{"code":"ERR_VALIDATION_FAILED","message":"invalid title","details":{"field":"title","max":200}}`,
		},
		{
			name: "empty message is kept",
			in:   bridge.BridgeError{Code: bridge.ErrInternal},
			want: `{"code":"ERR_INTERNAL","message":""}`,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got, err := json.Marshal(c.in)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != c.want {
				t.Errorf("json =\n%s\nwant\n%s", got, c.want)
			}
			var back bridge.BridgeError
			if err := json.Unmarshal(got, &back); err != nil {
				t.Fatal(err)
			}
			if back.Code != c.in.Code || back.Message != c.in.Message {
				t.Errorf("round trip = %+v, want %+v", back, c.in)
			}
		})
	}
}

func TestBridgeError_ErrorFormat(t *testing.T) {
	t.Parallel()
	e := &bridge.BridgeError{Code: bridge.ErrEngineNotFound, Message: "lualatex not found"}
	if got, want := e.Error(), "ERR_ENGINE_NOT_FOUND: lualatex not found"; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
}

func TestMapError_Nil(t *testing.T) {
	t.Parallel()
	if err := bridge.MapError(nil); err != nil {
		t.Fatalf("MapError(nil) = %#v, want untyped nil", err)
	}
}

func TestMapError_RegisteredSentinelsWrappedWithW(t *testing.T) {
	t.Parallel()
	codes := []bridge.ErrorCode{
		bridge.ErrProjectNotOpen, bridge.ErrLastNodeProtected, bridge.ErrPathTraversal,
		bridge.ErrCyclicDependency, bridge.ErrPreFlightFailed, bridge.ErrEngineNotFound,
		bridge.ErrPluginSignature, bridge.ErrLicenseRequired, bridge.ErrPermissionDenied,
		bridge.ErrValidationFailed,
	}
	for _, code := range codes {
		t.Run(string(code), func(t *testing.T) {
			t.Parallel()
			sentinel := errors.New("sentinel for " + string(code))
			bridge.Register(sentinel, code)

			for name, err := range map[string]error{
				"bare":         sentinel,
				"wrapped once": fmt.Errorf("op: %w", sentinel),
				"wrapped twice": fmt.Errorf("outer: %w",
					fmt.Errorf("inner: %w", sentinel)),
				"joined": errors.Join(errors.New("other"), sentinel),
			} {
				be := asBridgeError(t, bridge.MapError(err))
				if be.Code != code {
					t.Errorf("%s: code = %q, want %q", name, be.Code, code)
				}
				if !strings.Contains(be.Message, "sentinel for") {
					t.Errorf("%s: message %q lost the domain text", name, be.Message)
				}
				if be.Details != nil {
					t.Errorf("%s: details = %v, want nil", name, be.Details)
				}
			}
		})
	}
}

type customErr struct{ field string }

func (e customErr) Error() string { return "custom " + e.field }

func TestMapError_CustomTypeSentinel(t *testing.T) {
	t.Parallel()
	sentinel := customErr{field: "x-lw060"}
	bridge.Register(sentinel, bridge.ErrValidationFailed)
	be := asBridgeError(t, bridge.MapError(fmt.Errorf("save: %w", customErr{field: "x-lw060"})))
	if be.Code != bridge.ErrValidationFailed {
		t.Errorf("code = %q, want %q", be.Code, bridge.ErrValidationFailed)
	}
}

type sliceErr []string

func (e sliceErr) Error() string { return strings.Join(e, ",") }

func TestRegister_NonComparableSentinelDoesNotPanic(t *testing.T) {
	t.Parallel()
	s := sliceErr{"a"}
	bridge.Register(s, bridge.ErrValidationFailed)
	bridge.Register(sliceErr{"b"}, bridge.ErrValidationFailed)
	// A non-comparable error is matched only by an Is method; this one has none, so it is unmapped.
	be := asBridgeError(t, bridge.MapError(s))
	if be.Code != bridge.ErrInternal {
		t.Errorf("code = %q, want %q", be.Code, bridge.ErrInternal)
	}
}

func TestRegister_ReRegisterReplacesCode(t *testing.T) {
	t.Parallel()
	sentinel := errors.New("re-registered")
	bridge.Register(sentinel, bridge.ErrPermissionDenied)
	bridge.Register(sentinel, bridge.ErrLicenseRequired)
	be := asBridgeError(t, bridge.MapError(sentinel))
	if be.Code != bridge.ErrLicenseRequired {
		t.Errorf("code = %q, want %q", be.Code, bridge.ErrLicenseRequired)
	}
}

func TestRegister_IgnoresNilAndUnknownCodes(t *testing.T) {
	t.Parallel()
	bridge.Register(nil, bridge.ErrValidationFailed) // must not panic
	sentinel := errors.New("unknown code")
	bridge.Register(sentinel, bridge.ErrorCode("ERR_NOT_IN_CONTRACT"))
	be := asBridgeError(t, bridge.MapError(sentinel))
	if be.Code != bridge.ErrInternal {
		t.Errorf("code = %q, want %q", be.Code, bridge.ErrInternal)
	}
}

func TestMapError_BridgeErrorPassthrough(t *testing.T) {
	t.Parallel()
	orig := &bridge.BridgeError{
		Code:    bridge.ErrPreFlightFailed,
		Message: "2 blocking diagnostics",
		Details: []string{"PF-LNK-007"},
	}
	if got := bridge.MapError(orig); got != orig {
		t.Errorf("direct: MapError returned %v, want the same pointer", got)
	}
	if got := bridge.MapError(fmt.Errorf("export: %w", orig)); got != orig {
		t.Errorf("wrapped: MapError returned %v, want the inner *BridgeError", got)
	}
	if orig.Message != "2 blocking diagnostics" || orig.Code != bridge.ErrPreFlightFailed {
		t.Errorf("passthrough mutated the error: %+v", orig)
	}
}

func TestMapError_UnmappedIsInternalAndGeneric(t *testing.T) {
	t.Parallel()
	cause := errors.New("open /home/someone/secret/project.luz.json: disk on fire")
	for name, err := range map[string]error{
		"bare":    cause,
		"wrapped": fmt.Errorf("load: %w", cause),
	} {
		be := asBridgeError(t, bridge.MapError(err))
		if be.Code != bridge.ErrInternal {
			t.Errorf("%s: code = %q, want ERR_INTERNAL", name, be.Code)
		}
		if strings.Contains(be.Message, "disk on fire") || strings.Contains(be.Message, "/") {
			t.Errorf("%s: ERR_INTERNAL message leaks the cause: %q", name, be.Message)
		}
		if be.Message == "" {
			t.Errorf("%s: ERR_INTERNAL message is empty", name)
		}
	}
}

func TestMapError_RegisteredAsInternalIsGeneric(t *testing.T) {
	t.Parallel()
	sentinel := errors.New("explicitly internal: /var/lib/x")
	bridge.Register(sentinel, bridge.ErrInternal)
	be := asBridgeError(t, bridge.MapError(sentinel))
	if be.Code != bridge.ErrInternal || strings.Contains(be.Message, "explicitly") {
		t.Errorf("got %+v, want generic ERR_INTERNAL", be)
	}
}

// The following tests mutate process-wide state (HOME, project root, slog default), so they
// do not run in parallel; Go runs them before resuming parallel tests.

func TestMapError_InternalCauseLoggedGoSide(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	be := asBridgeError(t, bridge.MapError(errors.New("unique-cause-lw060")))
	if be.Code != bridge.ErrInternal {
		t.Fatalf("code = %q, want ERR_INTERNAL", be.Code)
	}
	if !strings.Contains(buf.String(), "unique-cause-lw060") {
		t.Errorf("cause not logged Go-side; log = %q", buf.String())
	}
}

func TestMapError_RedactsHomeAndProjectRoot(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home", "writer")
	root := filepath.Join(home, "Books", "My Novel")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home) // os.UserHomeDir on Windows
	bridge.SetProjectRoot(root)
	t.Cleanup(func() { bridge.SetProjectRoot("") })

	sentinel := errors.New("path rejected")
	bridge.Register(sentinel, bridge.ErrPathTraversal)

	cases := []struct {
		name    string
		msg     string
		want    string
		leaking []string
	}{
		{
			name:    "project root",
			msg:     "read " + filepath.Join(root, "nodes", "A.ast.json"),
			want:    "read <project>" + string(filepath.Separator) + filepath.Join("nodes", "A.ast.json") + ": path rejected",
			leaking: []string{root, home},
		},
		{
			name:    "project root itself",
			msg:     "open " + root,
			want:    "open <project>: path rejected",
			leaking: []string{root},
		},
		{
			name:    "home dir outside project",
			msg:     "read " + filepath.Join(home, ".config", "luz"),
			want:    "read ~" + string(filepath.Separator) + filepath.Join(".config", "luz") + ": path rejected",
			leaking: []string{home},
		},
		{
			name:    "home prefix of a sibling dir is not a match but still absolute",
			msg:     "read " + home + "-other/file",
			want:    "read <path>: path rejected",
			leaking: []string{home},
		},
		{
			name:    "other absolute unix path",
			msg:     `stat "/etc/passwd"`,
			want:    `stat "<path>": path rejected`,
			leaking: []string{"/etc/passwd"},
		},
		{
			name:    "windows absolute path",
			msg:     `open C:\Users\writer\book.tex`,
			want:    `open <path>: path rejected`,
			leaking: []string{`C:\Users`},
		},
		{
			name:    "stack trace lines dropped",
			msg:     "boom\ngoroutine 1 [running]:\nmain.(*App).run(0x1, {0x2, 0x3})\n\t/src/My Luz/main.go:12 +0x1d\ncreated by main.main in goroutine 1\n\tgithub.com/x/y.go:9 +0x1d\nend",
			want:    "boom; end: path rejected",
			leaking: []string{"goroutine", "main", "0x"},
		},
		{
			name: "text that only looks like a trace is kept",
			msg:  "see x.go:12\n  indented text\n\tsee y.go:3 first\nf.Close()\npanic: button",
			want: "see x.go:12;   indented text; \tsee y.go:3 first; f.Close(); panic: button: path rejected",
		},
		{
			name:    "bare path with spaces",
			msg:     "open /mnt/My Drive/secret/book.json",
			want:    "open <path>: path rejected",
			leaking: []string{"Drive", "secret", "book"},
		},
		{
			name:    "bare path whose file name has spaces",
			msg:     "open /mnt/x/My Secret Book.json",
			want:    "open <path>: path rejected",
			leaking: []string{"Secret", "Book"},
		},
		{
			name:    "bare path with parentheses, brackets and commas",
			msg:     "open /mnt/(old) a, b [x]/secret (1).json",
			want:    "open <path>: path rejected",
			leaking: []string{"old", "secret", "(1)", "[x]"},
		},
		{
			name:    "path whose first segment starts with a parenthesis",
			msg:     "open /(old)/secret.json",
			want:    "open <path>: path rejected",
			leaking: []string{"old", "secret"},
		},
		{
			name:    "bare path with a colon or a quote inside",
			msg:     "open /mnt/a:b/Bob's \"x\"/secret.json",
			want:    "open <path>: path rejected",
			leaking: []string{"a:b", "Bob", "secret"},
		},
		{
			name:    "windows and UNC paths with spaces",
			msg:     `copy C:\My Docs\secret a.tex: to \\nas\My Share\b c.tex`,
			want:    `copy <path>: to <path>: path rejected`,
			leaking: []string{"Docs", "secret", "Share", "c.tex"},
		},
		{
			name:    "line number after a path is kept",
			msg:     "/mnt/My Drive/main.tex:12: undefined",
			want:    "<path>:12: undefined: path rejected",
			leaking: []string{"Drive"},
		},
		{
			name:    "quoted path ends at its closing quote",
			msg:     `stat "/mnt/a: b/\"x\" (1)/c" and '/mnt/Bob's d/e' failed`,
			want:    `stat "<path>" and '<path>' failed: path rejected`,
			leaking: []string{"a: b", "Bob", "d/e", "(1)"},
		},
		{
			name:    "quoted windows path ending with an escaped backslash",
			msg:     `stat "C:\\My Docs\\" failed`,
			want:    `stat "<path>" failed: path rejected`,
			leaking: []string{"Docs"},
		},
		{
			name:    "unclosed quote redacts to the separator",
			msg:     `stat "/mnt/My Drive/x`,
			want:    `stat "<path>: path rejected`,
			leaking: []string{"Drive"},
		},
		{
			name:    "bracketed path ends at its closing bracket",
			msg:     "missing (/mnt/My (old) Drive/x) and [/mnt/a [b]/c] here",
			want:    "missing (<path>) and [<path>] here: path rejected",
			leaking: []string{"old", "Drive", "a [b]"},
		},
		{
			name:    "first segment starting with a backtick",
			msg:     "open /`a/secret: or C:\\`a\\secret",
			want:    "open <path>: or <path>: path rejected",
			leaking: []string{"secret"},
		},
		{
			name:    "a colon and digits inside a name do not end the path",
			msg:     "open /mnt/a:12b/secret",
			want:    "open <path>: path rejected",
			leaking: []string{"secret"},
		},
		{
			name:    "apostrophe before an accented letter does not close the quote",
			msg:     "open '/mnt/l'été/secret' now",
			want:    "open '<path>' now: path rejected",
			leaking: []string{"secret"},
		},
		{
			name:    "unclosed bracket before closed ones",
			msg:     `a (/b c: d (/e f) g [/h i] m`,
			want:    `a (<path>: d (<path>) g [<path>] m: path rejected`,
			leaking: []string{"b c", "e f", "h i"},
		},
		{
			name:    "other stack frame shapes",
			msg:     "boom\ngoroutine 1 gp=0xc000002380 m=0 mp=0x5a3c40 [running]:\npanic({0x7a43e0?, 0x84fa20?})\n\t/usr/lib/go/panic.go:1 +0x1\nmain.(*T).M(0x1)\n\t<autogenerated>:1 +0x1\nruntime.goexit({})\n\t/usr/lib/go/asm_amd64.s:1700 +0x1\nend",
			want:    "boom; end: path rejected",
			leaking: []string{"0x", "gp=", "autogenerated", "goexit"},
		},
		{
			name:    "joined messages are redacted separately",
			msg:     "open /mnt/a b/c\nlater text",
			want:    "open <path>; later text: path rejected",
			leaking: []string{"b/c"},
		},
		{
			name: "joined errors keep every line",
			msg:  "first\nsecond",
			want: "first; second: path rejected",
		},
		{
			name: "relative paths and ratios kept",
			msg:  "nodes/A.ast.json at 1/2",
			want: "nodes/A.ast.json at 1/2: path rejected",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			be := asBridgeError(t, bridge.MapError(fmt.Errorf("%s: %w", c.msg, sentinel)))
			if be.Code != bridge.ErrPathTraversal {
				t.Fatalf("code = %q, want ERR_PATH_TRAVERSAL", be.Code)
			}
			if be.Message != c.want {
				t.Errorf("message = %q, want %q", be.Message, c.want)
			}
			for _, l := range c.leaking {
				if strings.Contains(be.Message, l) || strings.Contains(be.Error(), l) {
					t.Errorf("message %q leaks %q", be.Message, l)
				}
			}
		})
	}

	bridge.SetProjectRoot("")
	be := asBridgeError(t, bridge.MapError(fmt.Errorf("read %s: %w", root, sentinel)))
	if strings.Contains(be.Message, home) {
		t.Errorf("after clearing project root, home still leaks: %q", be.Message)
	}
}

// LW-113: a message that is only a stack trace, or blank, becomes the code's generic message.
func TestMapError_NeverEmpty(t *testing.T) {
	codes := []bridge.ErrorCode{bridge.ErrProjectNotOpen, bridge.ErrLastNodeProtected, bridge.ErrPathTraversal,
		bridge.ErrCyclicDependency, bridge.ErrPreFlightFailed, bridge.ErrEngineNotFound, bridge.ErrPluginSignature,
		bridge.ErrLicenseRequired, bridge.ErrPermissionDenied, bridge.ErrValidationFailed, bridge.ErrRevisionConflict}
	seen := map[string]bool{}
	for _, code := range codes {
		for _, text := range []string{"", " \n\t", "goroutine 1 [running]:\nmain.main()\n\t/src/main.go:12 +0x1d"} {
			sentinel := errors.New(text)
			bridge.Register(sentinel, code)
			be := asBridgeError(t, bridge.MapError(sentinel))
			if be.Code != code || strings.TrimSpace(be.Message) == "" || strings.Contains(be.Message, "main") {
				t.Errorf("MapError(%q) = %+v, want code %s with a generic message", text, be, code)
			}
			seen[be.Message] = true
		}
	}
	if len(seen) != len(codes) {
		t.Errorf("%d generic messages for %d codes: %v", len(seen), len(codes), seen)
	}
}

// LW-113: nothing of a real stack trace crosses the bridge.
func TestMapError_RealStackTrace(t *testing.T) {
	sentinel := errors.New("rejected")
	bridge.Register(sentinel, bridge.ErrValidationFailed)
	var stack string
	func() {
		defer func() {
			if recover() != nil {
				stack = string(debug.Stack())
			}
		}()
		var m map[string]int
		m["x"] = 1
	}()
	if !strings.Contains(stack, "panic(") {
		t.Fatalf("no panic frame in the trace:\n%s", stack)
	}
	be := asBridgeError(t, bridge.MapError(fmt.Errorf("boom\n%s\nend: %w", stack, sentinel)))
	if want := "boom; end: rejected"; be.Message != want {
		t.Errorf("message = %q, want %q", be.Message, want)
	}
}

// LW-113: many unclosed quotes or brackets cost linear time. Bare paths are the linear baseline,
// measured in the same run; the quadratic version took about 80 times as long at this size.
func TestMapError_HostileMessageIsLinear(t *testing.T) {
	sentinel := errors.New("rejected")
	bridge.Register(sentinel, bridge.ErrValidationFailed)
	run := func(unit string) time.Duration {
		err := fmt.Errorf("%s: %w", strings.Repeat(unit, 400_000/len(unit)), sentinel)
		start := time.Now()
		be := asBridgeError(t, bridge.MapError(err))
		d := time.Since(start)
		if strings.Contains(be.Message, "/a") {
			t.Errorf("%q repeated: path leaked", unit)
		}
		return d
	}
	limit := 15 * max(run("/a: "), 20*time.Millisecond)
	for _, unit := range []string{"(/a: ", "[/a: ", `"C:/a: `, "'C:/a: "} {
		if d := run(unit); d > limit {
			t.Errorf("%q repeated: %v, over the limit %v", unit, d, limit)
		}
	}
}

func TestRegisterAndMapError_Concurrent(t *testing.T) {
	const workers = 50
	codes := []bridge.ErrorCode{bridge.ErrPermissionDenied, bridge.ErrValidationFailed, bridge.ErrEngineNotFound}
	sentinels := make([]error, workers)
	for i := range sentinels {
		sentinels[i] = fmt.Errorf("concurrent sentinel %d", i)
	}

	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(3)
		go func(i int) { // writer
			defer wg.Done()
			bridge.Register(sentinels[i], codes[i%len(codes)])
		}(i)
		go func(i int) { // reader
			defer wg.Done()
			_ = bridge.MapError(fmt.Errorf("op: %w", sentinels[(i+1)%workers]))
		}(i)
		go func(i int) { // redaction root churn
			defer wg.Done()
			bridge.SetProjectRoot(fmt.Sprintf("/tmp/lw060/%d", i))
		}(i)
	}
	wg.Wait()
	bridge.SetProjectRoot("")

	for i, s := range sentinels {
		be := asBridgeError(t, bridge.MapError(fmt.Errorf("op: %w", s)))
		if want := codes[i%len(codes)]; be.Code != want {
			t.Errorf("sentinel %d: code = %q, want %q", i, be.Code, want)
		}
	}
}

// LW-133: the export profile validation sentinels map to ERR_VALIDATION_FAILED through MapError
// (bare or wrapped), and a path traversal keeps ERR_PATH_TRAVERSAL even inside an outputPattern
// error. The export bridge registers them when it is constructed.
func TestMapError_ExportValidationSentinels(t *testing.T) {
	t.Parallel()
	bridge.NewExportBridge(bridge.ExportDeps{})
	for _, sentinel := range []error{
		exporter.ErrInvalidProfile, exporter.ErrUnknownToken,
		exporter.ErrMissingNodeSlugToken, exporter.ErrInvalidOutputPattern,
	} {
		for name, err := range map[string]error{
			"bare":    sentinel,
			"wrapped": fmt.Errorf("export profile p1: outputPattern: %w", sentinel),
			"twice":   fmt.Errorf("batch: %w", fmt.Errorf("%w: detail", sentinel)),
		} {
			be := asBridgeError(t, bridge.MapError(err))
			if be.Code != bridge.ErrValidationFailed {
				t.Errorf("%v (%s): code = %q, want ERR_VALIDATION_FAILED", sentinel, name, be.Code)
			}
			if !strings.Contains(be.Message, sentinel.Error()) {
				t.Errorf("%v (%s): message %q lost the domain text", sentinel, name, be.Message)
			}
		}
	}
	traversal := fmt.Errorf(`exporter: outputPattern "../x.pdf": %w`, fsutil.ErrPathTraversal)
	if be := asBridgeError(t, bridge.MapError(traversal)); be.Code != bridge.ErrPathTraversal {
		t.Errorf("outputPattern traversal: code = %q, want ERR_PATH_TRAVERSAL", be.Code)
	}
}
