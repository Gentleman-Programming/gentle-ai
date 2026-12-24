package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"

	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
	"github.com/gentleman-programming/gentle-ai/v5/internal/pipeline"
	"github.com/gentleman-programming/gentle-ai/v5/internal/system"
)

// The destinations are spelled out: resolving them through the adapter would
// only prove that the adapter agrees with itself (#1841).
func codexProject(t *testing.T, config string) (home, workspace, configPath string) {
	t.Helper()
	home, workspace = installTestHome(t), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Chdir(workspace)
	configPath = filepath.Join(workspace, ".codex", "config.toml")
	if config != "" {
		mustWriteFile(t, configPath, []byte(config))
	}
	return home, workspace, configPath
}

func installCodexProject(t *testing.T) error {
	t.Helper()
	_, err := RunInstall([]string{"--scope=workspace", "--agent=codex", "--components=persona"}, system.DetectionResult{})
	return err
}

func developerInstructions(t *testing.T, path string) (string, map[string]any) {
	t.Helper()
	doc := map[string]any{}
	if _, err := toml.DecodeFile(path, &doc); err != nil {
		t.Fatalf("config.toml is not valid TOML: %v", err)
	}
	text, _ := doc["developer_instructions"].(string)
	return text, doc
}

func TestWorkspaceInstallPublishesCodexGuidanceInProjectConfig(t *testing.T) {
	const mine = "model = \"mine\"\n\n[mcp_servers.mine]\ncommand = \"x\"\n"
	home, workspace, config := codexProject(t, mine)
	const rootDoc = "# Project instructions\n"
	mustWriteFile(t, filepath.Join(workspace, "AGENTS.md"), []byte(rootDoc))

	if err := installCodexProject(t); err != nil {
		t.Fatal(err)
	}
	text, doc := developerInstructions(t, config)
	if text != readTextFile(t, filepath.Join(workspace, ".codex", "AGENTS.md")) {
		t.Fatal("published guidance differs from the staged one")
	}
	for _, section := range []string{"persona", "orchestrator", "agent-routing"} {
		if !strings.Contains(text, "<!-- gentle-ai:"+section+" -->") {
			t.Errorf("published guidance omits section %q", section)
		}
	}
	if servers, _ := doc["mcp_servers"].(map[string]any); doc["model"] != "mine" || servers["mine"] == nil {
		t.Errorf("user settings lost: %v", doc)
	}
	first := readTextFile(t, config)
	if !strings.HasSuffix(first, mine) {
		t.Error("user bytes changed")
	}
	if got := readTextFile(t, filepath.Join(workspace, "AGENTS.md")); got != rootDoc {
		t.Errorf("root AGENTS.md changed to %q", got)
	}
	if _, err := os.Stat(filepath.Join(home, ".codex", "config.toml")); !os.IsNotExist(err) {
		t.Errorf("workspace install touched the global Codex config: %v", err)
	}

	if err := installCodexProject(t); err != nil {
		t.Fatal(err)
	}
	if second := readTextFile(t, config); second != first {
		t.Error("a second install changed config.toml")
	}
}

func TestWorkspaceInstallKeepsUserDeveloperInstructions(t *testing.T) {
	for name, mine := range map[string]string{
		"already set":  "developer_instructions = \"mine\"\n",
		"invalid TOML": "model = \n",
		"cut block":    codexGuidanceBegin + "\nmodel = \"mine\"\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, _, config := codexProject(t, mine)
			if err := installCodexProject(t); err == nil || !strings.Contains(err.Error(), "config.toml") {
				t.Fatalf("err = %v, want a refusal that names config.toml", err)
			}
			if got := readTextFile(t, config); got != mine {
				t.Fatalf("config.toml changed to %q", got)
			}
		})
	}
}

func TestWorkspaceInstallRollbackRestoresCodexProjectConfig(t *testing.T) {
	for name, mine := range map[string]string{"new": "", "existing": "model = \"mine\"\n"} {
		t.Run(name, func(t *testing.T) {
			_, _, config := codexProject(t, mine)
			previous := installStagePlan
			t.Cleanup(func() { installStagePlan = previous })
			published := false
			installStagePlan = func(rt *installRuntime) pipeline.StagePlan {
				plan := previous(rt)
				plan.Apply = append(plan.Apply, antigravityTestStep{id: "test:fail", run: func() error {
					published = strings.Contains(readTextFile(t, config), codexGuidanceBegin)
					return errors.New("injected failure")
				}})
				return plan
			}
			if err := installCodexProject(t); err == nil || !published {
				t.Fatalf("err = %v, published = %v; want a failure after publishing", err, published)
			}
			raw, err := os.ReadFile(config)
			if mine == "" && !os.IsNotExist(err) {
				t.Fatalf("rollback left a new config.toml: %v", err)
			}
			if string(raw) != mine {
				t.Fatalf("rollback left %q, want %q", raw, mine)
			}
		})
	}
}

func TestPublishCodexProjectGuidanceEdges(t *testing.T) {
	workspace := t.TempDir()
	staged := filepath.Join(workspace, ".codex", "AGENTS.md")
	config := filepath.Join(workspace, ".codex", "config.toml")

	// Marker lines inside the user's own string are not the managed block.
	const mine = "notes = '''\n" + codexGuidanceBegin + "\nkeep\n" + codexGuidanceEnd + "\n'''\n"
	mustWriteFile(t, config, []byte(mine))
	for _, body := range []string{"x = '''y''' \\ \"z\"", "\x1b[31mred\x1b[0m", codexGuidanceEnd} {
		text := "<!-- gentle-ai:persona -->\n" + body + "\n<!-- /gentle-ai:persona -->\n"
		mustWriteFile(t, staged, []byte(text))
		if _, err := publishCodexProjectGuidance(workspace); err != nil {
			t.Fatal(err)
		}
		if got, _ := developerInstructions(t, config); got != text {
			t.Fatalf("developer_instructions = %q, want %q", got, text)
		}
	}

	// Without managed guidance the block is retired and the user's bytes stay.
	mustWriteFile(t, staged, []byte("# Written by the user\n"))
	if _, err := publishCodexProjectGuidance(workspace); err != nil {
		t.Fatal(err)
	}
	if got := readTextFile(t, config); got != mine {
		t.Fatalf("config.toml = %q, want %q", got, mine)
	}
}

func TestPublishCodexProjectGuidanceRefusesLinkedDirectory(t *testing.T) {
	workspace, outside := t.TempDir(), t.TempDir()
	mustWriteFile(t, filepath.Join(outside, "AGENTS.md"), []byte("<!-- gentle-ai:persona -->\n"))
	if err := os.Symlink(outside, filepath.Join(workspace, ".codex")); err != nil {
		t.Skip(err)
	}
	if _, err := publishCodexProjectGuidance(workspace); err == nil {
		t.Fatal("published through a linked .codex")
	}
}

func TestCodexProjectGuidanceStaysOutOfGlobalScope(t *testing.T) {
	codex := []model.AgentID{model.AgentCodex}
	if steps := codexProjectGuidanceSteps("test", "/repo", ScopeGlobal, codex, nil); steps != nil {
		t.Fatal("global scope publishes project guidance")
	}
	if steps := codexProjectGuidanceSteps("test", "/repo", ScopeWorkspace, []model.AgentID{model.AgentOpenCode}, nil); steps != nil {
		t.Fatal("publishes without Codex selected")
	}
}
