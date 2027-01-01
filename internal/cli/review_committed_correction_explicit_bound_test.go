package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/reviewtransaction"
)

// TestExplicitCommittedRangeStatusPreservesFrozenUntrackedExclusion is the
// RED-first proof for #6058. A committed-range correction that froze an empty
// intended-untracked EXCLUDE must keep that decision when the bound STATUS
// names the same committed base explicitly -- both the exact continuation the
// final capture returned and the commit START was pinned to -- instead of
// demanding a fresh live declaration because an unrelated untracked file
// exists. A genuinely different base must never inherit the frozen decision.
func TestExplicitCommittedRangeStatusPreservesFrozenUntrackedExclusion(t *testing.T) {
	for _, testCase := range []struct {
		name           string
		baseRef        string // continuation, pinned-commit, selectorless, or a literal ref
		wantCorrection bool
	}{
		{name: "exact-returned-continuation", baseRef: "continuation", wantCorrection: true},
		{name: "pinned-starting-commit", baseRef: "pinned-commit", wantCorrection: true},
		{name: "selectorless-re-entry", baseRef: "selectorless", wantCorrection: true},
		{name: "conflicting-base-does-not-inherit", baseRef: "HEAD"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			reviewEnabledHome(t)
			repo := initReviewCLIRepo(t)
			const lineage = "committed-range-correction-explicit-bound-6058"
			closure := closeCommittedBaseDiffLineageIntoCorrectionRequired(t, repo, lineage)
			record := loadCompactReviewRecordForTest(t, repo, lineage)
			if record.State.State != reviewtransaction.StateCorrectionRequired ||
				record.State.CurrentSnapshot.Kind != reviewtransaction.TargetBaseDiff ||
				len(record.State.InitialSnapshot.IntendedUntracked) != 0 {
				t.Fatalf("fixture authority = state %q kind %q untracked %v, want correction_required base-diff with a frozen empty selection",
					record.State.State, record.State.CurrentSnapshot.Kind, record.State.InitialSnapshot.IntendedUntracked)
			}
			if closure == nil || closure.StatusContinuation == nil || closure.StatusContinuation.Operation != "review.status" {
				t.Fatalf("final reviewer capture closure = %#v, want the bound review.status continuation", closure)
			}

			continuation := []string{strings.TrimPrefix(closure.StatusContinuation.Operation, "review.")}
			for _, argument := range closure.StatusContinuation.Arguments {
				continuation = append(continuation, argument.Token)
			}
			args := continuation
			switch testCase.baseRef {
			case "continuation":
				// The provider-issued shape, replayed unchanged, must itself name
				// the frozen committed selector rather than fall back to
				// selectorless.
				if !reviewArgsContain(continuation, "--base-ref="+record.State.CurrentSnapshot.BaseTree) ||
					!reviewArgsContain(continuation, "--committed-only=true") {
					t.Fatalf("provider-issued continuation = %v, want the frozen committed selector", continuation)
				}
			case "pinned-commit":
				// The issue shape: the operator replays the commit START was
				// pinned to instead of the frozen tree the continuation carries.
				args = replaceReviewStatusBaseRef(args, strings.TrimSpace(runReviewCLIGit(t, repo, "rev-parse", "HEAD~1")))
			case "selectorless":
				// The previous selectorless re-entry the same authority answered.
				args = []string{
					"status", "--cwd", repo, "--contract", ReviewIntegrationContractV2,
					"--next-transition", "--lineage", lineage,
				}
			default:
				args = replaceReviewStatusBaseRef(args, testCase.baseRef)
			}

			// The unrelated untracked file from the report: outside the frozen
			// EXCLUDE decision it can neither enter the candidate nor reopen it.
			writeUndeclaredWorkspaceFile(t, repo, "unrelated-scratch.txt", "local-only notes\n", 0o644)

			var output bytes.Buffer
			err := RunReview(args, &output)
			if !testCase.wantCorrection {
				if err == nil {
					var rejected ReviewTargetStatusResult
					decodeStrictReviewJSON(t, output.Bytes(), &rejected)
					if rejected.NextTransition != nil && rejected.NextTransition.ReasonCode == "correction_plan_required" {
						t.Fatalf("conflicting base inherited the frozen correction decision: %#v", rejected.NextTransition)
					}
					if rejected.TargetIdentity == record.State.CurrentSnapshot.Identity {
						t.Fatalf("conflicting base resolved to the frozen target identity %q", rejected.TargetIdentity)
					}
				}
				after := loadCompactReviewRecordForTest(t, repo, lineage)
				if after.Revision != record.Revision {
					t.Fatalf("rejected conflicting base changed authority revision %q -> %q", record.Revision, after.Revision)
				}
				return
			}
			if err != nil {
				t.Fatalf("bound committed-range STATUS: %v\n%s", err, output.String())
			}
			var status ReviewTargetStatusResult
			decodeStrictReviewJSON(t, output.Bytes(), &status)
			if err := status.Validate(); err != nil {
				t.Fatalf("bound committed-range STATUS validate: %v", err)
			}
			if status.Authority == nil || status.Authority.LineageID != lineage ||
				status.Authority.State != reviewtransaction.StateCorrectionRequired ||
				status.Authority.Revision != record.Revision {
				t.Fatalf("bound committed-range STATUS authority = %#v, want correction_required %q at revision %q", status.Authority, lineage, record.Revision)
			}
			transition := status.NextTransition
			if transition == nil || transition.Kind != reviewNextTransitionCollect ||
				transition.ReasonCode != "correction_plan_required" || transition.CorrectionRequest == nil {
				t.Fatalf("bound committed-range STATUS transition = %#v, want collect/correction_plan_required", transition)
			}
			if status.TargetIdentity != record.State.CurrentSnapshot.Identity ||
				transition.CorrectionRequest.TargetIdentity != record.State.CurrentSnapshot.Identity {
				t.Fatalf("bound committed-range bindings = status %q request %q, want frozen target %q",
					status.TargetIdentity, transition.CorrectionRequest.TargetIdentity, record.State.CurrentSnapshot.Identity)
			}

			// The subsequent submission (the offered correction plan) must
			// retain the same frozen binding.
			planArgs := append(reviewTransitionInputTokens(t, repo, transition.Collect.Inputs[0]), "--correction-lines", "1")
			var planOutput bytes.Buffer
			if err := RunReviewCaptureCorrectionPlan(planArgs, &planOutput); err != nil {
				t.Fatalf("capture the offered correction plan: %v\n%s", err, planOutput.String())
			}
			var planned reviewCorrectionPlanCaptureResult
			decodeStrictReviewJSON(t, planOutput.Bytes(), &planned)
			if planned.LineageID != lineage || planned.TargetIdentity != record.State.CurrentSnapshot.Identity ||
				planned.State != reviewtransaction.StateCorrectionRequired {
				t.Fatalf("accepted correction plan = %#v, want lineage %q bound to frozen target %q", planned, lineage, record.State.CurrentSnapshot.Identity)
			}
		})
	}
}

