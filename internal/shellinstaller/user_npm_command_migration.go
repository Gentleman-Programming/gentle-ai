package shellinstaller

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
)

// userSettingsNpmCommandBound mirrors the provisioner settings read bound for
// the one file the legacy npmCommand migration inspects.
const userSettingsNpmCommandBound = 33554432

// userLegacyNpmCommandAttempts bounds how many times the migration re-reads a
// settings file that changed while it was being replaced. A save observed by
// the compare-before-replace check is preserved by migrating the newer bytes
// on the next attempt instead of being overwritten or failing the update.
const userLegacyNpmCommandAttempts = 3

// errUserSettingsNpmCommandChanged marks a replacement refused because the
// selected settings file no longer holds the bytes it was read from.
var errUserSettingsNpmCommandChanged = errors.New("settings changed during legacy npmCommand migration")

// userLegacyNpmCommandAfterRead is a test seam observed after each read of
// the settings file, before its replacement is prepared.
var userLegacyNpmCommandAfterRead func(settingsPath string)

// userUnixNpmCommands returns the current two-element npmCommand and the exact
// pre-#6528 legacy four-element command, which appended the managed prefix as
// `--prefix`, for one Unix installation layout. finalRoot is the published
// installation root; finalPrefix is the published managed prefix, which for
// Shared mode is the Shared prefix.
func userUnixNpmCommands(finalRoot, finalPrefix string) (current, legacy []string) {
	current = []string{
		filepath.Join(finalRoot, "runtime/node/bin/node"),
		filepath.Join(finalRoot, "runtime/node/lib/node_modules/npm/bin/npm-cli.js"),
	}
	return current, append(slices.Clone(current), "--prefix", finalPrefix)
}

// userWindowsNpmCommands returns the current two-element npmCommand and the
// exact pre-#6528 legacy four-element command of one Windows installation
// layout. finalRoot is the published installation root, which owns the managed
// prefix.
func userWindowsNpmCommands(finalRoot string) (current, legacy []string) {
	current = []string{
		filepath.Join(finalRoot, "runtime/node/node.exe"),
		filepath.Join(finalRoot, "runtime/node/node_modules/npm/bin/npm-cli.js"),
	}
	return current, append(slices.Clone(current), "--prefix", filepath.Join(finalRoot, "prefix"))
}

// userMigratedSettings returns the settings bytes with the legacy npmCommand
// replaced by the current command. It reports false, leaving the value as
// recorded, for every other command: a foreign prefix, extra arguments,
// reordered or non-string elements, an absent key, a non-object document or
// malformed JSON. Those stay for the provisioner verify to refuse.
func userMigratedSettings(data []byte, current, legacy []string) ([]byte, bool) {
	var settings map[string]json.RawMessage
	if err := json.Unmarshal(data, &settings); err != nil || settings == nil {
		return nil, false
	}
	recorded, ok := settings["npmCommand"]
	if !ok {
		return nil, false
	}
	var command []string
	if err := json.Unmarshal(recorded, &command); err != nil || !slices.Equal(command, legacy) {
		return nil, false
	}
	encoded, err := json.Marshal(current)
	if err != nil {
		return nil, false
	}
	settings["npmCommand"] = encoded
	migrated, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return nil, false
	}
	return append(migrated, '\n'), true
}

// userRequireSettingsUnchanged refuses a replacement whose expected bytes no
// longer match the selected settings file, so a save observed by this check is
// never overwritten. It re-inspects the physical file immediately before the
// replacement is committed; it does not serialize with external editors or
// independently launched Pi writers.
func userRequireSettingsUnchanged(path string, expected []byte) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("%w: %v", errUserSettingsNpmCommandChanged, err)
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() != int64(len(expected)) {
		return fmt.Errorf("%w: refusing to overwrite newer content", errUserSettingsNpmCommandChanged)
	}
	current, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("%w: %v", errUserSettingsNpmCommandChanged, err)
	}
	if !bytes.Equal(current, expected) {
		return fmt.Errorf("%w: refusing to overwrite newer content", errUserSettingsNpmCommandChanged)
	}
	return nil
}

