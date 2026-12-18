//go:build windows

package shellinstaller

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// A Windows manage-screen update that reuses the SDK (for example CodeGraph or
// Context7 only) publishes the staged agent tree. A settings.json recorded by a
// pre-#6528 installation still carries the four-element npmCommand with the
// managed prefix; the stage must migrate exactly that value before publication
// so the post-publication verify accepts the reused SDK. Every other value
// stays untouched for verify to refuse.
func TestUserWindowsReuseComponentsMigratesLegacyNpmCommand(t *testing.T) {
	destination := filepath.Join(t.TempDir(), "published")
	current, legacy := userWindowsNpmCommands(destination)
	scope, err := userInstallScopeOf(UserInstallRequest{Scope: UserComponentSupervisor})
	if err != nil || !scope.reused[UserComponentSDK] {
		t.Fatalf("supervisor-only scope must reuse the SDK: %+v %v", scope, err)
	}
	settings := func(command []string) []byte {
		encoded, err := json.MarshalIndent(map[string]any{
			"packages":   []string{filepath.Join(destination, "prefix/node_modules/gentle-pi")},
			"npmCommand": command,
		}, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		return append(encoded, '\n')
	}
	for name, command := range map[string][]string{
		"legacy":         legacy,
		"foreign-prefix": append(slices.Clone(current), "--prefix", filepath.Join(destination, "foreign")),
		"changed":        {"R:\\Foreign Executable"},
	} {
		backup, _ := writeReuseBackup(t, "node.zip", "fd.zip", "rg.zip")
		if err := os.MkdirAll(filepath.Join(backup, "agent"), 0700); err != nil {
			t.Fatal(err)
		}
		recorded := settings(command)
		if err := os.WriteFile(filepath.Join(backup, "agent", "settings.json"), recorded, 0600); err != nil {
			t.Fatal(err)
		}
		stage := filepath.Join(t.TempDir(), "stage")
		if err := os.MkdirAll(filepath.Join(stage, "runtime", "archives"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(stage, "config"), 0700); err != nil {
			t.Fatal(err)
		}
		req := UserInstallRequest{Destination: destination, Mode: "separate", Scope: UserComponentSupervisor}
		if err := userWindowsReuseComponents(context.Background(), stage, backup, &userWindowsManifest{}, req, scope, false); err != nil {
			t.Fatalf("%s: reuse failed: %v", name, err)
		}
		staged, err := os.ReadFile(filepath.Join(stage, "agent", "settings.json"))
		if err != nil {
			t.Fatalf("%s: staged settings missing: %v", name, err)
		}
		var got struct {
			Packages   []string `json:"packages"`
			NpmCommand []string `json:"npmCommand"`
		}
		if err := json.Unmarshal(staged, &got); err != nil {
			t.Fatalf("%s: staged settings are not valid JSON: %v", name, err)
		}
		if name == "legacy" {
			if !slices.Equal(got.NpmCommand, current) {
				t.Fatalf("legacy npmCommand was not migrated in the stage: %v", got.NpmCommand)
			}
			if len(got.Packages) != 1 || got.Packages[0] != filepath.Join(destination, "prefix/node_modules/gentle-pi") {
				t.Fatalf("legacy migration changed packages: %v", got.Packages)
			}
			continue
		}
		if !bytes.Equal(staged, recorded) {
			t.Fatalf("%s: non-legacy npmCommand must stay untouched for verify to refuse: %s", name, staged)
		}
	}
}

// A replacement that already renamed but failed its readback is committed:
// the migration keeps its restore closure available so a Shared update can
// undo it before publication commits.
func TestUserMigrateLegacyNpmCommandKeepsRestoreAfterCommittedReadbackFailure(t *testing.T) {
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
	original = append(original, '\n')
	if err := os.WriteFile(settings, original, 0600); err != nil {
		t.Fatal(err)
	}
	previous := userWindowsMigrationReadback
	t.Cleanup(func() { userWindowsMigrationReadback = previous })
	failures := 1
	userWindowsMigrationReadback = func(path string, bound int64) ([]byte, error) {
		if failures > 0 {
			failures--
			return nil, errors.New("injected readback failure")
		}
		return previous(path, bound)
	}
	restore, err := userMigrateLegacyNpmCommand(settings, current, legacy)
	if err == nil || restore == nil {
		t.Fatalf("committed replacement with readback failure must keep restoration: restorePresent=%v err=%v", restore != nil, err)
	}
	if err := restore(); err != nil {
		t.Fatalf("restore after committed readback failure: %v", err)
	}
	got, err := os.ReadFile(settings)
	if err != nil || !bytes.Equal(got, original) {
		t.Fatalf("restore did not return the recorded bytes: %v", err)
	}
	if _, err := os.Lstat(settings + ".replace-new"); !os.IsNotExist(err) {
		t.Fatalf("committed replacement left its staged sibling: %v", err)
	}
}
