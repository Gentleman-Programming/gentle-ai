package uninstall

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/agents/claude"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/skills"
	"github.com/gentleman-programming/gentle-ai/v5/internal/managedownership"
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

	// The second run proves the record that marks the edit is still there.
	for run := 1; run <= 2; run++ {
		result, _ := uninstallClaudeSkills(t, home)
		actions := strings.Join(result.ManualActions, "\n")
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
	uninstallClaudeSkills(t, home)
	if _, err := os.Stat(skillDir); !os.IsNotExist(err) {
		t.Errorf("uninstall left something behind: %v", err)
	}
}

// uninstallClaudeSkills also returns the paths that existed when backed up.
func uninstallClaudeSkills(t *testing.T, home string) (Result, map[string]bool) {
	t.Helper()
	svc, err := NewService(home, t.TempDir(), "dev")
	if err != nil {
		t.Fatal(err)
	}
	snapshot := &recordingSnapshotter{}
	svc.snapshotter = snapshot
	result, err := svc.PartialUninstall([]model.AgentID{model.AgentClaudeCode}, []model.ComponentID{model.ComponentSkills})
	if err != nil {
		t.Fatal(err)
	}
	return result, snapshot.existed
}

// TestUninstallSkillsRemovesOnlyFilesItWrote covers files the user added to an
// unedited managed skill, and assets a later release stopped shipping: the
// record proves them, and an edit to one keeps its whole skill.
func TestUninstallSkillsRemovesOnlyFilesItWrote(t *testing.T) {
	home := t.TempDir()
	skillDir := claude.NewAdapter().SkillsDir(home)
	ids := []model.SkillID{model.SkillGoTesting, model.SkillBranchPR, model.SkillJudgmentDay}
	if _, err := skills.Inject(home, claude.NewAdapter(), ids); err != nil {
		t.Fatal(err)
	}
	retired := managedownership.Hash([]byte("retired\n"))
	for name, content := range map[string]string{
		"go-testing/references/my-project.md": "mine\n",
		"go-testing/references/retired.md":    "retired\n",
		"judgment-day/old/retired.md":         "retired\n",
		"branch-pr/retired.md":                "edited\n",
		"outside.md":                          "retired\n",
	} {
		writeAntigravityLegacyFile(t, filepath.Join(skillDir, filepath.FromSlash(name)), content)
	}
	for id, names := range map[string][]string{
		"go-testing":   {"go-testing/references/retired.md", "go-testing/../outside.md"},
		"judgment-day": {"judgment-day/old/retired.md"},
		"branch-pr":    {"branch-pr/retired.md"},
	} {
		path := filepath.Join(skillDir, id, skills.OwnershipLedgerFilename)
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var ledger managedownership.Ledger
		if err := json.Unmarshal(raw, &ledger); err != nil {
			t.Fatal(err)
		}
		for _, name := range names {
			ledger.Files[name] = retired
		}
		if raw, err = json.Marshal(ledger); err != nil {
			t.Fatal(err)
		}
		writeAntigravityLegacyFile(t, path, string(raw))
	}

	result, backedUp := uninstallClaudeSkills(t, home)

	dir, edited := filepath.Join(skillDir, "go-testing"), filepath.Join(skillDir, "branch-pr")
	removed := []string{
		filepath.Join(dir, "SKILL.md"),
		filepath.Join(dir, "references", "examples.md"),
		filepath.Join(dir, "references", "retired.md"),
		filepath.Join(dir, skills.OwnershipLedgerFilename),
		filepath.Join(skillDir, "judgment-day", "old", "retired.md"),
	}
	for _, path := range removed {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("managed file %s survived: %v", path, err)
		}
		if !slices.Contains(result.RemovedFiles, path) || !backedUp[path] {
			t.Errorf("%s: want it in the removed files and in the backup", path)
		}
	}
	for _, path := range []string{filepath.Join(dir, "references", "my-project.md"), filepath.Join(skillDir, "outside.md"), filepath.Join(edited, "retired.md"), filepath.Join(edited, "SKILL.md"), filepath.Join(edited, skills.OwnershipLedgerFilename)} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("file uninstall must keep was removed: %v", err)
		}
		if backedUp[path] {
			t.Errorf("%s is in the backup but uninstall never touches it", path)
		}
	}
	for _, path := range []string{filepath.Join(skillDir, "judgment-day"), filepath.Join(skillDir, "judgment-day", "old")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) || !slices.Contains(result.RemovedDirectories, path) {
			t.Errorf("emptied directory %s: stat err = %v, removed = %v", path, err, result.RemovedDirectories)
		}
	}
	if actions := strings.Join(result.ManualActions, "\n"); strings.Count(actions, dir) != 1 {
		t.Errorf("%s not reported once in:\n%s", dir, actions)
	} else if strings.Count(actions, edited+" was kept") != 1 {
		t.Errorf("%s not reported once in:\n%s", edited, actions)
	}

	// What is left is only the user's, so a later install keeps it that way.
	again, err := skills.Inject(home, claude.NewAdapter(), ids)
	if err != nil || !slices.Equal(again.Kept, []string{dir, edited}) {
		t.Errorf("reinstall kept = %v, err = %v; want %s and %s", again.Kept, err, dir, edited)
	}
}

