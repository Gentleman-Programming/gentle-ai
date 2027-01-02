package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
	"github.com/gentleman-programming/gentle-ai/v5/internal/reviewerprovider"
	"github.com/gentleman-programming/gentle-ai/v5/internal/reviewtransaction"
)

// reviewLensContextTimeout bounds the whole assembly, not one read. The surface
// performs two discovery reads plus one patch read per authored or dependency
// lock path; other generated paths use immutable metadata from discovery. A reviewer that never launches
// is the correct outcome when the repository stops
// answering partway through.
const reviewLensContextTimeout = 120 * time.Second

// reviewLensContextByteBudget bounds the immutable candidate evidence this
// surface materializes for one lens. It is exactly the native per-command cap
// every other immutable-diff read in this product already accepts
// (reviewtransaction.MaxFrozenCandidateDiffBytes), rather than a fraction of
// it: a smaller budget would refuse candidates whose risk-tier-counted changed
// lines are small but whose manifest includes many generated or golden paths,
// whose deterministic metadata summaries still belong in the complete review
// context alongside authored patches.
//
// It is enforced by outright refusal. Truncating would hand a reviewer a
// partial view of the candidate while still letting it report a clean result,
// which is the one failure this surface exists to make impossible.
//
// It is also the *only* bound this surface applies. A separate 32-entry cap
// used to sit beside it, inherited unchanged from the deleted advisory-review
// adapter's request validator, where it carried no rationale of its own. A
// count is not a measure of what a reviewer's context costs: it refused 33
// one-line files whose complete evidence was a few kilobytes while admitting
// 32 files that filled this entire budget. Counting entries also made the
// refusal unfixable rather than merely large, because path count is the one
// property splitting a candidate barely changes (issue #3367).
const reviewLensContextByteBudget = reviewtransaction.MaxFrozenCandidateDiffBytes

// reviewLensContextRuntimeBudget returns the effective immutable-candidate
// evidence budget for one runtime identity: the smaller of the unchanged
// native per-command Git diff ceiling above and the provider-declared
// per-runtime context budget. The Git ceiling stays the aggregate bound it
// always was; the runtime cap is the additional conservative provider policy
// on the complete block a runtime is asked to hold, so a candidate that fits
// the repository's own bound is still refused when the runtime that must hold
// it would receive more than the approved context. The runtime identity
// travels from the authoritative state START froze (state.RuntimeAgent); an
// unknown or absent identity fails closed to the same approved cap, never a
// larger budget.
func reviewLensContextRuntimeBudget(runtime string) int {
	ceiling := reviewLensContextByteBudget
	if runtimeBudget := reviewerprovider.RuntimeContextBudget(model.AgentID(runtime)); runtimeBudget < ceiling {
		return runtimeBudget
	}
	return ceiling
}

// The two markers an installed agent definition also names are read from the
// canonical constants both halves share, never respelled here: a reviewer
// admits the block by marker name, so a second spelling on either side is the
// whole of issue #2777.
const (
	reviewLensContextBindingHeader = reviewtransaction.ReviewerBindingMarker
	reviewLensContextContextHeader = reviewtransaction.ReviewerContextMarker
	reviewLensContextTerminator    = reviewtransaction.ReviewerContextTerminator
	reviewLensContextNameStatus    = "GENTLE_AI_REVIEW_NAME_STATUS"
	reviewLensContextNumstat       = "GENTLE_AI_REVIEW_NUMSTAT"
	reviewLensContextInstruction   = "GENTLE_AI_REVIEW_INSTRUCTION"
	reviewLensContextResultSchema  = "GENTLE_AI_REVIEW_RESULT_SCHEMA"
	reviewLensContextPatch         = "GENTLE_AI_REVIEW_PATCH"
	reviewLensContextGenerated     = "GENTLE_AI_REVIEW_GENERATED"
)

// reviewLensContextBinding is the machine data a relaying orchestrator used to
// be asked to author by hand. Every field is provider-derived, and `order` is
// an int here so it can never reach a reviewer as the string "0".
type reviewLensContextBinding struct {
	Lineage           string `json:"lineage"`
	Target            string `json:"target"`
	Lens              string `json:"lens"`
	Order             int    `json:"order"`
	Revision          string `json:"revision"`
	RepositoryContext string `json:"repository_context"`
	SubjectHash       string `json:"subject_hash"`
	// requestContext is the verbatim request START froze for this authority,
	// or "" without one. It is never serialized into the binding line: the
	// SubjectHash already commits to it through the capture phase revision,
	// and it travels here only so every block for this slot renders it.
	requestContext string
}

// reviewLensContextError is a typed, path-free refusal. Code is the first token
// so a caller branches on it without parsing prose, and Action always names
// something the caller can actually carry out.
type reviewLensContextError struct {
	Code   string
	Action string
}

func (err *reviewLensContextError) Error() string {
	return fmt.Sprintf("%s: provider-owned reviewer lens context was not produced; %s", err.Code, err.Action)
}

func reviewLensContextRefusal(code, action string) error {
	return reviewPreflightError(&reviewLensContextError{Code: code, Action: action})
}

