//go:build race

package sandbox

// The race detector needs several times the memory, and reports an allocation that fails in its own way.
func init() { memoryFactor, raceEnabled = 8, true }
