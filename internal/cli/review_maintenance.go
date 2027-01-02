package cli

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"

	"github.com/gentleman-programming/gentle-ai/v5/internal/reviewtransaction"
)

func runReviewMaintenance(ctx context.Context, args []string, stdout io.Writer) error {
	flags := newReviewFlagSet("review maintenance", stdout, "Report review.reclaim (mark empty residue, which stays visible and occupied), review.abandon (quarantine a stale unissued Pi review), or none. Supply the exact binding once to execute. No START, reuse or approval. Supply each flag once.")
	var cwd, lineage, binding reviewRepeatedPathFlag
	flags.Var(&cwd, "cwd", "repository path (default .)")
	flags.Var(&lineage, "lineage", "explicit compact lineage")
	flags.Var(&binding, "binding", "exact opaque maintenance binding to execute")
	// Only the parser knows whether --help was consumed as a selector value.
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return reviewPreflightError(err)
	}
	// guard:population maintenance-selectors fail-closed: require one nonempty lineage, at most one nonempty value each for cwd and binding, and no positional arguments.
	if flags.NArg() != 0 || len(lineage) != 1 || lineage[0] == "" || len(cwd) > 1 || len(binding) > 1 || slices.Contains(cwd, "") || slices.Contains(binding, "") {
		usage := "supply each flag once with a non-empty value: gentle-ai review maintenance --cwd ROOT --lineage ID"
		if len(binding) > 0 {
			usage += " [--binding EXACT]"
		}
		return errors.New(usage)
	}
	result, err := reviewtransaction.CompactMaintenance(ctx, cmp.Or(cwd.String(), "."), lineage[0], binding.String(), authorizeReviewAuthorityMutation, reviewMaintenanceStart)
	if err != nil && result.Record == nil {
		return err
	}
	encodeErr := encodeReviewJSON(stdout, result)
	if encodeErr != nil && result.Record != nil && result.Record.Status == reviewtransaction.CompactReclaimCommitted {
		return fmt.Errorf("maintenance publication uncertain: %w", encodeErr)
	}
	return errors.Join(err, encodeErr)
}

// reviewMaintenanceStart names the ordinary START slot only when the frozen
// options still select the same high-risk review for the live candidate.
func reviewMaintenanceStart(ctx context.Context, root string, state reviewtransaction.CompactState, live reviewtransaction.Snapshot) string {
	_, successor := reviewSuccessorRevision(state.LineageID)
	// guard:population maintenance-start-origin too-loose: require a non-successor review under the current default policy and a nonempty candidate.
	if successor || state.PolicyHash != facadePayloadHash([]byte(facadeReviewPolicy)) || reviewStartEmptyCandidateScope(live) {
		return ""
	}
	builder := reviewtransaction.SnapshotBuilder{Repo: root}
	scope, err := reviewIntendedUntrackedScopeForTarget(ctx, builder, reviewSingleValueFlag{}, nil, reviewSingleValueFlag{})
	// guard:population maintenance-start-untracked fail-closed: undeclared untracked files require a caller's choice.
	if err != nil || scope.NeedsSelection {
		return ""
	}
	assessment, err := builder.AssessSnapshotRisk(ctx, live)
	if err != nil {
		return ""
	}
	assessment = escalateReviewStartAssessment(assessment, state.AgentEscalation)
	// guard:population maintenance-start-risk too-loose: only a high-risk candidate starts a replacement review automatically.
	if assessment.Level != reviewtransaction.RiskHigh {
		return ""
	}
	lenses, err := facadeSelectedLenses(assessment, "reliability")
	if state.LensSelectionReason != "" {
		lenses, err = reviewtransaction.SelectAgentReviewLenses(assessment, state.SelectedLenses)
	}
	// guard:population maintenance-start-lenses fail-closed: the live candidate must select exactly the frozen lenses.
	if err != nil || len(lenses) == 0 || !slices.Equal(lenses, state.SelectedLenses) {
		return ""
	}
	request, err := prepareReviewFacadeCompactAtomicStartFor(ctx, root, "", "", state.InitialAtomicStart.Selector, live, assessment, assessment.ChangedLines, lenses, state.LensSelectionReason, "pi")
	// guard:population maintenance-start-request fail-closed: ordinary START must accept the same options and escalation.
	if err != nil || state.AgentEscalation != nil && request.State.FreezeAgentEscalation(*state.AgentEscalation) != nil {
		return ""
	}
	// guard:population maintenance-start-budget too-loose: never retire a review whose replacement START would refuse as over budget.
	if reviewLensContextCompactAtomicStartBudgetRefusal(ctx, root, request) != nil {
		return ""
	}
	return request.Binding.LineageID
}
