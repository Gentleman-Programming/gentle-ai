package catalog_test

import (
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/catalog"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/skills"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

// TestMVPSkillsCoverAllPresetSkills ensures every skill that presets.go would
// install is also registered in the catalog's mvpSkills allowlist. This
// prevents a future addition to sddSkills or foundationSkills from being
// silently rejected by normalizeSkills in cli/validate.go.
func TestMVPSkillsCoverAllPresetSkills(t *testing.T) {
	catalogSet := make(map[model.SkillID]bool)
	for _, s := range catalog.MVPSkills() {
		catalogSet[s.ID] = true
	}

	presetSkills := skills.AllSkillIDs()
	for _, id := range presetSkills {
		if !catalogSet[id] {
			t.Errorf("skill %q is in presets but missing from catalog mvpSkills", id)
		}
	}
}

// TestMVPSkillsNoDuplicates ensures no skill is listed twice in mvpSkills.
func TestMVPSkillsNoDuplicates(t *testing.T) {
	seen := make(map[model.SkillID]bool)
	for _, s := range catalog.MVPSkills() {
		if seen[s.ID] {
			t.Errorf("duplicate skill %q in mvpSkills", s.ID)
		}
		seen[s.ID] = true
	}
}

func TestMVPSkillsIncludeRequestedBundledSkillsWithCanonicalNames(t *testing.T) {
	required := map[model.SkillID]string{
		model.SkillCreator:             "skill-creator",
		model.SkillSkillRegistry:       "skill-registry",
		model.SkillCognitiveDoc:        "cognitive-doc-design",
		model.SkillCommentWriter:       "comment-writer",
		model.SkillJudgmentDay:         "judgment-day",
		model.SkillSDDInit:             "sdd-init",
		model.SkillSDDResearch:         "sdd-research",
		model.SkillImprover:            "skill-improver",
		model.SkillRDDDefectWorkflow:   "rdd-defect-workflow",
		model.SkillSystemicIssueTriage: "systemic-issue-triage",
		model.SkillGentleAIBench:       "gentle-ai-bench",
	}

	found := make(map[model.SkillID]string)
	for _, skill := range catalog.MVPSkills() {
		found[skill.ID] = skill.Name
		if skill.Name == "judgement-day" {
			t.Fatalf("catalog uses non-canonical spelling %q; want judgment-day", skill.Name)
		}
	}

	for id, wantName := range required {
		name, ok := found[id]
		if !ok {
			t.Fatalf("catalog.MVPSkills() missing requested bundled skill %q", id)
		}
		if name != wantName {
			t.Fatalf("catalog.MVPSkills() name for %q = %q, want %q", id, name, wantName)
		}
	}
}
