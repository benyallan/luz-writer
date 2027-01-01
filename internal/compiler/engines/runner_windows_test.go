//go:build windows

package engines

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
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
