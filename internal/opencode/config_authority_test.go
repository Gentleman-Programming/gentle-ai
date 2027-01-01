package opencode

import (
	"os"
	"path/filepath"
	"testing"
)

func TestManagedConfigPrioritySettingsAuthorityMarker(t *testing.T) {
	for _, tc := range []struct {
		name, content string
		want          int
	}{
		{"true at root", `{"__gentle_ai_settings_authority":true}`, 2},
		{"true with native settings", `{"permissions":[],"__gentle_ai_settings_authority":true}`, 2},
		{"false at root", `{"__gentle_ai_settings_authority":false}`, 0},
		{"non-boolean at root", `{"__gentle_ai_settings_authority":"true"}`, 0},
		{"true overrides managed entry", `{"agent":{"sdd-apply":{"__managed_by":"gentle-ai/sdd"}},"__gentle_ai_settings_authority":true}`, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "opencode.jsonc")
			if err := os.WriteFile(path, []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := managedConfigPriority(path); got != tc.want {
				t.Fatalf("managedConfigPriority() = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestResolveEffectiveConfigKeepsJSONCAuthoritativeAfterAgentMigration(t *testing.T) {
	home := t.TempDir()
	projectDir := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("OPENCODE_CONFIG_DIR", "")

	jsonPath := filepath.Join(projectDir, "opencode.json")
	writeOpenCodeConfigFixture(t, jsonPath, true)
	jsoncPath := filepath.Join(projectDir, "opencode.jsonc")
	content := `{
  // Gentle AI settings authority survives agent-file migration.
  "__gentle_ai_settings_authority": true,
  "permissions": [],
}`
	if err := os.WriteFile(jsoncPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	if got := managedConfigPriority(jsoncPath); got != 2 {
		t.Fatalf("managedConfigPriority(jsonc) = %d, want 2", got)
	}
	snapshot, err := ResolveEffectiveConfigForHome(home, projectDir)
	if err != nil {
		t.Fatalf("ResolveEffectiveConfigForHome() error = %v", err)
	}
	if snapshot.Path != jsoncPath || snapshot.WritePath != jsoncPath {
		t.Fatalf("paths = (%q, %q), want %q", snapshot.Path, snapshot.WritePath, jsoncPath)
	}
}
