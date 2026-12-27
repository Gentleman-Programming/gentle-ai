package cli

// With the review switch on, START runs: no host, terminal, child session or
// headless run is asked whether to review a candidate. The switch is the only
// opt-out, and an explicit `--consent declined` from an existing host still
// leaves that one candidate without review.

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/reviewtransaction"
)

// answerReviewStdin leaves "2\n" waiting on the process stdin, the answer that
// used to skip a review, and returns what START left unread.
func answerReviewStdin(t *testing.T) func() string {
	t.Helper()
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := write.WriteString("2\n"); err != nil {
		t.Fatal(err)
	}
	if err := write.Close(); err != nil {
		t.Fatal(err)
	}
	previous := os.Stdin
	os.Stdin = read
	t.Cleanup(func() { os.Stdin = previous; _ = read.Close() })
	return func() string {
		left, err := io.ReadAll(read)
		if err != nil {
			t.Fatal(err)
		}
		return string(left)
	}
}

func requireNoReviewAuthority(t *testing.T, repo, lineage string) {
	t.Helper()
	store, err := reviewtransaction.CompactAuthoritativeStore(context.Background(), repo, lineage)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Load(); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("START created review authority for %s: %v", lineage, err)
	}
}

// reviewStartForms are the ways a START reaches this binary. want is the
// action the published START result reports for a new review.
var reviewStartForms = []struct {
	name string
	args []string
}{
	{name: "plain"},
	{name: "negotiated v1 undeclared", args: []string{"--contract", ReviewIntegrationContractV1}},
	{name: "negotiated v1 relay", args: []string{"--contract", ReviewIntegrationContractV1, "--consent", "relay"}},
	{name: "negotiated v2 undeclared", args: []string{"--contract", ReviewIntegrationContractV2}},
	{name: "claude-code relay", args: []string{"--contract", ReviewIntegrationContractV2, "--agent", "claude-code", "--consent", "relay"}},
	{name: "codex relay", args: []string{"--contract", ReviewIntegrationContractV2, "--agent", "codex", "--consent", "relay"}},
	{name: "opencode relay", args: []string{"--contract", ReviewIntegrationContractV2, "--agent", "opencode", "--consent", "relay"}},
	{name: "pi relay", args: []string{"--contract", ReviewIntegrationContractV2, "--agent", "pi", "--consent", "relay"}},
	{name: "relay with locale", args: []string{"--contract", ReviewIntegrationContractV2, "--consent", "relay", "--locale", "es"}},
	{name: "granted", args: []string{"--contract", ReviewIntegrationContractV2, "--consent", "granted"}},
}

func reviewStartFormArgs(t *testing.T, repo, lineage string, form []string) []string {
	t.Helper()
	if slices.Contains(form, "pi") {
		// gentle-pi exports it on every invocation it relays.
		t.Setenv(reviewPiHostRelayContractEnvironment, reviewPiHostRelayContract)
	}
	args := append([]string{"start", "--cwd", repo, "--lineage", lineage}, form...)
	if len(form) == 0 {
		return args
	}
	return boundNegotiatedStartArgs(t, args)
}

func TestReviewStartRunsWithoutAskingWhenTheSwitchIsOn(t *testing.T) {
	const lineage = "review-start-unasked"
	for _, risk := range []struct {
		name, path, contents string
		level                reviewtransaction.RiskLevel
	}{
		{name: "high", path: "scripts/deploy.sh", contents: "echo deploy\n", level: reviewtransaction.RiskHigh},
		{name: "medium", path: "internal/app.go", contents: "package internal\n", level: reviewtransaction.RiskMedium},
	} {
		for _, form := range reviewStartForms {
			t.Run(risk.name+"/"+form.name, func(t *testing.T) {
				reviewEnabledHome(t)
				repo := initReviewCLIRepo(t)
				writeReviewStartCandidate(t, repo, risk.path, risk.contents, 0o644)
				args := reviewStartFormArgs(t, repo, lineage, form.args)
				unread := answerReviewStdin(t)
				stderr := captureReviewProcessStderr(t)

				var stdout bytes.Buffer
				if err := RunReview(args, &stdout); err != nil {
					t.Fatalf("START: %v\n%s", err, stdout.String())
				}
				if got := stderr(); got != "" {
					t.Fatalf("START wrote to stderr: %q", got)
				}
				if got := unread(); got != "2\n" {
					t.Fatalf("START read an answer from the terminal; left %q", got)
				}
				if strings.Contains(stdout.String(), "consent") {
					t.Fatalf("START asked instead of starting:\n%s", stdout.String())
				}
				store, err := reviewtransaction.CompactAuthoritativeStore(context.Background(), repo, lineage)
				if err != nil {
					t.Fatal(err)
				}
				record, err := store.Load()
				if err != nil {
					t.Fatalf("START created no review: %v\n%s", err, stdout.String())
				}
				if record.State.State != reviewtransaction.StateReviewing || record.State.RiskLevel != risk.level || len(record.State.SelectedLenses) == 0 {
					t.Fatalf("started review = %#v", record.State)
				}
			})
		}
	}
}

