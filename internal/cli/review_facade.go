package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
	"github.com/gentleman-programming/gentle-ai/v5/internal/reviewerprovider"
	"github.com/gentleman-programming/gentle-ai/v5/internal/reviewtransaction"
)

// reviewContractRequiredForActionEligibilityReason is the single wording
// source for the refusal when --action-eligibility or --next-transition is
// requested without --contract. runReviewStatus emits it and names every
// accepted contract value rather than only describing the requirement.
const reviewContractRequiredForActionEligibilityReason = "--action-eligibility and --next-transition require --contract " +
	ReviewIntegrationContractV1 + " or " + ReviewIntegrationContractV2

// reviewNonBlockingFindingsRequiresContractReason refuses the
// --non-blocking-findings opt-in outside the contract whose STATUS schema
// (status/v10, chained from the v9 definition that introduced it) declares
// non_blocking_findings.
const reviewNonBlockingFindingsRequiresContractReason = "--non-blocking-findings requires --contract " + ReviewIntegrationContractV2

// reviewStatusTargetSelectorsRequireContractReason is the sibling of
// reviewContractRequiredForActionEligibilityReason above: it names the same
// exact contract value for the other set of --contract-gated review status
// flags (target selectors such as --lineage, --base-ref, --base-tree,
// --workspace-overlay, --projection, --gate, and the recovery selectors).
const reviewStatusTargetSelectorsRequireContractReason = "review status target selectors require --contract " +
	ReviewIntegrationContractV1 + " or " + ReviewIntegrationContractV2

// reviewStartTargetRequiresContractReason is the sibling of
// reviewContractRequiredForActionEligibilityReason above, naming the same
// exact contract value for review start --target used without --contract.
const reviewStartTargetRequiresContractReason = "review start --target requires --contract " + ReviewIntegrationContractV1

// reviewStartConsentRequiresContractReason keeps the consent declaration a
// strictly negotiated-form surface: the typed question exists for callers
// that relay envelopes, and the unnegotiated form keeps today's console
// behavior byte for byte. The refusal names the exact runnable rerun.
const reviewStartConsentRequiresContractReason = "review start --consent requires the negotiated form; rerun as gentle-ai review start --contract " +
	ReviewIntegrationContractV1 + " with the bound --target and --projection"

// reviewStartConsentValueReason names the exact allowed-answer domain for the
// consent declaration, mirroring the choice tokens the typed question emits.
const reviewStartConsentValueReason = "review start --consent accepts exactly relay, granted, or declined; rerun gentle-ai review start with one of those values"

// reviewCompactFacadeLineageAbsentError distinguishes an ordinary compact
// absence from malformed compact authority. Ordinary lifecycle commands never
// probe historical stores: callers either start a fresh compact review or use
// the explicit read-only compatibility command for a historical lineage.
type reviewCompactFacadeLineageAbsentError struct {
	LineageID string
}

func (err *reviewCompactFacadeLineageAbsentError) Error() string {
	if strings.TrimSpace(err.LineageID) == "" {
		return "no discoverable compact facade review lineage found; run gentle-ai review start to begin one, or use gentle-ai review-resume --cwd <repo> --lineage <lineage> for explicit read-only historical compatibility"
	}
	return fmt.Sprintf("no compact facade review lineage %q was found; run gentle-ai review start --lineage %s to begin a fresh compact review, or use gentle-ai review-resume --cwd <repo> --lineage %s for explicit read-only historical compatibility", err.LineageID, err.LineageID, err.LineageID)
}

func reviewCompactFacadeLineageAbsent(lineageID string) error {
	return &reviewCompactFacadeLineageAbsentError{LineageID: strings.TrimSpace(lineageID)}
}

const facadeReviewPolicy = `Gentle AI native bounded review policy.

Only candidate-caused BLOCKER or CRITICAL findings may require correction. Pre-existing and base-only findings are follow-ups. One correction is bounded by the frozen original scope. Gates are informational and unmanaged; ordinary repository policy decides delivery.
`

type ReviewFacadeStartResult struct {
	Operation        string                       `json:"operation"`
	Action           string                       `json:"action"`
	LensesRequired   bool                         `json:"lenses_required"`
	LineageID        string                       `json:"lineage_id"`
	State            reviewtransaction.State      `json:"state"`
	RiskLevel        reviewtransaction.RiskLevel  `json:"risk_level"`
	SelectedLenses   []string                     `json:"selected_lenses"`
	LensBindings     []ReviewFacadeLensBinding    `json:"lens_bindings"`
	Projection       reviewtransaction.Projection `json:"projection"`
	TargetMode       reviewtransaction.TargetKind `json:"target_mode,omitempty"`
	TargetIdentity   string                       `json:"target_identity,omitempty"`
	BaseTree         string                       `json:"base_tree,omitempty"`
	CandidateTree    string                       `json:"candidate_tree,omitempty"`
	ChangedFiles     int                          `json:"changed_files"`
	ChangedLines     int                          `json:"changed_lines"`
	CorrectionBudget int                          `json:"correction_budget"`
	// RiskEvidence carries the same human phrases the interactive consent
	// prompt speaks for the frozen candidate, so a headless consumer can relay
	// WHY the tier escalated. Absent when no evidence drove an escalation.
	RiskEvidence []string `json:"risk_evidence,omitempty"`
	// Hint is a purely informational recovery pointer; it never changes START
	// behavior and is absent outside its one scoped case.
	Hint string `json:"hint,omitempty"`
	// Consent reports a user consent choice as a typed outcome instead of an
	// error, in the same additive omitted-by-default spirit as RiskEvidence,
	// Hint, and the gate result's Delivery: every start that already shipped
	// keeps its exact field set, and only a candidate the user declined
	// carries the extra token. A decline is a reported choice, never a veto.
	Consent string `json:"consent,omitempty"`
	// Acknowledgement is present only for a v2 zero-lens approved START. It
	// carries the exact continuation that burns the pending compact authority.
	Acknowledgement *ReviewTransitionExecution `json:"acknowledgement,omitempty"`
	// Trace is present only when --trace was explicitly requested for this
	// START (#1854). The authority mutation above always represents what
	// actually committed; Trace separately reports whether the requested
	// diagnostic entry was also persisted, never the other way around.
	Trace *ReviewTraceOutcome `json:"trace,omitempty"`
}

// reviewTraceRetryGuidance is informational only: it never changes command
// behavior. The authority named by CommittedRevision is already durable, so
// repeating the same command with a writable --trace path is always safe --
// it cannot create a second authority transition or duplicate the trace row
// this outcome already accounts for.
const reviewTraceRetryGuidance = "rerun the same command with a writable --trace path; the authority is already committed and an identical retry is idempotent"

// ReviewTraceOutcome reports what happened to an explicitly requested
// --trace diagnostic entry after its authority mutation already committed
// (issue #1854). It is absent entirely unless --trace was requested, and its
// presence or content never changes whether the mutation itself committed.
type ReviewTraceOutcome struct {
	// RequestedPath is a redacted identity of the --trace value, the same
	// way this surface avoids ever publishing a raw filesystem path.
	RequestedPath string `json:"requested_path,omitempty"`
	Persisted     bool   `json:"persisted"`
	// ErrorClass distinguishes mkdir/open/write/fsync/close failures; empty
	// when Persisted is true.
	ErrorClass        string `json:"error_class,omitempty"`
	CommittedRevision string `json:"committed_revision,omitempty"`
	// EventIdentity lets a caller confirm a later retry describes the same
	// event, without trusting free-form text.
	EventIdentity string `json:"event_identity,omitempty"`
	// Retry is present only when Persisted is false.
	Retry string `json:"retry,omitempty"`
}

// reviewTraceOutcomeResult projects a committed trace outcome into the
// path-free CLI result shape. It returns nil when no trace was requested for
// this commit, so callers can assign it directly to the omitempty field.
func reviewTraceOutcomeResult(tracePath string, outcome *reviewtransaction.CompactTraceOutcome) *ReviewTraceOutcome {
	if outcome == nil {
		return nil
	}
	result := &ReviewTraceOutcome{
		RequestedPath:     facadePayloadHash([]byte(tracePath)),
		Persisted:         outcome.Persisted,
		ErrorClass:        outcome.ErrorClass,
		CommittedRevision: outcome.Revision,
		EventIdentity:     outcome.Identity(),
	}
	if !outcome.Persisted {
		result.Retry = reviewTraceRetryGuidance
	}
	return result
}

// ReviewStartConsentDeclinedThisCandidate reports that the user answered the
// one-time consent question with "Not now, just this once": this candidate was
// not reviewed, nothing was persisted, and the next candidate asks again. The
// token mirrors the snake_case delivery vocabulary (receipt_governed,
// unmanaged) so agents can distinguish this outcome from every other start.
const ReviewStartConsentDeclinedThisCandidate = "declined_this_candidate"

// reviewStartEmptyCandidateHint makes the committed-work recovery path
// discoverable where it is needed: a clean worktree yields an empty candidate,
// and the fix is to name the base to compare against, not to redo the work.
const reviewStartEmptyCandidateHint = "the candidate has no pending changes; already-committed work can be reviewed by rerunning review start with --base-ref <commit> naming the base to compare against"

// reviewUndeclaredRuntimeIdentitySlot marks the optional agent segment in Tier C
// narration until bindNarrationRuntimeIdentity either binds or removes it.
const reviewUndeclaredRuntimeIdentitySlot = "<your-runtime-identity>"

// reviewNegotiatedStartCommand builds the exact negotiated `review start`
// invocation for a frozen snapshot. It is the single source of the runnable
// continuation the direct route names when it refuses (issue #2447): every
// direct-route refusal must name a command that actually runs, so the
// command shape lives here once instead of being reconstructed per call site.
//
// runtimeAgent is the identity the caller itself declared, never a constant.
// This message is printed at the exact moment a reader is most likely to copy
// it verbatim, so a baked-in `claude-code` would invite every other runtime to
// declare a false identity and pass the transport admission check in
// review_transport_capability.go under Claude Code's capability profile
// (issue #2440). Naming the caller's own runtime keeps that check meaningful:
// a runtime whose transport is unsupported is then refused, which is the
// correct outcome for this build.
//
// It also names --consent relay (issue #2870): this is the exact invocation a
// reader is most likely to copy and run verbatim, and reviewStartArguments
// (the STATUS-supplied transition command, review_next_transition.go) already
// includes it for every v2 contract. Without it here, a caller that copies
// this named continuation and runs it without a TTY silently mints a
// medium/high-risk review lineage with no consent envelope.
func reviewNegotiatedStartCommand(snapshot reviewtransaction.Snapshot, runtimeAgent string) string {
	identity := strings.TrimSpace(runtimeAgent)
	command := fmt.Sprintf("gentle-ai review start --contract %s", ReviewIntegrationContractV2)
	if identity != "" {
		command += " --agent " + identity
	}
	command += fmt.Sprintf(" --target %s --target-evidence %s --projection %s", snapshot.Identity, formatReviewTargetEvidence(snapshot), facadeProjection(snapshot.Projection))
	switch snapshot.Kind {
	case reviewtransaction.TargetBaseDiff:
		command += " --base-ref " + snapshot.BaseTree + " --committed-only"
	case reviewtransaction.TargetBaseWorkspaceOverlay:
		command += " --base-ref " + snapshot.BaseTree + " --workspace-overlay"
	}
	command += " --consent relay"
	return command
}

// ReviewFacadeLensBinding pairs one selected lens with its frozen zero-based
// order so orchestrators build capture bindings exclusively from START output.
type ReviewFacadeLensBinding struct {
	Lens  string `json:"lens"`
	Order int    `json:"order"`
	// FindingIDPrefix is the prefix admission requires for explicit finding
	// IDs bound to this lens. It follows the lens, not the selection order:
	// high-risk START selects review-resilience at order 1, but its explicit
	// IDs must still carry R4-.
	FindingIDPrefix string `json:"finding_id_prefix"`
}

func facadeLensBindings(lenses []string) []ReviewFacadeLensBinding {
	bindings := make([]ReviewFacadeLensBinding, len(lenses))
	for order, lens := range lenses {
		bindings[order] = ReviewFacadeLensBinding{
			Lens: lens, Order: order,
			FindingIDPrefix: reviewtransaction.FindingIDPrefixForLens(lens),
		}
	}
	return bindings
}

func facadeProjection(projection reviewtransaction.Projection) reviewtransaction.Projection {
	if projection == "" {
		return reviewtransaction.ProjectionWorkspace
	}
	return projection
}

type ReviewReceiptDiscoveryKind string

const (
	ReviewReceiptMissing      ReviewReceiptDiscoveryKind = "receipt_missing"
	ReviewReceiptUnrelated    ReviewReceiptDiscoveryKind = "receipt_unrelated"
	ReviewReceiptScopeChanged ReviewReceiptDiscoveryKind = "receipt_scope_changed"
	ReviewReceiptAmbiguous    ReviewReceiptDiscoveryKind = "receipt_ambiguous"
	ReviewAuthorityCorrupted  ReviewReceiptDiscoveryKind = "authority_corrupted"
	// ReviewReceiptTargetUnresolvable names a deterministic target-resolution
	// failure (issue-1832): the repository has no upstream to derive a
	// publication boundary from. It is not authority damage, so it shares the
	// unmanaged-while-disabled classification with a missing, scope-changed,
	// or unrelated receipt.
	ReviewReceiptTargetUnresolvable ReviewReceiptDiscoveryKind = "target_unresolvable"
	// ReviewGateRemoteFetchRequired (issue #3342) names the one assessment
	// failure class the local repository resolves by itself: every unknown
	// assessment failed because the advertised publication tip is not in the
	// local object store. The authority store is healthy; `git fetch
	// <remote>` followed by the identical gate resolves it. The gate stays
	// denied (fail-closed), but the denial is retry-safe, never maintainer
	// escalation.
	ReviewGateRemoteFetchRequired ReviewReceiptDiscoveryKind = "remote_fetch_required"
	// ReviewAuthorityInventoryBusy (issue #3342) names transient shared-store
	// coordination instead of damage: the shared compact store lock is held
	// by a live concurrent review operation, a store read lost a bounded lock
	// wait, or the lock file carries readable interrupted-holder residue. The
	// gate stays denied (fail-closed), but the denial names the lock, its
	// recorded holder, and the retry continuation, never maintainer
	// escalation for a condition that clears itself.
	ReviewAuthorityInventoryBusy ReviewReceiptDiscoveryKind = "inventory_busy"
	// ReviewAuthorityLockUnverifiable names shared store-lock residue whose
	// recorded holder is neither flock-held nor verifiably dead on this
	// host; no event terminates a retry, so it is NOT retry-safe.
	ReviewAuthorityLockUnverifiable ReviewReceiptDiscoveryKind = "lock_holder_unverifiable"
)

type ReviewReceiptDiscoveryError struct {
	Kind       ReviewReceiptDiscoveryKind
	Category   string
	Candidates []string
	Context    *reviewtransaction.GateContext
	// Detail preserves the exact typed cause of a deterministic mismatch so
	// the denial states what is actually true instead of a generic projection.
	Detail string
	// DeterministicallyStaleOnly is meaningful only when Kind ==
	// ReviewReceiptAmbiguous. It records the ambiguity's COMPOSITION: true
	// only when every lineage contributing to it classified into a
	// deterministically-typed stale bucket (scope-changed, delivery-shape, or
	// target-resolution) rather than an undecidable one (assessment-unknown
	// or scope-diagnostics-unavailable) or a genuinely competing exact match
	// (len(exact) > 1, which never sets this field). organic-dx Phase 3c: the
	// gate asks exactly one question -- does an approved receipt cover
	// exactly these candidate bytes? A stale receipt must INFORM, never
	// DECIDE. When this field is true, discovery has proven no candidate
	// governs, so the residual ambiguity is only about which stale lineage to
	// name in diagnostics -- it never has a delivery consequence, in either
	// mode. A false value (the default) means the gate genuinely cannot pick
	// -- present-tense competing authority, or an assessment that could not
	// even be completed.
	//
	// That false value keeps failing closed while reviews are ON, where
	// answering requires naming one governing receipt. It no longer decides
	// whether the gate BLOCKS while reviews are off: a switched-off system has
	// no implications, and declining to govern requires choosing nothing. What
	// it decides there is whether the reported disabled/unmanaged result must
	// additionally SAY the gate could not decide -- see
	// reviewDiscoveryLeftTheGateUndecided.
	//
	// A bool field was chosen over a distinct ReviewReceiptDiscoveryKind
	// because Kind is wire-facing (JSON "code", docs continuation table,
	// Phase 4's narration registry); splitting it would ripple through all
	// three surfaces for a distinction that has no separate wire behavior of
	// its own -- it only feeds one internal classification decision. This
	// field is package-internal bookkeeping, never serialized.
	DeterministicallyStaleOnly bool
}

func (err *ReviewReceiptDiscoveryError) Error() string {
	message := "review receipt discovery failed"
	switch err.Kind {
	case ReviewReceiptMissing:
		message = "no terminal review receipt exists for gate validation"
	case ReviewReceiptUnrelated:
		// issue #3408: the old wording ("terminal review receipts exist only
		// for unrelated targets") reported OTHER lineages' existence as
		// though one of them were the obstacle, so an operator went looking
		// for what those receipts had to do with their work and found
		// nothing, because there is nothing. Discovery has proven the exact
		// opposite: every terminal receipt on file was assessed against this
		// candidate and none of them governs it. That is the candidate's own
		// situation, and it has one route, so the denial states both.
		message = "no approved review receipt covers this candidate; review it with gentle-ai review start"
	case ReviewReceiptScopeChanged:
		message = "terminal review receipts do not exactly match the live gate target"
	case ReviewReceiptAmbiguous:
		if err.DeterministicallyStaleOnly {
			// organic-dx Phase 3c (community blocker + maintainer scope
			// extension): every contributing lineage is proven stale, so
			// nothing governs this candidate. Blocking stays correct where
			// this message is used to deny (reviews enabled): the candidate
			// genuinely was never reviewed. But the caller is told the truth
			// -- review it -- instead of being sent to disambiguate history.
			// Recovering a listed prior lineage remains available, never
			// required.
			message = "no terminal review receipt governs this candidate"
			if len(err.Candidates) > 0 {
				message += "; review it directly with gentle-ai review start, or optionally recover a prior lineage instead: " + strings.Join(err.Candidates, ", ")
			}
		} else {
			// More than one receipt genuinely governs, so the gate must not
			// pick for the caller. That refusal is correct; naming no way to
			// pick was not. A tester driving this from a pre-commit hook with
			// reviews switched OFF had to delete the hook to commit at all,
			// because the message named neither the flag that selects a target
			// nor the lineages it was choosing between -- both of which the
			// error already carries.
			message = "multiple terminal review receipts require explicit target selection"
			if len(err.Candidates) > 0 {
				message += "; select one with gentle-ai review validate --lineage <id>, from: " + strings.Join(err.Candidates, ", ")
			}
		}
	case ReviewAuthorityCorrupted:
		message = "complete review authority inventory is unavailable or corrupted"
	case ReviewReceiptTargetUnresolvable:
		message = "review gate target could not be resolved"
	case ReviewGateRemoteFetchRequired:
		message = "advertised publication base commit is not available locally"
	case ReviewAuthorityInventoryBusy:
		message = "review authority store is busy"
	case ReviewAuthorityLockUnverifiable:
		message = "review authority store lock records a holder this host cannot verify"
	}
	if err.Detail != "" {
		return message + ": " + err.Detail
	}
	return message
}

var reviewRecoverBeforePersist = func() {}

type ReviewInvalidateResult struct {
	Operation     string                  `json:"operation"`
	LineageID     string                  `json:"lineage_id"`
	State         reviewtransaction.State `json:"state"`
	StoreRevision string                  `json:"store_revision"`
}

type ReviewRecoverResult struct {
	Operation      string                                      `json:"operation"`
	LineageID      string                                      `json:"lineage_id"`
	State          reviewtransaction.State                     `json:"state"`
	StoreRevision  string                                      `json:"store_revision"`
	Projection     reviewtransaction.Projection                `json:"projection"`
	TargetIdentity string                                      `json:"target_identity"`
	Recovery       reviewtransaction.CompactRecoveryProvenance `json:"recovery"`
}

type facadeFinding struct {
	ID                string                              `json:"id,omitempty"`
	Lens              string                              `json:"lens,omitempty"`
	Location          string                              `json:"location,omitempty"`
	Severity          string                              `json:"severity,omitempty"`
	Claim             string                              `json:"claim,omitempty"`
	ProofRefs         []string                            `json:"proof_refs,omitempty"`
	EvidenceClass     reviewtransaction.EvidenceClass     `json:"evidence_class,omitempty"`
	CausalDisposition reviewtransaction.CausalDisposition `json:"causal_disposition,omitempty"`
}

type facadeReviewerResult struct {
	SubjectHash string                               `json:"subject_hash"`
	Inspection  reviewtransaction.ArtifactInspection `json:"inspection"`
	Lens        string                               `json:"lens,omitempty"`
	Findings    []facadeFinding                      `json:"findings"`
	Evidence    []string                             `json:"evidence"`
}

type facadeValidationCheck struct {
	Passed      bool                           `json:"passed"`
	Evidence    []string                       `json:"evidence"`
	Regressions []reviewtransaction.Regression `json:"regressions,omitempty"`
	// Inspection is the validator's typed claim about whether it read the
	// frozen candidate trees before producing this check's verdict (issue
	// #4266). A nil Inspection (the field omitted) is treated as completed,
	// matching every producer that predates this field.
	Inspection *reviewtransaction.ValidationInspection `json:"inspection,omitempty"`
}

type facadeValidationResult struct {
	TargetedValidationRequestHash string                       `json:"targeted_validation_request_hash"`
	CorrectionTargetIdentity      string                       `json:"correction_target_identity"`
	OriginalCriteria              facadeValidationCheck        `json:"original_criteria"`
	CorrectionRegression          facadeValidationCheck        `json:"correction_regression"`
	FollowUps                     []reviewtransaction.FollowUp `json:"follow_ups"`
}

// errReviewTargetedValidationInconclusive marks the one admission failure
// that is neither corruption nor an inadmissible slot: a captured targeted
// validation that produced no verdict because the validator could not reach
// the frozen trees. Callers separate it from every other read failure with
// errors.Is, because its continuation is the opposite of theirs -- nothing was
// consumed and the same validation can simply be run again (issue #3378).
var errReviewTargetedValidationInconclusive = errors.New("targeted validation is inconclusive") // refusal:by-design world-action: restore the validator's read-only access to the frozen trees and run the same targeted validation again

// conclusive rejects validation checks that produced no verdict, via
// reviewtransaction.ValidationCheckInconclusive (issue #4266): the typed
// inspection field decides alone when present, falling back to a narrow
// Evidence scan only when a legacy producer omits it. Admitted anyway, a
// failed check would consume the single correction attempt on a
// non-observation (issue #1309); a passed one would approve uninspected
// bytes.
func (result facadeValidationResult) conclusive() error {
	for _, check := range []struct {
		name       string
		inspection *reviewtransaction.ValidationInspection
		evidence   []string
	}{
		{name: "original_criteria", inspection: result.OriginalCriteria.Inspection, evidence: result.OriginalCriteria.Evidence},
		{name: "correction_regression", inspection: result.CorrectionRegression.Inspection, evidence: result.CorrectionRegression.Evidence},
	} {
		inconclusive, err := reviewtransaction.ValidationCheckInconclusive(check.inspection, check.evidence)
		if err != nil {
			return fmt.Errorf("%s %w", check.name, err)
		}
		if !inconclusive {
			continue
		}
		// The exit is named on the sentinel this wraps: restore the
		// validator's access to the frozen trees and run the same
		// targeted validation again.
		if check.inspection != nil {
			return fmt.Errorf("%w: %s inspection.status reports the immutable candidate could not be inspected (%s), so no verdict was produced and the correction attempt was not consumed; restore validator access to the frozen trees and run the same targeted validation again", errReviewTargetedValidationInconclusive, check.name, check.inspection.Reason)
		}
		return fmt.Errorf("%w: %s evidence reports the immutable candidate could not be inspected and this check omits the typed inspection field, so no verdict was produced and the correction attempt was not consumed; restore validator access to the frozen trees, run the same targeted validation again, and emit inspection.status on this check", errReviewTargetedValidationInconclusive, check.name)
	}
	return nil
}