// TestUninstallSkillsKeepsSkillWithInvalidRecord covers a record that proves
// nothing: its skill stays whole and is reported, the others are removed.
func TestUninstallSkillsKeepsSkillWithInvalidRecord(t *testing.T) {
	home := t.TempDir()
	skillDir := claude.NewAdapter().SkillsDir(home)
	if _, err := skills.Inject(home, claude.NewAdapter(), []model.SkillID{model.SkillGoTesting, model.SkillBranchPR}); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(skillDir, "go-testing")
	const conflict = "<<<<<<< HEAD\n{}\n=======\n"
	record := filepath.Join(dir, skills.OwnershipLedgerFilename)
	writeAntigravityLegacyFile(t, record, conflict)

	result, _ := uninstallClaudeSkills(t, home)
	if got, err := os.ReadFile(record); err != nil || string(got) != conflict {
		t.Errorf("record = %q, %v; want it untouched", got, err)
	}
	for _, name := range []string{"SKILL.md", "references/examples.md"} {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(name))); err != nil {
			t.Errorf("kept skill lost a file: %v", err)
		}
	}
	if actions := strings.Join(result.ManualActions, "\n"); strings.Count(actions, dir+" was kept") != 1 {
		t.Errorf("%s not reported once in:\n%s", dir, actions)
	}
	if _, err := os.Stat(filepath.Join(skillDir, "branch-pr")); !os.IsNotExist(err) {
		t.Errorf("the other skill was not removed: %v", err)
	}
}

// TestUninstallSkillsReadsTheRecordBehindALink covers a skill recorded while
// installing another agent that links to it, then edited: the owner's uninstall
// must see that record.
func TestUninstallSkillsReadsTheRecordBehindALink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation may require elevated privileges")
	}
	home, linked := t.TempDir(), t.TempDir()
	path := filepath.Join(claude.NewAdapter().SkillsDir(home), "go-testing", "SKILL.md")
	writeAntigravityLegacyFile(t, path, releasedSkill)
	if err := os.Symlink(filepath.Dir(path), filepath.Join(linked, "go-testing")); err != nil {
		t.Fatal(err)
	}
	if _, err := skills.InjectDirectoryWithCapability(linked, []model.SkillID{model.SkillGoTesting}, ""); err != nil {
		t.Fatal(err)
	}
	writeAntigravityLegacyFile(t, path, releasedSkill+"my edit\n")
	result, _ := uninstallClaudeSkills(t, home)
	if got, err := os.ReadFile(path); err != nil || string(got) != releasedSkill+"my edit\n" {
		t.Errorf("edited skill = %q, %v; want it untouched", got, err)
	}
	if actions := strings.Join(result.ManualActions, "\n"); strings.Count(actions, filepath.Dir(path)+" was kept") != 1 {
		t.Errorf("edited skill not reported once in:\n%s", actions)
	}
}

// TestUninstallSkillsNeverDeletesThroughALink keeps the shared skill an agent
// directory links to: it belongs to the other root.
func TestUninstallSkillsNeverDeletesThroughALink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation may require elevated privileges")
	}
	home, shared := t.TempDir(), t.TempDir()
	if _, err := skills.InjectDirectoryWithCapability(shared, []model.SkillID{model.SkillGoTesting}, ""); err != nil {
		t.Fatal(err)
	}
	skillDir := claude.NewAdapter().SkillsDir(home)
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(skillDir, "go-testing")
	if err := os.Symlink(filepath.Join(shared, "go-testing"), link); err != nil {
		t.Fatal(err)
	}
	result, _ := uninstallClaudeSkills(t, home)
	for _, name := range []string{"SKILL.md", "references/examples.md", skills.OwnershipLedgerFilename} {
		if _, err := os.Stat(filepath.Join(shared, "go-testing", filepath.FromSlash(name))); err != nil {
			t.Errorf("uninstall deleted through the link: %v", err)
		}
	}
	if actions := strings.Join(result.ManualActions, "\n"); strings.Count(actions, link) != 1 {
		t.Errorf("%s not reported once in:\n%s", link, actions)
	}
}
