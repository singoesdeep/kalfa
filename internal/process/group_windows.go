package process

import (
	"errors"
	"fmt"
	"syscall"
	"unsafe"
)

// The kernel32 calls the job object needs that package syscall does not
// have. Hand-written rather than golang.org/x/sys/windows: ten procs do
// not justify a new dependency (ADR 0311).
var (
	kernel32                     = syscall.NewLazyDLL("kernel32.dll")
	procCreateJobObjectW         = kernel32.NewProc("CreateJobObjectW")
	procSetInformationJobObject  = kernel32.NewProc("SetInformationJobObject")
	procQueryInformationJobObj   = kernel32.NewProc("QueryInformationJobObject")
	procAssignProcessToJobObject = kernel32.NewProc("AssignProcessToJobObject")
	procTerminateJobObject       = kernel32.NewProc("TerminateJobObject")
	procCreateToolhelp32Snapshot = kernel32.NewProc("CreateToolhelp32Snapshot")
	procThread32First            = kernel32.NewProc("Thread32First")
	procThread32Next             = kernel32.NewProc("Thread32Next")
	procOpenThread               = kernel32.NewProc("OpenThread")
	procResumeThread             = kernel32.NewProc("ResumeThread")
)

const (
	createSuspended              = 0x00000004
	jobObjectExtendedLimitInfo   = 9
	jobObjectLimitKillOnJobClose = 0x00002000
	processSetQuota              = 0x0100
	processTerminate             = 0x0001
	th32csSnapThread             = 0x00000004
	threadSuspendResume          = 0x0002
	resumeThreadFailed           = ^uint32(0)
	jobKillExitCode              = 1
	invalidHandle                = ^uintptr(0)
	errorNoMoreFiles             = syscall.Errno(18)
)

// jobObjectBasicLimit is JOBOBJECT_BASIC_LIMIT_INFORMATION.
type jobObjectBasicLimit struct {
	PerProcessUserTimeLimit int64
	PerJobUserTimeLimit     int64
	LimitFlags              uint32
	MinimumWorkingSetSize   uintptr
	MaximumWorkingSetSize   uintptr
	ActiveProcessLimit      uint32
	Affinity                uintptr
	PriorityClass           uint32
	SchedulingClass         uint32
}

// ioCounters is IO_COUNTERS.
type ioCounters struct {
	ReadOperationCount  uint64
	WriteOperationCount uint64
	OtherOperationCount uint64
	ReadTransferCount   uint64
	WriteTransferCount  uint64
	OtherTransferCount  uint64
}

// jobObjectExtendedLimit is JOBOBJECT_EXTENDED_LIMIT_INFORMATION.
type jobObjectExtendedLimit struct {
	BasicLimitInformation jobObjectBasicLimit
	IoInfo                ioCounters
	ProcessMemoryLimit    uintptr
	JobMemoryLimit        uintptr
	PeakProcessMemoryUsed uintptr
	PeakJobMemoryUsed     uintptr
}

// threadEntry32 is THREADENTRY32.
type threadEntry32 struct {
	Size           uint32
	Usage          uint32
	ThreadID       uint32
	OwnerProcessID uint32
	BasePri        int32
	DeltaPri       int32
	Flags          uint32
}

// groupSys is the job object the command runs in; 0 when it runs in none.
type groupSys struct {
	job syscall.Handle
}

// JobObjects is false only in tests that exercise the path a job that
// cannot be created leaves: the command runs outside any job, Group.Kill
// does nothing, and only KillTree reaches its tree. Nothing else assigns it.
var JobObjects = true

