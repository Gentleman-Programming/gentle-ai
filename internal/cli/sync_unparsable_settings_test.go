package cli

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/backup"
)

// A settings file sync cannot parse may still hold every setting the user has,
// so sync must stop, name it, and leave the home as it found it (#6555, #5975).
func TestRunSyncRefusesUnparsableSettings(t *testing.T) {
	for _, tc := range []struct {
		name, agents, path, content string
	}{
		{
			name:   "OpenClaw JSON5 config",
			agents: "cursor,openclaw",
			path:   ".openclaw/openclaw.json",
			content: `{
  // my config
  gateway: { port: 18789, auth: { mode: 'token' } },
  agents: { defaults: { workspace: '~/.openclaw/workspace' } },
}
`,
		},
		{
			name:    "malformed Cursor mcp.json",
			agents:  "gemini-cli,cursor",
			path:    ".cursor/mcp.json",
			content: "allow: all",
		},
		{
			name:    "malformed Claude settings.json",
			agents:  "cursor,claude-code",
			path:    ".claude/settings.json",
			content: `{"permissions":{"deny":["Read(~/private/**)"]},`,
		},
	} {
		for _, persona := range []string{"gentleman", "neutral"} {
			t.Run(tc.name+"/"+persona, func(t *testing.T) {
				home := t.TempDir()
				restoreHome, restoreBackupHome := osUserHomeDir, backup.UserHomeDirFn
				restoreCommand, restoreLookPath := runCommand, cmdLookPath
				t.Cleanup(func() {
					osUserHomeDir, backup.UserHomeDirFn = restoreHome, restoreBackupHome
					runCommand, cmdLookPath = restoreCommand, restoreLookPath
				})
				osUserHomeDir = func() (string, error) { return home, nil }
				backup.UserHomeDirFn = func() (string, error) { return home, nil }
				runCommand = func(string, ...string) error { return nil }
				cmdLookPath = func(name string) (string, error) { return "/usr/local/bin/" + name, nil }

				settingsPath := filepath.Join(home, filepath.FromSlash(tc.path))
				seed := map[string]string{
					filepath.Join(home, ".cursor", "mcp.json"):      `{"mcpServers":{"mine":{"command":"mine"}}}`,
					filepath.Join(home, ".gemini", "settings.json"): `{"mine":true}`,
					filepath.Join(home, ".gentle-ai", "state.json"): `{"persona":"` + persona + `"}`,
				}
				seed[settingsPath] = tc.content
				for path, content := range seed {
					if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				before := userFiles(t, home)

				t.Setenv(scopeEnvVar, "")
				_, err := RunSync([]string{"--agents", tc.agents})
				if err == nil || !strings.Contains(err.Error(), strconv.Quote(settingsPath)) {
					t.Errorf("RunSync() error = %v, want a refusal naming %q", err, settingsPath)
				}
				after := userFiles(t, home)
				if after[settingsPath] != tc.content {
					t.Errorf("%s = %q, want its exact bytes %q", tc.path, after[settingsPath], tc.content)
				}
				// The neutral persona skips a broken file, so there the refusal comes
				// from a later step and the GGA runtime is already on disk.
				if persona != "neutral" && !maps.Equal(before, after) {
					t.Errorf("refused sync left %d files, want the %d it found, unchanged", len(after), len(before))
				}
			})
		}
	}
}

// userFiles maps every file under home to its content, except Gentle AI's own
// state and backups.
func userFiles(t *testing.T, home string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(home, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if path == filepath.Join(home, ".gentle-ai") {
				return filepath.SkipDir
			}
			return nil
		}
		raw, err := os.ReadFile(path)
		files[path] = string(raw)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}