type facadeRefuterResult struct {
	RequestHash string                 `json:"refuter_request_hash,omitempty"`
	Results     []facadeRefuterOutcome `json:"results"`
}

type facadeRefuterOutcome struct {
	FindingID string                            `json:"finding_id"`
	Outcome   reviewtransaction.EvidenceOutcome `json:"outcome"`
	ProofRefs []string                          `json:"proof_refs"`
}

// reviewFacadeOperationTimeout is the single operation-scoped deadline every
// negotiated review operation shares.
//
// It is deliberately not per-operation. A bound STATUS performs the same
// repository work as START (identity resolution, snapshot construction,
// base-range derivation, predecessor ancestry), so a smaller STATUS budget
// aborts legitimate candidates on slow hosts -- Windows process spawn and ACL
// cost, large repositories, accumulated review stores -- while START proceeds.
// That asymmetry is the reported class in #4655, #5464, #5595, #6304, #6336,
// #6355 and #6391, whose envelopes all read `phase: pre_native` with
// `cause: context deadline exceeded`. One generous budget keeps the hang guard
// without reserving headroom for a single verb.
var reviewFacadeOperationTimeout = 120 * time.Second

var reviewFacadeCommandRunner = runReviewCommandContext

// reviewFacadeBuildStartSnapshot is the injectable seam over START's candidate
// freeze, so tests can force an unanticipated internal fault at a real choke
// point on the mutating path -- before any authority exists -- and prove the
// failure envelope and defect-report treatment both fire. It replaced the
// untracked-scope discovery seam that #2394 deleted from START.
var reviewFacadeBuildStartSnapshot = func(ctx context.Context, builder reviewtransaction.SnapshotBuilder, target reviewtransaction.Target) (reviewtransaction.Snapshot, error) {
	return builder.Build(ctx, target)
}
var renderReviewStartFrozenCandidateContext = func(ctx context.Context, builder reviewtransaction.SnapshotBuilder, snapshot reviewtransaction.Snapshot) (reviewtransaction.FrozenCandidateContext, error) {
	return builder.FrozenCandidateContext(ctx, snapshot)
}

type reviewStartContextError struct {
	AuthoritySelected bool
	LineageID         string
	StoreRevision     string
	Cause             error
}

func (err *reviewStartContextError) Error() string {
	base := fmt.Sprintf("render frozen context before START authority creation for %q: %v", err.LineageID, err.Cause)
	if err.AuthoritySelected {
		base = fmt.Sprintf("render frozen context for selected durable START authority %q at revision %s: %v", err.LineageID, err.StoreRevision, err.Cause)
	}
	if remedy := reviewStartContextBoundRemedy(err.Cause); remedy != "" {
		return base + ". " + remedy
	}
	return base
}

// reviewStartContextFailureMessage joins one typed failure headline with the
// optional numbered remedy. Causes that carry no remedy keep their existing
// message byte-for-byte, so only the explainable overflow gains new text.
func reviewStartContextFailureMessage(headline, remedy string) string {
	if remedy == "" {
		return headline
	}
	return headline + " " + remedy
}

// reviewStartContextBoundRemedy explains a frozen-context render that failed
// because the candidate overflowed a bounded Git capture, and returns the empty
// string for every other cause so unrelated failures are not decorated with an
// irrelevant size story.
//
// It names the exact bound and the exact rendered size because "too large" is
// not actionable: only the ratio tells a caller whether one file or half the
// change has to come out. The named way out is to review the change as smaller
// candidates, which is an action rather than a command on purpose. No flag,
// projection, or subcommand makes an oversized candidate renderable -- raising
// the bound would only move the cliff -- and this branch's rule is that a
// message may name a command only if running it resolves the block, so naming
// one here would be a lie.
//
// The remedy states the success criterion ("candidates that each render under
// it") rather than a recipe such as "stage fewer paths", because a recipe would
// be false for the candidate whose single path is itself oversized. Stating the
// criterion tells that caller the truth too: this change is not reviewable as
// one unit until it renders smaller.
func reviewStartContextBoundRemedy(cause error) string {
	var overflow *reviewtransaction.GitOutputLimitError
	if !errors.As(cause, &overflow) {
		return ""
	}
	// The typed negotiated envelope caps a failure message at 240 bytes, and
	// this text has to fit inside it after the longest headline, so it stays
	// terse on purpose: both numbers, then the action, and nothing else.
	measured := fmt.Sprintf("It exceeds the %d-byte", overflow.Limit)
	if overflow.Actual > 0 {
		measured = fmt.Sprintf("It renders %d bytes against a %d-byte", overflow.Actual, overflow.Limit)
	}
	return measured + " reviewer-context bound; review this change as smaller candidates that each render under it."
}

func (err *reviewStartContextError) Unwrap() error { return err.Cause }

func RunReview(args []string, stdout io.Writer) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		_, _ = fmt.Fprintln(stdout, "Usage: gentle-ai review <acknowledge-approved|capture-result|capture-correction-plan|capture-refuter|capture-unachievable|capture-validation|lens-context|capabilities|assess|start|validate|status|repair|invalidate|abandon|recover|reclaim|store-reset|inspect-authority|inspect-candidate|reopen-results|schema|opencode-transport> [flags]\n\nOrdinary review facade; repository scope, authority, canonical artifacts, and lifecycle transitions are derived by Go. Provider transports relay opaque bytes only; Go materializes, admits, captures, and closes review on its final causal event. Generic review recover remains unchanged. Use review repair --preflight to inspect damaged authority and its leaf disposition plan.")
		return nil
	}
	operation, negotiated, preflightFailure := reviewIntegrationFailureRoute(args)
	if preflightFailure != nil {
		if err := emitReviewIntegrationFailure(stdout, *preflightFailure); err != nil {
			return err
		}
		return newReviewIntegrationFailureError(*preflightFailure, nil)
	}
	if !negotiated {
		if capture, collectCapture := reviewCollectCaptureOperationByCommand(args[0]); collectCapture {
			return runReviewCollectCaptureCommand(capture.Operation, args, stdout)
		}
		if err := runReviewCommandContext(context.Background(), args, stdout); err != nil {
			// The plain form has no envelope contract, but an unanticipated
			// internal fault on a mutating operation is the same product defect
			// there (issue #1881 crashed exactly this way): attach the saved
			// defect report to the error the operator is about to read.
			return reviewAppendUnexpectedFaultDefectClause(context.Background(), operation, args[1:], err)
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), reviewFacadeOperationTimeout)
	defer cancel()
	// The collector is attached for every status evaluation, not only when the
	// operator opts into the diagnostic: a deadline failure must name the phase
	// it died in, and the reports that reach the tracker otherwise carry only
	// `cause: context deadline exceeded`. Emission to stderr stays opt-in.
	var statusTimings *reviewtransaction.StatusPhaseTimings
	if operation == "review.status" {
		statusTimings = reviewtransaction.NewStatusPhaseTimings()
		ctx = reviewtransaction.WithStatusPhaseTimings(ctx, statusTimings)
	}
	metadata, _ := reviewIntegrationOperationByName(operation)
	joinOnTimeout := metadata.JoinOnTimeout && reviewIntegrationOperationMutates(metadata, args[1:])
	var output bytes.Buffer
	result := make(chan error, 1)
	go func(runner func(context.Context, []string, io.Writer) error) { result <- runner(ctx, args, &output) }(reviewFacadeCommandRunner)
	var runErr error
	select {
	case runErr = <-result:
		if runErr == nil {
			runErr = ctx.Err()
		}
	case <-ctx.Done():
		if joinOnTimeout {
			runErr = <-result
			if runErr == nil {
				runErr = ctx.Err()
			}
		} else {
			runErr = ctx.Err()
		}
	}
	if statusTimings != nil && reviewStatusPhaseTimingsEnabled(args[1:]) {
		emitReviewStatusPhaseTimings(statusTimings)
	}
	if runErr == nil {
		_, err := io.Copy(stdout, &output)
		return err
	}
	// The summary rides the cause when the operator asked for it, and always when
	// the operation died on its deadline: that is the only failure shape where it
	// explains the outcome. Other failures keep the plain error so the contracted
	// and uncontracted existence checks stay byte-identical.
	if statusTimings != nil && (reviewStatusPhaseTimingsEnabled(args[1:]) || errors.Is(runErr, context.DeadlineExceeded)) {
		runErr = fmt.Errorf("%w (%s)", runErr, statusTimings.Snapshot().FormatSummary())
	}
	failure := newReviewIntegrationFailure(operation, args[1:], runErr)
	// Generate the defect report before emitting the envelope so a stdout
	// write failure cannot suppress the artifact; the clause rides only on the
	// operator-facing error, never inside the schema-bounded envelope.
	clause := reviewUnexpectedFaultDefectReportClause(ctx, operation, args[1:], failure)
	if err := emitReviewIntegrationFailure(stdout, failure); err != nil {
		return err
	}
	typedFailure := newReviewIntegrationFailureError(failure, runErr)
	typedFailure.defectReportClause = clause
	return typedFailure
}

// runReviewCollectCaptureCommand dispatches one collect-satisfying capture
// verb (capture-result, capture-correction-plan, capture-refuter, capture-validation)
// and, on refusal, emits the typed failure/v2 envelope on stdout.
//
// DECISION (capture ambiguity diagnosis): emission is unconditional, not
// gated on a contract flag, because these verbs cannot know they have a
// machine caller -- orchestrators invoke them WITHOUT --contract, exactly as
// the negotiated collect transitions render their submission argv. Their
// success paths already print one JSON document on stdout unconditionally, so
// refusals printing one JSON document is symmetric; without it a machine
// caller that parses stdout (the gentle-pi runtime's shared invoke path) can
// only classify the refusal as empty-output with mutation outcome unknown --
// a false ambiguity for a refusal that provably never started. The
// operator-facing error still returns unchanged, so stderr keeps its
// human-readable line and the exit code stays non-zero.
//
// Output is buffered like the negotiated route so stdout carries exactly one
// document: a flag-parse refusal writes usage prose before failing, and those
// bytes must never precede the envelope a machine caller will decode.
func runReviewCollectCaptureCommand(operation string, args []string, stdout io.Writer) error {
	ctx := context.Background()
	var output bytes.Buffer
	runErr := runReviewCommand(args, &output)
	if runErr == nil {
		_, err := io.Copy(stdout, &output)
		return err
	}
	failure := reviewCollectCaptureFailureIdentity(newReviewIntegrationFailure(operation, args[1:], runErr))
	// Generate the defect report before emitting the envelope so a stdout
	// write failure cannot suppress the artifact, exactly as the negotiated
	// route does.
	clause := reviewUnexpectedFaultDefectReportClause(ctx, operation, args[1:], failure)
	emitErr := emitReviewIntegrationFailure(stdout, failure)
	typedFailure := newReviewIntegrationFailureError(failure, runErr)
	typedFailure.defectReportClause = clause
	// The plain route always printed the native refusal text on stderr, and
	// operators (and the sweep of refusal-message tests) depend on it; only
	// the machine-readable code is new on this line.
	typedFailure.operatorMessage = runErr.Error()
	if emitErr != nil {
		// A dead stdout (closed pipe, halted host relay) must never cost the
		// caller the native refusal: keep the refusal primary so errors.Is/As
		// dispatch survives, with the emit failure attached to the chain.
		return errors.Join(typedFailure, emitErr)
	}
	return typedFailure
}

// reviewCollectCaptureFailureIdentity publishes a classified capture failure
// under the v2 identity. The capture verbs exist only in the v2.1 negotiated
// lifecycle and the published v1 failure schema does not admit their operation
// names, so the envelope publishes under v2 unconditionally. Order matters:
// the classifier sees no --contract flag on a capture and returns a v1
// envelope that may already carry a managed_assets_outdated continuation
// (#4379), which Validate rejects until this identity is applied.
func reviewCollectCaptureFailureIdentity(failure ReviewIntegrationFailure) ReviewIntegrationFailure {
	failure.Schema, failure.Contract = ReviewIntegrationFailureSchemaV2, ReviewIntegrationContractV2
	return failure
}

func runReviewCommandContext(ctx context.Context, args []string, stdout io.Writer) error {
	switch args[0] {
	case "start":
		return runReviewFacadeStart(ctx, args[1:], stdout)
	case "status":
		return runReviewStatus(ctx, args[1:], stdout)
	case "repair":
		return runReviewRepair(ctx, args[1:], stdout)
	case "validate":
		return runReviewFacadeValidateNonDeciding(ctx, args[1:], stdout)
	default:
		return runReviewCommand(args, stdout)
	}
}

func runReviewCommand(args []string, stdout io.Writer) error {
	switch args[0] {
	case "assess":
		return RunReviewAssess(args[1:], stdout)
	case "capture-result":
		return RunReviewCaptureResult(args[1:], stdout)
	case "capture-correction-plan":
		return RunReviewCaptureCorrectionPlan(args[1:], stdout)
	case "capture-refuter":
		return RunReviewCaptureRefuter(args[1:], stdout)
	case "capture-validation":
		return RunReviewCaptureValidation(args[1:], stdout)
	case "capture-unachievable":
		return RunReviewCaptureUnachievable(args[1:], stdout)
	case "acknowledge-approved":
		return RunReviewAcknowledgeApproved(args[1:], stdout)
	case "inspect-candidate":
		return RunReviewInspectCandidate(args[1:], stdout)
	case "lens-context":
		return RunReviewLensContext(args[1:], stdout)
	case "capabilities":
		return RunReviewCapabilities(args[1:], stdout)
	case "invalidate":
		return RunReviewInvalidate(args[1:], stdout)
	case "abandon":
		return RunReviewAbandon(args[1:], stdout)
	case "recover":
		return RunReviewRecover(args[1:], stdout)
	case "reclaim":
		return RunReviewReclaim(args[1:], stdout)
	case "store-reset":
		return RunReviewStoreReset(args[1:], stdout)
	case "inspect-authority":
		return RunReviewInspectAuthority(args[1:], stdout)
	case "reopen-results":
		return RunReviewReopenResults(args[1:], stdout)
	case "schema":
		return RunReviewSchema(args[1:], stdout)
	case "opencode-transport":
		return RunReviewOpenCodeTransport(args[1:], stdout)
	case "stop-hook":
		return RunReviewStopHook(args[1:], stdout)
	default:
		return fmt.Errorf("unknown review command %q", args[0])
	}
}