func (g *Group) start() error {
	if !JobObjects {
		return g.cmd.Start()
	}
	job, err := newKillOnCloseJob()
	if err != nil {
		// No job: run the command as before, without one.
		return g.cmd.Start()
	}
	if g.cmd.SysProcAttr == nil {
		g.cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	g.cmd.SysProcAttr.CreationFlags |= createSuspended
	if err := g.cmd.Start(); err != nil {
		_ = syscall.CloseHandle(job)
		return err
	}
	pid := uint32(g.cmd.Process.Pid)
	assignErr := assignToJob(job, pid)
	if err := resumeProcess(pid); err != nil {
		// A process that stays suspended never exits; end it here, so the
		// caller is not left with a cmd nothing will ever finish.
		_ = g.cmd.Process.Kill()
		_ = g.cmd.Wait()
		_ = syscall.CloseHandle(job)
		return fmt.Errorf("resume %s: %w", g.cmd.Path, err)
	}
	if assignErr != nil {
		_ = syscall.CloseHandle(job)
		return nil
	}
	g.sys.job = job
	return nil
}

func (g *Group) kill() {
	if g.sys.job == 0 {
		return
	}
	// Closing the last handle would kill the job too (KILL_ON_JOB_CLOSE);
	// terminating it first does not depend on no one else holding one.
	_, _, _ = procTerminateJobObject.Call(uintptr(g.sys.job), jobKillExitCode)
	_ = syscall.CloseHandle(g.sys.job)
	g.sys.job = 0
}

func (g *Group) peakMemory() (uint64, bool) {
	// Call panics on a proc that cannot be found.
	if g.sys.job == 0 || procQueryInformationJobObj.Find() != nil {
		return 0, false
	}
	var info jobObjectExtendedLimit
	r, _, _ := procQueryInformationJobObj.Call(uintptr(g.sys.job), jobObjectExtendedLimitInfo,
		uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info), 0)
	if r == 0 || info.PeakJobMemoryUsed == 0 {
		return 0, false
	}
	return uint64(info.PeakJobMemoryUsed), true
}

// newKillOnCloseJob creates an unnamed job object, its handle not
// inheritable, that kills every process in it when its last handle closes:
// Kalfa exiting, however it exits, ends what it started.
func newKillOnCloseJob() (syscall.Handle, error) {
	r, _, err := procCreateJobObjectW.Call(0, 0)
	if r == 0 {
		return 0, err
	}
	job := syscall.Handle(r)
	var info jobObjectExtendedLimit
	info.BasicLimitInformation.LimitFlags = jobObjectLimitKillOnJobClose
	r, _, err = procSetInformationJobObject.Call(uintptr(job), jobObjectExtendedLimitInfo,
		uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info))
	if r == 0 {
		_ = syscall.CloseHandle(job)
		return 0, err
	}
	return job, nil
}

// assignToJob puts the process with pid in job. The process is suspended
// and its cmd still holds a handle to it, so pid cannot have been reused.
func assignToJob(job syscall.Handle, pid uint32) error {
	h, err := syscall.OpenProcess(processSetQuota|processTerminate, false, pid)
	if err != nil {
		return err
	}
	defer func() { _ = syscall.CloseHandle(h) }()
	r, _, err := procAssignProcessToJobObject.Call(uintptr(job), uintptr(h))
	if r == 0 {
		return err
	}
	return nil
}

// resumeProcess resumes every thread of the suspended process with pid. A
// process created suspended has one, its main thread; os/exec closes the
// handle CreateProcess returned for it, so it is found by a thread snapshot.
func resumeProcess(pid uint32) error {
	r, _, err := procCreateToolhelp32Snapshot.Call(th32csSnapThread, 0)
	if r == invalidHandle {
		return err
	}
	snap := syscall.Handle(r)
	defer func() { _ = syscall.CloseHandle(snap) }()
	entry := threadEntry32{Size: uint32(unsafe.Sizeof(threadEntry32{}))}
	resumed := 0
	r, _, err = procThread32First.Call(uintptr(snap), uintptr(unsafe.Pointer(&entry)))
	for r != 0 {
		if entry.OwnerProcessID == pid {
			if err := resumeThread(entry.ThreadID); err != nil {
				return err
			}
			resumed++
		}
		entry.Size = uint32(unsafe.Sizeof(threadEntry32{}))
		r, _, err = procThread32Next.Call(uintptr(snap), uintptr(unsafe.Pointer(&entry)))
	}
	if !errors.Is(err, errorNoMoreFiles) {
		return err
	}
	if resumed == 0 {
		return fmt.Errorf("no thread of process %d found", pid)
	}
	return nil
}

// resumeThread resumes the thread with id tid once.
func resumeThread(tid uint32) error {
	r, _, err := procOpenThread.Call(threadSuspendResume, 0, uintptr(tid))
	if r == 0 {
		return err
	}
	h := syscall.Handle(r)
	defer func() { _ = syscall.CloseHandle(h) }()
	if r, _, err := procResumeThread.Call(uintptr(h)); uint32(r) == resumeThreadFailed {
		return err
	}
	return nil
}
