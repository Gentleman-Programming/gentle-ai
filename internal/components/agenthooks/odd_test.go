package agenthooks

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

func TestODDClaudeRebind(t *testing.T) {
	home := t.TempDir()
	adapter, path := hookSettingsPath(t, home, model.AgentClaudeCode)
	old := filepath.ToSlash(filepath.Join(home, "old", "gentle-ai"))
	seed := `{"hooks":{"PreToolUse":[{"matcher":"^(Agent|Task)$","hooks":[{"type":"command","command":"GENTLE_AI_ODD_MANAGED=1 '` + old + `' odd hook --agent claude-code","timeout":10},{"type":"command","command":"echo keep"}]}]}}`
	if err := os.WriteFile(path, []byte(seed), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := InstallRetainedClaudeHooks(home, adapter); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "/old/") || strings.Count(string(b), "gentle-ai odd hook --agent claude-code") != 3 || strings.Count(string(b), "echo keep") != 1 {
		t.Fatalf("incorrect update: %s", b)
	}
}
