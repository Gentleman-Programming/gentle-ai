//go:build windows

package shellinstaller

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// When a rename or removal under an installation stays busy, the installer asks
// the Windows Restart Manager which processes hold files under the root so the
// error can name them. This is diagnostic only: nothing here stops, signals or
// kills a process. The walk and the registration are bounded so a large tree
// (tens of thousands of files) never makes the final failure slow, and the
// whole enumeration runs once, on the final failure, never on a retry.
type userWindowsLockHolder struct {
	PID  uint32
	Name string
}

var (
	// userWindowsLockHolders is the enumerator the busy retry consults on its
	// final failure; tests replace it.
	userWindowsLockHolders = userWindowsRestartManagerHolders

	userWindowsLockHolderFileLimit  = 4096
	userWindowsLockHolderEntryLimit = 16384
)

const userWindowsLockHolderChunk = 256

var (
	userWindowsRstrtmgr             = windows.NewLazySystemDLL("rstrtmgr.dll")
	userWindowsRmStartSession       = userWindowsRstrtmgr.NewProc("RmStartSession")
	userWindowsRmRegisterResources  = userWindowsRstrtmgr.NewProc("RmRegisterResources")
	userWindowsRmGetList            = userWindowsRstrtmgr.NewProc("RmGetList")
	userWindowsRmEndSession         = userWindowsRstrtmgr.NewProc("RmEndSession")
	userWindowsRmSessionKeyChars    = 32 + 1 // CCH_RM_SESSION_KEY + terminator
	userWindowsRmGetListMaxAttempts = 4
)

// userWindowsRmUniqueProcess mirrors RM_UNIQUE_PROCESS.
type userWindowsRmUniqueProcess struct {
	ProcessID        uint32
	ProcessStartTime windows.Filetime
}

// userWindowsRmProcessInfo mirrors RM_PROCESS_INFO (668 bytes, 4-byte aligned).
type userWindowsRmProcessInfo struct {
	Process          userWindowsRmUniqueProcess
	AppName          [256]uint16 // CCH_RM_MAX_APP_NAME + 1
	ServiceShortName [64]uint16  // CCH_RM_MAX_SVC_NAME + 1
	ApplicationType  uint32
	AppStatus        uint32
	TSSessionID      uint32
	Restartable      int32
}

// userWindowsHolderNames renders the holders as "name (PID n)" entries joined
// by ", ".
func userWindowsHolderNames(holders []userWindowsLockHolder) string {
	names := make([]string, 0, len(holders))
	for _, holder := range holders {
		names = append(names, fmt.Sprintf("%s (PID %d)", holder.Name, holder.PID))
	}
	return strings.Join(names, ", ")
}

// userWindowsBusyError builds the final busy error. Holder enumeration only
// appends to the existing message: when it fails the message is unchanged.
// Otherwise it names the holders it found and always adds the
// working-directory case Restart Manager cannot see, because a named holder
// does not rule out a second process whose working directory is inside root.
// Independently of Restart Manager it names the processes whose executable
// image lives under root: those are the gentle-shell processes that block a
// directory rename while running from the installation.
func userWindowsBusyError(root string, cause error) error {
	message := fmt.Sprintf("a file under %s is still in use by another program (for example an antivirus scan or an open editor or terminal); close it and retry", root)
	if holders, err := userWindowsLockHolders(root); err == nil {
		if len(holders) > 0 {
			message += fmt.Sprintf("; processes holding files under %s: %s", root, userWindowsHolderNames(holders))
		}
		message += fmt.Sprintf("; a program may also be running with its working directory inside %s (for example a terminal or a WSL session)", root)
	}
	if own, err := userWindowsOwnProcesses(root); err == nil && len(own) > 0 {
		message += fmt.Sprintf("; gentle-shell is still running from %s: %s; exit gentle-shell and run the update from a terminal outside it", root, userWindowsHolderNames(own))
	}
	return fmt.Errorf("%w; %s", cause, message)
}

// userWindowsLockHolderCandidates lists up to fileLimit regular files under
// root, visiting at most entryLimit entries. Unreadable entries are skipped;
// symbolic links and junctions are not followed.
func userWindowsLockHolderCandidates(root string, fileLimit, entryLimit int) []string {
	var files []string
	visited := 0
	_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		visited++
		if visited > entryLimit || len(files) >= fileLimit {
			return fs.SkipAll
		}
		if err != nil {
			if entry != nil && entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if entry.Type().IsRegular() {
			files = append(files, path)
		}
		return nil
	})
	return files
}

