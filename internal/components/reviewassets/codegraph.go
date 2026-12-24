package reviewassets

import (
	"strings"

	"github.com/gentleman-programming/gentle-ai/v5/internal/components/communitytool"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/filemerge"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

// codeGraphShellTools lists the declared tools that can run the shell commands
// the shared CodeGraph guidance orders: Claude Code names `Bash` (also scoped,
// as in `Bash(git:*)`), Kiro names `shell`, and Kiro's `@builtin` grants its
// built-in toolset, which includes shell execution.
var codeGraphShellTools = map[string]struct{}{
	"bash":     {},
	"shell":    {},
	"@builtin": {},
}

// agentTools is what a rendered native agent's frontmatter `tools:` line
// grants for CodeGraph. It is parsed once so the MCP grant and the guidance
// variant cannot disagree (#6427).
type agentTools struct {
	// shell reports that the agent can run the full guidance's shell steps.
	// An agent with no `tools:` line reports true: only an explicit list that
	// omits every shell tool proves it cannot.
	shell bool
	// codeGraphMCP reports that the agent holds the CodeGraph MCP tool.
	codeGraphMCP bool
}

// injectCodeGraph grants the CodeGraph MCP tool where the agent's tool list
// can carry it and injects the guidance variant the agent can follow: the full
// guidance with a shell tool, only its MCP part with the MCP grant alone, and
// nothing otherwise.
func injectCodeGraph(prompt string, agentID model.AgentID, guidance string) string {
	if strings.TrimSpace(guidance) == "" {
		return prompt
	}
	prompt, tools := grantCodeGraphMCP(prompt, agentID)
	switch {
	case tools.shell:
		return filemerge.InjectMarkdownSection(prompt, "codegraph-guidance", guidance)
	case tools.codeGraphMCP:
		return filemerge.InjectMarkdownSection(prompt, "codegraph-guidance", communitytool.CodeGraphMCPGuidanceMarkdown())
	default:
		return prompt
	}
}

// grantCodeGraphMCP parses the frontmatter `tools:` line once. It returns the
// prompt with the CodeGraph MCP tool appended to a non-empty Claude or Kiro
// list, and the agent's resulting CodeGraph capability. An explicitly empty
// list (a tool-free reviewer) receives no grant.
func grantCodeGraphMCP(prompt string, agentID model.AgentID) (string, agentTools) {
	end := strings.Index(prompt, "\n---\n")
	if end < 0 {
		return prompt, agentTools{shell: true}
	}
	grant := ""
	switch agentID {
	case model.AgentClaudeCode:
		grant = "mcp__codegraph__codegraph_explore"
	case model.AgentKiroIDE:
		grant = "@codegraph"
	}
	lines := strings.Split(prompt[:end], "\n")
	for i, line := range lines {
		if !strings.HasPrefix(line, "tools:") {
			continue
		}
		value := strings.TrimSpace(strings.TrimPrefix(line, "tools:"))
		tools := agentTools{}
		for _, tool := range strings.FieldsFunc(value, func(r rune) bool {
			return r == ',' || r == '[' || r == ']'
		}) {
			name, _, _ := strings.Cut(strings.Trim(strings.TrimSpace(tool), `"'`), "(")
			if _, shell := codeGraphShellTools[strings.ToLower(name)]; shell {
				tools.shell = true
			}
		}
		switch {
		case grant == "" || value == "" || value == "[]":
			return prompt, tools
		case strings.Contains(line, grant):
			tools.codeGraphMCP = true
			return prompt, tools
		case agentID == model.AgentClaudeCode:
			lines[i] = line + ", " + grant
		case strings.HasSuffix(line, "]"):
			lines[i] = strings.TrimSuffix(line, "]") + `, "` + grant + `"]`
		default:
			return prompt, tools
		}
		tools.codeGraphMCP = true
		return strings.Join(lines, "\n") + prompt[end:], tools
	}
	return prompt, agentTools{shell: true}
}
