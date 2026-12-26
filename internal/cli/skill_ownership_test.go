package cli

import (
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/assets"
	componentskills "github.com/gentleman-programming/gentle-ai/v5/internal/components/skills"
	"github.com/gentleman-programming/gentle-ai/v5/internal/managedownership"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
	"github.com/gentleman-programming/gentle-ai/v5/internal/planner"
	"github.com/gentleman-programming/gentle-ai/v5/internal/system"
)

const skillLedgerName = componentskills.OwnershipLedgerFilename

var skillInstallArgs = []string{"--agent", "claude-code", "--preset", "custom", "--component", "skills", "--skills", "skill-creator,go-testing"}

// userSkillCreator is a third-party skill that shares a managed name and one
// managed sibling path.
var userSkillCreator = map[string]string{
	"SKILL.md":                        "---\nname: skill-creator\ndescription: Create new skills\nlicense: Complete terms in LICENSE.txt\n---\n# Skill Creator\n",
	"scripts/init_skill.py":           "print('mine')\n",
	"references/skill-style-guide.md": "my style guide\n",
}

// skillRoots are the per-agent and the shared skills directories.
func skillRoots(home string) []string {
	return []string{filepath.Join(home, ".claude", "skills"), filepath.Join(home, ".agents", "skills")}
}

func writeTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		mustWriteFile(t, filepath.Join(dir, filepath.FromSlash(name)), []byte(content))
	}
}

func readTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		name, _ := filepath.Rel(dir, path)
		files[filepath.ToSlash(name)] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func wantTree(t *testing.T, dir string, want map[string]string) {
	t.Helper()
	if got := readTree(t, dir); !maps.Equal(got, want) {
		t.Errorf("%s was rewritten: files %v, want %v with the same bytes", dir, slices.Sorted(maps.Keys(got)), slices.Sorted(maps.Keys(want)))
	}
}

func runSkillInstall(t *testing.T, args ...string) string {
	t.Helper()
	result, err := RunInstall(append(slices.Clone(skillInstallArgs), args...), system.DetectionResult{})
	if err != nil || !result.Verify.Ready {
		t.Fatalf("RunInstall() error = %v, verify = %+v", err, result.Verify)
	}
	return RenderInstallManualActions(result)
}

func runSkillSync(t *testing.T) (SyncResult, string) {
	t.Helper()
	result, err := RunSync([]string{"--agent", "claude-code", "--skills", "skill-creator,go-testing"})
	if err != nil {
		t.Fatalf("RunSync() error = %v", err)
	}
	return result, RenderSyncReport(result)
}

// wantKeptOnce checks the one notice each kept skill owes the user.
func wantKeptOnce(t *testing.T, output, dir string) {
	t.Helper()
	notice := `Skill "` + filepath.Base(dir) + `" at ` + dir + ` was kept`
	if got := strings.Count(output, notice); got != 1 {
		t.Errorf("notice %q appears %d times, want 1, in:\n%s", notice, got, output)
	}
}

// TestInstallAndSyncKeepUserSkillWithManagedName covers #5600: a skill the
// user owns under a managed name stays byte for byte in every skills
// directory, is reported, and does not stop the other skills.
func TestInstallAndSyncKeepUserSkillWithManagedName(t *testing.T) {
	const guide = "references/skill-style-guide.md" // a copied managed file proves nothing on its own
	draft := map[string]string{"notes.md": "no SKILL.md yet\n", guide: assets.MustRead("skills/skill-creator/" + guide)}
	for name, mine := range map[string]map[string]string{"published skill": userSkillCreator, "draft without SKILL.md": draft} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			setSyncTestHome(t, home)
			for _, root := range skillRoots(home) {
				writeTree(t, filepath.Join(root, "skill-creator"), mine)
			}

			check := func(output string) {
				t.Helper()
				for _, root := range skillRoots(home) {
					dir := filepath.Join(root, "skill-creator")
					wantTree(t, dir, mine)
					wantKeptOnce(t, output, dir)
					if got := readTree(t, filepath.Join(root, "go-testing"))["SKILL.md"]; got != assets.MustRead("skills/go-testing/SKILL.md") {
						t.Errorf("managed go-testing was not installed in %s", root)
					}
				}
			}
			check(runSkillInstall(t))
			_, report := runSkillSync(t)
			check(report)
			again, report := runSkillSync(t)
			check(report)
			if !again.NoOp {
				t.Errorf("repeated sync changed %v, want a no-op", again.ChangedFiles)
			}
		})
	}
}

