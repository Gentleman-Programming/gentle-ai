package uninstall

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/agents/claude"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/reviewassets"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
	"github.com/gentleman-programming/gentle-ai/v5/internal/state"
)

// The review contract file is a managed Claude Code asset: removing the
// skills it lives beside removes it, and nothing else in _shared.
func TestUninstallRemovesClaudeReviewContractFile(t *testing.T) {
	for _, tc := range []struct {
		name       string
		userNote   bool
		wantShared bool
	}{
		{name: "only the managed file", wantShared: false},
		{name: "beside a user note", userNote: true, wantShared: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			adapter := claude.NewAdapter()
			if _, err := reviewassets.InstallReviewExecutionContract(home, adapter); err != nil {
				t.Fatal(err)
			}
			contractPath := reviewassets.ReviewExecutionContractPath(home, adapter)
			note := filepath.Join(filepath.Dir(contractPath), "user-note.md")
			if tc.userNote {
				if err := os.WriteFile(note, []byte("mine"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if err := state.Write(home, state.InstallState{InstalledAgents: []string{string(model.AgentClaudeCode)}}); err != nil {
				t.Fatal(err)
			}
			svc, err := NewService(home, t.TempDir(), "dev")
			if err != nil {
				t.Fatal(err)
			}
			svc.snapshotter = stubSnapshotter{}

			result, err := svc.PartialUninstall([]model.AgentID{model.AgentClaudeCode}, []model.ComponentID{model.ComponentSkills})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Lstat(contractPath); !os.IsNotExist(err) {
				t.Errorf("contract file still present after uninstall: %v", err)
			}
			if !slices.Contains(result.RemovedFiles, contractPath) {
				t.Errorf("RemovedFiles = %v, want it to report %s", result.RemovedFiles, contractPath)
			}
			if _, err := os.Stat(note); tc.userNote && err != nil {
				t.Errorf("user note was removed: %v", err)
			}
			if _, err := os.Stat(filepath.Dir(contractPath)); (err == nil) != tc.wantShared {
				t.Errorf("_shared present = %v, want %v (err %v)", err == nil, tc.wantShared, err)
			}
		})
	}
}
