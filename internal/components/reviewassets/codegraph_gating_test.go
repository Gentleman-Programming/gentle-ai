package reviewassets_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/agents"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/reviewassets"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

// shellMandatingGuidance stands in for the shared CodeGraph block: every
// sentence below orders a shell command that an agent without a shell tool
// cannot run (#6427).
const shellMandatingGuidance = "Immediately run `gentle-ai codegraph init --cwd <project-root>` once, then `codegraph sync -q <project-root>` before CLI intelligence reads."

// TestCodeGraphGuidanceFollowsTheAgentShellTool pins the injection rule: an
// agent whose declared tool list grants no shell tool must not receive guidance
// that orders shell commands, while an agent that declares one keeps the block
// byte for byte. A runtime whose assets declare no tool list keeps today's
// behavior, because only an explicit list can prove the agent lacks a shell.
func TestCodeGraphGuidanceFollowsTheAgentShellTool(t *testing.T) {
	const sectionMarker = "<!-- gentle-ai:codegraph-guidance -->"
	forbidden := []string{
		sectionMarker,
		"gentle-ai codegraph init --cwd <project-root>",
		"codegraph sync -q",
	}
	for _, tc := range []struct {
		agent        model.AgentID
		declaresBash []string
		declaresNone []string
	}{
		{
			agent:        model.AgentClaudeCode,
			declaresBash: []string{"jd-fix-agent.md"},
			declaresNone: []string{
				"jd-judge-a.md", "jd-judge-b.md",
				"review-readability.md", "review-refuter.md", "review-reliability.md",
				"review-resilience.md", "review-risk.md",
			},
		},
		{
			agent:        model.AgentKiroIDE,
			declaresBash: []string{"jd-fix-agent.md"},
			declaresNone: []string{"jd-judge-a.md", "jd-judge-b.md"},
		},
		{
			agent:        model.AgentCursor,
			declaresBash: []string{"jd-fix-agent.md", "jd-judge-a.md", "jd-judge-b.md"},
		},
		{
			agent:        model.AgentAntigravity,
			declaresBash: []string{"jd-fix-agent.md", "jd-judge-a.md", "jd-judge-b.md"},
		},
	} {
		t.Run(string(tc.agent), func(t *testing.T) {
			adapter, err := agents.NewAdapter(tc.agent)
			if err != nil {
				t.Fatal(err)
			}
			home := t.TempDir()
			if _, err := reviewassets.InstallNativeAgents(home, adapter, reviewassets.InstallOptions{CodeGraphGuidanceMarkdown: shellMandatingGuidance}); err != nil {
				t.Fatal(err)
			}
			read := func(name string) string {
				t.Helper()
				data, err := os.ReadFile(filepath.Join(adapter.SubAgentsDir(home), name))
				if err != nil {
					t.Fatalf("read installed agent %s: %v", name, err)
				}
				return string(data)
			}
			for _, name := range tc.declaresBash {
				body := read(name)
				if !strings.Contains(body, sectionMarker) || !strings.Contains(body, shellMandatingGuidance) {
					t.Errorf("%s declares a shell tool but lost the CodeGraph guidance", name)
				}
			}
			for _, name := range tc.declaresNone {
				body := read(name)
				for _, text := range forbidden {
					if strings.Contains(body, text) {
						t.Errorf("%s declares no shell tool but its installed body carries %q", name, text)
					}
				}
			}
		})
	}
}
