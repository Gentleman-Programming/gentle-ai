package agentguidance

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/gentleman-programming/gentle-ai/v5/internal/agents/opencode"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

// #5349: user-global OpenCode keeps the review entry rule in its prompt and the
// rest of the contract in a native skill. OpenCode 1.x asks before it reads a
// file outside the project, but not before it loads a skill.

const openCodeReviewSkill = "gentle-ai-review"

// openCodeReviewSkillMarker is the line that proves Gentle AI wrote the skill.
// Without it the file belongs to the user and is never replaced or removed.
const openCodeReviewSkillMarker = "\n<!-- gentle-ai:managed-opencode-review-skill/v1 -->\n"

const openCodeReviewSkillHeader = "---\nname: " + openCodeReviewSkill +
	"\ndescription: \"Trigger: OpenCode only, before any gentle-ai review lifecycle command, resuming a review, or continuing one after a compaction.\"\n---\n" +
	openCodeReviewSkillMarker + "\n# Gentle AI review lifecycle\n\n"

// openCodeReviewSkillPointer replaces the review lifecycle in the prompt. The
// one measured session that ran a review command without the skill was
// following a command `review assess` had printed.
const openCodeReviewSkillPointer = "On demand: before you run any `gentle-ai review` lifecycle command (inspect, status, start, capture, acknowledge, recover, abandon), resume a review, or continue one after a compaction, load the `" + openCodeReviewSkill + "` skill with the native `skill` tool. " +
	"This includes a command that `gentle-ai review assess` or any other output suggests. " +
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

// OpenCodeReviewSkillPath returns where the review skill goes under homeDir. The
// error says why Gentle AI must leave that place alone: something it did not
// write, or a read-only folder, which the atomic writer would leave 0755.
func OpenCodeReviewSkillPath(homeDir string) (string, error) {
	dir := filepath.Join(opencode.NewAdapter().SkillsDir(homeDir), openCodeReviewSkill)
	path := filepath.Join(dir, "SKILL.md")
	info, err := os.Lstat(dir)
	switch {
	case os.IsNotExist(err):
		return path, nil
	case err != nil:
		return path, err
	case !info.IsDir():
		return path, fmt.Errorf("%s is not a directory", dir)
	case info.Mode().Perm()&0o200 == 0:
		return path, fmt.Errorf("%s is read-only", dir)
	}
	info, err = os.Lstat(path)
	switch {
	case os.IsNotExist(err):
		return path, nil
	case err != nil:
		return path, err
	case !info.Mode().IsRegular():
		return path, fmt.Errorf("%s is not a regular file", path)
	}
	raw, err := os.ReadFile(path)
	if err == nil && !strings.Contains(string(raw), openCodeReviewSkillMarker) {
		err = fmt.Errorf("%s was not written by gentle-ai", path)
	}
	return path, err
}
