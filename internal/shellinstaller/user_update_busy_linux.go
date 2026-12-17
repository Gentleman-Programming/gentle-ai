package shellinstaller

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

func userShellProcesses(root string) ([]string, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	supervisor := filepath.Join(root, "supervisor")
	node := filepath.Join(root, "runtime/node/bin/node")
	// PNPM's bin/node is a link into its private, versioned package store.
	home := filepath.Join(root, "pnpm")
	pnpm, err := filepath.EvalSymlinks(filepath.Join(home, "bin/node"))
	if err != nil || !strings.HasPrefix(pnpm, home+"/") {
		pnpm = ""
	}
	var holders []string
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid == os.Getpid() {
			continue
		}
		info, err := entry.Info()
		if err != nil || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
			continue
		}
		// A process can exit between enumeration and readlink. Protected
		// processes also provide no evidence of a target executable.
		path, err := os.Readlink(filepath.Join("/proc", entry.Name(), "exe"))
		if err == nil && (path == supervisor || path == node || path == pnpm) {
			holders = append(holders, fmt.Sprintf("%s (PID %d)", filepath.Base(path), pid))
		}
	}
	return holders, nil
}