const (
	reviewLensContextRefreshAction = "ask the parent orchestrator to refresh the exact native next transition by running " +
		reviewNextTransitionRefreshCommandV21 + ", then run this operation again with the tokens it returns"
	reviewLensContextBudgetAction = "immutable candidate evidence is never truncated and retrying this candidate cannot succeed; " +
		"split the candidate into a chained sequence of smaller reviewable commits, each under the budget, then refresh the exact native next transition by running " +
		reviewNextTransitionRefreshCommandV21 + " and execute the returned transition for the reduced scope"
	reviewLensContextStartBudgetRefreshCommand = "gentle-ai review status --contract " + ReviewIntegrationContractV2 + " --next-transition --base-ref HEAD~1 --committed-only"
	reviewLensContextStartBudgetAction         = "no review authority was created, so nothing has to be abandoned or repaired; " +
		"immutable candidate evidence is never truncated and retrying this exact candidate cannot succeed, so " + reviewLensContextStartSplitAction
	// reviewLensContextStartUnpairedAction is START's remedy when Git failed to
	// pair renames: that failure can be the whole oversize, so one retry comes
	// before the split.
	reviewLensContextStartUnpairedAction = "no review authority was created, so nothing has to be abandoned or repaired; " +
		"Git could not pair renamed files this time, so any moved file may have been counted twice: run this same review start once more, " +
		"and if this candidate is refused again, " + reviewLensContextStartSplitAction
	reviewLensContextStartSplitAction = "split it into a chained sequence of smaller reviewable commits, each under the budget; " +
		"from the repository with a smaller commit checked out, refresh the exact native next transition by running `" + reviewLensContextStartBudgetRefreshCommand +
		"` and execute the returned transition for the reduced scope"
	// reviewLensContextStartRequestBudgetAction replaces the split remedy when
	// the candidate alone fits and only the frozen request overflows.
	reviewLensContextStartRequestBudgetAction = "no review authority was created, so nothing has to be abandoned or repaired; " +
		"the candidate alone fits the budget and the --request-context file is the oversized part, and it is never truncated, " +
		"so shorten the request file or omit --request-context, then run this same review start again"
	// reviewLensContextStartRequestShareAction is appended to the split remedy
	// when the request is part of an oversize the candidate also exceeds.
	reviewLensContextStartRequestShareAction = "; the --request-context file counts against the same budget, so also shorten it or omit the flag"
	reviewLensContextEmptyPatchAction        = "one content-changing path produced no patch bytes at all, which no legitimate candidate does; " +
		"refresh the exact native next transition by running " + reviewNextTransitionRefreshCommandV21 +
		" and run this operation again, and if the same path keeps producing no patch treat it as a native inspection defect and stop retrying"
	reviewLensContextDeadlineAction = "refresh the exact native next transition by running " + reviewNextTransitionRefreshCommandV21 +
		", then execute the returned transition once; if the same lens slot reaches the same deadline again, an identical retry cannot change its frozen scope or deadline, so split the candidate into a chained sequence of smaller reviewable commits, then refresh the exact native next transition by running " + reviewNextTransitionRefreshCommandV21 + " and execute the returned transition for the reduced scope"
	reviewLensContextConflictAction = "this frozen lens slot already recorded a reviewer context produced by a different mechanism, and audit history is never rewritten; " +
		"produce this lens context by the same mechanism that already recorded one, or start a review for a fresh candidate by running " +
		reviewNextTransitionRefreshCommandV21
	// reviewLensContextCollectionClosedAction is issue #4019's fix: once
	// collection closes (correction_required, validating, escalated, approved,
	// ...), no next_transition ever re-offers lens-context tokens again, so the
	// generic "refresh the transition, then run this operation again" hint is
	// unfollowable. The admitted findings that closed collection are readable
	// through review status's own provider-owned surface instead.
	reviewLensContextCollectionClosedAction = "reviewer lens context is produced only while its capture is still open; a capture already closed to correction, validation, escalation, or approval has no lens-context tokens to refresh -- run " +
		reviewNextTransitionRefreshCommandV21 + " and read the admitted findings from its next_transition.correction_request.findings instead of retrying lens-context"
)

// RunReviewLensContext emits the finished reviewer lens context for one
// selected lens: the provider-authored binding, the provider-authored capture
// context, and the materialized immutable candidate evidence, budget already
// applied and refusals already resolved.
//
// It takes the two opaque tokens the collect transition already carries and
// nothing else. The repository context handle is a digest that commits to the
// lineage, target identity, revision, and repository identity, so those four
// values are recovered from the handle rather than relayed; the selected order
// is recovered from the lens. There is nothing left for a caller to assemble,
// and therefore nothing for it to author incorrectly.
//
// First dispatch on a tracked Pi review changes the store revision only.
func RunReviewLensContext(args []string, stdout io.Writer) error {
	payload, err := runReviewLensContext(args, stdout, reviewLensContextDependencies())
	if err != nil {
		return err
	}
	// Assembly completes entirely in memory before a single byte is delivered:
	// a partially written block is indistinguishable to a reviewer from a small
	// candidate, and would let a refusal read as a clean review.
	_, err = stdout.Write(payload)
	return err
}

// reviewLensContextDeps isolates the three boundaries this surface cannot
// provoke from a real repository: the aggregate deadline, authority discovery,
// and the native inspection that must never return silent emptiness for a
// content-changing path.
type reviewLensContextDeps struct {
	timeout  time.Duration
	resolve  func(context.Context, string, string, reviewtransaction.ReviewRepositoryContextBinding) (string, reviewtransaction.ReviewRepositoryContextBinding, error)
	discover func(context.Context, string, string, bool) (reviewtransaction.CompactStore, reviewtransaction.CompactRecord, error)
	prepare  func(reviewtransaction.SnapshotBuilder, context.Context, reviewtransaction.Snapshot) (reviewLensCandidateInspector, error)
	inspect  func(context.Context, reviewLensCandidateInspector, string, int, string) ([]byte, error)
	close    func(reviewLensCandidateInspector) error
}

type reviewLensCandidateInspector interface {
	FrozenCandidateContext() reviewtransaction.FrozenCandidateContext
	Inspect(context.Context, string, int, string) ([]byte, error)
	Close() error
}

func reviewLensContextDependencies() reviewLensContextDeps {
	return reviewLensContextDeps{
		timeout:  reviewLensContextTimeout,
		resolve:  reviewtransaction.ResolveReviewRepositoryContextBinding,
		discover: discoverCompactFacadeReview,
		prepare: func(builder reviewtransaction.SnapshotBuilder, ctx context.Context, snapshot reviewtransaction.Snapshot) (reviewLensCandidateInspector, error) {
			return builder.PrepareCandidateInspector(ctx, snapshot)
		},
		inspect: func(ctx context.Context, inspector reviewLensCandidateInspector, operation string, pathIndex int, side string) ([]byte, error) {
			return inspector.Inspect(ctx, operation, pathIndex, side)
		},
		close: func(inspector reviewLensCandidateInspector) error { return inspector.Close() },
	}
}

