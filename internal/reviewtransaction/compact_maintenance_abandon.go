package reviewtransaction

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type CompactMaintenanceReplacement struct {
	PredecessorRevision       string                  `json:"predecessor_revision"`
	PredecessorTargetIdentity string                  `json:"predecessor_target_identity"`
	LineageID                 string                  `json:"lineage_id"`
	TargetIdentity            string                  `json:"target_identity"`
	Lenses                    []string                `json:"lenses"`
	LensesReason              string                  `json:"lenses_reason"`
	Escalate                  *CompactAgentEscalation `json:"escalate,omitempty"`
}

// MaintenanceStartSelector returns the ordinary START slot, or empty when
// the facade cannot reproduce the frozen options on this candidate.
type MaintenanceStartSelector func(context.Context, string, CompactState, Snapshot) string

func planMaintenanceAbandon(ctx context.Context, repo, base, worktree string, entry AuthorityInventoryEntry, selectStart MaintenanceStartSelector) (compactAbandonPlan, *CompactMaintenanceReplacement) {
	plan, err := planCompactAbandon(ctx, repo, base, entry.LineageID, true)
	s := plan.pristine
	if err != nil || plan.revision != entry.Revision || s == nil || len(plan.steps) != 1 || !pristineMaintenanceProof(plan.steps[0].proof, plan.steps[0].residue) ||
		s.ReviewerDispatch != ReviewerUnissued || s.InitialAtomicStart.WorktreeIdentity != worktree || s.FrozenRequestContext != nil || s.RequestContextHash != "" {
		return plan, nil
	}
	selector := s.InitialAtomicStart.Selector
	if selector.Kind != TargetCurrentChanges || selector.Projection != "" || selector.BaseRef != "" || selector.Revision != "" || len(selector.IntendedUntracked)+len(selector.LedgerIDs) != 0 {
		return plan, nil
	}
	live, changed, err := (SnapshotBuilder{Repo: repo}).compareLiveSnapshot(ctx, s.InitialSnapshot)
	if err != nil || !changed || !s.HasChangedSuccessorCandidate(live) || len(live.Paths) == 0 || !slices.Equal(live.Paths, s.InitialSnapshot.Paths) {
		return plan, nil
	}
	name := selectStart(ctx, repo, *s, live)
	if name == "" || name == entry.LineageID {
		return plan, nil
	}
	if occupied, err := ExactReviewLineageOccupied(ctx, repo, name); err != nil || occupied {
		return plan, nil
	}
	if consumed, err := CompactTargetConsumed(ctx, repo, live.Identity); err != nil || consumed {
		return plan, nil
	}
	// Never retry a prepared move or reuse a quarantined slot.
	entries, err := os.ReadDir(filepath.Join(base, "quarantine"))
	if err != nil && !os.IsNotExist(err) {
		return plan, nil
	}
	for _, prior := range entries {
		if strings.HasPrefix(prior.Name(), entry.LineageID+"-") || strings.HasPrefix(prior.Name(), name+"-") {
			return plan, nil
		}
	}
	plan.steps[0].proof.Schema = compactPristineMaintenanceSchema
	return plan, &CompactMaintenanceReplacement{PredecessorRevision: plan.revision, PredecessorTargetIdentity: plan.snapshotIdentity,
		LineageID: name, TargetIdentity: live.Identity, Lenses: s.SelectedLenses, LensesReason: s.LensSelectionReason, Escalate: s.AgentEscalation}
}
