package agentguidance_test

import (
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/catalog"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/agentguidance"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/reviewassets"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

const claudeReviewContractFile = agentguidance.ClaudeReviewContractFile

func contractEntryRule(t *testing.T, contract string) string {
	t.Helper()
	const marker = "## Entry rule"
	start := strings.Index(contract, marker)
	if start < 0 {
		t.Fatal("review contract has no Entry rule section")
	}
	body := contract[start+len(marker):]
	if end := strings.Index(body, "\n## "); end >= 0 {
		body = body[:end]
	}
	return strings.TrimSpace(body)
}

// Claude Code reads the review lifecycle from an installed file on demand, so
// its rendered orchestrator keeps only a pointer and the entry rule.
func TestClaudeOrchestratorPointsToReviewContractFile(t *testing.T) {
	t.Parallel()

	contract, err := reviewassets.ReviewExecutionContractFor(model.AgentClaudeCode)
	if err != nil {
		t.Fatal(err)
	}
	contract = strings.TrimSpace(contract)

	rendered, err := agentguidance.RenderOrchestrator(model.AgentClaudeCode)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(rendered, contract) {
		t.Error("Claude orchestrator still inlines the full review execution contract")
	}
	if got := strings.Count(rendered, "# Native Compact Review Orchestration"); got != 1 {
		t.Errorf("Claude orchestrator carries the contract title %d times, want 1", got)
	}
	if got := strings.Count(rendered, "#### Review Execution Contract"); got != 1 {
		t.Errorf("Claude orchestrator carries the review contract heading %d times, want 1", got)
	}
	if entry := contractEntryRule(t, contract); !strings.Contains(rendered, entry) {
		t.Errorf("Claude orchestrator lost the entry rule verbatim:\n%s", entry)
	}
	for _, want := range []string{claudeReviewContractFile, "gentle-ai sync", "gentle-ai review assess --cwd <repo> --agent claude-code --json"} {
		if !strings.Contains(rendered, want) {
			t.Errorf("Claude orchestrator pointer is missing %q", want)
		}
	}
	// The lifecycle text moved into the file: none of it may remain inline.
	for _, moved := range []string{"## Atomic lifecycle", "Concurrent Reviewer Group", "Authority-First Terminal Procedure"} {
		if strings.Contains(rendered, moved) {
			t.Errorf("Claude orchestrator still carries lifecycle text %q", moved)
		}
	}
}

// Every other review runtime keeps the full contract inline, byte for byte.
func TestNonClaudeOrchestratorsKeepInlineReviewContract(t *testing.T) {
	t.Parallel()

	for _, runtime := range catalog.AllAgents() {
		agent := runtime.ID
		if agent == model.AgentClaudeCode || agent == model.AgentConductor || agent == model.AgentPi || !model.SupportsReceiptDrivenDevelopment(agent) {
			continue
		}
		t.Run(string(agent), func(t *testing.T) {
			t.Parallel()
			contract, err := reviewassets.ReviewExecutionContractFor(agent)
			if err != nil {
				t.Fatal(err)
			}
			rendered, err := agentguidance.RenderOrchestrator(agent)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Count(rendered, strings.TrimSpace(contract)); got != 1 {
				t.Errorf("%s orchestrator carries its review contract %d times, want 1", agent, got)
			}
			if strings.Contains(rendered, claudeReviewContractFile) {
				t.Errorf("%s orchestrator points at the Claude-only contract file", agent)
			}
		})
	}
}

// Every contract section other than the title and the entry rule moved into
// the installed file, and the entry rule body appears once, verbatim.
func TestClaudeOrchestratorDropsEveryNonEntryContractHeading(t *testing.T) {
	t.Parallel()

	contract, err := reviewassets.ReviewExecutionContractFor(model.AgentClaudeCode)
	if err != nil {
		t.Fatal(err)
	}
	rendered, err := agentguidance.RenderOrchestrator(model.AgentClaudeCode)
	if err != nil {
		t.Fatal(err)
	}
	headings := 0
	for _, line := range strings.Split(contract, "\n") {
		if !strings.HasPrefix(line, "## ") && !strings.HasPrefix(line, "### ") {
			continue
		}
		if line == "## Entry rule" {
			continue
		}
		headings++
		if strings.Contains(rendered, line+"\n") {
			t.Errorf("Claude orchestrator still carries contract heading %q", line)
		}
	}
	if headings == 0 {
		t.Fatal("contract has no headings to check; the assertion would be vacuous")
	}

	const marker = "## Entry rule\n\n"
	start := strings.Index(contract, marker)
	if start < 0 {
		t.Fatal("contract has no Entry rule section")
	}
	body := contract[start+len(marker):]
	if end := strings.Index(body, "\n## "); end >= 0 {
		body = body[:end]
	}
	body = strings.TrimSpace(body)
	if got := strings.Count(rendered, body); got != 1 {
		t.Errorf("Entry rule body appears %d times in the Claude orchestrator, want 1", got)
	}
}