func runReviewStatus(ctx context.Context, args []string, stdout io.Writer) error {
	flags := newReviewFlagSet("review status", stdout, "Read every compact-v2 authority from the shared Git common directory; initialize local Git only for a genuinely unversioned workspace.")
	cwd := flags.String("cwd", ".", "repository path")
	contract := flags.String("contract", "", "optional negotiated review integration contract")
	runtimeAgent := flags.String("agent", "", "generated active runtime identity for negotiated lifecycle routing")
	actionEligibility := flags.Bool("action-eligibility", false, "include optional machine-readable review action eligibility in negotiated output")
	nextTransition := flags.Bool("next-transition", false, "include the optional canonical native next transition in negotiated output")
	lineage := flags.String("lineage", "", "optional explicit lineage selector for negotiated target status")
	repositoryContextHandle := flags.String("repository-context", "", "opaque repository context START published for the lineage being resumed")
	projection := flags.String("projection", string(reviewtransaction.ProjectionWorkspace), "negotiated target projection: workspace or staged")
	baseRef := flags.String("base-ref", "", "optional negotiated immutable base-to-HEAD target")
	baseTree := flags.String("base-tree", "", "optional negotiated resolved immutable overlay base tree")
	committedOnly := flags.Bool("committed-only", false, "acknowledge that --base-ref selects committed-only review scope")
	workspaceOverlay := flags.Bool("workspace-overlay", false, "select a negotiated base-ref workspace overlay target")
	gate := flags.String("gate", string(reviewtransaction.GatePreCommit), "lifecycle gate for an approved receipt transition")
	recoverySuccessor := flags.String("recovery-successor-lineage", "", "authorized successor lineage for a recovery transition")
	recoveryReason := flags.String("recovery-reason", "", "authorized recovery reason")
	recoveryActor := flags.String("recovery-actor", "", "authorized recovery actor")
	recoveryAuthorization := flags.String("recovery-authorization", "", "exact authorized recovery binding")
	repairActor := flags.String("repair-actor", "", "authorized leaf authority disposition actor")
	repairReason := flags.String("repair-reason", "", "authorized leaf authority disposition reason")
	repairAuthorization := flags.String("repair-authorization", "", "exact leaf authority disposition authorization binding")
	untrackedScope := reviewSingleValueFlag{}
	intendedUntracked := reviewRepeatedPathFlag{}
	expectedUntrackedInventory := reviewSingleValueFlag{}
	intendedUntrackedSelection := flags.String("intended-untracked-selection", "", "provider-bound intended-untracked selection JSON; replay the submission's target and lineage selectors unchanged")
	flags.Var(&untrackedScope, "untracked-scope", "explicit untracked scope: exclude or select")
	flags.Var(&intendedUntracked, "intended-untracked", "repo-relative untracked path to include; repeat for each path")
	flags.Var(&expectedUntrackedInventory, "expected-untracked-inventory", "sha256 inventory digest from review status")
	requestContextSource := flags.String("request-context", "", "preflight review start --request-context: validate the request file without creating authority and render it into the fresh START next transition")
	escalateItem := flags.String("escalate-item", "", "preflight review start --escalate-item (1-6) and render it into the fresh START next transition")
	escalateReason := flags.String("escalate-reason", "", "preflight review start --escalate-reason and render it into the fresh START next transition")
	lensSelection := flags.String("lenses", "", "preflight review start --lenses; an exact reviewing recovery may resume its matching frozen selection")
	lensSelectionReason := flags.String("lenses-reason", "", "preflight review start --lenses-reason; a resumed recovery keeps its matching frozen reason")
	phaseTimings := flags.Bool("phase-timings", false, "emit opt-in native STATUS phase timing diagnostics")
	nonBlockingFindings := flags.Bool("non-blocking-findings", false, "include the optional non_blocking_findings (with claims) of a correction_required or escalated authority in negotiated output; requires --contract "+ReviewIntegrationContractV2)
	if err := parseReviewFlags(flags, args); err != nil {
		return err
	}
	if reviewtransaction.StatusPhaseTimingsFromContext(ctx) == nil && (*phaseTimings || reviewStatusPhaseTimingsEnvEnabled()) {
		timings := reviewtransaction.NewStatusPhaseTimings()
		ctx = reviewtransaction.WithStatusPhaseTimings(ctx, timings)
		defer emitReviewStatusPhaseTimings(timings)
	}
	if reviewHelpRequested(args) {
		return nil
	}
	if flags.NArg() != 0 {
		return reviewPreflightError(fmt.Errorf("unexpected review status argument %q", flags.Arg(0)))
	}
	if reviewFlagWasProvided(flags, "intended-untracked-selection") {
		if reviewIntendedUntrackedDeclared(untrackedScope, intendedUntracked, expectedUntrackedInventory) {
			// refusal:by-design operator-knowledge: only the caller can supply one intended-untracked selection representation.
			return reviewPreflightError(errors.New("--intended-untracked-selection is mutually exclusive with legacy untracked selection flags"))
		}
		var err error
		untrackedScope, intendedUntracked, expectedUntrackedInventory, err = decodeReviewIntendedUntrackedSelection(*intendedUntrackedSelection)
		if err != nil {
			return reviewPreflightError(err)
		}
	}
	committedOnlyProvided := reviewFlagWasProvided(flags, "committed-only")
	if *contract != "" {
		if err := validateReviewIntegrationContract(*contract); err != nil {
			return err
		}
		if *nonBlockingFindings && *contract != ReviewIntegrationContractV2 {
			return reviewPreflightError(errors.New(reviewNonBlockingFindingsRequiresContractReason))
		}
		// rdd-risk-gated S17: the START options are validated before the
		// repository is touched, so a refused preflight writes nothing.
		startOptions, err := parseReviewStatusStartOptions(args, *nextTransition, *contract, *requestContextSource, *escalateItem, *escalateReason, *lensSelection, *lensSelectionReason)
		if err != nil {
			return reviewPreflightError(err)
		}
		var runtime model.AgentID
		// A declared runtime identity is validated exactly as before, so an
		// unsupported transport still stops here. An undeclared one is the
		// manual/non-agent compatibility path runReviewFacadeStart already
		// names: a read-only STATUS creates no authority, tier, budget, or
		// collection state, so it has no state to fail closed over, and the
		// documented route never declares an identity.
		if *contract == ReviewIntegrationContractV2 && reviewRuntimeAgentCount(args) != 0 {
			if reviewRuntimeAgentCount(args) != 1 {
				// refusal:by-design world-action: an ambiguous runtime identity cannot safely select a review transport
				return reviewPreflightRefusal(reviewImmutableTransportUnsupportedReason, errors.New("negotiated lifecycle STATUS requires exactly one generated runtime identity"))
			}
			var runtimeErr error
			runtime, runtimeErr = reviewRuntimeWithImmutableTransport(*runtimeAgent)
			if runtimeErr != nil {
				return reviewPreflightRefusal(reviewImmutableTransportUnsupportedReason, runtimeErr)
			}
		}
		if !validReviewIntegrationGate(reviewtransaction.GateKind(*gate)) {
			return fmt.Errorf("unsupported review lifecycle gate %q", *gate)
		}
		selectedProjection := reviewtransaction.Projection(strings.TrimSpace(*projection))
		if selectedProjection != reviewtransaction.ProjectionWorkspace && selectedProjection != reviewtransaction.ProjectionStaged {
			return fmt.Errorf("unsupported review projection %q", *projection)
		}
		selectedBaseRef := strings.TrimSpace(*baseRef)
		selectedBaseTree := strings.TrimSpace(*baseTree)
		// Issue #3935: a selector combination STATUS cannot honor is the
		// caller's request to correct, so each refusal is typed invalid_request
		// with its cause; a bare error collapsed into the read-only catch-all
		// whose "retry" could never succeed.
		if *committedOnly && (selectedBaseRef == "" || *workspaceOverlay) {
			return reviewPreflightError(errors.New("review status --committed-only requires --base-ref without --workspace-overlay; rerun `gentle-ai review status --base-ref <ref> --committed-only`"))
		}
		if selectedBaseRef != "" && committedOnlyProvided && !*committedOnly && !*workspaceOverlay {
			return reviewPreflightError(errors.New("review status --base-ref requires --committed-only; rerun `gentle-ai review status --base-ref <ref> --committed-only`"))
		}
		stagedRecoveryOverlay := *workspaceOverlay && selectedProjection == reviewtransaction.ProjectionStaged
		if *workspaceOverlay && stagedRecoveryOverlay && (selectedBaseRef == "" || selectedBaseTree != "") {
			return reviewPreflightError(errors.New("review status --workspace-overlay --projection staged requires exactly --base-ref and no --base-tree; rerun `gentle-ai review status --base-ref <ref> --workspace-overlay --projection staged`"))
		}
		if *workspaceOverlay && !stagedRecoveryOverlay &&
			((selectedBaseRef == "") == (selectedBaseTree == "") || selectedProjection != reviewtransaction.ProjectionWorkspace) {
			return reviewPreflightError(errors.New("review status --workspace-overlay requires exactly one of --base-ref or --base-tree with --projection workspace; rerun `gentle-ai review status --base-ref <ref> --workspace-overlay`"))
		}
		if !*workspaceOverlay && selectedBaseTree != "" {
			return reviewPreflightError(errors.New("review status --base-tree requires --workspace-overlay; rerun `gentle-ai review status --base-tree <tree> --workspace-overlay`"))
		}
		if selectedBaseTree != "" && !validReviewGitTree(selectedBaseTree) {
			return reviewPreflightError(errors.New("review status --base-tree requires an exact Git tree object ID; rerun `gentle-ai review status --base-tree <tree> --workspace-overlay` with the frozen tree ID"))
		}
		root, err := reviewtransaction.PrepareReviewRepositoryRoot(ctx, *cwd)
		if err != nil {
			return fmt.Errorf("resolve negotiated review repository root: %w", err)
		}
		// STATUS accepts a nested selector, but every subsequent snapshot
		// operation must use the canonical worktree root it resolved. Leaving
		// the nested selector here would make fresh target freezing reject a
		// valid foreign repository before START can bind its lifecycle root.
		builder := reviewtransaction.SnapshotBuilder{Repo: root}
		requestedLineage := strings.TrimSpace(*lineage)
		requestedLineageOccupied := false
		if requestedLineage != "" {
			requestedLineageOccupied, err = reviewtransaction.ExactReviewLineageOccupied(ctx, root, requestedLineage)
			if err != nil {
				return fmt.Errorf("inspect negotiated START lineage occupancy: %w", err)
			}
			// #1997 residual: outside the negotiated START/continuation flow
			// (--next-transition), a plain contracted status query naming a
			// lineage that does not exist must fail closed, instead of
			// silently falling through to report the unrelated live current
			// target at exit 0. --next-transition legitimately names an
			// unoccupied lineage to start it fresh, so this check is scoped
			// to the plain query.
			//
			// R3 correction: existence is decided by the exact same
			// inventory predicate the uncontracted path uses
			// (InventoryAuthorityForLineage), not by occupancy.
			// requestedLineageOccupied only reports a live store directory;
			// occupancy and inventory presence can diverge (a lineage that
			// is approved-and-burned, abandoned, or invalidated may still
			// hold auditable inventory state after its live directory is
			// gone), and refusing those as nonexistent on this path while
			// the uncontracted path admits them would be two independently
			// maintained existence checks that can silently drift apart.
			if !*nextTransition && !requestedLineageOccupied {
				if _, inventoryErr := reviewtransaction.InventoryAuthorityForLineage(ctx, root, requestedLineage); inventoryErr != nil {
					return fmt.Errorf("inventory review authority: %w", inventoryErr)
				}
			}
		}
		intendedScope := reviewIntendedUntrackedScope{Intended: []string{}}
		hydratedIntendedScope := false
		// pendingApprovedTerminalTarget carries the exact frozen target kind
		// and base ref an approved-pending or correction-required lineage
		// resumed below, so a selectorless refresh can rebuild the same
		// committed-range projection instead of silently defaulting to
		// current-changes (gentle-pi#569, gentle-shell#2379).
		var pendingApprovedTerminalTarget *reviewtransaction.Snapshot
		// An empty selection is already frozen for the correction. Wait for
		// native STATUS to confirm that re-entry names that same target.
		var frozenEmptyCorrectionTarget *reviewtransaction.Snapshot
		var frozenCommittedEscalation *reviewtransaction.CompactRecord
		untrackedDeclared := reviewIntendedUntrackedDeclared(untrackedScope, intendedUntracked, expectedUntrackedInventory)
		committedRange := *committedOnly
		if selectedProjection == reviewtransaction.ProjectionStaged {
			if untrackedDeclared {
				return reviewPreflightError(errors.New("staged projection does not accept intended-untracked selection; remove those flags and rerun `gentle-ai review status --projection staged`"))
			}
		} else {
			selectorless := !committedOnlyProvided && !reviewFlagWasProvided(flags, "base-ref") &&
				!reviewFlagWasProvided(flags, "workspace-overlay") && !reviewFlagWasProvided(flags, "projection")
			if requestedLineageOccupied && (!untrackedDeclared || selectorless) {
				store, storeErr := reviewtransaction.CompactAuthoritativeStore(ctx, root, requestedLineage)
				if storeErr != nil {
					return fmt.Errorf("open explicit review lineage: %w", storeErr)
				}
				record, loadErr := store.LoadContext(ctx)
				if loadErr == nil && selectorless && record.State.InitialSnapshot.Kind == reviewtransaction.TargetBaseDiff {
					if escalation := record.State.EscalationEvidence(); escalation != nil && escalation.Cause == reviewRejectedValidatorCause {
						// Re-enter the original committed range, not the validator's fix diff.
						// STATUS still assesses live HEAD against the rejected candidate.
						selectedBaseRef, committedRange = record.State.InitialSnapshot.BaseTree, true
					}
				}
				if loadErr == nil && !untrackedDeclared {
					_, pendingApproval := reviewtransaction.PendingApprovedCompactAcknowledgement(record)
					resumeCorrectionUntracked := false
					declaredUntracked := record.State.InitialSnapshot.IntendedUntracked
					if record.State.State == reviewtransaction.StateCorrectionRequired && len(declaredUntracked) == 0 {
						frozenEmptyCorrectionTarget = &record.State.CurrentSnapshot
						// A selectorless committed-range re-entry first needs its
						// frozen base tree to rebuild the correct projection.
						resumeCorrectionUntracked = frozenEmptyCorrectionTarget.Kind == reviewtransaction.TargetBaseDiff &&
							selectedBaseRef == "" && !*workspaceOverlay
					} else if record.State.State == reviewtransaction.StateCorrectionRequired && len(declaredUntracked) != 0 {
						// Nonempty selections still require every frozen path to remain eligible.
						inventory, _, inventoryErr := builder.IntendedUntrackedInventory(ctx)
						if inventoryErr != nil {
							return reviewPreflightError(inventoryErr)
						}
						resumeCorrectionUntracked = reviewUntrackedInventoryContainsSelection(inventory, declaredUntracked)
					} else if record.State.State == reviewtransaction.StateEscalated && committedRange &&
						record.State.InitialSnapshot.Kind == reviewtransaction.TargetBaseDiff && len(declaredUntracked) == 0 {
						// Wait for native STATUS to confirm that this selector still
						// reaches the rejected candidate's terminal stop.
						frozenCommittedEscalation = &record
					}
					if pendingApproval || resumeCorrectionUntracked {
						intendedScope = reviewIntendedUntrackedScope{
							Intended: append([]string{}, declaredUntracked...), Declared: true,
						}
						hydratedIntendedScope = true
						terminal := record.State.CurrentSnapshot
						pendingApprovedTerminalTarget = &terminal
					}
				} else if reviewtransaction.IsCompactAuthorityOperationalFailure(loadErr) {
					return fmt.Errorf("load explicit review lineage: %w", loadErr)
				}
			}
			if !intendedScope.Declared && requestedLineageOccupied && committedRange && untrackedDeclared &&
				untrackedScope.value == "exclude" && len(intendedUntracked) == 0 {
				// Issue #6285: a committed-only lineage that froze an empty untracked
				// selection reviews a committed range, so later drift of the live
				// untracked inventory cannot change its target. Replaying the frozen
				// exclusion must not be refused for a stale inventory digest.
				store, storeErr := reviewtransaction.CompactAuthoritativeStore(ctx, root, requestedLineage)
				if storeErr != nil {
					return fmt.Errorf("open explicit review lineage: %w", storeErr)
				}
				record, loadErr := store.LoadContext(ctx)
				if loadErr == nil && record.State.InitialSnapshot.Kind == reviewtransaction.TargetBaseDiff &&
					len(record.State.InitialSnapshot.IntendedUntracked) == 0 {
					intendedScope = reviewIntendedUntrackedScope{Intended: []string{}, Declared: true}
				} else if reviewtransaction.IsCompactAuthorityOperationalFailure(loadErr) {
					return fmt.Errorf("load explicit review lineage: %w", loadErr)
				}
			}
			if !intendedScope.Declared {
				intendedScope, err = reviewIntendedUntrackedScopeForTarget(ctx, builder, untrackedScope, intendedUntracked, expectedUntrackedInventory)
				if err != nil {
					return reviewPreflightError(err)
				}
			}
		}
		target := reviewtransaction.Target{Kind: reviewtransaction.TargetCurrentChanges, Projection: selectedProjection, IntendedUntracked: []string{}}
		if selectedBaseRef != "" {
			target.Kind, target.BaseRef = reviewtransaction.TargetBaseDiff, selectedBaseRef
		}
		if *workspaceOverlay {
			target.Kind = reviewtransaction.TargetBaseWorkspaceOverlay
			if selectedBaseTree != "" {
				target.BaseRef = selectedBaseTree
			}
		}
		// Issue gentle-pi#569: a caller-authorized committed-range approval
		// (base-diff, committed-only) must survive a selectorless STATUS
		// refresh performed only to reach `review.acknowledge-approved`; the
		// same holds for a committed-range correction_required lineage
		// re-entered without a selector (gentle-shell#2379). The
		// caller supplied no --base-ref/--committed-only/--workspace-overlay
		// of its own, so nothing above already claimed this target; without
		// this, the default current-changes target above projects an empty
		// diff on the clean approved worktree and the acknowledgement
		// continuation is never offered. The subsequent status assessment
		// re-derives the live snapshot from this exact target and compares
		// its identity against the frozen one, so a worktree that actually
		// drifted since approval still fails closed instead of being forced
		// current.
		if pendingApprovedTerminalTarget != nil && selectedBaseRef == "" && !*workspaceOverlay &&
			pendingApprovedTerminalTarget.Kind == reviewtransaction.TargetBaseDiff {
			target.Kind, target.BaseRef = reviewtransaction.TargetBaseDiff, pendingApprovedTerminalTarget.BaseTree
		}
		target.IntendedUntracked = intendedScope.Intended
		var prePR *reviewtransaction.PrePRRequest
		prePRRepresentable := true
		if reviewtransaction.GateKind(*gate) == reviewtransaction.GatePrePR {
			prePRTarget := target
			target, prePR, err = reviewtransaction.BuildPrePRTarget(ctx, root, selectedBaseRef, "", intendedScope.Intended)
			if err != nil {
				var resolutionErr *reviewtransaction.GateTargetResolutionError
				if !errors.As(err, &resolutionErr) {
					return fmt.Errorf("resolve negotiated pre-PR target: %w", err)
				}
				target = prePRTarget
				prePRRepresentable = false
			}
		}
		selector := &reviewTransitionSelector{
			Kind: target.Kind, Projection: selectedProjection, BaseRef: selectedBaseRef,
			BaseTree: selectedBaseTree, WorkspaceOverlay: *workspaceOverlay, PrePRRepresentable: prePRRepresentable,
		}
		var native reviewtransaction.TargetStatusResult
		var liveSnapshot reviewtransaction.Snapshot
		derivedBaseRef := ""
		// passiveDeltaIdentity names the fresh target whose START was withheld
		// because it only adds passive content to an acknowledged candidate.
		passiveDeltaIdentity := ""
		// boundaryReachesHead marks the #5638 outcome where every commit since
		// the acknowledged boundary was empty: nothing unreviewed remains, and
		// the fresh offer becomes the acknowledged_boundary_reaches_head stop.
		boundaryReachesHead := false
		// Issue #3932: a continuation START issued carries the opaque
		// repository context, so it is a resume of an existing lineage, never
		// a pre-named fresh START. A process cwd that does not hold that
		// lineage fails closed instead of preflighting a fresh target there.
		if requestedContext := strings.TrimSpace(*repositoryContextHandle); requestedContext != "" {
			if requestedLineage == "" || !*nextTransition || reviewtransaction.ValidateReviewRepositoryContextHandle(requestedContext) != nil {
				return reviewPreflightError(errors.New("review status --repository-context is only valid with --next-transition and the --lineage START issued it for; rerun the exact continuation `gentle-ai review status --contract gentle-ai.review-integration/v2 --next-transition --lineage <lineage> --repository-context <handle>` START returned"))
			}
			if !requestedLineageOccupied {
				return reviewPreflightError(fmt.Errorf("review lineage %q is not held by repository %s; rerun the same command from the repository that owns the lineage, or name it: `gentle-ai review status --cwd <repository> --contract %s --next-transition --lineage %s --repository-context %s`", requestedLineage, root, *contract, requestedLineage, requestedContext))
			}
			// Issue #4023: the authority store above is scoped to the Git
			// common dir, so a linked worktree of the same repository also
			// reports the lineage occupied. Occupancy alone is not proof this
			// process cwd is the worktree that froze it, so a mismatch must
			// fail closed the same way the #3932 guard above does instead of
			// letting the occupied branch evaluate the wrong working tree as
			// a fresh target for someone else's lineage.
			foreignWorktree, err := reviewtransaction.ExactReviewLineageForeignWorktree(ctx, root, requestedLineage)
			if err != nil {
				return fmt.Errorf("inspect negotiated START lineage worktree binding: %w", err)
			}
			if foreignWorktree {
				return reviewPreflightError(fmt.Errorf("review lineage %q is held by a different worktree of repository %s (expected worktree %s); rerun the same command from the worktree that started the lineage, or name it: `gentle-ai review status --cwd <repository> --contract %s --next-transition --lineage %s --repository-context %s`", requestedLineage, root, reviewDefectReportRedactionMarker, *contract, requestedLineage, requestedContext))
			}
		}
		if *nextTransition && (requestedLineage == "" || !requestedLineageOccupied) {
			// A free exact selector starts independently. Freeze its target without
			// consulting sibling authority; START then creates or replays only this
			// explicitly rendered lineage.
			liveSnapshot, err = builder.BuildStoredSnapshot(ctx, target)
			if err != nil {
				return fmt.Errorf("freeze negotiated fresh review target: %w", err)
			}
			// Resolve the effective candidate before acknowledgement discovery or
			// consumption lookup, so STATUS and START share one identity.
			if requestedLineage == "" && selectedBaseRef == "" && !*workspaceOverlay {
				if derived, derivedTarget, outcome := reviewDerivedCommittedRangeSnapshot(ctx, root, builder, liveSnapshot, target); outcome != derivedRangeNone {
					if outcome == derivedRangeCandidate {
						liveSnapshot, target = derived, derivedTarget
						derivedBaseRef = derivedTarget.BaseRef
						selector = &reviewTransitionSelector{Kind: target.Kind, Projection: liveSnapshot.Projection, BaseRef: derivedBaseRef, PrePRRepresentable: true}
					}
					if outcome == derivedRangeBoundaryReachesHead {
						// Issue #5638: nothing unreviewed remains between the
						// acknowledged boundary and HEAD. The guards below still
						// evaluate the full-range candidate truthfully; only the
						// final fresh offer becomes the boundary stop.
						boundaryReachesHead = true
					}
				}
			}
			// An existing continuation in the exact derived START slot takes
			// precedence over a fresh START. Do not look at unrelated lineages.
			var continuing reviewtransaction.CompactRecord
			if requestedLineage == "" {
				continuing, err = reviewStatusContinuationAuthority(ctx, root, liveSnapshot.Identity, *contract)
				if err != nil {
					return fmt.Errorf("load pending acknowledgement for negotiated review target: %w", err)
				}
			}
			if continuing.State.LineageID != "" {
				native, liveSnapshot, err = reviewtransaction.AssessTargetStatusWithSnapshot(ctx, root, reviewtransaction.TargetStatusRequest{
					Target: target, LineageID: continuing.State.LineageID, PrePR: prePR,
				})
				if err != nil {
					return fmt.Errorf("assess negotiated review target: %w", err)
				}
				// Replaying the selector STATUS can carry exactly the lens
				// options recovery inherited. They are already frozen, not new
				// START options to apply. Leave nonmatching options to the guard.
				if selection := startOptions.LensSelection; selection != nil && continuing.State.Recovery != nil &&
					native.State == reviewtransaction.StateReviewing && native.Revision == continuing.Revision &&
					liveSnapshot.Identity == continuing.State.InitialSnapshot.Identity &&
					selection.Reason == continuing.State.LensSelectionReason && slices.Equal(selection.Lenses, continuing.State.SelectedLenses) {
					startOptions.LensSelection = nil
				}
			} else {
				native = reviewFreshAtomicTargetStatus(target, liveSnapshot)
				// A lineage already holding this exact START is live authority.
				startOccupied := false
				if requestedLineage == "" {
					// Only the lineage derived for this exact frozen START can block
					// it. Avoid selectorless authority scans (and HEAD ancestry reads)
					// for unrelated fresh targets, including unborn repositories.
					startLineage, lineageErr := reviewAtomicStartLineage(ctx, root, liveSnapshot.Identity)
					if lineageErr != nil {
						return fmt.Errorf("derive negotiated START lineage: %w", lineageErr)
					}
					occupied, occupancyErr := reviewtransaction.ExactReviewLineageOccupied(ctx, root, startLineage)
					if occupancyErr != nil {
						return fmt.Errorf("inspect negotiated START lineage occupancy: %w", occupancyErr)
					}
					startOccupied = occupied
					if occupied {
						assessed, _, assessErr := reviewtransaction.AssessTargetStatusWithSnapshot(ctx, root, reviewtransaction.TargetStatusRequest{Target: target, LineageID: startLineage, PrePR: prePR})
						if assessErr != nil {
							return fmt.Errorf("assess terminal review target: %w", assessErr)
						}
						if assessed.Applicability == reviewtransaction.TargetApplicabilityCurrent &&
							assessed.State == reviewtransaction.StateEscalated && assessed.Action == reviewtransaction.TargetStatusActionStop {
							native = assessed
						}
					}
				}
				consumed, consumptionErr := reviewtransaction.CompactTargetConsumed(ctx, root, liveSnapshot.Identity)
				if consumptionErr != nil {
					return fmt.Errorf("read terminal consumption evidence: %w", consumptionErr)
				}
				if consumed {
					native.Action, native.Replayability = reviewtransaction.TargetStatusActionStop, reviewtransaction.ReplayabilityNotReplayable
				} else if requestedLineage == "" && !startOccupied && native.Action == reviewtransaction.TargetStatusActionStart {
					// #4739: a committed range that only adds passive content to
					// an approved, acknowledged candidate has nothing new to
					// review. This only withholds a fresh offer: it grants no
					// authority, never hides a lineage already holding this
					// START, and any lookup failure keeps the offer.
					if passive, passiveErr := reviewtransaction.AcknowledgedPassivePredecessor(ctx, root, liveSnapshot); passiveErr == nil && passive {
						native.Action, native.Replayability = reviewtransaction.TargetStatusActionStop, reviewtransaction.ReplayabilityNotReplayable
						passiveDeltaIdentity = liveSnapshot.Identity
					} else if passiveErr == nil && boundaryReachesHead {
						// Issue #5638: the acknowledged boundary reaches HEAD --
						// every commit since it was empty, so nothing unreviewed
						// remains. Same withholding contract as the passive
						// sibling: no authority, live lineages stay visible, and
						// any earlier failure kept the offer.
						native.Action, native.Replayability = reviewtransaction.TargetStatusActionStop, reviewtransaction.ReplayabilityNotReplayable
					}
				}
			}
		} else {
			native, liveSnapshot, err = reviewtransaction.AssessTargetStatusWithSnapshot(ctx, root, reviewtransaction.TargetStatusRequest{
				Target: target, LineageID: *lineage, PrePR: prePR,
			})
			if err != nil {
				return fmt.Errorf("assess negotiated review target: %w", err)
			}
		}
		if selectedBaseTree != "" && native.Projection.BaseTree != selectedBaseTree {
			return errors.New("--base-tree does not identify an exact Git tree object")
		}
		if hydratedIntendedScope && (native.Applicability != reviewtransaction.TargetApplicabilityCurrent || native.LineageID != requestedLineage) {
			intendedScope, err = reviewIntendedUntrackedScopeForTarget(ctx, builder, untrackedScope, intendedUntracked, expectedUntrackedInventory)
			if err != nil {
				return reviewPreflightError(err)
			}
			target.IntendedUntracked = intendedScope.Intended
			native, liveSnapshot, err = reviewtransaction.AssessTargetStatusWithSnapshot(ctx, root, reviewtransaction.TargetStatusRequest{
				Target: target, LineageID: *lineage, PrePR: prePR,
			})
			if err != nil {
				return fmt.Errorf("reassess negotiated review target: %w", err)
			}
		}
		// For the same bound correction, the frozen empty selection is the
		// decision, not a missing live declaration (#6058, #6225).
		var frozenEmptyTarget *reviewtransaction.Snapshot
		if native.State == reviewtransaction.StateCorrectionRequired {
			frozenEmptyTarget = frozenEmptyCorrectionTarget
		} else if frozenCommittedEscalation != nil && intendedScope.NeedsSelection &&
			native.State == reviewtransaction.StateEscalated && native.Revision == frozenCommittedEscalation.Revision &&
			native.Escalation != nil && native.Escalation.Cause == reviewRejectedValidatorCause &&
			liveSnapshot.CandidateTree == frozenCommittedEscalation.State.CurrentSnapshot.CandidateTree {
			// The rejected snapshot is the fix diff: its tree identifies the
			// rejected candidate, but only the initial snapshot names the range.
			frozenEmptyTarget = &frozenCommittedEscalation.State.InitialSnapshot
		}
		// guard:population committed-correction-frozen-exclusion too-loose: only a current, stop-routed target of the bound lineage with the same kind, base, projection, and empty selection can reuse the exclusion. Validator rejection still requires the exact committed candidate above; recovery does not inherit the exclusion.
		if frozenEmptyTarget != nil && !intendedScope.Declared &&
			native.Applicability == reviewtransaction.TargetApplicabilityCurrent &&
			native.LineageID == requestedLineage && native.Action == reviewtransaction.TargetStatusActionStop &&
			native.Projection.Kind == frozenEmptyTarget.Kind &&
			native.Projection.BaseTree == frozenEmptyTarget.BaseTree &&
			native.Projection.Projection == frozenEmptyTarget.Projection &&
			len(native.Projection.IntendedUntracked) == 0 {
			intendedScope.Declared = true
			intendedScope.NeedsSelection = false
		}
		result := newReviewTargetStatusResultForContract(native, *contract)
		if *nonBlockingFindings {
			if result.NonBlockingFindings, err = reviewStatusNonBlockingFindings(ctx, root, native); err != nil {
				return err
			}
		}
		result.intendedUntracked = intendedScope
		result.committedRangeBaseRef = derivedBaseRef
		result.startOptions = startOptions
		result.passiveDeltaAfterAcknowledgement = passiveDeltaIdentity != "" && native.TargetIdentity == passiveDeltaIdentity &&
			native.Action == reviewtransaction.TargetStatusActionStop
		result.acknowledgedBoundaryReachesHead = boundaryReachesHead &&
			native.Action == reviewtransaction.TargetStatusActionStop
		// Issue #4040: publish the digest once, here, before every path that
		// could suppress it — the compact-reviewing replacement immediately
		// below (which deliberately zeros Digest for the #1972 fail-closed
		// recover read; do NOT touch that), newReviewNextTransition, and the
		// rdd_disabled guard. Ordering does the work, not a new condition.
		// `intendedUntrackedInventoryDigest` hashes a domain tag even for an
		// empty population, so this is always non-empty for a projection
		// that inspects untracked files; the staged branch above never
		// resolves intendedScope through intendedUntrackedScopeForTarget, so
		// its Digest stays the zero value and `omitempty` drops the key.
		if *contract == ReviewIntegrationContractV2 {
			result.EligibleUntrackedInventory = intendedScope.Digest
		}
		// Explicit reviewing resume keeps the immutable scope that the reviewer
		// artifacts bind, rather than asking live workspace drift to select one.
		// The same holds when the live target still equals the frozen one: an
		// exclude declaration froze no intended path, so it is indistinguishable
		// from an undeclared scope and STATUS used to ask for it again on every
		// re-entry (#3120). The reviewing authority already holds that decision.
		if native.Decision.FrozenReviewing ||
			native.Applicability == reviewtransaction.TargetApplicabilityCurrent && native.State == reviewtransaction.StateReviewing &&
				native.AuthorityVersion == reviewtransaction.AuthorityVersionCompact && !intendedScope.Declared {
			intendedScope = reviewIntendedUntrackedScope{
				Intended: append([]string{}, native.Projection.IntendedUntracked...), Declared: true,
			}
			result.intendedUntracked = intendedScope
		}
		// STATUS renders the core's executable decision, never the raw spelling
		// the CLI parsed.
		selector.Kind, selector.Projection = result.decision.Selector.Kind, result.decision.Selector.Projection
		if result.decision.Selector.BaseRef != "" {
			selector.BaseRef = result.decision.Selector.BaseRef
		} else if native.Projection.Kind == reviewtransaction.TargetBaseDiff {
			selector.BaseRef = native.Projection.BaseTree
		}
		selector.WorkspaceOverlay = result.decision.Selector.Kind == reviewtransaction.TargetBaseWorkspaceOverlay
		selector.Recovery = result.decision.RecoverySelector
		selector.SelectorFreeAccountingOnlyRecovery = result.decision.SelectorFreeAccountingOnlyRecovery
		if *actionEligibility || *nextTransition {
			mode, modeErr := reviewModeStatus(ctx, root)
			if modeErr != nil {
				return modeErr
			}
			result.repositoryRoot, result.rddMode, result.rddModeResolved = root, mode, true
		}
		if native.Applicability == reviewtransaction.TargetApplicabilityCorrupted &&
			native.Action == reviewtransaction.TargetStatusActionRepairAuthority {
			repair, repairErr := reviewtransaction.AssessAuthorityRepairAtRepositoryRoot(ctx, root)
			if repairErr != nil {
				return fmt.Errorf("assess classified authority repair: %w", repairErr)
			}
			result.Repair = repair
			// Wave 6 (rdd-closure-disposition-execution / "Reachable Through
			// the Negotiated Transition Route"): mirrors `review repair
			// --preflight`'s own read-only prediction (review_repair.go) —
			// actor/reason stay empty so nothing maintainer-specific is ever
			// derived here, and a derivation refusal is never propagated (no
			// eligible edge this round is not a status-assembly error).
			if plan, planErr := reviewtransaction.DeriveAuthorityDispositionPlanAtRepo(ctx, root, "", ""); planErr == nil && reviewtransaction.AdmitAuthorityDispositionClosure(plan) == nil {
				result.Disposition = &ReviewRepairDispositionProviderInputs{
					PlanDigest: plan.PlanDigest, AuthorityInventoryRevision: plan.AuthorityInventoryRevision,
					SeedLineageID: plan.SeedSet[0], SeedExpectedRevision: plan.ExpectedRevisions[plan.SeedSet[0]],
				}
			}
		}
		if *actionEligibility {
			result.Eligibility = newReviewActionEligibility(result)
		}
		var compactAuthority *reviewStatusCompactAuthority
		var blockedProviderRoleDispatch error
		if *nextTransition {
			artifacts := []ReviewTransitionArtifact{}
			repositoryContext := ""
			var captureContext *reviewCaptureContext
			var acknowledgement *reviewtransaction.ApprovedCompactAcknowledgement
			var validationRequest *reviewtransaction.TargetedValidationRequest
			var correctionRequest *reviewtransaction.CorrectionPlanRequest
			providerRole := reviewProviderRole("")
			capturedProviderTargetedValidator := false
			capturedProviderTargetedValidatorInconclusive := false
			correctionForecasted := false
			lensContextBudgetExceeded := false
			correctionContextBudgetExceeded := false
			var correctionReleaseEligibility *reviewtransaction.CompactAbandonEligibility
			var unachievableLensAttempts []reviewtransaction.CompactUnachievableLensAttempt
			var artifactErr error
			if native.Applicability == reviewtransaction.TargetApplicabilityCurrent && native.AuthorityVersion == reviewtransaction.AuthorityVersionCompact {
				store, storeErr := reviewtransaction.CompactAuthoritativeStore(ctx, root, native.LineageID)
				if storeErr != nil {
					artifactErr = storeErr
				} else {
					record, loadErr := store.LoadContext(ctx)
					if loadErr != nil {
						artifactErr = loadErr
					} else {
						compactAuthority = &reviewStatusCompactAuthority{
							OriginalChangedLines:   record.State.OriginalChangedLines,
							CorrectionBudget:       record.State.CorrectionBudget,
							CorrectionBudgetPolicy: record.State.CorrectionBudgetPolicy,
						}
						if selector.SelectorFreeAccountingOnlyRecovery && record.State.FrozenPolicyContent == nil {
							return reviewRecoveryStatusRefusal("accounting-only recovery has no frozen policy content")
						}
						if result.Authority != nil {
							result.Authority.CapturePhaseRevision = record.State.CapturePhaseRevision
						}
						if _, viewErr := record.State.CompactReviewView(); viewErr != nil {
							artifactErr = fmt.Errorf("derive compact STATUS semantics from admitted authority: %w", viewErr)
						}
						if pending, present := reviewtransaction.PendingApprovedCompactAcknowledgement(record); present {
							acknowledgement = &pending
						}
						correctionForecasted = record.State.State == reviewtransaction.StateCorrectionRequired && record.State.ProposedCorrectionLines != nil
						if artifactErr == nil && record.State.State == reviewtransaction.StateCorrectionRequired && !record.State.CorrectionAttemptConsumed() {
							request, requestErr := reviewtransaction.BuildCorrectionPlanRequest(record.State, record.State.CapturePhaseRevision)
							if requestErr != nil {
								artifactErr = requestErr
								if errors.Is(requestErr, reviewtransaction.ErrCorrectionPlanRequestUnbuildable) {
									if eligibility, err := reviewtransaction.InspectCompactPristineAbandonment(ctx, root, native.LineageID); err == nil {
										correctionReleaseEligibility = &eligibility
									}
								}
							} else {
								correctionRequest = &request
							}
						}
						// Native already routed a recovery-bound target away from
						// validation, so no validation request is built for it: the
						// envelope binds its repository context to the one transition
						// it emits, never to a validation it does not offer (#3961).
						if artifactErr == nil && correctionForecasted && native.Action != reviewtransaction.TargetStatusActionRecover {
							request, requestErr := reviewtransaction.BuildTargetedValidationRequestFromSnapshot(ctx, root, record.State, record.State.CapturePhaseRevision, liveSnapshot)
							if requestErr != nil {
								artifactErr = requestErr
							} else {
								validationRequest = &request
								result.ValidationRequest = validationRequest
								// The correction-stage sibling of the lens probe
								// below (:1287): the validator request STATUS just
								// built is not what the validator is finally handed
								// -- that assembly adds the corrected snapshot's
								// materialized evidence and the unbounded finding
								// text -- so only assembling it for real answers
								// whether this offer can be satisfied (#4680).
								correctionContextBudgetExceeded = reviewCorrectionContextBudgetExhausted(ctx, root, record.State, record.State.CapturePhaseRevision)
								if correctionContextBudgetExceeded {
									// Read-only, lock-free and written nowhere:
									// the same prediction the capture-time
									// narration renders, taken here so the stop
									// can carry the concrete release (#4680).
									if eligibility, inspectErr := reviewtransaction.InspectCompactPristineAbandonment(ctx, root, record.State.LineageID); inspectErr == nil {
										correctionReleaseEligibility = &eligibility
									}
								}
							}
						}
						if artifactErr == nil && *contract == ReviewIntegrationContractV2 && (record.State.State == reviewtransaction.StateCorrectionRequired || record.State.State == reviewtransaction.StateValidating) {
							contextTarget := record.State.CurrentSnapshot.Identity
							if validationRequest != nil {
								contextTarget = validationRequest.CorrectionTargetIdentity
								repositoryContext, artifactErr = reviewtransaction.DeriveReviewRepositoryContextHandle(ctx, root, reviewtransaction.ReviewRepositoryContextBinding{
									LineageID: record.State.LineageID, TargetIdentity: contextTarget, Revision: record.State.CapturePhaseRevision,
								})
							} else {
								repositoryContext, artifactErr = reviewtransaction.DeriveReviewRepositoryContextHandle(ctx, root, reviewtransaction.ReviewRepositoryContextBinding{
									LineageID: record.State.LineageID, TargetIdentity: contextTarget, Revision: record.State.CapturePhaseRevision,
								})
							}
							if artifactErr == nil {
								result.RepositoryContext = &ReviewRepositoryContextReference{
									Capability: reviewtransaction.ReviewRepositoryContextCapability, Handle: repositoryContext,
									Revision: record.State.CapturePhaseRevision, TargetIdentity: contextTarget,
								}
							}
						}
						if artifactErr == nil && record.State.State == reviewtransaction.StateReviewing {
							unachievableLensAttempts = record.State.UnachievableLensAttempts
							artifacts, artifactErr = discoverCapturedReviewerArtifacts(ctx, root, store.Dir, record.State, record.State.CapturePhaseRevision)
							if artifactErr == nil && len(artifacts) != len(record.State.SelectedLenses) {
								// Only the probe's deterministic verdict stops STATUS: an unproven
								// probe says nothing about artifacts that just verified, so it must
								// never become a terminal captured-artifact failure (issue #3367).
								lensContextBudgetExceeded = reviewLensContextStatusBudgetExhausted(ctx, root, record.State, record.State.CapturePhaseRevision, runtime)
							}
							if artifactErr == nil && !lensContextBudgetExceeded {
								repositoryContext, artifactErr = reviewtransaction.DeriveReviewRepositoryContextHandle(ctx, root, reviewtransaction.ReviewRepositoryContextBinding{
									LineageID: record.State.LineageID, TargetIdentity: record.State.InitialSnapshot.Identity, Revision: record.State.CapturePhaseRevision,
								})
								if artifactErr == nil && *contract == ReviewIntegrationContractV2 {
									result.RepositoryContext = &ReviewRepositoryContextReference{
										Capability: reviewtransaction.ReviewRepositoryContextCapability, Handle: repositoryContext,
										Revision: record.State.CapturePhaseRevision, TargetIdentity: record.State.InitialSnapshot.Identity,
									}
								}
							}
							if artifactErr == nil && !lensContextBudgetExceeded {
								contextBuilder := reviewtransaction.SnapshotBuilder{Repo: root}
								frozen, frozenErr := contextBuilder.FrozenCandidateContext(ctx, record.State.InitialSnapshot)
								if frozenErr == nil && *contract == ReviewIntegrationContractV1 {
									frozen, frozenErr = contextBuilder.WithLegacyCandidateDiff(ctx, record.State.InitialSnapshot, frozen)
								}
								if frozenErr != nil {
									artifactErr = frozenErr
								} else {
									captureContext, artifactErr = newReviewCaptureContext(record.State, record.State.CapturePhaseRevision, frozen)
									if artifactErr == nil && result.Frozen != nil {
										digest, digestErr := frozenManifestDigestForProjection(frozen.ChangedPathManifest, result.Projection.Paths)
										artifactErr = digestErr
										if *contract == ReviewIntegrationContractV2 {
											result.Frozen.ChangedPathManifestSHA256 = digest
										}
									}
								}
							}
						}
						if artifactErr == nil && record.State.State != reviewtransaction.StateReviewing {
							artifacts, artifactErr = discoverCapturedReviewerArtifacts(ctx, root, store.Dir, record.State, record.State.CapturePhaseRevision)
						}
						if artifactErr == nil {
							// OpenCode relays Go-issued role tasks through its live
							// transport; the pi host relay collects the same roles
							// through the printed materialize + submission route.
							// Both discover pending roles identically here.
							var dispatchErr error
							if runtime == "" && record.State.RuntimeAgent != "" {
								// The lineage froze its runtime at START, so a STATUS
								// that omits --agent still binds every lens, refuter,
								// and validator slot to the runtime driving it: Pi
								// under its relay handshake, else the frozen one
								// (#3805, #4808). A record without the field keeps
								// the manual route.
								recorded, recordedErr := reviewRuntimeWithImmutableTransport(string(reviewEffectiveRuntime("", record.State.RuntimeAgent)))
								if recordedErr == nil {
									runtime = recorded
								} else if *contract == ReviewIntegrationContractV2 && errors.Is(recordedErr, errReviewOpenCode241Dispatch) {
									// Discover pending non-lens roles without enabling Task dispatch.
									dispatchErr = recordedErr
								}
							}
							providerRoleHost := dispatchErr != nil || runtime == model.AgentOpenCode || reviewProviderHostRelayMaterializeRuntime(runtime) || reviewProviderCaptureRuntime(runtime)
							if providerRoleHost && record.State.State == reviewtransaction.StateReviewing && len(artifacts) == len(record.State.SelectedLenses) {
								_, readErr := readCapturedProviderRefuterResult(ctx, root, store.Dir, record.State, record.State.CapturePhaseRevision)
								switch {
								case readErr == nil:
								case errors.Is(readErr, errReviewProviderRefuterResultNotCaptured):
									providerRole = reviewerprovider.RoleRefuter
								case errors.Is(readErr, errReviewProviderRefuterNotRequired):
								default:
									artifactErr = readErr
								}
							}
							if validationRequest != nil {
								_, readErr := readCapturedProviderTargetedValidatorResult(ctx, root, store.Dir, record.State, record.State.CapturePhaseRevision)
								switch {
								case readErr == nil:
									capturedProviderTargetedValidator = true
								case errors.Is(readErr, errReviewProviderTargetedValidatorResultNotCaptured):
									// OpenCode and the pi host relay are the
									// host-mediated providers. When no current slot
									// exists, they receive the Go-issued task that can
									// fill one; a readable occupied slot is
									// provider-generic.
									if providerRoleHost {
										providerRole = reviewerprovider.RoleTargetedValidator
									}
								case errors.Is(readErr, errReviewTargetedValidationInconclusive):
									// A host-mediated runtime must never be handed the
									// generic "author the validation yourself" form: only
									// Go may run its validator. It gets the same Go-issued
									// role task an unoccupied slot gets, and the capture
									// vacates the non-verdict occupant before publishing.
									if providerRoleHost {
										providerRole = reviewerprovider.RoleTargetedValidator
									}
									// A captured result whose evidence reports the
									// frozen trees could not be inspected is not a
									// verdict and not corruption: the bytes are exactly
									// what the provider produced, no state transitioned,
									// and the correction attempt was never consumed.
									// Its continuation is the opposite of an
									// unverifiable slot's -- restore validator access
									// and run the same validation again -- so it must
									// not be routed as unverifiable evidence (#3378).
									capturedProviderTargetedValidatorInconclusive = true
								default:
									// An unreadable or inadmissible captured slot is
									// unverifiable evidence, never silent continuation.
									artifactErr = readErr
								}
							}
							if dispatchErr != nil && providerRole != "" {
								blockedProviderRoleDispatch = dispatchErr
								providerRole = ""
							}
						}
					}
				}
			}
			startLineage := strings.TrimSpace(*lineage)
			startTargetIdentity := native.TargetIdentity
			if native.Action == reviewtransaction.TargetStatusActionStart {
				startLineage, err = reviewStatusStartLineage(ctx, root, startTargetIdentity, *lineage, *recoverySuccessor)
				if err != nil {
					return fmt.Errorf("select STATUS atomic START lineage: %w", err)
				}
			}
			if lensContextBudgetExceeded || correctionContextBudgetExceeded {
				result.Action = reviewtransaction.TargetStatusActionStop
				result.Replayability = reviewtransaction.ReplayabilityManualActionRequired
				if *actionEligibility {
					result.Eligibility = newReviewActionEligibility(result)
				}
			}
			input := reviewNextTransitionInput{Gate: reviewtransaction.GateKind(*gate), Successor: *recoverySuccessor, Reason: *recoveryReason, Actor: *recoveryActor, Authorization: *recoveryAuthorization, RepairActor: *repairActor, RepairReason: *repairReason, RepairAuthorization: *repairAuthorization, StartLineage: startLineage, RuntimeAgent: runtime, ProviderRole: providerRole, CapturedProviderTargetedValidator: capturedProviderTargetedValidator, CapturedProviderTargetedValidatorInconclusive: capturedProviderTargetedValidatorInconclusive, Contract: *contract, RepositoryContext: repositoryContext, Acknowledgement: acknowledgement, ValidationRequest: validationRequest, CorrectionRequest: correctionRequest, CorrectionForecasted: correctionForecasted, CaptureContext: captureContext, Selector: selector, IntendedUntracked: intendedScope, RDDMode: result.rddMode, RDDModeResolved: result.rddModeResolved, LensContextBudgetExceeded: lensContextBudgetExceeded, CorrectionContextBudgetExceeded: correctionContextBudgetExceeded, CorrectionReleaseEligibility: correctionReleaseEligibility, UnachievableLensAttempts: unachievableLensAttempts}
			var transition ReviewNextTransition
			input.RecoveryInputsProvided = reviewFlagWasProvided(flags, "recovery-authorization") || reviewFlagWasProvided(flags, "recovery-actor") || reviewFlagWasProvided(flags, "recovery-reason")
			transition = newReviewNextTransition(result, native.SelectedLenses, artifacts, artifactErr, input)
			// Resolve only a natively legal, representable recovery. Collection
			// and stop routes for missing target selectors keep their precedence.
			if native.Action == reviewtransaction.TargetStatusActionRecover &&
				(transition.ReasonCode == "recovery_authorization_required" || transition.Execute != nil && transition.Execute.Operation == "review.recover") {
				binding := ReviewTransitionBinding{LineageID: native.LineageID, Revision: native.Revision, TargetIdentity: result.TargetIdentity}
				if input.RecoveryInputsProvided && !input.recoveryAuthorized(binding) {
					return reviewRecoveryStatusRefusal("explicit recovery authorization requires the complete exact successor, actor, reason, and authorization binding")
				}
				input.Successor, err = reviewStatusRecoverySuccessor(ctx, root, binding, input.Successor)
				if err != nil {
					return err
				}
				transition = newReviewNextTransition(result, native.SelectedLenses, artifacts, artifactErr, input)
			}
			// Only an OpenCode-driven STATUS seals a handle. When sealing failed,
			// an unsafe key is an environment fault with its own repair, not a
			// lifecycle stop; every other runtime never consults the key.
			if runtime == model.AgentOpenCode && transition.ReasonCode == "captured_artifacts_unverifiable" {
				if keyErr := reviewtransaction.ReviewRepositoryContextKeyHealth(); keyErr != nil {
					return reviewPreflightRefusal(reviewRepositoryContextKeyUnsafeReason, keyErr)
				}
			}
			result.NextTransition = &transition
			providerTargetedValidation := (transition.ReasonCode == "targeted_validation_required" || transition.ReasonCode == reviewInconclusiveTargetedValidationReason) &&
				transition.Collect != nil && len(transition.Collect.Inputs) == 1 && transition.Collect.Inputs[0].ProviderTask != nil
			if reviewTransitionValidationRequest(&transition) == nil && !providerTargetedValidation {
				result.ValidationRequest = nil
			}
			// A negotiated invocation is the machine surface end to end: the
			// stdout JSON envelope carries every routing fact (kind,
			// reason_code, forecast), and a successful operation writes zero
			// bytes to stderr. gentle-pi fails closed (UNEXPECTED_STDERR) on
			// any stderr a successful native process writes, so the Tier C
			// stop narration that used to print here was removed rather than
			// allowlisted downstream. The registered Tier C statements remain
			// in review_narration.go as the human-surface vocabulary source.
		}
		// The current status schema is emitted unconditionally for contract v2:
		// newReviewTargetStatusResultForContract already resolved
		// result.Schema from the ReviewIntegrationStatusSchema alias, so no
		// per-request bump is needed here anymore.
		if intendedScope.NeedsSelection &&
			(result.NextTransition == nil || result.NextTransition.Kind != reviewNextTransitionStop || result.NextTransition.ReasonCode != "rdd_disabled") {
			transition := reviewIntendedUntrackedCollection(result, intendedScope, runtime, requestedLineage)
			result.NextTransition = &transition
		}
		// v1 envelopes keep their pinned schema; only v2 projects the root action.
		if *contract == ReviewIntegrationContractV2 {
			result.Action = reviewRootActionForTransition(result.Action, result.NextTransition)
		}
		if err := reviewStatusStartOptionsUnapplied(startOptions, result.NextTransition, *contract); err != nil {
			return reviewPreflightError(err)
		}
		// Keep the ordinary selector, budget, evidence and terminal routing.
		// Only a pending role whose Task was withheld replaces the manual stop.
		if blockedProviderRoleDispatch != nil && result.NextTransition != nil && result.NextTransition.ReasonCode == "manual_intervention_required" {
			return reviewPreflightRefusal(reviewImmutableTransportUnsupportedReason, blockedProviderRoleDispatch)
		}
		if *contract == ReviewIntegrationContractV2 && result.NextTransition != nil {
			// The forecast is structural only: it rides the v2 envelope's
			// `forecast` field and is never narrated to stderr, because a
			// successful negotiated operation must stay byte-silent there.
			forecast := newReviewForecast(*result.NextTransition)
			if result.NextTransition.Kind == reviewNextTransitionStop && result.NextTransition.ReasonCode == "native_stop_required" &&
				result.rddMode.Enabled() && native.Action == reviewtransaction.TargetStatusActionStop &&
				result.Applicability == reviewtransaction.TargetApplicabilityCurrent &&
				requestedLineage != "" && result.Authority != nil && requestedLineage == result.Authority.LineageID &&
				result.Escalation != nil && result.Escalation.Cause == reviewRejectedValidatorCause {
				forecast.Steps[0].Description += ". " + reviewRejectedValidatorPreflightGuidance(root, "this STATUS's authority.lineage_id and authority.revision")
			}
			result.Forecast = &forecast
		}
		var validationErr error
		if compactAuthority != nil {
			validationErr = result.validateWithCompactAuthority(compactAuthority)
		} else {
			validationErr = result.Validate()
		}
		if validationErr != nil {
			return fmt.Errorf("validate negotiated review status: %w", validationErr)
		}
		if *contract == ReviewIntegrationContractV1 {
			// Keep disposition available for routing/validation above, but the
			// frozen v1 wire contract has no disposition field.
			result.Disposition = nil
			// Validate the full manifest identity before projecting the frozen
			// v1 wire shape. Never alter the stored evidence or routing inputs.
			if result.NextTransition != nil && result.NextTransition.Collect != nil {
				for index := range result.NextTransition.Collect.Inputs {
					input := &result.NextTransition.Collect.Inputs[index]
					if input.ChangedPathManifest != nil {
						manifest := append([]reviewtransaction.ChangedPathManifestEntry{}, (*input.ChangedPathManifest)...)
						for entry := range manifest {
							manifest[entry].Generated = false
						}
						input.ChangedPathManifest = &manifest
					}
				}
			}
		}
		return encodeReviewJSON(stdout, result)
	}
	if reviewStatusStartOptionsDeclared(args) {
		return reviewPreflightError(errors.New("review status --request-context, --escalate-item, and --escalate-reason preflight a negotiated START, so they require --contract and --next-transition; rerun `gentle-ai review status --contract " + ReviewIntegrationContractV2 + " --next-transition` with them"))
	}
	if *actionEligibility || *nextTransition {
		return errors.New(reviewContractRequiredForActionEligibilityReason)
	}
	if *nonBlockingFindings {
		return errors.New(reviewNonBlockingFindingsRequiresContractReason)
	}
	if strings.TrimSpace(*runtimeAgent) != "" || strings.TrimSpace(*repositoryContextHandle) != "" || strings.TrimSpace(*baseRef) != "" || strings.TrimSpace(*baseTree) != "" || committedOnlyProvided || *workspaceOverlay || *projection != string(reviewtransaction.ProjectionWorkspace) || *gate != string(reviewtransaction.GatePreCommit) || *recoverySuccessor != "" || *recoveryReason != "" || *recoveryActor != "" || *recoveryAuthorization != "" || *repairActor != "" || *repairReason != "" || *repairAuthorization != "" || reviewIntendedUntrackedDeclared(untrackedScope, intendedUntracked, expectedUntrackedInventory) {
		return errors.New(reviewStatusTargetSelectorsRequireContractReason)
	}
	root, err := reviewtransaction.PrepareReviewRepositoryRoot(ctx, *cwd)
	if err != nil {
		return fmt.Errorf("resolve review repository root: %w", err)
	}
	var report reviewtransaction.AuthorityStatusReport
	if trimmedLineage := strings.TrimSpace(*lineage); trimmedLineage != "" {
		report, err = reviewtransaction.InventoryAuthorityForLineage(ctx, root, trimmedLineage)
	} else {
		report, err = reviewtransaction.InventoryAuthority(ctx, root)
	}
	if err != nil {
		return fmt.Errorf("inventory review authority: %w", err)
	}
	return encodeReviewJSON(stdout, report)
}