func runReviewLensContext(args []string, help io.Writer, deps reviewLensContextDeps) (payload []byte, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), deps.timeout)
	defer cancel()
	flags := newReviewFlagSet("review lens-context", help,
		"Emit the finished reviewer lens context for one selected lens. Records first dispatch on new Pi reviews.\n\nForm: --cwd <repo> --repository-context <handle> --lineage <id> --target <sha256> --expected-revision <sha256> --lens <lens> [--delivery provider_command|runtime_interception]\n\nEvery token is carried verbatim by the collect transition; nothing else is accepted, and nothing is left for the caller to assemble.")
	cwd := flags.String("cwd", ".", "repository path the provider-issued context is verified against")
	repositoryContext := flags.String("repository-context", "", "opaque provider-issued repository context")
	lineage := flags.String("lineage", "", "exact review lineage identifier")
	target := flags.String("target", "", "exact frozen target identity")
	revision := flags.String("expected-revision", "", "exact reviewing authority revision")
	lens := flags.String("lens", "", "exact selected lens")
	delivery := flags.String("delivery", string(reviewtransaction.ReviewerContextLevelProviderCommand),
		"deprecated compatibility option; reviewer context is ephemeral and never persisted")
	if err := parseReviewFlags(flags, args); err != nil {
		return nil, err
	}
	if reviewHelpRequested(args) {
		return nil, nil
	}
	requested := reviewtransaction.ReviewRepositoryContextBinding{
		LineageID: strings.TrimSpace(*lineage), TargetIdentity: strings.TrimSpace(*target), Revision: strings.TrimSpace(*revision),
	}
	if flags.NArg() != 0 || strings.TrimSpace(*repositoryContext) == "" || strings.TrimSpace(*lens) == "" ||
		requested.LineageID == "" || requested.TargetIdentity == "" || requested.Revision == "" {
		return nil, reviewPreflightError(errors.New("review lens-context requires the exact provider-issued repository context, lineage, target, expected revision, and lens carried by the collect transition; run `gentle-ai review lens-context --help` for the closed command form"))
	}

	level := reviewtransaction.ReviewerContextLevel(strings.TrimSpace(*delivery))
	if level == reviewtransaction.ReviewerContextLevelProviderContract {
		return nil, reviewPreflightError(errors.New("review lens-context delivery provider_contract is reserved for Go-owned provider execution and cannot be declared by callers")) // refusal:by-design world-action: current context delivery has no durable provenance record
	}
	if !reviewtransaction.ReviewerContextLevelAccepted(level) {
		return nil, reviewPreflightError(fmt.Errorf("unknown reviewer context delivery %q; run `gentle-ai review lens-context --help` for the closed command form", *delivery))
	}

	authority, err := resolveReviewLensAuthority(ctx, deps, *cwd, strings.TrimSpace(*repositoryContext), strings.TrimSpace(*lens), requested)
	if err != nil {
		return nil, err
	}
	defer func() {
		payload, err = reviewLensContextCleanup(ctx, payload, err, func() error { return deps.close(authority.Inspector) })
	}()
	block, err := reviewLensContextBlock(ctx, deps, authority.Inspector, authority.Binding, authority.Subject, authority.Frozen, authority.RuntimeAgent)
	if err != nil {
		return nil, err
	}
	if expired := reviewLensContextDeadline(ctx, ctx.Err()); expired != nil {
		return nil, expired
	}
	if err := recordReviewDispatch(ctx, authority.Store, authority.Record, &authority.Subject); err != nil {
		return nil, err
	}
	return block, nil
}

func recordReviewDispatch(ctx context.Context, store reviewtransaction.CompactStore, record reviewtransaction.CompactRecord, subject *reviewtransaction.ArtifactSubject) error {
	var denied error
	err := store.RecordReviewerDispatch(ctx, record, subject, func(ctx context.Context, root string) error {
		denied = authorizeReviewAuthorityMutation(ctx, root)
		return denied
	})
	return reviewDispatchRefusal(ctx, err, denied)
}

// reviewDispatchRefusal keeps an authorization refusal as it is, unless the
// authorization itself ran out of time or was canceled.
func reviewDispatchRefusal(ctx context.Context, err, denied error) error {
	if err == nil {
		return nil
	}
	if denied != nil && !errors.Is(denied, context.DeadlineExceeded) && !errors.Is(denied, context.Canceled) {
		return err
	}
	if expired := reviewLensContextDeadline(ctx, err); expired != nil {
		return expired
	}
	return reviewLensContextRefusal("lens_context_authority_unavailable", reviewLensContextRefreshAction)
}

// reviewLensContextProbeOutcome is what a representability probe learned. The
// first two are verdicts about the candidate; the third is a fact about the
// probe, and the type exists so they never collapse into each other.
type reviewLensContextProbeOutcome int

const (
	reviewLensContextRepresentable reviewLensContextProbeOutcome = iota // every lens assembled in full, inside the budget
	reviewLensContextOverBudget                                         // one lens exceeded it: deterministic and permanent
	reviewLensContextUnproven                                           // never decided: the candidate may fit perfectly well
)

// errReviewLensContextRenamesUnpaired marks an over-budget verdict that Git's
// failure to pair renames may explain.
var errReviewLensContextRenamesUnpaired = errors.New("git could not pair the renamed files of the candidate") // refusal:by-design operator-knowledge: START consumes this sentinel and adds the bounded retry to its own refusal; it is never shown

// reviewLensContextBudgetProbe assembles the complete immutable evidence for
// every lens a review selected, proves the non-lens role envelopes still fit
// around that same evidence, and classifies the candidate. It derives the
// opaque handle without publishing it, records no emission, and writes nothing.
//
// Both measurements are needed because the roles are delivered differently. A
// lens block carries patch bytes raw; a refuter or targeted-validator prompt
// carries them through json.Marshal, which doubles every quote, backslash,
// newline and tab. Classifying on the raw block alone admitted quote-dense
// candidates that no role prompt could hold, which is the unexecutable lineage
// this probe exists to prevent, reached through the envelope rather than
// through the evidence. reviewProviderRoleEnvelopeFloor charges what is
// knowable before a lens has run.
//
// The third outcome is the one that matters. Every stop that is not the budget
// refusal -- an unreachable tree, an expired deadline, any other typed refusal
// -- ends the probe and returns its cause, because before issue #3367 those
// failures read exactly like a candidate that fits, which let a caller be
// handed a reviewer slot nothing had verified was fillable.
func reviewLensContextBudgetProbe(
	ctx context.Context, deps reviewLensContextDeps, repo string,
	state reviewtransaction.CompactState, revision string, runtime model.AgentID,
) (reviewLensContextProbeOutcome, error) {
	assemblyContext, cancel := context.WithTimeout(ctx, deps.timeout)
	defer cancel()
	inspector, err := deps.prepare(reviewtransaction.SnapshotBuilder{Repo: repo}, assemblyContext, state.InitialSnapshot)
	if err != nil {
		return reviewLensContextUnproven, err
	}
	defer deps.close(inspector)
	frozen := inspector.FrozenCandidateContext()
	// An over-budget verdict carries a cause only when unpaired renames may
	// explain it (issue #6331).
	var overBudgetCause error
	if frozen.RenamePairingDegraded {
		overBudgetCause = errReviewLensContextRenamesUnpaired
	}
	// Measure with the handle the lens block will really carry: the runtime
	// driving this call -- by the same rule STATUS emission follows -- decides
	// whether that is the sealed rctx3 handle or the shorter rctx2 digest.
	deriveContext := reviewtransaction.DeriveReviewRepositoryContextHandle
	if reviewEffectiveRuntime(runtime, state.RuntimeAgent) == model.AgentOpenCode {
		deriveContext = reviewtransaction.DeriveOpenCodeReviewRepositoryContextHandle
	}
	repositoryContext, err := deriveContext(assemblyContext, repo, reviewtransaction.ReviewRepositoryContextBinding{
		LineageID: state.LineageID, TargetIdentity: state.InitialSnapshot.Identity, Revision: revision,
	})
	if err != nil {
		return reviewLensContextUnproven, err
	}
	for order, lens := range state.SelectedLenses {
		subject, subjectErr := reviewtransaction.NewArtifactSubject(state, revision, frozen, lens, order, "")
		if subjectErr != nil {
			return reviewLensContextUnproven, subjectErr
		}
		_, assemblyErr := reviewLensContextBlock(assemblyContext, deps, inspector, reviewLensContextBinding{
			Lineage: state.LineageID, Target: state.InitialSnapshot.Identity, Lens: lens, Order: order,
			Revision: revision, RepositoryContext: repositoryContext, SubjectHash: subject.SubjectHash,
			requestContext: reviewFrozenRequestContext(state),
		}, subject, frozen, state.RuntimeAgent)
		var refusal *reviewLensContextError
		if errors.As(assemblyErr, &refusal) && refusal.Code == "lens_context_budget_exceeded" {
			return reviewLensContextOverBudget, overBudgetCause
		}
		if assemblyErr != nil {
			return reviewLensContextUnproven, assemblyErr
		}
	}
	// The lens block is raw; a refuter or validator prompt is JSON-serialized.
	// Proving only the raw block leaves the escaped envelope unmeasured, which
	// is the same unexecutable lineage reached through a different door.
	frozenPolicy := ""
	if state.FrozenPolicyContent != nil {
		frozenPolicy = *state.FrozenPolicyContent
	}
	if floorErr := reviewProviderRoleEnvelopeFloor(assemblyContext, deps, inspector, state.RuntimeAgent, frozenPolicy, reviewFrozenRequestContext(state)); floorErr != nil {
		var refusal *reviewLensContextError
		if errors.As(floorErr, &refusal) && refusal.Code == "lens_context_budget_exceeded" {
			return reviewLensContextOverBudget, overBudgetCause
		}
		return reviewLensContextUnproven, floorErr
	}
	return reviewLensContextRepresentable, nil
}

