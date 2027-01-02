//go:build windows

package shellinstaller

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// userWindowsMigrationReadback is the post-rename readback of a migration
// replacement; tests replace it to observe the committed-write error path.
var userWindowsMigrationReadback = userWindowsRead

// userReplaceMigratedSettings replaces one settings file with the migrated
// bytes through the owned Windows writer: parent custody is verified, the
// replacement is written as an exclusive sibling, the selected settings file
// is re-read and must still hold the expected bytes before the rename commits,
// and the result is read back. Any observed newer save is refused and the
// sibling removed. Committed reports whether the rename already took effect,
// even when the following readback fails.
func userReplaceMigratedSettings(path string, expected, replacement []byte, _ fs.FileMode) (bool, error) {
	parent := filepath.Dir(path)
	if _, err := userWindowsIdentity(parent, true); err != nil {
		return false, err
	}
	staged := path + ".replace-new"
	if err := userWindowsRemoveBusy(parent, staged); err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if err := userWindowsReplaceWrite(staged, replacement); err != nil {
		return false, errors.Join(err, userWindowsOverlayRemoveIfPresent(staged))
	}
	if err := userRequireSettingsUnchanged(path, expected); err != nil {
		return false, errors.Join(err, userWindowsOverlayRemoveIfPresent(staged))
	}
	if err := userWindowsRenameBusy(parent, staged, path); err != nil {
		return false, errors.Join(err, userWindowsOverlayRemoveIfPresent(staged))
	}
	actual, err := userWindowsMigrationReadback(path, int64(len(replacement)))
	if err != nil || !bytes.Equal(actual, replacement) {
		return true, errors.Join(err, fmt.Errorf("Windows legacy npmCommand readback differs for %q", path))
	}
	return true, nil
}
