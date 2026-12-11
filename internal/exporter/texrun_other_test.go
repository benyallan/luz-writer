//go:build !unix

package exporter

import "testing"

func mkfifoOrSkip(t *testing.T, _ string) {
	t.Skip("no FIFOs on this platform")
}