// reviewLensContextStatusBudgetExhausted proves the deterministic budget
// refusal for the frozen slots STATUS would otherwise reoffer, and only that.
//
// An unproven probe answers false rather than degrading STATUS: this runs only
// after the captured artifacts verified, so reporting its cause as that
// discovery's failure would turn a transient hiccup into a terminal
// captured-artifact verdict about something that never happened. The launch
// this keeps offering re-runs the same assembly against the same frozen trees
// and refuses with its own typed, refreshable cause.
//
// START refuses an unrepresentable candidate before persisting anything, but
// it is not the only surface that creates authority: `review recover` mints a
// successor from a new snapshot with new lenses and runs no budget check of
// its own (the START guard has exactly one call site, review_facade.go:2193).
// So this classifies live lineages on the current build, not only ones an
// older build left behind, and it is a real guard rather than an upgrade-path
// defence. A recovered over-budget lineage does not ARRIVE as the dead-end
// this issue closes: it lands with no admitted role results, so
// compactPristineReviewing holds and `review invalidate` accepts it.
// TestRecoveredOverBudgetLineageStopsTypedAndArrivesWithItsExitIntact proves
// that by execution.
//
// That exit is not an invariant, and nothing here enforces it. Two separately
// tracked paths lose it: a direct `review capture-result --input`, which never
// consults this guard (its only production call site is STATUS) and whose
// admitted result makes compactPristineReviewing false; and a drifted
// worktree, because `review invalidate` also rebuilds current-snapshot
// evidence and refuses when the live tree no longer matches. Read the
// guarantee as "the exit is there when the lineage arrives", never as "the
// exit cannot be lost".
func reviewLensContextStatusBudgetExhausted(ctx context.Context, repo string, state reviewtransaction.CompactState, revision string, runtime model.AgentID) bool {
	// An undecided probe is deliberately NOT refused here. A candidate whose
	// diff exceeds the native Git ceiling reaches this surface as an assembly
	// failure, and c6e6a1e4 (#1689) made exactly that candidate startable on
	// purpose: START carries frozen tree references instead of an eager diff,
	// so a change larger than any inline limit stays addressable. Refusing on
	// an undecided outcome would retract that.
	outcome, _ := reviewLensContextBudgetProbe(ctx, reviewLensContextDependencies(), repo, state, revision, runtime)
	return outcome == reviewLensContextOverBudget
}

// reviewEffectiveRuntime is the runtime a STATUS renders for: the declared
// --agent, else Pi when the exact Pi relay handshake is present (the same
// proof that admits Pi, so the invocation is Pi-driven), else the runtime the
// lineage froze at START. A lineage that froze no runtime keeps the manual
// route.
func reviewEffectiveRuntime(declared model.AgentID, frozen string) model.AgentID {
	if declared != "" {
		return declared
	}
	if frozen != "" && os.Getenv(reviewPiHostRelayContractEnvironment) == reviewPiHostRelayContract {
		return model.AgentPi
	}
	return model.AgentID(frozen)
}

// reviewLensContextCompactAtomicStartBudgetRefusal applies the complete-evidence
// bound to the compact authority START will create or replay. It derives the
// provisional compact revision in memory, never opens or discovers authority
// storage, and therefore keeps an over-budget refusal persistence-free.
func reviewLensContextCompactAtomicStartBudgetRefusal(
	ctx context.Context, repo string, request reviewtransaction.CompactAtomicStartRequest,
) error {
	if len(request.Binding.SelectedLenses) == 0 {
		return nil
	}
	state := request.State
	binding := request.Binding
	binding.Selector.IntendedUntracked = append([]string(nil), binding.Selector.IntendedUntracked...)
	binding.Selector.LedgerIDs = append([]string(nil), binding.Selector.LedgerIDs...)
	binding.SelectedLenses = append([]string(nil), binding.SelectedLenses...)
	state.InitialAtomicStart = &binding
	revision, err := reviewtransaction.CompactRevisionForState(state)
	if err != nil {
		return reviewPreflightError(fmt.Errorf("derive compact atomic START reviewer-context binding: %w", err))
	}
	// START freezes this runtime, so it is the one every later STATUS of the
	// same runtime will render for.
	outcome, cause := reviewLensContextBudgetProbe(ctx, reviewLensContextDependencies(), repo, state, revision, model.AgentID(state.RuntimeAgent))
	if outcome != reviewLensContextOverBudget {
		return nil
	}
	reason, action := reviewLensContextStartBudgetReason, reviewLensContextStartBudgetAction
	if errors.Is(cause, errReviewLensContextRenamesUnpaired) {
		reason, action = reviewLensContextStartUnpairedReason, reviewLensContextStartUnpairedAction
	}
	// A frozen request is charged against the same budget, so the remedy
	// depends on whether the candidate alone fits: probing it without the
	// request tells a request that must shrink from a candidate that must split.
	if state.FrozenRequestContext != nil {
		alone := state
		alone.FrozenRequestContext = nil
		if aloneOutcome, _ := reviewLensContextBudgetProbe(ctx, reviewLensContextDependencies(), repo, alone, revision, model.AgentID(state.RuntimeAgent)); aloneOutcome == reviewLensContextRepresentable {
			reason, action = reviewLensContextStartRequestBudgetReason, reviewLensContextStartRequestBudgetAction
		} else {
			action += reviewLensContextStartRequestShareAction
		}
	}
	return reviewPreflightRefusal(reason, &reviewLensContextError{Code: "lens_context_budget_exceeded", Action: action})
}

