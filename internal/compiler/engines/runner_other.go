//go:build !unix && !windows

package engines

import "os/exec"

// processTree on platforms without process groups or job objects (js,
// wasip1, plan9) falls back to exec.Cmd's default: only the direct child is
// killed when the context is done. Luz Writer does not ship on these.
type processTree struct {
	cmd *exec.Cmd
}

func newProcessTree(cmd *exec.Cmd, _ uint64) *processTree { return &processTree{cmd: cmd} }

func (t *processTree) start() error { return t.cmd.Start() }

func (t *processTree) release() {}

func (t *processTree) limitsMemory() bool { return false }

// classifyExit has nothing to add on these platforms.
func classifyExit(err error) error { return err }
