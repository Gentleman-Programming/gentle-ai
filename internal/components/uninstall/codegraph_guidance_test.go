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
	for agent, promptPath := range map[model.AgentID]string{
		model.AgentClaudeCode: filepath.Join(".claude", "CLAUDE.md"),
		model.AgentCodex:      filepath.Join(".codex", "AGENTS.md"),
		model.AgentOpenCode:   filepath.Join(".config", "opencode", "AGENTS.md"),
	} {
		t.Run(string(agent), func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("XDG_CONFIG_HOME", "")
			t.Setenv("CODEX_HOME", "")
			prompt := filepath.Join(home, promptPath)
			writePromptAndState(t, home, prompt, userText, agent)
			if _, err := communitytool.InjectCodeGraphGuidance(home); err != nil {
				t.Fatal(err)
			}
			installed := readTestFile(t, prompt)
			if !strings.Contains(installed, "<!-- gentle-ai:codegraph-guidance -->") {
				t.Fatalf("setup did not write the guidance:\n%s", installed)
			}

			uninstallAgent(t, home, agent, []model.ComponentID{model.ComponentPersona})
			if got := readTestFile(t, prompt); got != installed {
				t.Fatalf("component-only uninstall changed the prompt:\n%s", got)
			}

			_, snapshots := uninstallAgent(t, home, agent, nil)
			if got := readTestFile(t, prompt); got != userText {
				t.Fatalf("prompt after full uninstall = %q, want %q", got, userText)
			}
			if !snapshots.existed[prompt] {
				t.Fatal("prompt was not in the backup taken before the uninstall")
			}
		})
	}
}

