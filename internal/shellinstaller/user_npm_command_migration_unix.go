//go:build linux || darwin

package shellinstaller

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// userReplaceMigratedSettings replaces one settings file with the migrated
// bytes in a single rename, preserving the recorded mode. The replacement is
// prepared as an exclusive 0600 sibling, then the selected settings file is
// re-read and must still hold the expected bytes before the rename commits;
// any newer save is refused and the sibling removed.
func userReplaceMigratedSettings(path string, expected, replacement []byte, mode fs.FileMode) error {
	if mode == 0 {
		mode = 0600
	}
	if mode&0022 != 0 {
		return os.ErrPermission
	}
	temporary := path + ".gentle-npm-command"
	if _, err := os.Lstat(temporary); !os.IsNotExist(err) {
		return fmt.Errorf("migration path %q is occupied", temporary)
	}
	file, err := os.OpenFile(temporary, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(replacement)
	err = errors.Join(writeErr, userSync(file), file.Close(), os.Chmod(temporary, mode))
	if err == nil {
		err = userRequireSettingsUnchanged(path, expected)
	}
	if err == nil {
		err = os.Rename(temporary, path)
	}
	if err != nil {
		return errors.Join(err, os.Remove(temporary))
	}
	return userDirectorySync(filepath.Dir(path))
}
