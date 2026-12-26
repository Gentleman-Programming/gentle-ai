package shellinstaller

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

// Existing installations record the pre-#6528 four-element npmCommand with the
// managed prefix. The reused-SDK update paths must migrate exactly that value
// to the current two-element command; every other value stays untouched so the
// provisioner verify keeps refusing it.
func TestUserMigrateLegacyNpmCommandRewritesExactLegacy(t *testing.T) {
	root := filepath.Join(t.TempDir(), "install")
	for name, pair := range map[string][2][]string{
		"unix": func() [2][]string {
			c, l := userUnixNpmCommands(root, filepath.Join(root, "prefix"))
			return [2][]string{c, l}
		}(),
		"windows": func() [2][]string { c, l := userWindowsNpmCommands(root); return [2][]string{c, l} }(),
	} {
		current, legacy := pair[0], pair[1]
		if len(current) != 2 || len(legacy) != 4 || legacy[2] != "--prefix" {
			t.Fatalf("%s: unexpected command shapes: current=%v legacy=%v", name, current, legacy)
		}
		settings := filepath.Join(t.TempDir(), "settings.json")
		original, err := json.MarshalIndent(map[string]any{
			"packages":   []string{filepath.Join(root, "prefix", "lib", "node_modules", "gentle-pi")},
			"npmCommand": legacy,
			"theme":      "dark",
		}, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		original = append(original, '\n')
		if err := os.WriteFile(settings, original, 0600); err != nil {
			t.Fatal(err)
		}
		restore, err := userMigrateLegacyNpmCommand(settings, current, legacy)
		if err != nil || restore == nil {
			t.Fatalf("%s: exact legacy npmCommand was not migrated: restorePresent=%v err=%v", name, restore != nil, err)
		}
		data, err := os.ReadFile(settings)
		if err != nil {
			t.Fatal(err)
		}
		var got struct {
			Packages   []string `json:"packages"`
			NpmCommand []string `json:"npmCommand"`
			Theme      string   `json:"theme"`
		}
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatalf("%s: migrated settings are not valid JSON: %v", name, err)
		}
		if !slices.Equal(got.NpmCommand, current) {
			t.Fatalf("%s: npmCommand after migration = %v, want %v", name, got.NpmCommand, current)
		}
		if len(got.Packages) != 1 || got.Packages[0] != filepath.Join(root, "prefix", "lib", "node_modules", "gentle-pi") || got.Theme != "dark" {
			t.Fatalf("%s: unrelated settings changed: %+v", name, got)
		}
		info, err := os.Lstat(settings)
		if err != nil {
			t.Fatal(err)
		}
		// Windows reports 0666 for every writable file; the recorded mode is
		// enforced by the POSIX replacement writer.
		if !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm() != 0600) {
			t.Fatalf("%s: migrated settings mode = %v, want regular 0600", name, info.Mode())
		}
		// A second update run sees the current command and migrates nothing.
		againRestore, err := userMigrateLegacyNpmCommand(settings, current, legacy)
		if err != nil || againRestore != nil {
			t.Fatalf("%s: current npmCommand must not be migrated again: restorePresent=%v err=%v", name, againRestore != nil, err)
		}
		again, err := os.ReadFile(settings)
		if err != nil || string(again) != string(data) {
			t.Fatalf("%s: idempotent migration rewrote settings: %v", name, err)
		}
		// The restore closure puts the recorded bytes back exactly.
		if err := restore(); err != nil {
			t.Fatalf("%s: restore failed: %v", name, err)
		}
		restored, err := os.ReadFile(settings)
		if err != nil || !bytes.Equal(restored, original) {
			t.Fatalf("%s: restore did not return the recorded bytes: %v", name, err)
		}
	}
}

