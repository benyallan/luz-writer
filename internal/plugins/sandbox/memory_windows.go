package sandbox

import (
	"fmt"
	"syscall"
	"unsafe"
)

// The calls come straight from kernel32, as in internal/compiler/engines.
var (
	modKernel32                  = syscall.NewLazyDLL("kernel32.dll")
	procCreateJobObjectW         = modKernel32.NewProc("CreateJobObjectW")
	procSetInformationJobObject  = modKernel32.NewProc("SetInformationJobObject")
	procAssignProcessToJobObject = modKernel32.NewProc("AssignProcessToJobObject")
)

const (
	jobObjectExtendedLimitInfoClass = 9
	jobObjectLimitProcessMemory     = 0x00000100
)

// jobObjectExtendedLimitInformation mirrors JOBOBJECT_EXTENDED_LIMIT_INFORMATION.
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

// limitMemory puts this process in a Job Object that lets it commit at most bytes. The handle stays
// open until the process ends.
func limitMemory(bytes uint64) error {
	job, _, err := procCreateJobObjectW.Call(0, 0)
	if job == 0 {
		return fmt.Errorf("create job object: %w", err)
	}
	info := jobObjectExtendedLimitInformation{
		LimitFlags: jobObjectLimitProcessMemory, ProcessMemoryLimit: uintptr(min(bytes, uint64(^uintptr(0)))),
	}
	if ok, _, err := procSetInformationJobObject.Call(job, jobObjectExtendedLimitInfoClass,
		uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info)); ok == 0 {
		return fmt.Errorf("configure job object: %w", err)
	}
	self, err := syscall.GetCurrentProcess()
	if err != nil {
		return err
	}
	if ok, _, err := procAssignProcessToJobObject.Call(job, uintptr(self)); ok == 0 {
		return fmt.Errorf("assign process: %w", err)
	}
	return nil
}
