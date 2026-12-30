package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
	"github.com/gentleman-programming/gentle-ai/v5/internal/reviewerprovider"
	"github.com/gentleman-programming/gentle-ai/v5/internal/reviewtransaction"
)

func assertApprovedCompactAuthorityBurned(t *testing.T, store reviewtransaction.CompactStore, lineage string) {
	t.Helper()
	base := filepath.Dir(filepath.Dir(store.Dir))
	if record, err := store.Load(); err == nil {
		if acknowledgement, pending := reviewtransaction.PendingApprovedCompactAcknowledgement(record); pending {
			repo := filepath.Dir(filepath.Dir(filepath.Dir(base)))
			if err := RunReview([]string{
				"acknowledge-approved", "--cwd", repo, "--lineage", acknowledgement.LineageID,
				"--target", acknowledgement.TargetIdentity, "--expected-revision", acknowledgement.ExpectedRevision, "--token", acknowledgement.Token,
			}, io.Discard); err != nil {
				t.Fatalf("acknowledge pending approved authority: %v", err)
			}
		}
	}
	for _, path := range []string{
		filepath.Join(base, "v2", lineage),
		filepath.Join(base, "effect-markers", "v1", lineage),
		filepath.Join(base, "incidents", lineage),
	} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("approved compact authority survived at %s: %v", path, err)
		}
	}
}

func captureCleanCLIReviewerResult(t *testing.T, repo string, started ReviewFacadeStartResult, order int, stdout *bytes.Buffer) {
	t.Helper()
	captureCLIReviewerResultWithFindings(t, repo, started, order, []facadeFinding{}, stdout)
}

func captureCLIReviewerResultWithFindings(t *testing.T, repo string, started ReviewFacadeStartResult, order int, findings []facadeFinding, stdout *bytes.Buffer) {
	t.Helper()
	args := cliReviewerCaptureArgs(t, repo, started, order, findings)
	if err := RunReviewCaptureResult(args, stdout); err != nil {
		t.Fatalf("capture-result for lens %q: %v\n%s", started.SelectedLenses[order], err, stdout.String())
	}
}

func cliReviewerCaptureArgs(t *testing.T, repo string, started ReviewFacadeStartResult, order int, findings []facadeFinding) []string {
	t.Helper()
	lens := started.SelectedLenses[order]
	binding := []string{
		"--cwd", repo,
		"--lineage", started.LineageID,
		"--target", started.TargetIdentity,
		"--lens", lens,
		"--order", strconv.Itoa(order),
	}
	var preflightOutput bytes.Buffer
	if err := RunReviewCaptureResult(append(binding, "--preflight"), &preflightOutput); err != nil {
		t.Fatalf("capture-result --preflight for lens %q: %v", lens, err)
	}
	var preflight reviewCapturePreflightResult
	if err := json.Unmarshal(preflightOutput.Bytes(), &preflight); err != nil {
		t.Fatal(err)
	}
	paths := make([]string, len(preflight.ChangedPathManifest))
	for index, entry := range preflight.ChangedPathManifest {
		paths[index] = entry.Path
	}
	resultPath := filepath.Join(t.TempDir(), "reviewer-"+strconv.Itoa(order)+".json")
	writeReviewCLIJSON(t, resultPath, facadeReviewerResult{
		SubjectHash: preflight.ArtifactSubject.SubjectHash,
		Inspection: reviewtransaction.ArtifactInspection{
			Status: reviewtransaction.ArtifactInspectionCompleted,
			Paths:  paths,
		},
		Findings: findings,
		Evidence: []string{"inspected the complete frozen candidate scope named by the capture binding"},
	})
	return append(binding, "--input", resultPath)
}

func TestFinalLensApprovalLockContention(t *testing.T) {
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	started := startHighRiskCLIReview(t, repo)
	store, err := reviewtransaction.CompactAuthoritativeStore(t.Context(), repo, started.LineageID)
	if err != nil {
		t.Fatal(err)
	}
	initial, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	captured := captureHistoricalCompactReviewerResults(t, repo, store, initial)
	// Hold the shared version lock only after all lens slots are admitted.
	lock, err := reviewtransaction.AcquireAuthorityFileLock(filepath.Join(filepath.Dir(store.Dir), "LOCK"))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	closeReview := func(ctx context.Context) (*reviewLastEventClosureResult, error) {
		return closeReviewOnLastCapturedLens(ctx, repo, store, captured, "")
	}
	t.Run("cancel and exhaust without mutation", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			go func() {
				synctest.Wait()
				cancel()
			}()
			if result, err := closeReview(ctx); result != nil || !errors.Is(err, context.Canceled) {
				t.Errorf("cancel while waiting: result present=%t, err=%v", result != nil, err)
			}
			start := time.Now()
			if result, err := closeReview(t.Context()); result != nil || !errors.Is(err, reviewtransaction.ErrStoreLockContended) || time.Since(start) == 0 {
				t.Errorf("persistent contention: result present=%t, err=%v after %v", result != nil, err, time.Since(start))
			}
		})
	})
	if current, err := store.Load(); err != nil || current.Revision != captured.Revision {
		t.Fatalf("failed approval changed admitted authority: revision=%q err=%v", current.Revision, err)
	}

	var terminal *reviewLastEventClosureResult
	synctest.Test(t, func(t *testing.T) {
		done := make(chan struct{})
		go func() {
			defer close(done)
			terminal, err = closeReview(t.Context())
		}()
		synctest.Wait() // Release only once the approval is blocked in its retry wait.
		if err := lock.Release(); err != nil {
			t.Fatal(err)
		}
		<-done
		if err != nil {
			t.Errorf("final lens after transient contention: %v", err)
		}
	})
	if terminal == nil || terminal.State != reviewtransaction.StateApproved {
		t.Fatal("missing approved final lens result")
	}
	assertApprovedAcknowledgementTransition(t, terminal.Acknowledgement, repo, started.LineageID, started.TargetIdentity, terminal.StoreRevision)
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		result, err := closeReview(t.Context())
		var stale *reviewtransaction.CompactRevisionConflictError
		if result != nil || !errors.As(err, &stale) || time.Since(start) != 0 {
			t.Errorf("stale approval must fail without retry: result present=%t, err=%v after %v", result != nil, err, time.Since(start))
		}
	})
	var output bytes.Buffer
	if err := RunReview([]string{"status", "--cwd", repo, "--lineage", started.LineageID, "--contract", ReviewIntegrationContractV2, "--next-transition"}, &output); err != nil {
		t.Fatal(err)
	}
	var status ReviewTargetStatusResult
	decodeStrictReviewJSON(t, output.Bytes(), &status)
	if status.NextTransition == nil || status.NextTransition.Execute == nil || status.NextTransition.Execute.Command != terminal.Acknowledgement.Command {
		t.Fatal("bound STATUS did not replay the winning acknowledgement")
	}
}

func TestLastReviewerCaptureIssuesReplayableAcknowledgementThenBurns(t *testing.T) {
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	started := startHighRiskCLIReview(t, repo)
	store, err := reviewtransaction.CompactAuthoritativeStore(context.Background(), repo, started.LineageID)
	if err != nil {
		t.Fatal(err)
	}

	for order := 0; order < len(started.SelectedLenses)-1; order++ {
		captureCleanCLIReviewerResult(t, repo, started, order, &bytes.Buffer{})
		if _, err := store.Load(); err != nil {
			t.Fatalf("authority disappeared before the final lens: %v", err)
		}
	}

	var terminalOutput bytes.Buffer
	captureCleanCLIReviewerResult(t, repo, started, len(started.SelectedLenses)-1, &terminalOutput)

	var terminal reviewLastEventClosureResult
	if err := json.Unmarshal(terminalOutput.Bytes(), &terminal); err != nil {
		t.Fatalf("decode terminal capture result: %v\n%s", err, terminalOutput.String())
	}
	if terminal.Operation != "review/capture-result" || terminal.LineageID != started.LineageID ||
		terminal.State != reviewtransaction.StateApproved || !strings.Contains(terminal.Action, "acknowledgement") || terminal.StatusContinuation != nil {
		t.Fatalf("last capture terminal result = %#v, want approved pending acknowledgement", terminal)
	}
	assertApprovedAcknowledgementTransition(t, terminal.Acknowledgement, repo, started.LineageID, started.TargetIdentity, terminal.StoreRevision)
	if _, err := store.Load(); err != nil {
		t.Fatalf("terminal capture burned pending authority: %v", err)
	}

	var restartOutput bytes.Buffer
	if err := RunReview([]string{
		"status", "--cwd", repo, "--lineage", started.LineageID,
		"--contract", ReviewIntegrationContractV2, "--next-transition",
	}, &restartOutput); err != nil {
		t.Fatalf("restart status: %v\n%s", err, restartOutput.String())
	}
	var restarted ReviewTargetStatusResult
	decodeStrictReviewJSON(t, restartOutput.Bytes(), &restarted)
	if restarted.NextTransition == nil || restarted.NextTransition.Kind != reviewNextTransitionExecute ||
		restarted.NextTransition.ReasonCode != "approved_acknowledgement_required" {
		t.Fatalf("restart status transition = %#v, want pending acknowledgement", restarted.NextTransition)
	}
	assertApprovedAcknowledgementTransition(t, restarted.NextTransition.Execute, repo, started.LineageID, started.TargetIdentity, terminal.StoreRevision)
	if restarted.NextTransition.Execute.Command != terminal.Acknowledgement.Command {
		t.Fatalf("restart acknowledgement command = %q, want %q", restarted.NextTransition.Execute.Command, terminal.Acknowledgement.Command)
	}

	acknowledgement := terminal.Acknowledgement
	wrongToken := strings.Repeat("0", 64)
	if wrongToken == acknowledgement.Arguments[4].Value {
		wrongToken = strings.Repeat("1", 64)
	}
	if err := RunReview([]string{
		"acknowledge-approved", "--cwd", repo, "--lineage", started.LineageID,
		"--target", started.TargetIdentity, "--expected-revision", terminal.StoreRevision, "--token", wrongToken,
	}, io.Discard); err == nil {
		t.Fatal("wrong acknowledgement token burned authority")
	}
	if _, err := store.Load(); err != nil {
		t.Fatalf("wrong acknowledgement token mutated authority: %v", err)
	}

	var acknowledged bytes.Buffer
	if err := RunReview([]string{
		"acknowledge-approved", "--cwd", repo, "--lineage", started.LineageID,
		"--target", started.TargetIdentity, "--expected-revision", terminal.StoreRevision, "--token", acknowledgement.Arguments[4].Value,
	}, &acknowledged); err != nil {
		t.Fatalf("acknowledge approved authority: %v", err)
	}
	assertApprovedCompactAuthorityBurned(t, store, started.LineageID)
	assertAcknowledgedEnvelope(t, acknowledged.Bytes(), started.LineageID, started.TargetIdentity, terminal.StoreRevision)
	if err := RunReview([]string{
		"acknowledge-approved", "--cwd", repo, "--lineage", started.LineageID,
		"--target", started.TargetIdentity, "--expected-revision", terminal.StoreRevision, "--token", acknowledgement.Arguments[4].Value,
	}, io.Discard); err == nil {
		t.Fatal("replayed acknowledgement recreated or burned authority")
	}
	assertApprovedCompactAuthorityBurned(t, store, started.LineageID)
}

