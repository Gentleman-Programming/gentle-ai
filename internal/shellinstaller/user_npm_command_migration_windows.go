//go:build windows

package shellinstaller

import "io/fs"

// userReplaceMigratedSettings replaces one settings file with the migrated
// bytes through the owned Windows replacement writer, which verifies parent
// custody, writes and reads back the replacement, then renames it over the
// previous settings.
func userReplaceMigratedSettings(path string, data []byte, _ fs.FileMode) error {
	return userWindowsReplaceFile(path, data)
}
