package sandbox

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
	"testing"
)

// TestRuntime_MemoryLimit: the process must have the limit before the script runs. A kernel may also
// refuse a huge request without one, so TestRuntime_CrashEndsOnlyThePlugin does not show it.
func TestRuntime_MemoryLimit(t *testing.T) {
	r := start(t, "", Limits{MaxMemoryHint: 64 << 20})
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/limits", r.cmd.Process.Pid))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`Max data size +(\d+) +(\d+)`).FindSubmatch(b)
	if m == nil {
		t.Fatalf("no limit:\n%s", b)
	}
	least := memoryFactor * (2*(64<<20) + baseMemory)
	for _, v := range m[1:] { // soft and hard
		if got, _ := strconv.ParseUint(string(v), 10, 64); got < least || got > least+(4<<30) {
			t.Errorf("limit %s, want %d and what the process used before", v, least)
		}
	}
}
