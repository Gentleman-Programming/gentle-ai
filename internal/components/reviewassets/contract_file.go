package reviewassets

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/gentleman-programming/gentle-ai/v5/internal/agents"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/agentguidance"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/mutationjournal"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

// ReviewExecutionContractPath returns where the full review execution contract
// is installed for a runtime, or "" when that runtime keeps the contract inline
// in its orchestrator. Only Claude Code loads it from a file on demand.
func ReviewExecutionContractPath(home string, adapter agents.Adapter) string {
	if adapter.Agent() != model.AgentClaudeCode {
		return ""
	}
	return filepath.Join(adapter.SkillsDir(home), filepath.FromSlash(agentguidance.ClaudeReviewContractFile))
}

// InstallReviewExecutionContract writes the runtime-bound review execution
// contract to the file its orchestrator points at. The file is wholly managed:
// it carries only embedded bytes, so a differing file is refreshed, as sync
// does for the shared skill references. A runtime that keeps the contract
// inline is a no-op.
func InstallReviewExecutionContract(home string, adapter agents.Adapter) (InstallResult, error) {
	path := ReviewExecutionContractPath(home, adapter)
	if path == "" {
		return InstallResult{}, nil
	}
	contract, err := ReviewExecutionContractFor(adapter.Agent())
	if err != nil {
		return InstallResult{}, err
	}
	desired := []byte(contract)

	journal := mutationjournal.New(adapter.SkillsDir(home))
	if err := journal.Validate(path); err != nil {
		return InstallResult{}, err
	}
	current, exists, err := managedContractFile(path)
	if err != nil {
		return InstallResult{}, err
	}
	if exists && string(current) == string(desired) {
		return InstallResult{}, nil
	}
	if err := journal.Capture(path); err != nil {
		return InstallResult{}, fmt.Errorf("capture review execution contract: %w", err)
	}
	if _, err := journal.WriteWithMode(path, desired, 0o644); err != nil {
		return InstallResult{}, fmt.Errorf("write review execution contract: %w", errorsJoinRestore(err, journal))
	}
	return InstallResult{Changed: true, Files: []string{path}}, nil
}

// RemoveReviewExecutionContract deletes the installed contract file and reports
// whether one was removed. It leaves every other file in the directory alone.
func RemoveReviewExecutionContract(home string, adapter agents.Adapter) (bool, error) {
	path := ReviewExecutionContractPath(home, adapter)
	if path == "" {
		return false, nil
	}
	if _, exists, err := managedContractFile(path); err != nil || !exists {
		return false, err
	}
	journal := mutationjournal.New(adapter.SkillsDir(home))
	if err := journal.Validate(path); err != nil {
		return false, err
	}
	removed, err := journal.Remove(path)
	if err != nil {
		return false, fmt.Errorf("remove review execution contract: %w", err)
	}
	return removed, nil
}

func managedContractFile(path string) ([]byte, bool, error) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("stat review execution contract %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, false, fmt.Errorf("review execution contract is not a regular file: %s", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false, fmt.Errorf("read review execution contract %s: %w", path, err)
	}
	return data, true, nil
}

func errorsJoinRestore(err error, journal *mutationjournal.Journal) error {
	if restoreErr := journal.Restore(); restoreErr != nil {
		return fmt.Errorf("%w (restore failed: %v)", err, restoreErr)
	}
	return err
}
