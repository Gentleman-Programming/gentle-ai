package uninstall

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/components/communitytool"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
	"github.com/gentleman-programming/gentle-ai/v5/internal/state"
)

// CodeGraph setup writes its guidance into the prompt of every compatible
// agent, whichever components are installed (#4138).
func TestUninstallRemovesCodeGraphGuidanceOnlyOnFullRemoval(t *testing.T) {
	const userText = "# My rules\n\nkeep this\n"
	for _, tt := range []struct {
		agent  model.AgentID
		prompt string
	}{
		{model.AgentClaudeCode, filepath.Join(".claude", "CLAUDE.md")},
		{model.AgentCodex, filepath.Join(".codex", "AGENTS.md")},
		{model.AgentOpenCode, filepath.Join(".config", "opencode", "AGENTS.md")},
	} {
		t.Run(string(tt.agent), func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("XDG_CONFIG_HOME", "")
			t.Setenv("CODEX_HOME", "")
			prompt := filepath.Join(home, tt.prompt)
			if err := os.MkdirAll(filepath.Dir(prompt), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(prompt, []byte(userText), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := state.Write(home, state.InstallState{InstalledAgents: []string{string(tt.agent)}}); err != nil {
				t.Fatal(err)
			}
			if _, err := communitytool.InjectCodeGraphGuidance(home); err != nil {
				t.Fatal(err)
			}
			installed := readTestFile(t, prompt)
			if !strings.Contains(installed, "<!-- gentle-ai:codegraph-guidance -->") {
				t.Fatalf("setup did not write the guidance:\n%s", installed)
			}
			svc, err := NewService(home, t.TempDir(), "dev")
			if err != nil {
				t.Fatal(err)
			}
			snapshots := &recordingSnapshotter{}
			svc.snapshotter = snapshots

			if _, err := svc.PartialUninstall([]model.AgentID{tt.agent}, []model.ComponentID{model.ComponentPersona}); err != nil {
				t.Fatal(err)
			}
			if got := readTestFile(t, prompt); got != installed {
				t.Fatalf("component-only uninstall changed the prompt:\n%s", got)
			}

			if _, err := svc.PartialUninstall([]model.AgentID{tt.agent}, nil); err != nil {
				t.Fatal(err)
			}
			if got := readTestFile(t, prompt); got != userText {
				t.Fatalf("prompt after full uninstall = %q, want %q", got, userText)
			}
			if !snapshots.existed[prompt] {
				t.Fatal("prompt was not in the backup taken before the uninstall")
			}
		})
	}
}
