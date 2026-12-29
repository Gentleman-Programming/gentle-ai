package reviewassets_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/agents"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/opencodeagents"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/reviewassets"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

// installedJudgmentAgents returns the Judgment Day agents a runtime installs,
// by role: Markdown files for the native agent runtimes, prompts for the
// OpenCode-compatible ones.
func installedJudgmentAgents(t *testing.T, agent model.AgentID) map[string]string {
	t.Helper()
	installed := map[string]string{}
	if agent == model.AgentOpenCode || agent == model.AgentKilocode {
		for _, spec := range opencodeagents.Parity(agent) {
			if strings.HasPrefix(spec.Name, "jd-") {
				entry, err := opencodeagents.Entry(spec)
				if err != nil {
					t.Fatal(err)
				}
				installed[spec.Name] = entry["prompt"].(string)
			}
		}
		return installed
	}
	adapter, err := agents.NewAdapter(agent)
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	if _, err := reviewassets.InstallNativeAgents(home, adapter, reviewassets.InstallOptions{}); err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{"jd-judge-a", "jd-judge-b", "jd-fix-agent"} {
		data, err := os.ReadFile(filepath.Join(adapter.SubAgentsDir(home), role+".md"))
		if err != nil {
			t.Fatal(err)
		}
		installed[role] = string(data)
	}
	return installed
}

// TestInstalledJudgesHaveOneOutputContract: every installed judge asks for the
// native findings/evidence JSON and nothing else, so no instruction next to it
// may demand another shape or prose around it (#6437).
func TestInstalledJudgesHaveOneOutputContract(t *testing.T) {
	for _, agent := range []model.AgentID{
		model.AgentClaudeCode, model.AgentKiroIDE, model.AgentCursor,
		model.AgentAntigravity, model.AgentOpenCode, model.AgentKilocode,
	} {
		t.Run(string(agent), func(t *testing.T) {
			installed := installedJudgmentAgents(t, agent)
			if len(installed) != 3 {
				t.Fatalf("installed %d Judgment Day agents, want 3", len(installed))
			}
			for _, role := range []string{"jd-judge-a", "jd-judge-b"} {
				for _, want := range []string{
					"Return one JSON object and no prose.",
					reviewassets.NativeReviewerResultSchema,
					"The only allowed top-level fields are findings and evidence, and the only allowed finding fields are location, severity, claim, evidence_class, causal_disposition, and proof_refs.",
				} {
					if !strings.Contains(installed[role], want) {
						t.Errorf("%s is missing %q", role, want)
					}
				}
				for _, conflict := range []string{
					"Skill Resolution", "structured format specified", `"rows"`, `"resolutions"`, "candidate rows",
					"suggested verification", "say so clearly", "Assume the code has bugs",
				} {
					if strings.Contains(installed[role], conflict) {
						t.Errorf("%s still says %q", role, conflict)
					}
				}
			}
			if strings.Contains(installed["jd-fix-agent"], "{injected|") {
				t.Error("jd-fix-agent reports the unknown skill resolution value `injected`")
			}
			if fix := installed["jd-fix-agent"]; strings.Contains(fix, "{paths-injected|") && !strings.Contains(fix, "|paths-invalid|") {
				t.Error("jd-fix-agent cannot report skill paths that failed to load")
			}
		})
	}
}
