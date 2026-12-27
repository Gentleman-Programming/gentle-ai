package agentguidance_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/components/agentguidance"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/reviewassets"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

// The user-global Claude Code and Codex cores keep the review contract up to
// its entry rule; every later line moves to the verification module, and the
// pointer says when to read it and what to do when it is missing.
func TestReviewContractLifecycleMovesToVerificationModule(t *testing.T) {
	for agent, options := range map[model.AgentID]agentguidance.RoutingOptions{
		model.AgentClaudeCode: {ClaudeGlobalModules: true},
		model.AgentCodex:      {CodexGlobalModules: true},
	} {
		t.Run(string(agent), func(t *testing.T) {
			contract, err := reviewassets.ReviewExecutionContractFor(agent)
			if err != nil {
				t.Fatal(err)
			}
			split := strings.Index(contract, "## Lens selection\n")
			if split < 0 || !strings.Contains(contract[:split], "\n## Entry rule\n") {
				t.Fatal("review contract no longer opens its lifecycle right after the entry rule")
			}
			resident, lifecycle := strings.TrimSpace(contract[:split]), contract[split:]

			result, err := agentguidance.InjectRoutingWithOptions(t.TempDir(), agent, options)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(filepath.Dir(result.Files[0]), "gentle-ai", "orchestrator", "orchestrator-verification.md")
			module, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("review module not installed: %v", err)
			}
			raw, err := os.ReadFile(result.Files[0])
			if err != nil {
				t.Fatal(err)
			}
			core := string(raw)

			if !strings.HasSuffix(string(module), "\n\n"+lifecycle+"\n") {
				t.Error("review module does not end with the exact lifecycle text")
			}
			_, after, found := strings.Cut(core, resident+"\n\n")
			if !found || strings.Count(core, resident) != 1 {
				t.Fatal("core lost the contract title, preamble or entry rule")
			}
			pointer, _, _ := strings.Cut(after, "\n")
			for _, want := range []string{
				"On demand: when ", "read `" + path + "`", "to the end of the file",
				"inspect, status, start, capture, acknowledge, recover, abandon", "resume a review", "compaction",
				"missing, do not start a review", "run `gentle-ai sync`",
			} {
				if !strings.Contains(pointer, want) {
					t.Errorf("pointer %q is missing %q", pointer, want)
				}
			}
			headings := 0
			for _, line := range strings.Split(lifecycle, "\n") {
				if !strings.HasPrefix(line, "## ") && !strings.HasPrefix(line, "### ") {
					continue
				}
				headings++
				if strings.Contains(core, line+"\n") {
					t.Errorf("core still carries contract heading %q", line)
				}
			}
			if headings == 0 {
				t.Fatal("contract has no headings to check; the assertion would be vacuous")
			}
		})
	}
}
