//go:build windows

package shellinstaller

import (
	"fmt"
	"io"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The two job messages (winnt.h) Windows posts about the job's active-process
// and committed-memory limits.
const (
	userWindowsJobMsgActiveProcessLimit = 3  // JOB_OBJECT_MSG_ACTIVE_PROCESS_LIMIT
	userWindowsJobMsgJobMemoryLimit     = 10 // JOB_OBJECT_MSG_JOB_MEMORY_LIMIT
)

// userWindowsJobPort is JOBOBJECT_ASSOCIATE_COMPLETION_PORT.
type userWindowsJobPort struct {
	Key  uintptr
	Port windows.Handle
}

// userWindowsLimitPort associates a new completion port with the job so its
// limit messages can be read when the session ends (#6399). It must run before
// any process joins the job. The report is a diagnostic: when the port cannot
// be set up it returns 0 and the launch goes on without one.
func userWindowsLimitPort(job windows.Handle) windows.Handle {
	port, err := windows.CreateIoCompletionPort(windows.InvalidHandle, 0, 0, 1)
	if err != nil {
		return 0
	}
	association := userWindowsJobPort{Key: 1, Port: port}
	_, err = windows.SetInformationJobObject(job, windows.JobObjectAssociateCompletionPortInformation, uintptr(unsafe.Pointer(&association)), uint32(unsafe.Sizeof(association)))
	runtime.KeepAlive(&association)
	if err != nil {
		_ = windows.CloseHandle(port)
		return 0
	}
	return port
}

// userWindowsLimitReport closes the port. With a writer it first empties the
// port without waiting and writes one line per limit the job posted a message
// for: the limit, its value and the gentle-ai shell limits flag that raises
// it. No message, no line. Windows does not guarantee delivery of these
// messages, so silence is not proof that no limit was reached. Close and
// write errors are dropped: the report never changes the session's result.
func userWindowsLimitReport(port windows.Handle, budget UserUnitLimits, stderr io.Writer) {
	if port == 0 {
		return
	}
	defer windows.CloseHandle(port)
	if stderr == nil {
		return
	}
	memory, tasks := false, false
	// The port lets one thread at a time take messages, and the thread that
	// took one counts for as long as it keeps running. Without the lock the
	// goroutine can move to another thread mid-drain; that thread is then told
	// the port is empty while messages are still queued.
	runtime.LockOSThread()
	for {
		var message uint32
		// For job messages the OVERLAPPED slot carries a process id, not a
		// pointer, so it is received in an integer.
		var key, process uintptr
		if windows.GetQueuedCompletionStatus(port, &message, &key, (**windows.Overlapped)(unsafe.Pointer(&process)), 0) != nil {
			break
		}
		memory = memory || message == userWindowsJobMsgJobMemoryLimit
		tasks = tasks || message == userWindowsJobMsgActiveProcessLimit
	}
	runtime.UnlockOSThread()
	const advice = "gentle-ai: this Gentle Shell session hit its %s limit of %s. Raise it with \"gentle-ai shell limits %s\"; it applies from the next launch.\n"
	if memory {
		size := fmt.Sprintf("%dM", budget.MemoryMaxBytes>>20)
		if budget.MemoryMaxBytes%(1<<30) == 0 {
			size = fmt.Sprintf("%dG", budget.MemoryMaxBytes>>30)
		}
		_, _ = fmt.Fprintf(stderr, advice, "memory", size, "--memory SIZE")
	}
	if tasks {
		_, _ = fmt.Fprintf(stderr, advice, "process", fmt.Sprint(budget.TasksMax), "--tasks N")
	}
}
