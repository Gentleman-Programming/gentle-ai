package shellinstaller

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

func userShellProcesses(root string) ([]string, error) {
	processes, err := unix.SysctlKinfoProcSlice("kern.proc.uid", os.Geteuid())
	if err != nil {
		return nil, err
	}
	supervisor := filepath.Join(root, "supervisor")
	node := filepath.Join(root, "runtime/node/bin/node")
	var holders []string
	for _, process := range processes {
		pid := process.Proc.P_pid
		if int(pid) == os.Getpid() || process.Proc.P_stat == userDarwinZombie {
			continue
		}
		// XNU proc_info(PROC_INFO_CALL_PIDINFO, PROC_PIDPATHINFO), the
		// path-only query behind proc_pidpath. Never fetch KERN_PROCARGS2.
		const pidInfo, pidPathInfo = 2, 11
		var buf [4096]byte
		_, _, errno := syscall.Syscall6(unix.SYS_PROC_INFO, pidInfo, uintptr(pid), pidPathInfo, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		if errno != 0 { // Exited or protected since enumeration.
			continue
		}
		path := unix.ByteSliceToString(buf[:])
		if path == supervisor || path == node {
			holders = append(holders, fmt.Sprintf("%s (PID %d)", filepath.Base(path), pid))
		}
	}
	return holders, nil
}