// The restore closure must not overwrite a newer save made after migration:
// it refuses and leaves the file untouched.
func TestUserMigrateLegacyNpmCommandRestoreRefusesNewerSave(t *testing.T) {
	root := filepath.Join(t.TempDir(), "install")
	current, legacy := userWindowsNpmCommands(root)
	settings := filepath.Join(t.TempDir(), "settings.json")
	original, err := json.Marshal(map[string]any{"packages": []string{"npm:gentle-pi"}, "npmCommand": legacy})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings, append(original, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	restore, err := userMigrateLegacyNpmCommand(settings, current, legacy)
	if err != nil || restore == nil {
		t.Fatalf("migration failed: restorePresent=%v err=%v", restore != nil, err)
	}
	var settingsValue map[string]any
	data, err := os.ReadFile(settings)
	if err != nil || json.Unmarshal(data, &settingsValue) != nil {
		t.Fatal(err)
	}
	settingsValue["theme"] = "light"
	newer, err := json.Marshal(settingsValue)
	if err != nil {
		t.Fatal(err)
	}
	newer = append(newer, '\n')
	if err := os.WriteFile(settings, newer, 0600); err != nil {
		t.Fatal(err)
	}
	if err := restore(); err == nil {
		t.Fatal("restore must refuse to overwrite a newer save")
	}
	if kept, err := os.ReadFile(settings); err != nil || !bytes.Equal(kept, newer) {
		t.Fatalf("restore changed a newer save: %v", err)
	}
}

// Only the exact legacy command is migrated. A foreign prefix, extra
// arguments, reordered elements, non-string entries, unrelated shapes,
// malformed JSON and a missing file stay untouched so the provisioner verify
// keeps reporting the refusal.
func TestUserMigrateLegacyNpmCommandLeavesEveryOtherValueUntouched(t *testing.T) {
	root := filepath.Join(t.TempDir(), "install")
	current, legacy := userUnixNpmCommands(root, filepath.Join(root, "prefix"))
	settings := func(npmCommand any) []byte {
		encoded, err := json.Marshal(map[string]any{
			"packages":   []string{"npm:gentle-pi"},
			"npmCommand": npmCommand,
		})
		if err != nil {
			t.Fatal(err)
		}
		return append(encoded, '\n')
	}
	cases := map[string][]byte{
		"foreign-prefix": settings([]string{legacy[0], legacy[1], "--prefix", filepath.Join(root, "foreign")}),
		"extra-argument": settings(append(slices.Clone(legacy), "--global")),
		"reordered":      settings([]string{legacy[1], legacy[0], "--prefix", legacy[3]}),
		"non-string":     settings([]any{legacy[0], legacy[1], legacy[2], 4}),
		"absent":         settings(map[string]any{"packages": []string{"npm:gentle-pi"}}),
		"malformed":      []byte("{\"npmCommand\":"),
		"non-object":     []byte("[\"npm:gentle-pi\"]\n"),
	}
	for name, content := range cases {
		path := filepath.Join(t.TempDir(), name+".json")
		if err := os.WriteFile(path, content, 0600); err != nil {
			t.Fatal(err)
		}
		restore, err := userMigrateLegacyNpmCommand(path, current, legacy)
		if err != nil || restore != nil {
			t.Fatalf("%s: value must stay untouched: restorePresent=%v err=%v", name, restore != nil, err)
		}
		after, err := os.ReadFile(path)
		if err != nil || string(after) != string(content) {
			t.Fatalf("%s: settings bytes changed: %v", name, err)
		}
	}
	missing := filepath.Join(t.TempDir(), "absent", "settings.json")
	if restore, err := userMigrateLegacyNpmCommand(missing, current, legacy); err != nil || restore != nil {
		t.Fatalf("missing settings must be a no-op: restorePresent=%v err=%v", restore != nil, err)
	}
}

// Compare-before-replace refuses to commit over a newer version and replaces
// only the bytes it read.
func TestUserReplaceMigratedSettingsRefusesNewerContent(t *testing.T) {
	settings := filepath.Join(t.TempDir(), "settings.json")
	original := []byte("{\"npmCommand\":[\"legacy\"]}\n")
	migrated := []byte("{\"npmCommand\":[\"current\"]}\n")
	newer := []byte("{\"npmCommand\":[\"legacy\"],\"theme\":\"light\"}\n")
	if err := os.WriteFile(settings, original, 0600); err != nil {
		t.Fatal(err)
	}
	committed, err := userReplaceMigratedSettings(settings, original, migrated, 0600)
	if err != nil || !committed {
		t.Fatalf("matching expected bytes must replace: committed=%v err=%v", committed, err)
	}
	if got, err := os.ReadFile(settings); err != nil || !bytes.Equal(got, migrated) {
		t.Fatalf("replacement differs: %v %q", err, got)
	}
	if err := os.WriteFile(settings, newer, 0600); err != nil {
		t.Fatal(err)
	}
	committed, err = userReplaceMigratedSettings(settings, original, migrated, 0600)
	if err == nil || committed || !errors.Is(err, errUserSettingsNpmCommandChanged) {
		t.Fatalf("stale expected bytes must be refused before commit: committed=%v err=%v", committed, err)
	}
	if got, err := os.ReadFile(settings); err != nil || !bytes.Equal(got, newer) {
		t.Fatalf("newer content was overwritten: %v %q", err, got)
	}
}

func TestUserMigrateLegacyNpmCommandRefusesNonRegularSettings(t *testing.T) {
	root := filepath.Join(t.TempDir(), "install")
	current, legacy := userUnixNpmCommands(root, filepath.Join(root, "prefix"))
	directory := filepath.Join(t.TempDir(), "settings.json")
	if err := os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	if restore, err := userMigrateLegacyNpmCommand(directory, current, legacy); err == nil || restore != nil {
		t.Fatal("a directory at the settings path must be refused, not migrated")
	}
}

// A save observed between the read and the replacement is preserved: the
// migration re-reads the newer bytes and migrates that version instead of
// overwriting the save or failing the update.
func TestUserMigrateLegacyNpmCommandRetriesNewerSave(t *testing.T) {
	root := filepath.Join(t.TempDir(), "install")
	current, legacy := userWindowsNpmCommands(root)
	settings := filepath.Join(t.TempDir(), "settings.json")
	original, err := json.Marshal(map[string]any{
		"packages":   []string{"npm:gentle-pi"},
		"npmCommand": legacy,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings, append(original, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	previous := userLegacyNpmCommandAfterRead
	t.Cleanup(func() { userLegacyNpmCommandAfterRead = previous })
	saves := 0
	userLegacyNpmCommandAfterRead = func(path string) {
		if saves > 0 {
			return
		}
		saves++
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			t.Fatal(readErr)
		}
		var value map[string]any
		if unmarshalErr := json.Unmarshal(data, &value); unmarshalErr != nil {
			t.Fatal(unmarshalErr)
		}
		value["theme"] = "light"
		newer, marshalErr := json.Marshal(value)
		if marshalErr != nil {
			t.Fatal(marshalErr)
		}
		if writeErr := os.WriteFile(path, append(newer, '\n'), 0600); writeErr != nil {
			t.Fatal(writeErr)
		}
	}
	restore, err := userMigrateLegacyNpmCommand(settings, current, legacy)
	if err != nil || restore == nil {
		t.Fatalf("newer save must be re-read and migrated: restorePresent=%v err=%v", restore != nil, err)
	}
	data, err := os.ReadFile(settings)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Theme      string   `json:"theme"`
		NpmCommand []string `json:"npmCommand"`
	}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("migrated settings are not valid JSON: %v", err)
	}
	if got.Theme != "light" || !slices.Equal(got.NpmCommand, current) {
		t.Fatalf("newer save was not preserved with the migration: %+v", got)
	}
}

// A file that keeps changing across every attempt is left for the provisioner
// verify to judge: the migration neither overwrites the saves nor fails the
// update that would trigger a rollback.
func TestUserMigrateLegacyNpmCommandLeavesConstantlyChangingSave(t *testing.T) {
	root := filepath.Join(t.TempDir(), "install")
	current, legacy := userWindowsNpmCommands(root)
	settings := filepath.Join(t.TempDir(), "settings.json")
	original, err := json.Marshal(map[string]any{
		"packages":   []string{"npm:gentle-pi"},
		"npmCommand": legacy,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings, append(original, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	previous := userLegacyNpmCommandAfterRead
	t.Cleanup(func() { userLegacyNpmCommandAfterRead = previous })
	attempts := 0
	userLegacyNpmCommandAfterRead = func(path string) {
		attempts++
		value := map[string]any{
			"packages":   []string{"npm:gentle-pi"},
			"npmCommand": legacy,
			"theme":      fmt.Sprintf("save-%d", attempts),
		}
		encoded, marshalErr := json.Marshal(value)
		if marshalErr != nil {
			t.Fatal(marshalErr)
		}
		if writeErr := os.WriteFile(path, append(encoded, '\n'), 0600); writeErr != nil {
			t.Fatal(writeErr)
		}
	}
	restore, err := userMigrateLegacyNpmCommand(settings, current, legacy)
	if err != nil || restore != nil {
		t.Fatalf("changing file must be left untouched without failing: restorePresent=%v err=%v", restore != nil, err)
	}
	if attempts != userLegacyNpmCommandAttempts {
		t.Fatalf("attempts = %d, want %d", attempts, userLegacyNpmCommandAttempts)
	}
	data, err := os.ReadFile(settings)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Theme      string   `json:"theme"`
		NpmCommand []string `json:"npmCommand"`
	}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("untouched settings are not valid JSON: %v", err)
	}
	if got.Theme != fmt.Sprintf("save-%d", attempts) || !slices.Equal(got.NpmCommand, legacy) {
		t.Fatalf("migration overwrote the save: %+v", got)
	}
}

// Only siblings carrying this migration's own output are recognized and
// removed; anything else is left for the refusal diagnostic.
func TestUserMigrationSiblingRecognized(t *testing.T) {
	replacement := []byte("{\n  \"packages\": [\"npm:gentle-pi\"],\n  \"npmCommand\": [\"/node\", \"/npm-cli.js\"]\n}\n")
	cases := []struct {
		name    string
		content []byte
		want    bool
	}{
		{"exact", replacement, true},
		{"same-command-other-preferences", []byte("{\"packages\":[\"npm:gentle-pi\"],\"npmCommand\":[\"/node\",\"/npm-cli.js\"],\"theme\":\"light\"}\n"), true},
		{"other-command", []byte("{\"packages\":[\"npm:gentle-pi\"],\"npmCommand\":[\"/node\",\"/npm-cli.js\",\"--prefix\",\"/foreign\"]}\n"), false},
		{"not-json", []byte("foreign\n"), false},
		{"not-settings", []byte("{\"other\":true}\n"), false},
	}
	for _, c := range cases {
		path := filepath.Join(t.TempDir(), c.name)
		if err := os.WriteFile(path, c.content, 0600); err != nil {
			t.Fatal(err)
		}
		got, err := userMigrationSiblingRecognized(path, replacement)
		if err != nil || got != c.want {
			t.Fatalf("%s: recognized=%v err=%v want %v", c.name, got, err, c.want)
		}
	}
}
