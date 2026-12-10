package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/agents"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/reviewassets"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

func claudeContractFilePath(t *testing.T, home string) string {
	t.Helper()
	return filepath.Join(home, ".claude", "skills", "_shared", "review-execution-contract.md")
}

// A fresh Claude Code install writes the full review contract to the file the
// orchestrator points at; other runtimes keep it inline and get no such file.
func TestInstallWritesClaudeReviewContractFile(t *testing.T) {
	home := t.TempDir()
	selection := model.Selection{Agents: []model.AgentID{model.AgentClaudeCode}}
	runInstallInjectionSteps(t, newTestInstallRuntime(t, home, selection))

	want, err := reviewassets.ReviewExecutionContractFor(model.AgentClaudeCode)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(claudeContractFilePath(t, home))
	if err != nil {
		t.Fatalf("Claude review contract file not installed: %v", err)
	}
	if string(got) != want {
		t.Error("installed contract file differs from ReviewExecutionContractFor(claude-code)")
	}
}

func TestInstallLeavesOtherRuntimesWithoutClaudeContractFile(t *testing.T) {
	home := t.TempDir()
	selection := model.Selection{Agents: []model.AgentID{model.AgentOpenCode}}
	runInstallInjectionSteps(t, newTestInstallRuntime(t, home, selection))

	if _, err := os.Lstat(claudeContractFilePath(t, home)); !os.IsNotExist(err) {
		t.Errorf("OpenCode install produced the Claude contract file: %v", err)
	}
}

// sync refreshes a stale contract file and snapshots it before the write so a
// failed sync restores the previous bytes.
func TestSyncRefreshesStaleClaudeReviewContractFile(t *testing.T) {
	home, workspace := t.TempDir(), t.TempDir()
	adapter, err := agents.NewAdapter(model.AgentClaudeCode)
	if err != nil {
		t.Fatal(err)
	}
	path := claudeContractFilePath(t, home)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("contract from an older release"), 0o644); err != nil {
		t.Fatal(err)
	}
	selection := model.Selection{Agents: []model.AgentID{model.AgentClaudeCode}}

	targets, err := syncBackupTargetsScoped(home, workspace, ScopeGlobal, selection, []agents.Adapter{adapter})
	if err != nil {
		t.Fatal(err)
	}
	if !containsPath(targets, path) {
		t.Fatalf("sync snapshot targets miss the contract file: %v", targets)
	}

	changed := []string{}
	step := nativeReviewAgentStep{id: "sync-test", agent: model.AgentClaudeCode, homeDir: home, workspaceDir: workspace, scope: ScopeGlobal, selection: selection, changedFiles: &changed}
	if err := step.Run(); err != nil {
		t.Fatal(err)
	}
	want, _ := reviewassets.ReviewExecutionContractFor(model.AgentClaudeCode)
	if got, _ := os.ReadFile(path); string(got) != want {
		t.Error("sync did not refresh the stale contract file")
	}
	if !containsPath(changed, path) {
		t.Errorf("changed files %v do not report the contract file", changed)
	}
}

// A deleted contract file is recreated by sync with the exact contract bytes,
// and the path is among the sync snapshot targets.
func TestSyncRecreatesDeletedClaudeReviewContractFile(t *testing.T) {
	home, workspace := t.TempDir(), t.TempDir()
	selection := model.Selection{Agents: []model.AgentID{model.AgentClaudeCode}}
	runInstallInjectionSteps(t, newTestInstallRuntime(t, home, selection))
	path := claudeContractFilePath(t, home)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}

	adapter, err := agents.NewAdapter(model.AgentClaudeCode)
	if err != nil {
		t.Fatal(err)
	}
	targets, err := syncBackupTargetsScoped(home, workspace, ScopeGlobal, selection, []agents.Adapter{adapter})
	if err != nil {
		t.Fatal(err)
	}
	if !containsPath(targets, path) {
		t.Fatalf("sync snapshot targets miss the contract file: %v", targets)
	}

	changed := []string{}
	step := nativeReviewAgentStep{id: "sync-test", agent: model.AgentClaudeCode, homeDir: home, workspaceDir: workspace, scope: ScopeGlobal, selection: selection, changedFiles: &changed}
	if err := step.Run(); err != nil {
		t.Fatal(err)
	}
	want, err := reviewassets.ReviewExecutionContractFor(model.AgentClaudeCode)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("contract file not recreated: %v", err)
	}
	if string(got) != want {
		t.Error("recreated contract differs from ReviewExecutionContractFor(claude-code)")
	}
	if !containsPath(changed, path) {
		t.Errorf("changed files %v do not report the recreated file", changed)
	}
}
