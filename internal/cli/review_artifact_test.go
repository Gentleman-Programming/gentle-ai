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
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gentleman-programming/gentle-ai/v5/internal/reviewtransaction"
)

func TestReviewCaptureResultStrictBindingTerminalCapture(t *testing.T) {
	// Not parallel: opting in writes the user's global mode through t.Setenv,
	// which Go forbids in a test that also calls t.Parallel.
	reviewEnabledHome(t)

	repo, started, _, record := newArtifactReview(t, false)
	input := filepath.Join(t.TempDir(), "result.json")
	args := func(lineage, target, lens, order string) []string {
		return []string{"--cwd", repo, "--lineage", lineage, "--target", target, "--lens", lens, "--order", order, "--input", input}
	}
	validArgs := args(started.LineageID, record.State.InitialSnapshot.Identity, record.State.SelectedLenses[0], "0")
	for _, payload := range []string{"prose", `{}`, `{"findings":[],"evidence":[]} {}`, `{"findings":[],"evidence":[],"unknown":true}`} {
		if err := os.WriteFile(input, []byte(payload), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := RunReviewCaptureResult(validArgs, io.Discard); err == nil {
			t.Fatalf("invalid payload accepted: %s", payload)
		}
	}
	if err := os.WriteFile(input, admittedReviewerPayloadForTest(t, repo, record, record.State.SelectedLenses[0], 0), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]string{
		args("wrong-lineage", record.State.InitialSnapshot.Identity, record.State.SelectedLenses[0], "0"),
		args(started.LineageID, "sha256:"+strings.Repeat("0", 64), record.State.SelectedLenses[0], "0"),
		args(started.LineageID, record.State.InitialSnapshot.Identity, "review-risk", "0"),
		args(started.LineageID, record.State.InitialSnapshot.Identity, record.State.SelectedLenses[0], "1"),
	} {
		if err := RunReviewCaptureResult(bad, io.Discard); err == nil {
			t.Fatal("wrong capture binding accepted")
		}
	}
	var output bytes.Buffer
	if err := RunReviewCaptureResult(validArgs, &output); err != nil {
		t.Fatal(err)
	}
	var terminal reviewLastEventClosureResult
	decodeStrictReviewJSON(t, output.Bytes(), &terminal)
	if terminal.Schema != reviewLastEventClosureSchema || terminal.State != reviewtransaction.StateApproved || terminal.Action != reviewApprovedLastEventAcknowledgementAction {
		t.Fatalf("terminal capture result = %#v", terminal)
	}
	store, err := reviewtransaction.CompactAuthoritativeStore(context.Background(), repo, started.LineageID)
	if err != nil {
		t.Fatal(err)
	}
	assertApprovedAcknowledgementTransition(t, terminal.Acknowledgement, repo, started.LineageID, started.TargetIdentity, terminal.StoreRevision)
	if err := RunReview([]string{
		"acknowledge-approved", "--cwd", repo, "--lineage", started.LineageID,
		"--target", started.TargetIdentity, "--expected-revision", terminal.StoreRevision, "--token", terminal.Acknowledgement.Arguments[4].Value,
	}, io.Discard); err != nil {
		t.Fatal(err)
	}
	assertApprovedCompactAuthorityBurned(t, store, started.LineageID)
}

func TestReviewCaptureResultAdmitsOneJSONEnvelopeInsideProse(t *testing.T) {
	reviewEnabledHome(t)
	repo, started, _, record := newArtifactReview(t, false)
	payload := admittedReviewerPayloadForTest(t, repo, record, record.State.SelectedLenses[0], 0)
	input := filepath.Join(t.TempDir(), "result.txt")
	if err := os.WriteFile(input, append(append([]byte("Review complete.\n"), payload...), []byte("\nEnd of review.\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
	var captured bytes.Buffer
	if err := RunReviewCaptureResult([]string{
		"--cwd", repo, "--lineage", started.LineageID, "--target", record.State.InitialSnapshot.Identity,
		"--lens", record.State.SelectedLenses[0], "--order", "0", "--input", input,
	}, &captured); err != nil {
		t.Fatal(err)
	}
	var terminal reviewLastEventClosureResult
	decodeStrictReviewJSON(t, captured.Bytes(), &terminal)
	if terminal.Schema != reviewLastEventClosureSchema || terminal.State != reviewtransaction.StateApproved {
		t.Fatalf("prose terminal capture = %#v", terminal)
	}
}

func TestReviewCaptureResultRejectsSemanticAdmissionBeforePublication(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		mutate func(*facadeReviewerResult)
	}{
		{name: "inspection denied", mutate: func(result *facadeReviewerResult) {
			result.Inspection.Status = "blocked"
			result.Evidence = []string{"Access denied; candidate was not inspected."}
		}},
		{name: "out of scope inspection path", mutate: func(result *facadeReviewerResult) {
			result.Inspection.Paths = append(result.Inspection.Paths, "unrelated/old.go")
		}},
		{name: "out of scope finding", mutate: func(result *facadeReviewerResult) {
			result.Findings = []facadeFinding{{
				ID: "R3-001", Location: "unrelated/old.go:3", Severity: "CRITICAL", Claim: "unrelated defect",
				ProofRefs: []string{"unrelated/old.go:3"}, EvidenceClass: reviewtransaction.EvidenceDeterministic,
				CausalDisposition: reviewtransaction.CausalPreExisting,
			}}
		}},
		{name: "unsupported causal fields", mutate: func(result *facadeReviewerResult) {
			result.Findings = []facadeFinding{{
				ID: "R3-001", Location: "tracked.txt:1", Severity: "CRITICAL", Claim: "candidate failure",
				ProofRefs: []string{"tracked.txt:1 changed hunk"}, EvidenceClass: "changed-hunk+before-after-proof",
				CausalDisposition: "introduced and behavior-activated",
			}}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo, started, store, record := newArtifactReview(t, false)
			result := admittedReviewerResultForTest(t, repo, record, record.State.SelectedLenses[0], 0)
			tt.mutate(&result)
			input := filepath.Join(t.TempDir(), "result.json")
			writeReviewCLIJSON(t, input, result)
			err := RunReviewCaptureResult([]string{
				"--cwd", repo, "--lineage", started.LineageID, "--target", record.State.InitialSnapshot.Identity,
				"--lens", record.State.SelectedLenses[0], "--order", "0", "--input", input,
			}, io.Discard)
			if err == nil {
				t.Fatal("semantically invalid reviewer result was captured")
			}
			assertNoAdmittedReviewerResults(t, store)
			assertArtifactRevision(t, store, record.Revision)
		})
	}
}

func TestReviewCaptureResultPublishesExternalRepositoryProofExactlyOnce(t *testing.T) {
	assertReviewCaptureRepositoryProofExactlyOnce(t, "support.go", "service-token.ts", "service-token.ts:1", false)
}

func TestReviewCaptureResultSpacedRepositoryProof(t *testing.T) {
	assertReviewCaptureRepositoryProofExactlyOnce(t, "release archive/previous note, guide.md", "release note (08-09-2026).md", "release note (08-09-2026).md:1", true)
}

// The finding's own location may be a spaced-directory range while its proof
// cites the same frozen path with a single line.
func TestReviewCaptureResultSpacedDirectoryLocationRange(t *testing.T) {
	assertReviewCaptureRepositoryProofExactlyOnce(t, "dir name/file.ext", "dir name/file.ext", "dir name/file.ext:2-3", false)
}

func assertReviewCaptureRepositoryProofExactlyOnce(t *testing.T, supportPath, candidatePath, location string, spaced bool) {
	t.Helper()
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	supportPaths := []string{supportPath}
	if spaced {
		supportPaths = append(supportPaths, "tip.md", "plans/Build Notes", "plans/release tip.md", "archive/index plans/release tip.md")
	}
	for _, path := range supportPaths {
		file := filepath.Join(repo, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("package support\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runReviewCLIGit(t, repo, append([]string{"add", "--"}, supportPaths...)...)
	runReviewCLIGit(t, repo, "commit", "-m", "add supporting implementation")
	if err := os.WriteFile(filepath.Join(repo, candidatePath), []byte("candidate\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	started := startHighRiskCLIReview(t, repo)
	store, err := reviewtransaction.CompactAuthoritativeStore(context.Background(), repo, started.LineageID)
	if err != nil {
		t.Fatal(err)
	}
	record, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	result := admittedReviewerResultForTest(t, repo, record, record.State.SelectedLenses[0], 0)
	result.Evidence = []string{"supporting proof: " + supportPath + ":1"}
	proof := "repository proof: " + supportPath + ":1"
	proofs := []string{proof}
	if spaced {
		proof = "reviewed (" + candidatePath + ":1), see " + supportPath + ":1 for details"
		proofs = []string{proof, "see plans/Build Notes:1 and plans/release tip.md:1",
			"For input/output see `" + candidatePath + ":1`", "see `archive/index plans/release tip.md:1`"}
	}
	result.Findings = []facadeFinding{{
		Location: location, Severity: "WARNING", Claim: "candidate behavior depends on supporting code",
		ProofRefs: proofs,
	}}
	input := filepath.Join(t.TempDir(), "result.json")
	args := []string{
		"--cwd", repo, "--lineage", started.LineageID, "--target", record.State.InitialSnapshot.Identity,
		"--lens", record.State.SelectedLenses[0], "--order", "0", "--input", input,
	}
	if spaced {
		// A path present only in the live workspace is not frozen proof, even
		// when it follows two valid spaced citations in the same string.
		if err := os.WriteFile(filepath.Join(repo, "unfrozen draft.md"), []byte("not in the frozen trees\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		const unknown, ambiguous = "unknown_or_malformed_repository_path", "ambiguous_unquoted_repository_path"
		for _, tt := range []struct{ name, proof, offender, reason string }{
			{"later live-only file", proof + ", and see unfrozen draft.md:1", "draft.md:1", unknown},
			{"unknown directory prefix", "see unrelated/archive " + candidatePath + ":1", "(08-09-2026).md:1", ambiguous},
			{"ambiguous slash-bearing prose", "For input/output see " + candidatePath + ":1", "(08-09-2026).md:1", ambiguous},
			{"ambiguous frozen starts", "see archive/index plans/release tip.md:1", "tip.md:1", ambiguous},
		} {
			t.Run(tt.name, func(t *testing.T) {
				result.Findings[0].ProofRefs = []string{tt.proof}
				writeReviewCLIJSON(t, input, result)
				var refused bytes.Buffer
				err := RunReviewCaptureResult(args, &refused)
				var admissionErr *reviewtransaction.ArtifactAdmissionError
				want := reviewtransaction.ArtifactAdmissionDiagnostic{
					Code: "proof_path_out_of_scope", FindingID: "R1-001", Location: tt.offender,
					Reason: tt.reason,
				}
				if !errors.As(err, &admissionErr) || admissionErr.Admission.Decision != reviewtransaction.ArtifactAdmissionOutOfScope ||
					// Only the ambiguous refusal names its correction: quoting.
					strings.Contains(admissionErr.Admission.Diagnostic, "quote the whole citation") != (tt.reason == ambiguous) ||
					strings.Contains(admissionErr.Admission.Diagnostic, "outside the frozen repository") != (tt.reason == unknown) ||
					admissionErr.Diagnostic == nil || *admissionErr.Diagnostic != want || refused.Len() != 0 {
					t.Errorf("capture refused citation: err=%v stdout=%q; want out-of-scope diagnostic %+v and empty stdout", err, refused.String(), want)
				}
				assertNoAdmittedReviewerResults(t, store)
				assertArtifactRevision(t, store, record.Revision)
			})
		}
		result.Findings[0].ProofRefs = proofs
	}
	writeReviewCLIJSON(t, input, result)
	var first bytes.Buffer
	if err := RunReviewCaptureResult(args, &first); err != nil {
		t.Fatalf("capture external repository proof: %v", err)
	}
	var artifact reviewResultArtifact
	decodeStrictReviewJSON(t, first.Bytes(), &artifact)
	if artifact.AdmissionDecision != reviewtransaction.ArtifactAdmissionCompleted {
		t.Fatalf("external proof admission = %q", artifact.AdmissionDecision)
	}
	current, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	var payload []byte
	for _, entry := range current.State.AdmittedRoleResults {
		if entry.Role == reviewtransaction.CompactRoleLens && entry.Lens == artifact.Lens && entry.SelectedOrder == artifact.SelectedOrder &&
			entry.TargetIdentity == artifact.TargetIdentity && entry.ArtifactDigest == artifact.SHA256 {
			payload = append(append([]byte(nil), entry.Value...), '\n')
			break
		}
	}
	if len(payload) == 0 {
		t.Fatal("captured result is missing from the canonical compact record")
	}
	var published admittedReviewerResult
	decodeStrictReviewJSON(t, payload, &published)
	if !reflect.DeepEqual(published.Result.Evidence, result.Evidence) || len(published.Result.Findings) != 1 ||
		!reflect.DeepEqual(published.Result.Findings[0].ProofRefs, proofs) {
		t.Fatalf("external repository proof was not published exactly once and unchanged: %#v", published.Result)
	}
	var replay bytes.Buffer
	if err := RunReviewCaptureResult(args, &replay); err != nil || replay.String() != first.String() {
		t.Fatalf("exact external-proof replay changed: %v\nfirst=%s\nreplay=%s", err, first.String(), replay.String())
	}
	captured := 0
	for _, entry := range current.State.AdmittedRoleResults {
		if entry.Role == reviewtransaction.CompactRoleLens {
			captured++
			if entry.ArtifactDigest != artifact.SHA256 || len(entry.Value) == 0 {
				t.Fatalf("published result is not the canonical record entry: %#v", entry)
			}
		}
	}
	if captured != 1 {
		t.Fatalf("captured canonical lens entries = %d, want exactly one", captured)
	}
}

// TestReviewCaptureResultIDLessCandidateCausalFinding proves issue-1699 is not
// actually fixed by the Group A canonicalization change: a severe
// introduced/behavior-activated/worsened finding submitted with no "id" field
// must still admit once verifiedCandidateCausalFindingIDs and AdmitArtifact's
// canonical fallback-ID assignment agree on the same (canonicalized) finding
// IDs. Before the ordering fix, review_artifact.go:309 called
// verifiedCandidateCausalFindingIDs with the RAW, pre-canonicalization
// nativeResult, so the omitted ID produced a verified-ID slice that could
// never match the canonical fallback ID (`R#-001`) that AdmitArtifact assigns
// internally.
func TestReviewCaptureResultIDLessCandidateCausalFinding(t *testing.T) {
	reviewEnabledHome(t)
	repo, started, _, record := newArtifactReview(t, false)
	result := admittedReviewerResultForTest(t, repo, record, record.State.SelectedLenses[0], 0)
	result.Findings = []facadeFinding{{
		Location: "tracked.txt:1", Severity: "CRITICAL", Claim: "the candidate introduces an unreviewed causal defect",
		ProofRefs: []string{"tracked.txt:1 changed hunk"}, EvidenceClass: reviewtransaction.EvidenceDeterministic,
		CausalDisposition: reviewtransaction.CausalIntroduced,
	}}
	input := filepath.Join(t.TempDir(), "result.json")
	writeReviewCLIJSON(t, input, result)
	var captured bytes.Buffer
	if err := RunReviewCaptureResult([]string{
		"--cwd", repo, "--lineage", started.LineageID, "--target", record.State.InitialSnapshot.Identity,
		"--lens", record.State.SelectedLenses[0], "--order", "0", "--input", input,
	}, &captured); err != nil {
		t.Fatalf("id-less candidate-causal finding capture-result failed: %v", err)
	}
	var terminal reviewLastEventClosureResult
	decodeStrictReviewJSON(t, captured.Bytes(), &terminal)
	if terminal.Schema != reviewLastEventClosureSchema || terminal.State != reviewtransaction.StateCorrectionRequired {
		t.Fatalf("id-less candidate-causal terminal capture = %#v", terminal)
	}
}

func TestReviewCaptureResultCanonicalizesPublishedLensFormsAndRejectsExplicitInvalidValues(t *testing.T) {
	reviewEnabledHome(t)
	t.Run("long form finding lens", func(t *testing.T) {
		repo, started, _, record := newArtifactReview(t, false)
		result := admittedReviewerResultForTest(t, repo, record, record.State.SelectedLenses[0], 0)
		result.Lens = "reliability"
		result.Findings = []facadeFinding{{
			Lens: reviewtransaction.LensReliability, Location: "tracked.txt:1", Severity: "WARNING", Claim: "candidate behavior changed",
			ProofRefs: []string{"tracked.txt:1 changed hunk"},
		}}
		input := filepath.Join(t.TempDir(), "result.json")
		writeReviewCLIJSON(t, input, result)
		if err := RunReviewCaptureResult([]string{
			"--cwd", repo, "--lineage", started.LineageID, "--target", record.State.InitialSnapshot.Identity,
			"--lens", record.State.SelectedLenses[0], "--order", "0", "--input", input,
		}, io.Discard); err != nil {
			t.Fatalf("capture long-form lens: %v", err)
		}
	})

	for _, lens := range []string{"", "review-"} {
		t.Run("explicit result lens "+fmt.Sprintf("%q", lens), func(t *testing.T) {
			repo, started, store, record := newArtifactReview(t, false)
			result := admittedReviewerResultForTest(t, repo, record, record.State.SelectedLenses[0], 0)
			payload, err := json.Marshal(result)
			if err != nil {
				t.Fatal(err)
			}
			var document map[string]any
			if err := json.Unmarshal(payload, &document); err != nil {
				t.Fatal(err)
			}
			document["lens"] = lens
			payload, err = json.Marshal(document)
			if err != nil {
				t.Fatal(err)
			}
			input := filepath.Join(t.TempDir(), "result.json")
			if err := os.WriteFile(input, payload, 0o600); err != nil {
				t.Fatal(err)
			}
			err = RunReviewCaptureResult([]string{
				"--cwd", repo, "--lineage", started.LineageID, "--target", record.State.InitialSnapshot.Identity,
				"--lens", record.State.SelectedLenses[0], "--order", "0", "--input", input,
			}, io.Discard)
			if err == nil {
				t.Fatal("capture accepted an explicit invalid lens")
			}
			assertArtifactRevision(t, store, record.Revision)
		})
	}
}

func TestReviewCaptureResultRejectsInvalidLocationWithActionableDiagnostic(t *testing.T) {
	reviewEnabledHome(t)
	repo, started, _, record := newArtifactReview(t, false)
	result := admittedReviewerResultForTest(t, repo, record, record.State.SelectedLenses[0], 0)
	result.Findings = []facadeFinding{{
		ID: "R3-001", Location: "tracked.txt:1-2,3", Severity: "CRITICAL", Claim: "candidate failure",
		ProofRefs: []string{"tracked.txt changed hunk"}, EvidenceClass: reviewtransaction.EvidenceDeterministic,
		CausalDisposition: reviewtransaction.CausalIntroduced,
	}}
	input := filepath.Join(t.TempDir(), "result.json")
	writeReviewCLIJSON(t, input, result)

	err := RunReviewCaptureResult([]string{
		"--cwd", repo, "--lineage", started.LineageID, "--target", record.State.InitialSnapshot.Identity,
		"--lens", record.State.SelectedLenses[0], "--order", "0", "--input", input,
	}, io.Discard)
	var admissionErr *reviewtransaction.ArtifactAdmissionError
	var locationErr *reviewtransaction.FindingLocationError
	if !errors.As(err, &admissionErr) || !errors.As(err, &locationErr) {
		t.Fatalf("capture-result error = %v; want typed admission and location errors", err)
	}
	if admissionErr.Diagnostic == nil || admissionErr.Diagnostic.FindingID != "R3-001" ||
		admissionErr.Diagnostic.Location != "tracked.txt:1-2,3" ||
		admissionErr.Diagnostic.Reason != "line_suffix_not_integer" {
		t.Fatalf("capture diagnostic = %#v", admissionErr.Diagnostic)
	}
}

// TestReviewCaptureResultPreflightSurfacesUnverifiedCausalDowngrade is the
// RED-first proof for #1757/#2782 at the CLI capture path: a reviewer result
// naming one verified and one unverified self-claimed candidate-causal
// finding no longer rejects the whole artifact, and the unverified finding's
// downgrade is observable on the returned admission diagnostic.
func TestReviewCaptureResultPreflightSurfacesUnverifiedCausalDowngrade(t *testing.T) {
	reviewEnabledHome(t)
	repo, started, _, record := newCitableArtifactReview(t, false)
	result := admittedReviewerResultForTest(t, repo, record, record.State.SelectedLenses[0], 0)
	result.Findings = []facadeFinding{
		{
			ID: "R3-001", Location: "tracked.txt:1", Severity: "CRITICAL", Claim: "candidate failure",
			ProofRefs: []string{"tracked.txt:1 candidate-specific proof"}, EvidenceClass: reviewtransaction.EvidenceDeterministic,
			CausalDisposition: reviewtransaction.CausalIntroduced,
		},
		{
			ID: "R3-002", Location: "tracked.txt:2", Severity: "CRITICAL", Claim: "candidate loses a retry path outside the changed hunk",
			ProofRefs: []string{"tracked.txt:2 unverifiable proof"}, EvidenceClass: reviewtransaction.EvidenceDeterministic,
			CausalDisposition: reviewtransaction.CausalIntroduced,
		},
	}
	input := filepath.Join(t.TempDir(), "result.json")
	writeReviewCLIJSON(t, input, result)

	var output bytes.Buffer
	if err := RunReviewCaptureResult([]string{
		"--cwd", repo, "--lineage", started.LineageID, "--target", record.State.InitialSnapshot.Identity,
		"--lens", record.State.SelectedLenses[0], "--order", "0", "--input", input, "--preflight",
	}, &output); err != nil {
		t.Fatalf("capture-result preflight with one unverified causal claim among verified ones was rejected whole: %v", err)
	}
	var dryRun reviewResultDryRun
	decodeStrictReviewJSON(t, output.Bytes(), &dryRun)
	if dryRun.AdmissionDecision != reviewtransaction.ArtifactAdmissionCompleted {
		t.Fatalf("dryRun.AdmissionDecision = %q, want completed", dryRun.AdmissionDecision)
	}
	want := []reviewtransaction.ArtifactAdmissionCausalDowngrade{{FindingID: "R3-002", Reason: "unverified_location"}}
	if !reflect.DeepEqual(dryRun.DowngradedCausalFindings, want) {
		t.Fatalf("dryRun.DowngradedCausalFindings = %#v, want exactly %#v", dryRun.DowngradedCausalFindings, want)
	}
	if dryRun.Note != "" {
		t.Fatalf("dryRun.Note = %q, want empty: one finding is still verified", dryRun.Note)
	}
}

// TestReviewCaptureResultPreflightNotesFullyDegradedCausalAdmission proves a
// fully-degraded admission -- every self-claimed candidate-causal finding
// unverified, zero verified candidate-causal IDs -- is not silent: the CLI
// still admits the artifact but marks the case with an explicit top-level
// note, distinct from the ordinary partial-downgrade case above.
func TestReviewCaptureResultPreflightNotesFullyDegradedCausalAdmission(t *testing.T) {
	reviewEnabledHome(t)
	repo, started, _, record := newCitableArtifactReview(t, false)
	result := admittedReviewerResultForTest(t, repo, record, record.State.SelectedLenses[0], 0)
	result.Findings = []facadeFinding{
		{
			ID: "R3-001", Location: "tracked.txt:2", Severity: "CRITICAL", Claim: "candidate loses a retry path outside the changed hunk",
			ProofRefs: []string{"tracked.txt:2 unverifiable proof"}, EvidenceClass: reviewtransaction.EvidenceDeterministic,
			CausalDisposition: reviewtransaction.CausalIntroduced,
		},
		{
			ID: "R3-002", Location: "tracked.txt:3", Severity: "CRITICAL", Claim: "candidate drops another check outside the changed hunk",
			ProofRefs: []string{"tracked.txt:3 unverifiable proof"}, EvidenceClass: reviewtransaction.EvidenceDeterministic,
			CausalDisposition: reviewtransaction.CausalIntroduced,
		},
	}
	input := filepath.Join(t.TempDir(), "result.json")
	writeReviewCLIJSON(t, input, result)

	var output bytes.Buffer
	if err := RunReviewCaptureResult([]string{
		"--cwd", repo, "--lineage", started.LineageID, "--target", record.State.InitialSnapshot.Identity,
		"--lens", record.State.SelectedLenses[0], "--order", "0", "--input", input, "--preflight",
	}, &output); err != nil {
		t.Fatalf("capture-result preflight with every causal claim unverified was rejected whole: %v", err)
	}
	var dryRun reviewResultDryRun
	decodeStrictReviewJSON(t, output.Bytes(), &dryRun)
	if dryRun.AdmissionDecision != reviewtransaction.ArtifactAdmissionCompleted {
		t.Fatalf("dryRun.AdmissionDecision = %q, want completed", dryRun.AdmissionDecision)
	}
	want := []reviewtransaction.ArtifactAdmissionCausalDowngrade{
		{FindingID: "R3-001", Reason: "unverified_location"},
		{FindingID: "R3-002", Reason: "unverified_location"},
	}
	if !reflect.DeepEqual(dryRun.DowngradedCausalFindings, want) {
		t.Fatalf("dryRun.DowngradedCausalFindings = %#v, want exactly %#v", dryRun.DowngradedCausalFindings, want)
	}
	if dryRun.Note != "all self-claimed causal findings were unverified" {
		t.Fatalf("dryRun.Note = %q, want the fully-degraded admission note", dryRun.Note)
	}
}

// TestReviewCaptureResultPersistsAndReplaysUnverifiedCausalDowngrade proves
// the capture path itself, not only --preflight: a non-preflight capture
// through store.CaptureAdmittedReviewerResult persists the downgraded
// finding's disposition as CausalUnknown, the persisted ResultHash and
// CanonicalSHA256 satisfy a completely independent fresh AdmitArtifact of the
// exact stored bytes (both compact.go's CompactReviewView replay validator
// and decodeAdmittedReviewerResult's stand-alone revalidation), and the
// non-preflight artifact response surfaces DowngradedCausalFindings. The
// fixture uses two selected lenses so capturing order 0 does not close the
// review and short-circuit into the terminal-closure response shape.
func TestReviewCaptureResultPersistsAndReplaysUnverifiedCausalDowngrade(t *testing.T) {
	reviewEnabledHome(t)
	repo, started, store, record := newCitableArtifactReview(t, true)
	if len(record.State.SelectedLenses) < 2 {
		t.Fatalf("fixture selected %d lens(es), want at least 2 so capturing order 0 leaves the review open", len(record.State.SelectedLenses))
	}
	lens := record.State.SelectedLenses[0]
	prefix := reviewtransaction.FindingIDPrefixForLens(lens)
	verifiedID, downgradedID := prefix+"001", prefix+"002"
	result := admittedReviewerResultForTest(t, repo, record, lens, 0)
	result.Findings = []facadeFinding{
		{
			ID: verifiedID, Location: "service-token.ts:1", Severity: "CRITICAL", Claim: "candidate failure",
			ProofRefs: []string{"service-token.ts:1 candidate-specific proof"}, EvidenceClass: reviewtransaction.EvidenceDeterministic,
			CausalDisposition: reviewtransaction.CausalIntroduced,
		},
		{
			ID: downgradedID, Location: "service-token.ts:2", Severity: "CRITICAL", Claim: "candidate loses a retry path outside the changed hunk",
			ProofRefs: []string{"service-token.ts:2 unverifiable proof"}, EvidenceClass: reviewtransaction.EvidenceDeterministic,
			CausalDisposition: reviewtransaction.CausalIntroduced,
		},
	}
	input := filepath.Join(t.TempDir(), "result.json")
	writeReviewCLIJSON(t, input, result)

	var output bytes.Buffer
	if err := RunReviewCaptureResult([]string{
		"--cwd", repo, "--lineage", started.LineageID, "--target", record.State.InitialSnapshot.Identity,
		"--lens", lens, "--order", "0", "--input", input,
	}, &output); err != nil {
		t.Fatalf("non-preflight capture with one unverified causal claim among verified ones was rejected whole: %v", err)
	}
	var artifact reviewResultArtifact
	decodeStrictReviewJSON(t, output.Bytes(), &artifact)
	if artifact.AdmissionDecision != reviewtransaction.ArtifactAdmissionCompleted {
		t.Fatalf("artifact.AdmissionDecision = %q, want completed", artifact.AdmissionDecision)
	}
	wantDowngrade := []reviewtransaction.ArtifactAdmissionCausalDowngrade{{FindingID: downgradedID, Reason: "unverified_location"}}
	if !reflect.DeepEqual(artifact.DowngradedCausalFindings, wantDowngrade) {
		t.Fatalf("artifact.DowngradedCausalFindings = %#v, want %#v", artifact.DowngradedCausalFindings, wantDowngrade)
	}
	if artifact.Note != "" {
		t.Fatalf("artifact.Note = %q, want empty: one finding is still verified", artifact.Note)
	}

	completed, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	view, err := completed.State.CompactReviewView()
	if err != nil {
		t.Fatalf("CompactReviewView() byte-identity replay failed: %v", err)
	}
	var persisted reviewtransaction.Finding
	found := false
	for _, finding := range view.LensResults[0].Findings {
		if finding.ID == downgradedID {
			persisted, found = finding, true
		}
	}
	if !found {
		t.Fatalf("replayed findings = %#v, missing %s", view.LensResults[0].Findings, downgradedID)
	}
	if persisted.CausalDisposition != reviewtransaction.CausalUnknown {
		t.Fatalf("persisted finding %s CausalDisposition = %q, want CausalUnknown", downgradedID, persisted.CausalDisposition)
	}
	if view.Classifications[downgradedID].Causality != reviewtransaction.CausalUnknown || view.Outcomes[downgradedID] != reviewtransaction.OutcomeInconclusive {
		t.Fatalf("downgraded finding classification/outcome = %#v / %v, want unknown/inconclusive", view.Classifications[downgradedID], view.Outcomes[downgradedID])
	}
	if view.Classifications[verifiedID].Causality != reviewtransaction.CausalIntroduced {
		t.Fatalf("verified finding %s classification = %#v, want its self-claimed disposition unchanged", verifiedID, view.Classifications[verifiedID])
	}

	entry, ok, err := completed.State.ActiveAdmittedLensResult(0)
	if err != nil || !ok {
		t.Fatalf("ActiveAdmittedLensResult(0) = %#v, %v, %v", entry, ok, err)
	}
	frozen, err := (reviewtransaction.SnapshotBuilder{Repo: repo}).FrozenCandidateContext(context.Background(), record.State.InitialSnapshot)
	if err != nil {
		t.Fatal(err)
	}
	decoded, _, err := decodeBoundAdmittedReviewerResult(context.Background(), repo, append(append([]byte(nil), entry.Value...), '\n'), entry.ArtifactDigest, completed.State, entry.CapturePhaseRevision, 0, frozen)
	if err != nil {
		t.Fatalf("decodeBoundAdmittedReviewerResult (decodeAdmittedReviewerResult's stand-alone revalidation) failed: %v", err)
	}
	for _, finding := range decoded.Findings {
		if finding.ID == downgradedID && finding.CausalDisposition != reviewtransaction.CausalUnknown {
			t.Fatalf("decodeAdmittedReviewerResult replay finding %s disposition = %q, want CausalUnknown", finding.ID, finding.CausalDisposition)
		}
	}
}

func TestReviewCaptureResultTerminalCapturePreservesCausalClassification(t *testing.T) {
	// Not parallel: opting in writes the user's global mode through t.Setenv,
	// which Go forbids in a test that also calls t.Parallel.
	reviewEnabledHome(t)

	repo, started, store, record := newArtifactReview(t, false)
	result := admittedReviewerResultForTest(t, repo, record, record.State.SelectedLenses[0], 0)
	result.Findings = []facadeFinding{{
		ID: "R3-001", Location: "tracked.txt:1", Severity: "CRITICAL", Claim: "candidate failure",
		ProofRefs: []string{"tracked.txt:1 candidate-specific proof"}, EvidenceClass: reviewtransaction.EvidenceDeterministic,
		CausalDisposition: reviewtransaction.CausalIntroduced,
	}}
	input := filepath.Join(t.TempDir(), "result.json")
	writeReviewCLIJSON(t, input, result)
	if err := RunReviewCaptureResult([]string{
		"--cwd", repo, "--lineage", started.LineageID, "--target", record.State.InitialSnapshot.Identity,
		"--lens", record.State.SelectedLenses[0], "--order", "0", "--input", input,
	}, io.Discard); err != nil {
		t.Fatal(err)
	}
	completed, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	view, err := completed.State.CompactReviewView()
	if err != nil {
		t.Fatal(err)
	}
	finding := view.LensResults[0].Findings[0]
	classification := view.Classifications[finding.ID]
	if finding.EvidenceClass != reviewtransaction.EvidenceDeterministic || finding.CausalDisposition != reviewtransaction.CausalIntroduced ||
		classification.Class != reviewtransaction.EvidenceDeterministic || classification.Causality != reviewtransaction.CausalIntroduced ||
		view.Outcomes[finding.ID] != reviewtransaction.OutcomeCorroborated ||
		completed.State.State != reviewtransaction.StateCorrectionRequired || !reflect.DeepEqual(completed.State.FixFindingIDs, []string{finding.ID}) {
		t.Fatalf("causal result was not preserved: finding=%#v classification=%#v state=%q outcomes=%#v fixes=%v",
			finding, classification, completed.State.State, view.Outcomes, completed.State.FixFindingIDs)
	}
}

func TestReviewCaptureResultWaitsForMaintenanceBeforePublication(t *testing.T) {
	// Not parallel: opting in writes the user's global mode through t.Setenv,
	// which Go forbids in a test that also calls t.Parallel.
	reviewEnabledHome(t)

	repo, started, store, record := newArtifactReview(t, false)
	input := filepath.Join(t.TempDir(), "result.json")
	if err := os.WriteFile(input, admittedReviewerPayloadForTest(t, repo, record, record.State.SelectedLenses[0], 0), 0o600); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(store.StatePath())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	held, err := reviewtransaction.AcquireReviewMaintenanceExclusive(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"--cwd", repo, "--lineage", started.LineageID, "--target", record.State.InitialSnapshot.Identity, "--lens", record.State.SelectedLenses[0], "--order", "0", "--input", input}
	if err := RunReviewCaptureResult(args, io.Discard); !errors.Is(err, reviewtransaction.ErrAuthorityLockTimeout) {
		t.Fatalf("capture while maintenance held = %v", err)
	}
	after, err := os.ReadFile(store.StatePath())
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("authority changed while capture blocked: %v", err)
	}
	if err := held.Release(); err != nil {
		t.Fatal(err)
	}
	if err := RunReviewCaptureResult(args, io.Discard); err != nil {
		t.Fatalf("capture after maintenance release: %v", err)
	}
}
func TestReviewCaptureResultConcurrentSelectedLenses(t *testing.T) {
	reviewEnabledHome(t)
	repo, started, store, record := newArtifactReview(t, true)
	outputs := make([]string, len(record.State.SelectedLenses))
	errs := make([]error, len(record.State.SelectedLenses))
	var wg sync.WaitGroup
	for order, lens := range record.State.SelectedLenses {
		wg.Add(1)
		go func() {
			defer wg.Done()
			input := filepath.Join(t.TempDir(), fmt.Sprintf("%d.json", order))
			_ = os.WriteFile(input, admittedReviewerPayloadForTest(t, repo, record, lens, order), 0o600)
			var output bytes.Buffer
			errs[order] = RunReviewCaptureResult([]string{"--cwd", repo, "--lineage", started.LineageID, "--target", record.State.InitialSnapshot.Identity, "--lens", lens, "--order", fmt.Sprint(order), "--input", input}, &output)
			outputs[order] = strings.TrimSpace(output.String())
		}()
	}
	wg.Wait()

	terminal, acknowledgements := 0, 0
	for order, output := range outputs {
		if errs[order] != nil {
			t.Errorf("capture %s: %v", record.State.SelectedLenses[order], errs[order])
			continue
		}
		var result struct {
			Schema string                  `json:"schema"`
			State  reviewtransaction.State `json:"state"`
			Lens   string                  `json:"lens"`
			Order  int                     `json:"selected_order"`
		}
		if err := json.Unmarshal([]byte(output), &result); err != nil {
			t.Fatalf("decode capture %s: %v\n%s", record.State.SelectedLenses[order], err, output)
		}
		switch result.Schema {
		case reviewLastEventClosureSchema:
			if result.State != reviewtransaction.StateApproved {
				t.Fatalf("terminal capture %s state = %q, want approved", record.State.SelectedLenses[order], result.State)
			}
			terminal++
		case reviewResultArtifactSchema:
			if result.Lens != record.State.SelectedLenses[order] || result.Order != order {
				t.Fatalf("nonterminal acknowledgement = %#v, want captured lens %q at order %d", result, record.State.SelectedLenses[order], order)
			}
			acknowledgements++
		default:
			t.Fatalf("capture %s returned unexpected schema %q: %s", record.State.SelectedLenses[order], result.Schema, output)
		}
	}
	if terminal != 1 || acknowledgements != len(record.State.SelectedLenses)-1 {
		t.Fatalf("concurrent selected-lens captures = %d terminal + %d acknowledgements, want 1 + %d; errors=%v", terminal, acknowledgements, len(record.State.SelectedLenses)-1, errs)
	}
	assertApprovedCompactAuthorityBurned(t, store, started.LineageID)
}
func newArtifactReview(t *testing.T, high bool) (string, ReviewFacadeStartResult, reviewtransaction.CompactStore, reviewtransaction.CompactRecord) {
	t.Helper()
	return newArtifactReviewWithCandidate(t, high, "", "candidate\n")
}

// newCitableArtifactReview is newArtifactReview for the citations that name a
// line: the reviewed file carries reviewCLIUnchangedFixtureLines, so line 2 and
// line 3 exist in the frozen candidate and the candidate's own diff never
// touches them.
func newCitableArtifactReview(t *testing.T, high bool) (string, ReviewFacadeStartResult, reviewtransaction.CompactStore, reviewtransaction.CompactRecord) {
	t.Helper()
	return newArtifactReviewWithCandidate(t, high, "base\n"+reviewCLIUnchangedFixtureLines, "candidate\n"+reviewCLIUnchangedFixtureLines)
}

// newArtifactReviewWithCandidate builds the artifact-review fixture for one
// reviewed file of the base repository fixture. An empty baseContents leaves
// that file to the candidate, so the candidate adds it.
func newArtifactReviewWithCandidate(t *testing.T, high bool, baseContents, candidateContents string) (string, ReviewFacadeStartResult, reviewtransaction.CompactStore, reviewtransaction.CompactRecord) {
	t.Helper()
	repo := initReviewCLIRepo(t)
	name := "tracked.txt"
	if high {
		name = "service-token.ts"
	}
	if baseContents != "" {
		writeReviewStartCandidate(t, repo, name, baseContents, 0o644)
		runReviewCLIGit(t, repo, "add", "--", name)
		runReviewCLIGit(t, repo, "commit", "-qm", "frozen fixture base")
	}
	writeReviewStartCandidate(t, repo, name, candidateContents, 0o644)
	started := startFacadeReview(t, repo)
	store, _ := reviewtransaction.CompactAuthoritativeStore(context.Background(), repo, started.LineageID)
	record, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	return repo, started, store, record
}

func admittedReviewerPayloadForTest(t *testing.T, repo string, record reviewtransaction.CompactRecord, lens string, order int, evidence ...string) []byte {
	t.Helper()
	result := admittedReviewerResultForTest(t, repo, record, lens, order)
	if len(evidence) == 0 {
		evidence = []string{"inspection: reviewed every frozen candidate path"}
	}
	result.Evidence = evidence
	payload, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	return payload
}

func admittedReviewerResultForTest(t *testing.T, repo string, record reviewtransaction.CompactRecord, lens string, order int) facadeReviewerResult {
	t.Helper()
	frozen, err := (reviewtransaction.SnapshotBuilder{Repo: repo}).FrozenCandidateContext(context.Background(), record.State.InitialSnapshot)
	if err != nil {
		t.Fatal(err)
	}
	subject, err := reviewtransaction.NewArtifactSubject(record.State, record.State.CapturePhaseRevision, frozen, lens, order, "")
	if err != nil {
		t.Fatal(err)
	}
	paths := make([]string, len(frozen.ChangedPathManifest))
	for index, entry := range frozen.ChangedPathManifest {
		paths[index] = entry.Path
	}
	return facadeReviewerResult{
		SubjectHash: subject.SubjectHash,
		Inspection:  reviewtransaction.ArtifactInspection{Status: reviewtransaction.ArtifactInspectionCompleted, Paths: paths},
		Findings:    []facadeFinding{}, Evidence: []string{"inspection: reviewed every frozen candidate path"},
	}
}

// TestReviewCaptureResultUnavailableInspectionStatusIsRefusedIncomplete is
// issue #4256's typed replacement for the removed free-text evidence scan.
// The published reviewer-result schema (reviewerprovider.LensResultSchema)
// pins inspection.status to "completed" or the new "unavailable" enum value,
// and admission (AdmitArtifact) must refuse "unavailable" as incomplete
// through the real non-preflight capture path -- never by scanning evidence
// prose, which the sibling test below proves is now ignored.
func TestReviewCaptureResultUnavailableInspectionStatusIsRefusedIncomplete(t *testing.T) {
	reviewEnabledHome(t)
	repo, started, _, record := newArtifactReview(t, false)
	lens := record.State.SelectedLenses[0]
	result := admittedReviewerResultForTest(t, repo, record, lens, 0)
	result.Inspection = reviewtransaction.ArtifactInspection{
		Status: "unavailable", Paths: []string{},
		Reason: "the immutable inspection command timed out before any path could be read",
	}
	result.Evidence = []string{"inspection unavailable; see inspection.reason"}
	payload, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	input := filepath.Join(t.TempDir(), "unavailable.json")
	if err := os.WriteFile(input, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	err = RunReviewCaptureResult([]string{
		"--cwd", repo, "--lineage", started.LineageID, "--target", record.State.InitialSnapshot.Identity,
		"--lens", lens, "--order", "0", "--input", input,
	}, io.Discard)
	if err == nil {
		t.Fatal("reviewer result declaring inspection.status unavailable was admitted")
	}
	if !strings.Contains(err.Error(), "reviewer artifact admission incomplete") ||
		!strings.Contains(err.Error(), "inspection unavailable") ||
		!strings.Contains(err.Error(), "the immutable inspection command timed out") ||
		!strings.Contains(err.Error(), "gentle-ai review capture-result") {
		t.Fatalf("unavailable-inspection rejection = %v", err)
	}
}

// TestReviewCaptureResultCompletedStatusWithAlarmingEvidenceProseIsAdmitted is
// issue #4256's other half: a reviewer result whose evidence merely contains
// a bare alarm-sounding word ("unavailable") outside the narrow
// read/access-failure phrase family, but whose typed inspection.status is
// "completed", must be admitted through the real non-preflight capture path
// -- admission reads the typed status primarily, never a bare word in
// evidence text. The sibling test below proves the narrow backstop still
// refuses evidence squarely inside that phrase family
// (R4-false-completion-backstop-removed).
func TestReviewCaptureResultCompletedStatusWithAlarmingEvidenceProseIsAdmitted(t *testing.T) {
	reviewEnabledHome(t)
	repo, started, _, record := newArtifactReview(t, false)
	lens := record.State.SelectedLenses[0]
	payload := admittedReviewerPayloadForTest(t, repo, record, lens, 0,
		"the fixture was unavailable in the previous release; nothing else changed, "+
			"and this review inspected the complete frozen candidate scope")
	input := filepath.Join(t.TempDir(), "alarming.json")
	if err := os.WriteFile(input, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if err := RunReviewCaptureResult([]string{
		"--cwd", repo, "--lineage", started.LineageID, "--target", record.State.InitialSnapshot.Identity,
		"--lens", lens, "--order", "0", "--input", input,
	}, &output); err != nil {
		t.Fatalf("completed inspection with alarming evidence prose was refused: %v", err)
	}
	var terminal reviewLastEventClosureResult
	decodeStrictReviewJSON(t, output.Bytes(), &terminal)
	if terminal.Operation != "review/capture-result" || terminal.State != reviewtransaction.StateApproved {
		t.Fatalf("alarming-evidence terminal capture = %#v", terminal)
	}
}

// TestReviewCaptureResultCompletedStatusWithReadFailureEvidenceIsAdmitted is
// issue #4308: a reviewer result whose typed inspection.status is "completed"
// is admitted even when its evidence prose mentions access/permission errors;
// the typed field is the only admission-incomplete signal.
func TestReviewCaptureResultCompletedStatusWithReadFailureEvidenceIsAdmitted(t *testing.T) {
	reviewEnabledHome(t)
	repo, started, _, record := newArtifactReview(t, false)
	lens := record.State.SelectedLenses[0]
	payload := admittedReviewerPayloadForTest(t, repo, record, lens, 0,
		"the revoked role now gets permission denied; base files could not be inspected under the review scope")
	input := filepath.Join(t.TempDir(), "read-failure.json")
	if err := os.WriteFile(input, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RunReviewCaptureResult([]string{
		"--cwd", repo, "--lineage", started.LineageID, "--target", record.State.InitialSnapshot.Identity,
		"--lens", lens, "--order", "0", "--input", input,
	}, io.Discard); err != nil {
		t.Fatalf("completed status with read-failure prose was refused: %v", err)
	}
}

func TestReviewStatusClassifiesCapturedReviewerSlots(t *testing.T) {
	reviewEnabledHome(t)
	tests := []struct {
		name, wantKind, wantReason string
		capture, high              bool
	}{
		{"clean pending", "collect", "reviewer_results_required", false, false},
		{"complete last event requires acknowledgement", "execute", "approved_acknowledgement_required", true, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			repo, started, _, record := newArtifactReview(t, test.high)
			if test.capture {
				input := filepath.Join(t.TempDir(), "result.json")
				if err := os.WriteFile(input, admittedReviewerPayloadForTest(t, repo, record, record.State.SelectedLenses[0], 0), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := RunReviewCaptureResult([]string{"--cwd", repo, "--lineage", started.LineageID, "--target", record.State.InitialSnapshot.Identity, "--lens", record.State.SelectedLenses[0], "--order", "0", "--input", input}, io.Discard); err != nil {
					t.Fatal(err)
				}
			}
			var output bytes.Buffer
			if err := RunReviewStatus([]string{"--cwd", repo, "--lineage", started.LineageID, "--contract", ReviewIntegrationContractV2, "--next-transition"}, &output); err != nil {
				t.Fatal(err)
			}
			var status ReviewTargetStatusResult
			decodeStrictReviewJSON(t, output.Bytes(), &status)
			if status.NextTransition == nil || string(status.NextTransition.Kind) != test.wantKind || status.NextTransition.ReasonCode != test.wantReason {
				t.Fatalf("slot status = %#v", status.NextTransition)
			}
		})
	}
}

func TestCapturedCompactReviewViewUsesAdmittedRolesOverDuplicateProjections(t *testing.T) {
	reviewEnabledHome(t)
	repo, started, store, record := newArtifactReview(t, false)
	input := filepath.Join(t.TempDir(), "result.json")
	if err := os.WriteFile(input, admittedReviewerPayloadForTest(t, repo, record, record.State.SelectedLenses[0], 0), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RunReviewCaptureResult([]string{
		"--cwd", repo, "--lineage", started.LineageID, "--target", record.State.InitialSnapshot.Identity,
		"--lens", record.State.SelectedLenses[0], "--order", "0", "--input", input,
	}, io.Discard); err != nil {
		t.Fatal(err)
	}
	captured, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}

	state := captured.State
	state.State, state.EvidenceHash, state.ApprovedAckToken = reviewtransaction.StateValidating, "", ""
	if err := state.Validate(); err != nil {
		t.Fatalf("admitted capture must remain readable: %v", err)
	}

	view, artifacts, err := capturedCompactReviewView(context.Background(), repo, store.Dir, state, state.CapturePhaseRevision)
	if err != nil {
		t.Fatal(err)
	}
	if len(artifacts) != 1 || len(view.LensResults) != 1 || view.LensResults[0].Evidence[0] != "inspection: reviewed every frozen candidate path" {
		t.Fatalf("captured artifact view must use admitted authority: artifacts=%#v view=%#v", artifacts, view)
	}

	malformed := state
	malformed.AdmittedRoleResults = append([]reviewtransaction.CompactAdmittedRoleResult(nil), state.AdmittedRoleResults...)
	malformed.AdmittedRoleResults[0].Value = json.RawMessage(`{}`)
	malformed.AdmittedRoleResults[0].ArtifactDigest = facadePayloadHash([]byte("{}\n"))
	if err := malformed.Validate(); err == nil {
		t.Fatal("malformed admitted role bytes remained valid active authority")
	}
	if _, _, err := capturedCompactReviewView(context.Background(), repo, store.Dir, malformed, malformed.CapturePhaseRevision); err == nil {
		t.Fatal("malformed admitted role bytes must fail closed")
	}
}

func assertNoAdmittedReviewerResults(t *testing.T, store reviewtransaction.CompactStore) {
	t.Helper()
	after, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(after.State.AdmittedRoleResults) != 0 {
		t.Fatalf("rejected capture consumed canonical role results: %#v", after.State.AdmittedRoleResults)
	}
}

func assertArtifactRevision(t *testing.T, store reviewtransaction.CompactStore, revision string) {
	t.Helper()
	after, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if after.Revision != revision {
		t.Fatal("artifact input failure mutated authority")
	}
}

func TestValidateReviewerResultPayloadEmptyResult(t *testing.T) {
	for _, payload := range [][]byte{
		nil,
		{},
		[]byte("   "),
		[]byte("\n\t\r\n"),
	} {
		err := validateReviewerResultPayload(payload)
		if err == nil {
			t.Fatalf("expected error for empty payload %q, got nil", payload)
		}
		var payloadErr *ReviewerResultPayloadError
		if !errors.As(err, &payloadErr) {
			t.Fatalf("expected ReviewerResultPayloadError, got %T: %v", err, err)
		}
		if payloadErr.Code != "empty_result" {
			t.Fatalf("expected code empty_result, got %q", payloadErr.Code)
		}
	}
}

func TestValidateReviewerResultPayloadNestedEnvelope(t *testing.T) {
	for _, payload := range [][]byte{
		[]byte("<task_result>\n{\"findings\":[]}\n</task_result>"),
		[]byte("some prefix <task_result> content </task_result> suffix"),
		[]byte("</task_result>"),
		[]byte("<task_result>"),
	} {
		err := validateReviewerResultPayload(payload)
		if err == nil {
			t.Fatalf("expected error for nested envelope payload %q, got nil", payload)
		}
		var payloadErr *ReviewerResultPayloadError
		if !errors.As(err, &payloadErr) {
			t.Fatalf("expected ReviewerResultPayloadError, got %T: %v", err, err)
		}
		if payloadErr.Code != "nested_envelope" {
			t.Fatalf("expected code nested_envelope, got %q", payloadErr.Code)
		}
	}
}

func TestValidateReviewerResultPayloadDistinguishesErrorCodes(t *testing.T) {
	// Empty and nested envelope must produce distinct, non-overlapping codes.
	emptyErr := validateReviewerResultPayload([]byte(""))
	nestedErr := validateReviewerResultPayload([]byte("<task_result>{}</task_result>"))
	validErr := validateReviewerResultPayload([]byte(`{"findings":[],"evidence":["ok"]}`))
	validWithTagsErr := validateReviewerResultPayload([]byte(`{"findings":[],"evidence":["<task_result>"]}`))

	if emptyErr == nil || nestedErr == nil {
		t.Fatal("both failure modes must return errors")
	}
	if validErr != nil || validWithTagsErr != nil {
		t.Fatalf("valid payloads must not error, got: %v, %v", validErr, validWithTagsErr)
	}
	var emptyPayloadErr, nestedPayloadErr *ReviewerResultPayloadError
	if !errors.As(emptyErr, &emptyPayloadErr) || !errors.As(nestedErr, &nestedPayloadErr) {
		t.Fatal("both errors must be ReviewerResultPayloadError")
	}
	if emptyPayloadErr.Code == nestedPayloadErr.Code {
		t.Fatalf("error codes must differ: both are %q", emptyPayloadErr.Code)
	}
}

func TestReviewCaptureResultRejectsEmptyPayload(t *testing.T) {
	reviewEnabledHome(t)
	repo, started, _, record := newArtifactReview(t, false)
	input := filepath.Join(t.TempDir(), "result.json")
	validArgs := []string{"--cwd", repo, "--lineage", started.LineageID, "--target",
		record.State.InitialSnapshot.Identity, "--lens", record.State.SelectedLenses[0], "--order", "0", "--input", input}

	for _, payload := range []string{"", "   ", "\n\t"} {
		if err := os.WriteFile(input, []byte(payload), 0o600); err != nil {
			t.Fatal(err)
		}
		err := RunReviewCaptureResult(validArgs, io.Discard)
		if err == nil {
			t.Fatalf("empty payload %q must be rejected", payload)
		}
		if !strings.Contains(err.Error(), "empty_result") && !strings.Contains(err.Error(), "empty") {
			t.Fatalf("expected empty_result in error, got: %v", err)
		}
	}
}

func TestReviewCaptureResultRejectsNestedEnvelope(t *testing.T) {
	reviewEnabledHome(t)
	repo, started, _, record := newArtifactReview(t, false)
	input := filepath.Join(t.TempDir(), "result.json")
	validArgs := []string{"--cwd", repo, "--lineage", started.LineageID, "--target",
		record.State.InitialSnapshot.Identity, "--lens", record.State.SelectedLenses[0], "--order", "0", "--input", input}

	payload := "<task_result>\n{\"findings\":[],\"evidence\":[\"checked\"]}\n</task_result>"
	if err := os.WriteFile(input, []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	err := RunReviewCaptureResult(validArgs, io.Discard)
	if err == nil {
		t.Fatal("nested envelope payload must be rejected")
	}
	if !strings.Contains(err.Error(), "nested_envelope") && !strings.Contains(err.Error(), "envelope") {
		t.Fatalf("expected nested_envelope in error, got: %v", err)
	}
}
