//go:build unix && !linux

package engines

// setNoNewPrivs is a no-op where the kernel has no no_new_privs (macOS and
// the BSDs). The rlimits still apply.
func setNoNewPrivs() error { return nil }
