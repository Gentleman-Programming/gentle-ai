package persona

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/agents"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

func linkedPrompt(t *testing.T, agent model.AgentID) (home, prompt, target string, adapter agents.Adapter) {
	t.Helper()
	home = t.TempDir()
	adapter, err := agents.NewAdapter(agent)
	if err != nil {
		t.Fatal(err)
	}
	prompt = adapter.SystemPromptFile(home)
	target = filepath.Join(home, "dotfiles", "AGENTS.md")
	for _, dir := range []string{filepath.Dir(prompt), filepath.Dir(target)} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(target, []byte("# mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, prompt); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	return home, prompt, target, adapter
}

// Issue #306: a section-merged prompt managed by stow or a dotfiles repository
// is updated through its link.
func TestInjectFollowsSymlinkedSectionPrompt(t *testing.T) {
	for _, agent := range []model.AgentID{model.AgentClaudeCode, model.AgentCodex} {
		t.Run(string(agent), func(t *testing.T) {
			home, prompt, target, adapter := linkedPrompt(t, agent)
			if _, err := Inject(home, adapter, model.PersonaNeutral); err != nil {
				t.Fatal(err)
			}
			if link, err := os.Readlink(prompt); err != nil || link != target {
				t.Fatalf("link = %q, %v; want %q", link, err, target)
			}
			got, err := os.ReadFile(target)
			if err != nil || !strings.Contains(string(got), "# mine") || !strings.Contains(string(got), "<!-- gentle-ai:persona -->") {
				t.Fatalf("target = %q, %v; want user text and persona section", got, err)
			}
			if info, err := os.Stat(target); err != nil || info.Mode().Perm()&0o077 != 0 && filepath.Separator == '/' {
				t.Fatalf("target mode = %v, %v; want it still private", info.Mode(), err)
			}
		})
	}
}

// Agents whose persona replaces the whole prompt must not do so through a link:
// the target may be shared with tools that keep their own content there.
func TestInjectRefusesSymlinkedWholeFilePrompt(t *testing.T) {
	for _, agent := range []model.AgentID{model.AgentGeminiCLI, model.AgentCursor} {
		t.Run(string(agent), func(t *testing.T) {
			home, _, target, adapter := linkedPrompt(t, agent)
			if _, err := Inject(home, adapter, model.PersonaNeutral); err == nil || !strings.Contains(err.Error(), "refusing to read symlink") {
				t.Fatalf("Inject() error = %v; want symlink refusal", err)
			}
			if got, err := os.ReadFile(target); err != nil || string(got) != "# mine\n" {
				t.Fatalf("target changed: %q, %v", got, err)
			}
		})
	}
}

// An output style is written whole, so a link to shared text must be refused.
func TestInjectRefusesSymlinkedOutputStyle(t *testing.T) {
	home, _, target, adapter := linkedPrompt(t, model.AgentClaudeCode)
	if err := os.Remove(adapter.SystemPromptFile(home)); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(adapter.OutputStyleDir(home), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(adapter.OutputStyleDir(home), "gentleman.md")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err := Inject(home, adapter, model.PersonaGentleman); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("Inject() error = %v; want refusal", err)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "# mine\n" {
		t.Fatalf("target = %q, %v; want it unchanged", got, err)
	}
}