func assertApprovedAcknowledgementTransition(t *testing.T, transition *ReviewTransitionExecution, repo, lineage, target, revision string) {
	t.Helper()
	if transition == nil || transition.Operation != "review.acknowledge-approved" ||
		transition.Binding.LineageID != lineage || transition.Binding.TargetIdentity != target || transition.Binding.Revision != revision ||
		len(transition.Arguments) != 5 {
		t.Fatalf("acknowledgement transition = %#v, want exact v2 acknowledgement binding", transition)
	}
	want := []ReviewTransitionArgument{
		{Name: "cwd", Value: repo},
		{Name: "lineage", Value: lineage},
		{Name: "target", Value: target},
		{Name: "expected-revision", Value: revision},
	}
	for index, argument := range want {
		if transition.Arguments[index].Name != argument.Name || transition.Arguments[index].Value != argument.Value || transition.Arguments[index].Token != reviewTransitionArgumentToken(argument) {
			t.Fatalf("acknowledgement argument %d = %#v, want %#v", index, transition.Arguments[index], argument)
		}
	}
	token := transition.Arguments[4]
	if token.Name != "token" || len(token.Value) != 64 || token.Token != reviewTransitionArgumentToken(token) {
		t.Fatalf("acknowledgement token = %#v, want canonical opaque 256-bit argv token", token)
	}
}

func TestLastReviewerCaptureReturnsAdvisoriesBeforeBurn(t *testing.T) {
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	started := startHighRiskCLIReview(t, repo)
	store, err := reviewtransaction.CompactAuthoritativeStore(context.Background(), repo, started.LineageID)
	if err != nil {
		t.Fatal(err)
	}

	for order := 0; order < len(started.SelectedLenses)-1; order++ {
		captureCleanCLIReviewerResult(t, repo, started, order, &bytes.Buffer{})
	}
	var terminalOutput bytes.Buffer
	captureCLIReviewerResultWithFindings(t, repo, started, len(started.SelectedLenses)-1, []facadeFinding{{
		ID: "R3-W01", Location: "internal/auth/session.go:4", Severity: "WARNING",
		Claim: "the token check could be easier to read", ProofRefs: []string{"the exact changed line was inspected"},
	}}, &terminalOutput)

	var terminal struct {
		State            reviewtransaction.State               `json:"state"`
		ReviewerResults  []reviewtransaction.LensResult        `json:"reviewer_results"`
		AdvisoryFindings *reviewtransaction.AdvisoryFindingSet `json:"advisory_findings"`
	}
	if err := json.Unmarshal(terminalOutput.Bytes(), &terminal); err != nil {
		t.Fatal(err)
	}
	if terminal.State != reviewtransaction.StateApproved || len(terminal.ReviewerResults) != len(started.SelectedLenses) {
		t.Fatalf("last capture reviewer results = %#v, want every admitted selected lens before burn", terminal.ReviewerResults)
	}
	for order, result := range terminal.ReviewerResults {
		if result.Lens != started.SelectedLenses[order] || len(result.Evidence) != 1 ||
			result.Evidence[0] != "inspected the complete frozen candidate scope named by the capture binding" ||
			!strings.HasPrefix(result.ResultHash, "sha256:") || len(result.ResultHash) != len("sha256:")+64 {
			t.Fatalf("last capture reviewer result %d = %#v, want the canonical admitted result", order, result)
		}
	}
	warning := terminal.ReviewerResults[len(terminal.ReviewerResults)-1].Findings
	if len(warning) != 1 || !reflect.DeepEqual(warning[0], reviewtransaction.Finding{
		ID: "R3-W01", Lens: "reliability", Location: "internal/auth/session.go:4", Severity: "WARNING",
		Claim: "the token check could be easier to read", ProofRefs: []string{"the exact changed line was inspected"},
	}) || terminal.AdvisoryFindings == nil || len(terminal.AdvisoryFindings.Findings) != 1 || terminal.AdvisoryFindings.Findings[0].ID != "R3-W01" {
		t.Fatalf("last capture reviewer readback = %#v, want the admitted warning narrative and advisory before burn", terminal)
	}
	assertApprovedCompactAuthorityBurned(t, store, started.LineageID)
}

func TestLastReviewerCaptureOpensBoundedCorrectionForSevereFinding(t *testing.T) {
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	started := startHighRiskCLIReview(t, repo)
	store, err := reviewtransaction.CompactAuthoritativeStore(context.Background(), repo, started.LineageID)
	if err != nil {
		t.Fatal(err)
	}

	for order := 0; order < len(started.SelectedLenses)-1; order++ {
		captureCleanCLIReviewerResult(t, repo, started, order, &bytes.Buffer{})
	}
	var correctionOutput bytes.Buffer
	captureCLIReviewerResultWithFindings(t, repo, started, len(started.SelectedLenses)-1, []facadeFinding{{
		ID: "R3-001", Location: "internal/auth/session.go:4", Severity: "CRITICAL",
		Claim:         "the candidate introduces an observable authentication failure",
		ProofRefs:     []string{"the changed line deterministically causes the reproduced failure"},
		EvidenceClass: reviewtransaction.EvidenceDeterministic, CausalDisposition: reviewtransaction.CausalIntroduced,
	}}, &correctionOutput)

	var correction struct {
		Operation       string                  `json:"operation"`
		State           reviewtransaction.State `json:"state"`
		Action          string                  `json:"action"`
		ReviewerResults json.RawMessage         `json:"reviewer_results"`
	}
	if err := json.Unmarshal(correctionOutput.Bytes(), &correction); err != nil {
		t.Fatal(err)
	}
	if correction.Operation != "review/capture-result" || correction.State != reviewtransaction.StateCorrectionRequired ||
		len(correction.ReviewerResults) != 0 || !strings.Contains(correction.Action, "bounded correction") {
		t.Fatalf("last capture correction result = %#v", correction)
	}
	record, err := store.Load()
	if err != nil {
		t.Fatalf("correction authority was burned: %v", err)
	}
	if record.State.State != reviewtransaction.StateCorrectionRequired || len(record.State.FixFindingIDs) != 1 || record.State.FixFindingIDs[0] != "R3-001" {
		t.Fatalf("persisted correction state = %#v", record.State)
	}
}

func TestConcurrentFinalLensCaptureElectsOneCloserAndLeavesNoAuthority(t *testing.T) {
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	started := startHighRiskCLIReview(t, repo)
	store, err := reviewtransaction.CompactAuthoritativeStore(context.Background(), repo, started.LineageID)
	if err != nil {
		t.Fatal(err)
	}
	for order := 0; order < len(started.SelectedLenses)-1; order++ {
		captureCleanCLIReviewerResult(t, repo, started, order, &bytes.Buffer{})
	}
	args := cliReviewerCaptureArgs(t, repo, started, len(started.SelectedLenses)-1, []facadeFinding{})

	const attempts = 8
	outputs := make([]bytes.Buffer, attempts)
	errorsByAttempt := make([]error, attempts)
	var wait sync.WaitGroup
	wait.Add(attempts)
	for index := 0; index < attempts; index++ {
		go func(index int) {
			defer wait.Done()
			errorsByAttempt[index] = RunReviewCaptureResult(args, &outputs[index])
		}(index)
	}
	wait.Wait()

	terminal := 0
	for index := range outputs {
		if errorsByAttempt[index] != nil {
			continue
		}
		var result struct {
			Schema string                  `json:"schema"`
			State  reviewtransaction.State `json:"state"`
		}
		if err := json.Unmarshal(outputs[index].Bytes(), &result); err != nil {
			t.Fatalf("decode concurrent capture %d: %v\n%s", index, err, outputs[index].String())
		}
		if result.Schema == reviewLastEventClosureSchema {
			if result.State != reviewtransaction.StateApproved {
				t.Fatalf("concurrent closer %d state = %q", index, result.State)
			}
			terminal++
		}
	}
	if terminal != 1 {
		t.Fatalf("concurrent final-lens terminal responses = %d, want exactly one; errors=%v", terminal, errorsByAttempt)
	}
	assertApprovedCompactAuthorityBurned(t, store, started.LineageID)
}

func providerCorrectionReadyWithoutVerificationEvidence(t *testing.T, startArgs ...string) (string, string, reviewtransaction.TargetedValidationRequest) {
	t.Helper()
	return providerCorrectionReadyWithFindings(t, nil, startArgs...)
}

