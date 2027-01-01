//go:build !linux && !windows

package sandbox

// limitMemory does nothing: macOS has no such limit for a process (ADR-0002 §5). A script that asks for
// a lot of memory at once is ended by the time limit there.
func limitMemory(uint64) error { return nil }
