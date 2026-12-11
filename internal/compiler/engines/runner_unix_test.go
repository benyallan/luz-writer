//go:build unix

package engines

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// forkScript makes /bin/sh start a long sleeper in the background, write the
// sleeper's pid to the file named by $1, and then wait (or exit, with
// "exit"). The sleeper is a grandchild of ExecRunner.Run.
const (
	forkAndWait = `sleep 100 >/dev/null 2>&1 & echo $! > "$1"; wait`
	forkAndExit = `sleep 100 >/dev/null 2>&1 & echo $! > "$1"`
)

func runFork(t *testing.T, ctx context.Context, script string) (pidFile string, err error) {
	t.Helper()
	pidFile = filepath.Join(t.TempDir(), "grandchild.pid")
	_, _, err = ExecRunner{}.Run(ctx, "", "/bin/sh", "-c", script, "sh", pidFile)
	return pidFile, err
}

// readPID waits up to d for the script to have written the grandchild pid.
func readPID(t *testing.T, path string, d time.Duration) int {
	t.Helper()
	deadline := time.Now().Add(d)
	for {
		b, err := os.ReadFile(path)
		if err == nil && bytes.HasSuffix(b, []byte("\n")) {
			pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
			if err != nil {
				t.Fatalf("grandchild pid file %q: %v", b, err)
			}
			return pid
		}
		if time.Now().After(deadline) {
			t.Fatalf("grandchild pid not written to %s within %v", path, d)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// alive reports whether pid is a running process. A zombie (already dead,
// waiting for its new parent to reap it) counts as gone.
func alive(pid int) bool {
	if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
		return false
	}
	if stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat"); err == nil {
		// Field 3, after the parenthesised command name, is the state.
		if i := bytes.LastIndexByte(stat, ')'); i >= 0 && i+2 < len(stat) && stat[i+2] == 'Z' {
			return false
		}
	}
	return true
}

// assertGone fails unless pid disappears within a few seconds. Killing is
// asynchronous, so poll instead of checking once; on failure kill the
// survivor so the test run does not leak it.
func assertGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for alive(pid) {
		if time.Now().After(deadline) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("grandchild pid %d survived", pid)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestExecRunner_TimeoutKillsGrandchildren(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	start := time.Now()
	pidFile, err := runFork(t, ctx, forkAndWait)
	if err == nil {
		t.Fatal("Run returned nil error after the timeout")
	}
	pid := readPID(t, pidFile, 0)
	assertGone(t, pid)
	// The whole group dies at once, so Run should not need WaitDelay to
	// give up on pipes held by the grandchild.
	if el := time.Since(start); el > 2*time.Second+900*time.Millisecond {
		t.Errorf("Run took %v, want it to return soon after the 2s timeout", el)
	}
}

func TestExecRunner_CancelKillsGrandchildren(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pidFile := filepath.Join(t.TempDir(), "grandchild.pid")
	done := make(chan error, 1)
	go func() {
		_, _, err := ExecRunner{}.Run(ctx, "", "/bin/sh", "-c", forkAndWait, "sh", pidFile)
		done <- err
	}()
	// Cancel only once the grandchild exists, so the test is not timing
	// dependent.
	pid := readPID(t, pidFile, 10*time.Second)
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Error("Run returned nil error after cancel")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	assertGone(t, pid)
}

func TestExecRunner_NormalExitKillsLeftoverGrandchildren(t *testing.T) {
	pidFile, err := runFork(t, context.Background(), forkAndExit)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	assertGone(t, readPID(t, pidFile, 0))
}

// TestRunWith_EnvIsExplicit checks ADR-0002 R-2: RunWith never inherits the
// parent environment, and an empty Env gives the program an empty one.
func TestRunWith_EnvIsExplicit(t *testing.T) {
	withoutSandbox(t) // no build dir; the sandboxed path is in landlock_linux_test.go
	t.Setenv("TEXMFOUTPUT", "/tmp/should-not-leak")
	t.Setenv("TEXINPUTS", "/tmp/should-not-leak:")
	for _, limits := range []*Limits{nil, {}} {
		for _, tc := range []struct {
			env  []string
			want string
		}{
			{nil, ""},
			{[]string{}, ""},
			{[]string{"A=1", "B=two words"}, "A=1\nB=two words\n"},
		} {
			out, _, err := ExecRunner{}.RunWith(context.Background(),
				RunOptions{Env: tc.env, Limits: limits}, "/usr/bin/env")
			if err != nil {
				t.Fatalf("RunWith(env %q, trampoline %v): %v", tc.env, limits != nil, err)
			}
			if string(out) != tc.want {
				t.Errorf("RunWith(env %q, trampoline %v): child env %q, want %q", tc.env, limits != nil, out, tc.want)
			}
		}
	}
}