// providerCorrectionReadyWithFindings is providerCorrectionReadyWithoutVerificationEvidence
// with extra non-severe findings admitted next to the one finding to correct.
func providerCorrectionReadyWithFindings(t *testing.T, extra []facadeFinding, startArgs ...string) (string, string, reviewtransaction.TargetedValidationRequest) {
	t.Helper()
	repo := initReviewCLIRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "tracked.txt"), []byte("base\none\ntwo\nthree\nfour\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	started := runNegotiatedReviewStartWith(t, repo, "provider-targeted-validator-no-evidence", startArgs...)
	legacyStarted := ReviewFacadeStartResult{
		LineageID: started.LineageID, TargetIdentity: started.RepositoryContext.TargetIdentity,
		SelectedLenses: started.SelectedLenses,
	}
	args := cliReviewerCaptureArgs(t, repo, legacyStarted, 0, append([]facadeFinding{{
		Location: "tracked.txt:5", Severity: "CRITICAL", Claim: "terminal value is incorrect",
		ProofRefs: []string{"tracked.txt:5 changed hunk"}, EvidenceClass: reviewtransaction.EvidenceDeterministic,
		CausalDisposition: reviewtransaction.CausalIntroduced,
	}}, extra...))
	if err := RunReviewCaptureResult(args, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	corroborateRefuterClaimsForTest(t, repo, started.LineageID)
	store, err := reviewtransaction.CompactAuthoritativeStore(context.Background(), repo, started.LineageID)
	if err != nil {
		t.Fatal(err)
	}
	record, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := reviewtransaction.BuildCorrectionPlanRequest(record.State, record.State.CapturePhaseRevision)
	if err != nil {
		t.Fatal(err)
	}
	if err := RunReviewCaptureCorrectionPlan([]string{
		"--cwd", repo, "--lineage", started.LineageID, "--target", plan.TargetIdentity,
		"--expected-revision", record.State.CapturePhaseRevision, "--request-hash", plan.RequestHash, "--correction-lines", "2",
	}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "tracked.txt"), []byte("base\none\ntwo\nthree\nfixed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	store, err = reviewtransaction.CompactAuthoritativeStore(context.Background(), repo, started.LineageID)
	if err != nil {
		t.Fatal(err)
	}
	record, err = store.Load()
	if err != nil {
		t.Fatal(err)
	}
	request, err := reviewtransaction.BuildTargetedValidationRequest(context.Background(), repo, record.State, record.State.CapturePhaseRevision)
	if err != nil {
		t.Fatal(err)
	}
	return repo, started.LineageID, request
}

func TestTargetedValidatorCaptureRequiresNoVerificationEvidenceAndLeavesNoStrandedSlot(t *testing.T) {
	reviewEnabledHome(t)
	t.Setenv(reviewPiHostRelayContractEnvironment, reviewPiHostRelayContract)
	repo, lineage, request := providerCorrectionReadyWithoutVerificationEvidence(t)
	store, err := reviewtransaction.CompactAuthoritativeStore(context.Background(), repo, lineage)
	if err != nil {
		t.Fatal(err)
	}
	record, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}

	// The pi host relay submits its own raw result through --input (#4611):
	// Go never spawns anything for this capture.
	resultFile := writeReviewCLIRawInput(t, providerTargetedValidationPayload(t, request))

	var terminalOutput bytes.Buffer
	if err := RunReviewCaptureValidation([]string{
		"--cwd", repo,
		"--lineage", lineage,
		"--target", request.CorrectionTargetIdentity,
		"--expected-revision", record.State.CapturePhaseRevision,
		"--request-hash", request.RequestHash,
		"--agent", string(model.AgentPi),
		"--input", resultFile,
	}, &terminalOutput); err != nil {
		t.Fatalf("capture targeted validator without repository verification evidence: %v\n%s", err, terminalOutput.String())
	}
	assertApprovedCompactAuthorityBurned(t, store, lineage)
}

func TestStatusRoutesCompiledValidatorToTerminalCapture(t *testing.T) {
	reviewEnabledHome(t)
	repo, lineage, _ := providerCorrectionReadyWithoutVerificationEvidence(t)
	var output bytes.Buffer
	if err := RunReview([]string{
		"status", "--cwd", repo, "--lineage", lineage, "--contract", ReviewIntegrationContractV2,
		"--agent", string(model.AgentClaudeCode), "--next-transition",
	}, &output); err != nil {
		t.Fatalf("compiled validator status: %v\n%s", err, output.String())
	}
	var status ReviewTargetStatusResult
	decodeStrictReviewJSON(t, output.Bytes(), &status)
	if err := status.Validate(); err != nil {
		t.Fatal(err)
	}
	if status.NextTransition == nil || status.NextTransition.ReasonCode != "targeted_validation_required" ||
		status.NextTransition.Collect == nil || len(status.NextTransition.Collect.Inputs) != 1 ||
		status.NextTransition.Collect.Inputs[0].CaptureOperation != reviewCaptureValidationCaptureOperation {
		t.Fatalf("compiled validator transition = %#v", status.NextTransition)
	}
}

func TestCompiledTargetedValidatorCaptureClosesOnItsTerminalEvent(t *testing.T) {
	reviewEnabledHome(t)
	repo, lineage, request := providerCorrectionReadyWithoutVerificationEvidence(t)
	store, err := reviewtransaction.CompactAuthoritativeStore(context.Background(), repo, lineage)
	if err != nil {
		t.Fatal(err)
	}
	record, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	previous := reviewProviderAdapterFor
	reviewProviderAdapterFor = func(_ reviewerprovider.Contract, agent model.AgentID) (reviewerprovider.Adapter, error) {
		if agent != model.AgentClaudeCode {
			return nil, errors.New("unexpected runtime")
		}
		return providerTestAdapter{raw: providerTargetedValidationPayload(t, request)}, nil
	}
	t.Cleanup(func() { reviewProviderAdapterFor = previous })
	var output bytes.Buffer
	if err := RunReviewCaptureValidation([]string{
		"--cwd", repo, "--lineage", lineage, "--target", request.CorrectionTargetIdentity,
		"--expected-revision", record.State.CapturePhaseRevision, "--request-hash", request.RequestHash,
		"--agent", string(model.AgentClaudeCode), "--execute=true",
	}, &output); err != nil {
		t.Fatalf("compiled capture-validation: %v\n%s", err, output.String())
	}
	var terminal reviewLastEventClosureResult
	decodeStrictReviewJSON(t, output.Bytes(), &terminal)
	if terminal.Operation != "review/capture-validation" || terminal.State != reviewtransaction.StateApproved ||
		terminal.Action != reviewApprovedLastEventAcknowledgementAction || terminal.Acknowledgement == nil ||
		terminal.ReviewerResults == nil || len(*terminal.ReviewerResults) != 1 {
		t.Fatalf("compiled validator terminal closure = %#v", terminal)
	}
	assertApprovedCompactAuthorityBurned(t, store, lineage)
}

func TestTargetedValidationCaptureClosesWithoutVerificationEvidence(t *testing.T) {
	reviewEnabledHome(t)
	t.Setenv(reviewPiHostRelayContractEnvironment, reviewPiHostRelayContract)
	repo, lineage, request := providerCorrectionReadyWithoutVerificationEvidence(t)
	store, err := reviewtransaction.CompactAuthoritativeStore(context.Background(), repo, lineage)
	if err != nil {
		t.Fatal(err)
	}
	record, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	// The pi host relay submits its own raw result through --input (#4611):
	// Go never spawns anything for this capture.
	resultFile := writeReviewCLIRawInput(t, providerTargetedValidationPayload(t, request))
	var terminalOutput bytes.Buffer
	if err := RunReview([]string{
		"capture-validation", "--cwd", repo, "--lineage", lineage,
		"--target", request.CorrectionTargetIdentity, "--expected-revision", record.State.CapturePhaseRevision,
		"--request-hash", request.RequestHash, "--agent", string(model.AgentPi), "--input", resultFile,
	}, &terminalOutput); err != nil {
		t.Fatalf("submit targeted validation capture: %v\n%s", err, terminalOutput.String())
	}
	var terminal reviewLastEventClosureResult
	decodeStrictReviewJSON(t, terminalOutput.Bytes(), &terminal)
	if terminal.Operation != "review/capture-validation" || terminal.State != reviewtransaction.StateApproved {
		t.Fatalf("targeted validation capture result = %#v", terminal)
	}
	assertApprovedCompactAuthorityBurned(t, store, lineage)
}

func TestConcurrentAndReplayedTargetedValidatorCaptureHasOneCloser(t *testing.T) {
	reviewEnabledHome(t)
	t.Setenv(reviewPiHostRelayContractEnvironment, reviewPiHostRelayContract)
	repo, lineage, request := providerCorrectionReadyWithoutVerificationEvidence(t)
	store, err := reviewtransaction.CompactAuthoritativeStore(context.Background(), repo, lineage)
	if err != nil {
		t.Fatal(err)
	}
	record, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	// The pi host relay submits its own raw result through --input (#4611):
	// Go never spawns anything for this capture, even concurrently.
	resultFile := writeReviewCLIRawInput(t, providerTargetedValidationPayload(t, request))
	args := []string{
		"--cwd", repo, "--lineage", lineage, "--target", request.CorrectionTargetIdentity,
		"--expected-revision", record.State.CapturePhaseRevision, "--request-hash", request.RequestHash,
		"--agent", string(model.AgentPi), "--input", resultFile,
	}

	const attempts = 8
	outputs := make([]bytes.Buffer, attempts)
	errs := make([]error, attempts)
	var wait sync.WaitGroup
	wait.Add(attempts)
	for index := range outputs {
		go func(index int) {
			defer wait.Done()
			errs[index] = RunReviewCaptureValidation(args, &outputs[index])
		}(index)
	}
	wait.Wait()
	closers := 0
	var closer reviewLastEventClosureResult
	for index := range outputs {
		if errs[index] != nil {
			continue
		}
		var result reviewLastEventClosureResult
		if err := json.Unmarshal(outputs[index].Bytes(), &result); err != nil {
			t.Fatalf("decode concurrent targeted validator capture %d: %v\n%s", index, err, outputs[index].String())
		}
		if result.State != reviewtransaction.StateApproved || result.Operation != "review/capture-validation" {
			t.Fatalf("concurrent targeted validator closer %d = %#v", index, result)
		}
		closer = result
		closers++
	}
	if closers != 1 {
		t.Fatalf("targeted validator closers = %d, want 1; errors=%v", closers, errs)
	}
	pendingRecord, err := store.Load()
	if err != nil {
		t.Fatalf("load approved targeted validator authority: %v", err)
	}
	pending, present := reviewtransaction.PendingApprovedCompactAcknowledgement(pendingRecord)
	if !present || pending.ExpectedRevision != closer.StoreRevision {
		t.Fatalf("pending targeted validator acknowledgement = %#v, closer = %#v", pending, closer)
	}
	assertApprovedAcknowledgementTransition(t, closer.Acknowledgement, repo, lineage, pending.TargetIdentity, pending.ExpectedRevision)

	var statusOutput bytes.Buffer
	if err := RunReview([]string{
		"status", "--cwd", repo, "--lineage", lineage,
		"--contract", ReviewIntegrationContractV2, "--next-transition",
	}, &statusOutput); err != nil {
		t.Fatalf("status after concurrent targeted validator capture: %v\n%s", err, statusOutput.String())
	}
	var status ReviewTargetStatusResult
	decodeStrictReviewJSON(t, statusOutput.Bytes(), &status)
	if status.Authority == nil || status.Authority.Revision != closer.StoreRevision ||
		status.NextTransition == nil || status.NextTransition.Kind != reviewNextTransitionExecute ||
		status.NextTransition.ReasonCode != "approved_acknowledgement_required" {
		t.Fatalf("status after concurrent targeted validator capture = authority=%#v transition=%#v, want the exact pending acknowledgement", status.Authority, status.NextTransition)
	}
	assertApprovedAcknowledgementTransition(t, status.NextTransition.Execute, repo, lineage, pending.TargetIdentity, pending.ExpectedRevision)
	if status.NextTransition.Execute.Command != closer.Acknowledgement.Command {
		t.Fatalf("status acknowledgement command = %q, want %q", status.NextTransition.Execute.Command, closer.Acknowledgement.Command)
	}

	assertApprovedCompactAuthorityBurned(t, store, lineage)
	if err := RunReviewCaptureValidation(args, &bytes.Buffer{}); err == nil {
		t.Fatal("replayed targeted validator capture resurrected burned authority")
	}
	assertApprovedCompactAuthorityBurned(t, store, lineage)
}

func TestTargetedValidatorCaptureIssuesAcknowledgementWithoutFinalize(t *testing.T) {
	reviewEnabledHome(t)
	t.Setenv(reviewPiHostRelayContractEnvironment, reviewPiHostRelayContract)
	repo, lineage, request := providerCorrectionReadyWithoutVerificationEvidence(t)
	store, err := reviewtransaction.CompactAuthoritativeStore(context.Background(), repo, lineage)
	if err != nil {
		t.Fatal(err)
	}
	record, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}

	// The pi host relay submits its own raw result through --input (#4611):
	// Go never spawns anything for this capture.
	resultFile := writeReviewCLIRawInput(t, providerTargetedValidationPayload(t, request))

	var terminalOutput bytes.Buffer
	if err := RunReviewCaptureValidation([]string{
		"--cwd", repo,
		"--lineage", lineage,
		"--target", request.CorrectionTargetIdentity,
		"--expected-revision", record.State.CapturePhaseRevision,
		"--request-hash", request.RequestHash,
		"--agent", string(model.AgentPi),
		"--input", resultFile,
	}, &terminalOutput); err != nil {
		t.Fatalf("capture targeted validator: %v\n%s", err, terminalOutput.String())
	}
	var terminal reviewLastEventClosureResult
	if err := json.Unmarshal(terminalOutput.Bytes(), &terminal); err != nil {
		t.Fatal(err)
	}
	if terminal.Schema != reviewLastEventClosureSchema || terminal.Operation != "review/capture-validation" ||
		terminal.LineageID != lineage || terminal.State != reviewtransaction.StateApproved || terminal.Action != reviewApprovedLastEventAcknowledgementAction {
		t.Fatalf("targeted validator terminal result = %#v", terminal)
	}
	pendingRecord, err := store.Load()
	if err != nil {
		t.Fatalf("load pending targeted validator acknowledgement: %v", err)
	}
	pending, present := reviewtransaction.PendingApprovedCompactAcknowledgement(pendingRecord)
	if !present || pending.ExpectedRevision != terminal.StoreRevision {
		t.Fatalf("pending targeted validator acknowledgement = %#v, terminal = %#v", pending, terminal)
	}
	assertApprovedAcknowledgementTransition(t, terminal.Acknowledgement, repo, lineage, pending.TargetIdentity, pending.ExpectedRevision)
	assertApprovedCompactAuthorityBurned(t, store, lineage)
}