// TestSyncUpdatesUneditedManagedSkills covers the installs older releases
// left: with no record they are recognized by author, and with a record by
// the bytes it lists, whatever release wrote them.
func TestSyncUpdatesUneditedManagedSkills(t *testing.T) {
	home := t.TempDir()
	setSyncTestHome(t, home)
	old := map[string]string{
		"SKILL.md":               "---\nname: go-testing\nmetadata:\n  author: gentleman-programming\n  version: \"0.1\"\n---\nold body\n",
		"references/examples.md": "old examples\n",
	}
	for _, root := range skillRoots(home) {
		writeTree(t, filepath.Join(root, "go-testing"), old)
	}
	updated := func(step, report string) {
		t.Helper()
		if strings.Contains(report, "was kept") {
			t.Errorf("%s: unedited skill reported as kept:\n%s", step, report)
		}
		for _, root := range skillRoots(home) {
			got := readTree(t, filepath.Join(root, "go-testing"))
			if got["SKILL.md"] != assets.MustRead("skills/go-testing/SKILL.md") || got["references/examples.md"] != assets.MustRead("skills/go-testing/references/examples.md") {
				t.Errorf("%s: unedited skill in %s was not updated", step, root)
			}
		}
	}
	_, report := runSkillSync(t)
	updated("no record", report)

	// A recorded release without the author still updates: the record decides.
	released := map[string]string{"SKILL.md": "released body\n", "references/examples.md": "released examples\n"}
	for _, root := range skillRoots(home) {
		writeTree(t, filepath.Join(root, "go-testing"), released)
		path := filepath.Join(root, "go-testing", skillLedgerName)
		ledger, exists, err := managedownership.Read[managedownership.Ledger](path, []string{"go-testing/SKILL.md", "go-testing/references/examples.md"})
		if err != nil || !exists {
			t.Fatalf("read %s: exists=%t, err=%v", path, exists, err)
		}
		for name, content := range released {
			ledger.Files["go-testing/"+name] = managedownership.Hash([]byte(content))
		}
		encoded, err := json.Marshal(ledger)
		if err != nil {
			t.Fatal(err)
		}
		mustWriteFile(t, path, encoded)
	}
	_, report = runSkillSync(t)
	updated("recorded", report)
}

// TestInstallAndSyncKeepEditedManagedSkill edits only a sibling file: any
// recorded file that changed makes the whole skill the user's.
func TestInstallAndSyncKeepEditedManagedSkill(t *testing.T) {
	home := t.TempDir()
	setSyncTestHome(t, home)
	if err := os.MkdirAll(filepath.Join(home, ".agents", "skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	if output := runSkillInstall(t); strings.Contains(output, "was kept") {
		t.Fatalf("fresh install reported a kept skill:\n%s", output)
	}
	edited := map[string]map[string]string{}
	for _, root := range skillRoots(home) {
		dir := filepath.Join(root, "skill-creator")
		writeTree(t, dir, map[string]string{"references/skill-style-guide.md": "edited by hand\n"})
		edited[dir] = readTree(t, dir)
	}
	check := func(output string) {
		t.Helper()
		for dir, want := range edited {
			wantTree(t, dir, want)
			wantKeptOnce(t, output, dir)
		}
	}
	_, report := runSkillSync(t)
	check(report)
	check(runSkillInstall(t))
}

// TestInstallAndSyncKeepSkillEditedAfterALinkedInstall covers an earlier
// release that belongs to OpenCode, recorded by installing Claude Code, whose
// directory links to it, and edited afterwards.
func TestInstallAndSyncKeepSkillEditedAfterALinkedInstall(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation may require elevated privileges")
	}
	home := t.TempDir()
	setSyncTestHome(t, home)
	owner := filepath.Join(home, ".config", "opencode", "skills", "go-testing")
	writeTree(t, owner, map[string]string{"SKILL.md": staleSkill})
	link := filepath.Join(home, ".claude", "skills", "go-testing")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(owner, link); err != nil {
		t.Fatal(err)
	}
	args := []string{"--preset", "custom", "--component", "skills", "--skills", "go-testing", "--agent"}
	if _, err := RunInstall(append(args, "claude-code"), system.DetectionResult{}); err != nil {
		t.Fatal(err)
	}
	writeTree(t, owner, map[string]string{"SKILL.md": staleSkill + "my edit\n"})
	want := readTree(t, owner)

	installed, err := RunInstall(append(args, "opencode"), system.DetectionResult{})
	if err != nil {
		t.Fatal(err)
	}
	wantTree(t, owner, want)
	wantKeptOnce(t, RenderInstallManualActions(installed), owner)

	writeTree(t, owner, want)
	synced, err := RunSync([]string{"--agent", "opencode", "--skills", "go-testing"})
	if err != nil {
		t.Fatal(err)
	}
	wantTree(t, owner, want)
	wantKeptOnce(t, RenderSyncReport(synced), owner)
}

