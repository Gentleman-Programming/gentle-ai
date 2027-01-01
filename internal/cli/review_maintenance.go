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
	flags := newReviewFlagSet("review maintenance", stdout, "Report review.reclaim (mark empty residue), review.abandon (quarantine a stale unissued Pi review), or none. Supply the exact binding once to execute. No START or approval. Supply each flag once.")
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

func reviewMaintenanceStart(ctx context.Context, root string, state reviewtransaction.CompactState, live reviewtransaction.Snapshot) string {
	if _, successor := reviewSuccessorRevision(state.LineageID); successor || state.PolicyHash != facadePayloadHash([]byte(facadeReviewPolicy)) || reviewStartEmptyCandidateScope(live) {
		return ""
	}
	builder := reviewtransaction.SnapshotBuilder{Repo: root}
	scope, err := reviewIntendedUntrackedScopeForTarget(ctx, builder, reviewSingleValueFlag{}, nil, reviewSingleValueFlag{})
	if err != nil || scope.NeedsSelection {
		return ""
	}
	assessment, err := builder.AssessSnapshotRisk(ctx, live)
	if err != nil {
		return ""
	}
	assessment = escalateReviewStartAssessment(assessment, state.AgentEscalation)
	if assessment.Level != reviewtransaction.RiskHigh {
		return ""
	}
	lenses, err := facadeSelectedLenses(assessment, "reliability")
	if state.LensSelectionReason != "" {
		lenses, err = reviewtransaction.SelectAgentReviewLenses(assessment, state.SelectedLenses)
	}
	if err != nil || len(lenses) == 0 || !slices.Equal(lenses, state.SelectedLenses) {
		return ""
	}
	request, err := prepareReviewFacadeCompactAtomicStartFor(ctx, root, "", "", state.InitialAtomicStart.Selector, live, assessment, assessment.ChangedLines, lenses, state.LensSelectionReason, "pi")
	if err != nil || state.AgentEscalation != nil && request.State.FreezeAgentEscalation(*state.AgentEscalation) != nil {
		return ""
	}
	return request.Binding.LineageID
}