func TestReviewStartWithZeroLensesIssuesAcknowledgement(t *testing.T) {
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	lineage := startLowRiskFacadeReview(t, repo)

	store, err := reviewtransaction.CompactAuthoritativeStore(context.Background(), repo, lineage)
	if err != nil {
		t.Fatal(err)
	}
	record, err := store.Load()
	if err != nil || record.State.State != reviewtransaction.StateApproved {
		t.Fatalf("zero-lens START did not retain its approved authority: %#v, %v", record, err)
	}
	if _, pending := reviewtransaction.PendingApprovedCompactAcknowledgement(record); !pending {
		t.Fatalf("zero-lens START did not issue a pending acknowledgement: %#v", record)
	}
	assertApprovedCompactAuthorityBurned(t, store, lineage)
}

func correctionRequiredForPlanCapture(t *testing.T) (string, ReviewFacadeStartResult, reviewtransaction.CompactStore, reviewtransaction.CompactRecord, reviewtransaction.CorrectionPlanRequest) {
	t.Helper()
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	started := startHighRiskCLIReview(t, repo)
	for order := 0; order < len(started.SelectedLenses)-1; order++ {
		captureCleanCLIReviewerResult(t, repo, started, order, &bytes.Buffer{})
	}
	captureCLIReviewerResultWithFindings(t, repo, started, len(started.SelectedLenses)-1, []facadeFinding{{
		ID: "R3-001", Location: "internal/auth/session.go:4", Severity: "CRITICAL",
		Claim:         "the candidate introduces an observable authentication failure",
		ProofRefs:     []string{"the changed line deterministically causes the reproduced failure"},
		EvidenceClass: reviewtransaction.EvidenceDeterministic, CausalDisposition: reviewtransaction.CausalIntroduced,
	}}, &bytes.Buffer{})
	corroborateRefuterClaimsForTest(t, repo, started.LineageID)
	store, err := reviewtransaction.CompactAuthoritativeStore(context.Background(), repo, started.LineageID)
	if err != nil {
		t.Fatal(err)
	}
	record, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	request, err := reviewtransaction.BuildCorrectionPlanRequest(record.State, record.State.CapturePhaseRevision)
	if err != nil {
		t.Fatal(err)
	}
	return repo, started, store, record, request
}

func TestCaptureCorrectionPlanBindsExactRequestAndRefusesBudgetOverrun(t *testing.T) {
	repo, started, store, record, request := correctionRequiredForPlanCapture(t)
	var output bytes.Buffer
	if err := RunReview([]string{
		"capture-correction-plan", "--cwd", repo, "--lineage", started.LineageID,
		"--target", request.TargetIdentity, "--expected-revision", record.State.CapturePhaseRevision,
		"--request-hash", request.RequestHash, "--correction-lines", "1",
	}, &output); err != nil {
		t.Fatalf("capture exact correction plan: %v\n%s", err, output.String())
	}
	after, err := store.Load()
	if err != nil || after.State.ProposedCorrectionLines == nil || *after.State.ProposedCorrectionLines != 1 {
		t.Fatalf("exact correction plan did not persist its forecast: %#v, %v", after, err)
	}

	repo, started, store, record, request = correctionRequiredForPlanCapture(t)
	err = RunReview([]string{
		"capture-correction-plan", "--cwd", repo, "--lineage", started.LineageID,
		"--target", request.TargetIdentity, "--expected-revision", record.State.CapturePhaseRevision,
		"--request-hash", request.RequestHash, "--correction-lines", strconv.Itoa(request.CorrectionBudget + 1),
	}, io.Discard)
	if !reviewtransaction.IsCorrectionBudgetExceeded(err) {
		t.Fatalf("over-budget correction plan error = %v, want CorrectionBudgetExceededError", err)
	}
	after, err = store.Load()
	if err != nil || after.Revision != record.Revision || after.State.ProposedCorrectionLines != nil {
		t.Fatalf("over-budget correction plan mutated authority: %#v, %v", after, err)
	}
}

func TestPublicReviewFinalizeIsUnknown(t *testing.T) {
	for _, args := range [][]string{
		{"finalize"},
		{"finalize", "--contract", ReviewIntegrationContractV2, "--lineage", "retired-finalize"},
	} {
		err := RunReview(args, io.Discard)
		if err == nil || !strings.Contains(err.Error(), "unknown review command") {
			t.Fatalf("public review finalize args=%q error = %v, want unknown command", args, err)
		}
	}
}

func TestStatusNeverEmitsFinalizeOrFinalEvidenceRoutes(t *testing.T) {
	repo, started, _, _, _ := correctionRequiredForPlanCapture(t)
	var output bytes.Buffer
	if err := RunReview([]string{
		"status", "--cwd", repo, "--lineage", started.LineageID,
		"--contract", ReviewIntegrationContractV2, "--next-transition",
	}, &output); err != nil {
		t.Fatalf("status for correction plan: %v\n%s", err, output.String())
	}
	for _, forbidden := range []string{"review.finalize", "final_evidence", "verification_evidence", "retry-final-verification"} {
		if strings.Contains(output.String(), forbidden) {
			t.Fatalf("status emitted retired route %q:\n%s", forbidden, output.String())
		}
	}
	var status ReviewTargetStatusResult
	decodeStrictReviewJSON(t, output.Bytes(), &status)
	if status.NextTransition == nil || status.NextTransition.ReasonCode != "correction_plan_required" ||
		status.NextTransition.Collect == nil || len(status.NextTransition.Collect.Inputs) != 1 ||
		status.NextTransition.Collect.Inputs[0].CaptureOperation != reviewCaptureCorrectionPlanOperation {
		t.Fatalf("status correction capture = %#v", status.NextTransition)
	}
}

func TestCompiledRefuterClosesOnTheFinalLensCapture(t *testing.T) {
	reviewEnabledHome(t)
	repo, binding, record, _ := newCandidateInspectionReview(t, "candidate\n", false)
	providerResult := admittedReviewerResultForTest(t, repo, record, record.State.SelectedLenses[0], 0)
	providerResult.Findings = []facadeFinding{{
		ID: "R3-001", Location: "tracked.txt:1", Severity: "CRITICAL", Claim: "candidate failure",
		ProofRefs: []string{"tracked.txt:1 candidate-specific proof"}, EvidenceClass: reviewtransaction.EvidenceInferential,
		CausalDisposition: reviewtransaction.CausalBehaviorActivated,
	}}
	payload, err := json.Marshal(providerResult)
	if err != nil {
		t.Fatal(err)
	}
	previous := reviewProviderAdapterFor
	reviewProviderAdapterFor = func(_ reviewerprovider.Contract, agent model.AgentID) (reviewerprovider.Adapter, error) {
		if agent != model.AgentClaudeCode {
			return nil, errors.New("unexpected runtime")
		}
		return providerTestAdapterFunc(func(_ context.Context, invocation reviewerprovider.Invocation) ([]byte, error) {
			if bytes.Contains(invocation.Prompt(), []byte(`"claims"`)) {
				return []byte(`{"refuter_request_hash":"` + reviewProviderRequestHashForTest(t, invocation.Prompt()) + `","results":[{"finding_id":"R3-001","outcome":"corroborated","proof_refs":["independent reproduction"]}]}`), nil
			}
			return payload, nil
		}), nil
	}
	t.Cleanup(func() { reviewProviderAdapterFor = previous })

	var output bytes.Buffer
	if err := RunReviewCaptureResult(append(binding, "--agent", string(model.AgentClaudeCode)), &output); err != nil {
		t.Fatalf("compiled final lens capture: %v\n%s", err, output.String())
	}
	var terminal reviewLastEventClosureResult
	if err := json.Unmarshal(output.Bytes(), &terminal); err != nil {
		t.Fatal(err)
	}
	if terminal.Operation != "review/capture-result" || terminal.State != reviewtransaction.StateCorrectionRequired || terminal.StatusContinuation == nil {
		t.Fatalf("compiled refuter terminal closure = %#v", terminal)
	}
	arguments, err := reviewTransitionArgumentMap(terminal.StatusContinuation.Arguments)
	if err != nil || arguments["agent"] != string(model.AgentClaudeCode) {
		t.Fatalf("compiled refuter continuation = %#v, arguments=%#v, err=%v", terminal.StatusContinuation, arguments, err)
	}
}

