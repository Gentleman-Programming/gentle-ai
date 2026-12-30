package reviewtransaction

import (
	"bytes"
	"context"
	"regexp"
	"slices"
)

var successorNewLines = regexp.MustCompile(`(?m)^[> ].*\n`)
var successorOldLines = regexp.MustCompile(`(?m)^[- ].*\n`)
var successorMarker = regexp.MustCompile(`(?m)^.`)
var successorNumber = regexp.MustCompile(`(?:\d+(?:\.\d*)?|\.\d+)(?:[eE][+-]?\d+)?`)
var successorDeletion = regexp.MustCompile(`(?m)^-`)

// A moved finding can survive edits anywhere in its destination file.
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
	changes, err := runGitIsolated(ctx, builder.Repo, isolation, nil, "diff", "--no-ext-diff", "--no-textconv", "--unified=1000000000", "--no-renames", "--diff-filter=AM", "--output-indicator-new=>", old.CandidateTree, live.CandidateTree)
	if err != nil {
		return false, err
	}
	normalize := func(lines []byte) []byte {
		text := successorMarker.ReplaceAll(lines, nil)
		return bytes.Join(bytes.Fields(successorNumber.ReplaceAll(text, []byte("\x00$0\x00"))), nil)
	}
	var current [][]byte
	for _, file := range bytes.Split(changes, []byte("\ndiff --git ")) {
		current = append(current, normalize(bytes.Join(successorNewLines.FindAll(file, -1), nil)))
	}
	for _, f := range view.Findings {
		outcome := view.Outcomes[f.ID]
		if outcome != OutcomeCorroborated && !(outcome == OutcomeInconclusive && view.Classifications[f.ID].Causality == CausalUnknown) {
			continue
		}
		loc, err := parseFindingLocation(f.Location)
		if err != nil || !slices.Contains(old.Paths, loc.Path) {
			continue
		}
		diff, err := runGitIsolated(ctx, builder.Repo, isolation, nil, "diff", "--ignore-all-space", "--unified=1000000000", "--no-renames", "--no-ext-diff", "--no-textconv", old.CandidateTree, live.CandidateTree, "--", literalPathspec(loc.Path))
		if err != nil {
			return false, err
		}
		_, body, _ := bytes.Cut(diff, []byte("\n@@ -"))
		original := successorOldLines.FindAll(body, -1)
		if loc.EndLine > len(original) {
			continue
		}
		cited := bytes.Join(original[loc.StartLine-1:loc.EndLine], nil)
		evidence := normalize(cited)
		if successorDeletion.Match(cited) && !slices.ContainsFunc(current, func(blob []byte) bool { return bytes.Contains(blob, evidence) }) {
			return true, nil
		}
	}
	return false, nil
}
