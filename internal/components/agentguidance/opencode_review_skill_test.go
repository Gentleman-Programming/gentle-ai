package agentguidance

import (
	"bytes"
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
	"github.com/gentleman-programming/gentle-ai/v5/internal/opencode"
)

var openCodeSkillOptions = RoutingOptions{OpenCodeReviewSkill: true, ReviewContract: fakeModuleContract}

// The prompt keeps the review entry rule and the skill gets the rest: putting
// the skill body back where the pointer stands yields the full prompt, byte for
// byte, in both renderings of the production contract.
func TestOpenCodeReviewLifecycleMovesToNativeSkill(t *testing.T) {
	const pointer = "On demand: before you run any `gentle-ai review` lifecycle command (inspect, status, start, capture, acknowledge, recover, abandon), resume a review, or continue one after a compaction, load the `gentle-ai-review` skill with the native `skill` tool. " +
		"This includes a command that `gentle-ai review assess` or any other output suggests. " +
		"A loaded skill without the `gentle-ai:managed-opencode-review-skill/v1` comment right under its title counts as not available. " +
		"If the skill is not available, run no review command, `gentle-ai review status` included, and ask the user to run `gentle-ai sync`.\n"
	original := opencode.VersionRunnerOverride
	t.Cleanup(func() { opencode.VersionRunnerOverride = original })
	for version, tool := range map[string]string{"1.18.18": "`subagent_type`", "2.4.1": "`subagent`"} {
		t.Run(version, func(t *testing.T) {
			opencode.VersionRunnerOverride = func(context.Context, opencode.Command) (opencode.CommandOutput, error) {
				return opencode.CommandOutput{Stdout: []byte(version + "\n")}, nil
			}
			home := t.TempDir()
			inject := func(options RoutingOptions) Result {
				t.Helper()
				result, err := InjectRoutingWithOptions(home, model.AgentOpenCode, options)
				if err != nil {
					t.Fatal(err)
				}
				return result
			}
			settings := inject(RoutingOptions{}).Files[0]
			full := orchestratorPrompt(t, settings)

			options := RoutingOptions{OpenCodeReviewSkill: true}
			skill := filepath.Join(filepath.Dir(settings), "skills", "gentle-ai-review", "SKILL.md")
			planned, err := RoutingPathsWithOptions(home, model.AgentOpenCode, options)
			if want := (Result{Changed: true, Files: []string{settings, skill}}); err != nil || !reflect.DeepEqual(planned, want.Files) || !reflect.DeepEqual(inject(options), want) {
				t.Fatalf("planned %v, %v; want %v planned and written", planned, err, want.Files)
			}
			core := orchestratorPrompt(t, settings)
			raw, err := os.ReadFile(skill)
			if err != nil {
				t.Fatal(err)
			}
			_, lifecycle, _ := strings.Cut(string(raw), "\n# Gentle AI review lifecycle\n\n")
			if !strings.HasPrefix(string(raw), "---\nname: gentle-ai-review\ndescription: \"") || !strings.HasPrefix(lifecycle, "## Lens selection\n") || !strings.Contains(lifecycle, tool) {
				t.Errorf("skill lacks its frontmatter or the %s lifecycle: %.200q", tool, raw)
			}
			if strings.Count(core, "`gentle-ai-review` skill") != 1 || strings.Replace(core, pointer, lifecycle, 1) != full {
				t.Errorf("prompt and skill do not rebuild the full prompt around one pointer (%d, %d, %d bytes)", len(core), len(lifecycle), len(full))
			}

			if result := inject(options); result.Changed {
				t.Errorf("second run changed %v", result.Files)
			}
			if err := os.Remove(skill); err != nil {
				t.Fatal(err)
			}
			inject(options)
			assertModuleFile(t, skill, string(raw), 0o644)
		})
	}
}