func TestTargetedValidatorCaptureEscalatesRejectedCorrectionWithoutFinalize(t *testing.T) {
	reviewEnabledHome(t)
	t.Setenv(reviewPiHostRelayContractEnvironment, reviewPiHostRelayContract)
	repo, lineage, request := providerCorrectionReadyWithoutVerificationEvidence(t)
	store, err := reviewtransaction.CompactAuthoritativeStore(context.Background(), repo, lineage)
	if err != nil {
		t.Fatal(err)
	}
	record, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	failedPayload, err := json.Marshal(facadeValidationResult{
		TargetedValidationRequestHash: request.RequestHash,
		CorrectionTargetIdentity:      request.CorrectionTargetIdentity,
		OriginalCriteria: facadeValidationCheck{Passed: false, Evidence: []string{
			"the exact corrected candidate still fails the original criterion",
		}},
		CorrectionRegression: facadeValidationCheck{Passed: true, Evidence: []string{
			"the bounded correction introduced no unrelated regression",
		}},
		FollowUps: []reviewtransaction.FollowUp{},
	})
	if err != nil {
		t.Fatal(err)
	}
	// The pi host relay submits its own raw result through --input (#4611):
	// Go never spawns anything for this capture.
	failedResultFile := writeReviewCLIRawInput(t, failedPayload)

	var terminalOutput bytes.Buffer
	if err := RunReviewCaptureValidation([]string{
		"--cwd", repo,
		"--lineage", lineage,
		"--target", request.CorrectionTargetIdentity,
		"--expected-revision", record.State.CapturePhaseRevision,
		"--request-hash", request.RequestHash,
		"--agent", string(model.AgentPi),
		"--input", failedResultFile,
	}, &terminalOutput); err != nil {
		t.Fatalf("capture rejected targeted validator: %v\n%s", err, terminalOutput.String())
	}
	var terminal struct {
		Operation       string                  `json:"operation"`
		State           reviewtransaction.State `json:"state"`
		Action          string                  `json:"action"`
		Evidence        json.RawMessage         `json:"targeted_validator_evidence"`
		ReviewerResults json.RawMessage         `json:"reviewer_results"`
	}
	if err := json.Unmarshal(terminalOutput.Bytes(), &terminal); err != nil {
		t.Fatal(err)
	}
	if terminal.Operation != "review/capture-validation" || terminal.State != reviewtransaction.StateEscalated ||
		len(terminal.ReviewerResults) != 0 || !strings.Contains(terminal.Action, "rejected") || len(terminal.Evidence) == 0 {
		t.Fatalf("rejected validator terminal result = %#v", terminal)
	}
	after, err := store.Load()
	if err != nil || after.State.State != reviewtransaction.StateEscalated || after.State.OriginalCriteria == nil || after.State.OriginalCriteria.Passed {
		t.Fatalf("rejected validator authority = %#v, %v", after, err)
	}
	beforeReplay := after.Revision

	var replayOutput bytes.Buffer
	if err := RunReviewCaptureValidation([]string{
		"--cwd", repo,
		"--lineage", lineage,
		"--target", request.CorrectionTargetIdentity,
		"--expected-revision", record.State.CapturePhaseRevision,
		"--request-hash", request.RequestHash,
		"--agent", string(model.AgentPi),
		"--input", failedResultFile,
	}, &replayOutput); err != nil {
		t.Fatalf("replay rejected targeted validator: %v\\n%s", err, replayOutput.String())
	}
	var replay reviewLastEventClosureResult
	decodeStrictReviewJSON(t, replayOutput.Bytes(), &replay)
	replayEvidence, err := json.Marshal(replay.TargetedValidatorEvidence)
	if err != nil {
		t.Fatal(err)
	}
	var canonicalEvidence bytes.Buffer
	if err := json.Compact(&canonicalEvidence, terminal.Evidence); err != nil {
		t.Fatal(err)
	}
	if replay.Schema != reviewLastEventClosureSchema || replay.Operation != terminal.Operation || replay.State != terminal.State || replay.Action != terminal.Action || !bytes.Equal(replayEvidence, canonicalEvidence.Bytes()) {
		t.Fatalf("replayed rejected validator closure = %#v, want %#v", replay, terminal)
	}
	afterReplay, err := store.Load()
	if err != nil || afterReplay.Revision != beforeReplay {
		t.Fatalf("replayed rejected validator capture mutated authority = %#v, %v", afterReplay, err)
	}
}

// TestTargetedValidatorCaptureRetriesInconsistentRegressionVerdictWithoutEscalating
// mirrors the escalation test above for issue #4214: a targeted validator
// that reports correction_regression.passed=false while every evidence
// string says there was no regression is an inconsistent artifact, not a
// genuine verdict. On a compiled runtime, admission refuses it with a plain
// (non-inconclusive) error so the existing one-shot corrective retry is
// spent on it; once the retry returns a consistent passing artifact, the
// lineage must not escalate.
func TestTargetedValidatorCaptureRetriesInconsistentRegressionVerdictWithoutEscalating(t *testing.T) {
	reviewEnabledHome(t)
	repo, lineage, request := providerCorrectionReadyWithoutVerificationEvidence(t)
	store, err := reviewtransaction.CompactAuthoritativeStore(context.Background(), repo, lineage)
	if err != nil {
		t.Fatal(err)
	}
	record, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}

	inconsistent, err := json.Marshal(facadeValidationResult{
		TargetedValidationRequestHash: request.RequestHash,
		CorrectionTargetIdentity:      request.CorrectionTargetIdentity,
		OriginalCriteria:              facadeValidationCheck{Passed: true, Evidence: []string{"original acceptance criteria re-ran and passed"}},
		CorrectionRegression:          facadeValidationCheck{Passed: false, Evidence: []string{"there was no regression in the corrected candidate"}},
		FollowUps:                     []reviewtransaction.FollowUp{},
	})
	if err != nil {
		t.Fatal(err)
	}
	consistent := providerTargetedValidationPayload(t, request)
	prompts := recordingProviderAdapter(t,
		func() ([]byte, error) { return inconsistent, nil },
		func() ([]byte, error) { return consistent, nil },
	)

	var terminalOutput bytes.Buffer
	if err := RunReviewCaptureValidation([]string{
		"--cwd", repo,
		"--lineage", lineage,
		"--target", request.CorrectionTargetIdentity,
		"--expected-revision", record.State.CapturePhaseRevision,
		"--request-hash", request.RequestHash,
		"--agent", string(model.AgentClaudeCode),
		"--execute=true",
	}, &terminalOutput); err != nil {
		t.Fatalf("capture retried targeted validator: %v\n%s", err, terminalOutput.String())
	}
	if len(*prompts) != 2 {
		t.Fatalf("provider targeted validator invocations = %d, want exactly 2", len(*prompts))
	}
	var terminal reviewLastEventClosureResult
	decodeStrictReviewJSON(t, terminalOutput.Bytes(), &terminal)
	if terminal.State == reviewtransaction.StateEscalated {
		t.Fatalf("consistent retry still escalated the lineage: %#v", terminal)
	}
	after, err := store.Load()
	if err != nil || after.State.State == reviewtransaction.StateEscalated {
		t.Fatalf("consistent retry left escalated authority = %#v, %v", after, err)
	}
}

// assertAcknowledgedEnvelope pins the one typed answer the burn prints (#3946):
// an orchestrator reports the most consequential step of the lifecycle from
// the command's own output, not from a later STATUS offering a fresh START.
func assertAcknowledgedEnvelope(t *testing.T, output []byte, lineage, target, revision string) {
	t.Helper()
	var envelope reviewAcknowledgedResult
	if err := json.Unmarshal(output, &envelope); err != nil {
		t.Fatalf("acknowledgement output is not one JSON envelope: %v\n%s", err, output)
	}
	want := reviewAcknowledgedResult{
		Schema: reviewAcknowledgedSchema, Operation: "review/acknowledge-approved", Action: "acknowledged",
		LineageID: lineage, TargetIdentity: target, ConsumedRevision: revision, Authority: "burned",
	}
	if envelope != want {
		t.Fatalf("acknowledgement envelope = %#v, want %#v", envelope, want)
	}
}

// writeZeroLensDocumentationCandidate stages the docs-only candidate that
// START closes with zero lenses (non_executable_only) and a pending
// acknowledgement.
func writeZeroLensDocumentationCandidate(t *testing.T, repo string) {
	t.Helper()
	lines := make([]string, 129)
	for index := range lines {
		lines[index] = fmt.Sprintf("ordinary documentation line %03d", index+1)
	}
	writeReviewStartCandidate(t, repo, "docs/ordinary-guide.md", strings.Join(lines, "\n")+"\n", 0o644)
}

func runSelectorlessNegotiatedStatus(t *testing.T, repo string) ReviewTargetStatusResult {
	t.Helper()
	var output bytes.Buffer
	if err := RunReview([]string{
		"status", "--cwd", repo, "--contract", ReviewIntegrationContractV2, "--agent", string(model.AgentClaudeCode), "--next-transition",
	}, &output); err != nil {
		t.Fatalf("selectorless negotiated STATUS: %v\n%s", err, output.String())
	}
	var status ReviewTargetStatusResult
	decodeStrictReviewJSON(t, output.Bytes(), &status)
	if err := status.Validate(); err != nil {
		t.Fatal(err)
	}
	return status
}

// startZeroLensPendingAcknowledgement runs the START the canonical selectorless
// STATUS offers for a zero-lens candidate, which closes approved with one
// pending acknowledgement under the derived lineage.
func startZeroLensPendingAcknowledgement(t *testing.T) (string, ReviewIntegrationStartResult, reviewtransaction.CompactStore, reviewtransaction.ApprovedCompactAcknowledgement) {
	t.Helper()
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	writeZeroLensDocumentationCandidate(t, repo)
	offered := runSelectorlessNegotiatedStatus(t, repo)
	started := runNegotiatedReviewStart(t, repo, startTransitionArgumentValue(t, offered, "lineage"))
	if started.State != reviewtransaction.StateApproved || len(started.SelectedLenses) != 0 {
		t.Fatalf("zero-lens START = %#v, want approved with no lenses", started)
	}
	store, err := reviewtransaction.CompactAuthoritativeStore(context.Background(), repo, started.LineageID)
	if err != nil {
		t.Fatal(err)
	}
	record, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	pending, present := reviewtransaction.PendingApprovedCompactAcknowledgement(record)
	if !present {
		t.Fatalf("zero-lens START issued no pending acknowledgement: %#v", record.State)
	}
	return repo, started, store, pending
}

