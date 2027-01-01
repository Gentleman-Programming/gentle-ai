package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/components/uninstall"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

func TestODDHooks(t *testing.T) {
	for _, agent := range []model.AgentID{model.AgentClaudeCode, model.AgentAntigravity} {
		t.Run(string(agent), func(t *testing.T) {
			home, workspace := installTestHome(t), t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			t.Chdir(workspace)
			sel := model.Selection{Agents: []model.AgentID{agent}}
			rt := newTestInstallRuntime(t, home, sel)
			path := filepath.Join(home, ".claude", "settings.json")
			prompt := filepath.Join(home, ".claude", "CLAUDE.md")
			launch, progress := "Agent/Task", "TaskUpdate"
			if agent == model.AgentAntigravity {
				path = filepath.Join(home, ".gemini", "config", "plugins", "gentle-ai-odd", "hooks.json")
				prompt = filepath.Join(home, ".gemini", "config", "rules", "gentle-ai-*-orchestrator*.md")
				launch, progress = "Subagents[].Prompt", "task.md"
			}
			for _, scope := range []InstallScope{ScopeGlobal, ScopeWorkspace} {
				install, err := installBackupTargets(home, workspace, scope, sel, rt.resolved, false)
				if err != nil {
					t.Fatal(err)
				}
				sync, err := syncBackupTargetsScoped(home, workspace, scope, sel, resolveAdapters(sel.Agents))
				if err != nil {
					t.Fatal(err)
				}
				if slices.Contains(install, path) != (scope == ScopeGlobal) || slices.Contains(sync, path) != (scope == ScopeGlobal) {
					t.Errorf("incorrect %s backup coverage for %s", scope, path)
				}
			}
			for _, sync := range []bool{false, true} {
				step := agentRoutingGuidanceStep{homeDir: home, workspaceDir: workspace, agent: agent, scope: ScopeWorkspace, promptOnly: sync && agent == model.AgentClaudeCode}
				if err := step.Run(); err != nil {
					t.Fatal(err)
				}
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Fatalf("workspace reached global hooks: %v", err)
				}
			}
			changed := runSyncInjectionSteps(t, home, sel)
			if agent == model.AgentAntigravity {
				manifest := filepath.Join(filepath.Dir(path), "plugin.json")
				if !slices.Contains(changed, manifest) || !strings.Contains(readTextFile(t, manifest), `"name": "gentle-ai-odd"`) {
					t.Error("missing plugin manifest")
				}
			}
			if !slices.Contains(changed, path) {
				t.Errorf("sync omitted %s", path)
			}
			runInstallInjectionSteps(t, rt)
			files, err := filepath.Glob(prompt)
			if err != nil || len(files) == 0 {
				t.Fatalf("missing guidance %s: %v", prompt, err)
			}
			guidance := readTextFile(t, files[0])
			for _, want := range []string{
				launch, progress, "more than 3 successful discovery calls", "When tracking tasks, update",
				"Use role markers only for ODD implementation writers and independent verifiers.",
				"Do not mark read-only explorers or command-only workers.",
				"ODD role: odd-worker", "ODD role: odd-verify", "## Allowed edit surfaces",
				"a real spec line", "Spec: odd/tasks/feature.md, T1, S1-S2", "Risk: item",
			} {
				if !strings.Contains(guidance, want) {
					t.Errorf("missing %q in %s", want, prompt)
				}
			}
			first := readTextFile(t, path)
			if changed := runSyncInjectionSteps(t, home, sel); slices.Contains(changed, path) || readTextFile(t, path) != first {
				t.Fatal("sync rewrote registrations")
			}
			var root map[string]json.RawMessage
			var events map[string][]struct {
				Matcher, Command, Type string
				Timeout                int
				Hooks                  []struct {
					Command, Type string
					Timeout       int
				}
			}
			if err := json.Unmarshal([]byte(first), &root); err != nil {
				t.Fatal(err)
			}
			cmd := "gentle-ai odd hook --agent " + string(agent)
			namespace, start, pre, post := "hooks", "UserPromptSubmit", "^(Agent|Task)$", ""
			if agent == model.AgentAntigravity {
				namespace, start, pre, post = "gentle-ai-odd", "PreInvocation", "invoke_subagent|call_mcp_tool", "*"
			}
			if err := json.Unmarshal(root[namespace], &events); err != nil {
				t.Fatal(err)
			}
			if agent == model.AgentClaudeCode {
				cmd = "GENTLE_AI_ODD_MANAGED=1 " + cmd
			}
			if strings.Count(first, cmd) != 3 {
				t.Fatal("expected three ODD hooks")
			}
			for event, matcher := range map[string]string{start: "", "PreToolUse": pre, "PostToolUse": post} {
				found := false
				for _, g := range events[event] {
					if event == "PreInvocation" {
						found = g.Command == cmd && g.Type == "command" && g.Timeout > 0
						break
					}
					if g.Matcher == matcher && len(g.Hooks) == 1 && g.Hooks[0].Command == cmd && g.Hooks[0].Type == "command" && g.Hooks[0].Timeout > 0 {
						found = true
					}
				}
				if !found {
					t.Errorf("missing %s %s", event, matcher)
				}
			}
			if _, err := uninstall.PartialUninstall(home, workspace, "dev", []string{string(agent)}, nil); err != nil {
				t.Fatal(err)
			}
			if agent == model.AgentAntigravity {
				for _, file := range []string{path, filepath.Join(filepath.Dir(path), "plugin.json")} {
					if _, err := os.Stat(file); !os.IsNotExist(err) {
						t.Errorf("left %s: %v", file, err)
					}
				}
			} else if strings.Contains(readTextFile(t, path), cmd) {
				t.Error("left managed Claude hooks")
			}
		})
	}
}