// reviewFreshAtomicTargetStatus projects a frozen target into the only status
// decision a selector-free fresh compact START needs. It deliberately has no
// authority view: CreateOrReplayAtomicStart owns the exact-lineage decision.
func reviewFreshAtomicTargetStatus(target reviewtransaction.Target, snapshot reviewtransaction.Snapshot) reviewtransaction.TargetStatusResult {
	action, replayability := reviewFreshStatusPreflight(snapshot)
	projection := reviewtransaction.TargetProjectionStatus{
		Kind: snapshot.Kind, Projection: facadeProjection(snapshot.Projection), BaseTree: snapshot.BaseTree,
		InitialReviewTree: snapshot.CandidateTree, CurrentCandidateTree: snapshot.CandidateTree,
		PathsDigest: snapshot.PathsDigest, Paths: append([]string{}, snapshot.Paths...),
		IntendedUntracked: append([]string{}, snapshot.IntendedUntracked...), IntendedUntrackedProof: snapshot.IntendedUntrackedProof,
		InitialSnapshotIdentity: snapshot.Identity, CurrentSnapshotIdentity: snapshot.Identity,
	}
	return reviewtransaction.TargetStatusResult{
		Applicability: reviewtransaction.TargetApplicabilityUnrelated,
		Action:        action, Replayability: replayability,
		TargetIdentity: snapshot.Identity, Projection: projection, CandidateLineageIDs: []string{},
		Decision: reviewtransaction.TargetStatusDecision{
			CandidateRelation:  reviewtransaction.TargetApplicabilityUnrelated,
			SemanticTransition: action,
			TargetIdentity:     snapshot.Identity, Selector: target,
		},
	}
}

