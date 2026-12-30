package reviewtransaction

import (
	"bytes"
	"context"
	"regexp"
	"slices"
	"strconv"
)

var successorOldHunk = regexp.MustCompile(`(?m)^@@ -(\d+)(?:,(\d+))? \+\d+(?:,\d+)? @@[^\n]*\n(?:[ ~][^\n]*\n)*[+-]`)

// ChangedEscalationFinding checks old-side coordinates: an insertion before a
// finding can shift its line number without changing any of its evidence.
func (builder SnapshotBuilder) ChangedEscalationFinding(ctx context.Context, state CompactState, live Snapshot) (bool, error) {
	old := state.CurrentSnapshot
	if state.Recovery != nil || state.CorrectionAttemptConsumed() || state.ProposedCorrectionLines != nil ||
		!compactEscalatedRecoveryTargetChanged(old, live) || old.BaseTree != live.BaseTree || old.Kind != live.Kind || old.Projection != live.Projection || !slices.Equal(old.IntendedUntracked, live.IntendedUntracked) {
		return false, nil
	}
	view, err := state.CompactReviewView()
	if err != nil {
		return false, err
	}
	isolation, cleanup, err := isolatedImmutableTreeGit(ctx, builder.Repo)
	if err != nil {
		return false, err
	}
	defer cleanup()
	for _, f := range view.Findings {
		outcome := view.Outcomes[f.ID]
		if outcome != OutcomeCorroborated && !(outcome == OutcomeInconclusive && view.Classifications[f.ID].Causality == CausalUnknown) {
			continue
		}
		loc, err := parseFindingLocation(f.Location)
		if err != nil || !slices.Contains(old.Paths, loc.Path) {
			continue
		}
		diff, err := runGitIsolated(ctx, builder.Repo, isolation, nil, "diff", "--ignore-all-space", "--word-diff=porcelain", "--word-diff-regex=[^[:space:]]", "--unified=0", "--no-renames", "--no-ext-diff", "--no-textconv", old.CandidateTree, live.CandidateTree, "--", literalPathspec(loc.Path))
		if err != nil {
			return false, err
		}
		var content [2][]byte
		for i, tree := range []string{old.CandidateTree, live.CandidateTree} {
			if i == 1 && bytes.Contains(diff, []byte("\n+++ /dev/null\n")) {
				break
			}
			blob, err := runGitIsolated(ctx, builder.Repo, isolation, nil, "cat-file", "blob", tree+":"+loc.Path)
			if err != nil {
				return false, err
			}
			content[i] = bytes.Join(bytes.Fields(blob), nil)
		}
		if bytes.Equal(content[0], content[1]) {
			continue
		}
		for _, hunk := range successorOldHunk.FindAllSubmatch(diff, -1) {
			start, _ := strconv.Atoi(string(hunk[1]))
			count := 1
			if len(hunk[2]) != 0 {
				count, _ = strconv.Atoi(string(hunk[2]))
			}
			if count > 0 && start <= loc.EndLine && start+count > loc.StartLine {
				return true, nil
			}
		}
	}
	return false, nil
}
