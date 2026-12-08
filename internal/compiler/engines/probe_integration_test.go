//go:build integration

package engines

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestEngineProbe_RealEngines probes the TeX engines installed on this
// machine with the real ExecRunner. Engines that are not installed are
// skipped, not failed.
func TestEngineProbe_RealEngines(t *testing.T) {
	got := NewEngineProbe(ExecRunner{}).ProbeAll(context.Background())
	if len(got) != 3 {
		t.Fatalf("got %d statuses, want 3", len(got))
	}
	for _, s := range got {
		t.Run(s.EngineID, func(t *testing.T) {
			if _, err := exec.LookPath(s.EngineID); err != nil {
				t.Skipf("%s not installed", s.EngineID)
			}
			if !s.Available {
				t.Fatalf("%s installed but reported unavailable: %+v", s.EngineID, s)
			}
			if !filepath.IsAbs(s.BinaryPath) {
				t.Errorf("BinaryPath %q is not absolute", s.BinaryPath)
			}
			if s.Version == "" || strings.ContainsAny(s.Version, "\r\n") {
				t.Errorf("Version = %q, want one non-empty line", s.Version)
			}
			t.Logf("%s: %s (%s)", s.EngineID, s.Version, s.BinaryPath)
		})
	}
}