// reviewDerivedRangeOutcome says what the selectorless committed-range
// derivation resolved for this fresh workspace.
type reviewDerivedRangeOutcome int

const (
	// derivedRangeNone: no derivation happened; the caller keeps the live
	// current-changes candidate and its base-selection fallback.
	derivedRangeNone reviewDerivedRangeOutcome = iota
	// derivedRangeCandidate: snapshot/target hold the effective candidate --
	// the full committed range, or the delta since the acknowledged boundary
	// when the boundary walk found one with a non-passive delta (issue #5638).
	derivedRangeCandidate
	// derivedRangeBoundaryReachesHead: every commit since the acknowledged
	// boundary was empty, so nothing unreviewed remains between the boundary
	// and HEAD. snapshot/target still hold the full-range candidate so the
	// pending-lineage and occupancy guards keep evaluating truthfully; the
	// caller turns the fresh offer into the acknowledged_boundary_reaches_head
	// stop and never hides a live lineage.
	derivedRangeBoundaryReachesHead
)

// reviewDerivedCommittedRangeSnapshot resolves an empty selectorless workspace
// to the unique committed range before classification. The result is the
// effective STATUS candidate, not a second transition-only identity. Ambiguous
// or empty ranges retain the existing base-selection fallback. When the
// acknowledged-boundary walk (issue #5638) finds a consumed first-parent
// ancestor with a non-passive delta, the effective candidate is the delta
// since that boundary -- its --base-ref names the boundary commit -- and every
// walk failure, passive delta, or beyond-window boundary keeps the full-range
// candidate exactly as before.
func reviewDerivedCommittedRangeSnapshot(ctx context.Context, root string, builder reviewtransaction.SnapshotBuilder, live reviewtransaction.Snapshot, target reviewtransaction.Target) (reviewtransaction.Snapshot, reviewtransaction.Target, reviewDerivedRangeOutcome) {
	if live.Kind != reviewtransaction.TargetCurrentChanges || len(live.Paths) != 0 {
		return reviewtransaction.Snapshot{}, reviewtransaction.Target{}, derivedRangeNone
	}
	base, err := reviewtransaction.ResolveCommittedRangeBase(ctx, root)
	if err != nil || base == "" {
		return reviewtransaction.Snapshot{}, reviewtransaction.Target{}, derivedRangeNone
	}
	derivedTarget := reviewtransaction.Target{
		Kind: reviewtransaction.TargetBaseDiff, BaseRef: base,
		IntendedUntracked: append([]string{}, target.IntendedUntracked...),
	}
	snapshot, err := builder.BuildStoredSnapshot(ctx, derivedTarget)
	if err != nil || len(snapshot.Paths) == 0 {
		// Empty commits and ambiguous ranges retain the base-selection fallback.
		return reviewtransaction.Snapshot{}, reviewtransaction.Target{}, derivedRangeNone
	}
	// Issue #5638: the reviewed boundary advances on acknowledgement. A
	// non-passive delta from the nearest acknowledged ancestor is the whole
	// change actually attributable to the session; everything else -- walk
	// failure, no boundary, passive delta, or beyond-window -- keeps the
	// full-range candidate and its existing suppression paths.
	if boundary, ok, boundaryErr := reviewtransaction.AcknowledgedBoundaryCommit(ctx, root, snapshot); boundaryErr == nil && ok {
		if len(boundary.DeltaPaths) == 0 {
			return snapshot, derivedTarget, derivedRangeBoundaryReachesHead
		}
		if !boundary.Passive {
			deltaTarget := reviewtransaction.Target{
				Kind: reviewtransaction.TargetBaseDiff, BaseRef: boundary.Commit,
				IntendedUntracked: append([]string{}, target.IntendedUntracked...),
			}
			deltaSnapshot, deltaErr := builder.BuildStoredSnapshot(ctx, deltaTarget)
			if deltaErr == nil && len(deltaSnapshot.Paths) > 0 {
				return deltaSnapshot, deltaTarget, derivedRangeCandidate
			}
			// A delta rebuild failure keeps the full-range offer; START's own
			// gates still decide on it.
		}
	}
	return snapshot, derivedTarget, derivedRangeCandidate
}

// reviewFreshStatusPreflight makes the fresh, store-free STATUS classification
// agree with START before a review.start transition is emitted. The transition
// builder continues to own the published stop reason codes.
func reviewFreshStatusPreflight(snapshot reviewtransaction.Snapshot) (reviewtransaction.TargetStatusAction, reviewtransaction.Replayability) {
	if snapshot.Kind == reviewtransaction.TargetBaseWorkspaceOverlay && snapshot.Projection == reviewtransaction.ProjectionStaged ||
		snapshot.Kind == reviewtransaction.TargetBaseDiff && reviewStartEmptyCandidateScope(snapshot) {
		return reviewtransaction.TargetStatusActionStop, reviewtransaction.ReplayabilityManualActionRequired
	}
	return reviewtransaction.TargetStatusActionStart, reviewtransaction.ReplayabilityNotReplayable
}

// reviewStartEmptyCandidateScope is shared by fresh STATUS and START so neither
// surface can offer or create an empty current-changes or base-diff review.
func reviewStartEmptyCandidateScope(snapshot reviewtransaction.Snapshot) bool {
	return len(snapshot.Paths) == 0 &&
		(snapshot.Kind == reviewtransaction.TargetCurrentChanges || snapshot.Kind == reviewtransaction.TargetBaseDiff)
}

// reviewStatusRecoverySuccessor selects one exact name, never an available
// suffix. The core's compact discovery scope diagnoses ownership; only it decides retry equality
// and commits the edge under its lock. A conflict is not permission to fork.
func reviewStatusRecoverySuccessor(ctx context.Context, root string, binding ReviewTransitionBinding, requested string) (string, error) {
	successor := strings.TrimSpace(requested)
	if successor == "" {
		var err error
		successor, err = reviewAtomicStartLineage(ctx, root, binding.TargetIdentity)
		if err != nil {
			return "", err
		}
	}
	if !validReviewIntegrationLineage(successor) || successor == binding.LineageID {
		return "", reviewRecoveryStatusRefusal("recovery successor must be a distinct canonical lineage")
	}
	stores, err := reviewtransaction.DiscoverCompactStores(ctx, root)
	if err != nil {
		return "", err
	}
	for _, store := range stores {
		record, loadErr := store.LoadContext(ctx)
		if loadErr != nil {
			// Match scanCompactAuthority: unreadable content on an unrelated
			// branch is absent, but inability to observe authority propagates.
			if reviewtransaction.IsCompactAuthorityOperationalFailure(loadErr) {
				return "", loadErr
			}
			continue
		}
		if record.State.Recovery != nil && record.State.Recovery.PredecessorLineageID == binding.LineageID {
			return "", reviewRecoveryStatusRefusal(fmt.Sprintf("recovery predecessor already has successor %s", record.State.LineageID))
		}
	}
	occupied, err := reviewtransaction.ExactReviewLineageOccupied(ctx, root, successor)
	if err != nil {
		return "", err
	}
	if occupied {
		return "", reviewRecoveryStatusRefusal(fmt.Sprintf("recovery successor %s is occupied", successor))
	}
	return successor, nil
}

func reviewRecoveryStatusRefusal(detail string) error {
	return reviewPreflightError(fmt.Errorf("%s; inspect the existing authority with the requested repository as the working directory; re-run: gentle-ai review inspect-authority", detail))
}

func RunReviewRecover(args []string, stdout io.Writer) error {
	if err := validateReviewTransitionSelectorFlagCounts(args, "review.recover"); err != nil {
		return err
	}
	flags := newReviewFlagSet("review recover", stdout, "Create an auditable successor authority without changing its predecessor.")
	cwd := flags.String("cwd", ".", "repository path")
	predecessor := flags.String("predecessor-lineage", "", "explicit predecessor lineage")
	expected := flags.String("expected-predecessor-revision", "", "exact predecessor revision")
	successor := flags.String("successor-lineage", "", "identifier for the successor authority this creates; you choose a new one, it only has to differ from every existing lineage")
	disposition := flags.String("disposition", "", "scope_changed, invalidated, or escalated")
	reason := flags.String("reason", "", "recovery reason")
	actor := flags.String("actor", "", "recovery actor")
	projectionFlag := flags.String("projection", "", "successor projection: workspace or staged (default: predecessor projection)")
	authorization := flags.String("maintainer-authorization", "", "exact LF-only gentle-ai.review-recovery-authorization/v1 binding: predecessor_lineage, predecessor_revision, target_identity, optional native successor_lineage, actor, reason")
	policySource := flags.String("policy", "", "optional review policy file")
	focus := flags.String("focus", "reliability", "dominant standard-risk focus; large pure documentation always uses readability")
	baseRef := flags.String("base-ref", "", "optional base revision for immutable base-to-HEAD review")
	committedOnly := flags.Bool("committed-only", false, "acknowledge that --base-ref excludes dirty tracked changes")
	workspaceOverlay := flags.Bool("workspace-overlay", false, "recover an approved base-diff into the exact staged index over --base-ref")
	releaseScope := flags.Bool("release-scope", false, "recover an approved current-changes review into the immutable HEAD first-parent release scope")
	var untrackedScope, expectedUntrackedInventory reviewSingleValueFlag
	var intendedUntracked reviewRepeatedPathFlag
	flags.Var(&untrackedScope, "untracked-scope", "explicit untracked scope for a current-changes successor: exclude or select (default: inherit the predecessor's frozen declaration)")
	flags.Var(&intendedUntracked, "intended-untracked", "repo-relative untracked path to include; repeat for each path")
	flags.Var(&expectedUntrackedInventory, "expected-untracked-inventory", "sha256 inventory digest from review status")
	if err := parseReviewFlags(flags, args); err != nil {
		return err
	}
	if reviewHelpRequested(args) {
		return nil
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected review recover argument %q", flags.Arg(0))
	}
	if strings.TrimSpace(*predecessor) == "" || strings.TrimSpace(*expected) == "" || strings.TrimSpace(*successor) == "" || strings.TrimSpace(*disposition) == "" {
		return errors.New("review recover requires --predecessor-lineage, --expected-predecessor-revision, --successor-lineage, and --disposition")
	}
	// Self-derived recovery (organic-dx Duty 2): absence of
	// --maintainer-authorization, not its value, is what triggers
	// derivation, so an explicitly-supplied wrong binding never reaches
	// this branch and still refuses downstream exactly as before
	// self-derivation existed (reviewFlagWasProvided is a flags.Visit
	// presence check, not an empty-value check).
	authorizationProvided := reviewFlagWasProvided(flags, "maintainer-authorization")
	if authorizationProvided && (strings.TrimSpace(*reason) == "" || strings.TrimSpace(*actor) == "") {
		return errors.New("review recover requires --reason and --actor when --maintainer-authorization is supplied")
	}
	builder := reviewtransaction.SnapshotBuilder{Repo: *cwd}
	root, err := resolveReviewMutationRoot(context.Background(), *cwd)
	if err != nil {
		return err
	}
	predecessorStore, err := reviewtransaction.CompactAuthoritativeStore(context.Background(), root, *predecessor)
	if err != nil {
		return err
	}
	predecessorRecord, err := predecessorStore.Load()
	if err != nil {
		return fmt.Errorf("load recovery predecessor: %w", err)
	}
	base := strings.TrimSpace(*baseRef)
	baseDiff := predecessorRecord.State.InitialSnapshot.Kind == reviewtransaction.TargetBaseDiff
	overlay := predecessorRecord.State.InitialSnapshot.Kind == reviewtransaction.TargetBaseWorkspaceOverlay
	explicitOverlayBase := overlay && base != "" && !*committedOnly
	stagedScopeOverlay := *workspaceOverlay
	if *releaseScope && (base != "" || *committedOnly || stagedScopeOverlay) {
		return errors.New("--release-scope cannot be combined with --base-ref, --committed-only, or --workspace-overlay")
	}
	if *releaseScope && reviewtransaction.RecoveryDisposition(*disposition) != reviewtransaction.RecoveryScopeChanged {
		return errors.New("--release-scope requires --disposition scope_changed")
	}
	if *releaseScope && predecessorRecord.State.InitialSnapshot.Kind != reviewtransaction.TargetCurrentChanges {
		return errors.New("--release-scope requires a current-changes predecessor")
	}
	if stagedScopeOverlay && (!(baseDiff || overlay && predecessorRecord.State.State == reviewtransaction.StateInvalidated && predecessorRecord.State.InitialSnapshot.Projection == reviewtransaction.ProjectionStaged) || base == "" || *committedOnly || strings.TrimSpace(*projectionFlag) != string(reviewtransaction.ProjectionStaged)) {
		return errors.New("--workspace-overlay recovery requires a base-diff predecessor, --base-ref, and --projection staged without --committed-only")
	}
	if !*releaseScope && !stagedScopeOverlay &&
		(*committedOnly != (base != "")) && !explicitOverlayBase {
		return errors.New("base-diff recovery requires matching --base-ref and --committed-only")
	}
	projection := predecessorRecord.State.InitialSnapshot.Projection
	if selected := strings.TrimSpace(*projectionFlag); selected != "" {
		projection = reviewtransaction.Projection(selected)
		if projection != reviewtransaction.ProjectionWorkspace && projection != reviewtransaction.ProjectionStaged {
			return fmt.Errorf("unsupported review recovery projection %q", selected)
		}
	}
	// Issue #2394: a recovery successor declares scope exactly the way a fresh
	// START does, so it never re-sweeps the worktree either. Issue #3159:
	// inheriting the predecessor's frozen, explicitly authorized declaration
	// is not a sweep — those exact paths were human-selected and frozen into
	// the authority being recovered, and dropping them silently rebinds the
	// successor to a partial candidate. Only the current-changes successor
	// carries the declaration forward; base-diff, overlay, and release
	// scopes never hold intended-untracked paths. Issue #1972: an explicit
	// recovery-time declaration (the same flags START and STATUS accept)
	// overrides inheritance, so the successor target derives from the exact
	// selection STATUS authorized rather than from the predecessor alone.
	declaredSelection := reviewIntendedUntrackedDeclared(untrackedScope, intendedUntracked, expectedUntrackedInventory)
	currentChangesSuccessor := !*releaseScope && !*committedOnly && !stagedScopeOverlay && !overlay && !baseDiff
	if declaredSelection && !currentChangesSuccessor {
		return errors.New("intended-untracked selection requires a current-changes recovery; rerun `gentle-ai review recover` without --untracked-scope, --intended-untracked, and --expected-untracked-inventory")
	}
	if declaredSelection && projection == reviewtransaction.ProjectionStaged {
		return errors.New("staged projection does not accept intended-untracked selection; remove those flags and rerun `gentle-ai review recover --projection staged`")
	}
	intended := []string{}
	switch {
	case declaredSelection:
		scope, scopeErr := reviewIntendedUntrackedScopeForTarget(context.Background(), reviewtransaction.SnapshotBuilder{Repo: root}, untrackedScope, intendedUntracked, expectedUntrackedInventory)
		if scopeErr != nil {
			return scopeErr
		}
		intended = append(intended, scope.Intended...)
	case currentChangesSuccessor && predecessorRecord.State.InitialSnapshot.Kind == reviewtransaction.TargetCurrentChanges:
		// Issue #3759: a declared path committed since the predecessor froze
		// is tracked now and already inside the current-changes target, so
		// replaying it would only refuse as "already tracked".
		remaining, inheritErr := builder.StillUntracked(context.Background(), predecessorRecord.State.InitialSnapshot.IntendedUntracked)
		if inheritErr != nil {
			return inheritErr
		}
		intended = append(intended, remaining...)
	}
	target := reviewtransaction.Target{Kind: reviewtransaction.TargetCurrentChanges, Projection: projection, IntendedUntracked: intended}
	if *committedOnly {
		target.Kind, target.BaseRef = reviewtransaction.TargetBaseDiff, base
	} else if stagedScopeOverlay {
		target.Kind, target.BaseRef = reviewtransaction.TargetBaseWorkspaceOverlay, base
	} else if overlay {
		target.Kind, target.BaseRef = reviewtransaction.TargetBaseWorkspaceOverlay, base
		if target.BaseRef == "" {
			target.BaseRef = predecessorRecord.State.InitialSnapshot.BaseTree
		}
	} else if baseDiff {
		// Issues #5038/#5420: a base-diff predecessor recovered without a base
		// selector keeps its frozen base tree, as an overlay predecessor does.
		target.Kind, target.BaseRef = reviewtransaction.TargetBaseDiff, predecessorRecord.State.InitialSnapshot.BaseTree
	}
	var snapshot reviewtransaction.Snapshot
	if *releaseScope {
		snapshot, err = reviewtransaction.BuildReleaseScopeSnapshot(context.Background(), root)
	} else if stagedScopeOverlay {
		snapshot, err = builder.BuildStagedWorkspaceOverlayRecovery(context.Background(), target)
	} else {
		snapshot, err = builder.Build(context.Background(), target)
	}
	if err != nil {
		return err
	}
	if !*releaseScope && (baseDiff || overlay && base == "" || stagedScopeOverlay) &&
		snapshot.BaseTree != predecessorRecord.State.InitialSnapshot.BaseTree {
		return errors.New("recovery base-ref does not match predecessor base")
	}
	if !*releaseScope && (baseDiff || overlay) && snapshot.Identity == predecessorRecord.State.InitialSnapshot.Identity {
		return errors.New("recovery scope has not changed")
	}
	assessment, err := (reviewtransaction.SnapshotBuilder{Repo: root}).AssessSnapshotRisk(context.Background(), snapshot)
	if err != nil {
		return err
	}
	// A recovered successor keeps the agent escalation its predecessor froze,
	// so re-assessing the repository never drops it below high.
	assessment = escalateReviewStartAssessment(assessment, predecessorRecord.State.AgentEscalation)
	risk, changedLines := assessment.Level, assessment.ChangedLines
	// Prepare the frozen review shape for possible evidence reuse, not its
	// eligibility. The core still proves every accounting-only predicate.
	// CURRENT carries the corrected candidate as fix-diff; this successor is
	// current-changes, so compare candidate trees, not kind-bound identities.
	prior := predecessorRecord.State
	prepareFrozenShape := reviewtransaction.RecoveryDisposition(*disposition) == reviewtransaction.RecoveryEscalated &&
		prior.State == reviewtransaction.StateEscalated && snapshot.CandidateTree == prior.CurrentSnapshot.CandidateTree
	lenses, err := facadeSelectedLenses(assessment, *focus)
	if prior.LensSelectionReason != "" {
		// A recovered successor keeps the lenses the agent selected for its
		// predecessor instead of falling back to the tier default.
		lenses, err = reviewtransaction.SelectAgentReviewLenses(assessment, prior.SelectedLenses)
	}
	if err != nil {
		if prepareFrozenShape && reviewFlagWasProvided(flags, "focus") {
			return reviewFrozenShapeConflictRefusal(flags, "--focus", *cwd, *predecessor, *expected, *successor, *disposition)
		}
		return err
	}
	policy, err := facadePolicyBytes(*policySource)
	if err != nil {
		return err
	}
	policyContent := string(policy)
	policyHash, frozenPolicy := facadePayloadHash(policy), &policyContent
	if prepareFrozenShape {
		if reviewFlagWasProvided(flags, "policy") && (policyHash != prior.PolicyHash ||
			prior.FrozenPolicyContent != nil && policyContent != *prior.FrozenPolicyContent) {
			return reviewFrozenShapeConflictRefusal(flags, "--policy", *cwd, *predecessor, *expected, *successor, *disposition)
		}
		if reviewFlagWasProvided(flags, "focus") && !slices.Equal(lenses, prior.SelectedLenses) {
			return reviewFrozenShapeConflictRefusal(flags, "--focus", *cwd, *predecessor, *expected, *successor, *disposition)
		}
		frozenFocus := "reliability"
		if len(prior.SelectedLenses) == 1 {
			frozenFocus = strings.TrimPrefix(prior.SelectedLenses[0], "review-")
		}
		liveLenses, lensErr := facadeSelectedLenses(assessment, frozenFocus)
		if prior.LensSelectionReason != "" {
			liveLenses, lensErr = reviewtransaction.SelectAgentReviewLenses(assessment, prior.SelectedLenses)
		}
		if lensErr != nil || risk != prior.RiskLevel || !slices.Equal(liveLenses, prior.SelectedLenses) {
			return errors.New("frozen recovery review shape is incompatible with current repository risk; evidence reuse cannot preserve that shape, and changing --focus or --policy cannot make it compatible") // refusal:by-design world-action: repository risk classification drift requires a provider code fix before frozen-shape evidence reuse can be safe
		}
		policyHash, frozenPolicy = prior.PolicyHash, prior.FrozenPolicyContent
		lenses = append([]string{}, prior.SelectedLenses...)
	}
	state, err := reviewtransaction.NewCompactState(reviewtransaction.Start{
		LineageID: *successor, Mode: reviewtransaction.ModeOrdinaryBounded, Generation: prior.Generation + 1,
		Snapshot: snapshot, PolicyHash: policyHash, PolicyContent: frozenPolicy,
		RiskLevel: risk, SelectedLenses: lenses, LensSelectionReason: prior.LensSelectionReason, OriginalChangedLines: &changedLines,
	})
	if err != nil {
		return err
	}
	// A recovered successor reviews the same request its predecessor froze;
	// recovery never drops or replaces the request a lineage judges against.
	if prior.FrozenRequestContext != nil {
		if err := state.FreezeRequestContext(*prior.FrozenRequestContext); err != nil {
			return err
		}
	}
	if prior.AgentEscalation != nil {
		if err := state.FreezeAgentEscalation(*prior.AgentEscalation); err != nil {
			return err
		}
	}
	// Self-derived recovery (organic-dx Duty 2): for one of the deterministic
	// recovery shapes already proven legal, derive actor (from repository
	// Git identity), reason (a closed machine-generated constant naming the
	// triggering state), and the maintainer-authorization binding itself, so
	// no operator argv is required. This mechanism does not widen authority:
	// reviewtransaction.RecoverCompactAuthority still performs every existing
	// legality check on the derived values exactly as it does on operator-
	// supplied ones, so an illegal recovery (an ACTIVE predecessor, a
	// non-accounting-only escalation over an unchanged target, a no-drift
	// scope-changed reset, and so on) still refuses.
	if !authorizationProvided {
		shape, derivable := reviewSelfRecoveryShapeForRecover(predecessorRecord.State.State, snapshot.Identity != predecessorRecord.State.InitialSnapshot.Identity)
		if !derivable {
			return errors.New("review recover requires --reason, --actor, and --maintainer-authorization for this predecessor state")
		}
		*actor = reviewAuditActor(context.Background(), root)
		*reason = reviewSelfRecoveryReason(shape)
		successorForBinding := ""
		if stagedScopeOverlay && (predecessorRecord.State.State == reviewtransaction.StateApproved || predecessorRecord.State.State == reviewtransaction.StateCorrectionRequired) {
			successorForBinding = *successor
		}
		*authorization = reviewTransitionRecoveryAuthorization(ReviewTransitionBinding{LineageID: *predecessor, Revision: *expected, TargetIdentity: snapshot.Identity}, successorForBinding, *actor, *reason)
	}
	if *releaseScope {
		*authorization = reviewtransaction.ReleaseScopeRecoveryAuthorization
	} else if (!stagedScopeOverlay || reviewtransaction.RecoveryDisposition(*disposition) == reviewtransaction.RecoveryEscalated) && *authorization == reviewTransitionRecoveryAuthorization(ReviewTransitionBinding{LineageID: *predecessor, Revision: *expected, TargetIdentity: snapshot.Identity}, *successor, *actor, *reason) {
		*authorization = reviewTransitionRecoveryAuthorization(ReviewTransitionBinding{LineageID: *predecessor, Revision: *expected, TargetIdentity: snapshot.Identity}, "", *actor, *reason)
	}
	reviewRecoverBeforePersist()
	record, err := reviewtransaction.RecoverCompactAuthority(context.Background(), root, reviewtransaction.CompactRecoveryRequest{
		PredecessorLineageID: *predecessor, ExpectedPredecessorRevision: *expected, Successor: state,
		Disposition: reviewtransaction.RecoveryDisposition(*disposition), Reason: *reason, Actor: *actor, MaintainerAuthorization: *authorization,
	})
	if err != nil {
		explicitCwd := ""
		if reviewFlagWasProvided(flags, "cwd") {
			explicitCwd = strings.TrimSpace(*cwd)
		}
		switch {
		case reviewtransaction.RecoveryTargetUnchanged(err):
			return reviewUnchangedRecoveryRefusal(err, explicitCwd, *predecessor, *expected, *successor, *disposition)
		case reviewtransaction.ApprovedRecoveryScopeUnchanged(err):
			return reviewUnchangedApprovedScopeRefusal(err, explicitCwd, *predecessor, *expected, *successor)
		case reviewtransaction.RecoveryPredecessorNotInvalidated(err):
			return reviewNotInvalidatedPredecessorRefusal(err, explicitCwd, *predecessor, *expected, *successor, predecessorRecord.State.State)
		case errors.Is(err, reviewtransaction.ErrCompactRecoveryAuthorizationInexact) && authorizationProvided:
			if _, derivable := reviewSelfRecoveryShapeForRecover(predecessorRecord.State.State, snapshot.Identity != predecessorRecord.State.InitialSnapshot.Identity); derivable {
				return reviewInexactRecoveryAuthorizationRefusal(err, *predecessor, *expected, *successor, *disposition, reviewRecoverSelectorTokens(flags))
			}
		}
		return err
	}
	return encodeReviewJSON(stdout, ReviewRecoverResult{Operation: "review/recover", LineageID: record.State.LineageID, State: record.State.State,
		StoreRevision: record.Revision, Projection: facadeProjection(snapshot.Projection), TargetIdentity: snapshot.Identity, Recovery: *record.State.Recovery})
}

