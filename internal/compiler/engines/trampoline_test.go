package engines

import (
	"os"
	"testing"
)

// TestMain lets this test binary act as the sandbox trampoline: RunWith with
// Limits re-executes os.Executable(), which is the test binary here
// (ADR-0002 R-4).
func TestMain(m *testing.M) {
	RunTrampolineIfRequested()
	os.Exit(m.Run())
}