func TestODDHooksGPUI(t *testing.T) {
	home := installTestHome(t)
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GENTLE_AI_TODO_HOST", "gpui")
	t.Chdir(t.TempDir())
	sel := model.Selection{Agents: []model.AgentID{model.AgentClaudeCode, model.AgentAntigravity}}
	runInstallInjectionSteps(t, newTestInstallRuntime(t, home, sel))
	claude := readTextFile(t, filepath.Join(home, ".claude", "CLAUDE.md"))
	if !strings.Contains(claude, "with TodoWrite at each transition") || strings.Contains(claude, "TaskCreate/TaskUpdate or TodoWrite") {
		t.Error("Claude should use only the panel's TodoWrite tool")
	}
	config := filepath.Join(home, ".gemini", "config")
	rules, err := filepath.Glob(filepath.Join(config, "rules", "gentle-ai-*-orchestrator*.md"))
	if err != nil || len(rules) == 0 {
		t.Fatalf("missing Antigravity guidance: %v", err)
	}
	body := readTextFile(t, rules[0])
	if !strings.Contains(body, "update_steps") || strings.Contains(body, "task.md") {
		t.Error("Antigravity should update the panel, not the standalone artifact")
	}
	hooks := filepath.Join(config, "plugins", "gentle-ai-odd", "hooks.json")
	if strings.Count(readTextFile(t, hooks), "odd hook --agent antigravity --gpui") != 3 {
		t.Error("the contained plugin does not select GPUI progress")
	}
	if changed := runSyncInjectionSteps(t, home, sel); slices.Contains(changed, hooks) {
		t.Fatal("sync rewrote GPUI hooks")
	}
}

func TestODDAntigravityPreservesEditedPlugin(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".gemini", "config", "plugins", "gentle-ai-odd", "hooks.json")
	mustWriteFile(t, path, []byte(`{"user":{}}`))
	step := agentRoutingGuidanceStep{homeDir: home, scope: ScopeGlobal, agent: model.AgentAntigravity}
	if err := step.Run(); err == nil {
		t.Error("expected plugin conflict")
	}
	if readTextFile(t, path) != `{"user":{}}` {
		t.Error("overwrote user hook")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(path), "plugin.json")); !os.IsNotExist(err) {
		t.Fatal("activated user hooks")
	}
}

// An update replaces the plugin of a version that did not check run_agent.
func TestODDAntigravityUpdatesEarlierPlugin(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".gemini", "config", "plugins", "gentle-ai-odd", "hooks.json")
	step := agentRoutingGuidanceStep{homeDir: home, scope: ScopeGlobal, agent: model.AgentAntigravity}
	if err := step.Run(); err != nil {
		t.Fatal(err)
	}
	current := readTextFile(t, path)
	earlier := strings.Replace(current, `"invoke_subagent|call_mcp_tool"`, `"invoke_subagent"`, 1)
	if earlier == current {
		t.Fatal("the plugin does not check run_agent")
	}
	mustWriteFile(t, path, []byte(earlier))
	if err := step.Run(); err != nil {
		t.Fatal(err)
	}
	if readTextFile(t, path) != current {
		t.Error("kept the earlier plugin")
	}
}
