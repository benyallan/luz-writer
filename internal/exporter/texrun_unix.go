//go:build unix

package exporter

import (
	"io/fs"
	"syscall"
)

// readBackOpenFlags makes the read-back open never block, even if a FIFO were swapped in
// between the Lstat and the open (the re-check then refuses it).
const readBackOpenFlags = syscall.O_NONBLOCK

// linkCount returns the number of hard links of the file info describes.
func linkCount(info fs.FileInfo) uint64 {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return uint64(st.Nlink)
	}
	return 0
}
