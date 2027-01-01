package uninstall

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestODDUninstallOwnership(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dir := filepath.Join(home, ".gemini", "config", "plugins", "gentle-ai-odd")
	path := filepath.Join(home, ".claude", "settings.json")
	const cmd = "gentle-ai odd hook --agent claude-code"
	const settings = `{"hooks":{"PreToolUse":[{"matcher":"^(Agent|Task)$","hooks":[{"type":"command","command":"` + cmd + `","timeout":10},{"type":"command","command":"GENTLE_AI_ODD_MANAGED=1 ` + cmd + `","timeout":10},{"type":"command","command":"echo keep"}]},{"matcher":"Bash","hooks":[{"type":"command","command":"` + cmd + `","timeout":10}]}]}}`
	hooks := filepath.Join(dir, "hooks.json")
	for file, body := range map[string]string{path: settings, hooks: `{"personal":{}}`} {
		if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := PartialUninstall(home, t.TempDir(), "dev", []string{"claude-code", "antigravity"}, nil); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil || strings.Count(string(b), cmd) != 2 || strings.Contains(string(b), "GENTLE_AI_ODD_MANAGED") || !strings.Contains(string(b), "Bash") || !strings.Contains(string(b), "echo keep") {
		t.Errorf("Claude cleanup: %s %v", b, err)
	}
	b, err = os.ReadFile(hooks)
	if err != nil || string(b) != `{"personal":{}}` {
		t.Errorf("plugin changed: %s %v", b, err)
	}
}
