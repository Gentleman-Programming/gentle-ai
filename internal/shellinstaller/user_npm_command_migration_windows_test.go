//go:build windows

package shellinstaller

import (
	"bytes"
	"context"
	"encoding/json"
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
