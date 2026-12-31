package engram

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// nativeAntigravityHooksForTest is the literal hooks.json that hands both agy
// events to the Engram binary at path.
func nativeAntigravityHooksForTest(t *testing.T, path string) []byte {
	t.Helper()
	command := func(event string) string {
		b, err := json.Marshal(`"` + path + `" hook antigravity-` + event)
		if err != nil {
			t.Fatalf("Marshal(command) error = %v", err)
		}
		return string(b)
	}
	return []byte(`{
  "gentle-ai-engram-tools": {
    "PreInvocation": [
      {
        "command": ` + command("pre-invocation") + `,
        "timeout": 10,
        "type": "command"
      }
    ],
    "SessionStart": [
      {
        "command": ` + command("session-start") + `,
        "timeout": 10,
        "type": "command"
      }
    ]
  }
}
`)
}

func injectAntigravityHooksForTest(t *testing.T, home, version string) []byte {
	t.Helper()
	if _, err := InjectWithOptions(home, antigravityAdapter(), InjectOptions{Version: version}); err != nil {
		t.Fatalf("InjectWithOptions(antigravity, %q) error = %v", version, err)
	}
	return readAntigravityFile(t, filepath.Join(AntigravityPluginDir(home), "hooks.json"))
}

func TestInjectAntigravityHooksFollowEngramVersion(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "with space", "engram")
	SetLookPathForTest(t, bin, "")
	home := t.TempDir()
	native := nativeAntigravityHooksForTest(t, bin)

	// One home, in order: updating Engram moves to the hooks, and going back
	// to an older or unknown one returns to the static message.
	for _, step := range []struct {
		version string
		want    []byte
	}{
		{"engram 3.9.9", antigravityEngramHooksJSON()},
		{"engram 3.10.0", native},
		{"engram 4.0.0", native},
		{"engram 3.10.0-rc1", antigravityEngramHooksJSON()},
		{"engram 3.11.2", native},
		{"", antigravityEngramHooksJSON()},
	} {
		if got := injectAntigravityHooksForTest(t, home, step.version); !bytes.Equal(got, step.want) {
			t.Fatalf("hooks.json for %q\nwant:\n%s\ngot:\n%s", step.version, step.want, got)
		}
	}
}

// A preserved registration can name another binary than the one on PATH whose
// version the caller read: the hooks run that one, so its version decides.
func TestInjectAntigravityHooksUsePreservedEngramVersion(t *testing.T) {
	for _, tt := range []struct {
		name, onPath, preserved string
		native                  bool
	}{
		{"preserved is older", "engram 3.10.0", "engram 3.9.0", false},
		{"preserved is newer", "engram 3.9.0", "engram 3.10.0", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			SetLookPathForTest(t, filepath.Join(t.TempDir(), "engram"), "")
			SetVersionForTest(t, tt.preserved)
			home := t.TempDir()
			preserved := fakeEngramBinaryForTest(t)
			seedLegacyAntigravityPlugin(t, home, preserved)

			want := antigravityEngramHooksJSON()
			if tt.native {
				want = nativeAntigravityHooksForTest(t, preserved)
			}
			if got := injectAntigravityHooksForTest(t, home, tt.onPath); !bytes.Equal(got, want) {
				t.Fatalf("hooks.json\nwant:\n%s\ngot:\n%s", want, got)
			}
		})
	}
}

// Characters a shell expands inside double quotes would change the command.
func TestInjectAntigravityHooksKeepStaticMessageForUnquotablePath(t *testing.T) {
	for _, dir := range []string{"$HOME", "`id`", "%PATH%", `a"b`} {
		SetLookPathForTest(t, filepath.Join(t.TempDir(), dir, "engram"), "")
		if got := injectAntigravityHooksForTest(t, t.TempDir(), "engram 3.10.0"); !bytes.Equal(got, antigravityEngramHooksJSON()) {
			t.Fatalf("path with %q must keep the static hook; got:\n%s", dir, got)
		}
	}
}

func TestRemoveManagedAntigravityPluginAssetRecognizesNativeHooks(t *testing.T) {
	posix := nativeAntigravityHooksForTest(t, "/opt/my tools/engram")
	for _, tt := range []struct {
		name    string
		content []byte
		want    bool
	}{
		{"posix path", posix, true},
		{"windows path", nativeAntigravityHooksForTest(t, `C:\Users\a & b\engram.exe`), true},
		{"other timeout", bytes.Replace(posix, []byte("10"), []byte("20"), 1), false},
		{"events with different binaries", bytes.Replace(posix, []byte("/opt"), []byte("/usr"), 1), false},
		{"quoted wrapper", bytes.ReplaceAll(posix, []byte(`\"/opt`), []byte(`\"/usr/bin/env\" ENGRAM_PORT=7438 \"/opt`)), false},
		{"appended command", []byte(strings.Replace(string(posix), "session-start", "session-start; date", 1)), false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "hooks.json")
			if err := os.WriteFile(path, tt.content, 0o644); err != nil {
				t.Fatalf("WriteFile(hooks) error = %v", err)
			}
			removed, err := RemoveManagedAntigravityPluginAsset(path)
			if err != nil || removed != tt.want {
				t.Fatalf("RemoveManagedAntigravityPluginAsset() = %v, %v; want %v", removed, err, tt.want)
			}
			if _, err := os.Stat(path); os.IsNotExist(err) != tt.want {
				t.Fatalf("Stat(hooks) error = %v, want removed = %v", err, tt.want)
			}
		})
	}
}
