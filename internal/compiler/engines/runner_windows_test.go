//go:build windows

package engines

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

const (
	commitEnv  = "LUZ_TEST_COMMIT"
	commitSize = 1 << 30
	noMemory   = 0xC0000017 // STATUS_NO_MEMORY
)

// TestCommitHelper is the program of the tests below. It commits commitSize
// bytes, and ends as after an unhandled exception when Windows refuses them.
func TestCommitHelper(t *testing.T) {
	if os.Getenv(commitEnv) != "1" {
		t.Skip("a helper process")
	}
	const memCommitReserve, pageReadWrite = 0x3000, 0x04
	if r, _, _ := modKernel32.NewProc("VirtualAlloc").Call(0, commitSize, memCommitReserve, pageReadWrite); r == 0 {
		os.Exit(noMemory)
	}
}

// runCommitHelper runs the helper with a memory limit. It reports whether
// RunWith called OnNoMemoryLimit, and what was logged.
func runCommitHelper(t *testing.T, limit uint64) (unlimited bool, logged string, err error) {
	t.Helper()
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(old)
	out, stderr, err := ExecRunner{}.RunWith(context.Background(), RunOptions{
		Env:             []string{commitEnv + "=1", "SystemRoot=" + os.Getenv("SystemRoot")},
		Limits:          &Limits{AddressSpace: limit},
		OnNoMemoryLimit: func() { unlimited = true },
	}, os.Args[0], "-test.run=^TestCommitHelper$")
	t.Logf("limit %d: err %v, stdout %q, stderr %q", limit, err, out, stderr)
	return unlimited, buf.String(), err
}

func TestRunWith_JobMemoryLimit(t *testing.T) {
	for _, tc := range []struct {
		name  string
		limit uint64
		crash bool
	}{
		{"over the limit", commitSize, true},
		{"under the limit", 4 * commitSize, false},
		{"no limit", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			unlimited, logged, err := runCommitHelper(t, tc.limit)
			if errors.Is(err, ErrCrashed) != tc.crash || (err != nil) != tc.crash {
				t.Errorf("err = %v, want ErrCrashed: %v", err, tc.crash)
			}
			if unlimited || logged != "" {
				t.Errorf("reported as not limited: %v, log %q", unlimited, logged)
			}
		})
	}
}

// Without a job the program still runs, and the missing limit is reported and logged.
func TestRunWith_NoJobIsReported(t *testing.T) {
	for name, job := range map[string]func(uint64) (syscall.Handle, error){
		"not created":  func(uint64) (syscall.Handle, error) { return 0, errors.New("no job today") },
		"not assigned": func(uint64) (syscall.Handle, error) { return syscall.Handle(0xFFFFFFF0), nil },
	} {
		t.Run(name, func(t *testing.T) {
			old := newJob
			newJob = job
			defer func() { newJob = old }()
			unlimited, logged, err := runCommitHelper(t, commitSize)
			if err != nil || !unlimited || !strings.Contains(logged, "no job object") {
				t.Errorf("err %v, reported %v, log %q", err, unlimited, logged)
			}
		})
	}
}

const exitEnv = "LUZ_TEST_EXIT"

// TestExitHelper is the program of the test below. It ends with the code in exitEnv.
func TestExitHelper(t *testing.T) {
	code, err := strconv.ParseUint(os.Getenv(exitEnv), 0, 32)
	if err != nil {
		t.Skip("a helper process")
	}
	os.Exit(int(code))
}

// A broken installation and Ctrl+C are no crash, which the exporter would take for a lack of memory (LW-350).
func TestRunWith_NotEveryStatusIsACrash(t *testing.T) {
	for code, crash := range map[string]bool{
		"0xC0000135": false, // missing DLL
		"0xC0000139": false, // missing entry point
		"0xC0000142": false, // DLL not initialized
		"0xC000013A": false, // Ctrl+C
		"0xC0000017": true,  // no memory
		"0xC0000005": true,  // access violation
		"0xC00000FD": true,  // stack overflow
		"1":          false,
	} {
		t.Run(code, func(t *testing.T) {
			_, _, err := ExecRunner{}.RunWith(context.Background(), RunOptions{
				Env:    []string{exitEnv + "=" + code, "SystemRoot=" + os.Getenv("SystemRoot")},
				Limits: &Limits{AddressSpace: 4 * commitSize},
			}, os.Args[0], "-test.run=^TestExitHelper$")
			var ee *exec.ExitError
			if !errors.As(err, &ee) || errors.Is(err, ErrCrashed) != crash {
				t.Fatalf("err = %v, want an exit error that is a crash: %v", err, crash)
			}
			var status *StatusError
			if want := !crash && code != "1"; errors.As(err, &status) != want || want && status.NotLoaded != (code != "0xC000013A") {
				t.Errorf("err = %v, status %+v", err, status)
			}
			if code != "1" && !strings.Contains(err.Error(), code) {
				t.Errorf("err = %v does not name the code %s", err, code)
			}
		})
	}
}
