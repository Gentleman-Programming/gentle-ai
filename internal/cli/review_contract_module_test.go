package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

// The core tells the user to run `gentle-ai sync` when the review module is
// missing, so sync must snapshot its path and write it back.
func TestSyncRecreatesDeletedReviewContractModule(t *testing.T) {
	for _, agent := range []model.AgentID{model.AgentClaudeCode, model.AgentCodex} {
		t.Run(string(agent), func(t *testing.T) {
			home := t.TempDir()
			selection := model.Selection{Agents: []model.AgentID{agent}}
			install := newTestInstallRuntime(t, home, selection)
			install.claudeOrchestratorModules = agent == model.AgentClaudeCode
			runInstallInjectionSteps(t, install)

			path := filepath.Join(filepath.Dir(systemPromptFileFor(t, home, agent)), "gentle-ai", "orchestrator", "orchestrator-verification.md")
			installed := readTextFile(t, path)
			targets, err := syncBackupTargetsScoped(home, "", ScopeGlobal, selection, resolveAdapters(selection.Agents))
			if err != nil {
				t.Fatal(err)
			}
			if !containsPath(targets, path) {
				t.Fatalf("sync snapshot targets miss the review module: %v", targets)
			}
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			runSyncInjectionSteps(t, home, selection)
			if got := readTextFile(t, path); got != installed {
				t.Error("sync did not recreate the installed review module")
			}
		})
	}
}