// userMigrationSiblingRecognized reports whether path holds this migration's
// own output for replacement: a bounded regular non-symlink file whose bytes
// equal replacement or whose settings object records the same npmCommand.
// Unrecognized entries are never removed.
func userMigrationSiblingRecognized(path string, replacement []byte) (bool, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() > userSettingsNpmCommandBound {
		return false, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	if bytes.Equal(data, replacement) {
		return true, nil
	}
	var recorded, wanted map[string]json.RawMessage
	if json.Unmarshal(data, &recorded) != nil || recorded == nil || json.Unmarshal(replacement, &wanted) != nil || wanted == nil {
		return false, nil
	}
	if _, ok := recorded["packages"]; !ok {
		return false, nil
	}
	gotRaw, ok := recorded["npmCommand"]
	if !ok {
		return false, nil
	}
	var got, want []string
	wantRaw, ok := wanted["npmCommand"]
	if !ok || json.Unmarshal(gotRaw, &got) != nil || json.Unmarshal(wantRaw, &want) != nil {
		return false, nil
	}
	return slices.Equal(got, want), nil
}

// userMigrateLegacyNpmCommand rewrites, in place and atomically, a settings
// file whose npmCommand is exactly the pre-#6528 legacy command into the
// current two-element command, keeping its recorded mode, and only if the file
// still holds the bytes it read. A newer save observed by that check is
// re-read and migrated on the next attempt within a bounded number of
// attempts; a file that keeps changing is left untouched instead of failing
// the update or overwriting the save.
//
// It returns a restore closure whenever a replacement committed, even when the
// following directory sync or readback failed, so callers can undo the write
// while the file still holds the migrated bytes. The closure is nil when
// nothing migrated. A missing file is a no-op; a non-regular or oversized file
// is refused. Every value that is not the exact legacy command stays untouched
// so the provisioner verify keeps refusing it.
func userMigrateLegacyNpmCommand(settingsPath string, current, legacy []string) (restore func() error, err error) {
	for attempt := 0; attempt < userLegacyNpmCommandAttempts; attempt++ {
		info, err := os.Lstat(settingsPath)
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		if err != nil {
			return nil, fmt.Errorf("legacy npmCommand inspection: %w", err)
		}
		if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("legacy npmCommand settings %q is not a regular file", settingsPath)
		}
		if info.Size() > userSettingsNpmCommandBound {
			return nil, fmt.Errorf("legacy npmCommand settings %q exceeds the file bound", settingsPath)
		}
		data, err := os.ReadFile(settingsPath)
		if err != nil {
			return nil, fmt.Errorf("legacy npmCommand read: %w", err)
		}
		migrated, ok := userMigratedSettings(data, current, legacy)
		if !ok {
			return nil, nil
		}
		if userLegacyNpmCommandAfterRead != nil {
			userLegacyNpmCommandAfterRead(settingsPath)
		}
		mode := info.Mode().Perm()
		committed, replaceErr := userReplaceMigratedSettings(settingsPath, data, migrated, mode)
		restore := func() error {
			_, restoreErr := userReplaceMigratedSettings(settingsPath, migrated, data, mode)
			return restoreErr
		}
		if replaceErr == nil {
			if committed {
				return restore, nil
			}
			return nil, fmt.Errorf("legacy npmCommand replace: replacement was not committed")
		}
		if committed {
			return restore, fmt.Errorf("legacy npmCommand replace: %w", replaceErr)
		}
		if errors.Is(replaceErr, errUserSettingsNpmCommandChanged) {
			continue
		}
		return nil, fmt.Errorf("legacy npmCommand replace: %w", replaceErr)
	}
	// The file kept changing across every attempt; leave it untouched for the
	// provisioner verify to judge instead of failing the update.
	return nil, nil
}