// TestNegotiatedStatusReplaysPendingAcknowledgementWithoutLineageSelector is
// the RED-first proof for #3900: a zero-lens START closes approved with a
// pending acknowledgement, and the canonical selectorless STATUS the
// orchestrator contract prescribes must replay that exact acknowledgement
// instead of calling the candidate unrelated and reoffering a START the store
// then refuses with atomic_start_conflict.
func TestNegotiatedStatusReplaysPendingAcknowledgementWithoutLineageSelector(t *testing.T) {
	repo, started, store, pending := startZeroLensPendingAcknowledgement(t)

	selectorless := runSelectorlessNegotiatedStatus(t, repo)
	if selectorless.Applicability != reviewtransaction.TargetApplicabilityCurrent || selectorless.NextTransition == nil ||
		selectorless.NextTransition.Kind != reviewNextTransitionExecute || selectorless.NextTransition.ReasonCode != "approved_acknowledgement_required" {
		t.Fatalf("selectorless STATUS = applicability=%q transition=%#v, want the pending acknowledgement", selectorless.Applicability, selectorless.NextTransition)
	}
	assertApprovedAcknowledgementTransition(t, selectorless.NextTransition.Execute, repo, started.LineageID, pending.TargetIdentity, pending.ExpectedRevision)

	var lineageOutput bytes.Buffer
	if err := RunReview([]string{
		"status", "--cwd", repo, "--lineage", started.LineageID, "--contract", ReviewIntegrationContractV2, "--next-transition",
	}, &lineageOutput); err != nil {
		t.Fatalf("lineage STATUS: %v\n%s", err, lineageOutput.String())
	}
	var byLineage ReviewTargetStatusResult
	decodeStrictReviewJSON(t, lineageOutput.Bytes(), &byLineage)
	if byLineage.NextTransition == nil || byLineage.NextTransition.Execute == nil ||
		byLineage.NextTransition.Execute.Command != selectorless.NextTransition.Execute.Command {
		t.Fatalf("selectorless acknowledgement %q differs from the lineage one %#v", selectorless.NextTransition.Execute.Command, byLineage.NextTransition)
	}

	verb, found := reviewTransitionCommandVerb(selectorless.NextTransition.Execute.Operation)
	if !found {
		t.Fatalf("acknowledgement operation %q has no dispatched verb", selectorless.NextTransition.Execute.Operation)
	}
	acknowledgeArgs := []string{verb}
	for _, argument := range selectorless.NextTransition.Execute.Arguments {
		acknowledgeArgs = append(acknowledgeArgs, argument.Token)
	}
	var acknowledged bytes.Buffer
	if err := RunReview(acknowledgeArgs, &acknowledged); err != nil {
		t.Fatalf("selectorless-issued acknowledgement: %v\n%s", err, acknowledged.String())
	}
	assertApprovedCompactAuthorityBurned(t, store, started.LineageID)
	assertAcknowledgedEnvelope(t, acknowledged.Bytes(), started.LineageID, pending.TargetIdentity, pending.ExpectedRevision)

	after := runSelectorlessNegotiatedStatus(t, repo)
	if after.NextTransition == nil || after.NextTransition.Kind != reviewNextTransitionStop ||
		after.NextTransition.ReasonCode != "target_already_acknowledged" || after.NextTransition.Execute != nil {
		t.Fatalf("selectorless STATUS after the burn = %#v, want terminal consumption", after.NextTransition)
	}
	if after.Authority != nil || after.TargetIdentity != pending.TargetIdentity {
		t.Fatalf("terminal status recreated authority or changed identity: %#v", after)
	}
	writeReviewStartCandidate(t, repo, "docs/ordinary-guide.md", "a changed candidate after acknowledgement\n", 0o644)
	changed := runSelectorlessNegotiatedStatus(t, repo)
	if changed.NextTransition == nil || changed.NextTransition.Execute == nil || changed.NextTransition.Execute.Operation != "review.start" {
		t.Fatalf("changed candidate did not remain reviewable: %#v", changed.NextTransition)
	}
}

// The admission is exact: an approved record whose current snapshot identity
// is not the live target's stays historical, and STATUS keeps offering a
// fresh START for the changed candidate.
func TestNegotiatedStatusKeepsFreshStartForApprovedRecordOfDifferentTarget(t *testing.T) {
	repo, _, store, _ := startZeroLensPendingAcknowledgement(t)
	writeReviewStartCandidate(t, repo, "docs/ordinary-guide.md", "a different documentation candidate\n", 0o644)

	status := runSelectorlessNegotiatedStatus(t, repo)
	if status.Applicability == reviewtransaction.TargetApplicabilityCurrent || status.NextTransition == nil ||
		status.NextTransition.ReasonCode != "fresh_target_ready" || status.NextTransition.Execute == nil ||
		status.NextTransition.Execute.Operation != "review.start" {
		t.Fatalf("selectorless STATUS for a different target = applicability=%q transition=%#v, want fresh START", status.Applicability, status.NextTransition)
	}
	if record, err := store.Load(); err != nil || record.State.State != reviewtransaction.StateApproved {
		t.Fatalf("approved authority for the earlier target was mutated: %#v, %v", record, err)
	}
}

// TestNegotiatedStatusAfterInBudgetCorrectionExposesValidationWithoutHostRuntime
// is the RED-first proof for #3805: START froze the lineage to its runtime,
// so a negotiated STATUS after an in-budget correction that omits `--agent`
// must collect the targeted validation through review.capture-validation
// bound to that recorded runtime, exactly as the `--agent` form does, instead
// of stopping with manual_intervention_required.
func TestNegotiatedStatusAfterInBudgetCorrectionExposesValidationWithoutHostRuntime(t *testing.T) {
	// Inheritance applies only without the Pi relay handshake; a Pi host
	// running this test must not turn the STATUS into a Pi-driven one.
	t.Setenv(reviewPiHostRelayContractEnvironment, "")
	reviewEnabledHome(t)
	repo, lineage, request := providerCorrectionReadyWithoutVerificationEvidence(t, "--agent", string(model.AgentClaudeCode))

	assertValidation := func(label string, args ...string) {
		t.Helper()
		var output bytes.Buffer
		if err := RunReview(append([]string{
			"status", "--cwd", repo, "--lineage", lineage, "--contract", ReviewIntegrationContractV2, "--next-transition",
		}, args...), &output); err != nil {
			t.Fatalf("status %s: %v\n%s", label, err, output.String())
		}
		var status ReviewTargetStatusResult
		decodeStrictReviewJSON(t, output.Bytes(), &status)
		if err := status.Validate(); err != nil {
			t.Fatal(err)
		}
		if status.NextTransition == nil || status.NextTransition.Kind != reviewNextTransitionCollect ||
			status.NextTransition.ReasonCode != "targeted_validation_required" || status.NextTransition.Collect == nil ||
			len(status.NextTransition.Collect.Inputs) != 1 {
			t.Fatalf("status %s = %#v, want one targeted validation input", label, status.NextTransition)
		}
		input := status.NextTransition.Collect.Inputs[0]
		arguments, err := reviewTransitionArgumentMap(input.Arguments)
		if err != nil {
			t.Fatal(err)
		}
		if input.CaptureOperation != reviewCaptureValidationCaptureOperation || input.ValidationRequest == nil ||
			input.ValidationRequest.RequestHash != request.RequestHash || arguments["agent"] != string(model.AgentClaudeCode) {
			t.Fatalf("status %s targeted validation input = %#v, want review.capture-validation bound to %s", label, input, model.AgentClaudeCode)
		}
	}
	assertValidation("without a runtime identity")
	assertValidation("with a runtime identity", "--agent", string(model.AgentClaudeCode))
}

// A lineage started before the runtime was recorded keeps the manual route:
// nothing is invented for it.
func TestNegotiatedStatusAfterInBudgetCorrectionWithoutRecordedRuntimeStaysManual(t *testing.T) {
	reviewEnabledHome(t)
	repo, lineage, _ := providerCorrectionReadyWithoutVerificationEvidence(t)
	var output bytes.Buffer
	if err := RunReview([]string{
		"status", "--cwd", repo, "--lineage", lineage, "--contract", ReviewIntegrationContractV2, "--next-transition",
	}, &output); err != nil {
		t.Fatalf("status without a recorded runtime: %v\n%s", err, output.String())
	}
	var status ReviewTargetStatusResult
	decodeStrictReviewJSON(t, output.Bytes(), &status)
	if status.NextTransition == nil || status.NextTransition.Kind != reviewNextTransitionStop ||
		status.NextTransition.ReasonCode != "manual_intervention_required" {
		t.Fatalf("status without a recorded runtime = %#v", status.NextTransition)
	}
}

// The admission reads exactly one store: the lineage START derives for the
// live target. An unrelated sibling store the process cannot read is not this
// candidate's authority and must not fail the canonical selectorless STATUS.
func TestNegotiatedStatusReplaysPendingAcknowledgementDespiteUnreadableSiblingStore(t *testing.T) {
	repo, started, store, pending := startZeroLensPendingAcknowledgement(t)
	// A directory where the sibling's record file belongs makes every read of
	// that store an operational failure rather than a damaged record.
	if err := os.MkdirAll(filepath.Join(filepath.Dir(store.Dir), "review-unreadable-sibling", filepath.Base(store.StatePath())), 0o755); err != nil {
		t.Fatal(err)
	}

	selectorless := runSelectorlessNegotiatedStatus(t, repo)
	if selectorless.Applicability != reviewtransaction.TargetApplicabilityCurrent || selectorless.NextTransition == nil ||
		selectorless.NextTransition.Kind != reviewNextTransitionExecute || selectorless.NextTransition.ReasonCode != "approved_acknowledgement_required" {
		t.Fatalf("selectorless STATUS = applicability=%q transition=%#v, want the pending acknowledgement", selectorless.Applicability, selectorless.NextTransition)
	}
	assertApprovedAcknowledgementTransition(t, selectorless.NextTransition.Execute, repo, started.LineageID, pending.TargetIdentity, pending.ExpectedRevision)
}

