package cli

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/reviewtransaction"
)

// #3389: a single changed path whose patch cannot be read within the Git
// output limit is over the lens context budget by definition. START must
// refuse it up front instead of persisting authority whose reviewer launch can
// only refuse with a refresh-shaped cause.
func TestStartRefusesSinglePathPatchOverReadLimitAsOverBudget(t *testing.T) {
	home := reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	writeReviewStartCandidate(t, repo, "oversized.txt",
		strings.Repeat("a", reviewtransaction.MaxFrozenCandidateDiffBytes+1)+"\n", 0o644)
	authorityRoot := reviewCLIAuthorityRoot(t, repo)
	authorityBefore := snapshotAuthorityTree(t, authorityRoot)
	homeBefore := snapshotAuthorityTree(t, home)

	var stdout bytes.Buffer
	err := RunReview(boundNegotiatedStartArgs(t, []string{
		"start", "--contract", ReviewIntegrationContractV2, "--cwd", repo, "--lineage", "oversized-path-start",
	}), &stdout)
	requireStartLensBudgetRefusal(t, err, stdout.Bytes())
	if snapshotAuthorityTree(t, authorityRoot) != authorityBefore || snapshotAuthorityTree(t, home) != homeBefore {
		t.Fatal("over-limit START wrote review state")
	}
}

func TestLensContextBlockClassifiesPatchReadLimitAsBudgetOnly(t *testing.T) {
	frozen := reviewtransaction.FrozenCandidateContext{
		BaseTree: "sha256:base", CandidateTree: "sha256:candidate",
		ChangedPathManifest: []reviewtransaction.ChangedPathManifestEntry{{Path: "alpha.go"}},
	}
	binding := reviewLensContextBinding{
		Lineage: "lineage", Target: "sha256:target", Lens: "review-reliability", Order: 0,
		Revision: "sha256:revision", RepositoryContext: "rctx2_handle", SubjectHash: "sha256:subject",
	}
	build := func(patchErr error) error {
		deps := reviewLensContextDeps{
			inspect: func(_ context.Context, _ reviewLensCandidateInspector, operation string, _ int, _ string) ([]byte, error) {
				switch operation {
				case "name-status":
					return []byte("M\talpha.go\n"), nil
				case "numstat":
					return []byte("1\t0\talpha.go\n"), nil
				}
				return nil, patchErr
			},
		}
		_, err := reviewLensContextBlock(t.Context(), deps, lensContextBudgetInspector{frozen: frozen},
			binding, reviewtransaction.ArtifactSubject{SubjectHash: "sha256:subject"}, frozen, "claude-code")
		return err
	}

	var refusal *reviewLensContextError
	limit := &reviewtransaction.GitOutputLimitError{Args: []string{"diff"}, Limit: reviewtransaction.MaxFrozenCandidateDiffBytes}
	if err := build(limit); !errors.As(err, &refusal) || refusal.Code != "lens_context_budget_exceeded" {
		t.Fatalf("patch read over the output limit = %v, want lens_context_budget_exceeded", err)
	}
	if err := build(errors.New("git: object unreachable")); !errors.As(err, &refusal) || refusal.Code != "lens_context_inspection_failed" {
		t.Fatalf("other patch read failure = %v, want lens_context_inspection_failed", err)
	}
}
