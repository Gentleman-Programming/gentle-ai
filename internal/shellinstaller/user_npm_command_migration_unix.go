//go:build linux || darwin

package shellinstaller

import (
	"io/fs"
	"os"
)

// userReplaceMigratedSettings replaces one settings file with the migrated
// bytes in a single rename, preserving the recorded mode, through the agent's
// existing exclusive replacement writer.
func userReplaceMigratedSettings(path string, data []byte, mode fs.FileMode) error {
	if mode == 0 {
		mode = 0600
	}
	if mode&0022 != 0 {
		return os.ErrPermission
	}
	return userAgentReplaceFile(path, data, mode)
}
