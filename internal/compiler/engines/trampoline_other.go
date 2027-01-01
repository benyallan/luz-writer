//go:build !unix

package engines

import (
	"errors"
	"os"
	"os/exec"
)

// TrampolineSupported reports whether RunWith can apply all Limits on this
// platform. There is no exec on Windows, so the trampoline does not exist
// there and RunWith runs the program directly; the Job Object of
// runner_windows.go bounds the process tree and its memory (ADR-0002 §5).
func TrampolineSupported() bool { return false }

// RunTrampolineIfRequested refuses and exits when the process was started
// with TrampolineArg, which only the Unix trampoline understands. Otherwise
// it returns at once.
func RunTrampolineIfRequested() {
	if len(os.Args) < 2 || os.Args[1] != TrampolineArg {
		return
	}
	_, _ = os.Stderr.WriteString(TrampolineArg + " is internal to Luz Writer and cannot be run directly\n")
	os.Exit(2)
}

// trampolineRun is never created on this platform.
type trampolineRun struct{}

func newTrampolineRun(*exec.Cmd, Limits, string) (*trampolineRun, error) {
	return nil, errors.New("engines: trampoline not supported")
}

func (*trampolineRun) started()    {}
func (*trampolineRun) wait() error { return nil }
func (*trampolineRun) close()      {}

func (*trampolineRun) reachedLevel() string { return "" }