// TestCommittedCorrectionRecoveryPreservesFrozenUntrackedExclusion covers the
// #6058 report made after the correction commit. A commit that adds a path the
// correction cannot admit routes the bound STATUS to recovery. That recovery
// must be reachable without a second untracked declaration, because
// that recovery rebuilds from HEAD and never carries untracked files.
func TestCommittedCorrectionRecoveryPreservesFrozenUntrackedExclusion(t *testing.T) {
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	const lineage = "committed-range-correction-recovery-6058"
	writeUndeclaredWorkspaceFile(t, repo, "unrelated-scratch.txt", "local-only notes\n", 0o644)
	digest, _ := intendedUntrackedSelection(t, intendedUntrackedStatus(t, repo))
	closure := closeCommittedBaseDiffLineageIntoCorrectionRequired(t, repo, lineage,
		"--untracked-scope=exclude", "--expected-untracked-inventory="+digest)
	if closure == nil || closure.StatusContinuation == nil {
		t.Fatalf("final capture closure = %#v, want the bound review.status continuation", closure)
	}
	continuation := []string{strings.TrimPrefix(closure.StatusContinuation.Operation, "review.")}
	for _, argument := range closure.StatusContinuation.Arguments {
		continuation = append(continuation, argument.Token)
	}
	boundStatus := func(args []string) ReviewTargetStatusResult {
		t.Helper()
		var output bytes.Buffer
		if err := RunReview(args, &output); err != nil {
			t.Fatalf("bound STATUS: %v\n%s", err, output.String())
		}
		var status ReviewTargetStatusResult
		decodeStrictReviewJSON(t, output.Bytes(), &status)
		return status
	}

	plan := boundStatus(continuation).NextTransition
	if plan == nil || plan.ReasonCode != "correction_plan_required" || plan.Collect == nil {
		t.Fatalf("pre-plan transition = %#v, want correction_plan_required", plan)
	}
	if err := RunReviewCaptureCorrectionPlan(append(reviewTransitionInputTokens(t, repo, plan.Collect.Inputs[0]), "--correction-lines=2"), &bytes.Buffer{}); err != nil {
		t.Fatalf("capture the correction plan: %v", err)
	}
	if waiting := boundStatus(continuation).NextTransition; waiting == nil || waiting.ReasonCode != "corrected_candidate_unavailable" {
		t.Fatalf("pre-commit transition = %#v, want corrected_candidate_unavailable", waiting)
	}

	writeReviewStartCandidate(t, repo, "candidate.go", "package candidate\n\nfunc value() int { return 2 }\n", 0o644)
	writeUndeclaredWorkspaceFile(t, repo, "checks-regression.txt", "value is 2\n", 0o644)
	runReviewCLIGit(t, repo, "add", "candidate.go", "checks-regression.txt")
	runReviewCLIGit(t, repo, "commit", "-qm", "correct the candidate")
	before := loadCompactReviewRecordForTest(t, repo, lineage)

	status := boundStatus(continuation)
	if status.Authority == nil || status.Authority.LineageID != lineage || status.Authority.Revision != before.Revision ||
		status.Action != reviewtransaction.TargetStatusActionRecover || status.ActionDisposition != reviewtransaction.RecoveryScopeChanged ||
		status.NextTransition == nil || status.NextTransition.Execute == nil || status.NextTransition.Execute.Operation != "review.recover" {
		t.Fatalf("post-commit bound STATUS = action %q/%q authority %#v transition %#v, want review.recover for the same lineage",
			status.Action, status.ActionDisposition, status.Authority, status.NextTransition)
	}
	selectorless := negotiatedReviewStatusForLineage(t, repo, lineage)
	if selectorless.TargetIdentity != status.TargetIdentity || selectorless.NextTransition == nil ||
		selectorless.NextTransition.ReasonCode != status.NextTransition.ReasonCode {
		t.Fatalf("selectorless = %q %#v, explicit = %q %#v, want identical routing",
			selectorless.TargetIdentity, selectorless.NextTransition, status.TargetIdentity, status.NextTransition)
	}

	// The offered recovery must run as issued, with the scratch file present.
	executeSelectorTransition(t, repo, status)
	successor := ""
	for _, argument := range status.NextTransition.Execute.Arguments {
		if argument.Name == "successor-lineage" {
			successor = argument.Value
		}
	}
	recovered := loadCompactReviewRecordForTest(t, repo, successor).State.InitialSnapshot
	if recovered.CandidateTree != strings.TrimSpace(runReviewCLIGit(t, repo, "rev-parse", "HEAD^{tree}")) ||
		strings.Join(recovered.Paths, ",") != "candidate.go,checks-regression.txt" || len(recovered.IntendedUntracked) != 0 {
		t.Fatalf("recovered candidate = tree %q paths %v untracked %v, want exactly the committed correction",
			recovered.CandidateTree, recovered.Paths, recovered.IntendedUntracked)
	}
}

