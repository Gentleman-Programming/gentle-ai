package reviewassets

import (
	"testing"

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
