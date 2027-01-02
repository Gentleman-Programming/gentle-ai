package reviewtransaction

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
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

type maintenanceAbandon struct {
	selectStart MaintenanceStartSelector
	plan        compactAbandonPlan
	replacement *CompactMaintenanceReplacement
}

// inspect runs after the caller verified the locks and the sole store entry.
// It opens only the target record and returns its binding evidence, or empty.
func (a *maintenanceAbandon) inspect(ctx context.Context, id RepositoryIdentity, base, dir string) string {
	a.plan, a.replacement = compactAbandonPlan{}, nil
	repo, lineage := id.RepositoryRoot, filepath.Base(dir)
	file, payload := readMaintenanceState(dir)
	record, err := parseCompactRecord(payload, lineage)
	// guard:population maintenance-unissued-record fail-closed: require the sole regular record to hold the provider's canonical unissued bytes.
	if file == "" || err != nil || !canonicalUnissuedReview(payload, record.State) {
		return ""
	}
	err = a.plan.appendTarget(ctx, CompactStore{Dir: dir, lineageID: lineage, repo: repo}, &record)
	s := a.plan.pristine
	// guard:population maintenance-pristine-start fail-closed: require one untouched atomic START from this worktree without frozen request context.
	if err != nil || s == nil || len(a.plan.steps) != 1 || !pristineMaintenanceProof(a.plan.steps[0].proof, a.plan.steps[0].residue) ||
		s.InitialAtomicStart.WorktreeIdentity != id.RepositoryRef || s.FrozenRequestContext != nil || s.RequestContextHash != "" {
		return ""
	}
	selector := s.InitialAtomicStart.Selector
	// guard:population maintenance-workspace-selector too-loose: only a plain workspace START can be reproduced; bases, revisions, ledgers and untracked selections cannot.
	if selector.Kind != TargetCurrentChanges || selector.Projection != "" || selector.BaseRef != "" || selector.Revision != "" || len(selector.IntendedUntracked)+len(selector.LedgerIDs) != 0 {
		return ""
	}
	live, changed, err := (SnapshotBuilder{Repo: repo}).compareLiveSnapshot(ctx, s.InitialSnapshot)
	// guard:population maintenance-stale-candidate fail-closed: require proven drift on the same base and nonempty paths.
	if err != nil || !changed || !s.HasChangedSuccessorCandidate(live) || len(live.Paths) == 0 || !slices.Equal(live.Paths, s.InitialSnapshot.Paths) {
		return ""
	}
	name := a.selectStart(ctx, repo, *s, live)
	// guard:population maintenance-replacement-slot fail-closed: require a different START slot reproducing the frozen options.
	if name == "" || name == lineage {
		return ""
	}
	occupied, occupiedErr := ExactReviewLineageOccupied(ctx, repo, name)
	consumed, consumedErr := CompactTargetConsumed(ctx, repo, live.Identity)
	prior, priorErr := os.ReadDir(filepath.Join(base, "quarantine"))
	// guard:population maintenance-replacement-unused fail-closed: require a free slot, an unconsumed target and no earlier quarantine of either lineage.
	if occupiedErr != nil || occupied || consumedErr != nil || consumed || priorErr != nil && !os.IsNotExist(priorErr) ||
		slices.ContainsFunc(prior, func(e os.DirEntry) bool {
			return strings.HasPrefix(e.Name(), lineage+"-") || strings.HasPrefix(e.Name(), name+"-")
		}) {
		return ""
	}
	replacement := &CompactMaintenanceReplacement{PredecessorRevision: a.plan.revision, PredecessorTargetIdentity: a.plan.snapshotIdentity,
		LineageID: name, TargetIdentity: live.Identity, Lenses: s.SelectedLenses, LensesReason: s.LensSelectionReason, Escalate: s.AgentEscalation}
	encoded, err := json.Marshal(replacement)
	after, current := readMaintenanceState(dir)
	// guard:population maintenance-stable-record fail-closed: require the same file and bytes after planning.
	if err != nil || after != file || !bytes.Equal(current, payload) {
		return ""
	}
	a.plan.steps[0].proof.Schema = compactPristineMaintenanceSchema
	a.replacement = replacement
	return fmt.Sprintf(":%s:%s", file, encoded)
}

// commit requires the store lock and the plan inspected under it.
func (a *maintenanceAbandon) commit(ctx context.Context, base, binding string, result CompactMaintenanceResult) (CompactMaintenanceResult, error) {
	audit, err := commitCompactAbandon(ctx, base, CompactAbandonRequest{LineageID: result.LineageID, ExpectedRevision: a.plan.revision,
		Actor: "gentle-ai", Reason: "pristine_maintenance"}, a.plan)
	if audit.Status != "" {
		result.Operation, result.Binding, result.Record = "review.abandon", binding, &audit.CompactReclaimRecord
		if err == nil {
			result.Replacement = a.replacement
		}
	}
	return result, err
}

// readMaintenanceState returns the identity and bytes of the only file in dir.
// The nonblocking open cannot hang on a FIFO swapped in after the check.
func readMaintenanceState(dir string) (string, []byte) {
	path := filepath.Join(dir, compactStateFileName)
	residue, listErr := compactAbandonResidue(dir)
	before, err := os.Lstat(path)
	// guard:population maintenance-state-path fail-closed: list exactly one safe regular state file before opening it.
	if listErr != nil || err != nil || !slices.Equal(residue, []string{compactStateFileName}) || rarPathUnsafe(path, before) || !before.Mode().IsRegular() {
		return "", nil
	}
	file, err := openRARPathNoFollow(path, false)
	if err != nil {
		return "", nil
	}
	defer file.Close()
	// guard:population maintenance-state-opened fail-closed: read only a single-link regular handle identifying the inspected file.
	if !sameMaintenanceLock(file, before) {
		return "", nil
	}
	payload, readErr := readCompactRecordHandle(file)
	live, err := os.Lstat(path)
	// guard:population maintenance-state-reinspected fail-closed: the live path must still identify the handle after a complete read.
	if readErr != nil || err != nil || rarPathUnsafe(path, live) || !sameMaintenanceLock(file, live) {
		return "", nil
	}
	return maintenanceIdentity(file, live), payload
}
