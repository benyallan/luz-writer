//go:build unix

package engines

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

// withoutSandbox makes RunWith apply no OS sandbox until the test ends.
// The tests that use it check the trampoline's limits, argv and errors with
// programs that need more than a TeX run is granted (/proc, /dev/zero, no
// build dir); landlock_linux_test.go covers the sandbox itself.
func withoutSandbox(t *testing.T) {
	t.Helper()
	old := planSandbox
	planSandbox = func(*exec.Cmd) (sandboxPlan, error) { return sandboxPlan{}, nil }
	t.Cleanup(func() { planSandbox = old })
}

func TestTrampoline_SpecRoundTrip(t *testing.T) {
	in := trampolineSpec{
		limits: Limits{AddressSpace: 4 << 30, FileSize: 1 << 30},
		path:   "/usr/bin/lualatex",
		argv:   []string{"/usr/bin/lualatex", "-no-shell-escape", "main.tex", ""},
		env:    []string{"openout_any=p", "PATH=/usr/bin"},
		sandbox: sandboxPlan{required: SandboxLevelLandlockFSNet,
			grants: []string{"x/usr/bin", "r/etc/fonts", "w/tmp/build"}},
	}
	raw := encodeSpec(in)
	out, err := decodeSpec(raw)
	if err != nil {
		t.Fatalf("decodeSpec: %v", err)
	}
	if !reflect.DeepEqual(in, out) {
		t.Fatalf("round trip: got %+v, want %+v", out, in)
	}
	// Every truncation, and any trailing byte, is refused without panicking.
	for n := range len(raw) {
		if _, err := decodeSpec(raw[:n]); !errors.Is(err, errBadSpec) {
			t.Fatalf("decodeSpec of %d/%d bytes: err = %v, want errBadSpec", n, len(raw), err)
		}
	}
	if _, err := decodeSpec(append(bytes.Clone(raw), 0)); !errors.Is(err, errBadSpec) {
		t.Fatalf("trailing byte accepted: %v", err)
	}
	bad := bytes.Clone(raw)
	bad[0] = 'X'
	if _, err := decodeSpec(bad); !errors.Is(err, errBadSpec) {
		t.Fatalf("wrong marker accepted: %v", err)
	}
	// An empty env decodes as an empty, non-nil slice.
	in.env = nil
	out, err = decodeSpec(encodeSpec(in))
	if err != nil || out.env == nil || len(out.env) != 0 {
		t.Fatalf("empty env: got %#v, %v", out.env, err)
	}
}

// startTrampolineDirectly starts the test binary as the trampoline without
// RunWith, with extra as fds 3 and up.
func startTrampolineDirectly(t *testing.T, extra ...*os.File) (exitCode int, stderr string) {
	t.Helper()
	cmd := exec.Command(os.Args[0], TrampolineArg)
	cmd.Env = []string{}
	cmd.ExtraFiles = extra
	var errBuf bytes.Buffer
	cmd.Stderr = &errBuf
	err := cmd.Run()
	var ee *exec.ExitError
	if err != nil && !errors.As(err, &ee) {
		t.Fatalf("start: %v", err)
	}
	return cmd.ProcessState.ExitCode(), errBuf.String()
}

func TestTrampoline_RefusesDirectInvocation(t *testing.T) {
	code, stderr := startTrampolineDirectly(t)
	if code != trampolineRefused || !strings.Contains(stderr, "cannot be run directly") {
		t.Fatalf("exit %d, stderr %q; want %d and a refusal", code, stderr, trampolineRefused)
	}
}

func TestTrampoline_RefusesWrongMarker(t *testing.T) {
	specR, specW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	statusR, statusW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer statusR.Close()
	go func() {
		_, _ = specW.Write([]byte("not a spec, just bytes"))
		_ = specW.Close()
	}()
	code, stderr := startTrampolineDirectly(t, specR, statusW)
	_ = specR.Close()
	_ = statusW.Close()
	if code != trampolineRefused || !strings.Contains(stderr, "cannot be run directly") {
		t.Fatalf("exit %d, stderr %q; want %d and a refusal", code, stderr, trampolineRefused)
	}
}

