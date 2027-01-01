package reviewassets_test

import (
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/components/reviewassets"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

// A rejected correction ends its transaction, not the work (#6582). Every
// runtime's contract keeps the one-correction limit and sends an untried fix to
// a fresh review with fresh consent; bench journey j123 drives the native route.
func TestReviewContractContinuesAfterARejectedCorrection(t *testing.T) {
	for agent, freshStart := range map[model.AgentID]string{
		model.AgentClaudeCode: "run STATUS with the same target selectors and no `--lineage`, and take its fresh START",
		model.AgentCodex:      "run STATUS with the same target selectors and no `--lineage`, and take its fresh START",
		model.AgentOpenCode:   "run STATUS with the same target selectors and no `--lineage`, and take its fresh START",
		model.AgentPi:         "call facade `inspect` with the same target selectors and without the old `lineageId`, and take its fresh START",
	} {
		contract, err := reviewassets.ReviewExecutionContractFor(agent)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{
			"permits at most one bounded correction",
			"A correction the targeted validator rejects closes that lineage `escalated`; the finding is still work, not a stop.",
			"With an untried fix, change the candidate, " + freshStart,
			"never reuse the escalated lineage or resubmit the rejected bytes.",
			"With no new hypothesis, or when the user leaves the candidate unreviewed, stop and report the attempts.",
			"For a rejected correction or `unknown_causality`, follow the distinct changed-candidate routes above.",
		} {
			if strings.Count(contract, want) != 1 {
				t.Errorf("%s contract carries %q %d times, want 1", agent, want, strings.Count(contract, want))
			}
		}
	}
}
