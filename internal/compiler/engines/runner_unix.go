//go:build unix

package engines

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
)

// processTree puts the program in a new process group whose id is the
// program's pid. Every descendant inherits that group unless it creates its
// own (setsid or setpgid), so one kill(-pgid) reaches the whole tree.
type processTree struct {
	cmd *exec.Cmd
}

// newProcessTree configures cmd to start as a process-group leader and to
// kill its whole group, instead of only itself, when its context is done. The
// trampoline applies the memory limit.
func newProcessTree(cmd *exec.Cmd, _ uint64) *processTree {
	t := &processTree{cmd: cmd}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	cmd.Cancel = t.kill
	return t
}

func (t *processTree) start() error { return t.cmd.Start() }

// limitsMemory is always true: the trampoline refuses a run whose limits it
// cannot apply.
func (t *processTree) limitsMemory() bool { return true }

// kill sends SIGKILL to the program's process group. ESRCH means the group
// is already empty, which exec.Cmd expects as os.ErrProcessDone.
func (t *processTree) kill() error {
	err := syscall.Kill(-t.cmd.Process.Pid, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		return os.ErrProcessDone
	}
	return err
}

// release kills whatever is left in the group after Wait returned, such as
// a background child of a program that exited normally. The group id stays
// reserved while any member is alive, so this cannot reach an unrelated
// group unless the group emptied and its id was reused in between, which
// the kernel's pid allocation makes vanishingly unlikely in that window.
func (t *processTree) release() {
	if t.cmd.Process == nil {
		return
	}
	_ = t.kill()
}

// classifyExit wraps err with ErrFileSizeLimit or ErrCrashed when the
// program was killed by SIGXFSZ or by a crash signal.
func classifyExit(err error) error {
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		return err
	}
	ws, ok := ee.Sys().(syscall.WaitStatus)
	if !ok || !ws.Signaled() {
		return err
	}
	switch ws.Signal() {
	case syscall.SIGXFSZ:
		return fmt.Errorf("%w: %w", ErrFileSizeLimit, err)
	case syscall.SIGSEGV, syscall.SIGBUS, syscall.SIGABRT:
		return fmt.Errorf("%w (%v): %w", ErrCrashed, ws.Signal(), err)
	}
	return err
}