func TestReviewStartIsRefusedWhenTheSwitchIsOff(t *testing.T) {
	const lineage = "review-start-switched-off"
	for _, form := range reviewStartForms {
		t.Run(form.name, func(t *testing.T) {
			reviewEnabledHome(t)
			repo := initReviewCLIRepo(t)
			writeReviewStartCandidate(t, repo, "scripts/deploy.sh", "echo deploy\n", 0o644)
			args := reviewStartFormArgs(t, repo, lineage, form.args)
			disableReviewForClone(t, repo)
			unread := answerReviewStdin(t)
			stderr := captureReviewProcessStderr(t)

			var stdout bytes.Buffer
			err := RunReview(args, &stdout)
			var disabled *reviewtransaction.RDDDisabledError
			if !errors.As(err, &disabled) {
				t.Fatalf("START with the switch off = %v, want the disabled refusal\n%s", err, stdout.String())
			}
			if got := stderr(); got != "" {
				t.Fatalf("refused START wrote to stderr: %q", got)
			}
			if got := unread(); got != "2\n" {
				t.Fatalf("refused START asked a question; left %q", got)
			}
			requireNoReviewAuthority(t, repo, lineage)
			if status, err := ReviewModeStatus(context.Background(), repo); err != nil || status.Enabled() {
				t.Fatalf("START changed the switch: %#v, %v", status, err)
			}
		})
	}
}

// TestReviewStartDeclinedLeavesOnlyThatCandidateUnreviewed pins the answer
// existing hosts can still send: the typed result is unchanged, nothing is
// stored, and it binds neither a later START nor another candidate.
func TestReviewStartDeclinedLeavesOnlyThatCandidateUnreviewed(t *testing.T) {
	const lineage = "review-start-declined"
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	writeReviewStartCandidate(t, repo, "scripts/deploy.sh", "echo deploy\n", 0o644)
	args := reviewStartFormArgs(t, repo, lineage, []string{"--contract", ReviewIntegrationContractV2, "--agent", "claude-code"})
	stderr := captureReviewProcessStderr(t)
	storeBefore := snapshotAuthorityTree(t, filepath.Dir(reviewCLIAuthorityRoot(t, repo)))

	first := runConsentRelayStart(t, append(append([]string{}, args...), "--consent", "declined"))
	var declined ReviewFacadeStartResult
	decodeStrictReviewJSON(t, first.Bytes(), &declined)
	if declined.Action != "declined" || declined.Consent != ReviewStartConsentDeclinedThisCandidate ||
		declined.LineageID != "" || declined.LensesRequired || len(declined.SelectedLenses) != 0 {
		t.Fatalf("declined START = %#v", declined)
	}
	requireNoReviewAuthority(t, repo, lineage)
	if snapshotAuthorityTree(t, filepath.Dir(reviewCLIAuthorityRoot(t, repo))) != storeBefore {
		t.Fatal("declined START stored review state")
	}
	replay := runConsentRelayStart(t, append(append([]string{}, args...), "--consent", "declined"))
	if !bytes.Equal(first.Bytes(), replay.Bytes()) {
		t.Fatalf("replayed decline differs:\nfirst=%s\nreplay=%s", first, replay)
	}
	if got := stderr(); got != "" {
		t.Fatalf("declined START wrote to stderr: %q", got)
	}

	started := decodeNegotiatedReviewStart(t, runConsentRelayStart(t, append(append([]string{}, args...), "--consent", "relay")).Bytes())
	if started.Action != "created" || len(started.ArtifactSubjects) == 0 || started.ArtifactSubjects[0].TargetIdentity != declined.TargetIdentity {
		t.Fatalf("START after a decline = %#v", started)
	}
}

// TestReviewModeSessionHookIsInert keeps a Codex hook set up for the retired
// session consent from failing on every event: it says and changes nothing.
func TestReviewModeSessionHookIsInert(t *testing.T) {
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	t.Chdir(repo)
	unread := answerReviewStdin(t)
	storeBefore := snapshotAuthorityTree(t, filepath.Dir(reviewCLIAuthorityRoot(t, repo)))

	var stdout bytes.Buffer
	if err := RunReviewMode([]string{"session-hook"}, &stdout); err != nil {
		t.Fatalf("session-hook: %v", err)
	}
	if stdout.Len() != 0 {
		t.Fatalf("session-hook wrote %q", stdout.String())
	}
	if left := unread(); left != "" {
		t.Fatalf("session-hook left its event unread: %q", left)
	}
	if snapshotAuthorityTree(t, filepath.Dir(reviewCLIAuthorityRoot(t, repo))) != storeBefore {
		t.Fatal("session-hook stored review state")
	}
}
