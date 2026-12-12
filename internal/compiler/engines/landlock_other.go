//go:build !linux

package engines

import "os/exec"

// Outside Linux there is no OS sandbox yet (ADR-0002 §7: macOS and Windows
// are follow-up cards). Runs are at SandboxLevelNone, and ruling 1 (the
// per-project trust confirmation) applies to custom TeX.

// sandboxPlan is what the parent tells the trampoline about the OS sandbox
// of one run. Outside Linux it is always empty.
type sandboxPlan struct {
	required string
	grants   []string
}

// sandboxLevel is the level a trampoline run reaches on this platform. It is
// a variable, as on Linux, so that tests can replace it.
var sandboxLevel = func() string { return SandboxLevelNone }

// SandboxLevelFor reports the level a RunWith with Limits of engine
// reaches: always SandboxLevelNone here, the level the trampoline reports.
func SandboxLevelFor(engine, buildDir string, env []string) string { return SandboxLevelNone }

// planSandbox returns an empty plan: no sandbox is applied.
var planSandbox = func(*exec.Cmd) (sandboxPlan, error) { return sandboxPlan{}, nil }

// applySandbox applies nothing.
func applySandbox(sandboxPlan) (level string, abi int, err error) {
	return SandboxLevelNone, 0, nil
}
