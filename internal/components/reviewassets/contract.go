// Package reviewassets owns runtime review contract rendering independently of SDD.
package reviewassets

import (
	"context"
	"fmt"
	"strings"

	"github.com/gentleman-programming/gentle-ai/v5/internal/agents/capabilitymanifest"
	"github.com/gentleman-programming/gentle-ai/v5/internal/assets"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
	"github.com/gentleman-programming/gentle-ai/v5/internal/opencode"
	"github.com/gentleman-programming/gentle-ai/v5/internal/reviewerprovider"
)

const identityPlaceholder = "{{GENTLE_AI_RUNTIME_AGENT_ID}}"
const captureStart = "<!-- reviewer-capture-transport:start -->"
const captureEnd = "<!-- reviewer-capture-transport:end -->"

const openCodeGroup = "### OpenCode Concurrent Reviewer Group (MANDATORY)\n\n" +
	"When one fresh `collect.inputs` set contains multiple distinct independent `review.capture-result` reviewer slots, emit one grouped OpenCode `task` tool-call response with one foreground task per input in provider order. For canonical 4R, preserve `review-risk`, `review-resilience`, `review-readability`, `review-reliability` order.\n\n" +
	"Each task copies its own `provider_task.agent` exactly as `subagent_type` and its own `provider_task.prompt` exactly as `prompt`. Do not parse, reconstruct, fence, or append text to either value. Do not set a `background` flag. Do not wait between launches; wait for every foreground task result. Completion order is not authority: shared Go admission/election owns reduction and semantics. The final admitted capture owns reduction and closure. On `approved`, authority is already burned: do not FINALIZE or issue a trailing STATUS. On `correction_required`, continue only through exact bound STATUS and the provider-issued `review.capture-correction-plan` binding. After a malformed or nonterminal capture, reconcile through exact bound STATUS and retry only an identically reoffered slot."

// OpenCodeConcurrentReviewerGroupContract is the runtime-specific group wording.
const OpenCodeConcurrentReviewerGroupContract = openCodeGroup

const concurrentGroup = "### Concurrent Reviewer Group (MANDATORY)\n\n" +
	"When one fresh `collect.inputs` set contains multiple distinct independent `review.capture-result` reviewer slots, launch every returned capture operation concurrently in provider order: start all without waiting between launches, then wait for every result. For canonical 4R, preserve `review-risk`, `review-resilience`, `review-readability`, `review-reliability` order.\n\n" +
	"Each launch runs only its own provider-issued `review.capture-result` argument tokens exactly as returned. Completion order is not authority: shared Go admission/election owns reduction and semantics. The final admitted capture owns reduction and closure. On `approved`, authority is already burned: do not FINALIZE or issue a trailing STATUS. On `correction_required`, continue only through exact bound STATUS and the provider-issued `review.capture-correction-plan` binding. After a malformed or nonterminal capture, reconcile through exact bound STATUS and retry only an identically reoffered slot."
const compiledCapture = "For each returned `review.capture-result` input, run its exact capture operation once with its argument tokens exactly as returned. " +
	"This runtime captures in process: those tokens carry `--agent` and no `--input`, and running them makes Go materialize the immutable reviewer context, run its own locked-down reviewer on it, and admit the result. " +
	"Never assemble a reviewer prompt, never launch a lens subagent, and never add `--input` to a returned token list. " +
	"Each of those rebuilds the returned command into the relay form and moves the complete candidate evidence onto the parent for every lens, to reach a result the returned command already produces carrying nothing. " +
	"An empty, malformed, schema-invalid, or incomplete result is handled by the recovery rule below, exactly as a relayed one is."

// anyRuntimeCapture replaces the capture paragraph where every runtime reads
// the same file, so it follows the returned input instead of one transport.
const anyRuntimeCapture = "For each returned `review.capture-result` input, follow the form of that input:\n\n" +
	"- Its tokens carry `--agent`: run the capture operation once with its argument tokens exactly as returned. It captures in process, so never launch a lens subagent and never add `--input`.\n" +
	"- It carries `provider_task` and this host has a live task transport: launch one host task, copying `provider_task.agent` and `provider_task.prompt` exactly.\n" +
	"- Otherwise, do not capture."

// unavailableContract is what a runtime without the review transport installs.
// It names no runtime of its own because some of them share a skills directory.
const unavailableContract = "# Native Compact Review Orchestration\n\n" +
	"This runtime has no native review transport. Do not start, capture or resume the `gentle-ai review` lifecycle from it, and do not emulate it with subagents. " +
	"That lifecycle runs in Claude Code, Codex, OpenCode and Pi. The judgment-day skill works here without it.\n"

// InstalledContractFor returns the review-ledger-contract.md bytes for one
// runtime's skills directory: the contract its orchestrator gets, or the text
// that says the lifecycle is unavailable there.
func InstalledContractFor(agent model.AgentID) string {
	contract, err := ReviewExecutionContractFor(agent)
	if err != nil {
		return unavailableContract
	}
	return contract + "\n"
}

// InstalledContractForAnyRuntime returns the review-ledger-contract.md bytes
// for a skills directory every runtime reads, with slot as the runtime identity.
func InstalledContractForAnyRuntime(slot string) string {
	contract := replaceCapture(strings.TrimSpace(assets.MustRead("skills/_shared/review-ledger-contract.md")), anyRuntimeCapture)
	return strings.ReplaceAll(contract, identityPlaceholder, slot) + "\n"
}

// ReviewExecutionContractFor returns the runtime-bound provider-owned contract.
func ReviewExecutionContractFor(agent model.AgentID) (string, error) {
	manifest, err := capabilitymanifest.ForAgent(agent)
	if err != nil || !manifest.Advertises(capabilitymanifest.ContractReviewTransportV1) {
		return "", fmt.Errorf("%s does not render the review execution contract", agent)
	}
	return strings.ReplaceAll(ContractFor(agent), identityPlaceholder, string(agent)), nil
}

// ContractFor renders the shared review contract for an agent's transport.
func ContractFor(agent model.AgentID) string {
	if agent == model.AgentPi {
		return strings.TrimSpace(assets.MustRead("skills/_shared/review-ledger-contract-pi.md"))
	}
	contract := selectTransport(strings.TrimSpace(assets.MustRead("skills/_shared/review-ledger-contract.md")), agent)
	switch {
	case agent == model.AgentOpenCode:
		rendered := contract + "\n\n" + openCodeGroup
		if major, err := opencode.DetectRuntimeMajor(context.Background()); err == nil && major == opencode.RuntimeV2 {
			rendered = strings.NewReplacer("`task`", "`subagent`", "`subagent_type`", "`agent`").Replace(rendered)
		}
		return rendered
	case reviewerprovider.RegisteredRuntime(agent):
		return contract + "\n\n" + concurrentGroup
	}
	return contract
}

func selectTransport(contract string, agent model.AgentID) string {
	if reviewerprovider.CapturesInProcess(agent) {
		return replaceCapture(contract, compiledCapture)
	}
	return replaceCapture(contract, "")
}

// replaceCapture drops the capture markers and puts body between them; an
// empty body keeps the asset's own paragraph.
func replaceCapture(contract, body string) string {
	start := strings.Index(contract, captureStart)
	end := strings.Index(contract, captureEnd)
	if start < 0 || end < start {
		return contract
	}
	if body == "" {
		body = strings.TrimSpace(contract[start+len(captureStart) : end])
	}
	return contract[:start] + body + contract[end+len(captureEnd):]
}
