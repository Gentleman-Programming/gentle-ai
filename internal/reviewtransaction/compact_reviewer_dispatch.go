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
func (store CompactStore) RecordReviewerDispatch(ctx context.Context, observed CompactRecord, subject *ArtifactSubject) error {
	if observed.State.ReviewerDispatch == "" {
		return nil
	}
	maintenance, err := store.acquireReadMaintenance(ctx)
	if err != nil {
		return err
	}
	if maintenance != nil {
		defer maintenance.Release()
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
	if current.HistoricalCompat || state.ReviewerDispatch == "" ||
		!equalCompactAtomicStartBinding(state.InitialAtomicStart, observed.State.InitialAtomicStart) ||
		state.CapturePhaseRevision != observed.State.CapturePhaseRevision {
		return ErrConcurrentUpdate
	}
	if subject != nil {
		order := subject.SelectedOrder
		if state.State != StateReviewing || state.LineageID != subject.LineageID || state.InitialSnapshot.Identity != subject.TargetIdentity ||
			state.CapturePhaseRevision != subject.AuthorityRevision || order < 0 || order >= len(state.SelectedLenses) || state.SelectedLenses[order] != subject.Lens {
			return ErrConcurrentUpdate
		}
		if _, captured, err := state.ActiveAdmittedLensResult(order); err != nil || captured {
			return ErrConcurrentUpdate
		}
	}
	lease, err := OpenRepositoryIdentityLease(ctx, store.repo)
	if err != nil {
		return err
	}
	if state.InitialAtomicStart.WorktreeIdentity != lease.Identity().RepositoryRef {
		return ErrConcurrentUpdate
	}
	if state.ReviewerDispatch == ReviewerIssued {
		return nil
	}
	if observed.State.ReviewerDispatch != ReviewerUnissued || current.Revision != observed.Revision {
		return ErrConcurrentUpdate
	}
	// Export must not change the revision named by a recovery successor.
	if state.State != StateReviewing {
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
	if err := lease.Validate(ctx); err != nil {
		return err
	}
	return writeAtomic(store.StatePath(), payload, 0o644)
}
