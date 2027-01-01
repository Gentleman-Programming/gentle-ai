//go:build unix

package reviewtransaction

import (
	"fmt"
	"os"
	"syscall"
)

func maintenanceIdentity(_ *os.File, info os.FileInfo) string {
	stat := info.Sys().(*syscall.Stat_t)
	if !info.IsDir() && stat.Nlink != 1 {
		return ""
	}
	return fmt.Sprintf("%d:%d", stat.Dev, stat.Ino)
}
