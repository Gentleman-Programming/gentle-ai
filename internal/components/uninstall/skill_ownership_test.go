package uninstall

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/agents/claude"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/skills"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

// TestUninstallSkillsKeepsUserOwnedSkills covers the skills install and sync
// keep (#5600): a user's skill under a managed name and an edited managed
// skill survive uninstall and are reported; an unedited one is removed.
func TestUninstallSkillsKeepsUserOwnedSkills(t *testing.T) {
	home := t.TempDir()
	skillDir := claude.NewAdapter().SkillsDir(home)
	mine := filepath.Join(skillDir, "skill-creator", "SKILL.md")
	writeAntigravityLegacyFile(t, mine, "my skill\n")
	if _, err := skills.Inject(home, claude.NewAdapter(), []model.SkillID{model.SkillGoTesting, model.SkillBranchPR}); err != nil {
		t.Fatal(err)
	}
	edited := filepath.Join(skillDir, "branch-pr", "SKILL.md")
	original, err := os.ReadFile(edited)
	if err != nil {
		t.Fatal(err)
	}
	writeAntigravityLegacyFile(t, edited, string(original)+"my edit\n")

	uninstall := func() Result {
		t.Helper()
		svc, err := NewService(home, t.TempDir(), "dev")
		if err != nil {
			t.Fatal(err)
		}
		svc.snapshotter = stubSnapshotter{}
		result, err := svc.PartialUninstall([]model.AgentID{model.AgentClaudeCode}, []model.ComponentID{model.ComponentSkills})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	// The second run proves the record that marks the edit is still there.
	for run := 1; run <= 2; run++ {
		actions := strings.Join(uninstall().ManualActions, "\n")
		for path, want := range map[string]string{mine: "my skill\n", edited: string(original) + "my edit\n"} {
			if got, err := os.ReadFile(path); err != nil || string(got) != want {
				t.Errorf("run %d: %s = %q, %v; want it untouched", run, path, got, err)
			}
			if strings.Count(actions, filepath.Dir(path)+" was kept") != 1 {
				t.Errorf("run %d: %s not reported once in:\n%s", run, path, actions)
			}
		}
		if _, err := os.Stat(filepath.Join(skillDir, "go-testing")); !os.IsNotExist(err) {
			t.Errorf("run %d: unedited managed skill survived: %v", run, err)
		}
	}

	for _, path := range []string{mine, edited} {
		if err := os.RemoveAll(filepath.Dir(path)); err != nil {
			t.Fatal(err)
		}
	}
	uninstall()
	if _, err := os.Stat(skillDir); !os.IsNotExist(err) {
		t.Errorf("uninstall left the ownership record behind: %v", err)
	}
}
