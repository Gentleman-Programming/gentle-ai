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

// TestCodeGraphGuidanceFollowsTheAgentTools pins the three guidance variants
// against the real installed agents of every runtime that installs Markdown
// agents. The agent's `tools:` line decides both the CodeGraph MCP grant and
// the guidance:
//   - a shell tool (or no `tools:` line at all) keeps the full guidance;
//   - no shell tool but the CodeGraph MCP grant receives only the MCP part:
//     the ordering rule and the codegraph_explore preference, with no shell
//     command steps;
//   - neither receives no guidance and no grant.
func TestCodeGraphGuidanceFollowsTheAgentTools(t *testing.T) {
	const (
		sectionMarker = "<!-- gentle-ai:codegraph-guidance -->"
		orderingRule  = "use CodeGraph before broad filesystem searches"
		mcpPreference = "Prefer the `codegraph_explore` MCP tool"
	)
	shellSteps := []string{
		shellMandatingGuidance,
		"gentle-ai codegraph init",
		"codegraph sync -q",
		"git rev-parse",
		"`pwd`",
		"upstream CLI",
	}
	for _, tc := range []struct {
		agent   model.AgentID
		grant   string
		full    []string
		mcpOnly []string
		none    []string
	}{
		{
			agent:   model.AgentClaudeCode,
			grant:   "mcp__codegraph__codegraph_explore",
			full:    []string{"jd-fix-agent.md"},
			mcpOnly: []string{"jd-judge-a.md", "jd-judge-b.md"},
			none: []string{
				"review-readability.md", "review-refuter.md", "review-reliability.md",
				"review-resilience.md", "review-risk.md",
			},
		},
		{
			agent:   model.AgentKiroIDE,
			grant:   `"@codegraph"`,
			full:    []string{"jd-fix-agent.md"},
			mcpOnly: []string{"jd-judge-a.md", "jd-judge-b.md"},
		},
		{
			agent: model.AgentCursor,
			full:  []string{"jd-fix-agent.md", "jd-judge-a.md", "jd-judge-b.md"},
		},
		{
			agent: model.AgentAntigravity,
			full:  []string{"jd-fix-agent.md", "jd-judge-a.md", "jd-judge-b.md"},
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
			read := func(name string) (frontmatter, body string) {
				t.Helper()
				data, err := os.ReadFile(filepath.Join(adapter.SubAgentsDir(home), name))
				if err != nil {
					t.Fatalf("read installed agent %s: %v", name, err)
				}
				frontmatter, body, found := strings.Cut(strings.TrimPrefix(string(data), "---\n"), "\n---\n")
				if !found {
					t.Fatalf("%s has no closed frontmatter", name)
				}
				return frontmatter, body
			}
			for _, name := range tc.full {
				_, body := read(name)
				if !strings.Contains(body, sectionMarker) || !strings.Contains(body, shellMandatingGuidance) {
					t.Errorf("%s declares a shell tool but lost the full CodeGraph guidance", name)
				}
			}
			for _, name := range tc.mcpOnly {
				frontmatter, body := read(name)
				if !strings.Contains(frontmatter, tc.grant) {
					t.Errorf("%s frontmatter lacks the CodeGraph MCP grant %s", name, tc.grant)
				}
				for _, text := range []string{sectionMarker, orderingRule, mcpPreference} {
					if !strings.Contains(body, text) {
						t.Errorf("%s holds the CodeGraph MCP grant but its body lacks %q", name, text)
					}
				}
				for _, text := range shellSteps {
					if strings.Contains(body, text) {
						t.Errorf("%s declares no shell tool but its body carries %q", name, text)
					}
				}
			}
			for _, name := range tc.none {
				frontmatter, body := read(name)
				if strings.Contains(frontmatter, "codegraph") {
					t.Errorf("%s declares no tools but received a CodeGraph grant", name)
				}
				for _, text := range append([]string{sectionMarker, orderingRule, mcpPreference}, shellSteps...) {
					if strings.Contains(body, text) {
						t.Errorf("%s declares no tools but its body carries %q", name, text)
					}
				}
			}
		})
	}
}