// TestInstallWorkspaceScopeLeavesGlobalSharedSkillsAlone pins the scope of the
// shared ~/.agents/skills refresh.
func TestInstallWorkspaceScopeLeavesGlobalSharedSkillsAlone(t *testing.T) {
	home, workspace := t.TempDir(), t.TempDir()
	setSyncTestHome(t, home)
	t.Chdir(workspace)
	shared := filepath.Join(home, ".agents", "skills")
	writeTree(t, filepath.Join(shared, "go-testing"), map[string]string{"SKILL.md": staleSkill})
	mine := filepath.Join(workspace, ".claude", "skills", "skill-creator")
	writeTree(t, mine, userSkillCreator)
	before := readTree(t, shared)

	output := runSkillInstall(t, "--scope", "workspace")
	wantTree(t, shared, before)
	wantTree(t, mine, userSkillCreator)
	if !strings.Contains(output, `Skill "skill-creator" at `) || strings.Count(output, "was kept") != 1 {
		t.Errorf("workspace install output = %q, want one kept skill", output)
	}
	if _, err := os.Stat(filepath.Join(workspace, ".claude", "skills", "go-testing", "SKILL.md")); err != nil {
		t.Errorf("workspace skill missing: %v", err)
	}

	selection := model.Selection{Agents: []model.AgentID{model.AgentClaudeCode}, Components: []model.ComponentID{model.ComponentSkills}, Skills: []model.SkillID{model.SkillGoTesting}}
	resolved := planner.ResolvedPlan{Agents: selection.Agents, OrderedComponents: selection.Components}
	targets, err := installBackupTargets(home, workspace, ScopeWorkspace, selection, resolved, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range targets {
		if pathUnder(target, shared) {
			t.Errorf("workspace install backs up global shared path %s", target)
		}
	}

	runSkillInstall(t)
	if got := readTree(t, shared)["go-testing/SKILL.md"]; got != assets.MustRead("skills/go-testing/SKILL.md") {
		t.Error("global install did not refresh the shared skills")
	}
}

// TestInstallAndSyncKeepSkillWithInvalidRecord covers a record that proves
// nothing, such as one a merge conflict broke in a workspace: the skill stays
// as it is, even naming our author, and the others are installed.
func TestInstallAndSyncKeepSkillWithInvalidRecord(t *testing.T) {
	commands := map[string]func(*testing.T) string{
		"install": func(t *testing.T) string { return runSkillInstall(t) },
		"sync":    func(t *testing.T) string { _, report := runSkillSync(t); return report },
	}
	for name, record := range map[string]string{
		"merge conflict":      "<<<<<<< HEAD\n{\"version\":1,\"files\":{}}\n=======\n",
		"unsupported version": `{"version":2,"files":{}}`,
	} {
		for command, run := range commands {
			t.Run(command+" "+name, func(t *testing.T) {
				home := t.TempDir()
				setSyncTestHome(t, home)
				kept := map[string]string{"SKILL.md": staleSkill, skillLedgerName: record}
				for _, root := range skillRoots(home) {
					writeTree(t, filepath.Join(root, "go-testing"), kept)
				}
				output := run(t)
				for _, root := range skillRoots(home) {
					wantTree(t, filepath.Join(root, "go-testing"), kept)
					wantKeptOnce(t, output, filepath.Join(root, "go-testing"))
					if got := readTree(t, filepath.Join(root, "skill-creator"))["SKILL.md"]; got != assets.MustRead("skills/skill-creator/SKILL.md") {
						t.Errorf("skill-creator was not installed in %s", root)
					}
				}
			})
		}
	}
}
