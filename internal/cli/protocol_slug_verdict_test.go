package cli

import (
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

// TestComputeSlugSlimVerdictsSafestWinsAcrossDivergentPair pins JD-017: the
// per-slug forwarding verdict uses AND (safest-wins) semantics across every
// adapter sharing a slug. No two agents share a slug today, so the pair is one
// agent listed twice, with a fabricated isSlim answer per occurrence.
func TestComputeSlugSlimVerdictsSafestWinsAcrossDivergentPair(t *testing.T) {
	agentIDs := []model.AgentID{model.AgentGeminiCLI, model.AgentGeminiCLI}

	tests := []struct {
		name        string
		slim        [2]bool
		wantVerdict bool
	}{
		{name: "both slim -> slim", slim: [2]bool{true, true}, wantVerdict: true},
		{name: "both full -> full", slim: [2]bool{false, false}, wantVerdict: false},
		{name: "divergent (one slim, one full) -> safest-wins full", slim: [2]bool{true, false}, wantVerdict: false},
		{name: "divergent, other order -> still safest-wins full", slim: [2]bool{false, true}, wantVerdict: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			verdicts := computeSlugSlimVerdicts(agentIDs, func(model.AgentID) bool {
				calls++
				return tt.slim[calls-1]
			})
			got, ok := verdicts["gemini-cli"]
			if !ok {
				t.Fatalf("computeSlugSlimVerdicts() missing verdict for shared slug %q", "gemini-cli")
			}
			if got != tt.wantVerdict {
				t.Fatalf("computeSlugSlimVerdicts() verdict = %v, want %v", got, tt.wantVerdict)
			}
		})
	}
}

// TestComputeSlugSlimVerdictsSkipsAgentsWithoutSetupSlug ensures agents
// without an engram setup slug (e.g. Cursor, VS Code Copilot) are excluded
// from the verdict map entirely, matching the pre-extraction inline loop.
func TestComputeSlugSlimVerdictsSkipsAgentsWithoutSetupSlug(t *testing.T) {
	agentIDs := []model.AgentID{model.AgentCursor}

	verdicts := computeSlugSlimVerdicts(agentIDs, func(model.AgentID) bool {
		return true
	})
	if len(verdicts) != 0 {
		t.Fatalf("computeSlugSlimVerdicts() = %v, want empty map for an agent with no setup slug", verdicts)
	}
}
