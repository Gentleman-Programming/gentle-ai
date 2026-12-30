package cli

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"

	"github.com/gentleman-programming/gentle-ai/v5/internal/reviewtransaction"
)

// One atomic START slot per terminal revision, not per edit. The name
// identifies the untouched predecessor even if several fixes race. An
// ordinary successor is never itself a source for another automatic START.
const reviewSuccessorPrefix = "successor-"

func reviewSuccessorRevision(name string) (string, bool) {
	suffix, ok := strings.CutPrefix(name, reviewSuccessorPrefix)
	return "sha256:" + suffix, ok && validReviewCapabilitySHA256("sha256:"+suffix)
}

func reviewUnknownSuccessor(ctx context.Context, root, lineage, revision string, target reviewtransaction.Target, live reviewtransaction.Snapshot) (string, *reviewtransaction.CompactState, error) {
	// Both STATUS and START must still see the predecessor as the owner.
	owner, current, err := reviewtransaction.AssessTargetStatusWithSnapshot(ctx, root, reviewtransaction.TargetStatusRequest{Target: target})
	_, successor := reviewSuccessorRevision(owner.LineageID)
	if err != nil || current.Identity != live.Identity || owner.Revision != revision || lineage != "" && owner.LineageID != lineage ||
		owner.Action != reviewtransaction.TargetStatusActionRecover || owner.Escalation == nil || owner.Escalation.Cause != "unknown_causality" || successor {
		return "", nil, err
	}
	_, record, err := discoverCompactFacadeReview(ctx, root, owner.LineageID, false)
	if err != nil || record.HistoricalCompat || record.Revision != revision || record.State.PolicyHash != facadePayloadHash([]byte(facadeReviewPolicy)) {
		return "", nil, err
	}
	name := reviewSuccessorPrefix + strings.TrimPrefix(revision, "sha256:")
	occupied, err := reviewtransaction.ExactReviewLineageOccupied(ctx, root, name)
	if err != nil || occupied {
		return "", nil, err
	}
	consumed, err := reviewtransaction.CompactTargetConsumed(ctx, root, live.Identity)
	if err != nil || consumed {
		return "", nil, err
	}
	builder := reviewtransaction.SnapshotBuilder{Repo: root}
	changed, err := builder.ChangedEscalationFinding(ctx, record.State, live)
	if err != nil || !changed {
		return "", nil, err
	}
	assessment, err := builder.AssessSnapshotRisk(ctx, live)
	if err != nil {
		return "", nil, err
	}
	assessment = escalateReviewStartAssessment(assessment, record.State.AgentEscalation)
	lenses, err := facadeSelectedLenses(assessment, "reliability")
	if err != nil || len(lenses) == 0 || record.State.LensSelectionReason == "" && !slices.Equal(lenses, record.State.SelectedLenses) {
		return "", nil, nil
	}
	return name, &record.State, nil
}

func reviewSuccessorRequest(ctx context.Context, root, name, revision string, target reviewtransaction.Target, live reviewtransaction.Snapshot, lenses []string, reason string, escalation *reviewtransaction.CompactAgentEscalation) (string, error) {
	// An occupied slot may only replay its own frozen inputs. Atomic START
	// compares the complete binding, including the target and request hash.
	_, active, err := discoverCompactFacadeReview(ctx, root, name, false)
	state := &active.State
	if err != nil {
		var absent *reviewCompactFacadeLineageAbsentError
		if !errors.As(err, &absent) {
			return "", err
		}
		eligible, predecessor, err := reviewUnknownSuccessor(ctx, root, "", revision, target, live)
		if err != nil {
			return "", err
		}
		if eligible != name {
			return "", errors.New("successor no longer eligible; rerun gentle-ai review status with the same predecessor lineage and selectors")
		}
		if _, err := reviewStatusRecoverySuccessor(ctx, root, ReviewTransitionBinding{LineageID: predecessor.LineageID, TargetIdentity: live.Identity}, ""); err != nil {
			return "", err
		}
		state = predecessor
	}
	if !slices.Equal(lenses, state.SelectedLenses) || reason != state.LensSelectionReason || !reflect.DeepEqual(escalation, state.AgentEscalation) {
		return "", errors.New("successor options changed; rerun gentle-ai review status with the same predecessor lineage and selectors")
	}
	if state.FrozenRequestContext != nil {
		return *state.FrozenRequestContext, nil
	}
	return "", nil
}