// A workspace recovery can carry untracked files, so it must keep asking.
func TestWorkspaceCorrectionRecoveryStillAsksForUntrackedSelection(t *testing.T) {
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	lineage := closeReviewLineageIntoCorrectionRequired(t, repo, "workspace-recovery-6058")
	writeUndeclaredWorkspaceFile(t, repo, "unrelated.md", "tracked extra\n", 0o644)
	runReviewCLIGit(t, repo, "add", "unrelated.md")
	writeUndeclaredWorkspaceFile(t, repo, "scratch.txt", "local-only notes\n", 0o644)
	status := negotiatedReviewStatusForLineage(t, repo, lineage)
	if status.Action != reviewtransaction.TargetStatusActionRecover || status.NextTransition == nil ||
		status.NextTransition.ReasonCode != "intended_untracked_selection_required" {
		t.Fatalf("workspace recovery = %q %#v, want an untracked selection", status.Action, status.NextTransition)
	}
}

// A historical record whose validator failed recovers as escalated, not as a
// scope change, so it must not inherit the frozen exclusion.
func TestHistoricalFailedValidatorRecoveryStillAsksForUntrackedSelection(t *testing.T) {
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	const lineage = "historical-failed-validator-6058"
	closeCommittedBaseDiffLineageIntoCorrectionRequired(t, repo, lineage)
	state := loadCompactReviewRecordForTest(t, repo, lineage).State
	base := state.InitialSnapshot.BaseTree
	commitCandidate := func(value string) {
		t.Helper()
		writeReviewStartCandidate(t, repo, "candidate.go", "package candidate\n\nfunc value() int { return "+value+" }\n", 0o644)
		runReviewCLIGit(t, repo, "commit", "-qam", "return "+value)
	}
	commitCandidate("2")

	builder := reviewtransaction.SnapshotBuilder{Repo: repo}
	build := func(target reviewtransaction.Target) reviewtransaction.Snapshot {
		t.Helper()
		snapshot, err := builder.Build(context.Background(), target)
		if err != nil {
			t.Fatal(err)
		}
		return snapshot
	}
	fix := build(reviewtransaction.Target{
		Kind: reviewtransaction.TargetFixDiff, BaseRef: state.CurrentSnapshot.CandidateTree,
		IntendedUntracked: []string{}, LedgerIDs: state.FixFindingIDs,
	})
	lines, err := builder.ChangedLines(context.Background(), fix)
	if err != nil {
		t.Fatal(err)
	}
	// Current builds no longer write this shape, so the record is seeded.
	fixHash := reviewtransaction.FixDeltaHashForSnapshot(fix)
	state.CorrectionAttempts = []reviewtransaction.CompactCorrectionAttempt{{
		Snapshot: fix, ProposedLines: lines, ActualLines: lines, FixDeltaHash: fixHash,
		OriginalCriteria:     reviewtransaction.ValidationCheck{EvidenceHash: facadePayloadHash([]byte("criteria")), FixDeltaHash: fixHash, Passed: true},
		CorrectionRegression: reviewtransaction.ValidationCheck{EvidenceHash: facadePayloadHash([]byte("regression")), FixDeltaHash: fixHash},
	}}
	state.CumulativeCorrectionLines = lines
	state.ProposedCorrectionLines, state.ActualCorrectionLines = nil, nil
	state.FixDeltaHash, state.OriginalCriteria, state.CorrectionRegression = reviewtransaction.EmptyFixDeltaHash, nil, nil
	state.CurrentSnapshot = build(reviewtransaction.Target{Kind: reviewtransaction.TargetBaseDiff, BaseRef: base, IntendedUntracked: []string{}})
	if err := state.Validate(); err != nil {
		t.Fatalf("seeded historical state: %v", err)
	}
	revision, err := reviewtransaction.CompactRevisionForState(state)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.MarshalIndent(reviewtransaction.CompactRecord{Schema: "gentle-ai.review-state-record/v2", Revision: revision, State: state}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	store, err := reviewtransaction.CompactAuthoritativeStore(context.Background(), repo, lineage)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(store.StatePath(), append(payload, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	commitCandidate("3")
	writeUndeclaredWorkspaceFile(t, repo, "scratch.txt", "local-only notes\n", 0o644)

	var output bytes.Buffer
	if err := RunReview([]string{
		"status", "--cwd", repo, "--contract", ReviewIntegrationContractV2, "--next-transition",
		"--lineage", lineage, "--base-ref", base, "--committed-only",
	}, &output); err != nil {
		t.Fatalf("historical STATUS: %v\n%s", err, output.String())
	}
	var status ReviewTargetStatusResult
	decodeStrictReviewJSON(t, output.Bytes(), &status)
	if status.ActionDisposition != reviewtransaction.RecoveryEscalated || status.NextTransition == nil ||
		status.NextTransition.ReasonCode != "intended_untracked_selection_required" {
		t.Fatalf("historical recovery = %q/%q %#v, want an untracked selection", status.Action, status.ActionDisposition, status.NextTransition)
	}
}

// replaceReviewStatusBaseRef rewrites the committed selector of one STATUS
// invocation, so a test can replay the same bound continuation under a
// different spelling of the base range.
func replaceReviewStatusBaseRef(args []string, baseRef string) []string {
	replaced := append([]string(nil), args...)
	for index, argument := range replaced {
		if strings.HasPrefix(argument, "--base-ref=") {
			replaced[index] = "--base-ref=" + baseRef
			return replaced
		}
	}
	return append(replaced, "--base-ref="+baseRef, "--committed-only")
}

func reviewArgsContain(args []string, want string) bool {
	for _, argument := range args {
		if argument == want {
			return true
		}
	}
	return false
}