// reviewFrozenShapeConflictRefusal retains the exact recovery target while
// dropping review-shape overrides and the explicit authorization tuple. Native
// recovery derives that tuple; the core still decides whether reuse is legal.
func reviewFrozenShapeConflictRefusal(flags *flag.FlagSet, conflict, cwd, predecessor, expected, successor, disposition string) error {
	explicitCwd := ""
	if reviewFlagWasProvided(flags, "cwd") {
		explicitCwd = strings.TrimSpace(cwd)
	}
	command := []string{reviewRecoverCommand(explicitCwd, predecessor, expected, successor, disposition)}
	for _, selector := range reviewRecoverSelectorTokens(flags) {
		command = append(command, reviewTransitionShellWord(selector))
	}
	return fmt.Errorf("%s conflicts with the frozen recovery review shape; omit --focus and --policy and use the bound gentle-ai review recover command in the same repository context; re-run: %s", conflict, strings.Join(command, " "))
}

// reviewUnchangedRecoveryRefusal explains the unchanged-target escalated
// recovery refusal and names what to run once it stops applying.
//
// The refusal itself is correct and stays exactly as strict: a successor whose
// target is byte-identical to the escalated predecessor's would mint fresh
// authority over the very content whose verification failed, which is the
// forgery this authority model exists to prevent. What it never said is that
// the operator has to change the candidate first -- and once they do, the exact
// invocation they just ran becomes the one that works, because a refused
// recovery leaves the predecessor record (and therefore its revision)
// untouched. So the continuation is not a different command, it is this one,
// printed back with the selectors already in hand and nothing left to guess.
func reviewUnchangedRecoveryRefusal(cause error, cwd, predecessor, expected, successor, disposition string) error {
	return fmt.Errorf("%w: the candidate is byte-identical to the escalated predecessor, so this successor would carry the exact content whose verification failed and there is nothing to re-review; change the candidate first (apply the fix that verification asked for, and stage it if you review the staged projection), then re-run: %s",
		cause, reviewRecoverCommand(cwd, predecessor, expected, successor, disposition))
}

// reviewInexactRecoveryAuthorizationRefusal explains why a supplied
// maintainer authorization did not bind and names what runs (#3099, #2910).
//
// The refusal stays exactly as strict: a binding is accepted only when it names
// the successor target this command derived, and that target follows the
// selectors given to this command, not the ones a status query was given. What
// it never said is the shape a binding has, or that this recovery shape does
// not need one: the command derives actor, reason, and binding itself, so the
// continuation is the same invocation without the three flags. This refusal is
// relayed verbatim into machine envelopes, so it stays path-free and the
// continuation runs with the repository as the working directory.
func reviewInexactRecoveryAuthorizationRefusal(cause error, predecessor, expected, successor, disposition string, selectors []string) error {
	return fmt.Errorf("%w: an accepted binding is the LF-joined text `gentle-ai.review-recovery-authorization/v1` followed by one key=value line each for predecessor_lineage, predecessor_revision, target_identity (the successor target this command derived, echoed above), actor, and reason; a target derived by a status query with different selectors never binds here. This recovery shape derives its own binding, so omit --maintainer-authorization, --actor, and --reason and, with the repository as the working directory, re-run: %s",
		cause, strings.Join(append([]string{reviewRecoverCommand("", predecessor, expected, successor, disposition)}, selectors...), " "))
}

// reviewRecoverSelectorTokens re-renders the target selectors this recover was
// given, so a printed re-run derives the same successor target.
func reviewRecoverSelectorTokens(flags *flag.FlagSet) []string {
	tokens := []string{}
	flags.Visit(func(value *flag.Flag) {
		switch value.Name {
		case "projection", "base-ref", "committed-only", "workspace-overlay", "release-scope", "untracked-scope", "expected-untracked-inventory":
			tokens = append(tokens, "--"+value.Name+"="+value.Value.String())
		case "intended-untracked":
			for _, path := range *value.Value.(*reviewRepeatedPathFlag) {
				tokens = append(tokens, "--intended-untracked="+path)
			}
		}
	})
	return tokens
}

// reviewRecoverCommand renders one literal `gentle-ai review recover`
// invocation. Every value is one the caller already holds, so nothing here is
// ever a guess printed at the operator.
func reviewRecoverCommand(cwd, predecessor, expected, successor, disposition string) string {
	command := fmt.Sprintf("%s --predecessor-lineage %s --expected-predecessor-revision %s --successor-lineage %s --disposition %s",
		reviewRunnableCommand("review.recover"), predecessor, expected, successor, disposition)
	if cwd != "" {
		command += " --cwd " + reviewTransitionShellWord(cwd)
	}
	return command
}

// reviewChangeTheCandidate is the world action all three healthy-approved
// guard rails ask for, worded once so they cannot drift apart.
const reviewChangeTheCandidate = "change the candidate first (edit the files you want reviewed, and stage them if you review the staged projection)"

// reviewUnchangedApprovedScopeRefusal explains why a scope-changed recovery of
// an approved predecessor whose scope did not move is refused, and names what
// runs once it has.
//
// The refusal stays exactly as strict. A successor here would freeze the very
// bytes the predecessor already approved, minting a second, fresher authority
// over content that was already reviewed — which is the forgery the recovery
// edge exists to prevent, and no flag may buy past it.
//
// What it never said is that this is not a command problem at all: with the
// candidate unchanged there is nothing to review, so the exit is an edit to the
// working tree. Once that edit lands, the invocation the operator just ran is
// the one that works — a refused recovery leaves the predecessor record, and
// therefore its revision, untouched — so the continuation is printed back with
// every selector already in hand.
func reviewUnchangedApprovedScopeRefusal(cause error, cwd, predecessor, expected, successor string) error {
	return fmt.Errorf("%w: lineage %s already approved exactly the candidate in your working tree, so this successor would re-freeze bytes that are already approved and there is nothing to re-review; %s, then re-run: %s",
		cause, predecessor, reviewChangeTheCandidate,
		reviewRecoverCommand(cwd, predecessor, expected, successor, string(reviewtransaction.RecoveryScopeChanged)))
}

// reviewNotInvalidatedPredecessorRefusal explains the invalidated-disposition
// refusal in terms of the predecessor's real state.
//
// This is the leg that closed the reported deadlock (community decode2 report):
// told that recovery needs an invalidated predecessor, the reader reasonably
// went to invalidate the predecessor, and `review invalidate` correctly refused
// a healthy approved authority. Both refusals were right and neither said that
// invalidation was never the way round — so the message must name the state the
// lineage is actually in and route to the disposition that state accepts, and
// it must never point back at `review invalidate`.
//
// Only an approved predecessor gets a printed continuation, because that is the
// state whose exit is proven end to end. Every other state is named honestly
// and nothing is invented for it: naming a command that does not clear the
// block is worse than naming none.
func reviewNotInvalidatedPredecessorRefusal(cause error, cwd, predecessor, expected, successor string, state reviewtransaction.State) error {
	if state != reviewtransaction.StateApproved {
		return fmt.Errorf("%w: --disposition invalidated is only for a lineage that is already invalidated, and lineage %s is %s",
			cause, predecessor, state)
	}
	return fmt.Errorf("%w: --disposition invalidated is only for a lineage that is already invalidated, and lineage %s is %s; it cannot be invalidated on the way either, because its approval still covers the candidate in your working tree, so %s, then re-run with the disposition an approved predecessor accepts: %s",
		cause, predecessor, state, reviewChangeTheCandidate,
		reviewRecoverCommand(cwd, predecessor, expected, successor, string(reviewtransaction.RecoveryScopeChanged)))
}

func RunReviewInvalidate(args []string, stdout io.Writer) error {
	flags := newReviewFlagSet("review invalidate", stdout, "Terminally invalidate one explicit pristine reviewing authority. An approved compact authority is no longer invalidated by this verb -- invalidated is a derived verdict `review validate --gate <gate>` reports directly, never a write.")
	cwd := flags.String("cwd", "", "repository path")
	lineage := flags.String("lineage", "", "explicit review lineage identifier")
	expected := flags.String("expected-revision", "", "exact current authority revision")
	reason := flags.String("reason", "", "non-empty terminal invalidation reason for a pristine reviewing authority")
	gate := flags.String("gate", "", "retained only to name the runnable `review validate --gate <gate>` alternative for an approved compact authority; performs no gate-derived invalidation")
	if err := parseReviewFlags(flags, args); err != nil {
		return err
	}
	if reviewHelpRequested(args) {
		return nil
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected review invalidate argument %q", flags.Arg(0))
	}
	if strings.TrimSpace(*cwd) == "" || strings.TrimSpace(*lineage) == "" || strings.TrimSpace(*expected) == "" {
		return errors.New("review invalidate requires --cwd, --lineage, and --expected-revision")
	}
	root, err := resolveReviewMutationRoot(context.Background(), *cwd)
	if err != nil {
		return err
	}
	compact, err := reviewtransaction.CompactAuthoritativeStore(context.Background(), root, *lineage)
	if err != nil {
		return err
	}
	record, loadErr := compact.Load()
	if loadErr == nil {
		approvedInvalidation := record.State.State == reviewtransaction.StateApproved ||
			record.State.State == reviewtransaction.StateInvalidated && record.State.InvalidationEvidence != nil
		if approvedInvalidation {
			// Wave 5 (Gate Cutover) Slice 7, design decision 2: `invalidated`
			// is now a derived verdict (relation in {changed, unrelated} =>
			// GateInvalidated), not a write this verb performs.
			// InvalidateApprovedCompactAuthority is deleted
			// (TestNoGateWritesAuthority_CallAbsenceGuard,
			// internal/reviewtransaction, proves it by call-absence): a
			// drifted approved candidate already denies at `review validate
			// --gate <gate>` through the SAME gate evaluation this verb used
			// to re-derive and then persist, and the receipt is never
			// removed.
			gateName := strings.TrimSpace(*gate)
			if gateName == "" {
				gateName = "<gate>"
			}
			return fmt.Errorf("review invalidate no longer performs gate-derived invalidation for lineage %q; invalidated is now a derived verdict, never a write; see it instead: gentle-ai review validate --cwd %s --lineage %s --gate %s", *lineage, strings.TrimSpace(*cwd), *lineage, gateName)
		}
		if strings.TrimSpace(*reason) == "" {
			return errors.New("pristine review invalidation requires --reason")
		}
		state := record.State
		if state.State != reviewtransaction.StateInvalidated || state.InvalidationReason != strings.TrimSpace(*reason) {
			if err := state.Invalidate(*reason); err != nil {
				return err
			}
		}
		revision, err := compact.Replace(*expected, "review/invalidate", state)
		if err != nil {
			return err
		}
		return encodeReviewJSON(stdout, ReviewInvalidateResult{Operation: "review/invalidate", LineageID: state.LineageID, State: state.State, StoreRevision: revision})
	}
	return fmt.Errorf("load explicit compact review lineage: %w", loadErr)
}

