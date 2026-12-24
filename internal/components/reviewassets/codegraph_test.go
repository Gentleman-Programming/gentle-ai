package reviewassets

import (
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/components/communitytool"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

// Claude Code scopes a tool with parentheses, as in `Bash(git:*)`; the scoped
// form still grants a shell, so the agent keeps the full CodeGraph guidance.
func TestGrantCodeGraphMCPReadsScopedBashAsShell(t *testing.T) {
	for _, tc := range []struct {
		tools string
		want  agentTools
	}{
		{tools: "Read, Bash(git:*)", want: agentTools{shell: true, codeGraphMCP: true}},
		{tools: "Read, Glob, Grep", want: agentTools{codeGraphMCP: true}},
	} {
		prompt := "---\nname: probe\ntools: " + tc.tools + "\n---\nbody\n"
		if _, got := grantCodeGraphMCP(prompt, model.AgentClaudeCode); got != tc.want {
			t.Errorf("tools: %s -> %+v, want %+v", tc.tools, got, tc.want)
		}
	}
}

func TestInjectCodeGraphWithoutShellGivesOnlyTheMCPPart(t *testing.T) {
	guidance := communitytool.CodeGraphGuidanceMarkdown()
	for agentID, tc := range map[model.AgentID]struct{ tools, want string }{
		model.AgentClaudeCode: {"tools: Read, Glob, Grep", "tools: Read, Glob, Grep, mcp__codegraph__codegraph_explore\n"},
		model.AgentKiroIDE:    {`tools: ["read"]`, `tools: ["read", "@codegraph"]` + "\n"},
	} {
		got := injectCodeGraph("---\n"+tc.tools+"\n---\nbody\n", agentID, guidance)
		if !strings.Contains(got, tc.want) || !strings.Contains(got, communitytool.CodeGraphMCPGuidanceMarkdown()) {
			t.Errorf("%s: missing the grant or the MCP guidance:\n%s", agentID, got)
		}
		for _, command := range []string{"codegraph init", "codegraph sync", "git rev-parse"} {
			if !strings.Contains(guidance, command) {
				t.Fatalf("full guidance no longer has %q", command)
			}
			if strings.Contains(got, command) {
				t.Errorf("%s: an agent without a shell is told to run %q", agentID, command)
			}
		}
	}
}
