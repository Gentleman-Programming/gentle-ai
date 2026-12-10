package reviewtransaction

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const ArtifactAdmissionSchema = "gentle-ai.review-artifact-admission/v1"

type ArtifactAdmissionDecision string

const (
	ArtifactAdmissionCompleted       ArtifactAdmissionDecision = "completed"
	ArtifactAdmissionIncomplete      ArtifactAdmissionDecision = "incomplete"
	ArtifactAdmissionAmbiguous       ArtifactAdmissionDecision = "ambiguous"
	ArtifactAdmissionOutOfScope      ArtifactAdmissionDecision = "out_of_scope"
	ArtifactAdmissionBindingMismatch ArtifactAdmissionDecision = "binding_mismatch"
)

type ArtifactInspectionStatus string

const (
	ArtifactInspectionCompleted ArtifactInspectionStatus = "completed"
	// ArtifactInspectionUnavailable is issue #4256's typed replacement for the
	// removed free-text evidence scan: the published reviewer-result schema
	// (reviewerprovider.LensResultSchema) pins inspection.status to the
	// constant "completed" alone, and the reviewer prompt
	// (internal/cli/review_lens_context.go's reviewLensContextInstructionText)
	// told a reviewer that could not inspect the candidate to say so only in
	// evidence prose -- which was the one signal the removed scan read. This
	// value gives that case a typed status instead: a reviewer that could not
	// inspect the candidate sets inspection.status to "unavailable" with a
	// non-empty inspection.reason. Admission (below) treats this field as
	// the primary completeness signal; a narrow evidence-text backstop is
	// kept as defense in depth for a reviewer that reports an access
	// failure in prose while leaving the status at "completed".
	ArtifactInspectionUnavailable ArtifactInspectionStatus = "unavailable"
)

// ArtifactInspection is the reviewer's structured assertion that every path
// in the immutable manifest was actually inspected. Reason is required and
// non-empty only when Status is ArtifactInspectionUnavailable; it is the
// reviewer's own account of why the candidate could not be inspected.
type ArtifactInspection struct {
	Status ArtifactInspectionStatus `json:"status"`
	Paths  []string                 `json:"paths"`
	Reason string                   `json:"reason,omitempty"`
}

// ValidationInspectionStatus is the targeted validator's typed counterpart to
// ArtifactInspectionStatus (issue #4266): the validator's own claim about
// whether it read the frozen candidate trees before producing a check's
// verdict.
type ValidationInspectionStatus string

const (
	// ValidationInspectionCompleted marks a check whose verdict was produced
	// after the validator actually read the frozen candidate trees.
	ValidationInspectionCompleted ValidationInspectionStatus = "completed"
	// ValidationInspectionUnavailable marks a check that produced no verdict
	// because the validator could not read the frozen candidate trees. Reason
	// is required whenever Status is this value.
	ValidationInspectionUnavailable ValidationInspectionStatus = "unavailable"
)

// ValidationInspection is the targeted validator's structured assertion about
// whether it inspected the frozen candidate trees before producing a check's
// verdict, mirroring the reviewer's ArtifactInspection contract added for
// issue #4256. Unlike the reviewer, a validator has no changed-path manifest
// to prove complete coverage against, so its only claim is whether inspection
// happened at all, plus a required Reason when it did not.
//
// When present, admission trusts this field exclusively and never scans
// Evidence (issue #4266). See ValidationCheckInconclusive for the narrow
// evidence-scan fallback that applies only when Inspection is absent.
type ValidationInspection struct {
	Status ValidationInspectionStatus `json:"status"`
	Reason string                     `json:"reason,omitempty"`
}

// ValidationCheckInconclusive decides whether a targeted-validator check
// produced no verdict. A check carrying ValidationInspection is judged by
// that field alone: "completed" is conclusive, "unavailable" is inconclusive,
// and any other value is a schema violation -- returned as an error rather
// than silently treated as completed, so an unrecognized status never fails
// open. A check that omits Inspection entirely predates the typed field:
// trusting the absent default unconditionally would admit a legacy validator
// that still reports in free text that it could not read the frozen trees as
// a genuine verdict, so this narrow legacy case scans Evidence instead.
func ValidationCheckInconclusive(inspection *ValidationInspection, evidence []string) (bool, error) {
	if inspection != nil {
		switch inspection.Status {
		case ValidationInspectionCompleted:
			return false, nil
		case ValidationInspectionUnavailable:
			return true, nil
		default:
			return false, fmt.Errorf("targeted validator inspection.status %q is invalid; the only admitted values are %q and %q; rerun gentle-ai review capture-validation --execute=true with a corrected result", inspection.Status, ValidationInspectionCompleted, ValidationInspectionUnavailable)
		}
	}
	for _, line := range evidence {
		if evidenceReportsUnavailableInspection(line) {
			return true, nil
		}
	}
	return false, nil
}

// ArtifactAdmissionCausalDowngrade names one severe finding whose self-claimed
// candidate-causal disposition (introduced/behavior-activated/worsened) could
// not be proven by repository-derived changed-line evidence. Admission
// downgrades exactly this finding to CausalUnknown -- the same disposition
// CompactReviewView's replay already assigns an unverified claim -- and
// admits the rest of the artifact, instead of rejecting the whole result for
// one borderline finding.
type ArtifactAdmissionCausalDowngrade struct {
	FindingID string `json:"finding_id"`
	Reason    string `json:"reason"`
}

// ArtifactAdmission records the provider's decision and exact raw/canonical
// payload identities. Only completed records are reviewer results.
type ArtifactAdmission struct {
	Schema                    string                             `json:"schema"`
	Decision                  ArtifactAdmissionDecision          `json:"decision"`
	SubjectHash               string                             `json:"subject_hash"`
	RawSHA256                 string                             `json:"raw_sha256"`
	CanonicalSHA256           string                             `json:"canonical_sha256"`
	ResultHash                string                             `json:"result_hash,omitempty"`
	CandidateCausalFindingIDs []string                           `json:"candidate_causal_finding_ids"`
	DowngradedCausalFindings  []ArtifactAdmissionCausalDowngrade `json:"downgraded_causal_findings,omitempty"`
	Diagnostic                string                             `json:"diagnostic,omitempty"`
}

// EvidenceDerivationStatus reports whether CandidateCausalFindingIDs was
// computed from a complete repository-derived changed-line signal for every
// self-claimed candidate-causal finding it covers, or whether that derivation
// degraded for at least one of them (binary content, an untraceable rename,
// or another condition the changed-line derivation could not resolve). A
// request that never sets this field defaults to EvidenceDerivationComplete,
// matching every caller that replays an already-admitted result rather than
// freshly deriving evidence -- the degraded case can only have been produced
// by a fresh derivation that already gated it before the replay was ever
// persisted.
type EvidenceDerivationStatus string

const (
	EvidenceDerivationComplete EvidenceDerivationStatus = "complete"
	EvidenceDerivationDegraded EvidenceDerivationStatus = "degraded"
)

