package cli

import (
	"bytes"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/reviewtransaction"
)

func TestReviewUnknownCausalitySuccessorWithFrozenRequest(t *testing.T) {
	t.Run("default policy", func(t *testing.T) { checkFrozenSuccessor(t, "") })
	t.Run("custom policy", func(t *testing.T) { checkFrozenSuccessor(t, writeRequestContextFile(t, "custom policy")) })
}

func checkFrozenSuccessor(t *testing.T, policy string) {
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	base := strings.TrimSpace(runReviewCLIGit(t, repo, "rev-parse", "HEAD"))
	writeReviewStartCandidate(t, repo, "tracked.txt", "candidate\n", 0o644)
	runReviewCLIGit(t, repo, "commit", "-am", "candidate")
	path := writeRequestContextFile(t, requestContextFixture)
	start := runNegotiatedReviewStartWith(t, repo, "with-request", "--base-ref", base, "--policy", policy, "--request-context", path, "--lenses", "risk", "--lenses-reason", "scope", "--escalate-item", "2", "--escalate-reason", "authority")
	binding := ReviewFacadeStartResult{LineageID: start.LineageID, TargetIdentity: start.RepositoryContext.TargetIdentity, SelectedLenses: start.SelectedLenses}
	finding := facadeFinding{Location: "tracked.txt:1", Severity: "CRITICAL", Claim: "wrong value", ProofRefs: []string{"tracked.txt:1 contains candidate"}, EvidenceClass: reviewtransaction.EvidenceDeterministic, CausalDisposition: reviewtransaction.CausalUnknown}
	captureCLIReviewerResultWithFindings(t, repo, binding, 0, []facadeFinding{finding}, &bytes.Buffer{})
	writeReviewStartCandidate(t, repo, "tracked.txt", "corrected\n", 0o644)
	runReviewCLIGit(t, repo, "commit", "-am", "fix")
	if err := os.WriteFile(path, []byte("replacement"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := RunReviewStatus([]string{"--cwd", repo, "--lineage", start.LineageID, "--contract", ReviewIntegrationContractV2, "--next-transition", "--base-ref", base, "--committed-only"}, &out); err != nil {
		t.Fatal(err)
	}
	var status ReviewTargetStatusResult
	decodeStrictReviewJSON(t, out.Bytes(), &status)
	if policy != "" {
		if status.NextTransition.Kind != "stop" || status.NextTransition.Execute != nil {
			t.Fatal("offered a successor that drops the frozen policy")
		}
		return
	}
	args, err := selectorTransitionCommandArguments(repo, status)
	if err != nil || status.NextTransition.Execute.Operation != "review.start" {
		t.Fatalf("missing START: %v %+v", err, status.NextTransition)
	}
	wrongRevision, wrongReason := slices.Clone(args), slices.Clone(args)
	wrongRevision[slices.Index(args, "--lineage="+status.NextTransition.Execute.Binding.LineageID)] = "--lineage=successor-" + strings.Repeat("0", 64)
	wrongReason[slices.Index(args, "--lenses-reason=scope")] = "--lenses-reason=changed"
	for _, bad := range [][]string{
		append(slices.Clone(args), "--request-context", path),
		slices.DeleteFunc(slices.Clone(args), func(s string) bool { return strings.HasPrefix(s, "--consent=") }),
		wrongRevision, wrongReason,
	} {
		out.Reset()
		if err := RunReview(bad, &out); err == nil || !strings.Contains(out.String(), `"mutation_outcome": "not_started"`) {
			t.Fatalf("accepted conflicting START: %v %s", err, out.String())
		}
	}
	var started ReviewIntegrationStartResult
	decodeStrictReviewJSON(t, executeSelectorTransition(t, repo, status), &started)
	state := loadRequestContextRecord(t, repo, started.LineageID).State
	if started.Action == "replayed" || state.FrozenRequestContext == nil || *state.FrozenRequestContext != requestContextFixture || state.InitialAtomicStart.RequestContextHash != facadePayloadHash([]byte(requestContextFixture)) || state.LensSelectionReason != "scope" || !slices.Equal(state.SelectedLenses, start.SelectedLenses) || state.AgentEscalation == nil {
		t.Fatalf("lost frozen inputs for %s", started.LineageID)
	}
	decodeStrictReviewJSON(t, executeSelectorTransition(t, repo, status), &started)
	if started.Action != "replayed" {
		t.Fatal("expected exact successor replay")
	}
}

func TestReviewUnknownCausalitySuccessor(t *testing.T) {
	const lineage = "successor-1"
	repo, predecessor, _ := escalatedRecoveryProjectionFixture(t, lineage)
	status := func(body string, extra ...string) ReviewTargetStatusResult {
		t.Helper()
		writeReviewStartCandidate(t, repo, "tracked.txt", body, 0o644)
		args := []string{"status", "--cwd", repo, "--lineage", lineage, "--contract", ReviewIntegrationContractV2, "--next-transition"}
		var out bytes.Buffer
		if err := RunReview(append(args, extra...), &out); err != nil {
			t.Fatal(err)
		}
		var result ReviewTargetStatusResult
		decodeStrictReviewJSON(t, out.Bytes(), &result)
		return result
	}
	for _, body := range []string{"candidate\n", "candidate\nunrelated\n", "candidate  \n", "candi\ndate\n"} {
		if next := status(body).NextTransition; next.Kind != "stop" || next.Execute != nil {
			t.Errorf("%q: want stop, got %s", body, next.ReasonCode)
		}
	}
	stale := status("occupied\n")
	if _, err := runLegacyFacadeStartForTestBytes(t, []string{"--cwd", repo, "--lineage", "other-review"}); err != nil {
		t.Fatal(err)
	}
	if payload, err := runSelectorTransition(repo, stale); err == nil || !bytes.Contains(payload, []byte(`"mutation_outcome": "not_started"`)) {
		t.Fatalf("bypassed intervening review: %v %s", err, payload)
	}
	if next := status("occupied\n").NextTransition; next.Kind != "stop" {
		t.Errorf("bypassed existing review: %+v", next)
	}
	const fixed = "corrected\n"
	if next := status(fixed, "--recovery-successor-lineage", "manual").NextTransition; next.Execute == nil || next.Execute.Operation != "review.recover" {
		t.Fatalf("manual recovery lost: %+v", next)
	}
	offer := status(fixed)
	if next := offer.NextTransition; next.Execute == nil || next.Execute.Operation != "review.start" || next.Execute.Binding.LineageID == lineage {
		t.Fatalf("want ordinary successor START: %+v", next)
	}
	var started ReviewIntegrationStartResult
	decodeStrictReviewJSON(t, executeSelectorTransition(t, repo, offer), &started)
	if started.State != reviewtransaction.StateReviewing || started.NextTransition == nil || started.NextTransition.Execute.Operation != "review.status" {
		t.Fatalf("not reviewing: %+v", started)
	}
	var replay ReviewIntegrationStartResult
	decodeStrictReviewJSON(t, executeSelectorTransition(t, repo, offer), &replay)
	if replay.Action != "replayed" || replay.LineageID != started.LineageID || !slices.Equal(replay.SelectedLenses, predecessor.State.SelectedLenses) {
		t.Fatalf("unsafe replay: %+v", replay)
	}
	if next := status("different fix\n").NextTransition; next.Kind != "stop" {
		t.Fatalf("second successor: %+v", next)
	}
	if after := loadRequestContextRecord(t, repo, lineage); after.Revision != predecessor.Revision {
		t.Fatalf("predecessor changed: %s", after.Revision)
	}
}
