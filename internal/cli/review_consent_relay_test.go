package cli

// These tests drive the published --consent spellings of a negotiated START
// through the real RunReview router. START no longer asks: relay and granted
// start the review, declined leaves the exact candidate without one, and a
// caller that declares nothing keeps the published envelope.

import (
	"bytes"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/reviewtransaction"
)

// runConsentRelayStart drives one negotiated START through the real router
// and returns stdout.
func runConsentRelayStart(t *testing.T, args []string) *bytes.Buffer {
	t.Helper()
	var output bytes.Buffer
	if err := RunReview(args, &output); err != nil {
		t.Fatalf("negotiated START: %v\n%s", err, output.String())
	}
	return &output
}

// declineReviewCandidate leaves the current candidate without review, the way
// an existing host reports the user's explicit choice.
func declineReviewCandidate(t *testing.T, repo, contract, lineage string) ReviewFacadeStartResult {
	t.Helper()
	output := runConsentRelayStart(t, boundNegotiatedStartArgs(t, []string{
		"start", "--contract", contract, "--cwd", repo, "--lineage", lineage, "--consent", "declined",
	}))
	var declined ReviewFacadeStartResult
	decodeStrictReviewJSON(t, output.Bytes(), &declined)
	if declined.Action != "declined" {
		t.Fatalf("declined START = %#v", declined)
	}
	return declined
}

// invocationArgs turns a printed `gentle-ai review start ...` invocation into
// router arguments, proving it is literally runnable rather than descriptive.
func invocationArgs(t *testing.T, invocation string) []string {
	t.Helper()
	words, err := SplitPrintedCommandWords(invocation)
	if err != nil {
		t.Fatalf("parse START invocation: %v", err)
	}
	if len(words) < 3 || words[0] != "gentle-ai" || words[1] != "review" || words[2] != "start" {
		t.Fatalf("printed invocation is not a runnable gentle-ai review start command: %q", invocation)
	}
	return words[2:]
}

func TestInvocationArgsParsesQuotedWindowsStart(t *testing.T) {
	root := `C:\Users\Jane Doe\repo`
	invocation := "gentle-ai review start --cwd '" + root + "' --contract " + ReviewIntegrationContractV1

	want := []string{"start", "--cwd", root, "--contract", ReviewIntegrationContractV1}
	if got := invocationArgs(t, invocation); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("invocation args = %#v, want %#v", got, want)
	}
}

// TestRelayAndGrantedStartTheSameReview pins the old-host sequence: a relay
// START creates the review, and a granted START for the same candidate replays
// that authority instead of opening a second one.
func TestRelayAndGrantedStartTheSameReview(t *testing.T) {
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	writeReviewStartCandidate(t, repo, "scripts/deploy.sh", "echo deploy\n", 0o644)
	args := boundNegotiatedStartArgs(t, []string{
		"start", "--contract", ReviewIntegrationContractV2, "--cwd", repo, "--lineage", "review-consent-grant",
	})

	started := decodeNegotiatedReviewStart(t, runConsentRelayStart(t, append(append([]string{}, args...), "--consent", "relay")).Bytes())
	if started.Action != "created" || started.RiskLevel != reviewtransaction.RiskHigh || len(started.SelectedLenses) != 4 {
		t.Fatalf("relay START = %#v", started)
	}
	replayed := decodeNegotiatedReviewStart(t, runConsentRelayStart(t, append(append([]string{}, args...), "--consent", "granted")).Bytes())
	if replayed.Action != "replayed" || replayed.LineageID != started.LineageID {
		t.Fatalf("granted START after relay = %#v", replayed)
	}
}

func TestLowRiskStartWithRelayDeclarationSelectsNoLens(t *testing.T) {
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	writeReviewStartCandidate(t, repo, "docs/notes.md", "notes\n", 0o644)

	status := negotiatedStartStatusForContract(t, repo, ReviewIntegrationContractV2, "--lineage", "review-consent-low")
	output := runConsentRelayStart(t, transitionStartArgs(repo, status))
	started := decodeNegotiatedReviewStart(t, output.Bytes())
	if started.RiskLevel != reviewtransaction.RiskLow || len(started.SelectedLenses) != 0 ||
		started.Action != "closed" || started.State != reviewtransaction.StateApproved {
		t.Fatalf("low-risk relay START = %#v", started)
	}
}

func TestConsentDeclineOnLowRiskCandidateIsRefused(t *testing.T) {
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	writeReviewStartCandidate(t, repo, "docs/notes.md", "notes\n", 0o644)

	var output bytes.Buffer
	err := RunReview(boundNegotiatedStartArgs(t, []string{
		"start", "--contract", ReviewIntegrationContractV1, "--cwd", repo,
		"--lineage", "review-consent-low-decline", "--consent", "declined",
	}), &output)
	if err == nil || !strings.Contains(output.String(), "nothing to decline") ||
		!strings.Contains(output.String(), "rerun gentle-ai review start without --consent") {
		t.Fatalf("low-risk decline must be refused with the reason and rerun: %v\n%s", err, output.String())
	}
	failure := decodeReviewIntegrationFailure(t, output.Bytes())
	if failure.Phase != "pre_native" || failure.Code != "invalid_request" ||
		failure.MutationOutcome != ReviewMutationNotStarted || failure.NextAction != "correct_request" {
		t.Fatalf("low-risk decline never starts, so its failure must say so: %#v", failure)
	}
}

func TestConsentFlagRequiresNegotiatedContract(t *testing.T) {
	reviewModeHome(t)
	repo := initReviewCLIRepo(t)
	writeReviewStartCandidate(t, repo, "scripts/deploy.sh", "echo deploy\n", 0o644)

	var output bytes.Buffer
	err := RunReview([]string{"start", "--cwd", repo, "--consent", "relay"}, &output)
	if err == nil || !strings.Contains(err.Error(), "--contract") {
		t.Fatalf("--consent without --contract must name the negotiated rerun: %v", err)
	}

	output.Reset()
	err = RunReview(boundNegotiatedStartArgs(t, []string{
		"start", "--contract", ReviewIntegrationContractV1, "--cwd", repo, "--consent", "sometimes",
	}), &output)
	if err == nil || !strings.Contains(output.String(), "relay, granted, or declined") {
		t.Fatalf("an unknown consent value must name the exact allowed answers: %v\n%s", err, output.String())
	}
}
