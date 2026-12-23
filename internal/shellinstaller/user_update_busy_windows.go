package shellinstaller

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// UserUpdatePreflight reports whether Shell was active separately from the
// refusal: editors and directories held open are not restart candidates.
// The TUI checks before starting a worker; the worker checks under its lock.
func UserUpdatePreflight(root string) (bool, error) {
	own, err := userWindowsOwnProcesses(root)
	if err != nil {
		return false, fmt.Errorf("cannot check running Gentle Shell processes: %w", err)
	}
	if len(own) != 0 {
		active := false
		for _, process := range own {
			if strings.EqualFold(process.Name, "supervisor.exe") || strings.EqualFold(process.Name, "node.exe") {
				active = true
			}
		}
		return active, fmt.Errorf("exit processes running from this installation before updating: %s; run the installer from a terminal outside Gentle Shell", userWindowsHolderNames(own))
	}
	// Restart Manager cannot see a terminal's cwd. Request the access a
	// rename needs without renaming or marking anything for deletion.
	name, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return false, err
	}
	handle, err := windows.CreateFile(name, windows.DELETE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return false, fmt.Errorf("move terminals outside the installation and check directory permissions before updating: %w", err)
	}
	windows.CloseHandle(handle)
	// As with late busy diagnostics, Restart Manager is best effort. An
	// unavailable service is not itself evidence of an open file.
	if holders, err := userWindowsLockHolders(root); err == nil && len(holders) != 0 {
		return false, fmt.Errorf("close programs holding installation files before updating: %s", userWindowsHolderNames(holders))
	}
	return false, nil
}

var userWindowsReopenProcess = windows.CreateProcess

// ReopenUserShell runs in the TUI, after the install job has exited. Use
// the owned binding's exact entry, never a command found on PATH. Let the
// new console supply its own handles instead of inheriting the TUI's streams.
func ReopenUserShell(root string) error {
	if !filepath.IsAbs(root) || filepath.Clean(root) != root {
		return fmt.Errorf("invalid Gentle Shell destination")
	}
	if err := userWindowsVerifyLaunch(context.Background(), root); err != nil {
		return err
	}
	image := filepath.Join(root, "supervisor.exe")
	app, err := windows.UTF16PtrFromString(image)
	if err != nil {
		return err
	}
	line, err := windows.UTF16PtrFromString(windows.ComposeCommandLine([]string{image, "shell", "launch", root, "gentle-shell"}))
	if err != nil {
		return err
	}
	var startup windows.StartupInfo
	startup.Cb = uint32(unsafe.Sizeof(startup))
	var info windows.ProcessInformation
	if err := userWindowsReopenProcess(app, line, nil, nil, false, windows.CREATE_NEW_CONSOLE, nil, nil, &startup, &info); err != nil {
		return err
	}
	windows.CloseHandle(info.Thread)
	windows.CloseHandle(info.Process)
	return nil
}