type ArtifactAdmissionRequest struct {
	ExpectedSubject      ArtifactSubject
	FrozenContext        FrozenCandidateContext
	CanonicalSubjectHash string
	Inspection           ArtifactInspection
	Result               LensResult
	// CandidateCausalFindingIDs is the canonical set whose claimed candidate
	// causality the provider verified against repository-derived changed-line
	// evidence before admission.
	CandidateCausalFindingIDs []string
	// EvidenceDerivation and EvidenceDerivationReason report the quality of
	// the changed-line derivation behind CandidateCausalFindingIDs. When
	// EvidenceDerivationDegraded, AdmitArtifact refuses to downgrade any
	// unverified self-claimed finding to CausalUnknown -- a degraded
	// derivation cannot distinguish "proven not caused by the candidate" from
	// "no dependable signal could be derived", and downgrading on that
	// ambiguity would silently neutralize a real blocker.
	EvidenceDerivation       EvidenceDerivationStatus
	EvidenceDerivationReason string
	RawPayload               []byte
	CanonicalPayload         []byte
}

// ArtifactAdmissionError exposes the stable native decision without requiring
// callers to parse diagnostic prose.
type ArtifactAdmissionError struct {
	Admission  ArtifactAdmission
	Diagnostic *ArtifactAdmissionDiagnostic
	cause      error
}

func (err *ArtifactAdmissionError) Error() string {
	message := fmt.Sprintf("reviewer artifact admission %s: %s", err.Admission.Decision, err.Admission.Diagnostic)
	if err.Diagnostic != nil {
		encoded, _ := json.Marshal(err.Diagnostic)
		message += "; admission_diagnostic=" + string(encoded)
	}
	return message
}

func (err *ArtifactAdmissionError) Unwrap() error { return err.cause }

// ArtifactAdmissionDiagnostic contains bounded, non-sensitive recovery fields.
type ArtifactAdmissionDiagnostic struct {
	Code             string `json:"code"`
	FindingID        string `json:"finding_id,omitempty"`
	Location         string `json:"location,omitempty"`
	Reason           string `json:"reason"`
	MissingPathCount int    `json:"missing_path_count,omitempty"`
	ForeignPathCount int    `json:"foreign_path_count,omitempty"`
}

func safeAdmissionLocation(code, value, reason string) string {
	value = strings.TrimSpace(value)
	if len(value) > 256 || !utf8.ValidString(value) || strings.IndexFunc(value, unicode.IsControl) >= 0 || strings.Count(value, ":") != 1 {
		return ""
	}
	separator := strings.IndexByte(value, ':')
	logicalPath, suffix := value[:separator], value[separator+1:]
	if _, err := normalizeLogicalPath(logicalPath); err != nil {
		return ""
	}
	if !artifactAdmissionLocationSuffix.MatchString(suffix) {
		return ""
	}
	_, locationErr := parseFindingLocation(value)
	if code == "candidate_causality_unproven" {
		if reason != "line_not_changed_by_candidate" || locationErr != nil {
			return ""
		}
		return value
	}
	if code == "proof_path_out_of_scope" {
		// The offending citation names an unknown repository path, so the token
		// itself must still parse as a clean path:line shape before it may be
		// echoed; malformed tokens (absolute paths, traversal, punctuation) stay
		// scrubbed and are named only by the generic reason.
		if (reason != "unknown_or_malformed_repository_path" && reason != artifactAmbiguousCitationReason) || locationErr != nil {
			return ""
		}
		return value
	}
	var typedLocationErr *FindingLocationError
	if code != "invalid_finding_location" || !errors.As(locationErr, &typedLocationErr) ||
		typedLocationErr == nil || reason != string(typedLocationErr.Reason) {
		return ""
	}
	return value
}

// InspectionCoverageError gives advisory and direct callers scrubbed coverage counts.
type InspectionCoverageError struct {
	MissingPathCount int
	ForeignPathCount int
}

func (err *InspectionCoverageError) reason() string {
	switch {
	case err.MissingPathCount > 0 && err.ForeignPathCount > 0:
		return "missing_and_foreign_inspection_paths"
	case err.MissingPathCount > 0:
		return "missing_frozen_manifest_paths"
	default:
		return "foreign_inspection_paths"
	}
}

func (err *InspectionCoverageError) Error() string {
	count := err.ForeignPathCount
	if err.MissingPathCount > 0 {
		count = err.MissingPathCount
	}
	return fmt.Sprintf("reviewer inspection coverage: %s=%d", err.reason(), count)
}

func inspectionCoverageDiagnostic(coverage *InspectionCoverageError) *ArtifactAdmissionDiagnostic {
	return &ArtifactAdmissionDiagnostic{
		Code:             "inspection_coverage",
		Reason:           coverage.reason(),
		MissingPathCount: coverage.MissingPathCount,
		ForeignPathCount: coverage.ForeignPathCount,
	}
}

func validateCompleteInspectionCoverage(paths []string, manifest []ChangedPathManifestEntry) (*InspectionCoverageError, error) {
	inspected, err := canonicalPaths(paths)
	if err != nil {
		return nil, err
	}
	wantPaths := make([]string, len(manifest))
	for index, entry := range manifest {
		wantPaths[index] = entry.Path
	}
	want, err := canonicalPaths(wantPaths)
	if err != nil {
		return nil, errors.New("frozen changed-path manifest is not canonical") // refusal:by-design world-action: a frozen manifest that does not canonicalize cannot safely bind reviewer coverage
	}
	wantSet := make(map[string]struct{}, len(want))
	for _, path := range want {
		wantSet[path] = struct{}{}
	}
	coverage := &InspectionCoverageError{}
	for _, path := range inspected {
		if _, ok := wantSet[path]; !ok {
			coverage.ForeignPathCount++
		}
	}
	inspectedSet := make(map[string]struct{}, len(inspected))
	for _, path := range inspected {
		inspectedSet[path] = struct{}{}
	}
	for _, path := range want {
		if _, ok := inspectedSet[path]; !ok {
			coverage.MissingPathCount++
		}
	}
	if coverage.MissingPathCount == 0 && coverage.ForeignPathCount == 0 {
		return nil, nil
	}
	return coverage, coverage
}

func findingAdmissionDiagnostic(code, findingID, location, reason string) *ArtifactAdmissionDiagnostic {
	findingID = strings.TrimSpace(findingID)
	if len(findingID) > 128 || !artifactFindingID.MatchString(findingID) {
		findingID = ""
	}
	return &ArtifactAdmissionDiagnostic{
		Code: code, FindingID: findingID, Location: safeAdmissionLocation(code, location, reason), Reason: reason,
	}
}

// NewArtifactLocationAdmissionError preserves a typed location cause while
// exposing the stable admission decision and bounded recovery details.
func NewArtifactLocationAdmissionError(findingID, location string, cause error) error {
	var locationErr *FindingLocationError
	reason := "invalid_location"
	if errors.As(cause, &locationErr) {
		reason = string(locationErr.Reason)
	}
	admission := ArtifactAdmission{Decision: ArtifactAdmissionOutOfScope, Diagnostic: "reviewer finding location is invalid"}
	return &ArtifactAdmissionError{
		Admission:  admission,
		Diagnostic: findingAdmissionDiagnostic("invalid_finding_location", findingID, location, reason),
		cause:      cause,
	}
}

