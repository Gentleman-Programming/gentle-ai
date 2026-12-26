package skills

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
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

func writeRecord(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	hashes := map[string]string{}
	for name, content := range files {
		hashes[name] = managedownership.Hash([]byte(content))
	}
	encoded, err := encodeOwnership(managedownership.Ledger{Version: managedownership.Version, Files: hashes})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, OwnershipLedgerFilename), []byte(encoded), 0o644); err != nil {
		t.Fatal(err)
	}
}

func linkSkill(t *testing.T, link, target string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation may require elevated privileges")
	}
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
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

// TestInjectUpdatesUnrecordedSkillThroughALink covers an earlier release that
// this agent only reaches through a link into another skills root.
func TestInjectUpdatesUnrecordedSkillThroughALink(t *testing.T) {
	home := t.TempDir()
	ids := []model.SkillID{model.SkillGoTesting}
	embedded := assets.MustRead("skills/go-testing/SKILL.md")
	target := filepath.Dir(writeSkill(t, opencodeAdapter().SkillsDir(home), model.SkillGoTesting, embedded+"\nolder release\n"))
	linkSkill(t, filepath.Join(claudeAdapter().SkillsDir(home), "go-testing"), target)

	result, err := Inject(home, claudeAdapter(), ids)
	if err != nil || len(result.Kept) != 0 {
		t.Errorf("kept = %v, err = %v; want the earlier release updated", result.Kept, err)
	}
	if got, _ := os.ReadFile(filepath.Join(target, "SKILL.md")); string(got) != embedded {
		t.Error("SKILL.md was not updated through the link")
	}
	if _, err := os.Stat(filepath.Join(target, "references", "examples.md")); err != nil {
		t.Errorf("new reference was not added: %v", err)
	}
	// The other agent sees the same record and has nothing left to do.
	if result, err := InjectDirectoryWithCapability(opencodeAdapter().SkillsDir(home), ids, ""); err != nil || result.Changed || len(result.Kept) != 0 {
		t.Errorf("owner after a linked update: %+v, %v; want no change", result, err)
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

// TestInjectKeepsUserContentWithoutManagedFiles covers a skill directory with
// no managed file left: the record is not the user's, everything else is.
func TestInjectKeepsUserContentWithoutManagedFiles(t *testing.T) {
	ids := []model.SkillID{model.SkillBranchPR}
	noted, dangling := t.TempDir(), t.TempDir()
	dir := filepath.Dir(writeSkill(t, noted, model.SkillBranchPR, "installed\n"))
	writeRecord(t, dir, map[string]string{"branch-pr/SKILL.md": "installed\n"})
	if err := os.Rename(filepath.Join(dir, "SKILL.md"), filepath.Join(dir, "my-notes.md")); err != nil {
		t.Fatal(err)
	}
	roots := []string{noted}
	if runtime.GOOS != "windows" {
		linkSkill(t, filepath.Join(dangling, "branch-pr"), filepath.Join(dangling, "missing"))
		roots = append(roots, dangling)
	}
	for _, root := range roots {
		if result, err := InjectDirectoryWithCapability(root, ids, ""); err != nil || result.Changed || len(result.Kept) != 1 {
			t.Errorf("result = %+v, err = %v; want the directory kept", result, err)
		}
	}
}

// TestInjectIgnoresRecordOfAnotherSkill covers a skill directory the user
// copied to another managed name: neither the record nor the author that came
// with it proves this skill is Gentle AI's.
func TestInjectIgnoresRecordOfAnotherSkill(t *testing.T) {
	skillDir := t.TempDir()
	content := "---\nname: branch-pr\nmetadata:\n  author: gentleman-programming\n---\nmine\n"
	path := writeSkill(t, skillDir, model.SkillBranchPR, content)
	writeRecord(t, filepath.Dir(path), map[string]string{"go-testing/SKILL.md": content, "go-testing/../branch-pr/SKILL.md": content})
	result, err := InjectDirectoryWithCapability(skillDir, []model.SkillID{model.SkillBranchPR}, "")
	if err != nil || len(result.Kept) != 1 {
		t.Errorf("kept = %v, err = %v; want the copy kept", result.Kept, err)
	}
	if got, _ := os.ReadFile(path); string(got) != content {
		t.Error("the user's copy was overwritten")
	}
}

// TestInjectFailsOnUnreadableRecord pins that only a record that was read and
// cannot be decoded hands the skill to the user; an I/O error still fails.
func TestInjectFailsOnUnreadableRecord(t *testing.T) {
	skillDir := t.TempDir()
	record := ledgerPath(skillDir, model.SkillGoTesting)
	if err := os.MkdirAll(record, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := InjectDirectoryWithCapability(skillDir, []model.SkillID{model.SkillGoTesting}, ""); err == nil || !strings.Contains(err.Error(), strconv.Quote(record)) {
		t.Errorf("err = %v, want a failure naming %s", err, record)
	}
}

// TestInjectDecidesOnRetiredFiles covers a recorded file this release no
// longer ships: an edit there protects the skill, otherwise it is updated and
// uninstall can still remove the file. Names outside the skill do not count.
func TestInjectDecidesOnRetiredFiles(t *testing.T) {
	for name, tc := range map[string]struct {
		retired string
		kept    bool
	}{"unedited": {"retired\n", false}, "edited": {"retired\nmy edit\n", true}} {
		t.Run(name, func(t *testing.T) {
			skillDir := t.TempDir()
			path := writeSkill(t, skillDir, model.SkillBranchPR, "released\n")
			retired := filepath.Join(filepath.Dir(path), "retired.md")
			for file, content := range map[string]string{retired: tc.retired, filepath.Join(skillDir, "outside.md"): "mine\n"} {
				if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			writeRecord(t, filepath.Dir(path), map[string]string{"branch-pr/SKILL.md": "released\n", "branch-pr/retired.md": "retired\n", "branch-pr/../outside.md": "recorded\n"})

			result, err := InjectDirectoryWithCapability(skillDir, []model.SkillID{model.SkillBranchPR}, "")
			if err != nil || (len(result.Kept) == 1) != tc.kept {
				t.Errorf("kept = %v, err = %v; want kept %t", result.Kept, err, tc.kept)
			}
			if got, _ := os.ReadFile(path); (string(got) == "released\n") != tc.kept {
				t.Errorf("SKILL.md after inject = %.40q", got)
			}
			managed, userOwned, err := ManagedFiles(skillDir, model.SkillBranchPR)
			if err != nil || userOwned != tc.kept || slices.Contains(managed, retired) == tc.kept {
				t.Errorf("ManagedFiles() = %v, %t, %v; want the retired file only when unedited", managed, userOwned, err)
			}
		})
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
			writeRecord(t, filepath.Dir(path), map[string]string{"branch-pr/SKILL.md": older})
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

// TestInjectRestoresMissingManagedFile pins documented behavior: deleting a
// file is not an edit that hands the skill over to the user, even when only
// the record is left, reached directly or through a link.
func TestInjectRestoresMissingManagedFile(t *testing.T) {
	for id, name := range map[model.SkillID]string{model.SkillGoTesting: "references/examples.md", model.SkillBranchPR: "SKILL.md"} {
		skillDir, linked := t.TempDir(), t.TempDir()
		ids := []model.SkillID{id}
		if _, err := InjectDirectoryWithCapability(skillDir, ids, ""); err != nil {
			t.Fatal(err)
		}
		roots := []string{skillDir}
		if runtime.GOOS != "windows" {
			linkSkill(t, filepath.Join(linked, string(id)), filepath.Join(skillDir, string(id)))
			roots = append(roots, linked)
		}
		missing := filepath.Join(skillDir, string(id), filepath.FromSlash(name))
		for _, root := range roots {
			if err := os.Remove(missing); err != nil {
				t.Fatal(err)
			}
			result, err := InjectDirectoryWithCapability(root, ids, "")
			if err != nil || len(result.Kept) != 0 {
				t.Fatalf("%s: kept = %v, err = %v", id, result.Kept, err)
			}
			if _, err := os.Stat(missing); err != nil {
				t.Fatalf("missing managed file was not restored: %v", err)
			}
		}
	}
}
