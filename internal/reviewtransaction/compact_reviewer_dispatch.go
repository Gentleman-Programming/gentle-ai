package reviewtransaction

import (
	"bytes"
	"context"
)

type ReviewerDispatch string

const (
	ReviewerUnissued ReviewerDispatch = "unissued"
	ReviewerIssued   ReviewerDispatch = "issued"
)

// Only the provider's original bytes prove that dispatch is still pending.
// Decoding alone cannot distinguish conflicting duplicate fields.
func canonicalUnissuedReview(path string, state CompactState) bool {
	if state.ReviewerDispatch != ReviewerUnissued {
		return false
	}
	_, canonical, encodeErr := makeCompactRecord(state)
	actual, readErr := readCompactRecordPayload(path)
	return encodeErr == nil && readErr == nil && bytes.Equal(actual, canonical)
}

// RecordReviewerDispatch runs before releasing a task, never during a budget
// probe. A nil subject denotes explicit export: another copy could issue a
// task without updating this store, so consume the same proof before copying.
func (store CompactStore) RecordReviewerDispatch(ctx context.Context, observed CompactRecord, subject *ArtifactSubject, authorize func(context.Context, string) error) error {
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
	if authorize == nil || current.HistoricalCompat || state.ReviewerDispatch == "" ||
		!equalCompactAtomicStartBinding(state.InitialAtomicStart, observed.State.InitialAtomicStart) ||
		state.CapturePhaseRevision != observed.State.CapturePhaseRevision {
		return ErrConcurrentUpdate
	}
	if state.ReviewerDispatch == ReviewerIssued {
		return authorize(ctx, store.repo) // A sibling issued while we waited.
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
	if state.InitialAtomicStart.WorktreeIdentity != lease.Identity().RepositoryRef || current.Revision != observed.Revision ||
		!canonicalUnissuedReview(store.StatePath(), state) {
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
	if err := authorize(ctx, store.repo); err != nil {
		return err
	}
	return writeAtomic(store.StatePath(), payload, 0o644)
}
