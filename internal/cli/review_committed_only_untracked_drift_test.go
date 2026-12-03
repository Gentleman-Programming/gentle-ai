package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/reviewtransaction"
)

// Issue #6285: a committed-only (base-diff) lineage reviews a committed range,
// so untracked files appearing after START must not invalidate its STATUS.
func TestCommittedOnlyLineageStatusIgnoresUntrackedInventoryDrift(t *testing.T) {
	reviewEnabledHome(t)
	repo, _, record := frozenReviewingStatusFixture(t, reviewtransaction.TargetBaseDiff, nil)
	_, frozenDigest, err := (reviewtransaction.SnapshotBuilder{Repo: repo}).IntendedUntrackedInventory(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	writeUndeclaredWorkspaceFile(t, repo, "appeared-after-start.txt", "late\n", 0o644)
	base := record.State.InitialSnapshot.BaseTree
	for _, test := range []struct {
		name  string
		extra []string
	}{
		{"selectorless-inventory", nil},
		{"stale-frozen-digest", []string{"--untracked-scope", "exclude", "--expected-untracked-inventory", frozenDigest}},
	} {
		t.Run(test.name, func(t *testing.T) {
			args := append([]string{"status", "--contract", ReviewIntegrationContractV2, "--next-transition", "--cwd", repo,
				"--lineage", record.State.LineageID, "--base-ref", base, "--committed-only"}, test.extra...)
			var output bytes.Buffer
			if err := RunReview(args, &output); err != nil {
				t.Fatalf("bound committed-only STATUS after untracked drift: %v\n%s", err, output.String())
			}
			var status ReviewTargetStatusResult
			decodeStrictReviewJSON(t, output.Bytes(), &status)
			if status.NextTransition == nil || status.NextTransition.ReasonCode != "reviewer_results_required" ||
				strings.Contains(output.String(), "untracked inventory changed") {
				t.Fatalf("committed-only STATUS after untracked drift = %#v", status.NextTransition)
			}
		})
	}
}
