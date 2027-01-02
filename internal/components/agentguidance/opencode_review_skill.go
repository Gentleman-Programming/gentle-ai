package agentguidance

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/gentleman-programming/gentle-ai/v5/internal/agents/opencode"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
	"github.com/gentleman-programming/gentle-ai/v5/internal/skillregistry"
)

// #5349: user-global OpenCode keeps the review entry rule in its prompt and the
// rest of the contract in a native skill. OpenCode 1.x asks before it reads a
// file outside the project, but not before it loads a skill.

const openCodeReviewSkill = "gentle-ai-review"

const openCodeReviewSkillHeader = "---\nname: " + openCodeReviewSkill +
	"\ndescription: \"Trigger: OpenCode only, before any gentle-ai review lifecycle command, resuming a review, or continuing one after a compaction.\"\n---\n\n<!-- " +
	skillregistry.OpenCodeReviewSkillMarker + " -->\n\n# Gentle AI review lifecycle\n\n"

// openCodeReviewSkillPointer replaces the review lifecycle in the prompt. The
// one measured session that ran a review command without the skill was
// following a command `review assess` had printed.
const openCodeReviewSkillPointer = "On demand: before you run any `gentle-ai review` lifecycle command (inspect, status, start, capture, acknowledge, recover, abandon), resume a review, or continue one after a compaction, load the `" + openCodeReviewSkill + "` skill with the native `skill` tool. " +
	"This includes a command that `gentle-ai review assess` or any other output suggests. " +
	"A loaded skill without the `" + skillregistry.OpenCodeReviewSkillMarker + "` comment right under its title counts as not available. " +
	"If the skill is not available, run no review command, `gentle-ai review status` included, and ask the user to run `gentle-ai sync`.\n"

// buildOpenCodeReviewSkill splits the rendered OpenCode orchestrator into the
// prompt core and the SKILL.md that carries the review lifecycle.
func buildOpenCodeReviewSkill(source ReviewContractSource) (core, skill string, err error) {
	annotated, err := renderOrchestrator(model.AgentOpenCode, source, "", true)
	if err != nil {
		return "", "", err
	}
	spans, err := decodeOrchestratorFragments(annotated, []string{reviewLifecycleFragment})
	if err != nil {
		return "", "", err
	}
	span := spans[0]
	core = annotated[:span.start] + openCodeReviewSkillPointer + annotated[span.end:]
	return core, openCodeReviewSkillHeader + annotated[span.bodyStart:span.bodyEnd], nil
}

// OpenCodeReviewSkillPath returns where the review skill goes under homeDir,
// with the error of CheckOpenCodeReviewSkill. A link that takes the skills folder
// out of both home and OpenCode's own folder is an error too: a restore could
// put the settings back but not the skill.
func OpenCodeReviewSkillPath(homeDir string) (string, error) {
	skills := opencode.NewAdapter().SkillsDir(homeDir)
	path := filepath.Join(skills, openCodeReviewSkill, "SKILL.md")
	if target, err := filepath.EvalSymlinks(skills); err == nil && !linkedInside(target, homeDir) && !linkedInside(target, filepath.Dir(skills)) {
		return path, fmt.Errorf("a link puts %s outside %s", filepath.Dir(path), homeDir)
	}
	return path, CheckOpenCodeReviewSkill(path)
}

// linkedInside reports whether target, already resolved, is dir or inside it.
func linkedInside(target, dir string) bool {
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(resolved, target)
	return err == nil && filepath.IsLocal(rel)
}

// CheckOpenCodeReviewSkill says why Gentle AI must neither replace nor remove
// what is at path: something it did not write, a broken link in place of the
// skills folder, or a read-only folder, which the atomic writer would leave 0755.
// Any path but the review skill's passes.
func CheckOpenCodeReviewSkill(path string) error {
	if !skillregistry.IsOpenCodeReviewSkillPath(path) {
		return nil
	}
	dir := filepath.Dir(path)
	info, err := os.Lstat(dir)
	switch {
	case os.IsNotExist(err):
		skills := filepath.Dir(dir)
		if _, err := os.Lstat(skills); os.IsNotExist(err) {
			return nil
		}
		info, err := os.Stat(skills)
		if err != nil {
			return fmt.Errorf("a broken link hides %s: %w", dir, err)
		}
		if info.Mode().Perm()&0o200 == 0 {
			return fmt.Errorf("%s cannot be created: %s is read-only", dir, skills)
		}
		return nil
	case err != nil:
		return err
	case !info.IsDir():
		return fmt.Errorf("%s is not a directory", dir)
	case info.Mode().Perm()&0o200 == 0:
		return fmt.Errorf("%s is read-only", dir)
	}
	info, err = os.Lstat(path)
	switch {
	case os.IsNotExist(err):
		return nil
	case err != nil:
		return err
	case !info.Mode().IsRegular():
		return fmt.Errorf("%s is not a regular file", path)
	}
	raw, err := os.ReadFile(path)
	if err == nil && !skillregistry.IsManagedOpenCodeReviewSkill(raw) {
		err = fmt.Errorf("%s was not written by gentle-ai", path)
	}
	return err
}