// reviewLensContextStartBudgetReason classifies START's budget refusal. The
// default "correct the request you sent" shape would be an actively wrong
// instruction here: no projection or lineage makes an over-budget candidate
// representable, and raising the bound would only move the cliff. The one
// flag that can is --request-context, when its file is part of the oversize;
// that case is reviewLensContextStartRequestBudgetReason, or an extra remedy
// sentence when the candidate alone also exceeds the budget. The contract
// message stays inside the published 240-character bound and says the two
// things a caller acts on -- that nothing was created, and that the change has
// to be reviewed as smaller candidates. The exact runnable continuation
// travels with the cause.
var reviewLensContextStartBudgetReason = reviewPreflightReason{
	Code:       "lens_context_budget_exceeded",
	Message:    "The candidate's complete reviewer evidence exceeds the native context budget, so no review authority was created; review this change as smaller candidates that each fit under it.",
	NextAction: "stop",
}

// reviewLensContextStartUnpairedReason is START's budget refusal when Git
// failed to pair renames: one retry comes before the split.
var reviewLensContextStartUnpairedReason = reviewPreflightReason{
	Code:       "lens_context_budget_exceeded",
	Message:    "The reviewer evidence exceeds the native context budget, but Git could not pair renamed files, so moved files may count twice. No review authority was created; run the same gentle-ai review start once more before splitting this change.",
	NextAction: "stop",
}

// reviewLensContextStartRequestBudgetReason is START's budget refusal when the
// candidate alone fits and the frozen request is what overflows: splitting the
// candidate cannot help, so the message names the request instead.
var reviewLensContextStartRequestBudgetReason = reviewPreflightReason{
	Code: "lens_context_budget_exceeded",
	// refusal:by-design operator-knowledge: only the caller can shorten the request file it supplied
	Message:    "The candidate fits the native context budget, but with the --request-context file it does not, so no review authority was created; shorten the request file or omit --request-context.",
	NextAction: "stop",
}

// reviewLensAuthority is the resolved provider-owned binding, subject, and
// frozen candidate context for one selected lens slot: the common prefix
// every surface that needs frozen-candidate reviewer input shares.
// resolveReviewLensAuthority is the only place that turns an opaque repository
// context and a lens name into native authority.
type reviewLensAuthority struct {
	Record       reviewtransaction.CompactRecord
	Store        reviewtransaction.CompactStore
	Binding      reviewLensContextBinding
	Subject      reviewtransaction.ArtifactSubject
	Frozen       reviewtransaction.FrozenCandidateContext
	Inspector    reviewLensCandidateInspector
	RuntimeAgent string
}

// resolveReviewLensAuthority recovers the exact lineage, target, revision,
// order, subject, and frozen candidate context from the two opaque tokens a
// caller supplies: the provider-issued repository context and the selected
// lens. Both repositoryContext and lens must already be trimmed.
func resolveReviewLensAuthority(ctx context.Context, deps reviewLensContextDeps, repo, repositoryContext, lens string, requested reviewtransaction.ReviewRepositoryContextBinding) (reviewLensAuthority, error) {
	root, binding, err := deps.resolve(ctx, repo, repositoryContext, requested)
	if err != nil {
		// The deadline is checked before classification: an expired aggregate
		// deadline is not evidence that the repository context is unavailable,
		// and reporting it as such would send a caller to refresh a transition
		// that was never the problem.
		if expired := reviewLensContextDeadline(ctx, err); expired != nil {
			return reviewLensAuthority{}, expired
		}
		return reviewLensAuthority{}, reviewRepositoryContextResolutionFailure(err)
	}
	store, record, err := deps.discover(ctx, root, binding.LineageID, false)
	if err != nil {
		if expired := reviewLensContextDeadline(ctx, err); expired != nil {
			return reviewLensAuthority{}, expired
		}
		return reviewLensAuthority{}, reviewLensContextRefusal("lens_context_authority_unavailable", reviewLensContextRefreshAction)
	}
	state := record.State
	if state.InitialSnapshot.Identity != binding.TargetIdentity {
		return reviewLensAuthority{}, reviewLensContextRefusal("lens_context_binding_stale", reviewLensContextRefreshAction)
	}
	if state.State != reviewtransaction.StateReviewing {
		return reviewLensAuthority{}, reviewLensContextRefusal("lens_context_unavailable_after_collection", reviewLensContextCollectionClosedAction)
	}
	if state.CapturePhaseRevision != binding.Revision {
		return reviewLensAuthority{}, reviewLensContextRefusal("lens_context_binding_stale", reviewLensContextRefreshAction)
	}
	order, err := reviewLensContextSelectedOrder(state.SelectedLenses, lens)
	if err != nil {
		return reviewLensAuthority{}, err
	}

	builder := reviewtransaction.SnapshotBuilder{Repo: root}
	inspector, err := deps.prepare(builder, ctx, state.InitialSnapshot)
	if err != nil {
		return reviewLensAuthority{}, reviewLensContextInspectionFailure(ctx, err)
	}
	frozen := inspector.FrozenCandidateContext()
	subject, err := reviewtransaction.NewArtifactSubject(state, state.CapturePhaseRevision, frozen, state.SelectedLenses[order], order, "")
	if err != nil {
		if cleanupErr := inspector.Close(); cleanupErr != nil {
			err = errors.Join(err, cleanupErr)
		}
		return reviewLensAuthority{}, reviewLensContextInspectionFailure(ctx, err)
	}

	return reviewLensAuthority{
		Record: record, Store: store,
		Binding: reviewLensContextBinding{
			Lineage: binding.LineageID, Target: binding.TargetIdentity, Lens: state.SelectedLenses[order], Order: order,
			Revision: binding.Revision, RepositoryContext: repositoryContext, SubjectHash: subject.SubjectHash,
			requestContext: reviewFrozenRequestContext(state),
		},
		Subject: subject, Frozen: frozen, Inspector: inspector, RuntimeAgent: state.RuntimeAgent,
	}, nil
}

