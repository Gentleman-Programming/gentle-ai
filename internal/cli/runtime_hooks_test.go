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