// Whatever the user keeps where the skill goes stays as it is, even when it
// replaced an installed skill: the prompt gets the full text back and the run
// says why.
func TestOpenCodeKeepsFullTextWhenTheSkillCannotBeInstalled(t *testing.T) {
	symlink := func(t *testing.T, target, link string) {
		if runtime.GOOS == "windows" {
			t.Skip("needs symlink privileges")
		}
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	readOnly := func(t *testing.T, dir string) {
		if runtime.GOOS == "windows" || os.Geteuid() == 0 {
			t.Skip("needs POSIX permissions enforced for the current user")
		}
		if err := errors.Join(os.MkdirAll(dir, 0o755), os.Chmod(dir, 0o555)); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	}
	for name, seed := range map[string]func(t *testing.T, dir string){
		"user file at the skill path": func(t *testing.T, dir string) {
			writeModuleTestFile(t, filepath.Join(dir, "SKILL.md"), "---\nname: gentle-ai-review\ndescription: d\n---\n\nmine\n\n<!-- gentle-ai:managed-opencode-review-skill/v1 -->\n", 0o600)
		},
		"directory at the skill path": func(t *testing.T, dir string) {
			writeModuleTestFile(t, filepath.Join(dir, "SKILL.md", "notes.md"), "mine\n", 0o644)
		},
		"link at the skill path": func(t *testing.T, dir string) {
			writeModuleTestFile(t, filepath.Join(dir, "mine.md"), openCodeReviewSkillHeader, 0o644)
			symlink(t, "mine.md", filepath.Join(dir, "SKILL.md"))
		},
		"file at the skill directory": func(t *testing.T, dir string) { writeModuleTestFile(t, dir, "mine\n", 0o644) },
		"link at the skill directory": func(t *testing.T, dir string) { symlink(t, t.TempDir(), dir) },
		"skills directory outside home": func(t *testing.T, dir string) {
			if err := os.RemoveAll(filepath.Dir(dir)); err != nil {
				t.Fatal(err)
			}
			symlink(t, t.TempDir(), filepath.Dir(dir))
		},
		"broken link at the skills directory": func(t *testing.T, dir string) {
			if err := os.RemoveAll(filepath.Dir(dir)); err != nil {
				t.Fatal(err)
			}
			symlink(t, filepath.Join(t.TempDir(), "disconnected"), filepath.Dir(dir))
		},
		"read-only skill directory":  readOnly,
		"read-only skills directory": func(t *testing.T, dir string) { readOnly(t, filepath.Dir(dir)) },
	} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			settings := filepath.Join(home, ".config", "opencode", "opencode.json")
			dir := filepath.Join(home, ".config", "opencode", "skills", "gentle-ai-review")
			if _, err := InjectRoutingWithOptions(home, model.AgentOpenCode, RoutingOptions{ReviewContract: fakeModuleContract}); err != nil {
				t.Fatal(err)
			}
			full := snapshotModuleTree(t, home)[settings]
			if _, err := InjectRoutingWithOptions(home, model.AgentOpenCode, openCodeSkillOptions); err != nil {
				t.Fatal(err)
			}
			if err := os.RemoveAll(dir); err != nil {
				t.Fatal(err)
			}
			seed(t, dir)
			want := snapshotModuleTree(t, home)
			want[settings] = full
			var notice bytes.Buffer
			log.SetOutput(&notice)
			t.Cleanup(func() { log.SetOutput(os.Stderr) })

			result, err := InjectRoutingWithOptions(home, model.AgentOpenCode, openCodeSkillOptions)
			if err != nil || !reflect.DeepEqual(result, Result{Changed: true, Files: []string{settings}}) {
				t.Fatalf("inject = %+v, %v; want only the settings written", result, err)
			}
			if got := snapshotModuleTree(t, home); !reflect.DeepEqual(got, want) {
				t.Error("the prompt lacks the full text or a user file changed")
			}
			if !strings.Contains(notice.String(), "full review contract") || !strings.Contains(notice.String(), dir) {
				t.Errorf("notice = %q; want the kept layout and %s", notice.String(), dir)
			}
		})
	}
}

// Settings outside the user-global directory, a project's or those of
// OPENCODE_CONFIG_DIR, keep the full text.
func TestOpenCodeReviewSkillLeavesOtherSettingsUnchanged(t *testing.T) {
	home, settings := t.TempDir(), filepath.Join(t.TempDir(), "opencode.json")
	for _, skill := range []bool{false, true} {
		options := RoutingOptions{OpenCodeReviewSkill: skill, SettingsPath: settings, ReviewContract: fakeModuleContract}
		result, err := InjectRoutingWithOptions(home, model.AgentOpenCode, options)
		if want := (Result{Changed: !skill, Files: []string{settings}}); err != nil || !reflect.DeepEqual(result, want) {
			t.Fatalf("inject with skill %v = %+v, %v; want %+v", skill, result, err, want)
		}
	}
}
