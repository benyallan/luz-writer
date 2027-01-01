package sandbox

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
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

// TestRuntime_ProcessThatDoesNotRead must not block the app.
func TestRuntime_ProcessThatDoesNotRead(t *testing.T) {
	r := start(t, "", Limits{})
	if err := r.cmd.Process.Signal(syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		for range cap(r.out) + 2 { // the first one fills the pipe
			_ = r.send(frame{Kind: kindReply, Value: json.RawMessage(`"` + strings.Repeat("x", 1<<20) + `"`)})
		}
	}()
	select {
	case <-sent:
	case <-time.After(10 * time.Second):
		t.Fatal("send blocks")
	}
	select {
	case <-r.exited:
	case <-time.After(10 * time.Second):
		t.Error("the process is still there")
	}
}
