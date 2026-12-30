package reviewtransaction

import (
	"bytes"
	"context"
	"regexp"
	"slices"
	"strings"
)

var successorOldLines = regexp.MustCompile(`(?m)^[- ].*\n`)
var successorNewLines = regexp.MustCompile(`(?m)^[+ ].*\n`)
var successorFormatting = regexp.MustCompile(`(?m)^.|[^\S\n]+`)
var successorDeletion = regexp.MustCompile(`(?m)^-`)

// Match exact renames across the full trees before inspecting individual paths.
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
	paths, err := runGitIsolated(ctx, builder.Repo, isolation, nil, "diff", "--no-ext-diff", "--no-textconv", "--name-only", "-z", "--find-renames=100%", "--diff-filter=MD", old.CandidateTree, live.CandidateTree)
	if err != nil {
		return false, err
	}
	eligible := strings.Split(string(paths), "\x00")
	for _, f := range view.Findings {
		outcome := view.Outcomes[f.ID]
		if outcome != OutcomeCorroborated && !(outcome == OutcomeInconclusive && view.Classifications[f.ID].Causality == CausalUnknown) {
			continue
		}
		loc, err := parseFindingLocation(f.Location)
		if err != nil || !slices.Contains(old.Paths, loc.Path) || !slices.Contains(eligible, loc.Path) {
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
		normalize := func(b []byte) []byte { return append([]byte("\n"), successorFormatting.ReplaceAll(b, nil)...) }
		current := normalize(bytes.Join(successorNewLines.FindAll(body, -1), nil))
		compact := func(b []byte) string { return strings.Join(strings.Fields(string(b)), "") }
		// Include the byte on each side (NUL at file edges) to distinguish reflow from an extension.
		previous := "\x00" + compact(normalize(bytes.Join(original, nil))) + "\x00"
		start := len(compact(normalize(bytes.Join(original[:loc.StartLine-1], nil))))
		end := start + len(compact(normalize(cited)))
		window := previous[start : end+2]
		if successorDeletion.Match(cited) && !bytes.Contains(current, normalize(cited)) && !strings.Contains("\x00"+compact(current)+"\x00", window) {
			return true, nil
		}
	}
	return false, nil
}