// reviewLensContextSelectedOrder recovers the frozen selected order from the
// lens alone. A review's selected lenses are always distinct — canonical 4R is
// the four supported lenses and every other tier selects at most one — so the
// lens identifies its slot without the caller relaying an index. A duplicate is
// refused rather than guessed at, because silently picking the first slot would
// bind a reviewer to a position it was not assigned.
func reviewLensContextSelectedOrder(selected []string, lens string) (int, error) {
	first := slices.Index(selected, lens)
	if first < 0 {
		return 0, reviewLensContextRefusal("lens_context_lens_not_selected", reviewLensContextRefreshAction)
	}
	if slices.Index(selected[first+1:], lens) >= 0 {
		return 0, reviewLensContextRefusal("lens_context_lens_ambiguous", reviewLensContextRefreshAction)
	}
	return first, nil
}

type reviewLensContextNumstatEntry struct {
	additions int
	deletions int
	binary    bool
}

type reviewLensContextGeneratedSummary struct {
	Path              string                                `json:"path"`
	Status            reviewtransaction.CandidatePathStatus `json:"status"`
	Additions         int                                   `json:"additions"`
	Deletions         int                                   `json:"deletions"`
	OldMode           string                                `json:"old_mode"`
	NewMode           string                                `json:"new_mode"`
	Deleted           bool                                  `json:"deleted"`
	TypeChanged       bool                                  `json:"type_changed"`
	ModeOnly          bool                                  `json:"mode_only"`
	IntendedUntracked bool                                  `json:"intended_untracked"`
	Binary            bool                                  `json:"binary"`
	OldObjectID       string                                `json:"old_object_id"`
	NewObjectID       string                                `json:"new_object_id"`
	Generated         bool                                  `json:"generated"`
	ContentOmitted    bool                                  `json:"content_omitted"`
	Disclosure        string                                `json:"content_disclosure"`
}

func reviewLensContextParseNumstat(payload []byte, manifest []reviewtransaction.ChangedPathManifestEntry) (map[string]reviewLensContextNumstatEntry, error) {
	expected := make(map[string]struct{}, len(manifest))
	for _, entry := range manifest {
		expected[entry.Path] = struct{}{}
	}
	stats := make(map[string]reviewLensContextNumstatEntry, len(manifest))
	for _, line := range strings.Split(strings.TrimSuffix(string(payload), "\n"), "\n") {
		if line == "" {
			continue
		}
		fields := strings.SplitN(line, "\t", 3)
		if len(fields) != 3 {
			return nil, fmt.Errorf("immutable numstat metadata is malformed: %q", line) // refusal:by-design world-action: numstat bytes come from Go's own frozen-tree inspection, so a malformed line is a native inspection defect no command can repair
		}
		path := fields[2]
		if strings.HasPrefix(path, `"`) {
			decoded, err := strconv.Unquote(path)
			if err != nil {
				return nil, fmt.Errorf("decode immutable numstat path %q: %w", path, err)
			}
			path = decoded
		}
		if _, ok := expected[path]; !ok {
			return nil, fmt.Errorf("immutable numstat metadata names unexpected path %q", path) // refusal:by-design world-action: numstat output and the frozen manifest both come from Go's own inspection; a disagreement is a native inspection defect requiring a code fix
		}
		if _, duplicate := stats[path]; duplicate {
			return nil, fmt.Errorf("immutable numstat metadata repeats path %q", path) // refusal:by-design world-action: numstat output is Go's own frozen-tree read; a repeated path is a native inspection defect requiring a code fix
		}
		stat := reviewLensContextNumstatEntry{}
		if fields[0] == "-" || fields[1] == "-" {
			if fields[0] != "-" || fields[1] != "-" {
				return nil, fmt.Errorf("immutable numstat metadata has incomplete binary counts for %q", path) // refusal:by-design world-action: binary numstat counts come from Go's own frozen-tree read; an incomplete pair is a native inspection defect requiring a code fix
			}
			stat.binary = true
		} else {
			var err error
			stat.additions, err = strconv.Atoi(fields[0])
			if err != nil || stat.additions < 0 {
				return nil, fmt.Errorf("immutable numstat additions for %q are invalid", path) // refusal:by-design world-action: addition counts come from Go's own frozen-tree read; a negative or unparsable count is a native inspection defect requiring a code fix
			}
			stat.deletions, err = strconv.Atoi(fields[1])
			if err != nil || stat.deletions < 0 {
				return nil, fmt.Errorf("immutable numstat deletions for %q are invalid", path) // refusal:by-design world-action: deletion counts come from Go's own frozen-tree read; a negative or unparsable count is a native inspection defect requiring a code fix
			}
		}
		stats[path] = stat
	}
	if len(stats) != len(expected) {
		return nil, fmt.Errorf("immutable numstat metadata covers %d paths, want %d", len(stats), len(expected)) // refusal:by-design world-action: numstat output and the frozen manifest both come from Go's own inspection; partial coverage is a native inspection defect requiring a code fix
	}
	return stats, nil
}

// Accounting classification and semantic evidence policy are independent.
// Both lens and non-lens roles must make the same omission decision.
func reviewLensContextOmitsContent(entry reviewtransaction.ChangedPathManifestEntry) bool {
	return entry.Generated && !reviewtransaction.IsDependencyLockCandidatePath(entry.Path)
}

// reviewLensContextMoveNote replaces the patch of a moved file's old path in
// what a lens or another provider role is given. A rename patch covers both
// paths, so it is delivered once, under the new path (issue #6331). A new path
// that omits its content cannot carry it, so the old one keeps the patch.
func reviewLensContextMoveNote(frozen reviewtransaction.FrozenCandidateContext, entry reviewtransaction.ChangedPathManifestEntry) (string, bool) {
	moved, ok := frozen.RenamedTo(entry)
	if !ok || reviewLensContextOmitsContent(moved) {
		return "", false
	}
	return "Moved to " + moved.Path + "; its patch covers both paths.\n", true
}

