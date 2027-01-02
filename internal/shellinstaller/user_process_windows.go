//go:build windows

package shellinstaller

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const userWindowsJobFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_JOB_MEMORY | windows.JOB_OBJECT_LIMIT_ACTIVE_PROCESS

// The Windows API defines a pair of DWORDs, not a pointer-sized CPU structure.
// ENABLE | HARD_CAP limits this job to the configured CPUs' share of the machine.
// Job memory is committed memory; this does not claim to disable the pagefile.
type userWindowsCPU struct {
	Flags uint32
	Rate  uint32
}

var resumeUserWindowsProcess = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtResumeProcess")
var assignUserWindowsProcessToJob = windows.AssignProcessToJobObject

// userWindowsLimits maps the session budget onto the job: committed memory,
// active processes and a hard CPU rate. The worker's ownership check derives
// the same values from the same budget.
func userWindowsLimits(budget UserUnitLimits) (windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION, userWindowsCPU) {
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{
			LimitFlags: userWindowsJobFlags, ActiveProcessLimit: uint32(budget.TasksMax),
		},
		JobMemoryLimit: uintptr(budget.MemoryMaxBytes),
	}
	return limits, userWindowsCPU{Flags: 5, Rate: userWindowsCPURate(budget.CPUs, runtime.NumCPU())}
}

// userWindowsCPURate is the configured CPUs' share of the machine in 1/100
// percent (the job rate unit), clamped to the whole machine.
func userWindowsCPURate(cpus uint64, host int) uint32 {
	return uint32(min(10000, cpus*10000/uint64(host)))
}

// The x/sys job calls take the structure's address as a plain uintptr. A stack
// that grows inside them moves the structure and leaves that address behind.
// uintptrescapes puts the caller's structure on the heap, which never moves,
// and keeps it alive for the call. Every job query and set goes through these
// two (#6669).
//
//go:uintptrescapes
func userWindowsQueryJob(job windows.Handle, class int32, info uintptr, size uint32) error {
	return windows.QueryInformationJobObject(job, class, info, size, nil)
}

//go:uintptrescapes
func userWindowsSetJob(job windows.Handle, class uint32, info uintptr, size uint32) error {
	_, err := windows.SetInformationJobObject(job, class, info, size)
	return err
}

func userWindowsJob(budget UserUnitLimits) (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}
	refuse := func(err error) (windows.Handle, error) {
		return 0, errors.Join(err, windows.CloseHandle(job))
	}
	limits, cpu := userWindowsLimits(budget)
	err = userWindowsSetJob(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits)))
	if err != nil {
		return refuse(err)
	}
	if cpu.Rate == 0 {
		return refuse(errors.New("physical CPU count exceeds supported job cap"))
	}
	err = userWindowsSetJob(job, windows.JobObjectCpuRateControlInformation, uintptr(unsafe.Pointer(&cpu)), uint32(unsafe.Sizeof(cpu)))
	if err != nil {
		return refuse(err)
	}
	var observed windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	if err := userWindowsQueryJob(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&observed)), uint32(unsafe.Sizeof(observed))); err != nil {
		return refuse(err)
	}
	if observed.BasicLimitInformation.LimitFlags != limits.BasicLimitInformation.LimitFlags || observed.BasicLimitInformation.ActiveProcessLimit != limits.BasicLimitInformation.ActiveProcessLimit || observed.JobMemoryLimit != limits.JobMemoryLimit {
		return refuse(errors.New("physical Windows job memory/process limits differ"))
	}
	var observedCPU userWindowsCPU
	if err := userWindowsQueryJob(job, windows.JobObjectCpuRateControlInformation, uintptr(unsafe.Pointer(&observedCPU)), uint32(unsafe.Sizeof(observedCPU))); err != nil {
		return refuse(err)
	}
	if observedCPU != cpu {
		return refuse(errors.New("physical Windows job CPU limit differs"))
	}
	return job, nil
}

// No CREATE_NO_WINDOW: the eventual interactive entry inherits its console.
// This primitive supplies process custody, not path ownership, artifact trust,
// a Windows 10/11 qualification, or a complete installer/terminal contract.
func userWindowsStart(command *exec.Cmd, budget UserUnitLimits) (func() error, error) {
	job, err := userWindowsJob(budget)
	if err != nil {
		return nil, err
	}
	port := userWindowsLimitPort(job)
	stop := func(report io.Writer) error {
		terminated := windows.TerminateJobObject(job, 1)
		userWindowsLimitReport(port, budget, report)
		return errors.Join(terminated, windows.CloseHandle(job))
	}
	release := func() error { return stop(nil) } // A refused start reports nothing.
	command.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_SUSPENDED}
	if command.WaitDelay == 0 {
		command.WaitDelay = 2 * time.Second
	}
	if err := command.Start(); err != nil {
		return nil, errors.Join(err, release())
	}
	refuse := func(cause error) (func() error, error) {
		stop := release()
		kill := command.Process.Kill() // Covers failure before job assignment.
		wait := command.Wait()         // Never leave a suspended child unreaped.
		return nil, errors.Join(cause, stop, kill, wait)
	}
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|windows.PROCESS_SUSPEND_RESUME, false, uint32(command.Process.Pid))
	if err != nil {
		return refuse(err)
	}
	if err := assignUserWindowsProcessToJob(job, process); err != nil {
		return refuse(errors.Join(err, windows.CloseHandle(process)))
	}
	if err := resumeUserWindowsProcess.Find(); err != nil {
		return refuse(errors.Join(err, windows.CloseHandle(process)))
	}
	status, _, _ := resumeUserWindowsProcess.Call(uintptr(process))
	closeErr := windows.CloseHandle(process)
	if status != 0 || closeErr != nil {
		return refuse(errors.Join(fmt.Errorf("resume bound Windows process: NTSTATUS %#x", status), closeErr))
	}
	// The caller's release also reports a limit the job posted a message for,
	// on the stderr the caller gave the child. Callers release after Wait, so
	// nothing else is writing to it.
	return func() error { return stop(command.Stderr) }, nil
}

