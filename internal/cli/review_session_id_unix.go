//go:build unix

package cli

import (
	"fmt"
	"syscall"
)

func reviewDirectoryID(path string) (string, error) {
	var stat syscall.Stat_t
	if err := syscall.Stat(path, &stat); err != nil {
		return "", err
	}
	return fmt.Sprintf("%d:%d", stat.Dev, stat.Ino), nil
}
