//go:build !linux && !windows

package sandbox

// limitMemory does nothing: macOS has no such limit for a process (ADR-0002 §5). Only
// watchMemory ends the process there.
func limitMemory(uint64) error { return nil }