func TestTrampoline_RefusesRegularFileAsSpec(t *testing.T) {
	// A valid spec in a regular file, not a pipe, is refused too.
	p := filepath.Join(t.TempDir(), "spec")
	spec := encodeSpec(trampolineSpec{path: "/bin/sh", argv: []string{"/bin/sh"}})
	if err := os.WriteFile(p, spec, 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	statusR, statusW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer statusR.Close()
	code, _ := startTrampolineDirectly(t, f, statusW)
	_ = statusW.Close()
	if code != trampolineRefused {
		t.Fatalf("exit %d, want %d", code, trampolineRefused)
	}
}

func TestRunWith_TrampolineAppliesLimitsAndNoNewPrivs(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads /proc")
	}
	withoutSandbox(t)
	limits := Limits{AddressSpace: 3 << 30, FileSize: 5 << 20}
	out, stderr, err := ExecRunner{}.RunWith(context.Background(),
		RunOptions{Dir: t.TempDir(), Limits: &limits},
		"/bin/cat", "/proc/self/limits", "/proc/self/status")
	if err != nil {
		t.Fatalf("RunWith: %v (stderr %q)", err, stderr)
	}
	text := string(out)
	for _, want := range []string{
		"Max file size             5242880              5242880              bytes",
		"Max address space         3221225472           3221225472           bytes",
		"NoNewPrivs:\t1",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("child state lacks %q:\n%s", want, text)
		}
	}
}

func TestRunWith_TrampolineKeepsArgv0AndEnv(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads /proc")
	}
	withoutSandbox(t)
	t.Setenv("TEXMFOUTPUT", "/should/not/leak")
	out, _, err := ExecRunner{}.RunWith(context.Background(),
		RunOptions{Env: []string{"A=1", "openout_any=p"}, Limits: &Limits{}},
		"/bin/sh", "-c", `/usr/bin/env; /bin/cat /proc/$$/cmdline`)
	if err != nil {
		t.Fatalf("RunWith: %v", err)
	}
	// /usr/bin/env prints the environment sh received (sh may add PWD).
	got := string(out)
	if !strings.Contains(got, "A=1\nopenout_any=p\n") || strings.Contains(got, "TEXMFOUTPUT") {
		t.Fatalf("environment not passed exactly: %q", got)
	}
	// TeX picks its format from argv[0], so the engine must see the name
	// it was asked to run, not the trampoline's.
	if !strings.Contains(got, "/bin/sh\x00-c\x00") {
		t.Fatalf("argv not preserved: %q", got)
	}
}

func TestRunWith_FileSizeLimitIsReported(t *testing.T) {
	withoutSandbox(t)
	dir := t.TempDir()
	limits := Limits{FileSize: 1 << 20}
	_, _, err := ExecRunner{}.RunWith(context.Background(),
		RunOptions{Dir: dir, Limits: &limits},
		"/bin/sh", "-c", "exec /usr/bin/head -c 3000000 /dev/zero > big")
	if !errors.Is(err, ErrFileSizeLimit) {
		t.Fatalf("err = %v, want ErrFileSizeLimit", err)
	}
	st, err := os.Stat(filepath.Join(dir, "big"))
	if err != nil {
		t.Fatal(err)
	}
	if st.Size() != 1<<20 {
		t.Fatalf("big is %d bytes, want exactly the 1 MiB limit", st.Size())
	}
}

func TestRunWith_TrampolineExecFailureIsReported(t *testing.T) {
	withoutSandbox(t)
	_, _, err := ExecRunner{}.RunWith(context.Background(),
		RunOptions{Limits: &Limits{}}, "/nonexistent/luz-engine")
	if !errors.Is(err, ErrTrampoline) || !strings.Contains(err.Error(), "exec /nonexistent/luz-engine") {
		t.Fatalf("err = %v, want ErrTrampoline naming the exec", err)
	}
}

func TestRunWith_TrampolineHonoursContext(t *testing.T) {
	withoutSandbox(t)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, _, err := ExecRunner{}.RunWith(ctx, RunOptions{Limits: &Limits{}}, "/bin/sleep", "100")
	if err == nil {
		t.Fatal("RunWith returned nil after the deadline")
	}
	if el := time.Since(start); el > 5*time.Second {
		t.Fatalf("RunWith took %v after the deadline", el)
	}
}
