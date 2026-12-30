package reviewtransaction

import (
	"bytes"
	"context"
	"regexp"
	"slices"
)

var successorFile = regexp.MustCompile(`(?m)^diff --git .*\n`)
var successorNewLines = regexp.MustCompile(`(?m)^[> ].*\n`)
var successorOldLines = regexp.MustCompile(`(?m)^[< ].*\n`)
var successorMarker = regexp.MustCompile(`(?m)^.|[\t\r\f\v \p{Zs}]+`)
var successorRune = regexp.MustCompile(`.`)
var successorDeletion = regexp.MustCompile(`(?m)^<`)

// A complete citation can span reflowed lines or comma-separated continuations, but not files.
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
	changes = successorFile.ReplaceAll(changes, []byte(">\x00\n"))
	text := successorMarker.ReplaceAll(bytes.Join(successorNewLines.FindAll(changes, -1), nil), nil)
	current := bytes.ReplaceAll(text, []byte(","), []byte(",\n"))
	for _, f := range view.Findings {
		outcome := view.Outcomes[f.ID]
		if outcome != OutcomeCorroborated && !(outcome == OutcomeInconclusive && view.Classifications[f.ID].Causality == CausalUnknown) {
			continue
		}
		loc, err := parseFindingLocation(f.Location)
		if err != nil || !slices.Contains(old.Paths, loc.Path) {
			continue
		}
		diff, err := runGitIsolated(ctx, builder.Repo, isolation, nil, "diff", "--ignore-all-space", "--output-indicator-old=<", "--unified=1000000000", "--no-renames", "--no-ext-diff", "--no-textconv", old.CandidateTree, live.CandidateTree, "--", literalPathspec(loc.Path))
		if err != nil {
			return false, err
		}
		original := successorOldLines.FindAll(diff, -1)
		if loc.EndLine > len(original) {
			continue
		}
		cited := bytes.Join(original[loc.StartLine-1:loc.EndLine], nil)
		evidence := bytes.Join(bytes.Fields(successorMarker.ReplaceAll(cited, nil)), nil)
		pattern := successorRune.ReplaceAllStringFunc(string(evidence), func(r string) string { return regexp.QuoteMeta(r) + `\n*` })
		survives, err := regexp.Match("(?m)^"+pattern+"$", current)
		if err == nil && len(evidence) > 0 && successorDeletion.Match(cited) && !survives {
			return true, nil
		}
	}
	return false, nil
}