func runReviewFacadeStart(ctx context.Context, args []string, stdout io.Writer) error {
	flags := newReviewFlagSet("review start", stdout, "Freeze live Git scope and derive the bounded review tier, lenses, and correction budget.")
	cwd := flags.String("cwd", ".", "repository path")
	contract := flags.String("contract", "", "optional negotiated review integration contract")
	runtimeAgent := flags.String("agent", "", "generated active runtime identity for negotiated lifecycle routing")
	targetIdentity := flags.String("target", "", "exact frozen target identity for negotiated START")
	targetEvidence := flags.String("target-evidence", "", "self-describing negotiated candidate evidence (v1:kind:projection:base_tree:candidate_tree:paths_digest) bound to --target, so a stale refusal names the truthful cause (#4494)")
	lineage := flags.String("lineage", "", "optional explicit review lineage identifier")
	policySource := flags.String("policy", "", "optional review policy file; the native bounded policy is used by default")
	requestContextSource := flags.String("request-context", "", "optional file with the verbatim request or feature specs this candidate was built for, plus an optional `## Verify` section with per-spec verdicts and probes; frozen with the review and shown to every lens")
	escalateItem := flags.String("escalate-item", "", "raise the risk to high by citing one high-risk item (1-6), exactly like review assess; never lowers a tier and is frozen with the review")
	escalateReason := flags.String("escalate-reason", "", "one-line reason for --escalate-item")
	lensSelection := flags.String("lenses", "", "comma-separated 4R lenses the agent selected for what it touched and how (risk, resilience, readability, reliability); replaces --focus and is frozen with the authority")
	lensSelectionReason := flags.String("lenses-reason", "", "one-line reason for --lenses")
	focus := flags.String("focus", "reliability", "dominant standard-risk focus: risk, resilience, readability, or reliability; large pure documentation always uses readability")
	baseRef := flags.String("base-ref", "", "optional base revision for immutable base-to-HEAD review")
	projection := flags.String("projection", string(reviewtransaction.ProjectionWorkspace), "candidate projection: workspace or staged; staged base-diff records post-commit delivery provenance")
	committedOnly := flags.Bool("committed-only", false, "acknowledge that --base-ref excludes dirty tracked changes")
	workspaceOverlay := flags.Bool("workspace-overlay", false, "include branch commits and the live workspace over --base-ref")
	tracePath := flags.String("trace", "", "optional diagnostic operation metadata trace path")
	consent := flags.String("consent", "", "negotiated consent declaration: relay to receive the typed blocking consent question, granted or declined to answer it for the exact frozen candidate")
	locale := flags.String("locale", "", "optional consent-envelope locale: en or es")
	untrackedScope := reviewSingleValueFlag{}
	intendedUntracked := reviewRepeatedPathFlag{}
	expectedUntrackedInventory := reviewSingleValueFlag{}
	flags.Var(&untrackedScope, "untracked-scope", "explicit untracked scope: exclude or select")
	flags.Var(&intendedUntracked, "intended-untracked", "repo-relative untracked path to include; repeat for each path")
	flags.Var(&expectedUntrackedInventory, "expected-untracked-inventory", "sha256 inventory digest from review status")
	if err := parseReviewFlags(flags, args); err != nil {
		return err
	}
	if reviewHelpRequested(args) {
		return nil
	}
	if flags.NArg() != 0 {
		return reviewPreflightError(fmt.Errorf("unexpected review start argument %q", flags.Arg(0)))
	}
	negotiated, err := reviewIntegrationNegotiation(flags, *contract)
	if err != nil {
		return err
	}
	runtimeRequested := reviewRuntimeAgentCount(args) > 0
	// Wave 4 S4 (design.md decision 5): transport capability admission is
	// the broadest precondition — "can this runtime participate in review
	// at all" — so it runs before the narrower immutable-receipt-transport
	// eligibility check below, and before any authority, tier, lens,
	// budget, or collection slot exists. An absent agent identity is the
	// manual/non-agent compatibility path and is not gated.
	if runtimeRequested && reviewRuntimeAgentCount(args) == 1 {
		if err := authorizeReviewTransportCapability(*runtimeAgent); err != nil {
			return reviewPreflightRefusal(reviewTransportCapabilityUnsupportedReason, err)
		}
	}
	// The same admission as the capability gate above: an absent agent
	// identity is the manual/non-agent compatibility path and is not gated,
	// so the provider-returned START of an undeclared route stays runnable.
	// Every declared identity is still proven before authority is created.
	var startRuntime model.AgentID
	if negotiated && runtimeRequested {
		if reviewRuntimeAgentCount(args) != 1 {
			// refusal:by-design world-action: an ambiguous runtime identity cannot safely create review authority
			return reviewPreflightRefusal(reviewImmutableTransportUnsupportedReason, errors.New("negotiated START requires exactly one generated runtime identity"))
		}
		startRuntime, err = reviewRuntimeWithImmutableTransport(*runtimeAgent)
		if err != nil {
			return reviewPreflightRefusal(reviewImmutableTransportUnsupportedReason, err)
		}
	}
	if err := validateReviewStartBinding(args, negotiated, *targetIdentity, *projection, *baseRef, *lineage, *committedOnly, *workspaceOverlay, *consent, *locale, strings.TrimSpace(*targetEvidence)); err != nil {
		return reviewPreflightError(err)
	}
	requestContext, err := reviewRequestContextContent(*requestContextSource)
	if err != nil {
		return reviewPreflightError(err)
	}
	escalation, err := parseReviewStartEscalation(args, *escalateItem, *escalateReason)
	if err != nil {
		return reviewPreflightError(err)
	}
	selection, err := parseReviewStartLensSelection(args, *lensSelection, *lensSelectionReason)
	if err != nil {
		return reviewPreflightError(err)
	}
	consentMode := reviewStartConsentMode(strings.TrimSpace(*consent))
	consentLocale, err := normalizeReviewConsentLocale(*locale)
	if err != nil {
		return reviewPreflightError(err)
	}
	root, err := reviewtransaction.PrepareReviewRepositoryRoot(ctx, *cwd)
	if err != nil {
		return fmt.Errorf("resolve review repository root: %w", err)
	}
	selectedProjection := reviewtransaction.Projection(strings.TrimSpace(*projection))
	if selectedProjection != reviewtransaction.ProjectionWorkspace && selectedProjection != reviewtransaction.ProjectionStaged {
		return fmt.Errorf("unsupported review projection %q", *projection)
	}
	if *workspaceOverlay && (strings.TrimSpace(*baseRef) == "" || *committedOnly || selectedProjection != reviewtransaction.ProjectionWorkspace) {
		return errors.New("--workspace-overlay requires --base-ref with workspace projection and is incompatible with --committed-only")
	}
	if strings.TrimSpace(*baseRef) != "" && !*workspaceOverlay {
		dirtyTracked, dirtyErr := (reviewtransaction.SnapshotBuilder{Repo: root}).HasDirtyTrackedChanges(ctx)
		if dirtyErr != nil {
			return fmt.Errorf("detect dirty tracked changes for committed review: %w", dirtyErr)
		}
		if dirtyTracked && !*committedOnly {
			return errors.New("review start with --base-ref omits dirty tracked changes; rerun with --committed-only to acknowledge committed-only review scope")
		}
	}
	intendedScope := reviewIntendedUntrackedScope{Intended: []string{}}
	if selectedProjection == reviewtransaction.ProjectionStaged {
		if reviewIntendedUntrackedDeclared(untrackedScope, intendedUntracked, expectedUntrackedInventory) {
			return reviewPreflightError(errors.New("staged projection does not accept intended-untracked selection; remove those flags and rerun `gentle-ai review start --projection staged`"))
		}
	} else {
		intendedScope, err = reviewIntendedUntrackedScopeForTarget(ctx, reviewtransaction.SnapshotBuilder{Repo: root}, untrackedScope, intendedUntracked, expectedUntrackedInventory)
		if err != nil {
			return reviewPreflightError(err)
		}
		if intendedScope.NeedsSelection {
			return reviewPreflightError(reviewIntendedUntrackedSelectionRequired(intendedScope))
		}
	}
	target := reviewtransaction.Target{Kind: reviewtransaction.TargetCurrentChanges, Projection: selectedProjection, IntendedUntracked: intendedScope.Intended}
	if strings.TrimSpace(*baseRef) != "" {
		target.Kind = reviewtransaction.TargetBaseDiff
		target.BaseRef = strings.TrimSpace(*baseRef)
	}
	if *workspaceOverlay {
		target.Kind = reviewtransaction.TargetBaseWorkspaceOverlay
	}
	snapshot, err := reviewFacadeBuildStartSnapshot(ctx, reviewtransaction.SnapshotBuilder{Repo: root}, target)
	if err != nil {
		// Map Build failures (including snapshot.go empty-tree guards) to the
		// typed pre-authority refusal so the handler reports
		// MutationOutcome: review MutationNotStarted instead of an untyped
		// `unknown` (issue start-candidate-context-failure).
		return &reviewStartContextError{Cause: err}
	}
	if negotiated && snapshot.Identity != *targetIdentity {
		return reviewNegotiatedStaleTargetRefusal(*targetIdentity, strings.TrimSpace(*targetEvidence), snapshot, consentMode, root)
	}
	// Issue #2586: a TargetCurrentChanges candidate with zero changed paths
	// (a clean, fully-committed worktree) or a TargetBaseDiff candidate
	// whose named base nets zero changed paths (a mode-only or truly-empty
	// diff) would otherwise freeze as an empty candidate, pass risk
	// assessment, and mint an approved receipt that inspected nothing. Left
	// alive on ANY route, that receipt's base_tree/final_candidate_tree can
	// coincide with a genuinely unreviewed candidate's tree and get
	// discovered ahead of it. This guard used to fire only on the negotiated
	// route and only for TargetCurrentChanges, so a plain (non-negotiated)
	// `review start` on a clean worktree minted exactly this receipt
	// (reported in #2586) and a `--base-ref` netting no manifest entries was
	// unguarded on either route. Refusing here, before any authority is
	// created, for both routes and both target kinds, and naming --base-ref
	// as the way to name a real comparison base instead of silently deriving
	// one, is cheaper and safer than the two narrower guards it replaces.
	// This refusal already spells out its own runnable resolution
	// (reviewStartEmptyCandidateHint), exactly as it did before this change,
	// so no additional exemption marker is needed here.
	if reviewStartEmptyCandidateScope(snapshot) {
		return reviewPreflightRefusal(reviewPreflightEmptyCandidateReason,
			errors.New(reviewStartEmptyCandidateHint))
	}
	assessment, err := (reviewtransaction.SnapshotBuilder{Repo: root}).AssessSnapshotRisk(ctx, snapshot)
	if err != nil {
		return fmt.Errorf("classify facade review target: %w", err)
	}
	// The agent escalation raises the tier before lenses, consent, and the
	// frozen binding are derived, exactly as review assess reports it.
	assessment = escalateReviewStartAssessment(assessment, escalation)
	changedLines := assessment.ChangedLines
	lenses, err := facadeSelectedLenses(assessment, *focus)
	if selection != nil {
		lenses, err = reviewtransaction.SelectAgentReviewLenses(assessment, selection.Lenses)
		if err != nil {
			return reviewPreflightError(fmt.Errorf("%w; omit --lenses for a candidate without review lenses, or %s", err, reviewLensSelectionRerun))
		}
	}
	if err != nil {
		return err
	}
	// Issue #2447. The direct route's own response type
	// (ReviewFacadeStartResult) never carries repository_context -- only the
	// negotiated ReviewIntegrationStartResult does -- so no reviewer lens can
	// ever capture a result against a lineage this call would create, and
	// the negotiated facade does not rediscover a lineage the direct route
	// created. Refusing here, before the candidate is frozen into any
	// lineage, authority, tier freeze, or budget, leaves nothing behind to
	// strand. The maintainer decision recorded on #2447 made this the
	// permanent shape of the direct route, not a stopgap: carrying
	// repository_context on this path was considered and cancelled.
	// Lineages the direct route created before this fix landed are a
	// separate, still-open recovery/visibility gap tracked on #2447 and
	// rdd-single-lifecycle-cutover; this refusal only stops new ones. The
	// error below names the exact runnable negotiated continuation, so the
	// refusal-resolution ratchet resolves it by naming, needing no by-design
	// annotation.
	if !negotiated && target.Kind != reviewtransaction.TargetCurrentChanges && len(lenses) > 0 {
		return reviewPreflightRefusal(reviewPreflightDirectRouteUncompletableReason,
			fmt.Errorf("review start without --contract cannot produce a completable review because its %d selected lens(es) require repository_context, which only the negotiated contract form publishes; rerun with `gentle-ai review start %s` instead",
				len(lenses), strings.TrimPrefix(reviewNegotiatedStartCommand(snapshot, *runtimeAgent), "gentle-ai review start ")))
	}
	// Freeze and check one request before any consent question (#4790). If
	// START proceeds, the same request is used at the atomic write boundary.
	prepare := func() (reviewtransaction.CompactAtomicStartRequest, error) {
		request, err := prepareReviewFacadeCompactAtomicStartFor(ctx, root, strings.TrimSpace(*lineage), strings.TrimSpace(*policySource), target, snapshot, assessment, changedLines, lenses, reviewLensSelectionReason(selection), startRuntime)
		if err != nil {
			return reviewtransaction.CompactAtomicStartRequest{}, reviewPreflightError(fmt.Errorf("prepare compact atomic facade review: %w", err))
		}
		// Charge the frozen request context against the same evidence budget.
		if requestContext != "" {
			if err := request.State.FreezeRequestContext(requestContext); err != nil {
				return reviewtransaction.CompactAtomicStartRequest{}, reviewPreflightError(fmt.Errorf("freeze review request context: %w", err))
			}
			request.Binding.RequestContextHash = request.State.RequestContextHash
		}
		if escalation != nil {
			if err := request.State.FreezeAgentEscalation(*escalation); err != nil {
				return reviewtransaction.CompactAtomicStartRequest{}, reviewPreflightError(fmt.Errorf("freeze review agent escalation: %w", err))
			}
			frozen := *escalation
			request.Binding.AgentEscalation = &frozen
		}
		request.Binding.LensSelectionReason = request.State.LensSelectionReason
		// A resume keeps the lens selection its active lineage froze: an agent
		// that names another selection while resuming replays that lineage
		// instead of hitting atomic_start_conflict (gentle-shell#1207).
		if requestedLineage := strings.TrimSpace(*lineage); requestedLineage != "" {
			if _, active, loadErr := discoverCompactFacadeReview(ctx, root, requestedLineage, false); loadErr == nil {
				request.AdoptFrozenLensSelection(active)
			}
		}
		// #1854: the atomic commit reports a requested trace's committed-but-
		// degraded outcome for both reviewed and zero-lens candidates.
		request.TracePath = strings.TrimSpace(*tracePath)
		if err := reviewLensContextCompactAtomicStartBudgetRefusal(ctx, root, request); err != nil {
			return reviewtransaction.CompactAtomicStartRequest{}, err
		}
		return request, nil
	}
	request, err := authorizeReviewStart(ctx, root, assessment, consentMode, negotiated, *runtimeAgent, prepare)
	if err != nil {
		if errors.Is(err, errReviewConsentQuestionRequired) {
			// The caller declared it can relay a blocking question, so the
			// typed question IS this start's response. Nothing has been
			// persisted; the named follow-up invocations answer for exactly
			// this frozen candidate and nothing else.
			question, questionErr := newReviewIntegrationConsentResult(snapshot, assessment,
				reviewConsentFollowUpBase(*cwd, snapshot.Identity, formatReviewTargetEvidence(snapshot), selectedProjection, strings.TrimSpace(*lineage),
					strings.TrimSpace(*baseRef), strings.TrimSpace(*policySource), strings.TrimSpace(*focus),
					strings.TrimSpace(*tracePath), *committedOnly, *workspaceOverlay, *contract, *runtimeAgent, strings.TrimSpace(*locale), intendedScope)+
					reviewRequestContextFollowUpArgument(strings.TrimSpace(*requestContextSource))+reviewEscalationFollowUpArguments(escalation)+reviewLensSelectionFollowUpArguments(selection), *contract, *runtimeAgent, consentLocale)
			if questionErr != nil {
				return questionErr
			}
			return encodeReviewJSON(stdout, question)
		}
		if errors.Is(err, errReviewDeclinedForCandidate) {
			// Wave 5 (Gate Cutover) Slice 6, design decision 6: a candidate
			// decline is no longer durably recorded at all -- consistent with
			// Wave 4 decision 4 ("decline = unmanaged proceed: nothing
			// recorded"), an inert authority-shaped file is exactly the mirror
			// pattern that decision removed on the SDD side. Declining here
			// governs only this exact `review start` call: it never creates a
			// review lineage, a receipt, or any durable authorization a later
			// gate could read.
			if negotiated && consentMode != reviewConsentModeDeclined {
				return err
			}
			// The relayed --consent declined answer reports a typed choice, but
			// does not create review authority or consume the legacy consent latch.
			return encodeReviewJSON(stdout, reviewFacadeStartDeclinedResult(snapshot, assessment))
		}
		return err
	}
	// Every enabled START creates or replays only its exact compact authority.
	// Historical v1/v3 records never participate in ordinary RDD lifecycle
	// routing; explicit compatibility owners remain responsible for any manual
	// inspection or disposition.
	{
		// Compact budget/context preflight completes before the live snapshot is
		// revalidated and before the one exact create-or-replay call.
		var frozenContext *reviewtransaction.FrozenCandidateContext
		if negotiated && len(request.Binding.SelectedLenses) > 0 {
			contextBuilder := reviewtransaction.SnapshotBuilder{Repo: root}
			contextResult, contextErr := renderReviewStartFrozenCandidateContext(ctx, contextBuilder, snapshot)
			if contextErr == nil && *contract == ReviewIntegrationContractV1 {
				contextResult, contextErr = contextBuilder.WithLegacyCandidateDiff(ctx, snapshot, contextResult)
			}
			if contextErr != nil {
				return &reviewStartContextError{LineageID: request.Binding.LineageID, Cause: contextErr}
			}
			frozenContext = &contextResult
		}
		if err := (reviewtransaction.SnapshotBuilder{Repo: root}).ValidateLiveSnapshot(ctx, snapshot); err != nil {
			return reviewPreflightRefusal(reviewPreflightStaleTargetReason,
				fmt.Errorf("frozen review target changed before authority creation; refresh it with `gentle-ai review status --cwd <repo> --contract %s --next-transition`: %w", ReviewIntegrationContractV2, err))
		}

		started, err := runReviewFacadeCompactAtomicStart(ctx, root, request)
		if err != nil {
			return fmt.Errorf("start compact atomic facade review: %w", err)
		}
		record := started.Record
		if len(record.State.SelectedLenses) == 0 {
			state := record.State
			if err := state.CompleteReview(reviewtransaction.CompactReviewInput{}); err != nil {
				return fmt.Errorf("close zero-lens review: %w", err)
			}
			if err := state.CloseCleanReviewOnLastEvent(); err != nil {
				return fmt.Errorf("approve zero-lens review: %w", err)
			}
			store, err := reviewtransaction.CompactAuthoritativeStore(ctx, root, state.LineageID)
			if err != nil {
				return fmt.Errorf("resolve zero-lens review authority: %w", err)
			}
			// #1854: an explicitly requested --trace is wired here. The
			// commit above proceeds exactly as it would without one; a
			// failed trace write is reported through Trace, never a
			// rolled-back commit or a stderr-only warning.
			store.TracePath = strings.TrimSpace(*tracePath)
			acknowledgement, err := reviewtransaction.CommitApprovedCompactAcknowledgement(ctx, store, record.Revision, "review/complete-review", state)
			if err != nil {
				return fmt.Errorf("commit zero-lens review acknowledgement: %w", err)
			}
			telemetryRecordReviewOutcome("approved")
			legacyResult := reviewFacadeStartResultFor("closed", false, state)
			legacyResult.Acknowledgement = reviewApprovedAcknowledgementTransition(root, acknowledgement)
			legacyResult.RiskEvidence = reviewConsentRiskEvidence(assessment)
			legacyResult.Trace = reviewTraceOutcomeResult(store.TracePath, acknowledgement.TraceOutcome)
			if !negotiated {
				return encodeReviewJSON(stdout, legacyResult)
			}
			negotiatedResult, err := newReviewIntegrationStartResult(legacyResult, assessment, snapshot.Kind, nil, nil, nil, *contract)
			if err != nil {
				return err
			}
			return encodeReviewJSON(stdout, negotiatedResult)
		}
		action := "created"
		if started.Replayed {
			action = "resumed"
		}
		legacyResult := reviewFacadeStartResultFor(action, len(record.State.SelectedLenses) > 0, record.State)
		if started.Replayed && (!negotiated || *contract == ReviewIntegrationContractV2) {
			legacyResult.Action = "replayed"
		}
		legacyResult.RiskEvidence = reviewConsentRiskEvidence(assessment)
		legacyResult.Trace = reviewTraceOutcomeResult(request.TracePath, started.TraceOutcome)
		if !negotiated {
			return encodeReviewJSON(stdout, legacyResult)
		}
		repositoryContextHandle, contextErr := reviewtransaction.DeriveReviewRepositoryContextHandle(ctx, root, reviewtransaction.ReviewRepositoryContextBinding{
			LineageID: record.State.LineageID, TargetIdentity: snapshot.Identity, Revision: record.State.CapturePhaseRevision,
		})
		if contextErr != nil {
			return &reviewStartContextError{AuthoritySelected: true, LineageID: record.State.LineageID, StoreRevision: record.Revision, Cause: contextErr}
		}
		repositoryContext := &ReviewRepositoryContextReference{
			Capability: reviewtransaction.ReviewRepositoryContextCapability, Handle: repositoryContextHandle,
			Revision: record.State.CapturePhaseRevision, TargetIdentity: snapshot.Identity,
		}
		// The reviewing start/v4 envelope publishes its own exact re-entry
		// (issue #3894): the consumer runs this returned STATUS invocation
		// verbatim instead of hand-assembling selectors the CLI would refuse.
		var nextTransition *ReviewNextTransition
		if *contract == ReviewIntegrationContractV2 {
			nextTransition = reviewStartStatusContinuation(record.State, record.State.CapturePhaseRevision, model.AgentID(strings.TrimSpace(*runtimeAgent)), repositoryContextHandle)
		}
		negotiatedResult, err := newReviewIntegrationStartResult(legacyResult, assessment, snapshot.Kind, frozenContext, repositoryContext, nextTransition, *contract)
		if err != nil {
			return &reviewStartContextError{AuthoritySelected: true, LineageID: record.State.LineageID, StoreRevision: record.Revision, Cause: err}
		}
		return encodeReviewJSON(stdout, negotiatedResult)
	}
}
func validateReviewStartBinding(args []string, negotiated bool, target, projection, baseRef, lineage string, committedOnly, workspaceOverlay bool, consent, locale, targetEvidence string) error {
	counts := reviewStartBindingFlagCounts(args)
	// Both routes freeze the request, so a second file would silently replace
	// the first on either one.
	if counts["request-context"] > 1 {
		return errors.New("review start repeats --request-context") // refusal:by-design operator-knowledge: only the caller knows which single request file the candidate was built for
	}
	if counts["escalate-item"] > 1 {
		return errors.New("review start repeats --escalate-item") // refusal:by-design operator-knowledge: only the caller knows which single high-risk item it cites
	}
	if counts["escalate-reason"] > 1 {
		return errors.New("review start repeats --escalate-reason") // refusal:by-design operator-knowledge: only the caller knows its one-line escalation reason
	}
	if counts["lenses"] > 1 {
		return errors.New("review start repeats --lenses") // refusal:by-design operator-knowledge: only the caller knows which lenses fit what it touched
	}
	if counts["lenses-reason"] > 1 {
		return errors.New("review start repeats --lenses-reason") // refusal:by-design operator-knowledge: only the caller knows why it chose its lenses
	}
	switch reviewStartConsentMode(strings.TrimSpace(consent)) {
	case reviewConsentModeNone, reviewConsentModeRelay, reviewConsentModeGranted, reviewConsentModeDeclined:
	default:
		return errors.New(reviewStartConsentValueReason)
	}
	if !negotiated {
		if counts["agent"] != 0 {
			// refusal:by-design operator-knowledge: only the generated negotiated route owns an active runtime identity
			return errors.New("review start --agent requires a negotiated --contract")
		}
		if counts["target"] != 0 {
			return errors.New(reviewStartTargetRequiresContractReason)
		}
		if counts["consent"] != 0 {
			return errors.New(reviewStartConsentRequiresContractReason)
		}
		if counts["locale"] != 0 {
			// refusal:by-design operator-knowledge: only the caller can supply the complete candidate-bound negotiated START invocation
			return errors.New("review start --locale requires a negotiated --contract")
		}
		if counts["target-evidence"] != 0 {
			return errors.New("review start --target-evidence requires a negotiated --contract and --target")
		}
		return nil
	}
	for _, name := range []string{"contract", "agent", "target", "target-evidence", "projection", "lineage", "base-ref", "committed-only", "workspace-overlay", "consent", "locale"} {
		if counts[name] > 1 {
			return fmt.Errorf("review start repeats --%s", name)
		}
	}
	if targetEvidence != "" {
		if strings.TrimSpace(target) == "" {
			return errors.New("review start --target-evidence requires --target")
		}
		token, err := parseReviewTargetEvidenceToken(targetEvidence)
		if err != nil {
			return err
		}
		if token.identity() != strings.TrimSpace(target) {
			return errors.New("review start --target-evidence does not hash to --target; the token and the identity come from different negotiations")
		}
	}
	if _, err := normalizeReviewConsentLocale(locale); err != nil {
		return err
	}
	if counts["contract"] != 1 || counts["target"] != 1 || counts["projection"] != 1 {
		return errors.New("negotiated review start requires exactly one --contract, --target, and --projection")
	}
	if !validReviewCapabilitySHA256(target) {
		return errors.New("negotiated review start requires an exact sha256 --target")
	}
	if projection != string(reviewtransaction.ProjectionWorkspace) && projection != string(reviewtransaction.ProjectionStaged) {
		return errors.New("negotiated review start requires an exact supported --projection")
	}
	if counts["lineage"] == 1 && !validReviewIntegrationLineage(lineage) {
		return errors.New("negotiated review start lineage is not canonical")
	}
	base := strings.TrimSpace(baseRef)
	switch {
	case workspaceOverlay:
		if counts["workspace-overlay"] != 1 || counts["base-ref"] != 1 || base == "" || counts["committed-only"] != 0 {
			return errors.New("negotiated workspace-overlay START requires exactly --base-ref and --workspace-overlay")
		}
	case base != "":
		if counts["base-ref"] != 1 || counts["committed-only"] != 1 || !committedOnly || counts["workspace-overlay"] != 0 {
			return errors.New("negotiated base-diff START requires exactly --base-ref and --committed-only")
		}
	default:
		if counts["base-ref"] != 0 || counts["committed-only"] != 0 || counts["workspace-overlay"] != 0 {
			return errors.New("negotiated current-changes START contains a partial base selector")
		}
	}
	return nil
}

func reviewStartBindingFlagCounts(args []string) map[string]int {
	counts := make(map[string]int)
	shape := reviewIntegrationOperationFlagShape("review.start")
	for index := 0; index < len(args); index++ {
		argument := args[index]
		if argument == "--" || argument == "" || argument == "-" || argument[0] != '-' {
			break
		}
		nameValue := strings.TrimPrefix(strings.TrimPrefix(argument, "-"), "-")
		name, hasValue := nameValue, false
		if separator := strings.IndexByte(nameValue, '='); separator >= 0 {
			name, hasValue = nameValue[:separator], true
		}
		kind, known := shape[name]
		if !known {
			continue
		}
		switch name {
		case "contract", "agent", "target", "projection", "lineage", "base-ref", "committed-only", "workspace-overlay", "consent", "locale", "request-context", "escalate-item", "escalate-reason", "lenses", "lenses-reason":
			counts[name]++
		}
		if kind != reviewIntegrationBoolFlag && !hasValue {
			index++
		}
	}
	return counts
}

func validateReviewTransitionSelectorFlagCounts(args []string, operation string) error {
	shape := reviewIntegrationOperationFlagShape(operation)
	selectors := []string{"base-ref"}
	if operation == "review.recover" {
		shape = map[string]reviewIntegrationFlagKind{
			"cwd":                           reviewIntegrationValueFlag,
			"predecessor-lineage":           reviewIntegrationValueFlag,
			"expected-predecessor-revision": reviewIntegrationValueFlag,
			"successor-lineage":             reviewIntegrationValueFlag,
			"disposition":                   reviewIntegrationValueFlag,
			"reason":                        reviewIntegrationValueFlag,
			"actor":                         reviewIntegrationValueFlag,
			"projection":                    reviewIntegrationValueFlag,
			"maintainer-authorization":      reviewIntegrationValueFlag,
			"policy":                        reviewIntegrationValueFlag,
			"focus":                         reviewIntegrationValueFlag,
			"base-ref":                      reviewIntegrationValueFlag,
			"untracked-scope":               reviewIntegrationValueFlag,
			"intended-untracked":            reviewIntegrationValueFlag,
			"intended-untracked-selection":  reviewIntegrationValueFlag,
			"expected-untracked-inventory":  reviewIntegrationValueFlag,
			"committed-only":                reviewIntegrationBoolFlag,
			"workspace-overlay":             reviewIntegrationBoolFlag,
			"release-scope":                 reviewIntegrationBoolFlag,
			"h":                             reviewIntegrationBoolFlag,
			"help":                          reviewIntegrationBoolFlag,
		}
		selectors = []string{"base-ref", "committed-only", "projection", "workspace-overlay"}
	}
	counts := make(map[string]int, len(selectors))
	selected := make(map[string]bool, len(selectors))
	for _, name := range selectors {
		selected[name] = true
	}
	for index := 0; index < len(args); index++ {
		argument := args[index]
		if argument == "--" || argument == "" || argument == "-" || argument[0] != '-' {
			break
		}
		nameValue := strings.TrimPrefix(strings.TrimPrefix(argument, "-"), "-")
		name, hasValue := nameValue, false
		if separator := strings.IndexByte(nameValue, '='); separator >= 0 {
			name, hasValue = nameValue[:separator], true
		}
		kind, known := shape[name]
		if !known {
			continue
		}
		if selected[name] {
			counts[name]++
		}
		if kind != reviewIntegrationBoolFlag && !hasValue {
			index++
		}
	}
	command := strings.TrimPrefix(operation, "review.")
	for _, name := range selectors {
		if counts[name] > 1 {
			return fmt.Errorf("review %s repeats --%s", command, name)
		}
	}
	return nil
}

// reviewConsentFollowUpBase reassembles the caller's own START invocation as
// the runnable answer stem of the typed consent question. Every selector the
// caller bound is reproduced, and --target pins the exact frozen candidate, so
// the follow-up answers for this candidate and nothing else: if the workspace
// moves, the negotiated freshness check refuses the stale target instead of
// silently consenting to different bytes. The self-describing --target-evidence
// token travels beside the identity hash (#4494), so that refusal names the
// truthful cause instead of looping on an opaque mismatch.
func reviewConsentFollowUpBase(
	cwd, target, evidence string,
	projection reviewtransaction.Projection,
	lineage, baseRef, policy, focus, trace string,
	committedOnly, workspaceOverlay bool,
	contract, runtimeAgent string,
	locale string, intendedScope reviewIntendedUntrackedScope,
) string {
	parts := []string{
		"gentle-ai review start",
		"--contract " + contract,
		"--cwd " + reviewTransitionShellWord(cwd),
		"--target " + target,
	}
	if evidence != "" {
		parts = append(parts, "--target-evidence "+evidence)
	}
	parts = append(parts, "--projection "+string(projection))
	if runtimeAgent != "" {
		parts = append(parts, "--agent "+runtimeAgent)
	}
	if lineage != "" {
		parts = append(parts, "--lineage "+lineage)
	}
	if baseRef != "" {
		parts = append(parts, "--base-ref "+baseRef)
	}
	if committedOnly {
		parts = append(parts, "--committed-only")
	}
	if workspaceOverlay {
		parts = append(parts, "--workspace-overlay")
	}
	if policy != "" {
		parts = append(parts, "--policy "+reviewTransitionShellWord(policy))
	}
	// The focus default never needs restating; only an explicit non-default
	// focus changes what the answered start would select.
	if focus != "" && focus != "reliability" {
		parts = append(parts, "--focus "+focus)
	}
	if trace != "" {
		parts = append(parts, "--trace "+reviewTransitionShellWord(trace))
	}
	if locale != "" {
		parts = append(parts, "--locale "+locale)
	}
	for _, argument := range reviewStartIntendedUntrackedArguments(intendedScope) {
		parts = append(parts, reviewTransitionShellWord("--"+argument.Name+"="+argument.Value))
	}
	return strings.Join(parts, " ")
}

