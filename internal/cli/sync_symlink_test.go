package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

func linkClaudeConfig(t *testing.T, home, settings string) (prompt, target string) {
	t.Helper()
	target = filepath.Join(home, ".agents", "AGENTS.md")
	prompt = filepath.Join(home, ".claude", "CLAUDE.md")
	mustWriteFile(t, target, []byte("# mine\n"))
	mustWriteFile(t, filepath.Join(home, ".agents", "settings.json"), []byte(settings))
	if err := os.MkdirAll(filepath.Dir(prompt), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, prompt); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.Symlink(filepath.Join("..", ".agents", "settings.json"), filepath.Join(home, ".claude", "settings.json")); err != nil {
		t.Fatal(err)
	}
	return prompt, target
}

// Issue #306: sync is the continuation a managed_assets_outdated review stop
// prints, so it must complete when CLAUDE.md and settings.json are symlinks.
func TestSyncFollowsSymlinkedClaudeConfig(t *testing.T) {
	home := t.TempDir()
	prompt, target := linkClaudeConfig(t, home, "{\"model\":\"mine\"}\n")
	selection := model.Selection{
		Agents:     []model.AgentID{model.AgentClaudeCode},
		Components: []model.ComponentID{model.ComponentPersona},
		Persona:    model.PersonaNeutral,
	}
	result, err := RunSyncWithSelection(home, selection)
	if err != nil {
		t.Fatalf("sync error = %v", err)
	}
	resolved, err := filepath.EvalSymlinks(target)
	if err != nil {
		t.Fatal(err)
	}
	if report := RenderSyncReport(result); !strings.Contains(report, prompt+" (symlink; updated "+resolved+")") {
		t.Fatalf("report does not name the real file:\n%s", report)
	}
	if got, err := os.ReadFile(target); err != nil || !strings.Contains(string(got), "# mine") || !strings.Contains(string(got), "<!-- gentle-ai:agent-routing -->") {
		t.Fatalf("target = %.200q, %v; want user text and managed sections", got, err)
	}
	settings, err := os.ReadFile(filepath.Join(home, ".agents", "settings.json"))
	if err != nil || !strings.Contains(string(settings), `"model": "mine"`) || !strings.Contains(string(settings), "gentle-ai") {
		t.Fatalf("settings target = %q, %v; want user key and managed hooks", settings, err)
	}
	for _, name := range []string{"CLAUDE.md", "settings.json"} {
		if info, err := os.Lstat(filepath.Join(home, ".claude", name)); err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("%s is no longer a symlink: %v, %v", name, info, err)
		}
	}
	if again, err := RunSyncWithSelection(home, selection); err != nil || again.FilesChanged != 0 {
		t.Fatalf("second sync changed %v, %v; want none", again.ChangedFiles, err)
	}
}

// A later failure rolls the linked file back without a second rollback error.
func TestSyncRollbackRestoresSymlinkedPrompt(t *testing.T) {
	home := t.TempDir()
	prompt, target := linkClaudeConfig(t, home, `{"hooks":"unsupported"}`)
	_, err := RunSyncWithSelection(home, model.Selection{
		Agents:     []model.AgentID{model.AgentClaudeCode},
		Components: []model.ComponentID{model.ComponentPersona},
		Persona:    model.PersonaNeutral,
	})
	if err == nil || !strings.Contains(err.Error(), "unsupported hooks shape") || strings.Contains(err.Error(), "rollback") {
		t.Fatalf("sync error = %v; want only the hook failure", err)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "# mine\n" {
		t.Fatalf("target after rollback = %.200q, %v", got, err)
	}
	if link, err := os.Readlink(prompt); err != nil || link != target {
		t.Fatalf("link = %q, %v", link, err)
	}
}

func TestSyncReportWarnsWhenAgentsShareOneLinkedFile(t *testing.T) {
	home := t.TempDir()
	prompt, target := linkClaudeConfig(t, home, "{}")
	other := filepath.Join(home, ".codex", "AGENTS.md")
	if err := os.MkdirAll(filepath.Dir(other), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, other); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	renderSyncChangedFiles(&b, []string{prompt, filepath.Join(home, ".claude", "settings.json")})
	if strings.Contains(b.String(), "Warning") {
		t.Fatalf("unrelated linked files warned:\n%s", b.String())
	}
	// Two links to one file, and a link to another agent's regular file.
	for _, second := range []string{other, target} {
		b.Reset()
		renderSyncChangedFiles(&b, []string{prompt, second})
		if !strings.Contains(b.String(), "Warning: "+prompt+", "+second+" are the same file") {
			t.Fatalf("shared file not reported:\n%s", b.String())
		}
	}
}
