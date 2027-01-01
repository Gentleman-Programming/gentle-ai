package reviewtransaction

import "context"

type ReviewerDispatch string

const (
	ReviewerUnissued ReviewerDispatch = "unissued"
	ReviewerIssued   ReviewerDispatch = "issued"
)

// RecordReviewerDispatch runs before releasing a task, never during a budget
// probe. A nil subject denotes explicit export: another copy could issue a
// task without updating this store, so consume the same proof before copying.
func (store CompactStore) RecordReviewerDispatch(ctx context.Context, observed CompactRecord, subject *ArtifactSubject, authorize func(context.Context, string) error) error {
	// guard:population reviewer-dispatch-observation too-tight: Only an unissued observation needs a transition; issued and untracked records need no write authorization.
	if observed.State.ReviewerDispatch != ReviewerUnissued {
		return nil // Issued and historical tasks remain read-only.
	}
	lock, err := acquireCompactStartLock(ctx, store.lockPath)
	if err != nil {
		return err
	}
	defer lock.release()
	current, err := store.loadCompactRecordLocked()
	if err != nil {
		return err
	}
	state := current.State
	// guard:population reviewer-dispatch-binding fail-closed: Require an authorizer and current tracked, non-compat authority matching the observed atomic START and capture phase.
	if authorize == nil || current.HistoricalCompat || state.ReviewerDispatch == "" ||
		!equalCompactAtomicStartBinding(state.InitialAtomicStart, observed.State.InitialAtomicStart) ||
		state.CapturePhaseRevision != observed.State.CapturePhaseRevision {
		return ErrConcurrentUpdate
	}
	// guard:population reviewer-dispatch-sibling fail-closed: A sibling issuance in the same phase permits reuse only with fresh authorization, not a second write.
	if state.ReviewerDispatch == ReviewerIssued {
		return authorize(ctx, store.repo) // A sibling issued while we waited.
	}
	if subject != nil {
		order := subject.SelectedOrder
		// guard:population reviewer-dispatch-subject too-loose: First task issuance requires a reviewing lineage matching the subject lineage, initial target, phase and exact selected lens slot.
		if state.State != StateReviewing || state.LineageID != subject.LineageID || state.InitialSnapshot.Identity != subject.TargetIdentity ||
			state.CapturePhaseRevision != subject.AuthorityRevision || order < 0 || order >= len(state.SelectedLenses) || state.SelectedLenses[order] != subject.Lens {
			return ErrConcurrentUpdate
		}
		// guard:population reviewer-dispatch-capture fail-closed: The selected slot must be known to have no active admitted result.
		if _, captured, err := state.ActiveAdmittedLensResult(order); err != nil || captured {
			return ErrConcurrentUpdate
		}
	}
	lease, err := OpenRepositoryIdentityLease(ctx, store.repo)
	if err != nil {
		return err
	}
	// guard:population reviewer-dispatch-revision fail-closed: Only the original worktree at the exact observed store revision may consume unissued proof.
	if state.InitialAtomicStart.WorktreeIdentity != lease.Identity().RepositoryRef || current.Revision != observed.Revision {
		return ErrConcurrentUpdate
	}
	if state.State != StateReviewing {
		// guard:population reviewer-dispatch-supersession fail-closed: outside reviewing, export must rule out supersession before changing a revision that a recovery successor may reference.
		if superseded, err := CompactLineageSuperseded(ctx, store.repo, state.LineageID); err != nil || superseded {
			return ErrConcurrentUpdate
		}
	}
	state.ReviewerDispatch = ReviewerIssued
	if err := state.Validate(); err != nil {
		return err
	}
	_, payload, err := makeCompactRecord(state)
	if err != nil {
		return err
	}
	// guard:population reviewer-dispatch-lease fail-closed: The leased repository identity must still resolve unchanged before issuance.
	if err := lease.Validate(ctx); err != nil {
		return err
	}
	// guard:population reviewer-dispatch-permission fail-closed: Only a mutation authorized for this repository under the store lock may publish issued state.
	if err := authorize(ctx, store.repo); err != nil {
		return err
	}
	return writeAtomic(store.StatePath(), payload, 0o644)
}