// Validate checks admission is a self-consistent completed binding for
// subject. canonicalPayload is the exact bytes the caller stores or intends
// to store as the admitted result's envelope Result (see
// CanonicalReviewerResultPayload) -- it is only compared against
// CanonicalSHA256 when DowngradedCausalFindings is non-empty, since that is
// the one case where CanonicalSHA256 is derived from a rewritten (not
// caller-submitted) canonical form and a caller-local re-serialization could
// silently drift from what AdmitArtifact actually hashed.
func (admission ArtifactAdmission) Validate(subject ArtifactSubject, canonicalPayload []byte) error {
	if admission.Schema != ArtifactAdmissionSchema || admission.Decision != ArtifactAdmissionCompleted ||
		admission.SubjectHash != subject.SubjectHash || !validSHA256(admission.RawSHA256) ||
		!validSHA256(admission.CanonicalSHA256) || !validSHA256(admission.ResultHash) ||
		admission.CandidateCausalFindingIDs == nil || strings.TrimSpace(admission.Diagnostic) != "" {
		return errors.New("artifact admission is not a completed binding")
	}
	ids, err := canonicalStrings(admission.CandidateCausalFindingIDs, "candidate-causal finding id")
	if err != nil || !equalStrings(ids, admission.CandidateCausalFindingIDs) {
		return errors.New("artifact admission candidate-causal finding IDs are not canonical")
	}
	for _, id := range ids {
		if !artifactFindingID.MatchString(id) {
			return errors.New("artifact admission candidate-causal finding ID is invalid")
		}
	}
	downgradedIDs := make([]string, len(admission.DowngradedCausalFindings))
	for index, downgrade := range admission.DowngradedCausalFindings {
		if !artifactFindingID.MatchString(downgrade.FindingID) || downgrade.Reason != "unverified_location" || stringIndex(ids, downgrade.FindingID) >= 0 {
			return errors.New("artifact admission downgraded causal finding is invalid") // refusal:by-design world-action: only AdmitArtifact constructs this record, so a malformed entry is a provider code defect no operator command can repair
		}
		downgradedIDs[index] = downgrade.FindingID
	}
	canonicalDowngradedIDs, err := canonicalStrings(downgradedIDs, "downgraded causal finding id")
	if err != nil || !equalStrings(canonicalDowngradedIDs, downgradedIDs) {
		return errors.New("artifact admission downgraded causal finding IDs are not canonical") // refusal:by-design world-action: only AdmitArtifact constructs this record, so non-canonical IDs are a provider code defect no operator command can repair
	}
	if len(admission.DowngradedCausalFindings) > 0 && admission.CanonicalSHA256 != payloadSHA256(canonicalPayload) {
		return errors.New("artifact admission canonical digest does not match the downgraded canonical payload") // refusal:by-design world-action: only AdmitArtifact and its exact stored bytes can satisfy this; a mismatch requires storage inspection, not an operator command
	}
	return ValidateArtifactSubject(subject)
}

// Rejected admission does not consume the immutable lens slot.
const artifactRecaptureContinuation = "the rejected admission did not consume the lens slot, " +
	"so re-run the lens and invoke gentle-ai review capture-result again on the same lineage"