func reviewLensContextGeneratedSummaryFor(index int, entry reviewtransaction.ChangedPathManifestEntry, frozen reviewtransaction.FrozenCandidateContext, stats map[string]reviewLensContextNumstatEntry) ([]byte, error) {
	oldObjectID, newObjectID, ok := frozen.CandidatePathObjectIDs(index)
	if !ok {
		return nil, errors.New("generated path has no immutable blob identities") // refusal:by-design world-action: generated summaries derive from blob identities Go itself froze; missing identities are a native inspection defect requiring a code fix
	}
	stat, ok := stats[entry.Path]
	if !ok {
		return nil, errors.New("generated path has no immutable numstat metadata") // refusal:by-design world-action: generated summaries derive from numstat Go itself read; a missing entry is a native inspection defect requiring a code fix
	}
	summary := reviewLensContextGeneratedSummary{
		Path: entry.Path, Status: entry.Status, Additions: stat.additions, Deletions: stat.deletions,
		OldMode: entry.OldMode, NewMode: entry.NewMode, Deleted: entry.Deleted, TypeChanged: entry.TypeChanged,
		ModeOnly: entry.ModeOnly, IntendedUntracked: entry.IntendedUntracked, Binary: stat.binary,
		OldObjectID: oldObjectID, NewObjectID: newObjectID, Generated: true, ContentOmitted: true,
		Disclosure: "the reviewer did not receive and did not examine content hunks; blob IDs identify bytes, not their correctness",
	}
	return json.Marshal(summary)
}

// reviewLensContextBlock materializes the complete reviewer block for one
// lens slot. The runtime identity is the one START froze into the authority
// (state.RuntimeAgent): the budget it selects is a property of the reviewer
// that will hold the block, so every surface that materializes a block for
// the same authority -- START's probe, STATUS's classification, and the lens
// materialization itself -- must pass the same value and therefore reach the
// same refusal.
func reviewLensContextBlock(
	ctx context.Context, deps reviewLensContextDeps, inspector reviewLensCandidateInspector,
	binding reviewLensContextBinding, subject reviewtransaction.ArtifactSubject, frozen reviewtransaction.FrozenCandidateContext,
	runtime string,
) ([]byte, error) {
	// RepositoryRoot stays empty: this block is produced only for an opaque
	// binding, and a reviewer transcript never carries a provider path.
	preflight := reviewCapturePreflightResult{
		Schema: reviewCapturePreflightSchema, Capability: reviewCapturePreflightCapability,
		LineageID: binding.Lineage, TargetIdentity: binding.Target, Lens: binding.Lens, SelectedOrder: binding.Order,
		ArtifactSubject: subject, BaseTree: frozen.BaseTree, CandidateTree: frozen.CandidateTree,
		ChangedPathManifest: append([]reviewtransaction.ChangedPathManifestEntry{}, frozen.ChangedPathManifest...),
	}
	var block bytes.Buffer
	if err := reviewLensContextWriteLine(&block, reviewLensContextBindingHeader, binding); err != nil {
		return nil, err
	}
	if err := reviewLensContextWriteLine(&block, reviewLensContextContextHeader, preflight); err != nil {
		return nil, err
	}

	// The budget bounds the whole delivered block, not only the evidence: at
	// this level the block IS the reviewer's prompt, so the instruction and the
	// result schema are part of what has to fit. It is the effective budget for
	// the runtime that will hold this block, never the Git ceiling alone.
	//
	// Three things are therefore charged before the first section is consumed:
	// the header lines already written (block.Len()), and the terminator line
	// written after the last section, which is reserved here precisely because
	// it is written after the accounting. Reserving it is what makes the claim
	// above true rather than approximate: without it, a block that filled the
	// budget exactly was delivered one terminator over the runtime cap. That
	// was never a dead end -- the START admission probe and the materialization
	// both run through this same function, so they always agreed and nothing
	// was admitted that later failed -- but the comment promised a bound the
	// arithmetic did not keep.
	terminator := reviewLensContextTerminator + "\n"
	budget := reviewLensContextRuntimeBudget(runtime) - block.Len() - len(terminator)
	consume := func(header, footer string, body []byte) error {
		rendered := header + "\n" + string(bytes.TrimSpace(body)) + "\n" + footer + "\n"
		budget -= len(rendered)
		if budget < 0 {
			return reviewLensContextRefusal("lens_context_budget_exceeded", reviewLensContextBudgetAction)
		}
		block.WriteString(rendered)
		return nil
	}
	instruction, err := reviewLensContextInstructionText(binding, len(frozen.ChangedPathManifest))
	if err != nil {
		return nil, err
	}
	if err := consume(reviewLensContextInstruction, reviewLensContextInstruction+"_END", []byte(instruction)); err != nil {
		return nil, err
	}
	// The frozen request is part of the reviewer's prompt, so it is charged
	// against the same budget and refused, never truncated, when it cannot fit.
	if binding.requestContext != "" {
		if err := consume(reviewLensContextRequestContext, reviewLensContextRequestContext+"_END", []byte(binding.requestContext)); err != nil {
			return nil, err
		}
	}
	if err := consume(reviewLensContextResultSchema, reviewLensContextResultSchema+"_END", []byte(reviewtransaction.ReviewerResultSchema)); err != nil {
		return nil, err
	}
	var numstats map[string]reviewLensContextNumstatEntry
	for _, discovery := range []struct{ header, operation string }{
		{header: reviewLensContextNameStatus, operation: "name-status"},
		{header: reviewLensContextNumstat, operation: "numstat"},
	} {
		payload, err := deps.inspect(ctx, inspector, discovery.operation, -1, "")
		if err != nil {
			return nil, reviewLensContextInspectionFailure(ctx, err)
		}
		if discovery.operation == "numstat" {
			numstats, err = reviewLensContextParseNumstat(payload, frozen.ChangedPathManifest)
			if err != nil {
				return nil, reviewLensContextInspectionFailure(ctx, err)
			}
		}
		if err := consume(discovery.header, discovery.header+"_END", payload); err != nil {
			return nil, err
		}
	}
	for index, entry := range frozen.ChangedPathManifest {
		if reviewLensContextOmitsContent(entry) {
			payload, err := reviewLensContextGeneratedSummaryFor(index, entry, frozen, numstats)
			if err != nil {
				return nil, reviewLensContextInspectionFailure(ctx, err)
			}
			if err := consume(fmt.Sprintf("%s %d %s", reviewLensContextGenerated, index, entry.Path), reviewLensContextGenerated+"_END", payload); err != nil {
				return nil, err
			}
			continue
		}
		payload, err := deps.inspect(ctx, inspector, "patch", index, "")
		if err != nil {
			// A patch that cannot be read within the Git output limit is over
			// the lens context budget by definition (both bounds are the same
			// constant), so it is a deterministic verdict about the candidate
			// rather than a transient failure to refresh and retry (#3389).
			if errors.Is(err, reviewtransaction.ErrGitOutputLimit) {
				return nil, reviewLensContextRefusal("lens_context_budget_exceeded", reviewLensContextBudgetAction)
			}
			return nil, reviewLensContextInspectionFailure(ctx, err)
		}
		// An empty patch for a path that is neither mode-only nor deleted is
		// never legitimate: even a newly added empty file still renders a
		// `diff --git`/`new file mode`/`index` header with no hunk. Genuinely
		// empty bytes here mean the read produced nothing for a content-changing
		// path, which is exactly the fabricate-a-clean-review shape a budget and
		// a no-partial-evidence rule exist to prevent.
		if len(bytes.TrimSpace(payload)) == 0 && !entry.ModeOnly && !entry.Deleted {
			return nil, reviewLensContextRefusal("lens_context_empty_patch", reviewLensContextEmptyPatchAction)
		}
		if note, moved := reviewLensContextMoveNote(frozen, entry); moved {
			payload = []byte(note)
		}
		if err := consume(fmt.Sprintf("%s %d %s", reviewLensContextPatch, index, entry.Path), reviewLensContextPatch+"_END", payload); err != nil {
			return nil, err
		}
	}
	// Reserved above, so this write can never take the block past the budget.
	block.WriteString(terminator)
	return block.Bytes(), nil
}