// reviewFacadeStartDeclinedResult projects a consent decline as a typed START
// outcome. No authority exists, so it carries only facts this start already
// computed about the frozen candidate: no lineage, no state, no lenses, and a
// zero correction budget, because no review was selected and nothing persists.
func reviewFacadeStartDeclinedResult(snapshot reviewtransaction.Snapshot, assessment reviewtransaction.RiskAssessment) ReviewFacadeStartResult {
	return ReviewFacadeStartResult{
		Operation: "review/start", Action: "declined",
		SelectedLenses: []string{}, LensBindings: []ReviewFacadeLensBinding{},
		Projection:     facadeProjection(snapshot.Projection),
		TargetIdentity: snapshot.Identity, ChangedFiles: len(snapshot.Paths),
		ChangedLines: assessment.ChangedLines, RiskLevel: assessment.Level,
		RiskEvidence: reviewConsentRiskEvidence(assessment),
		Consent:      ReviewStartConsentDeclinedThisCandidate,
	}
}

func reviewFacadeStartResultFor(action string, lensesRequired bool, authority reviewtransaction.CompactState) ReviewFacadeStartResult {
	legacyBudget, _ := reviewtransaction.CorrectionBudget(authority.OriginalChangedLines)
	result := ReviewFacadeStartResult{
		Operation: "review/start", Action: action, LensesRequired: lensesRequired,
		LineageID: authority.LineageID, State: authority.State, RiskLevel: authority.RiskLevel,
		SelectedLenses: append([]string{}, authority.SelectedLenses...), LensBindings: facadeLensBindings(authority.SelectedLenses),
		Projection:   facadeProjection(authority.InitialSnapshot.Projection),
		ChangedFiles: len(authority.InitialSnapshot.Paths), TargetIdentity: authority.InitialSnapshot.Identity,
		ChangedLines: authority.OriginalChangedLines, CorrectionBudget: legacyBudget,
	}
	if authority.InitialSnapshot.Kind == reviewtransaction.TargetBaseWorkspaceOverlay {
		result.TargetMode = authority.InitialSnapshot.Kind
		result.BaseTree = authority.InitialSnapshot.BaseTree
		result.CandidateTree = authority.InitialSnapshot.CandidateTree
	}
	return result
}

// runReviewFacadeValidateNonDeciding is the shipped delivery-gate route. Gates
// remain syntax-checked commands, but they no longer discover authority, read
// receipts, derive candidates, or decide delivery. The effective RDD mode is the
// only governing read: disabled uses the established disabled/unmanaged report;
// enabled reports the equally non-deciding unmanaged disposition.
func runReviewFacadeValidateNonDeciding(ctx context.Context, args []string, stdout io.Writer) error {
	if err := validateReviewTransitionSelectorFlagCounts(args, ReviewIntegrationOperationValidate); err != nil {
		return err
	}
	flags := newReviewFlagSet("review validate", stdout, "Validate delivery-gate syntax and report the repository policy that governs delivery.")
	cwd := flags.String("cwd", ".", "repository path")
	contract := flags.String("contract", "", "optional negotiated review integration contract")
	_ = flags.String("lineage", "", "accepted historical lineage selector; gates do not read authority")
	gate := flags.String("gate", "", "lifecycle gate: post-apply, pre-commit, pre-push, pre-pr, or release")
	_ = flags.String("base-ref", "", "accepted historical pre-pr publication base")
	_ = flags.String("pre-pr-ci-attestation", "", "accepted historical pre-pr CI attestation")
	_ = flags.String("policy", "", "accepted historical policy artifact")
	_ = flags.String("release-configuration", "", "accepted historical release configuration artifact")
	_ = flags.String("release-generated", "", "accepted historical generated artifact manifest")
	_ = flags.String("release-provenance", "", "accepted historical release provenance artifact")
	_ = flags.String("release-publication-boundary", "", "accepted historical sealed publication boundary artifact")
	_ = flags.String("release-evidence-freshness", "", "accepted historical current release evidence artifact")
	if err := parseReviewFlags(flags, args); err != nil {
		return err
	}
	if reviewHelpRequested(args) {
		return nil
	}
	if flags.NArg() != 0 {
		return reviewPreflightError(fmt.Errorf("unexpected review validate argument %q", flags.Arg(0)))
	}
	negotiated, err := reviewIntegrationNegotiation(flags, *contract)
	if err != nil {
		return err
	}
	if strings.TrimSpace(*gate) == "" || !validReviewIntegrationGate(reviewtransaction.GateKind(*gate)) {
		return reviewPreflightError(fmt.Errorf("review validate requires --gate: one of %s", strings.Join(reviewIntegrationGateNames(), ", ")))
	}
	return runNonDecidingReviewGate(ctx, *cwd, reviewtransaction.GateKind(*gate), negotiated, *contract, stdout)
}

func facadeSelectedLenses(assessment reviewtransaction.RiskAssessment, focus string) ([]string, error) {
	return reviewtransaction.SelectReviewLenses(assessment, focus)
}

func (result facadeReviewerResult) nativeLensResult() reviewtransaction.LensResult {
	findings := make([]reviewtransaction.Finding, len(result.Findings))
	for index, finding := range result.Findings {
		findings[index] = reviewtransaction.Finding{
			ID: finding.ID, Lens: finding.Lens, Location: finding.Location, Severity: finding.Severity,
			Claim: finding.Claim, ProofRefs: append([]string(nil), finding.ProofRefs...),
			EvidenceClass: finding.EvidenceClass, CausalDisposition: finding.CausalDisposition,
		}
	}
	return reviewtransaction.LensResult{Lens: result.Lens, Findings: findings, Evidence: result.Evidence}
}

func (result facadeValidationResult) native(tx reviewtransaction.Transaction) (reviewtransaction.ScopedValidationResult, error) {
	if len(result.OriginalCriteria.Evidence) == 0 || len(result.CorrectionRegression.Evidence) == 0 {
		return reviewtransaction.ScopedValidationResult{}, errors.New("targeted validation requires original_criteria and correction_regression evidence")
	}
	if err := result.conclusive(); err != nil {
		return reviewtransaction.ScopedValidationResult{}, err
	}
	if result.FollowUps == nil {
		result.FollowUps = []reviewtransaction.FollowUp{}
	}
	return reviewtransaction.ScopedValidationResult{
		LedgerIDs: tx.FixFindingIDs, FixCausedFindings: []reviewtransaction.Finding{}, FollowUps: result.FollowUps,
		OriginalCriteria: reviewtransaction.ValidationCheck{
			EvidenceHash: facadeValueHash("original-criteria", result.OriginalCriteria), FixDeltaHash: tx.FixDeltaHash, Passed: result.OriginalCriteria.Passed,
		},
		CorrectionRegression: reviewtransaction.ValidationCheck{
			EvidenceHash: facadeValueHash("correction-regression", result.CorrectionRegression), FixDeltaHash: tx.FixDeltaHash, Passed: result.CorrectionRegression.Passed,
		},
	}, nil
}

func (result facadeValidationResult) compact(fixDeltaHash string, findingIDs []string, request reviewtransaction.TargetedValidationRequest) (reviewtransaction.ScopedValidationResult, error) {
	if len(result.OriginalCriteria.Evidence) == 0 || len(result.CorrectionRegression.Evidence) == 0 {
		return reviewtransaction.ScopedValidationResult{}, errors.New("targeted validation requires original_criteria and correction_regression evidence")
	}
	if err := result.conclusive(); err != nil {
		return reviewtransaction.ScopedValidationResult{}, err
	}
	if !result.CorrectionRegression.Passed {
		if err := reviewProviderValidateFailedRegression(result.CorrectionRegression.Regressions); err != nil {
			return reviewtransaction.ScopedValidationResult{}, err
		}
	}
	if result.TargetedValidationRequestHash != request.RequestHash || result.CorrectionTargetIdentity != request.CorrectionTargetIdentity {
		return reviewtransaction.ScopedValidationResult{}, errors.New("targeted validation result does not bind the provider-owned correction request") // refusal:by-design operator-knowledge: the external validator must echo both bindings from the provider-owned request
	}
	// Inspection gates admission above; only the compact check evidence is
	// retained. Hash that same projection rather than the provider wire shape.
	evidence := reviewProviderTargetedValidatorEvidence(result)
	originalDigest, regressionDigest := evidence.CheckDigests()
	return reviewtransaction.ScopedValidationResult{
		LedgerIDs: append([]string(nil), findingIDs...), FixCausedFindings: []reviewtransaction.Finding{}, FollowUps: evidence.FollowUps,
		TargetedValidationRequestHash: request.RequestHash, CorrectionTargetIdentity: request.CorrectionTargetIdentity,
		OriginalCriteria: reviewtransaction.ValidationCheck{
			EvidenceHash: originalDigest, FixDeltaHash: fixDeltaHash, Passed: evidence.OriginalCriteria.Passed,
		},
		CorrectionRegression: reviewtransaction.ValidationCheck{
			EvidenceHash: regressionDigest, FixDeltaHash: fixDeltaHash, Passed: evidence.CorrectionRegression.Passed,
		},
	}, nil
}

func (result facadeRefuterResult) native() []reviewtransaction.EvidenceResult {
	outcomes := make([]reviewtransaction.EvidenceResult, len(result.Results))
	for index, item := range result.Results {
		outcomes[index] = reviewtransaction.EvidenceResult{
			FindingID: item.FindingID, Outcome: item.Outcome, Proof: strings.Join(item.ProofRefs, "; "),
		}
	}
	return outcomes
}

type facadeRepositoryEvidence struct {
	ctx  context.Context
	repo string
}

// compactReviewInputFromView keeps compact closure routing bound to the
// transaction-owned admitted-role semantics rather than retained projections.
func compactReviewInputFromView(view reviewtransaction.CompactReviewView) reviewtransaction.CompactReviewInput {
	classifications := make([]reviewtransaction.FindingEvidence, 0, len(view.Classifications))
	for _, result := range view.LensResults {
		for _, finding := range result.Findings {
			if classification, found := view.Classifications[finding.ID]; found {
				classifications = append(classifications, classification)
			}
		}
	}
	return reviewtransaction.CompactReviewInput{
		LensResults:     append([]reviewtransaction.LensResult(nil), view.LensResults...),
		Classifications: classifications,
		RefuterOutcomes: append([]reviewtransaction.EvidenceResult(nil), view.RefuterOutcomes...),
	}
}

func prepareCompactReviewerResults(state reviewtransaction.CompactState, results []facadeReviewerResult, refuter facadeRefuterResult, repository ...facadeRepositoryEvidence) (reviewtransaction.CompactReviewInput, error) {
	if len(results) != len(state.SelectedLenses) {
		return reviewtransaction.CompactReviewInput{}, fmt.Errorf("last-event closure requires all %d original reviewer result(s); capture each missing one with `%s` (see `%s` for the exact lineage/target/lens/order bindings)", len(state.SelectedLenses), reviewCaptureResultCommandName(), reviewNextTransitionRefreshCommand)
	}
	lensResults := make([]reviewtransaction.LensResult, len(results))
	classifications := make([]reviewtransaction.FindingEvidence, 0)
	for index, reviewer := range results {
		lensResult := reviewer.nativeLensResult()
		expectedLens := state.SelectedLenses[index]
		if reviewer.Lens != "" {
			providedLens, err := nativeFacadeReviewerLens(reviewer.Lens)
			if err != nil {
				return reviewtransaction.CompactReviewInput{}, fmt.Errorf("reviewer result %d: %w", index+1, err)
			}
			if providedLens != expectedLens {
				return reviewtransaction.CompactReviewInput{}, fmt.Errorf(
					"reviewer result %d lens %q does not match selected lens %q",
					index+1, reviewer.Lens, expectedLens,
				)
			}
		}
		lensResult.Lens = expectedLens
		canonical, err := reviewtransaction.CanonicalCompactLensResult(lensResult)
		if err != nil {
			return reviewtransaction.CompactReviewInput{}, fmt.Errorf("canonicalize reviewer result %d: %w", index+1, err)
		}
		causalityChanged := false
		for findingIndex, finding := range canonical.Findings {
			if !facadeSevere(finding.Severity) {
				continue
			}
			switch finding.CausalDisposition {
			case reviewtransaction.CausalIntroduced, reviewtransaction.CausalBehaviorActivated, reviewtransaction.CausalWorsened:
				if len(repository) == 1 {
					changed, _, err := (reviewtransaction.SnapshotBuilder{Repo: repository[0].repo}).CandidateLocationSupportsCausality(repository[0].ctx, state.InitialSnapshot, finding.Location, finding.CausalDisposition)
					if err != nil {
						return reviewtransaction.CompactReviewInput{}, fmt.Errorf("verify candidate causality for finding %q: %w", finding.ID, err)
					}
					if !changed {
						finding.CausalDisposition = reviewtransaction.CausalUnknown
						canonical.Findings[findingIndex] = finding
						causalityChanged = true
					}
				}
			}
		}
		if causalityChanged {
			canonical.ResultHash = ""
			canonical, err = reviewtransaction.CanonicalCompactLensResult(canonical)
			if err != nil {
				return reviewtransaction.CompactReviewInput{}, fmt.Errorf("canonicalize reviewer result %d after causal admission: %w", index+1, err)
			}
		}
		lensResults[index] = canonical
		for _, finding := range canonical.Findings {
			if !facadeSevere(finding.Severity) {
				continue
			}
			classifications = append(classifications, reviewtransaction.FindingEvidence{
				FindingID: finding.ID, Class: finding.EvidenceClass, Causality: finding.CausalDisposition,
				Proof: strings.Join(finding.ProofRefs, "; "),
			})
		}
	}
	return reviewtransaction.CompactReviewInput{
		LensResults: lensResults, Classifications: classifications, RefuterOutcomes: refuter.native(),
	}, nil
}

func nativeFacadeReviewerLens(lens string) (string, error) {
	switch lens {
	case "risk", reviewtransaction.LensRisk:
		return reviewtransaction.LensRisk, nil
	case "resilience", reviewtransaction.LensResilience:
		return reviewtransaction.LensResilience, nil
	case "readability", reviewtransaction.LensReadability:
		return reviewtransaction.LensReadability, nil
	case "reliability", reviewtransaction.LensReliability:
		return reviewtransaction.LensReliability, nil
	default:
		return "", fmt.Errorf("unsupported reviewer lens %q", lens)
	}
}

func discoverCompactFacadeReview(ctx context.Context, repo, lineage string, _ bool) (reviewtransaction.CompactStore, reviewtransaction.CompactRecord, error) {
	if strings.TrimSpace(lineage) != "" {
		store, err := reviewtransaction.CompactAuthoritativeStore(ctx, repo, lineage)
		if err != nil {
			return reviewtransaction.CompactStore{}, reviewtransaction.CompactRecord{}, err
		}
		record, err := store.Load()
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return reviewtransaction.CompactStore{}, reviewtransaction.CompactRecord{}, reviewCompactFacadeLineageAbsent(lineage)
			}
			return reviewtransaction.CompactStore{}, reviewtransaction.CompactRecord{}, fmt.Errorf("load compact facade review lineage: %w", err)
		}
		return store, record, nil
	}
	stores, err := reviewtransaction.CompactAuthorityLeaves(ctx, repo)
	if err != nil {
		return reviewtransaction.CompactStore{}, reviewtransaction.CompactRecord{}, err
	}
	type candidate struct {
		store  reviewtransaction.CompactStore
		record reviewtransaction.CompactRecord
	}
	candidates := []candidate{}
	for _, store := range stores {
		record, loadErr := store.Load()
		if loadErr != nil {
			continue
		}
		candidates = append(candidates, candidate{store: store, record: record})
	}
	if len(candidates) > 1 {
		active := candidates[:0]
		for _, candidate := range candidates {
			if candidate.record.State.State != reviewtransaction.StateApproved && candidate.record.State.State != reviewtransaction.StateEscalated {
				active = append(active, candidate)
			}
		}
		if len(active) > 0 {
			candidates = active
		}
	}
	if len(candidates) > 1 {
		matching := candidates[:0]
		for _, candidate := range candidates {
			snapshot, buildErr := (reviewtransaction.SnapshotBuilder{Repo: repo}).Build(ctx, reviewtransaction.Target{
				Kind: reviewtransaction.TargetCurrentChanges, Projection: candidate.record.State.InitialSnapshot.Projection,
				IntendedUntracked: candidate.record.State.InitialSnapshot.IntendedUntracked,
			})
			if buildErr == nil && snapshot.CandidateTree == candidate.record.State.CurrentSnapshot.CandidateTree {
				matching = append(matching, candidate)
			}
		}
		if len(matching) > 0 {
			candidates = matching
		}
	}
	if len(candidates) == 0 {
		return reviewtransaction.CompactStore{}, reviewtransaction.CompactRecord{}, reviewCompactFacadeLineageAbsent("")
	}
	if len(candidates) != 1 {
		return reviewtransaction.CompactStore{}, reviewtransaction.CompactRecord{}, errors.New("multiple compact facade review lineages found; specify --lineage")
	}
	return candidates[0].store, candidates[0].record, nil
}

// reviewDisabledUnmanagedReason is the shipped disposition sentence, unchanged
// for every discovery outcome that already reported disabled/unmanaged.
const reviewDisabledUnmanagedReason = "receipt-driven development is disabled and no receipt governs this candidate, so delivery follows ordinary repository policy"

// reviewEnabledUnmanagedReason describes the enabled-mode counterpart. Receipt-
// driven development remains enabled, but shipped gates no longer inspect or
// select authority, so no review authority governs the candidate at this command
// boundary and ordinary repository policy decides delivery.
const reviewEnabledUnmanagedReason = "review enforcement is enabled but no review authority governs this candidate, so delivery follows ordinary repository policy"

type reviewUnmanagedGateContext struct {
	Gate reviewtransaction.GateKind `json:"gate"`
}

// reviewUnmanagedGateResult is intentionally narrower than ReviewValidateResult:
// it serializes context as only the requested gate. No receipt, lineage, denial,
// relation, or next-step data exists because the non-deciding route never reads
// the authority or candidate evidence that could truthfully supply it.
type reviewUnmanagedGateResult struct {
	Schema   string                        `json:"schema"`
	Result   reviewtransaction.GateResult  `json:"result"`
	Allowed  bool                          `json:"allowed"`
	Action   string                        `json:"action"`
	Reason   string                        `json:"reason"`
	Context  reviewUnmanagedGateContext    `json:"context"`
	Delivery reviewtransaction.RDDDelivery `json:"delivery"`
}

// runNonDecidingReviewGate resolves a repository only to determine the effective
// user-owned RDD mode. It intentionally returns before authority discovery,
// receipt reads, candidate construction, pre-push range derivation, managed-asset
// authorization, or any other gate evidence evaluation.
func runNonDecidingReviewGate(ctx context.Context, cwd string, gate reviewtransaction.GateKind, negotiated bool, contract string, stdout io.Writer) error {
	root, err := (reviewtransaction.SnapshotBuilder{Repo: cwd}).ResolveRepositoryRoot(ctx)
	if err != nil {
		return fmt.Errorf("resolve review repository root: %w", err)
	}
	disabled, err := reviewDrivenDevelopmentDisabled(ctx, root)
	if err != nil {
		return err
	}
	if disabled {
		return emitDisabledUnmanagedDelivery(stdout, gate, negotiated, contract)
	}
	return emitEnabledUnmanagedDelivery(stdout, gate, negotiated, contract)
}

// emitDisabledUnmanagedDelivery reports a candidate no receipt governs under a
// user-disabled kill switch.
//
// It never approves: `allowed` stays false, the result is not an allow, and no
// receipt, PASS, or authority is invented. It also never vetoes, because a
// disabled switch defers delivery to ordinary repository policy — hooks, tests,
// and CI stay active and decide — so the command exits successfully and the
// typed result names `disabled/unmanaged` as what governs.
//
// Wave 5 (Gate Cutover) Slice 2, design decision 4: the caller consults the
// kill switch BEFORE any authority read, so this always reports the same
// fixed, generic reason and carries no discovery-kind detail (no Denial, no
// Context beyond the gate) — there is no discovery outcome to describe,
// because discovery never runs. This is an intentional behavior change from
// the pre-Slice-2 shape, which read authority first and then decorated the
// disabled report with what it found (a missing receipt, a stale one, an
// unresolvable target, competing authority, or a damaged inventory). That
// detail-visibility property is still true and still tested — while reviews
// are ON — in review_disabled_reach_test.go / review_disabled_delivery_test.go's
// "...WhileEnabled" siblings; it never applied while disabled, because while
// disabled receipt-driven development does not exist at all.
//
// The whole result is a fixed constant for a given gate, so replaying the
// same request always returns the same bytes, and a decoy/corrupted store
// contributes nothing to it — proven by
// TestDisabledOutputIsByteIdenticalRegardlessOfAuthorityStoreContent.
func emitDisabledUnmanagedDelivery(stdout io.Writer, gate reviewtransaction.GateKind, negotiated bool, contract string) error {
	result := reviewUnmanagedGateResult{
		Schema: ReviewValidateSchema, Result: reviewtransaction.GateInvalidated, Allowed: false,
		Action:   reviewDeliveryPolicyAction,
		Reason:   reviewDisabledUnmanagedReason,
		Delivery: reviewtransaction.RDDDeliveryDisabledUnmanaged,
		Context:  reviewUnmanagedGateContext{Gate: gate},
	}
	return encodeReviewIntegrationOperation(stdout, negotiated, ReviewIntegrationOperationValidate, result, result, contract)
}

// emitEnabledUnmanagedDelivery reports enabled-mode delivery without assigning
// receipt authority. It is a successful repository-policy disposition, never a
// denied gate result: callers must continue through their ordinary hooks, tests,
// and CI rather than interpreting this command as an approval or veto.
func emitEnabledUnmanagedDelivery(stdout io.Writer, gate reviewtransaction.GateKind, negotiated bool, contract string) error {
	result := reviewUnmanagedGateResult{
		Schema: ReviewValidateSchema, Result: reviewtransaction.GateInvalidated, Allowed: false,
		Action: reviewDeliveryPolicyAction, Reason: reviewEnabledUnmanagedReason,
		Context: reviewUnmanagedGateContext{Gate: gate}, Delivery: reviewtransaction.RDDDeliveryUnmanaged,
	}
	return encodeReviewIntegrationOperation(stdout, negotiated, ReviewIntegrationOperationValidate, result, result, contract)
}

func facadePolicyBytes(path string) ([]byte, error) {
	if strings.TrimSpace(path) == "" {
		return []byte(facadeReviewPolicy), nil
	}
	payload, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read facade review policy: %w", err)
	}
	return payload, nil
}

func readFacadeBytes(path string) ([]byte, error) {
	if path == "-" {
		return io.ReadAll(os.Stdin)
	}
	return os.ReadFile(path)
}

var errFacadeArtifactManifestInputNotRegular = errors.New("artifact manifest input must be a regular file")

func facadeValueHash(domain string, value any) string {
	payload, _ := json.Marshal(value)
	sum := sha256.Sum256(append([]byte("gentle-ai.facade-"+domain+"/v1\x00"), payload...))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func facadePayloadHash(payload []byte) string {
	sum := sha256.Sum256(payload)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func facadeSevere(severity string) bool {
	switch strings.ToUpper(strings.TrimSpace(severity)) {
	case "BLOCKER", "CRITICAL":
		return true
	default:
		return false
	}
}