const (
	userWindowsCancelEnv    = "GENTLE_SHELL_WINDOWS_CANCEL"
	userWindowsCancelPrefix = `Local\gentle-shell-windows-cancel-`
)

// Cancellation first signals an unguessable session-local event so the worker
// cancels its own context and runs its owned cleanup. Only after grace does
// Wait kill the worker; release then terminates the whole job as before.
func userWindowsCooperative(command *exec.Cmd, grace time.Duration) (func() error, error) {
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return nil, err
	}
	name := userWindowsCancelPrefix + hex.EncodeToString(random[:])
	pointer, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	event, err := windows.CreateEvent(nil, 1, 0, pointer)
	if err != nil { // Includes ERROR_ALREADY_EXISTS: never share a foreign event.
		if event != 0 {
			err = errors.Join(err, windows.CloseHandle(event))
		}
		return nil, err
	}
	command.Env = append(command.Env, userWindowsCancelEnv+"="+name)
	command.Cancel = func() error { return windows.SetEvent(event) }
	command.WaitDelay = grace
	return func() error { return windows.CloseHandle(event) }, nil
}

// Worker side of userWindowsCooperative. An empty name is a direct internal
// invocation (console interrupt only); any other name must be the exact form.
func userWindowsCancelWatch(ctx context.Context, name string) (context.Context, func(), error) {
	if name == "" {
		ctx, cancel := context.WithCancel(ctx)
		return ctx, cancel, nil
	}
	suffix, found := strings.CutPrefix(name, userWindowsCancelPrefix)
	if !found || !userWindowsLowerHex(suffix, 32) {
		return nil, nil, errors.New("Windows worker cancellation channel differs")
	}
	pointer, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, nil, err
	}
	event, err := windows.OpenEvent(windows.SYNCHRONIZE, false, pointer)
	if err != nil {
		return nil, nil, err
	}
	done, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return nil, nil, errors.Join(err, windows.CloseHandle(event))
	}
	ctx, cancel := context.WithCancel(ctx)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		if index, err := windows.WaitForMultipleObjects([]windows.Handle{event, done}, false, windows.INFINITE); err == nil && index == windows.WAIT_OBJECT_0 {
			cancel()
		}
	}()
	return ctx, func() {
		_ = windows.SetEvent(done)
		<-finished
		_ = windows.CloseHandle(done)
		_ = windows.CloseHandle(event)
		cancel()
	}, nil
}

// Terminates the other members of this worker's own job and confirms that only
// the worker remains. The exact supervisor-created limits are required first,
// so a process inside any foreign job never terminates anything. A member is
// terminated only while its pinned handle still matches a listed member.
func userWindowsJobQuiesce(timeout time.Duration) error {
	budget, err := userWindowsJobOwned()
	if err != nil {
		return errors.Join(err, errors.New("not inside the owned Windows worker job"))
	}
	self := windows.GetCurrentProcessId()
	// JOBOBJECT_BASIC_PROCESS_ID_LIST: two DWORD counts, then one ULONG_PTR
	// per member, sized for the job's own ActiveProcessLimit.
	headerWords := 8 / int(unsafe.Sizeof(uintptr(0)))
	buffer := make([]uintptr, headerWords+int(budget.TasksMax))
	counts, ids := (*[2]uint32)(unsafe.Pointer(&buffer[0])), buffer[headerWords:]
	members := func() (map[uint32]bool, error) {
		clear(buffer)
		if err := userWindowsQueryJob(0, windows.JobObjectBasicProcessIdList, uintptr(unsafe.Pointer(&buffer[0])), uint32(uintptr(len(buffer))*unsafe.Sizeof(uintptr(0)))); err != nil {
			return nil, err
		}
		assigned, listedCount := counts[0], counts[1]
		if listedCount != assigned || listedCount > uint32(len(ids)) {
			return nil, errors.New("Windows job member list incomplete")
		}
		listed := map[uint32]bool{}
		for _, id := range ids[:listedCount] {
			listed[uint32(id)] = true
		}
		if !listed[self] {
			return nil, errors.New("Windows worker is not listed in its job")
		}
		return listed, nil
	}
	for deadline := time.Now().Add(timeout); ; time.Sleep(100 * time.Millisecond) {
		listed, err := members()
		if err != nil {
			return err
		}
		if len(listed) == 1 {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("owned Windows job processes remain after cancellation")
		}
		for id := range listed {
			if id == self {
				continue
			}
			process, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, id)
			if err != nil {
				continue // Already exited; the next listing decides.
			}
			if again, err := members(); err == nil && again[id] {
				_ = windows.TerminateProcess(process, 1)
			}
			_ = windows.CloseHandle(process)
		}
	}
}