// reviewLensContextInstructionText is the reviewer's complete charge. At this
// level there is no runtime layer behind the block to supply anything it
// leaves out: an orchestrator with no adapter puts these exact bytes in front
// of a generic subagent, so everything the reviewer needs to know about its
// role, its permitted scope, and its return shape has to be here.
//
// The lens mandate is read from the one canonical source every installed agent
// definition also renders from, so a reviewer's charge never depends on which
// surface launched it.
func reviewLensContextInstructionText(binding reviewLensContextBinding, paths int) (string, error) {
	title, focus, found := reviewtransaction.LensMandate(binding.Lens)
	if !found {
		return "", reviewLensContextRefusal("lens_context_lens_not_selected", reviewLensContextRefreshAction)
	}
	return fmt.Sprintf(`You are the %s lens of one bounded Gentle AI review. %s

Scope. The %s sections below are the complete and only view of this candidate: all %d changed paths are represented in the canonical manifest order carried by %s. Authored paths and dependency lockfiles carry full immutable patches; other generated paths carry immutable metadata summaries without content hunks. Do not read the working tree, the index, HEAD, or any other file, and do not run any command. Nothing outside these sections is part of this candidate, and anything you cannot see here is not evidence.

Causality. Report only what this candidate caused. Give every BLOCKER or CRITICAL finding an evidence_class and a causal_disposition, and mark what the base already contained as pre-existing or base-only rather than as a blocker.

%s%s

Return. Emit exactly one JSON object and nothing else: no prose before or after it, no markdown fence, no task envelope. It must validate against the schema in %s. When you inspected the complete candidate, set inspection.status to "completed" and inspection.paths to the complete unique unordered set of every manifest path. When you could not inspect the candidate, set inspection.status to "unavailable", leave inspection.paths empty, and set inspection.reason to a non-empty explanation -- inspection.status and inspection.reason are the typed signal admission reads for this decision; evidence prose is not a substitute for them. Each finding location is one path:line or path:start-end inclusive span. findings and evidence must both be present, and evidence must be non-empty.

Citations. Every finding location, and every path cited inside an evidence string or a proof_refs entry, must be a repository-relative path exactly as it appears in the changed-path manifest, optionally with :line or :start-end. Never cite absolute paths, bare file basenames without their directory, or non-path colon-number shapes such as host:port. Any token shaped like path:line is validated against the frozen repository, and one unknown path rejects the entire result. A finding whose causal_disposition is introduced, behavior-activated, or worsened must anchor its location entirely within lines this candidate changed: every line of a path:start-end span is validated as candidate-changed, one unchanged context line in the span rejects the entire result, and observations about unchanged code belong under pre-existing or base-only instead. When the candidate's own content contains a path-shaped literal that is not a real repository path (for example a traversal or fixture token inside a test), never reproduce that token in evidence or proof_refs: describe it in words and cite the manifest file and line that contain it.

Honesty. If you could not inspect the candidate, set inspection.status to "unavailable" with a non-empty inspection.reason explaining why, and do not return a clean result: an access failure is not a completed inspection. Describing the failure only in evidence while leaving inspection.status as "completed" is a false completion: admission refuses it when the prose reports an inaccessible candidate, and otherwise cannot recover from it.`,
		title, focus, reviewLensContextPatch, paths, reviewLensContextContextHeader, reviewerprovider.SeverityRules,
		reviewRequestContextInstruction(binding.requestContext), reviewLensContextResultSchema), nil
}

// reviewLensContextWriteLine writes one header plus its canonical one-line
// JSON. Encoding here rather than instructing a caller to produce it is the
// entire point of this surface: a machine field can never arrive as prose.
func reviewLensContextWriteLine(block *bytes.Buffer, header string, value any) error {
	payload, err := json.Marshal(value)
	if err != nil {
		return err
	}
	block.WriteString(header)
	block.WriteByte(' ')
	block.Write(payload)
	block.WriteByte('\n')
	return nil
}

func reviewLensContextInspectionFailure(ctx context.Context, err error) error {
	if expired := reviewLensContextDeadline(ctx, err); expired != nil {
		return expired
	}
	return reviewLensContextRefusal("lens_context_inspection_failed", reviewLensContextRefreshAction)
}

func reviewLensContextCleanup[T any](_ context.Context, result T, operationErr error, close func() error) (T, error) {
	cleanupErr := close()
	if cleanupErr == nil {
		return result, operationErr
	}
	var zero T
	if operationErr != nil {
		return zero, errors.Join(operationErr, cleanupErr)
	}
	// Cleanup is outside the bounded operation, so its error cannot inherit the
	// operation context's cancellation or deadline classification.
	return zero, errors.Join(
		reviewLensContextRefusal("lens_context_inspection_failed", reviewLensContextRefreshAction),
		cleanupErr,
	)
}

// reviewLensContextDeadline reports the aggregate-deadline refusal when either
// the operation context expired or the failure itself carries a cancellation,
// and nil when the failure has an unrelated cause. It never invents a
// cancellation: a nil return means the caller should classify normally.
func reviewLensContextDeadline(ctx context.Context, err error) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		return reviewLensContextRefusal("lens_context_deadline_exceeded", reviewLensContextDeadlineAction)
	}
	if errors.Is(ctx.Err(), context.Canceled) || errors.Is(err, context.Canceled) {
		return reviewLensContextRefusal("lens_context_canceled", reviewLensContextRefreshAction)
	}
	return nil
}
