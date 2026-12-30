package cli

import (
	"bytes"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/reviewtransaction"
)

func TestEscalationFindingsInClosureAndStatus(t *testing.T) {
	reviewEnabledHome(t)
	t.Setenv(reviewPiHostRelayContractEnvironment, reviewPiHostRelayContract)
	repo, started, store, _ := newArtifactReview(t, true)
	for order, lens := range started.SelectedLenses {
		var findings []facadeFinding
		switch lens {
		case reviewtransaction.LensReliability:
			findings = []facadeFinding{{ID: "R3-1", Location: "service-token.ts:1", Severity: "CRITICAL", Claim: "candidate drops the guard", ProofRefs: []string{"service-token.ts:1 removes the check"},
				EvidenceClass: reviewtransaction.EvidenceInferential, CausalDisposition: reviewtransaction.CausalBehaviorActivated}}
		case reviewtransaction.LensResilience:
			findings = []facadeFinding{{ID: "R4-1", Location: "service-token.ts:2", Severity: "BLOCKER", Claim: "reader may race the writer", ProofRefs: []string{"lock order cannot be established"},
				EvidenceClass: reviewtransaction.EvidenceInsufficient, CausalDisposition: reviewtransaction.CausalUnknown}}
		default:
			captureCleanCLIReviewerResult(t, repo, started, order, &bytes.Buffer{})
			continue
		}
		captureCLIReviewerResultWithFindings(t, repo, started, order, findings, &bytes.Buffer{})
	}
	record, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	handle, err := reviewtransaction.DeriveReviewRepositoryContextHandle(t.Context(), repo, reviewtransaction.ReviewRepositoryContextBinding{
		LineageID: started.LineageID, TargetIdentity: started.TargetIdentity, Revision: record.State.CapturePhaseRevision,
	})
	if err != nil {
		t.Fatal(err)
	}
	request, err := reviewProviderNewRefuterRequest(t.Context(), repo, store.Dir, record.State, record.State.CapturePhaseRevision)
	if err != nil {
		t.Fatal(err)
	}
	input := filepath.Join(t.TempDir(), "refuter.json")
	writeReviewCLIJSON(t, input, facadeRefuterResult{RequestHash: request.RequestHash, Results: []facadeRefuterOutcome{
		{FindingID: "R3-1", Outcome: reviewtransaction.OutcomeCorroborated, ProofRefs: []string{"independent reproduction"}},
	}})
	var closure bytes.Buffer
	args := append([]string{"capture-refuter"}, piRefuterBinding(repo, record, handle)...)
	if err := RunReview(append(args, "--agent", "pi", "--input", input), &closure); err != nil {
		t.Fatalf("capture-refuter: %v\n%s", err, closure.String())
	}
	plain, _ := runNonBlockingStatus(t, repo, started.LineageID)
	validatePublishedReviewSchema(t, compileWholePublishedReviewSchema(t, "v2", "last-event-closure.schema.json"), closure.Bytes())
	validatePublishedReviewSchema(t, compileWholeNativeStatusSchema(t, "status-v9.schema.json"), plain)
	var terminal reviewLastEventClosureResult
	var status ReviewTargetStatusResult
	decodeStrictReviewJSON(t, closure.Bytes(), &terminal)
	decodeStrictReviewJSON(t, plain, &status)
	if terminal.State != reviewtransaction.StateEscalated || terminal.StatusContinuation != nil || status.Authority == nil ||
		status.Authority.Revision != terminal.StoreRevision || !reflect.DeepEqual(status.Escalation, terminal.Escalation) {
		t.Fatalf("inconsistent escalation: %s\n%s", closure.String(), plain)
	}
	for name, payload := range map[string][]byte{"closure": closure.Bytes(), "status": plain} {
		escalation := decodeJSONObjectCopy(t, payload)["escalation"].(map[string]any)
		if escalation["cause"] != "unknown_causality" || !reflect.DeepEqual(escalation["finding_ids"], []any{"R4-1"}) ||
			!reflect.DeepEqual(escalation["refuter_outcomes"], []any{map[string]any{"finding_id": "R3-1", "outcome": "corroborated", "proof": "independent reproduction; probe unavailable on an unspecified runtime"}}) ||
			!reflect.DeepEqual(escalation["findings"], []any{map[string]any{
				"id": "R4-1", "location": "service-token.ts:2", "severity": "BLOCKER", "claim": "reader may race the writer",
				"lens": "resilience", "proof_refs": []any{"lock order cannot be established"},
				"evidence_class": "insufficient", "causal_disposition": "unknown",
			}}) {
			t.Errorf("%s: want only the unresolved finding alongside the corroborated verdict, got %+v", name, escalation)
		}
	}
}
