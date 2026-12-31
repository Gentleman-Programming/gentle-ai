package engram

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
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

func injectAntigravityHooksForTest(t *testing.T, home string, versions map[string]string) []byte {
	t.Helper()
	orig := runVersionCommand
	runVersionCommand = func(_ context.Context, command string) ([]byte, error) { return []byte(versions[command]), nil }
	defer func() { runVersionCommand = orig }()
	if _, err := Inject(home, antigravityAdapter()); err != nil {
		t.Fatalf("Inject(antigravity, %v) error = %v", versions, err)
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
		if got := injectAntigravityHooksForTest(t, home, map[string]string{bin: step.version}); !bytes.Equal(got, step.want) {
			t.Fatalf("hooks.json for %q\nwant:\n%s\ngot:\n%s", step.version, step.want, got)
		}
	}
}

// A preserved registration can name another binary than the one install just
// updated: the hooks run the preserved one, so its version decides, even when
// PATH finds it first.
func TestInjectAntigravityHooksUsePreservedEngramVersion(t *testing.T) {
	for _, preservedOnPath := range []bool{false, true} {
		for _, native := range []bool{false, true} {
			t.Run(fmt.Sprintf("onPath=%v native=%v", preservedOnPath, native), func(t *testing.T) {
				home := t.TempDir()
				preserved := fakeEngramBinaryForTest(t)
				updated := filepath.Join(t.TempDir(), "engram")
				onPath := updated
				if preservedOnPath {
					onPath = preserved
				}
				SetLookPathForTest(t, onPath, "")
				seedLegacyAntigravityPlugin(t, home, preserved)

				versions := map[string]string{updated: "engram 3.10.0", preserved: "engram 3.9.0"}
				want := antigravityEngramHooksJSON()
				if native {
					versions = map[string]string{updated: "engram 3.9.0", preserved: "engram 3.10.0"}
					want = nativeAntigravityHooksForTest(t, preserved)
				}
				if got := injectAntigravityHooksForTest(t, home, versions); !bytes.Equal(got, want) {
					t.Fatalf("hooks.json\nwant:\n%s\ngot:\n%s", want, got)
				}
			})
		}
	}
}

// Characters a shell expands inside double quotes would change the command.
func TestInjectAntigravityHooksKeepStaticMessageForUnquotablePath(t *testing.T) {
	for _, dir := range []string{"$HOME", "`id`", "%PATH%", `a"b`} {
		bin := filepath.Join(t.TempDir(), dir, "engram")
		SetLookPathForTest(t, bin, "")
		if got := injectAntigravityHooksForTest(t, t.TempDir(), map[string]string{bin: "engram 3.10.0"}); !bytes.Equal(got, antigravityEngramHooksJSON()) {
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
		{"environment variable path", nativeAntigravityHooksForTest(t, "$HOME/bin/engram"), false},
		{"bare command", nativeAntigravityHooksForTest(t, "engram"), false},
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
