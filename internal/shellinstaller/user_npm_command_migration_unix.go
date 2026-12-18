//go:build linux || darwin

package shellinstaller

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// userMigrateDirectorySync is the directory sync run after a migration
// rename; tests replace it to observe the committed-write error path.
var userMigrateDirectorySync = userDirectorySync

// userReplaceMigratedSettings replaces one settings file with the migrated
// bytes in a single rename, preserving the recorded mode. The replacement is
// prepared as an exclusive 0600 sibling, then the selected settings file is
// re-read and must still hold the expected bytes before the rename commits;
// any observed newer save is refused and the sibling removed. A sibling left by
// an interrupted migration is recovered only when it is recognized as this
// migration's own output; any unrecognized entry is refused with its path so
// the operator can verify and remove it. Committed reports whether the rename
// already took effect, even when the following directory sync fails.
func userReplaceMigratedSettings(path string, expected, replacement []byte, mode fs.FileMode) (bool, error) {
	if mode == 0 {
		mode = 0600
	}
	if mode&0022 != 0 {
		return false, os.ErrPermission
	}
	temporary := path + ".gentle-npm-command"
	if _, err := os.Lstat(temporary); err == nil {
		recognized, recognizeErr := userMigrationSiblingRecognized(temporary, replacement)
		if recognizeErr != nil {
			return false, fmt.Errorf("interrupted migration sibling %q: %w", temporary, recognizeErr)
		}
		if !recognized {
			return false, fmt.Errorf("migration sibling %q is occupied by an unrecognized file; inspect it, and if it is a leftover from an interrupted Gentle Shell update remove it before retrying", temporary)
		}
		if err := os.Remove(temporary); err != nil {
			return false, fmt.Errorf("remove interrupted migration sibling %q: %w", temporary, err)
		}
	} else if !os.IsNotExist(err) {
		return false, err
	}
	file, err := os.OpenFile(temporary, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return false, err
	}
	_, writeErr := file.Write(replacement)
	err = errors.Join(writeErr, userSync(file), file.Close(), os.Chmod(temporary, mode))
	if err == nil {
		err = userRequireSettingsUnchanged(path, expected)
	}
	if err == nil {
		if renameErr := os.Rename(temporary, path); renameErr != nil {
			err = renameErr
		} else {
			// The new bytes are live; a tail failure must keep committed true
			// and leave the caller's restore closure available.
			return true, userMigrateDirectorySync(filepath.Dir(path))
		}
	}
	return false, errors.Join(err, os.Remove(temporary))
}
