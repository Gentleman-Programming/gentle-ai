package agentguidance

import "github.com/gentleman-programming/gentle-ai/v5/internal/model"

// Test-only seams. Production callers always pass the review contract source
// explicitly through RoutingOptions.ReviewContract / RenderOrchestratorWithSource;
// these helpers let tests render with the package-level fallback.

// CorrectionBoundsClauses are the rules every rendered Correction bounds bullet
// carries: a blocker is work, correction repeats while it makes progress, and
// only three stops leave the unit partial.
var CorrectionBoundsClauses = []string{
	"**Correction bounds**: a verifier blocker is work, not a stop: fix all reported in one batch, then recheck only those and their regressions, never a new full sweep.",
	"Repeat while a round closes one or tries a new cause.",
	"From round two, ask for every case of that class; fix them with one rule, test each.",
	"After three failed fixes for one cause (regressions count), rethink from the root.",
	"A base problem not worsened is separate work.",
	"Stop only for a genuine human decision, explicit limit, or the same blocker back with no new hypothesis: leave the unit `status: partial`, logging attempts and next step; independent authorized work continues.",
	"A worker-local stop ends its cycle, not the unit: you diagnose; fix inline only if small and clear, else launch a bounded writer with cause and new hypothesis.",
	"Worker, setup, native, and user limits stay separate; changed state earns a fresh check, not a reset.",
}

// RetiredCorrectionCaps are the counted-round texts no orchestrator keeps.
var RetiredCorrectionCaps = []string{
	"a new finding never earns one",
	"loop-until-clean",
	"A second correction runs only when",
}

// SetReviewContractSource sets the package-level fallback used only when a
// caller supplies no source of its own. Production callers pass the source
// explicitly (RoutingOptions.ReviewContract); the fallback exists so tests can
// render with RoutingOptions{} after wiring it once in TestMain.
func SetReviewContractSource(source ReviewContractSource) {
	reviewContractMu.Lock()
	defer reviewContractMu.Unlock()
	reviewContractSource = source
}

// RenderOrchestrator composes the orchestrator instructions one runtime
// installs: its asset with the shared ODD sections expanded, the native review
// execution contract bound to the runtime identity where the runtime receives
// receipt-driven development, and no template tokens.
//
// A runtime outside model.SupportsReceiptDrivenDevelopment receives ODD only:
// the provider defect handoff (which exists to settle the review consent
// envelope) and the review lifecycle are removed, and the verification and
// checking contracts take their ODD-only form. A render that would still carry
// review wording fails closed.
//
// Pi is rejected: its prompt is owned by the Gentle Shell package.
//
// It renders with the package-level review contract source; production callers
// use RenderOrchestratorWithSource or RoutingOptions.ReviewContract instead.
func RenderOrchestrator(agent model.AgentID) (string, error) {
	return RenderOrchestratorWithSource(agent, nil, "")
}
