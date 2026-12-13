//go:build darwin || dragonfly || freebsd || netbsd || openbsd

package exporter

// syscall has no openat on these platforms, and golang.org/x/sys stays an indirect dependency
// (ADR-0002 §10), so the read-back walks its parents with Lstat and relies on os.Root's own
// no-follow parent walk plus openReadBack's same-file check (texrun_openat_unix.go).
func init() { openReadBackNoFollow = lstatWalkOpen }
