//go:build !unix

package exporter

import "io/fs"

// readBackOpenFlags adds nothing on these platforms.
const readBackOpenFlags = 0

// linkCount is not available from fs.FileInfo outside Unix. It reports 1, so the read-back
// relies on the regular-file, no-symlink and same-file checks there (ADR-0002 §9).
func linkCount(fs.FileInfo) uint64 { return 1 }
