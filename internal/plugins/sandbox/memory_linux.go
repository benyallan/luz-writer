package sandbox

import (
	"os"
	"strconv"
	"strings"
	"syscall"
)

// limitMemory lets this process use bytes more than it does now. It is RLIMIT_DATA, which counts the
// writable memory: RLIMIT_AS would also count the address space that Go only reserves.
func limitMemory(bytes uint64) error {
	status, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return err
	}
	_, rest, _ := strings.Cut(string(status), "\nVmData:")
	line, _, _ := strings.Cut(rest, "\n")
	now, err := strconv.ParseUint(strings.TrimSpace(strings.TrimSuffix(line, "kB")), 10, 64)
	if err != nil {
		return err
	}
	limit := now<<10 + bytes
	return syscall.Setrlimit(syscall.RLIMIT_DATA, &syscall.Rlimit{Cur: limit, Max: limit})
}
