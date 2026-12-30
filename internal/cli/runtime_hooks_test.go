package cli

import (
	"encoding/json"
	"io"
	"maps"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
	"github.com/gentleman-programming/gentle-ai/v5/internal/system"
)

func TestMomentumClaudeWorkspaceUninstall(t *testing.T) {
	home, workspace := installTestHome(t), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Chdir(workspace)
	path := filepath.Join(workspace, ".claude", "settings.json")
	mustWriteFile(t, path, []byte(`{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"echo keep"}]}]}}`))
	if _, err := RunInstall([]string{"--scope=workspace", "--agent=claude-code", "--components=persona"}, system.DetectionResult{}); err != nil {
		t.Fatal(err)
	}
	if _, err := RunUninstall([]string{"--agent", "claude-code", "--yes"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	got := readTextFile(t, path)
	if strings.Count(got, "echo keep") != 1 || strings.Count(got, "gentle-ai review stop-hook --agent claude-code") != 2 {
		t.Fatal("workspace user or review hooks changed")
	}
	if n := strings.Count(got, "gentle-ai momentum hook --agent claude-code"); n != 0 {
		t.Fatalf("uninstall left %d workspace Momentum hooks", n)
	}
}

func TestMomentumCodexPreviewUpgrade(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", "")
	path := filepath.Join(home, ".codex", "hooks.json")
	config := filepath.Join(home, ".codex", "config.toml")
	const trust = "[hooks.state.personal]\ntrusted_hash = 'keep'\n"
	const command = "gentle-ai momentum hook --agent codex"
	const old = `{"hooks":[{"type":"command","command":"` + command + `"}]}`
	const post = `{"matcher":"^update_plan$","hooks":[{"type":"command","command":"` + command + `"}]}`
	const personal = `{"hooks":[{"type":"command","command":"echo keep"}]}`
	const preview = `{"hooks":{"UserPromptSubmit":[` + old + `],"PreToolUse":[` + old +
		`],"PostToolUse":[` + post + `],"Stop":[` + personal + `,` + old + `],"Interrupt":[` + old + `]}}`
	mustWriteFile(t, config, []byte(trust))
	mustWriteFile(t, path, []byte(preview))
	selection := model.Selection{Agents: []model.AgentID{model.AgentCodex}}
	runSyncInjectionSteps(t, home, selection)
	raw := readTextFile(t, path)
	if strings.Count(raw, command) != 5 || readTextFile(t, config) != trust {
		t.Fatal("sync unexpectedly modified preview registrations or native trust")
	}

	// Follow the one-time manual cleanup in docs/work-continuity.md.
	var root struct {
		Hooks map[string][]json.RawMessage `json:"hooks"`
	}
	if err := json.Unmarshal([]byte(raw), &root); err != nil {
		t.Fatal(err)
	}
	for _, event := range []string{"UserPromptSubmit", "PreToolUse", "PostToolUse", "Stop", "Interrupt"} {
		var kept []json.RawMessage
		for _, group := range root.Hooks[event] {
			var entry struct {
				Hooks []struct{ Type, Command string }
			}
			if err := json.Unmarshal(group, &entry); err != nil {
				t.Fatal(err)
			}
			if len(entry.Hooks) != 1 || entry.Hooks[0].Type != "command" || entry.Hooks[0].Command != command {
				kept = append(kept, group)
			}
		}
		if len(kept) == 0 {
			delete(root.Hooks, event)
		} else {
			root.Hooks[event] = kept
		}
	}
	cleaned, err := json.Marshal(root)
	if err != nil {
		t.Fatal(err)
	}
	mustWriteFile(t, path, cleaned)
	runSyncInjectionSteps(t, home, selection)
	got := readTextFile(t, path)
	if strings.Contains(got, command) || !strings.Contains(got, "echo keep") ||
		strings.Count(got, "telemetry runtime codex") != 2 || readTextFile(t, config) != trust {
		t.Fatalf("unexpected settings after manual cleanup and sync: %s", got)
	}
}

func TestMomentumInstallAndSync(t *testing.T) {
	for _, tc := range []struct {
		agent model.AgentID
		path  string
		want  map[string]string
	}{
		{model.AgentClaudeCode, ".claude/settings.json", map[string]string{
			"UserPromptSubmit": "", "PreToolUse": "", "PostToolUse": "^(TaskUpdate|TodoWrite)$", "Stop": "",
			"PostToolUseFailure": "", "PermissionDenied": "", "Interrupt": "", "StopFailure": "",
		}},
		{model.AgentCodex, ".codex/hooks.json", nil},
	} {
		t.Run(string(tc.agent), func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("CODEX_HOME", "")
			selection := model.Selection{Agents: []model.AgentID{tc.agent}}
			path := filepath.Join(home, tc.path)
			const seed = `{"disableAllHooks":true,"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"echo keep"}]}]}}`
			mustWriteFile(t, path, []byte(seed))
			config := filepath.Join(home, ".codex", "config.toml")
			const settings = "# keep native settings\n"
			if tc.agent == model.AgentCodex {
				mustWriteFile(t, config, []byte(settings))
			}
			install := func() { runInstallInjectionSteps(t, newTestInstallRuntime(t, home, selection)) }
			install()
			first := readTextFile(t, path)
			if tc.agent == model.AgentCodex && readTextFile(t, config) != settings {
				t.Error("install changed Codex settings")
			}
			var root struct {
				DisableAllHooks bool
				Hooks           map[string][]struct {
					Matcher string
					Hooks   []struct {
						Type, Command string
						Async         bool
					}
				}
			}
			if err := json.Unmarshal([]byte(first), &root); err != nil {
				t.Fatal(err)
			}
			if !root.DisableAllHooks || strings.Count(first, "echo keep") != 1 {
				t.Fatalf("lost user settings: %s", first)
			}
			got := map[string]string{}
			for event, groups := range root.Hooks {
				for _, group := range groups {
					for _, hook := range group.Hooks {
						if hook.Command != "gentle-ai momentum hook --agent "+string(tc.agent) {
							continue
						}
						if _, duplicate := got[event]; duplicate || hook.Type != "command" || hook.Async || len(group.Hooks) != 1 {
							t.Fatalf("unexpected %s group: %+v", event, group)
						}
						got[event] = group.Matcher
					}
				}
			}
			if !maps.Equal(got, tc.want) {
				t.Fatalf("Momentum matchers = %v, want %v", got, tc.want)
			}
			install()
			if readTextFile(t, path) != first {
				t.Fatal("reinstall changed hook bytes")
			}
			mustWriteFile(t, path, []byte(seed))
			runSyncInjectionSteps(t, home, selection)
			if tc.agent == model.AgentCodex && readTextFile(t, config) != settings {
				t.Error("sync changed Codex settings")
			}
			if readTextFile(t, path) != first {
				t.Fatal("sync did not restore installed hooks")
			}
			if changed := runSyncInjectionSteps(t, home, selection); len(changed) != 0 {
				t.Fatalf("second sync rewrote %v", changed)
			}
		})
	}
}
