package reviewtransaction

import (
	"bytes"
	"context"
	"regexp"
	"slices"
)

var successorOldLines = regexp.MustCompile(`(?m)^[- ].*\n`)
var successorNewLines = regexp.MustCompile(`(?m)^[+ ].*\n`)
var successorMarker = regexp.MustCompile(`(?m)^.`)
var successorDeletion = regexp.MustCompile(`(?m)^-`)
var successorWord = regexp.MustCompile(`[\pL\pN_]+`)

// Full context keeps original line numbers and duplicate evidence together.
// Only modifications qualify: a missing source path may have been renamed.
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
		diff, err := runGitIsolated(ctx, builder.Repo, isolation, nil, "diff", "--ignore-all-space", "--diff-filter=M", "--unified=1000000000", "--no-renames", "--no-ext-diff", "--no-textconv", old.CandidateTree, live.CandidateTree, "--", literalPathspec(loc.Path))
		if err != nil {
			return false, err
		}
		_, body, _ := bytes.Cut(diff, []byte("\n@@ -"))
		original := successorOldLines.FindAll(body, -1)
		if loc.EndLine > len(original) {
			continue
		}
		cited := bytes.Join(original[loc.StartLine-1:loc.EndLine], nil)
		compact := func(b []byte) []byte { return bytes.Join(bytes.Fields(b), nil) }
		previous := successorMarker.ReplaceAll(bytes.Join(original, nil), nil)
		oldText := successorMarker.ReplaceAll(cited, nil)
		current := successorMarker.ReplaceAll(bytes.Join(successorNewLines.FindAll(body, -1), nil), nil)
		tokens := func(b []byte) []byte { return compact(successorWord.ReplaceAll(b, []byte("\x00$0\x00"))) }
		if successorDeletion.Match(cited) && !bytes.Equal(compact(current), compact(previous)) && !bytes.Contains(tokens(current), tokens(oldText)) {
			return true, nil
		}
	}
	return false, nil
}