// Uninstall removes only what a release wrote and keeps every other byte: users
// quote the markers, edit the block, and mix line endings (#4138).
func TestUninstallChangesOnlyManagedPromptBytes(t *testing.T) {
	const (
		open    = "<!-- gentle-ai:codegraph-guidance -->"
		close   = "<!-- /gentle-ai:codegraph-guidance -->"
		persona = "<!-- gentle-ai:persona -->\nmanaged\n<!-- /gentle-ai:persona -->\n"
	)
	guidance := communitytool.CodeGraphGuidanceMarkdown() + "\n"
	block := open + "\n" + guidance + close + "\n"
	crlf := func(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") }

	kept := map[string]string{
		"opening marker quoted above the block":      "Do not edit `" + open + "`.\n\nMy rules.\n\n" + block,
		"closing marker quoted above the block":      "It ends at `" + close + "`.\n\n" + block,
		"both markers quoted, no block":              "Between `" + open + "` and `" + close + "` is generated.\n",
		"two blocks":                                 block + "My rules.\n" + block,
		"block never closed":                         "My rules.\n" + open + "\n" + guidance,
		"markers quoted on their own lines":          "Example:\n\n" + open + "\nMy rules.\n" + close + "\n",
		"own rules between its first and last lines": open + "\n" + strings.Replace(guidance, "\n\nBroad ", "\n\nMy rules.\n\nBroad ", 1) + close + "\n",
		"own rule added inside the block":            open + "\n" + guidance + "My rule.\n" + close + "\n",
		"indented block":                             "- item\n  " + block,
		"text after the closing marker":              open + "\n" + guidance + close + " my note\n",
		"quoted example with the title":              "Example:\n\n" + open + "\n## CodeGraph\n\nMy rules.\n" + close + "\n",
		"opening marker lost, quoted above":          open + "\nMy rules.\n\n" + guidance + close + "\n",
		"closing marker lost, quoted below":          open + "\n" + guidance + "\nMy rules.\n" + close + "\n",
	}
	for name, content := range kept {
		t.Run("keeps the block/"+name, func(t *testing.T) {
			got, notes := uninstallClaudePrompt(t, content, nil)
			if got != content {
				t.Fatalf("prompt after uninstall = %q, want it unchanged", got)
			}
			if !strings.Contains(notes, "CodeGraph guidance in <prompt>:") {
				t.Fatalf("manual actions do not name the kept guidance:\n%s", notes)
			}
		})
	}

	personaOnly := []model.ComponentID{model.ComponentPersona}
	for name, tt := range map[string]struct {
		prompt, want string
		components   []model.ComponentID
	}{
		"earlier release":                     {prompt: "Mine.\n\n" + open + "\n" + readTestFile(t, filepath.Join("testdata", "codegraph_guidance_v1.43.0.md")) + close + "\n", want: "Mine.\n"},
		"CRLF":                                {prompt: crlf("Mine.\n\n" + block), want: "Mine.\r\n"},
		"no final newline":                    {prompt: "Mine.\n\n" + strings.TrimSuffix(block, "\n"), want: "Mine.\n"},
		"blank lines around":                  {prompt: "Mine.\n\n\n\n" + block + "\n\nMore.\n", want: "Mine.\n\n\n\n\nMore.\n"},
		"CRLF text after":                     {prompt: crlf("Mine.\n\n" + block + "\nMore.\n"), want: "Mine.\r\n\r\nMore.\r\n"},
		"text right after the block":          {prompt: "Mine.\n\n" + block + "More.\n", want: "Mine.\n\nMore.\n"},
		"text only after the block":           {prompt: block + "\nMore.\n", want: "\nMore.\n"},
		"mixed line endings":                  {prompt: "Mine.\n\r\n\n" + block, want: "Mine.\n\r\n"},
		"persona section, mixed line endings": {prompt: "Mine.\n\r\nmore\r\n" + crlf(persona), want: "Mine.\n\r\nmore\r\n\r\n", components: personaOnly},
		"persona preamble, mixed line endings": {
			prompt:     crlf("## Rules\n## Personality\nSenior Architect\n\n<!-- gentle-ai:other -->\nkeep\n<!-- /gentle-ai:other -->\n") + "mine\n",
			want:       crlf("<!-- gentle-ai:other -->\nkeep\n<!-- /gentle-ai:other -->\n") + "mine\n",
			components: personaOnly,
		},
		// Each section leaves its separating blank line behind, so a prompt
		// Gentle AI wrote alone must not survive as a file of blank lines.
		"only managed sections": {prompt: persona + "\n" + block, want: "<deleted>"},
	} {
		t.Run("removes/"+name, func(t *testing.T) {
			if got, _ := uninstallClaudePrompt(t, tt.prompt, tt.components); got != tt.want {
				t.Fatalf("prompt after uninstall = %q, want %q", got, tt.want)
			}
		})
	}
}

// uninstallClaudePrompt returns the prompt an uninstall leaves, "<deleted>" when
// the file is gone, and its manual actions with the prompt path as "<prompt>".
func uninstallClaudePrompt(t *testing.T, content string, components []model.ComponentID) (string, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	prompt := filepath.Join(home, ".claude", "CLAUDE.md")
	writePromptAndState(t, home, prompt, content, model.AgentClaudeCode)
	result, _ := uninstallAgent(t, home, model.AgentClaudeCode, components)
	got, err := os.ReadFile(prompt)
	if os.IsNotExist(err) {
		got = []byte("<deleted>")
	} else if err != nil {
		t.Fatal(err)
	}
	return string(got), strings.ReplaceAll(strings.Join(result.ManualActions, "\n"), prompt, "<prompt>")
}

// CODEX_HOME can point Codex at the directory of another agent, directly or
// through a symlink, so both read one prompt file.
func TestUninstallKeepsCodeGraphGuidanceAnotherAgentStillReads(t *testing.T) {
	for _, tt := range []struct {
		name       string
		symlink    bool
		breakState bool
	}{
		{name: "same directory"},
		{name: "symlinked directory", symlink: true},
		{name: "unreadable install state", breakState: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			const userText = "# My rules\n"
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home) // CODEX_HOME counts only for the real user home.
			t.Setenv("XDG_CONFIG_HOME", "")
			shared := filepath.Join(home, ".config", "opencode")
			prompt := filepath.Join(shared, "AGENTS.md")
			writePromptAndState(t, home, prompt, userText, model.AgentOpenCode, model.AgentCodex)
			codexHome := shared
			if tt.symlink {
				codexHome = filepath.Join(home, "codex")
				if err := os.Symlink(shared, codexHome); err != nil {
					t.Skipf("symlinks unavailable: %v", err)
				}
			}
			t.Setenv("CODEX_HOME", codexHome)
			if _, err := communitytool.InjectCodeGraphGuidance(home); err != nil {
				t.Fatal(err)
			}
			installed := readTestFile(t, prompt)
			if !strings.Contains(installed, "<!-- gentle-ai:codegraph-guidance -->") {
				t.Fatalf("setup did not write the guidance:\n%s", installed)
			}

			if tt.breakState {
				if err := os.WriteFile(state.Path(home), []byte("{"), 0o600); err != nil {
					t.Fatal(err)
				}
			}

			uninstallAgent(t, home, model.AgentOpenCode, nil)
			if got := readTestFile(t, prompt); got != installed {
				t.Fatalf("uninstalling OpenCode changed the prompt Codex still reads:\n%s", got)
			}
			if tt.breakState {
				return
			}
			uninstallAgent(t, home, model.AgentCodex, nil)
			if got := readTestFile(t, prompt); got != userText {
				t.Fatalf("prompt after the last agent = %q, want %q", got, userText)
			}
		})
	}
}

func writePromptAndState(t *testing.T, home, prompt, content string, installed ...model.AgentID) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(prompt), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(prompt, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, len(installed))
	for _, id := range installed {
		ids = append(ids, string(id))
	}
	if err := state.Write(home, state.InstallState{InstalledAgents: ids}); err != nil {
		t.Fatal(err)
	}
}

func uninstallAgent(t *testing.T, home string, agent model.AgentID, components []model.ComponentID) (Result, *recordingSnapshotter) {
	t.Helper()
	svc, err := NewService(home, t.TempDir(), "dev")
	if err != nil {
		t.Fatal(err)
	}
	snapshots := &recordingSnapshotter{}
	svc.snapshotter = snapshots
	_, stateErr := state.Read(home)
	result, err := svc.PartialUninstall([]model.AgentID{agent}, components)
	// The run may report an install state the test made unreadable.
	if err != nil && stateErr == nil {
		t.Fatal(err)
	}
	return result, snapshots
}
