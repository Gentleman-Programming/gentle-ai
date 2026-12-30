package cli

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/reviewtransaction"
)

func TestReviewUnknownCausalitySuccessorWithFrozenRequest(t *testing.T) {
	t.Run("default policy", func(t *testing.T) { checkFrozenSuccessor(t, "", "candidate\n", "corrected\n", false, "") })
	t.Run("numeric token", func(t *testing.T) { checkFrozenSuccessor(t, "", "return 3\n", "return 30\n", false, "") })
	t.Run("identifier", func(t *testing.T) { checkFrozenSuccessor(t, "", "return err\n", "return errNotFound\n", false, "") })
	t.Run("decimal", func(t *testing.T) { checkFrozenSuccessor(t, "", "return 3\n", "return 3.5\n", false, "") })
	t.Run("deletion", func(t *testing.T) { checkFrozenSuccessor(t, "", "candidate\n", "", false, "") })
	for _, tt := range []struct{ name, policy, before, after, moveTo string }{
		{"pure rename", "", "candidate\n", "candidate\n", "moved.txt"},
		{"rename and edit", "", "candidate\nold\n", "candidate\nnew\n", "moved.txt"},
		{"rename and whitespace", "", "candidate\n", "candidate  \n", "moved.txt"},
		{"member reflow", "", "const value = item1.price;\n", "const value = item1\n .price;\n// comment\n", ""},
		{"moved member", "", "const value = item1.price;\n", "const value = item1 .price;\n", "moved.txt"},
		{"comment after", "", "f(a, b)\ng()\n", "f(a,\nb)\n// comment\ng()\n", ""},
		{"comment before", "", "f(a, b)\ng()\n", "// comment\nf(a,\nb)\ng()\n", ""},
		{"custom policy", writeRequestContextFile(t, "custom policy"), "candidate\n", "corrected\n", ""},
		{"split reflow", "", "return f(a,\n    b,\n    b, c)\n", "return f(a, b,\n    b,\n    c)\n", ""},
		{"adjacent edit", "", "candidate\nold\n", "candidate  \nnew\n", ""},
		{"reflow and unrelated edit", "", "return sum(first,\n next,\n next, last)\n// unchanged\nlimit = 2\n", "return sum(first, next,\n next,\n last)\n// unchanged\nlimit = 3\n", ""},
		{"duplicate", "", "candidate\nkeep\ncandidate\n", "corrected\nkeep\ncandidate\n", ""},
	} {
		t.Run(tt.name, func(t *testing.T) { checkFrozenSuccessor(t, tt.policy, tt.before, tt.after, true, tt.moveTo) })
	}
}

func checkFrozenSuccessor(t *testing.T, policy, before, after string, stop bool, moveTo string) {
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	base := strings.TrimSpace(runReviewCLIGit(t, repo, "rev-parse", "HEAD"))
	writeReviewStartCandidate(t, repo, "tracked.txt", before, 0o644)
	runReviewCLIGit(t, repo, "commit", "-am", "candidate")
	path := writeRequestContextFile(t, requestContextFixture)
	start := runNegotiatedReviewStartWith(t, repo, "with-request", "--base-ref", base, "--policy", policy, "--request-context", path, "--lenses", "risk", "--lenses-reason", "scope", "--escalate-item", "2", "--escalate-reason", "authority")
	binding := ReviewFacadeStartResult{LineageID: start.LineageID, TargetIdentity: start.RepositoryContext.TargetIdentity, SelectedLenses: start.SelectedLenses}
	finding := facadeFinding{Location: "tracked.txt:1", Severity: "CRITICAL", Claim: "wrong value", ProofRefs: []string{"tracked.txt:1 contains " + strings.Split(before, "\n")[0]}, EvidenceClass: reviewtransaction.EvidenceDeterministic, CausalDisposition: reviewtransaction.CausalUnknown}
	captureCLIReviewerResultWithFindings(t, repo, binding, 0, []facadeFinding{finding}, &bytes.Buffer{})
	if after == "" {
		runReviewCLIGit(t, repo, "rm", "--", "tracked.txt")
	} else {
		writeReviewStartCandidate(t, repo, "tracked.txt", after, 0o644)
		if moveTo != "" {
			runReviewCLIGit(t, repo, "mv", "tracked.txt", moveTo)
		}
	}
	runReviewCLIGit(t, repo, "commit", "-am", "fix")
	mustWriteFile(t, path, []byte("replacement"))
	status := continuationProbeStatus(t, []string{"status", "--cwd", repo, "--lineage", start.LineageID, "--contract", ReviewIntegrationContractV2, "--next-transition", "--base-ref", base, "--committed-only"})
	if stop {
		if status.NextTransition.Kind != "stop" || status.NextTransition.Execute != nil {
			t.Fatalf("unexpected successor: %+v", status.NextTransition)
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
		if out, err := continuationProbeRun(t, bad); err == nil || !bytes.Contains(out, []byte(`"mutation_outcome": "not_started"`)) {
			t.Fatalf("accepted conflicting START: %v %s", err, out)
		}
	}
	started := decodeNegotiatedReviewStart(t, executeSelectorTransition(t, repo, status))
	state := loadRequestContextRecord(t, repo, started.LineageID).State
	if started.Action == "replayed" || state.FrozenRequestContext == nil || *state.FrozenRequestContext != requestContextFixture || state.InitialAtomicStart.RequestContextHash != facadePayloadHash([]byte(requestContextFixture)) || state.LensSelectionReason != "scope" || !slices.Equal(state.SelectedLenses, start.SelectedLenses) || state.AgentEscalation == nil {
		t.Fatalf("lost frozen inputs for %s", started.LineageID)
	}
	if replay := decodeNegotiatedReviewStart(t, executeSelectorTransition(t, repo, status)); replay.Action != "replayed" {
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
		return continuationProbeStatus(t, append(args, extra...))
	}
	for _, body := range []string{"candidate\n", "candidate\nunrelated\n", "candidate  \n", "candi\ndate\n"} {
		if next := status(body).NextTransition; next.Kind != "stop" || next.Execute != nil {
			t.Errorf("%q: want stop, got %s", body, next.ReasonCode)
		}
	}
	stale := status("occupied\n")
	runNegotiatedReviewStart(t, repo, "other-review")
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
	started := decodeNegotiatedReviewStart(t, executeSelectorTransition(t, repo, offer))
	if started.State != reviewtransaction.StateReviewing || started.NextTransition == nil || started.NextTransition.Execute.Operation != "review.status" {
		t.Fatalf("not reviewing: %+v", started)
	}
	replay := decodeNegotiatedReviewStart(t, executeSelectorTransition(t, repo, offer))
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
