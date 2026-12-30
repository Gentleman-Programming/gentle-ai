package uninstall

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/components/agentguidance"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/reviewassets"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

// The skill goes with the prompt that points at it: only a complete OpenCode
// removal takes it, and never a file Gentle AI did not write.
func TestOpenCodeUninstallRemovesOnlyItsReviewSkill(t *testing.T) {
	for name, tc := range map[string]struct {
		components    []model.ComponentID
		userSkill     string
		points, keeps bool // afterwards: the prompt points at the skill, the file stays
	}{
		"complete":    {},
		"skills only": {components: []model.ComponentID{model.ComponentSkills}, points: true, keeps: true},
		"user file":   {userSkill: "---\nname: gentle-ai-review\ndescription: d\n---\n\nmine\n\n<!-- gentle-ai:managed-opencode-review-skill/v1 -->\n", keeps: true},
	} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("OPENCODE_CONFIG_DIR", "")
			options := agentguidance.RoutingOptions{OpenCodeReviewSkill: true, ReviewContract: reviewassets.ReviewExecutionContractFor}
			installed, err := agentguidance.InjectRoutingWithOptions(home, model.AgentOpenCode, options)
			if err != nil || len(installed.Files) != 2 {
				t.Fatalf("install = %+v, %v; want the settings and the skill", installed, err)
			}
			settings, skill := installed.Files[0], installed.Files[1]
			if tc.userSkill != "" {
				if err := os.WriteFile(skill, []byte(tc.userSkill), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			want := readTestFile(t, skill)
			svc, err := NewService(home, t.TempDir(), "dev")
			if err != nil {
				t.Fatal(err)
			}
			snapshots := &recordingSnapshotter{}
			svc.snapshotter = snapshots
			result, err := svc.PartialUninstall([]model.AgentID{model.AgentOpenCode}, tc.components)
			if err != nil {
				t.Fatal(err)
			}
			if noted := strings.Contains(strings.Join(result.ManualActions, "\n"), skill+" was not written by gentle-ai"); noted != (tc.userSkill != "") {
				t.Errorf("manual actions = %q; want the kept user file named there only", result.ManualActions)
			}
			if tc.keeps {
				if got := readTestFile(t, skill); got != want {
					t.Errorf("skill changed to %q", got)
				}
			} else if _, err := os.Lstat(filepath.Dir(skill)); !os.IsNotExist(err) || !snapshots.existed[skill] {
				t.Errorf("skill folder left behind (%v) or not in the snapshot (%v)", err, snapshots.existed[skill])
			}
			if points := strings.Contains(readTestFile(t, settings), "`gentle-ai-review` skill"); points != tc.points {
				t.Errorf("prompt points at the skill = %v, want %v", points, tc.points)
			}
		})
	}
}

// Without our file in it, an empty folder at the skill path is the user's.
func TestOpenCodeUninstallKeepsAFolderWithoutItsReviewSkill(t *testing.T) {
	home := t.TempDir()
	t.Setenv("OPENCODE_CONFIG_DIR", "")
	dir := filepath.Join(home, ".config", "opencode", "skills", "gentle-ai-review")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(home, t.TempDir(), "dev")
	if err != nil {
		t.Fatal(err)
	}
	svc.snapshotter = &recordingSnapshotter{}
	if _, err := svc.PartialUninstall([]model.AgentID{model.AgentOpenCode}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(dir); err != nil {
		t.Errorf("the user's empty folder is gone: %v", err)
	}
}
