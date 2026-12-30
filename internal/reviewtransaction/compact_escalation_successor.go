package reviewtransaction

import (
	"bytes"
	"context"
	"regexp"
	"slices"
	"strconv"
)

var successorOldHunk = regexp.MustCompile(`(?m)^@@ -(\d+)[, ][^\n]*\n((?:-[^\n]*\n)+)`)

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
		diff, err := runGitIsolated(ctx, builder.Repo, isolation, nil, "diff", "--ignore-all-space", "--unified=0", "--no-renames", "--no-ext-diff", "--no-textconv", old.CandidateTree, live.CandidateTree, "--", literalPathspec(loc.Path))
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
			content[i] = blob
		}
		lines := bytes.Split(bytes.TrimSuffix(content[0], []byte("\n")), []byte("\n"))
		compact := func(b []byte) []byte { return bytes.Join(bytes.Fields(b), nil) }
		if loc.EndLine > len(lines) || bytes.Contains(compact(content[1]), compact(bytes.Join(lines[loc.StartLine-1:loc.EndLine], nil))) {
			continue
		}
		for _, hunk := range successorOldHunk.FindAllSubmatch(diff, -1) {
			start, _ := strconv.Atoi(string(hunk[1]))
			if start <= loc.EndLine && start+bytes.Count(hunk[2], []byte("\n")) > loc.StartLine {
				return true, nil
			}
		}
	}
	return false, nil
}
