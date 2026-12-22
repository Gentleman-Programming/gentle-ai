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

func TestUninstallKeepsPromptLineEndings(t *testing.T) {
	const persona = "<!-- gentle-ai:persona -->\r\nmanaged\r\n<!-- /gentle-ai:persona -->\r\n"
	for _, tt := range []struct {
		name, prompt, want string
		codeGraph          bool
		components         []model.ComponentID
	}{
		{name: "CodeGraph guidance, CRLF", prompt: "# My rules\r\n\r\nkeep this\r\n", want: "# My rules\r\n\r\nkeep this\r\n", codeGraph: true},
		{name: "CodeGraph guidance, mixed", prompt: "# My rules\n\r\nkeep this\r\n", want: "# My rules\n\r\nkeep this\r\n", codeGraph: true},
		{name: "persona section", prompt: "# My rules\n\r\nkeep this\r\n" + persona, want: "# My rules\n\r\nkeep this\r\n\r\n", components: []model.ComponentID{model.ComponentPersona}},
		{
			name:       "persona preamble",
			prompt:     "## Rules\r\n## Personality\r\nSenior Architect\r\n\r\n<!-- gentle-ai:other -->\r\nkeep\r\n<!-- /gentle-ai:other -->\r\nmine\n",
			want:       "<!-- gentle-ai:other -->\r\nkeep\r\n<!-- /gentle-ai:other -->\r\nmine\n",
			components: []model.ComponentID{model.ComponentPersona},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			prompt := filepath.Join(home, ".claude", "CLAUDE.md")
			writePromptAndState(t, home, prompt, tt.prompt, model.AgentClaudeCode)
			if tt.codeGraph {
				if _, err := communitytool.InjectCodeGraphGuidance(home); err != nil {
					t.Fatal(err)
				}
			}
			uninstallAgent(t, home, model.AgentClaudeCode, tt.components)
			if got := readTestFile(t, prompt); got != tt.want {
				t.Fatalf("prompt after uninstall = %q, want %q", got, tt.want)
			}
		})
	}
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
				svc, err := NewService(home, t.TempDir(), "dev")
				if err != nil {
					t.Fatal(err)
				}
				svc.snapshotter = &recordingSnapshotter{}
				// The run itself may report the unreadable state.
				_, _ = svc.PartialUninstall([]model.AgentID{model.AgentOpenCode}, nil)
				if got := readTestFile(t, prompt); got != installed {
					t.Fatalf("uninstall changed the prompt Codex may still read:\n%s", got)
				}
				return
			}

			uninstallAgent(t, home, model.AgentOpenCode, nil)
			if got := readTestFile(t, prompt); got != installed {
				t.Fatalf("uninstalling OpenCode changed the prompt Codex still reads:\n%s", got)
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

func uninstallAgent(t *testing.T, home string, agent model.AgentID, components []model.ComponentID) Result {
	t.Helper()
	svc, err := NewService(home, t.TempDir(), "dev")
	if err != nil {
		t.Fatal(err)
	}
	svc.snapshotter = &recordingSnapshotter{}
	result, err := svc.PartialUninstall([]model.AgentID{agent}, components)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

// Users may quote the markers in their own text, which must survive (#4138).
func TestUninstallKeepsPromptWhenCodeGraphMarkersAreAmbiguous(t *testing.T) {
	const (
		open  = "<!-- gentle-ai:codegraph-guidance -->"
		close = "<!-- /gentle-ai:codegraph-guidance -->"
	)
	guidance := communitytool.CodeGraphGuidanceMarkdown() + "\n"
	block := open + "\n" + guidance + close + "\n"
	for name, content := range map[string]string{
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
	} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			prompt := filepath.Join(home, ".claude", "CLAUDE.md")
			writePromptAndState(t, home, prompt, content, model.AgentClaudeCode)
			result := uninstallAgent(t, home, model.AgentClaudeCode, nil)
			if got := readTestFile(t, prompt); got != content {
				t.Fatalf("prompt after uninstall = %q, want it unchanged", got)
			}
			if notes := strings.Join(result.ManualActions, "\n"); !strings.Contains(notes, "CodeGraph guidance in "+prompt) {
				t.Fatalf("manual actions do not name the kept guidance:\n%s", notes)
			}
		})
	}
}

// The guidance text changes between releases, and editors may convert it to
// CRLF; both are still the block Gentle AI wrote. Everything around it stays
// byte for byte.
func TestUninstallRemovesOnlyTheCodeGraphGuidanceBytes(t *testing.T) {
	const (
		open  = "<!-- gentle-ai:codegraph-guidance -->\n"
		close = "<!-- /gentle-ai:codegraph-guidance -->\n"
	)
	block := open + communitytool.CodeGraphGuidanceMarkdown() + "\n" + close
	crlf := func(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") }
	for name, tt := range map[string]struct{ prompt, want string }{
		"earlier release":            {"Mine.\n\n" + open + readTestFile(t, filepath.Join("testdata", "codegraph_guidance_v4.0.0.md")) + close, "Mine.\n"},
		"CRLF":                       {crlf("Mine.\n\n" + block), "Mine.\r\n"},
		"no final newline":           {"Mine.\n\n" + strings.TrimSuffix(block, "\n"), "Mine.\n"},
		"blank lines around":         {"Mine.\n\n\n\n" + block + "\n\nMore.\n", "Mine.\n\n\n\n\nMore.\n"},
		"CRLF text after":            {crlf("Mine.\n\n" + block + "\nMore.\n"), "Mine.\r\n\r\nMore.\r\n"},
		"text right after the block": {"Mine.\n\n" + block + "More.\n", "Mine.\n\nMore.\n"},
		"text only after the block":  {block + "\nMore.\n", "\nMore.\n"},
	} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			prompt := filepath.Join(home, ".claude", "CLAUDE.md")
			writePromptAndState(t, home, prompt, tt.prompt, model.AgentClaudeCode)
			uninstallAgent(t, home, model.AgentClaudeCode, nil)
			if got := readTestFile(t, prompt); got != tt.want {
				t.Fatalf("prompt after uninstall = %q, want %q", got, tt.want)
			}
		})
	}
}

// Each section leaves its separating blank line behind, so a prompt Gentle AI
// wrote alone must not survive as a file of blank lines.
func TestUninstallDeletesPromptLeftWithOnlyBlankLines(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	prompt := filepath.Join(home, ".claude", "CLAUDE.md")
	writePromptAndState(t, home, prompt, "<!-- gentle-ai:persona -->\nmanaged\n<!-- /gentle-ai:persona -->\n", model.AgentClaudeCode)
	if _, err := communitytool.InjectCodeGraphGuidance(home); err != nil {
		t.Fatal(err)
	}
	uninstallAgent(t, home, model.AgentClaudeCode, nil)
	if _, err := os.Stat(prompt); !os.IsNotExist(err) {
		t.Fatalf("prompt still exists (stat error %v): %q", err, readTestFile(t, prompt))
	}
}