// AdmitArtifact performs the single provider-owned admission decision. It
// validates the canonical result's subject, completed full-manifest
// inspection, result shape, and candidate scope.
func AdmitArtifact(ctx context.Context, request ArtifactAdmissionRequest) (LensResult, ArtifactAdmission, error) {
	admission := ArtifactAdmission{
		Schema: ArtifactAdmissionSchema, SubjectHash: request.ExpectedSubject.SubjectHash,
		RawSHA256: payloadSHA256(request.RawPayload), CanonicalSHA256: payloadSHA256(request.CanonicalPayload),
	}
	fail := func(decision ArtifactAdmissionDecision, diagnostic string) (LensResult, ArtifactAdmission, error) {
		admission.Decision, admission.Diagnostic = decision, diagnostic
		return LensResult{}, admission, &ArtifactAdmissionError{Admission: admission}
	}
	failFinding := func(decision ArtifactAdmissionDecision, diagnostic string, detail *ArtifactAdmissionDiagnostic, cause error) (LensResult, ArtifactAdmission, error) {
		admission.Decision, admission.Diagnostic = decision, diagnostic
		return LensResult{}, admission, &ArtifactAdmissionError{Admission: admission, Diagnostic: detail, cause: cause}
	}
	if err := ValidateArtifactSubject(request.ExpectedSubject); err != nil {
		return fail(ArtifactAdmissionBindingMismatch, err.Error())
	}
	if len(request.RawPayload) == 0 || len(request.CanonicalPayload) == 0 {
		return fail(ArtifactAdmissionIncomplete, "raw and canonical reviewer payloads are required")
	}
	// At capture this is provider-owned; readback supplies the stored
	// canonical result's hash so corrupt envelopes are still rejected.
	if request.CanonicalSubjectHash == "" {
		return fail(ArtifactAdmissionIncomplete, "canonical reviewer result omitted the provider-owned artifact subject")
	}
	if request.CanonicalSubjectHash != request.ExpectedSubject.SubjectHash {
		return fail(ArtifactAdmissionBindingMismatch, "canonical reviewer result carries a different artifact subject: expected "+request.ExpectedSubject.SubjectHash)
	}
	// Bind the candidate the way the negotiated subject schema binds it.
	// ValidateArtifactSubject above already rejected every other schema, and it
	// enforces the two shapes as mutually exclusive: a v1 subject carries a
	// candidate diff digest and blank trees, a v2 subject carries trees and no
	// digest. Comparing trees unconditionally therefore failed EVERY v1 capture,
	// because NewLegacyArtifactSubject blanks those fields on purpose to keep the
	// published v1 preimage stable. The rejection lands before any store append,
	// so the lens slot was never consumed and the collect loop re-offered the
	// same slot until it gave up.
	switch request.ExpectedSubject.Schema {
	case ArtifactSubjectSchemaV1:
		if request.FrozenContext.LegacyCandidateDiff == nil ||
			request.FrozenContext.LegacyCandidateDiff.SHA256 != request.ExpectedSubject.CandidateDiffSHA256 {
			return fail(ArtifactAdmissionBindingMismatch, "frozen candidate diff does not match the artifact subject")
		}
	default:
		if request.FrozenContext.BaseTree != request.ExpectedSubject.BaseTree ||
			request.FrozenContext.CandidateTree != request.ExpectedSubject.CandidateTree {
			return fail(ArtifactAdmissionBindingMismatch, "frozen candidate trees do not match the artifact subject")
		}
	}
	manifestDigest, err := ChangedPathManifestDigest(request.FrozenContext.ChangedPathManifest)
	if err != nil || manifestDigest != request.ExpectedSubject.ChangedPathManifestSHA256 {
		return fail(ArtifactAdmissionBindingMismatch, "frozen changed-path manifest does not match the artifact subject")
	}
	wantPaths := make([]string, len(request.FrozenContext.ChangedPathManifest))
	for index, entry := range request.FrozenContext.ChangedPathManifest {
		wantPaths[index] = entry.Path
	}
	if request.Inspection.Status == ArtifactInspectionUnavailable {
		reason := strings.TrimSpace(request.Inspection.Reason)
		if reason == "" {
			reason = "no reason given"
		}
		return fail(ArtifactAdmissionIncomplete, "reviewer declared inspection unavailable: "+reason+"; "+artifactRecaptureContinuation)
	}
	if request.Inspection.Status != ArtifactInspectionCompleted {
		return fail(ArtifactAdmissionIncomplete, "reviewer did not report completed candidate inspection")
	}
	coverage, coverageErr := validateCompleteInspectionCoverage(request.Inspection.Paths, request.FrozenContext.ChangedPathManifest)
	if coverageErr != nil {
		if coverage == nil {
			return fail(ArtifactAdmissionOutOfScope, "reviewer inspection paths are not canonical candidate paths")
		}
		decision := ArtifactAdmissionIncomplete
		diagnostic := "reviewer inspection did not cover the complete frozen path manifest"
		if coverage.ForeignPathCount > 0 {
			decision = ArtifactAdmissionOutOfScope
			diagnostic = "reviewer inspection includes paths outside the frozen candidate"
		}
		return failFinding(decision, diagnostic, inspectionCoverageDiagnostic(coverage), coverageErr)
	}
	canonical, err := canonicalReviewerResult(request.Result, request.ExpectedSubject.Lens)
	if err != nil {
		var shapeErr *reviewerResultShapeError
		if errors.As(err, &shapeErr) {
			return fail(shapeErr.decision, shapeErr.message)
		}
		return fail(ArtifactAdmissionIncomplete, err.Error())
	}
	repository, cleanup, err := newFrozenRepositoryPathLookup(ctx, request.FrozenContext)
	if err != nil {
		return fail(ArtifactAdmissionBindingMismatch, "frozen repository path lookup is unavailable")
	}
	defer cleanup()
	resolveBasename := candidateBasenameResolver(request.FrozenContext.ChangedPathManifest)
	seenFindingIDs := make(map[string]struct{}, len(canonical.Findings))
	wantCandidateCausalIDs := make([]string, 0)
	// Evidence is free-form prose, not a citation: it is never adjudicated
	// against the frozen changed-path manifest (#5624). A reviewer quoting the
	// value under review -- "binds to 127.0.0.1:8000", "reverse_proxy
	// api.example.test:8000" -- is describing the candidate, and the path:line
	// grammar cannot tell a host:port from a file:line without refusing the
	// sentence that names what the candidate actually does. The fields that do
	// carry path semantics (finding.location and proof_refs) are still
	// adjudicated below, because those claim the reviewer read a file.
	// Issues #4256/#4266/#4308: inspection completeness is decided only by the
	// typed inspection.status checked above (a missing or non-"completed" value
	// is already refused), never by scanning evidence prose; honest completed
	// reviews may legitimately quote "permission denied" or "could not be
	// inspected" about files outside the manifest. The remaining defense
	// against a false "completed" is that typed field plus the inspection
	// coverage check of the frozen manifest paths.
	for _, finding := range canonical.Findings {
		if _, duplicate := seenFindingIDs[finding.ID]; duplicate {
			return fail(ArtifactAdmissionAmbiguous, "reviewer result repeats a finding ID")
		}
		seenFindingIDs[finding.ID] = struct{}{}
		location, locationErr := parseFindingLocation(finding.Location)
		if locationErr != nil {
			var typedLocationErr *FindingLocationError
			reason := "invalid_location"
			if errors.As(locationErr, &typedLocationErr) && typedLocationErr != nil {
				reason = string(typedLocationErr.Reason)
			}
			return failFinding(ArtifactAdmissionOutOfScope, "reviewer finding location is invalid",
				findingAdmissionDiagnostic("invalid_finding_location", finding.ID, finding.Location, reason), locationErr)
		}
		if stringIndex(wantPaths, location.Path) < 0 {
			// The same citation shape reaches a finding's own location, and
			// resolving it in proofs but not here would refuse the exact
			// artifact the rest of this admission just accepted.
			resolved, unique, resolveErr := resolveBasename(location.Path)
			if resolveErr != nil {
				return fail(ArtifactAdmissionBindingMismatch, "frozen repository path lookup failed")
			}
			if !unique || stringIndex(wantPaths, resolved) < 0 {
				return fail(ArtifactAdmissionOutOfScope, "reviewer finding location is outside the frozen candidate")
			}
			// The citation is left as the reviewer wrote it. Normalizing it here
			// would rewrite the reviewer's own text for no consumer: nothing
			// downstream reads this location, and an unobserved rewrite is a
			// claim no test can hold.
		}
		for _, proof := range finding.ProofRefs {
			reason, offender, lookupErr := referenceRefusal(proof, repository.contains, resolveBasename, repository.containsSpaced, repository.lineCount)
			if lookupErr != nil {
				return fail(ArtifactAdmissionBindingMismatch, "frozen repository path lookup failed")
			}
			if reason != "" {
				detail := findingAdmissionDiagnostic("proof_path_out_of_scope", finding.ID, offender, reason)
				message := "reviewer proof references a path outside the frozen repository"
				if reason == artifactAmbiguousCitationReason {
					message = "reviewer proof cites an unquoted path that can start at more than one word; quote the whole citation with its line number"
				}
				return failFinding(ArtifactAdmissionOutOfScope, message, detail, outOfScopeCitationCause(detail.Location, reason))
			}
		}
		if !isSevereSeverity(finding.Severity) {
			continue
		}
		switch finding.CausalDisposition {
		case CausalIntroduced, CausalBehaviorActivated, CausalWorsened:
			wantCandidateCausalIDs = append(wantCandidateCausalIDs, finding.ID)
		}
	}
	wantCandidateCausalIDs, wantErr := canonicalStrings(wantCandidateCausalIDs, "candidate-causal finding id")
	if wantErr != nil {
		return fail(ArtifactAdmissionIncomplete, wantErr.Error())
	}
	verifiedIDs, err := canonicalStrings(request.CandidateCausalFindingIDs, "candidate-causal finding id")
	if err != nil {
		return fail(ArtifactAdmissionIncomplete, err.Error())
	}
	// Both sides are canonicalized before comparing: a submission that names
	// the same candidate-causal findings in a different order or with
	// non-canonical formatting must still admit, since admission persists the
	// canonical form below rather than the caller's raw bytes.
	//
	// verifiedIDs is only ever computed (review_artifact.go's
	// verifiedCandidateCausalFindingIDs) from findings that already self-claim
	// candidate causality, so it can never legitimately name an ID outside
	// wantCandidateCausalIDs. A caller that names one anyway disagrees with the
	// canonical findings about which findings even exist -- a structural
	// defect distinct from an unproven claim on a real finding -- and still
	// rejects the whole artifact.
	for _, id := range verifiedIDs {
		if stringIndex(wantCandidateCausalIDs, id) < 0 {
			return failFinding(ArtifactAdmissionOutOfScope,
				"verified candidate-causal finding IDs are not a subset of the reviewer's self-claimed candidate-causal findings",
				findingAdmissionDiagnostic("candidate_causality_unclaimed_id", id, "", "id_not_self_claimed_by_finding"), nil)
		}
	}
	// A self-claimed candidate-causal finding the caller could not verify
	// against repository-derived changed-line evidence is downgraded to
	// CausalUnknown here -- the disposition CompactReviewView's replay already
	// assigns an unverified claim (compact.go) -- rather than rejecting the
	// whole artifact for one borderline finding (#1757, #2782). The finding
	// still admits with every other finding; its outcome becomes the
	// non-blocking inconclusive follow-up path; and it can never become a
	// correction target, since ValidateCorrectionPlanRequest only accepts a
	// CausalIntroduced, CausalBehaviorActivated, or CausalWorsened
	// disposition.
	downgraded := make([]ArtifactAdmissionCausalDowngrade, 0, len(wantCandidateCausalIDs))
	downgradedIDs := make(map[string]bool, len(wantCandidateCausalIDs))
	for _, id := range wantCandidateCausalIDs {
		if stringIndex(verifiedIDs, id) < 0 {
			downgraded = append(downgraded, ArtifactAdmissionCausalDowngrade{FindingID: id, Reason: "unverified_location"})
			downgradedIDs[id] = true
		}
	}
	if len(downgraded) > 0 && request.EvidenceDerivation == EvidenceDerivationDegraded {
		// A degraded changed-line derivation cannot tell "this finding is
		// proven not caused by the candidate" from "no dependable signal could
		// be derived at all" (binary content, an untraceable rename, or
		// another gap named in the reason). Downgrading on that ambiguity
		// would silently neutralize a real blocker the exact same way the
		// old whole-artifact hard-reject did for a genuinely unproven claim --
		// so this keeps the whole-artifact rejection instead of downgrading.
		reason := strings.TrimSpace(request.EvidenceDerivationReason)
		if reason == "" {
			reason = "repository-derived changed-line evidence could not be fully resolved for this candidate"
		}
		return failFinding(ArtifactAdmissionOutOfScope,
			"candidate-causal findings cannot be downgraded because their changed-line evidence derivation is degraded: "+reason+"; "+artifactRecaptureContinuation,
			findingAdmissionDiagnostic("candidate_causality_evidence_degraded", downgraded[0].FindingID, "", "evidence_derivation_degraded"), nil)
	}
	if len(downgraded) > 0 {
		// canonical.Findings is a freshly built slice of value copies (see
		// canonicalLensResult), so rewriting a disposition here never aliases
		// the caller's original request.Result.Findings. The rewrite happens
		// before canonical.ResultHash and CanonicalSHA256 are (re)derived, so
		// the hashes -- and every persisted artifact keyed off them -- reflect
		// the downgraded disposition instead of the reviewer's unproven
		// self-claim.
		for index := range canonical.Findings {
			if downgradedIDs[canonical.Findings[index].ID] {
				canonical.Findings[index].CausalDisposition = CausalUnknown
			}
		}
		canonical.ResultHash = LensResultHash(canonical)
		canonicalPayload, payloadErr := CanonicalReviewerResultPayload(request.CanonicalSubjectHash, request.Inspection, canonical)
		if payloadErr != nil {
			return fail(ArtifactAdmissionIncomplete, payloadErr.Error())
		}
		admission.CanonicalSHA256 = payloadSHA256(canonicalPayload)
	}
	admission.Decision, admission.ResultHash = ArtifactAdmissionCompleted, canonical.ResultHash
	admission.CandidateCausalFindingIDs = verifiedIDs
	if len(downgraded) > 0 {
		admission.DowngradedCausalFindings = downgraded
	}
	return canonical, admission, nil
}

