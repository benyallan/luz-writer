//go:build linux

package engines

import "syscall"

// prSetNoNewPrivs is PR_SET_NO_NEW_PRIVS from linux/prctl.h; syscall does
// not define it.
const prSetNoNewPrivs = 38

// setNoNewPrivs sets no_new_privs on the calling thread, which exec keeps:
// the engine and anything it starts can never gain privileges through a
// setuid or file-capability binary (ADR-0002 R-4).
func setNoNewPrivs() error {
	if _, _, errno := syscall.RawSyscall6(syscall.SYS_PRCTL, prSetNoNewPrivs, 1, 0, 0, 0, 0); errno != 0 {
		return errno
	}
	return nil
}
