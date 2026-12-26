package cli

// These tests drive the negotiated consent-relay surface end to end through
// the real RunReview router: a caller that declares it can relay a blocking
// question receives the typed consent envelope instead of the silent
// skip-and-notice, answers it with a runnable follow-up invocation scoped to
// the exact frozen candidate, and a caller that declares nothing keeps
// today's behavior byte for byte (the start-v2 fixture test pins the exact
// bytes; TestNegotiatedStartWithoutConsentDeclarationKeepsTodaysEnvelope pins
// the field set strictly).

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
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

func decodeConsentQuestion(t *testing.T, payload []byte) ReviewIntegrationConsentResult {
	t.Helper()
	var result ReviewIntegrationConsentResult
	decodeStrictReviewJSON(t, payload, &result)
	return result
}

// invocationArgs turns a runnable `gentle-ai review start ...` invocation from
// the consent envelope into router arguments, proving the invocation is
// literally runnable rather than merely descriptive.
func invocationArgs(t *testing.T, invocation string) []string {
	t.Helper()
	words, err := SplitPrintedCommandWords(invocation)
	if err != nil {
		t.Fatalf("parse consent invocation: %v", err)
	}
	if len(words) < 3 || words[0] != "gentle-ai" || words[1] != "review" || words[2] != "start" {
		t.Fatalf("consent invocation is not a runnable gentle-ai review start command: %q", invocation)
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

func normalizeConsentFixtureCWD(t *testing.T, payload []byte, root string) []byte {
	t.Helper()
	var envelope struct {
		Choices []struct {
			Invocation string `json:"invocation"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(payload, &envelope); err != nil {
		t.Fatalf("decode consent fixture: %v", err)
	}

	normalized := append([]byte(nil), payload...)
	for _, choice := range envelope.Choices {
		args := invocationArgs(t, choice.Invocation)
		cwd := -1
		for index, arg := range args {
			if arg != "--cwd" {
				continue
			}
			if cwd >= 0 {
				t.Fatalf("consent invocation repeats --cwd: %q", choice.Invocation)
			}
			cwd = index
		}
		if cwd < 0 || cwd+1 >= len(args) || args[cwd+1] != root {
			t.Fatalf("consent invocation CWD = %q, want %q: %q", args, root, choice.Invocation)
		}
		args[cwd+1] = "/repo"

		words := append([]string{"gentle-ai", "review"}, args...)
		for index, word := range words {
			words[index] = reviewTransitionShellWord(word)
		}
		normalizedInvocation := strings.Join(words, " ")
		encodedInvocation, err := json.Marshal(choice.Invocation)
		if err != nil {
			t.Fatalf("encode consent invocation: %v", err)
		}
		encodedNormalizedInvocation, err := json.Marshal(normalizedInvocation)
		if err != nil {
			t.Fatalf("encode normalized consent invocation: %v", err)
		}
		if next := bytes.ReplaceAll(normalized, encodedInvocation, encodedNormalizedInvocation); bytes.Equal(next, normalized) {
			t.Fatalf("consent invocation not found in fixture payload: %q", choice.Invocation)
		} else {
			normalized = next
		}
	}
	return normalized
}

func TestInvocationArgsParsesQuotedWindowsConsentFollowUp(t *testing.T) {
	root := `C:\Users\Jane Doe\repo`
	invocation := "gentle-ai review start --cwd '" + root + "' --contract " + ReviewIntegrationContractV1

	want := []string{"start", "--cwd", root, "--contract", ReviewIntegrationContractV1}
	if got := invocationArgs(t, invocation); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("invocation args = %#v, want %#v", got, want)
	}
}

func TestConsentFixtureNormalizationStripsRenderedWindowsCWDQuoting(t *testing.T) {
	root := `C:\Users\Jane Doe\repo`
	payload, err := json.Marshal(ReviewIntegrationConsentResult{Choices: []ReviewIntegrationConsentChoice{{
		Invocation: "gentle-ai review start --cwd '" + root + "' --contract " + ReviewIntegrationContractV1,
	}}})
	if err != nil {
		t.Fatal(err)
	}

	normalized := normalizeConsentFixtureCWD(t, payload, root)
	if !bytes.Contains(normalized, []byte("--cwd /repo")) || bytes.Contains(normalized, []byte("--cwd '/repo'")) {
		t.Fatalf("normalized fixture CWD = %s, want canonical --cwd /repo", normalized)
	}
}

// TestGlobalReviewModeOffRefusesBeforeV2Consent still tests an explicit off,
// so it opts in first and then turns the switch off: the START transition it
// disables has to exist before the refusal means anything. An unconfigured home
// inherits ON; this test specifically covers an explicit global OFF.
func TestGlobalReviewModeOffRefusesBeforeV2Consent(t *testing.T) {
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	stubReviewConsole(t, false, "")
	writeReviewStartCandidate(t, repo, "scripts/deploy.sh", "echo deploy\n", 0o644)
	status := negotiatedStartStatusForContract(t, repo, ReviewIntegrationContractV2, "--lineage", "review-consent-global-off")
	var modeOutput bytes.Buffer
	if err := RunReviewMode([]string{"disable", "--cwd", repo, "--json"}, &modeOutput); err != nil {
		t.Fatal(err)
	}

	var output bytes.Buffer
	startArgs := transitionStartArgs(repo, status)
	if strings.Contains(strings.Join(startArgs, " "), "--agent=") {
		t.Fatalf("manual v2 disabled START invented a runtime identity: %v", startArgs)
	}
	err := RunReview(startArgs, &output)
	if err == nil || strings.Contains(output.String(), reviewConsentActionRequired) {
		t.Fatalf("global off did not refuse before consent: err=%v\n%s", err, output.String())
	}
}

// TestNegotiatedStartWithoutConsentDeclarationKeepsTodaysEnvelope pins the
// no-declaration path: the negotiated envelope carries no consent fields (the
// strict decoder refuses unknown fields), the start completes in the
// fail-safe direction, and the console stays byte-silent — the skip notices
// are a human surface reserved for plain (non-negotiated) starts, because a
// successful negotiated operation writes zero bytes to stderr. Byte-identity
// of the envelope itself is pinned by
// TestNegotiatedReviewStartMatchesVersionedFixture.
func TestNegotiatedStartWithoutConsentDeclarationKeepsTodaysEnvelope(t *testing.T) {
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	console := stubReviewConsole(t, false, "")
	writeReviewStartCandidate(t, repo, "scripts/deploy.sh", "echo deploy\n", 0o644)

	output := runConsentRelayStart(t, boundNegotiatedStartArgs(t, []string{
		"start", "--contract", ReviewIntegrationContractV1, "--cwd", repo,
		"--lineage", "review-undeclared",
	}))
	started := decodeNegotiatedReviewStart(t, output.Bytes())
	if started.Action != "created" || len(started.SelectedLenses) != 4 {
		t.Fatalf("undeclared negotiated START changed behavior: %#v", started)
	}
	if strings.Contains(output.String(), "consent") {
		t.Fatalf("undeclared negotiated START leaked consent fields:\n%s", output.String())
	}
	if console.Len() != 0 {
		t.Fatalf("undeclared negotiated START must stay silent on the console:\n%s", console.String())
	}
}

func TestLowRiskStartWithRelayDeclarationProceedsWithoutQuestion(t *testing.T) {
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	console := stubReviewConsole(t, false, "")
	writeReviewStartCandidate(t, repo, "docs/notes.md", "notes\n", 0o644)

	status := negotiatedStartStatusForContract(t, repo, ReviewIntegrationContractV2, "--lineage", "review-consent-low")
	output := runConsentRelayStart(t, transitionStartArgs(repo, status))
	started := decodeNegotiatedReviewStart(t, output.Bytes())
	if started.RiskLevel != reviewtransaction.RiskLow || len(started.SelectedLenses) != 0 ||
		started.Action != "closed" || started.State != reviewtransaction.StateApproved {
		t.Fatalf("low-risk relay START = %#v", started)
	}
	if console.Len() != 0 {
		t.Fatalf("a low-risk start has nothing to consent to and nothing to announce:\n%s", console.String())
	}
}

func TestConsentDeclineOnLowRiskCandidateIsRefused(t *testing.T) {
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	stubReviewConsole(t, false, "")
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
}

func TestConsentFlagRequiresNegotiatedContract(t *testing.T) {
	reviewModeHome(t)
	repo := initReviewCLIRepo(t)
	stubReviewConsole(t, false, "")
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

func TestV21ConsentInvocationMustMatchProviderOwnedRequest(t *testing.T) {
	fixture, err := os.ReadFile(filepath.Join("..", "..", "contracts", "review-integration", "v2", "fixtures", "consent-v3.fixture.json"))
	if err != nil {
		t.Fatal(err)
	}
	var question ReviewIntegrationConsentResult
	if err := json.Unmarshal(fixture, &question); err != nil {
		t.Fatal(err)
	}
	base := reviewConsentFollowUpBase("/repo", question.TargetIdentity, testTargetEvidenceFromInvocation(t, question.Choices[0].Invocation), question.Projection, "review-consent-fixture", "", "", "reliability", "", false, false, ReviewIntegrationContractV2, "", "", reviewIntendedUntrackedScope{})
	if err := validateReviewConsentInvocations(question, base); err != nil {
		t.Fatalf("canonical v2.1 consent invocation: %v", err)
	}

	for _, test := range []struct {
		name       string
		invocation string
	}{
		{name: "unexpected Claude agent", invocation: strings.Replace(question.Choices[0].Invocation, " --consent granted", " --agent claude-code --consent granted", 1)},
		{name: "unexpected OpenCode agent", invocation: strings.Replace(question.Choices[0].Invocation, " --consent granted", " --agent opencode --consent granted", 1)},
		{name: "duplicate unexpected agent", invocation: strings.Replace(question.Choices[0].Invocation, " --consent granted", " --agent claude-code --agent opencode --consent granted", 1)},
	} {
		t.Run(test.name, func(t *testing.T) {
			mutated := question
			mutated.Choices = append([]ReviewIntegrationConsentChoice(nil), question.Choices...)
			mutated.Choices[0].Invocation = test.invocation
			if err := validateReviewConsentInvocations(mutated, base); err == nil {
				t.Fatalf("accepted non-canonical invocation %q", test.invocation)
			}
		})
	}
}
