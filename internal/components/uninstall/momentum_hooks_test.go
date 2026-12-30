package uninstall

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

func TestMomentumHooksFullRemoval(t *testing.T) {
	for _, agent := range []model.AgentID{model.AgentClaudeCode, model.AgentCodex} {
		t.Run(string(agent), func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("CODEX_HOME", "")
			svc, err := NewService(home, t.TempDir(), "dev")
			if err != nil {
				t.Fatal(err)
			}
			adapter, _ := svc.registry.Get(agent)
			path := adapter.SettingsPath(home)
			events := []string{"UserPromptSubmit", "PreToolUse", "PostToolUse", "Stop", "Interrupt"}
			other := model.AgentCodex
			if agent == model.AgentCodex {
				path = filepath.Join(adapter.GlobalConfigDir(home), "hooks.json")
				other = model.AgentClaudeCode
			} else {
				events = append(events, "PostToolUseFailure", "PermissionDenied", "StopFailure")
			}
			cmd := "gentle-ai momentum hook --agent " + string(agent)
			foreign := "gentle-ai momentum hook --agent " + string(other)
			const prefix = "{\n // keep\n \"disableAllHooks\": true,\n "
			seed := prefix + `"hooks":{"SessionStart":[{"hooks":[{"command":"` + cmd + `"}]}]`
			for _, event := range events {
				seed += `,"` + event + `":[{"hooks":[{"type":"command","command":"` + cmd + `"},{"command":"` + cmd + ` extra"},{"command":"` + foreign + `"}]}]`
			}
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(seed+"}}"), 0o644); err != nil {
				t.Fatal(err)
			}
			built, err := svc.buildPlan([]model.AgentID{agent}, withoutComponent(fullAgentRemovalComponents, model.ComponentSDD))
			if err != nil {
				t.Fatal(err)
			}
			for _, op := range built.operations {
				if op.typeID != opRewriteFile || op.path != path {
					continue
				}
				for _, wantChanged := range []bool{agent == model.AgentClaudeCode, false} {
					changed, removed, err := op.apply(path)
					if err != nil || changed != wantChanged || removed {
						t.Fatalf("changed=%t removed=%t err=%v, want changed=%t", changed, removed, err, wantChanged)
					}
				}
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			got := string(raw)
			if agent == model.AgentCodex {
				if got != seed+"}}" {
					t.Fatalf("uninstall changed Codex hooks: %s", got)
				}
				return
			}
			if !strings.HasPrefix(got, prefix) || strings.Count(got, cmd+`"`) != 1 ||
				strings.Count(got, cmd+" extra") != len(events) || strings.Count(got, foreign) != len(events) {
				t.Fatalf("unexpected retained hooks: %s", got)
			}
		})
	}
}
