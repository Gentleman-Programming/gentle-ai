package reviewtransaction

import (
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

func maintenanceIdentity(file *os.File, info os.FileInfo) string {
	var stat windows.ByHandleFileInformation
	// guard:population maintenance-windows-links fail-closed: require handle metadata and a single link for non-directory files.
	if windows.GetFileInformationByHandle(windows.Handle(file.Fd()), &stat) != nil || (!info.IsDir() && stat.NumberOfLinks != 1) {
		return ""
	}
	return fmt.Sprintf("%d:%d:%d", stat.VolumeSerialNumber, stat.FileIndexHigh, stat.FileIndexLow)
}
