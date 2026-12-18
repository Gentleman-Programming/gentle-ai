package shellinstaller

import (
	"encoding/json"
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
		if err := os.WriteFile(settings, append(original, '\n'), 0600); err != nil {
			t.Fatal(err)
		}
		migrated, err := userMigrateLegacyNpmCommand(settings, current, legacy)
		if err != nil || !migrated {
			t.Fatalf("%s: exact legacy npmCommand was not migrated: migrated=%v err=%v", name, migrated, err)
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
		migrated, err = userMigrateLegacyNpmCommand(settings, current, legacy)
		if err != nil || migrated {
			t.Fatalf("%s: current npmCommand must not be migrated again: migrated=%v err=%v", name, migrated, err)
		}
		again, err := os.ReadFile(settings)
		if err != nil || string(again) != string(data) {
			t.Fatalf("%s: idempotent migration rewrote settings: %v", name, err)
		}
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
		"non-string":     settings([]string{legacy[0], legacy[1]}),
		"absent":         settings(map[string]any{"packages": []string{"npm:gentle-pi"}}),
		"malformed":      []byte("{\"npmCommand\":"),
		"non-object":     []byte("[\"npm:gentle-pi\"]\n"),
	}
	// A numeric legacy element serializes as non-string and must never match.
	cases["non-string"] = settings([]any{legacy[0], legacy[1], legacy[2], 4})
	for name, content := range cases {
		path := filepath.Join(t.TempDir(), name+".json")
		if err := os.WriteFile(path, content, 0600); err != nil {
			t.Fatal(err)
		}
		migrated, err := userMigrateLegacyNpmCommand(path, current, legacy)
		if err != nil || migrated {
			t.Fatalf("%s: value must stay untouched: migrated=%v err=%v", name, migrated, err)
		}
		after, err := os.ReadFile(path)
		if err != nil || string(after) != string(content) {
			t.Fatalf("%s: settings bytes changed: %v", name, err)
		}
	}
	missing := filepath.Join(t.TempDir(), "absent", "settings.json")
	if migrated, err := userMigrateLegacyNpmCommand(missing, current, legacy); err != nil || migrated {
		t.Fatalf("missing settings must be a no-op: migrated=%v err=%v", migrated, err)
	}
}

func TestUserMigrateLegacyNpmCommandRefusesNonRegularSettings(t *testing.T) {
	root := filepath.Join(t.TempDir(), "install")
	current, legacy := userUnixNpmCommands(root, filepath.Join(root, "prefix"))
	directory := filepath.Join(t.TempDir(), "settings.json")
	if err := os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := userMigrateLegacyNpmCommand(directory, current, legacy); err == nil {
		t.Fatal("a directory at the settings path must be refused, not migrated")
	}
}
