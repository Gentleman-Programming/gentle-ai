package agentguidance_test

import (
	"os"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/catalog"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/agentguidance"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

// Only Claude and Antigravity launch delegated agents in the background by
// default; every other runtime keeps its own delegation policy.
func TestInstalledGuidanceBackgroundDelegation(t *testing.T) {
	t.Parallel()

	const rule = "Launch delegated agents in the background by default"
	want := map[model.AgentID][]string{
		model.AgentClaudeCode:  {rule, "`run_in_background`"},
		model.AgentAntigravity: {rule, "Prefer Gentle Shell's `run_agent`"},
	}
	for _, agent := range catalog.AllAgents() {
		t.Run(string(agent.ID), func(t *testing.T) {
			t.Parallel()

			result, err := agentguidance.InjectRoutingWithOptions(t.TempDir(), agent.ID, agentguidance.RoutingOptions{})
			if err != nil {
				t.Fatalf("InjectRouting(%q) error = %v", agent.ID, err)
			}
			var installed strings.Builder
			for _, file := range result.Files {
				content, err := os.ReadFile(file)
				if err != nil {
					t.Fatal(err)
				}
				installed.Write(content)
			}
			if want[agent.ID] == nil {
				if strings.Contains(installed.String(), rule) {
					t.Errorf("installed guidance carries %q", rule)
				}
				return
			}
			for _, text := range want[agent.ID] {
				if got := strings.Count(installed.String(), text); got != 1 {
					t.Errorf("installed guidance carries %q %d times, want 1", text, got)
				}
			}
		})
	}
}
