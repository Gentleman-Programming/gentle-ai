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
// longer match the selected settings file, so a newer save is never
// overwritten. It re-inspects the physical file immediately before the
// replacement is committed.
func userRequireSettingsUnchanged(path string, expected []byte) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("settings changed during legacy npmCommand migration: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() != int64(len(expected)) {
		return errors.New("settings changed during legacy npmCommand migration; refusing to overwrite newer content")
	}
	current, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("settings re-read during legacy npmCommand migration: %w", err)
	}
	if !bytes.Equal(current, expected) {
		return errors.New("settings changed during legacy npmCommand migration; refusing to overwrite newer content")
	}
	return nil
}

// userMigrateLegacyNpmCommand rewrites, in place and atomically, a settings
// file whose npmCommand is exactly the pre-#6528 legacy command into the
// current two-element command, keeping its recorded mode, and only if the file
// still holds the bytes it read. It returns a restore closure that puts the
// original bytes back only while the file still holds the migrated bytes; the
// closure is nil when nothing migrated. A missing file is a no-op; a
// non-regular or oversized file is refused. Every value that is not the exact
// legacy command stays untouched so the provisioner verify keeps refusing it.
func userMigrateLegacyNpmCommand(settingsPath string, current, legacy []string) (restore func() error, err error) {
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
	mode := info.Mode().Perm()
	if err := userReplaceMigratedSettings(settingsPath, data, migrated, mode); err != nil {
		return nil, fmt.Errorf("legacy npmCommand replace: %w", err)
	}
	return func() error {
		return userReplaceMigratedSettings(settingsPath, migrated, data, mode)
	}, nil
}
