package reviewtransaction

import "slices"

// HasChangedSuccessorCandidate checks the frozen scope and candidate, not the
// merits of a fix. Only the next ordinary review can judge the new content.
func (state CompactState) HasChangedSuccessorCandidate(live Snapshot) bool {
	old := state.CurrentSnapshot
	return state.Recovery == nil && !state.CorrectionAttemptConsumed() && state.ProposedCorrectionLines == nil &&
		old.BaseTree == live.BaseTree && old.Kind == live.Kind && old.Projection == live.Projection &&
		slices.Equal(old.IntendedUntracked, live.IntendedUntracked) && compactEscalatedRecoveryTargetChanged(old, live)
}
