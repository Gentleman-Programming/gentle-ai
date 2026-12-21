package agentguidance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/components/filemerge"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

func TestStrictTDDOpenCodePrompt(t *testing.T) {
	for _, agent := range []model.AgentID{model.AgentOpenCode, model.AgentKilocode} {
		t.Run(string(agent), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "settings.jsonc")
			seed := `{"agent":{"gentle-orchestrator":{"prompt":"User note\n","permission":{"task":{"review-refuter":"allow"}}},"review-refuter":{"mode":"subagent"}},"custom":true}`
			if err := os.WriteFile(path, []byte(seed), 0600); err != nil {
				t.Fatal(err)
			}
			for _, enabled := range []bool{true, true, false, false} {
				result, err := InjectStrictTDDWithOptions(t.TempDir(), agent, enabled, RoutingOptions{SettingsPath: path})
				if err != nil {
					t.Fatal(err)
				}
				raw, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(string(raw), "gentle-ai:strict-tdd-mode") != enabled {
					t.Fatalf("enabled=%v: %s", enabled, raw)
				}
				// The JSONC-preserving merge keeps untouched members byte for byte.
				if !strings.Contains(string(raw), "User note") || !strings.Contains(string(raw), "review-refuter") || !strings.Contains(string(raw), `"custom":true`) {
					t.Fatalf("unrelated settings lost: %s", raw)
				}
				if result.Changed != (enabled != strings.Contains(seed, "gentle-ai:strict-tdd-mode")) {
					t.Fatalf("unexpected change: enabled=%v changed=%v", enabled, result.Changed)
				}
				seed = string(raw)
			}
		})
	}
}

func TestStrictTDDOpenCodeNativeSystemField(t *testing.T) {
	path := filepath.Join(t.TempDir(), "opencode.json")
	seed := `{"permissions":[],"agents":{"gentle-orchestrator":{"system":"User note\n"},"review-refuter":{"mode":"subagent"}}}`
	if err := os.WriteFile(path, []byte(seed), 0600); err != nil {
		t.Fatal(err)
	}

	if _, err := InjectStrictTDDWithOptions(t.TempDir(), model.AgentOpenCode, true, RoutingOptions{SettingsPath: path}); err != nil {
		t.Fatal(err)
	}
	root, err := filemerge.UnmarshalJSONObject(mustRead(t, path))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := root["agent"]; ok {
		t.Fatalf("enable on native document created a legacy agent map: %v", root)
	}
	system := nativeOrchestratorSystem(t, root)
	if !strings.Contains(system, "gentle-ai:strict-tdd-mode") {
		t.Fatalf("strict-TDD marker not written to agents.*.system: %q", system)
	}

	if _, err := InjectStrictTDDWithOptions(t.TempDir(), model.AgentOpenCode, false, RoutingOptions{SettingsPath: path}); err != nil {
		t.Fatal(err)
	}
	root, err = filemerge.UnmarshalJSONObject(mustRead(t, path))
	if err != nil {
		t.Fatal(err)
	}
	system = nativeOrchestratorSystem(t, root)
	if strings.Contains(system, "gentle-ai:strict-tdd-mode") {
		t.Fatalf("strict-TDD marker survived retirement in agents.*.system: %q", system)
	}
	if !strings.Contains(system, "User note") {
		t.Fatalf("user system prompt lost during retirement: %q", system)
	}
}

func TestStrictTDDOpenCodeLegacyPromptField(t *testing.T) {
	path := filepath.Join(t.TempDir(), "opencode.jsonc")
	seed := `{"agent":{"gentle-orchestrator":{"prompt":"User note\n\n<!-- gentle-ai:strict-tdd-mode -->\nStrict TDD Mode: enabled\n<!-- /gentle-ai:strict-tdd-mode -->\n"},"review-refuter":{"mode":"subagent"}}}`
	if err := os.WriteFile(path, []byte(seed), 0600); err != nil {
		t.Fatal(err)
	}

	if _, err := InjectStrictTDDWithOptions(t.TempDir(), model.AgentOpenCode, false, RoutingOptions{SettingsPath: path}); err != nil {
		t.Fatal(err)
	}
	root, err := filemerge.UnmarshalJSONObject(mustRead(t, path))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := root["agents"]; ok {
		t.Fatalf("retirement on legacy document created a native agents map: %v", root)
	}
	prompt := legacyOrchestratorPrompt(t, root)
	if strings.Contains(prompt, "gentle-ai:strict-tdd-mode") {
		t.Fatalf("strict-TDD marker survived retirement in agent.*.prompt: %q", prompt)
	}
	if !strings.Contains(prompt, "User note") {
		t.Fatalf("user prompt lost during retirement: %q", prompt)
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func nativeOrchestratorSystem(t *testing.T, root map[string]any) string {
	t.Helper()
	agents, _ := root["agents"].(map[string]any)
	orchestrator, _ := agents["gentle-orchestrator"].(map[string]any)
	system, _ := orchestrator["system"].(string)
	return system
}

func legacyOrchestratorPrompt(t *testing.T, root map[string]any) string {
	t.Helper()
	agents, _ := root["agent"].(map[string]any)
	orchestrator, _ := agents["gentle-orchestrator"].(map[string]any)
	prompt, _ := orchestrator["prompt"].(string)
	return prompt
}

func TestStrictTDDOpenCodeMalformedSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.jsonc")
	if err := os.WriteFile(path, []byte(`{"agent":`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := InjectStrictTDDWithOptions(t.TempDir(), model.AgentOpenCode, true, RoutingOptions{SettingsPath: path}); err == nil {
		t.Fatal("malformed settings accepted")
	}
	raw, _ := os.ReadFile(path)
	if string(raw) != `{"agent":` {
		t.Fatal("malformed settings modified")
	}
}
