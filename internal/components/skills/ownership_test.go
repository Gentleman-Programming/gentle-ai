package skills

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/assets"
	"github.com/gentleman-programming/gentle-ai/v5/internal/managedownership"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

func writeSkill(t *testing.T, skillDir string, id model.SkillID, content string) string {
	t.Helper()
	path := filepath.Join(skillDir, string(id), "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestInjectRecognizesUnrecordedSkillsByAuthor covers installs from releases
// without the ownership record. Two skills ship with another author spelling,
// which vouches only for the skill that ships with it.
func TestInjectRecognizesUnrecordedSkillsByAuthor(t *testing.T) {
	for _, id := range AllSkillIDs() {
		embedded := assets.MustRead("skills/" + string(id) + "/SKILL.md")
		skillDir := t.TempDir()
		path := writeSkill(t, skillDir, id, embedded+"\nolder release\n")
		result, err := InjectDirectoryWithCapability(skillDir, []model.SkillID{id}, "")
		if err != nil || len(result.Kept) != 0 {
			t.Errorf("%s: kept = %v, err = %v; want the earlier release updated", id, result.Kept, err)
		}
		if got, _ := os.ReadFile(path); string(got) != embedded {
			t.Errorf("%s: earlier release not updated", id)
		}
	}

	for name, content := range map[string]string{
		"no frontmatter":          "# Go testing by gentleman-programming\n",
		"no author":               "---\nname: go-testing\n---\nbody\n",
		"author only in body":     "---\nname: go-testing\n---\nmetadata:\n  author: gentleman-programming\n",
		"author of another one":   "---\nname: go-testing\nmetadata:\n  author: \"Alan-TheGentleman\"\n---\nbody\n",
		"unparseable frontmatter": "---\nname: [\nmetadata:\n  author: gentleman-programming\n---\nbody\n",
	} {
		skillDir := t.TempDir()
		path := writeSkill(t, skillDir, model.SkillGoTesting, content)
		result, err := InjectDirectoryWithCapability(skillDir, []model.SkillID{model.SkillGoTesting}, "")
		if err != nil || len(result.Kept) != 1 || result.Changed {
			t.Errorf("%s: result = %+v, err = %v; want the skill kept", name, result, err)
		}
		if got, _ := os.ReadFile(path); string(got) != content {
			t.Errorf("%s: user skill overwritten", name)
		}
	}
}

// TestInjectAdoptsSkillAlreadyUpdatedThroughALink covers an agent directory
// that links to another skills root: the second root finds bytes its own
// record does not list, but they are the ones it was about to write.
func TestInjectAdoptsSkillAlreadyUpdatedThroughALink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation may require elevated privileges")
	}
	ids := []model.SkillID{model.SkillBranchPR}
	first, second := t.TempDir(), t.TempDir()
	const older = "released body\n"
	writeSkill(t, second, model.SkillBranchPR, older)
	if err := os.Symlink(filepath.Join(second, "branch-pr"), filepath.Join(first, "branch-pr")); err != nil {
		t.Fatal(err)
	}
	encoded, err := encodeOwnership(managedownership.Ledger{Version: managedownership.Version, Files: map[string]string{"branch-pr/SKILL.md": managedownership.Hash([]byte(older))}})
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{first, second} {
		if err := os.WriteFile(filepath.Join(dir, OwnershipLedgerFilename), []byte(encoded), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{first, second} {
		result, err := InjectDirectoryWithCapability(dir, ids, "")
		if err != nil || len(result.Kept) != 0 {
			t.Fatalf("inject %s: kept = %v, err = %v", dir, result.Kept, err)
		}
		again, err := InjectDirectoryWithCapability(dir, ids, "")
		if err != nil || again.Changed {
			t.Fatalf("repeat inject %s: changed = %t, err = %v", dir, again.Changed, err)
		}
	}
	if got, _ := os.ReadFile(filepath.Join(second, "branch-pr", "SKILL.md")); !strings.Contains(string(got), "name: ") {
		t.Fatalf("linked skill was not updated: %q", got)
	}
}

// TestInjectInstallsOverDirectoriesARollbackLeft pins that directories without
// files are nobody's skill: a rolled-back install leaves them behind.
func TestInjectInstallsOverDirectoriesARollbackLeft(t *testing.T) {
	skillDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(skillDir, "go-testing", "references"), 0o755); err != nil {
		t.Fatal(err)
	}
	result, err := InjectDirectoryWithCapability(skillDir, []model.SkillID{model.SkillGoTesting}, "")
	if err != nil || len(result.Kept) != 0 || !result.Changed {
		t.Fatalf("result = %+v, err = %v; want the skill installed", result, err)
	}
}

// TestInjectKeepsEditedSkillLinkedFromAnotherAgent links one agent's skill
// directory to another's, as `npx skills` does: the author still names Gentle
// AI, but only the other root's record knows the skill was edited.
func TestInjectKeepsEditedSkillLinkedFromAnotherAgent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation may require elevated privileges")
	}
	home := t.TempDir()
	ids := []model.SkillID{model.SkillBranchPR}
	if _, err := Inject(home, claudeAdapter(), ids); err != nil {
		t.Fatal(err)
	}
	edited := assets.MustRead("skills/branch-pr/SKILL.md") + "\nmy edit\n"
	path := writeSkill(t, claudeAdapter().SkillsDir(home), model.SkillBranchPR, edited)
	link := filepath.Join(opencodeAdapter().SkillsDir(home), "branch-pr")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(path), link); err != nil {
		t.Fatal(err)
	}
	result, err := Inject(home, opencodeAdapter(), ids)
	if err != nil || !slices.Equal(result.Kept, []string{link}) {
		t.Errorf("kept = %v, err = %v; want %s", result.Kept, err, link)
	}
	if got, _ := os.ReadFile(path); string(got) != edited {
		t.Error("the edit was overwritten through the link")
	}
}

