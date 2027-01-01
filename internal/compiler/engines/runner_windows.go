//go:build windows

package engines

import (
	"errors"
	"fmt"
	"log/slog"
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
	jobObjectLimitProcessMemory     = 0x00000100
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
// The job also limits the memory that each process may commit.
//
// If the job cannot be created or the program cannot be assigned to it, the
// runner logs it and falls back to exec.Cmd's default of killing only the
// direct child. There is no memory limit then.
type processTree struct {
	cmd *exec.Cmd

	mu       sync.Mutex
	job      syscall.Handle // 0 when no job is in use
	assigned bool           // the program is in the job and resumed
	killed   bool           // kill ran before the program was resumed
	limited  bool           // the program ran with the job's limits
}

// newJob is newKillOnCloseJob. Tests replace it.
var newJob = newKillOnCloseJob

// newProcessTree creates the job. memory is the limit of each process in
// bytes; zero means none.
func newProcessTree(cmd *exec.Cmd, memory uint64) *processTree {
	t := &processTree{cmd: cmd}
	job, err := newJob(memory)
	if err != nil {
		warnNoJob(cmd, err)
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

// warnNoJob logs the fallback (ADR-0002 §5).
func warnNoJob(cmd *exec.Cmd, err error) {
	slog.Warn("no job object: the program runs without a memory limit, and only it is killed on cancel, not its children",
		"program", cmd.Path, "error", err)
}

// limitsMemory reports whether the program ran in the job.
func (t *processTree) limitsMemory() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.limited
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
		t.limited = true // it never ran without the limit
		t.closeJobLocked()
		return nil
	}
	h, err := syscall.OpenProcess(processSetQuota|processTerminate|processSuspendResume, false, uint32(t.cmd.Process.Pid))
	if err != nil {
		return fmt.Errorf("engines: open process: %w", err)
	}
	defer syscall.CloseHandle(h)
	if r, _, err := procAssignProcessToJobObject.Call(uintptr(t.job), uintptr(h)); r != 0 {
		t.assigned, t.limited = true, true
	} else {
		warnNoJob(t.cmd, fmt.Errorf("assign process: %w", err))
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

func newKillOnCloseJob(memory uint64) (syscall.Handle, error) {
	r, _, err := procCreateJobObjectW.Call(0, 0)
	if r == 0 {
		return 0, fmt.Errorf("engines: create job object: %w", err)
	}
	job := syscall.Handle(r)
	info := jobObjectExtendedLimitInformation{LimitFlags: jobObjectLimitKillOnJobClose}
	if memory > 0 {
		info.LimitFlags |= jobObjectLimitProcessMemory
		info.ProcessMemoryLimit = uintptr(min(memory, uint64(^uintptr(0))))
	}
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

// notCrashes are the NTSTATUS errors that end a program without a crash: a
// broken installation, whose program Windows cannot load, and Ctrl+C.
var notCrashes = map[uint32]StatusError{
	0xC0000135: {Reason: "could not start: a DLL is missing", NotLoaded: true},
	0xC0000139: {Reason: "could not start: a DLL is of another version", NotLoaded: true}, // no entry point
	0xC0000142: {Reason: "could not start: a DLL failed to load", NotLoaded: true},
	0xC000013A: {Reason: "was stopped with Ctrl+C"},
}

// classifyExit wraps err with ErrCrashed when the exit code is an NTSTATUS
// error, such as 0xC0000005 (access violation) or 0xC0000017 (no memory):
// Windows ends a program with it after an exception that nothing handled.
// An error of notCrashes gets a *StatusError with its meaning.
// There is no RLIMIT_FSIZE on Windows.
func classifyExit(err error) error {
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		return err
	}
	code := uint32(ee.ExitCode())
	if status, ok := notCrashes[code]; ok {
		status.Code = code
		return fmt.Errorf("%w: %w", &status, err)
	}
	if code>>30 == 3 {
		return fmt.Errorf("%w (0x%X): %w", ErrCrashed, code, err)
	}
	return err
}