func payloadSHA256(payload []byte) string {
	sum := sha256.Sum256(payload)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// CanonicalReviewerResultPayload deterministically serializes one admitted
// reviewer result into the exact envelope-payload bytes (including the
// trailing newline) whose SHA-256 becomes an ArtifactAdmission's
// CanonicalSHA256. AdmitArtifact calls this to derive CanonicalSHA256 from
// the findings it actually admits -- including any it just rewrote to
// CausalUnknown -- and every consumer that needs to persist or re-verify that
// same payload (the compact store's capture path, Validate's own
// re-derivation) calls this identical function, so the bytes a constructor
// hashes and the bytes a caller persists can never independently drift.
func CanonicalReviewerResultPayload(subjectHash string, inspection ArtifactInspection, result LensResult) ([]byte, error) {
	paths, err := canonicalPaths(inspection.Paths)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(compactProviderReviewerResult{
		SubjectHash: subjectHash,
		Inspection:  ArtifactInspection{Status: inspection.Status, Paths: paths},
		Lens:        result.Lens, Findings: result.Findings, Evidence: result.Evidence,
	})
	if err != nil {
		return nil, err
	}
	return append(payload, '\n'), nil
}

// ExtractBoundedSingleJSONObject accepts transport prose around exactly one
// unambiguous JSON object. A leading tagged prose block may leave prose braces
// open, but the bytes after that block must be one whole object. Multiple
// objects, an unterminated object, or a payload outside the caller's bound
// fail closed with a classified decision.
func ExtractBoundedSingleJSONObject(payload []byte, limit int) ([]byte, ArtifactAdmissionDecision, error) {
	if limit <= 0 || len(payload) == 0 || len(payload) > limit {
		return nil, ArtifactAdmissionIncomplete, errors.New("reviewer payload is empty or exceeds the native bound")
	}
	type candidate struct{ start, end int }
	candidates := []candidate{}
	start, depth := -1, 0
	inString, escaped := false, false
	// The census below is what a truncated payload reports (issue #2791): a
	// bare "no complete object" could not say whether an array, a nested
	// object, or the whole payload was left open, nor where the scan stopped.
	var census jsonStructuralCensus
	for index, value := range payload {
		if depth == 0 {
			if value == '{' {
				start, depth, inString, escaped = index, 1, false, false
				census.count(index, &census.objectsOpened)
			}
			continue
		}
		if inString {
			if escaped {
				escaped = false
				continue
			}
			switch value {
			case '\\':
				escaped = true
			case '"':
				inString = false
			}
			continue
		}
		switch value {
		case '"':
			inString = true
		case '[':
			census.count(index, &census.arraysOpened)
		case ']':
			census.count(index, &census.arraysClosed)
		case '{':
			depth++
			census.count(index, &census.objectsOpened)
		case '}':
			depth--
			census.count(index, &census.objectsClosed)
			if depth == 0 {
				var object map[string]json.RawMessage
				fragment := bytes.TrimSpace(payload[start : index+1])
				if json.Unmarshal(fragment, &object) == nil && object != nil {
					candidates = append(candidates, candidate{start: start, end: index + 1})
				}
				start = -1
			}
		}
	}
	if depth != 0 && len(candidates) == 0 {
		if result := objectAfterTaggedProse(payload, start); result != nil {
			return bytes.Clone(result), ArtifactAdmissionCompleted, nil
		}
	}
	if depth != 0 || len(candidates) == 0 {
		return nil, ArtifactAdmissionIncomplete, fmt.Errorf("reviewer payload contains no complete JSON object: %s", census.describe(len(payload))) // refusal:by-design operator-knowledge: only the reviewer runtime can return one complete JSON object; the census names what it left open
	}
	if len(candidates) != 1 {
		return nil, ArtifactAdmissionAmbiguous, errors.New("reviewer payload contains multiple JSON objects")
	}
	match := candidates[0]
	return append([]byte(nil), bytes.TrimSpace(payload[match.start:match.end])...), ArtifactAdmissionCompleted, nil
}

// objectAfterTaggedProse handles #4873 without trying interior brace positions.
// The unmatched opener must be inside the leading prose block; a malformed
// JSON wrapper after that block must not lend its nested result to admission.
func objectAfterTaggedProse(payload []byte, openBrace int) []byte {
	trimmed := bytes.TrimLeft(payload, " \t\r\n")
	if len(trimmed) == 0 || trimmed[0] != '<' {
		return nil
	}
	tag, body, found := bytes.Cut(trimmed[1:], []byte(">"))
	if !found || len(tag) == 0 || bytes.IndexFunc(tag, func(r rune) bool { return r < 'a' || r > 'z' }) >= 0 {
		return nil
	}
	prose, tail, closed := bytes.Cut(body, []byte("</"+string(tag)+">"))
	if !closed || openBrace >= len(payload)-len(body)+len(prose) {
		return nil
	}
	result := bytes.TrimSpace(tail)
	if len(result) != 0 && result[0] == '{' && json.Valid(result) {
		return result
	}
	return nil
}

// jsonStructuralCensus counts the structural tokens ExtractBoundedSingleJSONObject
// consumed outside strings and remembers how far the scan got, so an
// incomplete payload is refused with a diagnosis instead of a verdict.
type jsonStructuralCensus struct {
	objectsOpened, objectsClosed, arraysOpened, arraysClosed int
	lastStructuralEnd                                        int
}

func (census *jsonStructuralCensus) count(index int, counter *int) {
	*counter++
	census.lastStructuralEnd = index + 1
}

func (census jsonStructuralCensus) describe(length int) string {
	if census.objectsOpened == 0 {
		return fmt.Sprintf("no object start was found in %d bytes", length)
	}
	return fmt.Sprintf("%s opened, %d closed; %s opened, %d closed; scan ended at byte %d",
		pluralCount(census.objectsOpened, "object"), census.objectsClosed,
		pluralCount(census.arraysOpened, "array"), census.arraysClosed, census.lastStructuralEnd)
}

func pluralCount(count int, noun string) string {
	if count == 1 {
		return fmt.Sprintf("1 %s", noun)
	}
	return fmt.Sprintf("%d %ss", count, noun)
}

var artifactFindingID = regexp.MustCompile(`^R[1-4]-[A-Za-z0-9][A-Za-z0-9._-]*$`)
var artifactAdmissionLocationSuffix = regexp.MustCompile(`^[A-Za-z0-9+,.-]*$`)

const (
	artifactReferenceOpenDelimiters  = "([{<"
	artifactReferenceCloseDelimiters = ")]}>.,;!?"
)

type artifactReferenceToken struct {
	value  string
	start  int
	quoted bool
}

type frozenRepositoryPathLookup struct {
	ctx       context.Context
	repo      string
	isolation []string
	trees     []string
	cache     map[string]bool
	// blobs records the blob that holds each resolved path in every frozen
	// tree that contains it, so a citation's line can be proven against the
	// exact bytes it names (#6450). A candidate-lines citation and a citation
	// of a line the candidate deleted are both read from their own side.
	blobs map[string][]string
	lines map[string]int
}

// candidateBasenameResolver answers the one citation shape a Go-owned reviewer
// produces that a literal lookup cannot satisfy (#3042): a file of the
// candidate named by its basename rather than its repository-relative path. The
// path IS in the frozen candidate, so refusing it as outside is both wrong and
// unrecoverable -- the reviewer is locked down, so no caller can correct the
// citation and every retry reproduces it.
//
// It resolves against the frozen changed-path manifest rather than the tree:
// that is the exact set the reviewer was shown, it is bounded by construction,
// and it costs no Git call on a path that is deliberately bounded.
//
// Exactly one match resolves. Two or more do not, because choosing between them
// would attach a finding to a file the reviewer never read, which is worse than
// the refusal. A citation that already carries a directory prefix said where it
// meant, so it is not eligible: being wrong about that is not ambiguity.
func candidateBasenameResolver(manifest []ChangedPathManifestEntry) func(string) (string, bool, error) {
	index := make(map[string]string, len(manifest))
	for _, entry := range manifest {
		base := entry.Path[strings.LastIndex(entry.Path, "/")+1:]
		if base == "" || base == entry.Path {
			continue
		}
		if existing, seen := index[base]; seen && existing != entry.Path {
			index[base] = ""
			continue
		}
		index[base] = entry.Path
	}
	return func(name string) (string, bool, error) {
		if name == "" || strings.ContainsRune(name, '/') {
			return "", false, nil
		}
		resolved := index[name]
		return resolved, resolved != "", nil
	}
}

func newFrozenRepositoryPathLookup(ctx context.Context, frozen FrozenCandidateContext) (*frozenRepositoryPathLookup, func(), error) {
	if ctx == nil || frozen.repositoryRoot == "" || !validGitTree(frozen.BaseTree) || !validGitTree(frozen.CandidateTree) {
		return nil, func() {}, errors.New("frozen repository identity is incomplete") // refusal:by-design world-action: provider-owned immutable context is incomplete and must be reconstructed from authority
	}
	if err := ctx.Err(); err != nil {
		return nil, func() {}, err
	}
	isolation, cleanup, err := isolatedImmutableTreeGit(ctx, frozen.repositoryRoot)
	if err != nil {
		return nil, func() {}, err
	}
	trees := []string{frozen.BaseTree}
	if frozen.CandidateTree != frozen.BaseTree {
		trees = append(trees, frozen.CandidateTree)
	}
	return &frozenRepositoryPathLookup{
		ctx: ctx, repo: frozen.repositoryRoot, isolation: isolation, trees: trees,
		cache: make(map[string]bool), blobs: make(map[string][]string), lines: make(map[string]int),
	}, func() { _ = cleanup() }, nil
}

func (lookup *frozenRepositoryPathLookup) contains(logicalPath string) (bool, error) {
	err := lookup.resolve([]string{logicalPath})
	return lookup.cache[logicalPath], err
}

// resolve caches whether each literal path is a file in either frozen tree,
// with one ls-tree per tree and argv batch. A path that is a directory prefix
// of another waits for a later group: Git would list that directory's entries.
func (lookup *frozenRepositoryPathLookup) resolve(paths []string) error {
	var pending []string
	for _, path := range paths {
		if _, known := lookup.cache[path]; known || slices.Contains(pending, path) {
			continue
		}
		// Never a tree entry, and Git on Windows aborts on it as absolute.
		if hasVolumePrefix(path) {
			lookup.cache[path] = false
			continue
		}
		pending = append(pending, path)
	}
	for len(pending) > 0 {
		var group, later []string
		for _, path := range pending {
			if slices.ContainsFunc(group, func(other string) bool {
				return strings.HasPrefix(path, other+"/") || strings.HasPrefix(other, path+"/")
			}) {
				later = append(later, path)
			} else {
				group = append(group, path)
			}
		}
		if err := lookup.resolveGroup(group); err != nil {
			return err
		}
		pending = later
	}
	return nil
}

// hasVolumePrefix reports a Windows drive prefix: "C:/x", "C:x" or "C:".
func hasVolumePrefix(path string) bool {
	if len(path) < 2 || path[1] != ':' {
		return false
	}
	return path[0] >= 'A' && path[0] <= 'Z' || path[0] >= 'a' && path[0] <= 'z'
}

func (lookup *frozenRepositoryPathLookup) resolveGroup(paths []string) error {
	files := make(map[string]bool, len(paths))
	for _, tree := range lookup.trees {
		fixed := []string{"ls-tree", "-z", "--full-tree", tree, "--"}
		for _, batch := range batchLiteralPathspecs(paths, gitArgvPrefixLength(lookup.repo, fixed...)) {
			limit := 0
			for _, pathspec := range batch {
				limit += len(pathspec) - len(literalPathspec("")) + len("160000 commit ") + 64 + 2
			}
			output, err := runGitLimited(lookup.ctx, lookup.repo, lookup.isolation, nil, limit, slices.Concat(fixed, batch)...)
			if err != nil {
				return err
			}
			for len(output) > 0 {
				entry, rest, terminated := bytes.Cut(output, []byte{0})
				header, path, found := bytes.Cut(entry, []byte{'\t'})
				if !terminated || !found || !slices.Contains(batch, literalPathspec(string(path))) {
					return errors.New("literal repository path lookup returned a non-exact result") // refusal:by-design world-action: contradictory Git plumbing output cannot establish immutable path authority
				}
				file, oid, err := frozenRepositoryFileEntry(header)
				if err != nil {
					return err
				}
				if file {
					lookup.rememberBlob(string(path), oid)
				}
				// Every frozen tree that holds the path counts as holding it, so
				// a later tree never withdraws an entry an earlier one proved.
				files[string(path)] = files[string(path)] || file
				output = rest
			}
		}
	}
	for _, path := range paths {
		lookup.cache[path] = files[path]
	}
	return nil
}

func frozenRepositoryFileEntry(header []byte) (bool, string, error) {
	fields := bytes.Split(header, []byte{' '})
	if len(fields) != 3 || !validGitTree(string(fields[2])) {
		return false, "", errors.New("literal repository path lookup returned a non-exact result") // refusal:by-design world-action: contradictory Git plumbing output cannot establish immutable path authority
	}
	switch string(fields[0]) + " " + string(fields[1]) {
	case "040000 tree":
		return false, "", nil
	case "100644 blob", "100755 blob", "120000 blob":
		return true, string(fields[2]), nil
	case "160000 commit":
		// A gitlink names a commit in another repository: its path is frozen
		// but its bytes are not, so no line can be proven against them.
		return true, "", nil
	default:
		return false, "", errors.New("literal repository path lookup returned an invalid file entry") // refusal:by-design world-action: contradictory Git mode and type cannot establish immutable path authority
	}
}

// rememberBlob records the blob a frozen tree holds at logicalPath, so the
// line a citation names can later be proven against that exact blob.
func (lookup *frozenRepositoryPathLookup) rememberBlob(logicalPath, oid string) {
	if oid == "" || slices.Contains(lookup.blobs[logicalPath], oid) {
		return
	}
	if lookup.blobs == nil {
		lookup.blobs = make(map[string][]string)
	}
	lookup.blobs[logicalPath] = append(lookup.blobs[logicalPath], oid)
}

// lineCount reports how many lines the frozen trees hold at logicalPath: the
// largest count among the blobs resolved for it, because a proof citation may
// name a candidate line or a line the candidate deleted. The boolean reports
// whether any blob was measured at all; a path nobody resolved is never
// measured, so no citation is refused on a count that was not read.
func (lookup *frozenRepositoryPathLookup) lineCount(logicalPath string) (int, bool, error) {
	if lines, known := lookup.lines[logicalPath]; known {
		return lines, true, nil
	}
	oids := lookup.blobs[logicalPath]
	if len(oids) == 0 {
		return 0, false, nil
	}
	lines := 0
	for _, oid := range oids {
		blob, err := runGitIsolated(lookup.ctx, lookup.repo, lookup.isolation, nil, "cat-file", "blob", oid)
		if err != nil {
			return 0, false, err
		}
		count := bytes.Count(blob, []byte{'\n'})
		if len(blob) > 0 && blob[len(blob)-1] != '\n' {
			count++
		}
		lines = max(lines, count)
	}
	if lookup.lines == nil {
		lookup.lines = make(map[string]int)
	}
	lookup.lines[logicalPath] = lines
	return lines, true, nil
}

// Bound the number of unquoted candidate starts checked per citation. Past
// this span no longer start is tried: an unmatched citation falls back to its
// own exact path, and a longer spaced path needs quotes.
const artifactSpacedReferenceMaxStarts = 16

// containsSpaced checks literal suffixes, never crossing a quote, a prior
// citation, or non-space whitespace; before a match it joins words split only
// by an unpaired apostrophe (John's). It does not enumerate either frozen tree:
// every candidate start is resolved in one batched literal lookup first.
func (lookup *frozenRepositoryPathLookup) containsSpaced(value string, preceding []artifactReferenceToken, token artifactReferenceToken) (bool, bool, error) {
	var candidates []string
	scanSpacedReference(value, preceding, token, func(path string) (bool, error) {
		candidates = append(candidates, path)
		return false, nil
	})
	if err := lookup.resolve(candidates); err != nil {
		return false, false, err
	}
	return scanSpacedReference(value, preceding, token, lookup.contains)
}

func scanSpacedReference(value string, preceding []artifactReferenceToken, token artifactReferenceToken,
	contains func(string) (bool, error)) (matched, ambiguous bool, err error) {
	separator := artifactReferenceLineSeparator(strings.TrimRight(token.value, artifactReferenceCloseDelimiters))
	if separator < 0 || strings.Contains(token.value, "://") {
		return false, false, nil
	}
	end := token.start + separator
	start := token.start
	for i := len(preceding) - 1; i >= 0; i-- {
		word := preceding[i]
		gap := value[word.start+len(word.value) : start]
		if gap == "" || strings.Trim(gap, " ") != "" && (gap != "'" || matched) {
			break
		}
		start = word.start
		if matched {
			// A longer match cannot disambiguate a directory prefix from
			// slash-bearing prose; both interpretations still need quotes.
			if strings.ContainsAny(word.value, `/\`) && !strings.Contains(word.value, "://") {
				return false, true, nil
			}
			continue
		}
		if len(preceding)-i > artifactSpacedReferenceMaxStarts || end-start > gitPathspecArgvBudget {
			// Running out of starts proves nothing about ambiguity.
			break
		}
		// A file name may itself start with an opening delimiter, so each
		// leading delimiter is tried both kept and trimmed.
		for path := value[start:end]; !matched && path != ""; path = path[1:] {
			if _, err := normalizeLogicalPath(path); err == nil && strings.ContainsAny(path, "/.") {
				if matched, err = contains(path); err != nil {
					return false, false, err
				}
			}
			if !strings.ContainsRune(artifactReferenceOpenDelimiters, rune(path[0])) {
				break
			}
		}
	}
	return matched, false, nil
}

// artifactAmbiguousCitationReason tells the reviewer the cited file may well be
// frozen: the citation is refused because its start is undecidable, and
// quoting it is the correction.
const artifactAmbiguousCitationReason = "ambiguous_unquoted_repository_path"

// referenceRefusal recognizes canonical path:line and path:start-end tokens
// and requires each one to exist in the immutable base/candidate repository
// universe, including the lines it names. It adjudicates the fields that claim
// the reviewer read a file (finding.location and proof_refs); free-form
// evidence prose never reaches it (#5624). Bare root names need a dot;
// extensionless root paths remain available through quoting. This keeps
// status:500 and digest/timestamp labels out of the path grammar while
// rejecting malformed, unknown or out-of-file path claims.
// The offender return names the first malformed or unknown token verbatim so
// a rejection is diagnosable after the fact; detection semantics are
// unchanged unless that token is the suffix of an exact spaced repository path.
// It returns the refusal reason, so an ambiguous citation is not reported as
// an unknown path; an empty reason means every citation resolved.
//
// lines answers the frozen line count for an already resolved path; it may be
// nil for a caller that pins the token grammar alone.
func referenceRefusal(value string, lookup func(string) (bool, error), resolveBasename func(string) (string, bool, error),
	lookupSpaced func(string, []artifactReferenceToken, artifactReferenceToken) (bool, bool, error),
	lines func(string) (int, bool, error)) (reason, offender string, err error) {
	const unknown = "unknown_or_malformed_repository_path"
	tokens := artifactReferenceTokens(value)
	first, pathLikeSpan := 0, false
	for i, token := range tokens {
		path, endLine, malformed := artifactRepositoryPathReference(token)
		if malformed {
			return unknown, token.value, nil
		}
		// The last word can be extensionless, but the whole unquoted path
		// still needs a dot or slash. Track this without rescanning prose.
		pathLikeSpan = pathLikeSpan || strings.ContainsAny(token.value, "/.")
		if !token.quoted && first < i && pathLikeSpan && lookupSpaced != nil {
			// Check the whole path before accepting a shorter literal or
			// basename. The last word alone may not even look like a path.
			matched, ambiguous, err := lookupSpaced(value, tokens[first:i], token)
			if err != nil {
				return "", "", err
			}
			if ambiguous {
				return artifactAmbiguousCitationReason, token.value, nil
			}
			if matched {
				first, pathLikeSpan = i+1, false
				continue
			}
		}
		if token.quoted || path != "" {
			first, pathLikeSpan = i+1, false
		}
		if path == "" {
			continue
		}
		known, err := lookup(path)
		if err != nil {
			return "", "", err
		}
		if !known {
			// A literal miss may still resolve as a unique candidate basename.
			resolved, unique, err := resolveBasename(path)
			if err != nil {
				return "", "", err
			}
			if unique {
				path = resolved
				if known, err = lookup(path); err != nil {
					return "", "", err
				}
			}
		}
		if !known {
			return unknown, token.value, nil
		}
		// The path exists; the line it names must exist in it too (#6450).
		if lines != nil {
			frozenLines, measured, err := lines(path)
			if err != nil {
				return "", "", err
			}
			if measured && endLine > frozenLines {
				return unknown, token.value, nil
			}
		}
	}
	return "", "", nil
}

// outOfScopeCitationCause names the already-scrubbed offending citation in the
// admission error chain. It receives the bounded safeAdmissionLocation output,
// never the raw token, so an unsafe token degrades to the generic message.
func outOfScopeCitationCause(safeToken, reason string) error {
	if reason == artifactAmbiguousCitationReason {
		if safeToken == "" {
			return errors.New("reviewer citation is ambiguous without quotes") // refusal:by-design world-action: an unquoted citation with spaces can start at more than one word; only a re-run lens that quotes the whole citation can continue
		}
		return fmt.Errorf("reviewer citation %q is ambiguous without quotes", safeToken) // refusal:by-design world-action: an unquoted citation with spaces can start at more than one word; only a re-run lens that quotes the whole citation can continue
	}
	if safeToken == "" {
		return errors.New("reviewer citation names an unknown or malformed repository path") // refusal:by-design world-action: the reviewer's free text cited a path the frozen repository does not contain; only a re-run lens with corrected citations can continue
	}
	return fmt.Errorf("reviewer citation %q names an unknown or malformed repository path", safeToken) // refusal:by-design world-action: the reviewer's free text cited a path the frozen repository does not contain; only a re-run lens with corrected citations can continue
}

// artifactRepositoryPathReference parses a canonical path:line or
// path:start-end token, reporting the citation's last line so a range past the
// frozen end is refused like an unknown path. A token that names no line at
// all is not a citation.
func artifactRepositoryPathReference(token artifactReferenceToken) (path string, endLine int, malformed bool) {
	value := token.value
	if !token.quoted {
		value = strings.TrimLeft(value, artifactReferenceOpenDelimiters)
		value = strings.TrimRight(value, artifactReferenceCloseDelimiters)
	}
	separator, _, end := artifactReferenceLineRange(value)
	if separator < 0 {
		return "", 0, false
	}
	logicalPath := value[:separator]
	// Numeric host:port literals are not file citations.
	if !strings.Contains(logicalPath, "/") && strings.Trim(logicalPath, "0123456789.") == "" {
		return "", 0, false
	}
	if strings.Contains(logicalPath, "://") {
		return "", 0, false
	}
	pathLike := token.quoted || strings.Contains(logicalPath, "/") || strings.Contains(logicalPath, ".")
	if !pathLike {
		return "", 0, false
	}
	canonical, err := normalizeLogicalPath(logicalPath)
	if err != nil || canonical != logicalPath {
		return "", 0, true
	}
	return canonical, end, false
}

// artifactReferenceLineSeparator locates the colon before a positive line or
// an ascending line range.
func artifactReferenceLineSeparator(value string) int {
	separator, _, _ := artifactReferenceLineRange(value)
	return separator
}

// artifactReferenceLineRange parses the line or ascending line range a path
// citation carries after its last colon. A suffix that is not a positive
// decimal line, or a range that descends, is not a citation: like a token with
// no line at all it stays prose and is never adjudicated as a path.
func artifactReferenceLineRange(value string) (separator, start, end int) {
	separator = strings.LastIndexByte(value, ':')
	if separator <= 0 || separator == len(value)-1 {
		return -1, 0, 0
	}
	startText, endText, ranged := strings.Cut(value[separator+1:], "-")
	start, ok := artifactReferenceLine(startText)
	if !ok {
		return -1, 0, 0
	}
	end = start
	if ranged {
		if end, ok = artifactReferenceLine(endText); !ok || end < start {
			return -1, 0, 0
		}
	}
	return separator, start, end
}

// artifactReferenceLine parses one positive decimal line number. A value past
// the platform's int range is a line no file can hold rather than a malformed
// citation, so it keeps the citation shape and is refused as out of range.
func artifactReferenceLine(value string) (int, bool) {
	nonzero := false
	for i := range value {
		if value[i] < '0' || value[i] > '9' {
			return 0, false
		}
		nonzero = nonzero || value[i] != '0'
	}
	if !nonzero {
		return 0, false
	}
	line, err := strconv.ParseUint(value, 10, strconv.IntSize-1)
	if err != nil {
		return math.MaxInt, true
	}
	return int(line), true
}

func artifactReferenceTokens(value string) []artifactReferenceToken {
	tokens := make([]artifactReferenceToken, 0)
	start := -1
	flush := func(end int) {
		if start >= 0 && start < end {
			tokens = append(tokens, artifactReferenceToken{value: value[start:end], start: start})
		}
		start = -1
	}
	for index := 0; index < len(value); {
		r, size := utf8.DecodeRuneInString(value[index:])
		if r == utf8.RuneError && size == 0 {
			break
		}
		if r == '\'' || r == '"' || r == '`' {
			flush(index)
			closing := strings.IndexRune(value[index+size:], r)
			if closing < 0 {
				index += size
				continue
			}
			begin := index + size
			end := begin + closing
			if begin < end {
				tokens = append(tokens, artifactReferenceToken{value: value[begin:end], start: begin, quoted: true})
			}
			index = end + size
			continue
		}
		if unicode.IsSpace(r) {
			flush(index)
			index += size
			continue
		}
		if start < 0 {
			start = index
		}
		index += size
	}
	flush(len(value))
	return tokens
}

func evidenceReportsUnavailableInspection(value string) bool {
	value = strings.ToLower(strings.Join(strings.Fields(value), " "))
	for _, phrase := range []string{
		"inspection blocked", "inspection was blocked", "access denied", "permission denied",
		"candidate unavailable", "candidate was unavailable", "immutable candidate unavailable",
		"could not inspect", "unable to inspect", "was not inspected", "not inspected",
		// Passive constructions (issue #3378). "not inspected" cannot cover
		// these: every one of them puts an auxiliary verb between the two
		// words. They are still narrow enough that a completed inspection
		// reporting a real defect ("Inspected the tree: the loop still stops
		// one entry short") never matches.
		"could not be inspected", "cannot be inspected", "can not be inspected",
		"was not able to be inspected", "were not able to be inspected",
		"no candidate contents were available", "no candidate content was available",
		// Read failures reported as such (issue #1867). "read the manifest"
		// alone would match a completed inspection, so every phrase here
		// carries its own negation.
		"read denied", "denied by filesystem", "cannot read diff", "cannot read manifest",
		"could not read the candidate", "unable to read the candidate",
	} {
		if strings.Contains(value, phrase) {
			return true
		}
	}
	return false
}