// TestInjectIgnoresLineEndingConversion covers workspace skills git checked
// out with autocrlf: only a real edit makes them the user's.
func TestInjectIgnoresLineEndingConversion(t *testing.T) {
	const older = "released\nbody\n"
	for _, tc := range []struct {
		name, content string
		kept          int
	}{
		{"older release", "released\r\nbody\r\n", 0},
		{"real edit", "released\r\nbody\r\nmy edit\r\n", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			skillDir := t.TempDir()
			path := writeSkill(t, skillDir, model.SkillBranchPR, tc.content)
			encoded, err := encodeOwnership(managedownership.Ledger{Version: managedownership.Version, Files: map[string]string{"branch-pr/SKILL.md": managedownership.Hash([]byte(older))}})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(skillDir, OwnershipLedgerFilename), []byte(encoded), 0o644); err != nil {
				t.Fatal(err)
			}
			result, err := InjectDirectoryWithCapability(skillDir, []model.SkillID{model.SkillBranchPR}, "")
			if err != nil || len(result.Kept) != tc.kept {
				t.Fatalf("kept = %v, err = %v; want %d kept", result.Kept, err, tc.kept)
			}
			if got, _ := os.ReadFile(path); (string(got) == tc.content) != (tc.kept == 1) {
				t.Errorf("content after inject = %.40q", got)
			}
		})
	}
}

// TestInjectRestoresMissingManagedFile pins documented behavior: deleting one
// file is not an edit that hands the skill over to the user.
func TestInjectRestoresMissingManagedFile(t *testing.T) {
	skillDir := t.TempDir()
	ids := []model.SkillID{model.SkillGoTesting}
	if _, err := InjectDirectoryWithCapability(skillDir, ids, ""); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(skillDir, "go-testing", "references", "examples.md")
	if err := os.Remove(missing); err != nil {
		t.Fatal(err)
	}
	result, err := InjectDirectoryWithCapability(skillDir, ids, "")
	if err != nil || len(result.Kept) != 0 {
		t.Fatalf("kept = %v, err = %v", result.Kept, err)
	}
	if _, err := os.Stat(missing); err != nil {
		t.Fatalf("missing managed file was not restored: %v", err)
	}
}
