package agenthooks

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

func TestMomentumKeepsPersonalMatcher(t *testing.T) {
	personal := installerCommand(filepath.Join(t.TempDir(), "gentle-ai"))
	handler := map[string]any{"command": personal, "type": "command"}
	group := map[string]any{"matcher": "Bash", "hooks": []any{handler}}
	hooks := map[string]any{"PostToolUse": []any{group}}
	for _, want := range []bool{true, false} {
		changed, err := appendMomentumHooks(hooks, model.AgentClaudeCode)
		groups := hooks["PostToolUse"].([]any)
		if err != nil || changed != want || len(groups) != 2 || handler["command"] != personal || group["matcher"] != "Bash" {
			t.Fatalf("personal hook changed or required group missing: %v %v", groups, err)
		}
		managed := groups[1].(map[string]any)
		if managed["matcher"] != "^(TaskUpdate|TodoWrite)$" || !claudeHookListContains(groups[1:], "gentle-ai"+momentumTail) {
			t.Fatalf("wrong managed group: %v", managed)
		}
	}
}

func TestMomentumRelocatesInstaller(t *testing.T) {
	const agent = model.AgentClaudeCode
	const tail = " momentum hook --agent claude-code"
	dir := filepath.Join(t.TempDir(), "user's tools")
	exe := filepath.Join(dir, "gentle-ai")
	expected := "'" + strings.ReplaceAll(filepath.ToSlash(exe), "'", `'\''`) + "'" + tail
	if !OwnsMomentumHook(agent, "Stop", expected) {
		t.Fatalf("unrecognized installed command %q", expected)
	}
	for _, foreign := range []string{"echo " + expected, expected + " extra", "'/another/tool'" + tail} {
		if OwnsMomentumHook(agent, "Stop", foreign) {
			t.Fatalf("foreign: %s", foreign)
		}
	}
	home := t.TempDir()
	adapter, path := hookSettingsPath(t, home, agent)
	seed := `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"` + expected + `"}]}],"Interrupt":[{"hooks":[{"type":"command","command":"gentle-ai` + tail + `"}]}]}}`
	if err := os.WriteFile(path, []byte(strings.ReplaceAll(seed, `\`, `\\`)), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := InstallRetainedClaudeHooks(home, adapter); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || strings.Count(string(data), tail) != 8 || strings.Contains(string(data), "s tools/gentle-ai") {
		t.Fatalf("migration: %s %v", data, err)
	}
}
