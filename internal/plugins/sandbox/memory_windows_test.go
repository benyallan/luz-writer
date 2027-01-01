package sandbox

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

var (
	procVirtualAlloc = modKernel32.NewProc("VirtualAlloc")
	procVirtualFree  = modKernel32.NewProc("VirtualFree")
)

// commit tells whether the process may have bytes more, and gives them back.
func commit(bytes uintptr) bool {
	const memCommitReserve, memRelease, pageReadWrite = 0x3000, 0x8000, 0x04
	p, _, _ := procVirtualAlloc.Call(0, bytes, memCommitReserve, pageReadWrite)
	if p == 0 {
		return false
	}
	_, _, _ = procVirtualFree.Call(p, 0, memRelease)
	return true
}

// TestLimitMemory asks the system itself for memory, in a process of its own, as the limit stays.
// watchMemory hides in the other tests whether there is one.
func TestLimitMemory(t *testing.T) {
	const env, limit = "LUZ_TEST_LIMIT_MEMORY", 2 << 30
	if os.Getenv(env) == "" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestLimitMemory$", "-test.v")
		cmd.Env = append(os.Environ(), env+"=1")
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), "checked the limit") {
			t.Errorf("%v\n%s", err, out)
		}
		return
	}
	if !commit(limit + limit/2) {
		t.Fatal("the system has too little memory for this test")
	}
	if err := limitMemory(limit); err != nil {
		t.Fatal(err)
	}
	if commit(limit + limit/2) {
		t.Error("the process may have more than the limit")
	}
	if !commit(limit / 8) {
		t.Error("the process may not have less than the limit")
	}
	t.Log("checked the limit")
}