// userWindowsRestartManagerHolders asks Restart Manager which processes hold
// the bounded candidate files under root. It returns the holders sorted by PID
// with duplicates removed, or an error when Restart Manager is unavailable or
// fails.
func userWindowsRestartManagerHolders(root string) ([]userWindowsLockHolder, error) {
	files := userWindowsLockHolderCandidates(root, userWindowsLockHolderFileLimit, userWindowsLockHolderEntryLimit)
	if len(files) == 0 {
		return nil, nil
	}
	if err := userWindowsRstrtmgr.Load(); err != nil {
		return nil, err
	}
	var session uint32
	key := make([]uint16, userWindowsRmSessionKeyChars)
	if code, _, _ := userWindowsRmStartSession.Call(uintptr(unsafe.Pointer(&session)), 0, uintptr(unsafe.Pointer(&key[0]))); code != 0 {
		return nil, fmt.Errorf("RmStartSession: %w", windows.Errno(code))
	}
	defer userWindowsRmEndSession.Call(uintptr(session))

	for start := 0; start < len(files); start += userWindowsLockHolderChunk {
		end := min(start+userWindowsLockHolderChunk, len(files))
		names := make([]*uint16, 0, end-start)
		for _, file := range files[start:end] {
			name, err := windows.UTF16PtrFromString(file)
			if err != nil {
				continue
			}
			names = append(names, name)
		}
		if len(names) == 0 {
			continue
		}
		code, _, _ := userWindowsRmRegisterResources.Call(uintptr(session), uintptr(len(names)), uintptr(unsafe.Pointer(&names[0])), 0, 0, 0, 0)
		if code != 0 {
			return nil, fmt.Errorf("RmRegisterResources: %w", windows.Errno(code))
		}
	}

	infos, err := userWindowsRmList(session)
	if err != nil {
		return nil, err
	}
	seen := make(map[uint32]bool, len(infos))
	holders := make([]userWindowsLockHolder, 0, len(infos))
	for _, info := range infos {
		pid := info.Process.ProcessID
		if pid == 0 || seen[pid] {
			continue
		}
		seen[pid] = true
		name := userWindowsProcessImageName(pid)
		if name == "" {
			name = windows.UTF16ToString(info.AppName[:])
		}
		if name == "" {
			name = "unknown process"
		}
		holders = append(holders, userWindowsLockHolder{PID: pid, Name: name})
	}
	sort.Slice(holders, func(i, j int) bool { return holders[i].PID < holders[j].PID })
	return holders, nil
}

// userWindowsRmList calls RmGetList, growing the buffer while Restart Manager
// reports ERROR_MORE_DATA.
func userWindowsRmList(session uint32) ([]userWindowsRmProcessInfo, error) {
	var needed, count uint32
	var reasons uint32
	infos := make([]userWindowsRmProcessInfo, 0)
	for attempt := 0; attempt < userWindowsRmGetListMaxAttempts; attempt++ {
		count = uint32(len(infos))
		var buffer uintptr
		if count > 0 {
			buffer = uintptr(unsafe.Pointer(&infos[0]))
		}
		code, _, _ := userWindowsRmGetList.Call(uintptr(session), uintptr(unsafe.Pointer(&needed)), uintptr(unsafe.Pointer(&count)), buffer, uintptr(unsafe.Pointer(&reasons)))
		switch windows.Errno(code) {
		case 0:
			return infos[:min(count, uint32(len(infos)))], nil
		case windows.ERROR_MORE_DATA:
			// A process can start holding a file between calls; leave headroom.
			infos = make([]userWindowsRmProcessInfo, needed+4)
		default:
			return nil, fmt.Errorf("RmGetList: %w", windows.Errno(code))
		}
	}
	return nil, errors.New("RmGetList: holder list kept growing")
}

// userWindowsProcessImagePath returns the full executable path of pid, or ""
// when the process cannot be queried.
func userWindowsProcessImagePath(pid uint32) string {
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(process)
	buffer := make([]uint16, windows.MAX_LONG_PATH)
	size := uint32(len(buffer))
	if err := windows.QueryFullProcessImageName(process, 0, &buffer[0], &size); err != nil {
		return ""
	}
	return windows.UTF16ToString(buffer[:size])
}

// userWindowsProcessImageName returns the executable base name of pid, or ""
// when the process cannot be queried.
func userWindowsProcessImageName(pid uint32) string {
	path := userWindowsProcessImagePath(pid)
	if path == "" {
		return ""
	}
	return filepath.Base(path)
}

// userWindowsOwnProcesses is the enumerator the busy retry consults for the
// gentle-shell processes that run from the installation; tests replace it.
var userWindowsOwnProcesses = userWindowsRunningUnder

// userWindowsRunningUnder returns the processes whose executable image lives
// under root. Restart Manager reports file-lock holders but cannot see a
// process whose working directory is inside root, which is exactly what
// blocks renaming a directory on Windows. The image path is a reliable proxy
// for the gentle-shell processes started from the installation. Diagnostic
// only: nothing here stops, signals or kills a process.
func userWindowsRunningUnder(root string) ([]userWindowsLockHolder, error) {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snapshot)
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snapshot, &entry); err != nil {
		return nil, err
	}
	seen := make(map[uint32]bool)
	holders := make([]userWindowsLockHolder, 0)
	for {
		pid := entry.ProcessID
		if pid != 0 && !seen[pid] {
			if image := userWindowsProcessImagePath(pid); image != "" && userWindowsPathUnder(image, rootAbs) {
				seen[pid] = true
				name := filepath.Base(image)
				if name == "" {
					name = windows.UTF16ToString(entry.ExeFile[:])
				}
				if name == "" {
					name = "unknown process"
				}
				holders = append(holders, userWindowsLockHolder{PID: pid, Name: name})
			}
		}
		if err := windows.Process32Next(snapshot, &entry); err != nil {
			break
		}
	}
	sort.Slice(holders, func(i, j int) bool { return holders[i].PID < holders[j].PID })
	return holders, nil
}

// userWindowsPathUnder reports whether path is a file strictly under root.
// Windows paths are compared case-insensitively so a differently-cased drive
// or root spelling never hides a holder.
func userWindowsPathUnder(path, root string) bool {
	p := filepath.Clean(path)
	r := filepath.Clean(root)
	if strings.EqualFold(p, r) {
		return false
	}
	return strings.HasPrefix(strings.ToLower(p), strings.ToLower(r)+string(filepath.Separator))
}
