//go:build windows

package engines

import (
	"fmt"
	"os/exec"
	"sync"
	"syscall"
	"unsafe"
)

// The job-object calls come straight from kernel32 and ntdll through
// syscall, so no new dependency (golang.org/x/sys) is needed.
var (
	modKernel32                  = syscall.NewLazyDLL("kernel32.dll")
	modNtdll                     = syscall.NewLazyDLL("ntdll.dll")
	procCreateJobObjectW         = modKernel32.NewProc("CreateJobObjectW")
	procSetInformationJobObject  = modKernel32.NewProc("SetInformationJobObject")
	procAssignProcessToJobObject = modKernel32.NewProc("AssignProcessToJobObject")
	procTerminateJobObject       = modKernel32.NewProc("TerminateJobObject")
	procNtResumeProcess          = modNtdll.NewProc("NtResumeProcess")
)

const (
	createSuspended                 = 0x00000004
	jobObjectExtendedLimitInfoClass = 9
	jobObjectLimitKillOnJobClose    = 0x00002000
	processTerminate                = 0x0001
	processSetQuota                 = 0x0100
	processSuspendResume            = 0x0800
)

// jobObjectExtendedLimitInformation mirrors JOBOBJECT_EXTENDED_LIMIT_INFORMATION
// (same layout as golang.org/x/sys/windows).
type jobObjectExtendedLimitInformation struct {
	PerProcessUserTimeLimit int64
	PerJobUserTimeLimit     int64
	LimitFlags              uint32
	MinimumWorkingSetSize   uintptr
	MaximumWorkingSetSize   uintptr
	ActiveProcessLimit      uint32
	Affinity                uintptr
	PriorityClass           uint32
	SchedulingClass         uint32
	IoCounters              [6]uint64
	ProcessMemoryLimit      uintptr
	JobMemoryLimit          uintptr
	PeakProcessMemoryUsed   uintptr
	PeakJobMemoryUsed       uintptr
}

// processTree puts the program in a Job Object created with
// KILL_ON_JOB_CLOSE. Descendants join the job automatically, so terminating
// the job (on cancel) or closing its last handle (after Wait) kills the whole
// tree. The program is started suspended and only resumed once it is in the
// job, so it cannot spawn a child that escapes the job first.
//
// If the job cannot be created or the program cannot be assigned to it, the
// runner falls back to exec.Cmd's default of killing only the direct child.
type processTree struct {
	cmd *exec.Cmd

	mu       sync.Mutex
	job      syscall.Handle // 0 when no job is in use
	assigned bool           // the program is in the job and resumed
	killed   bool           // kill ran before the program was resumed
}

func newProcessTree(cmd *exec.Cmd) *processTree {
	t := &processTree{cmd: cmd}
	job, err := newKillOnCloseJob()
	if err != nil {
		return t // fallback: default Cancel kills the direct child only
	}
	t.job = job
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= createSuspended
	cmd.Cancel = t.kill
	return t
}

func (t *processTree) start() error {
	if err := t.cmd.Start(); err != nil {
		t.release()
		return err
	}
	if t.job == 0 {
		return nil
	}
	if err := t.enterJob(); err != nil {
		// Kill and reap the program so Run can return err without leaving a
		// suspended process behind. The lock is not held here: Wait waits
		// for exec's context watcher, which may be calling kill.
		_ = t.cmd.Process.Kill()
		_ = t.cmd.Wait()
		t.release()
		return err
	}
	return nil
}

// enterJob assigns the suspended program to the job and resumes it.
func (t *processTree) enterJob() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.killed {
		// Cancelled while still suspended: the program never ran, so it
		// has no descendants. Wait will collect it.
		t.closeJobLocked()
		return nil
	}
	h, err := syscall.OpenProcess(processSetQuota|processTerminate|processSuspendResume, false, uint32(t.cmd.Process.Pid))
	if err != nil {
		return fmt.Errorf("engines: open process: %w", err)
	}
	defer syscall.CloseHandle(h)
	if r, _, _ := procAssignProcessToJobObject.Call(uintptr(t.job), uintptr(h)); r != 0 {
		t.assigned = true
	} else {
		t.closeJobLocked() // fallback: kill only the direct child
	}
	if status, _, _ := procNtResumeProcess.Call(uintptr(h)); status != 0 {
		return fmt.Errorf("engines: resume process: NTSTATUS 0x%x", status)
	}
	return nil
}

// kill is exec.Cmd.Cancel: terminate every process in the job, or only the
// direct child when the program is not (yet) in a job.
func (t *processTree) kill() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.assigned && t.job != 0 {
		if r, _, _ := procTerminateJobObject.Call(uintptr(t.job), 1); r != 0 {
			return nil
		}
	}
	t.killed = true
	return t.cmd.Process.Kill()
}

// release closes the job handle. KILL_ON_JOB_CLOSE then kills any
// descendant still alive after the program exited.
func (t *processTree) release() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.closeJobLocked()
}

func (t *processTree) closeJobLocked() {
	if t.job != 0 {
		_ = syscall.CloseHandle(t.job)
		t.job = 0
	}
	t.assigned = false
}

func newKillOnCloseJob() (syscall.Handle, error) {
	r, _, err := procCreateJobObjectW.Call(0, 0)
	if r == 0 {
		return 0, fmt.Errorf("engines: create job object: %w", err)
	}
	job := syscall.Handle(r)
	info := jobObjectExtendedLimitInformation{LimitFlags: jobObjectLimitKillOnJobClose}
	ok, _, err := procSetInformationJobObject.Call(
		uintptr(job),
		jobObjectExtendedLimitInfoClass,
		uintptr(unsafe.Pointer(&info)),
		unsafe.Sizeof(info),
	)
	if ok == 0 {
		_ = syscall.CloseHandle(job)
		return 0, fmt.Errorf("engines: configure job object: %w", err)
	}
	return job, nil
}

// classifyExit has nothing to add on Windows: there is no RLIMIT_FSIZE and
// no signal status.
func classifyExit(err error) error { return err }