// TestRefuterCaptureInconclusiveRoutesToCorrectionRequiredWithoutEscalating
// proves the fix for issue #4226: an inconclusive refuter verdict for a
// severe inferential finding is treated as candidate-caused and routed into
// bounded correction (StateCorrectionRequired), not an immediate terminal escalation.
func TestRefuterCaptureInconclusiveRoutesToCorrectionRequiredWithoutEscalating(t *testing.T) {
	reviewEnabledHome(t)
	t.Setenv(reviewPiHostRelayContractEnvironment, reviewPiHostRelayContract)
	repo, store, record, handle := piRefuterReview(t)
	request, err := reviewProviderNewRefuterRequest(t.Context(), repo, store.Dir, record.State, record.State.CapturePhaseRevision)
	if err != nil {
		t.Fatal(err)
	}
	inconclusive, err := json.Marshal(facadeRefuterResult{
		RequestHash: request.RequestHash,
		Results: []facadeRefuterOutcome{{
			FindingID: "R3-001", Outcome: reviewtransaction.OutcomeInconclusive, ProofRefs: []string{"could not observe wrapped state.Read error"},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	// The pi host relay submits its own raw result through --input (#4611):
	// Go never spawns anything for this capture.
	inconclusiveFile := writeReviewCLIRawInput(t, inconclusive)

	var output bytes.Buffer
	if err := RunReview(append(append([]string{"capture-refuter"}, piRefuterBinding(repo, record, handle)...), "--agent", "pi", "--input", inconclusiveFile), &output); err != nil {
		t.Fatalf("capture refuter inconclusive: %v\n%s", err, output.String())
	}

	var terminal reviewLastEventClosureResult
	decodeStrictReviewJSON(t, output.Bytes(), &terminal)
	if terminal.State != reviewtransaction.StateCorrectionRequired {
		t.Fatalf("inconclusive refuter capture state = %q, want %q", terminal.State, reviewtransaction.StateCorrectionRequired)
	}
	if terminal.StatusContinuation == nil || terminal.StatusContinuation.Operation != "review.status" {
		t.Fatalf("inconclusive refuter capture status_continuation = %#v", terminal.StatusContinuation)
	}
	after, err := store.Load()
	if err != nil || after.State.State != reviewtransaction.StateCorrectionRequired {
		t.Fatalf("inconclusive refuter capture left authority = %#v, %v", after, err)
	}
	if len(after.State.FixFindingIDs) != 1 || after.State.FixFindingIDs[0] != "R3-001" {
		t.Fatalf("inconclusive refuter capture FixFindingIDs = %v, want [R3-001]", after.State.FixFindingIDs)
	}
}

// TestLineageEscalationPublishesEscalationCauseInClosureAndStatusEnvelopes
// proves that when a lineage escalates (issue #4226), both the terminal
// closure envelope and the STATUS envelope publish escalation with cause and finding_ids.
func TestLineageEscalationPublishesEscalationCauseInClosureAndStatusEnvelopes(t *testing.T) {
	reviewEnabledHome(t)
	repo, lineage, request := providerCorrectionReadyWithoutVerificationEvidence(t)
	store, err := reviewtransaction.CompactAuthoritativeStore(t.Context(), repo, lineage)
	if err != nil {
		t.Fatal(err)
	}
	record, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	failedPayload, err := json.Marshal(facadeValidationResult{
		TargetedValidationRequestHash: request.RequestHash,
		CorrectionTargetIdentity:      request.CorrectionTargetIdentity,
		OriginalCriteria:              facadeValidationCheck{Passed: false, Evidence: []string{"acceptance test failed"}},
		CorrectionRegression:          facadeValidationCheck{Passed: true, Evidence: []string{"no regression observed"}},
		FollowUps:                     []reviewtransaction.FollowUp{},
	})
	if err != nil {
		t.Fatal(err)
	}
	// The pi host relay submits its own raw result through --input (#4611):
	// Go never spawns anything for this capture.
	failedResultFile := writeReviewCLIRawInput(t, failedPayload)

	var terminalOutput bytes.Buffer
	if err := RunReviewCaptureValidation([]string{
		"--cwd", repo,
		"--lineage", lineage,
		"--target", request.CorrectionTargetIdentity,
		"--expected-revision", record.State.CapturePhaseRevision,
		"--request-hash", request.RequestHash,
		"--agent", string(model.AgentPi),
		"--input", failedResultFile,
	}, &terminalOutput); err != nil {
		t.Fatalf("capture rejected targeted validator: %v\n%s", err, terminalOutput.String())
	}
	var terminal reviewLastEventClosureResult
	decodeStrictReviewJSON(t, terminalOutput.Bytes(), &terminal)
	if terminal.State != reviewtransaction.StateEscalated {
		t.Fatalf("closure state = %q, want %q", terminal.State, reviewtransaction.StateEscalated)
	}
	if terminal.Escalation == nil || terminal.Escalation.Cause != "targeted_validator_rejected" || len(terminal.Escalation.FindingIDs) == 0 {
		t.Fatalf("closure escalation = %#v, want cause targeted_validator_rejected", terminal.Escalation)
	}
	closureSchema := compileWholePublishedReviewSchema(t, "v2", "last-event-closure.schema.json")
	closureDocument := decodeJSONObjectCopy(t, terminalOutput.Bytes())
	delete(closureDocument, "targeted_validator_evidence")
	delete(closureDocument, "escalation")
	if err := closureSchema.Validate(closureDocument); err == nil {
		t.Fatal("last-event closure schema accepted escalated state without escalation")
	}

	var statusOutput bytes.Buffer
	if err := RunReviewStatus([]string{
		"--cwd", repo,
		"--lineage", lineage,
		"--contract", ReviewIntegrationContractV2,
		"--next-transition",
	}, &statusOutput); err != nil {
		t.Fatalf("status query on escalated lineage: %v\n%s", err, statusOutput.String())
	}
	var status ReviewTargetStatusResult
	decodeStrictReviewJSON(t, statusOutput.Bytes(), &status)
	if status.Escalation == nil || status.Escalation.Cause != "targeted_validator_rejected" || !reflect.DeepEqual(status.Escalation.FindingIDs, terminal.Escalation.FindingIDs) {
		t.Fatalf("STATUS escalation = %#v, want matching closure escalation %#v", status.Escalation, terminal.Escalation)
	}
	statusSchema := compileWholeNativeStatusSchema(t, "status-v9.schema.json")
	validatePublishedReviewSchema(t, statusSchema, statusOutput.Bytes())
	statusDocument := decodeJSONObjectCopy(t, statusOutput.Bytes())
	delete(statusDocument, "escalation")
	if err := statusSchema.Validate(statusDocument); err == nil {
		t.Fatal("status-v7 schema accepted escalated authority without escalation")
	}
}

func TestRecoverySuccessorContinuation(t *testing.T) {
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	t.Chdir(repo)
	base := strings.TrimSpace(runReviewCLIGit(t, repo, "rev-parse", "HEAD"))
	const candidate = "package candidate\n\nfunc Value() int { return 1 }\n\nfunc Name() string { return \"candidate\" }\n\nfunc Enabled() bool { return true }\n"
	writeReviewStartCandidate(t, repo, "candidate.go", candidate, 0o644)
	runReviewCLIGit(t, repo, "commit", "-qm", "reviewed candidate")
	selectors := append(continuationProbeSelectors(), "--base-ref="+base, "--committed-only=true")
	started := continuationProbeStart(t, selectors)
	closure := continuationProbeReviewerCaptures(t, started, "candidate.go:3")
	continuationProbeCorrectionPlan(t, closure, 4)
	writeReviewStartCandidate(t, repo, "candidate.go", strings.Replace(candidate, "return 1", "return 2", 1), 0o644)
	writeReviewStartCandidate(t, repo, "correction.go", "package candidate\n", 0o644)
	runReviewCLIGit(t, repo, "add", "candidate.go")
	runReviewCLIGit(t, repo, "commit", "-qm", "bounded correction expands the committed review scope")

	predecessorArgs := continuationProbeExecutionArgs(t, closure.StatusContinuation, "review.status")
	recovery := continuationProbeStatus(t, predecessorArgs)
	if recovery.ActionDisposition != reviewtransaction.RecoveryScopeChanged || recovery.NextTransition == nil || recovery.NextTransition.ReasonCode != "recovery_authorized" {
		t.Fatalf("predecessor STATUS did not offer scope_changed recovery: %+v", recovery.NextTransition)
	}
	recoveredOutput := continuationProbeMustRun(t, continuationProbeExecutionArgs(t, recovery.NextTransition.Execute, "review.recover"))
	var recovered ReviewRecoverResult
	decodeStrictReviewJSON(t, recoveredOutput, &recovered)
	if recovered.State != reviewtransaction.StateReviewing || recovered.LineageID == started.LineageID || recovered.Recovery.PredecessorLineageID != started.LineageID {
		t.Fatalf("RECOVER did not create a reviewing successor: %s", recoveredOutput)
	}
	inspectArgs := []string{"inspect-authority"}
	before := continuationProbeMustRun(t, inspectArgs)
	var inspection ReviewInspectAuthorityResult
	decodeStrictReviewJSON(t, before, &inspection)
	if !inspection.Complete || !inspection.Valid || inspection.Totals.CompactEntries != 2 || len(inspection.Edges) != 1 || !inspection.Edges[0].Valid || inspection.Edges[0].SuccessorLineageID != recovered.LineageID || len(inspection.SanctionedExits) != 0 {
		t.Fatalf("expected a complete, valid recovery edge: %s", before)
	}

	// The existing no-fork guard still applies to an exact predecessor query.
	predecessorOutput, predecessorErr := continuationProbeRun(t, predecessorArgs)
	var predecessorFailure ReviewIntegrationFailure
	decodeStrictReviewJSON(t, predecessorOutput, &predecessorFailure)
	want := "recovery predecessor already has successor " + recovered.LineageID + "; inspect the existing authority with the requested repository as the working directory; re-run: gentle-ai review inspect-authority"
	if predecessorErr == nil || predecessorFailure.Code != "invalid_request" || predecessorFailure.Phase != "preflight" || predecessorFailure.MutationOutcome != "not_started" || predecessorFailure.Cause != want {
		t.Fatalf("predecessor STATUS did not retain its no-fork refusal: %v\n%s", predecessorErr, predecessorOutput)
	}

	// When lens flags are supplied, only the frozen pair is accepted. Test
	// each option independently so ignoring either one cannot pass unnoticed.
	for _, tt := range []struct {
		name, prefix, replacement string
	}{
		{name: "different lens set", prefix: "--lenses=", replacement: "review-risk"},
		{name: "different lens reason", prefix: "--lenses-reason=", replacement: "a different reason for the same lenses"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			args := slices.Clone(selectors)
			index := slices.IndexFunc(args, func(arg string) bool { return strings.HasPrefix(arg, tt.prefix) })
			if index < 0 {
				t.Fatalf("selector fixture is missing %s", tt.prefix)
			}
			args[index] = tt.prefix + tt.replacement
			output, err := continuationProbeRun(t, args)
			if after := continuationProbeMustRun(t, inspectArgs); !bytes.Equal(before, after) {
				t.Fatalf("mismatched selector STATUS mutated authority:\nbefore=%s\nafter=%s", before, after)
			}
			if err == nil || !json.Valid(output) {
				t.Fatalf("mismatched selector STATUS did not return one failure envelope: %v\n%s", err, output)
			}
			// The strict failure decoder rejects any next_transition/capture
			// fields; the refusal must not carry a continuation either.
			failure := decodeReviewIntegrationFailure(t, output)
			cause := "review status --request-context, --escalate-item, and --escalate-reason only preflight a fresh START, but the next transition is collect \"reviewer_results_required\"; " +
				"rerun `gentle-ai review status --contract " + ReviewIntegrationContractV2 + " --next-transition` without them and follow its transition, then pass them again to the STATUS that offers review.start"
			if failure.Operation != "review.status" || failure.Phase != "preflight" || failure.Code != "invalid_request" ||
				failure.MutationOutcome != ReviewMutationNotStarted || failure.NextAction != "correct_request" || failure.Cause != cause || failure.Continuation != nil {
				t.Fatalf("mismatched selector STATUS returned the wrong refusal:\n%s", output)
			}
		})
	}

	// The same target selector must no longer offer a conflicting START.
	status := continuationProbeStatus(t, selectors)
	if status.Authority == nil || status.Authority.LineageID != recovered.LineageID || status.Authority.State != reviewtransaction.StateReviewing || status.TargetIdentity != recovered.TargetIdentity || status.NextTransition == nil || status.NextTransition.Collect == nil || len(status.NextTransition.Collect.Inputs) != 2 {
		t.Fatalf("selector STATUS did not resume the recovered reviewer batch: authority=%+v next_transition=%+v", status.Authority, status.NextTransition)
	}
	if after := continuationProbeMustRun(t, inspectArgs); !bytes.Equal(before, after) {
		t.Fatalf("STATUS mutated the recovery edge:\nbefore=%s\nafter=%s", before, after)
	}
	t.Run("without START lens flags", func(t *testing.T) {
		args := slices.DeleteFunc(slices.Clone(selectors), func(arg string) bool {
			return strings.HasPrefix(arg, "--lenses=") || strings.HasPrefix(arg, "--lenses-reason=")
		})
		withoutLenses := continuationProbeStatus(t, args)
		if withoutLenses.TargetIdentity != recovered.TargetIdentity || !reflect.DeepEqual(withoutLenses.Authority, status.Authority) || !reflect.DeepEqual(withoutLenses.NextTransition, status.NextTransition) {
			t.Fatalf("STATUS without lens flags did not offer the same successor captures: target=%s authority=%+v next_transition=%+v", withoutLenses.TargetIdentity, withoutLenses.Authority, withoutLenses.NextTransition)
		}
		if after := continuationProbeMustRun(t, inspectArgs); !bytes.Equal(before, after) {
			t.Fatalf("STATUS without lens flags mutated the recovery edge:\nbefore=%s\nafter=%s", before, after)
		}
		var artifact reviewResultArtifact
		decodeStrictReviewJSON(t, continuationProbeCapture(t, withoutLenses.NextTransition.Collect.Inputs[0], []string{"candidate.go", "correction.go"}, []facadeFinding{}), &artifact)
		if artifact.LineageID != recovered.LineageID || artifact.TargetIdentity != recovered.TargetIdentity || artifact.Lens != reviewtransaction.LensRisk {
			t.Fatalf("offered capture did not admit a result for the successor: %+v", artifact)
		}
	})
}

func continuationProbeSelectors() []string {
	return []string{"status", "--contract=" + ReviewIntegrationContractV2, "--agent=claude-code", "--next-transition=true", "--lenses=review-risk,review-reliability", "--lenses-reason=exercise correction lifecycle for a behavioral candidate"}
}

func continuationProbeStart(t *testing.T, selectors []string) ReviewIntegrationStartResult {
	t.Helper()
	status := continuationProbeStatus(t, selectors)
	if status.NextTransition == nil || status.NextTransition.ReasonCode != "fresh_target_ready" {
		t.Fatalf("selector STATUS did not offer a fresh START: %+v", status.NextTransition)
	}
	args := continuationProbeExecutionArgs(t, status.NextTransition.Execute, "review.start")
	started := decodeNegotiatedReviewStart(t, continuationProbeMustRun(t, args))
	if started.State != reviewtransaction.StateReviewing || !reflect.DeepEqual(started.SelectedLenses, []string{reviewtransaction.LensRisk, reviewtransaction.LensReliability}) || started.RepositoryContext == nil {
		t.Fatalf("START did not create the requested reviewing authority: %+v", started)
	}
	return started
}

func continuationProbeReviewerCaptures(t *testing.T, started ReviewIntegrationStartResult, location string) reviewLastEventClosureResult {
	t.Helper()
	status := continuationProbeStatus(t, continuationProbeExecutionArgs(t, started.NextTransition.Execute, "review.status"))
	if status.NextTransition == nil || status.NextTransition.Collect == nil || len(status.NextTransition.Collect.Inputs) != 2 || started.ChangedPathManifest == nil {
		t.Fatalf("STATUS did not supply both reviewer captures: %+v", status.NextTransition)
	}
	paths := make([]string, 0, len(*started.ChangedPathManifest))
	for _, entry := range *started.ChangedPathManifest {
		paths = append(paths, entry.Path)
	}
	inputs := status.NextTransition.Collect.Inputs
	if inputs[0].ArtifactSubject == nil || inputs[0].ArtifactSubject.Lens != reviewtransaction.LensRisk {
		t.Fatalf("expected the risk lens first: %+v", inputs[0])
	}
	continuationProbeCapture(t, inputs[0], paths, []facadeFinding{{
		ID: "R1-001", Location: location, Severity: "CRITICAL", Claim: "candidate introduces a deterministic failure",
		ProofRefs: []string{location + " changed hunk"}, EvidenceClass: reviewtransaction.EvidenceDeterministic, CausalDisposition: reviewtransaction.CausalIntroduced,
	}})
	output := continuationProbeCapture(t, inputs[1], paths, []facadeFinding{})
	var closure reviewLastEventClosureResult
	decodeStrictReviewJSON(t, output, &closure)
	if closure.LineageID != started.LineageID || closure.State != reviewtransaction.StateCorrectionRequired || closure.StatusContinuation == nil || closure.StatusContinuation.Binding.LineageID != started.LineageID || closure.StatusContinuation.Binding.TargetIdentity != started.RepositoryContext.TargetIdentity {
		t.Fatalf("final capture did not offer correction STATUS bound to this lineage: %s", output)
	}
	return closure
}

func continuationProbeCapture(t *testing.T, input ReviewTransitionInput, paths []string, findings []facadeFinding) []byte {
	t.Helper()
	if input.CaptureOperation != "review.capture-result" || input.ArtifactSubject == nil {
		t.Fatalf("unexpected reviewer input: %+v", input)
	}
	raw, err := json.Marshal(facadeReviewerResult{
		SubjectHash: input.ArtifactSubject.SubjectHash,
		Inspection:  reviewtransaction.ArtifactInspection{Status: reviewtransaction.ArtifactInspectionCompleted, Paths: paths},
		Findings:    findings,
		Evidence:    []string{"inspected the complete frozen candidate"},
	})
	if err != nil {
		t.Fatal(err)
	}
	previous := reviewProviderAdapterFor
	reviewProviderAdapterFor = func(_ reviewerprovider.Contract, agent model.AgentID) (reviewerprovider.Adapter, error) {
		if agent != model.AgentClaudeCode {
			return nil, fmt.Errorf("unexpected reviewer runtime %q", agent)
		}
		return providerTestAdapterFunc(func(_ context.Context, invocation reviewerprovider.Invocation) ([]byte, error) {
			if bytes.Contains(invocation.Prompt(), []byte(`"claims"`)) {
				return json.Marshal(facadeRefuterResult{
					RequestHash: reviewProviderRequestHashForTest(t, invocation.Prompt()),
					Results:     []facadeRefuterOutcome{{FindingID: "R1-001", Outcome: reviewtransaction.OutcomeCorroborated, ProofRefs: []string{"independent reproduction"}}},
				})
			}
			return raw, nil
		}), nil
	}
	defer func() { reviewProviderAdapterFor = previous }()
	return continuationProbeMustRun(t, continuationProbeArgs(t, "capture-result", input.Arguments))
}

func continuationProbeCorrectionPlan(t *testing.T, closure reviewLastEventClosureResult, lines int) {
	t.Helper()
	status := continuationProbeStatus(t, continuationProbeExecutionArgs(t, closure.StatusContinuation, "review.status"))
	transition := status.NextTransition
	if transition == nil || transition.ReasonCode != "correction_plan_required" || transition.Collect == nil || len(transition.Collect.Inputs) != 1 {
		t.Fatalf("closure STATUS did not offer a correction plan: %+v", transition)
	}
	submission := transition.Collect.Inputs[0].Submission
	if submission == nil || submission.OperationToken != "capture-correction-plan" || submission.Value == nil {
		t.Fatalf("correction plan did not offer an exact submission: %+v", submission)
	}
	args := append([]string{submission.OperationToken}, submission.ArgumentTokens...)
	index := submission.Value.SubstitutionLocation + 1
	if args[index] != "--correction-lines="+reviewSubmissionValuePlaceholder {
		t.Fatalf("correction plan substitution: %q", args[index])
	}
	args[index] = strings.Replace(args[index], reviewSubmissionValuePlaceholder, strconv.Itoa(lines), 1)
	continuationProbeMustRun(t, args)
}

func continuationProbeExecutionArgs(t *testing.T, execution *ReviewTransitionExecution, operation string) []string {
	t.Helper()
	if execution == nil || execution.Operation != operation {
		t.Fatalf("expected %s execution, got %+v", operation, execution)
	}
	return continuationProbeArgs(t, strings.TrimPrefix(operation, "review."), execution.Arguments)
}

func continuationProbeArgs(t *testing.T, verb string, arguments []ReviewTransitionArgument) []string {
	t.Helper()
	args := []string{verb}
	for _, argument := range arguments {
		if argument.Token == "" {
			t.Fatalf("missing exact token for %s argument %q", verb, argument.Name)
		}
		args = append(args, argument.Token)
	}
	return args
}

func continuationProbeStatus(t *testing.T, args []string) ReviewTargetStatusResult {
	t.Helper()
	var status ReviewTargetStatusResult
	decodeStrictReviewJSON(t, continuationProbeMustRun(t, args), &status)
	// START options are private to the STATUS producer and are not restored
	// by JSON decoding. Test the offered START by running its exact tokens.
	if status.NextTransition == nil || status.NextTransition.ReasonCode != "fresh_target_ready" {
		if err := status.Validate(); err != nil {
			t.Fatal(err)
		}
	}
	return status
}

func continuationProbeMustRun(t *testing.T, args []string) []byte {
	t.Helper()
	output, err := continuationProbeRun(t, args)
	if err != nil {
		t.Fatalf("review %q: %v\n%s", args, err, output)
	}
	return output
}

func continuationProbeRun(t *testing.T, args []string) ([]byte, error) {
	t.Helper()
	stopStderr := captureReviewProcessStderr(t)
	var stdout bytes.Buffer
	err := RunReview(args, &stdout)
	if stderr := stopStderr(); stderr != "" {
		t.Fatalf("review %q wrote unexpected stderr %q\nstdout=%s", args, stderr, stdout.Bytes())
	}
	exit := 0
	if err != nil {
		exit = 1
	}
	t.Logf("gentle-ai review %q: CLI exit %d", args, exit)
	return stdout.Bytes(), err
}
