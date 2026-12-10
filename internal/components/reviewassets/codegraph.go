package reviewassets

import (
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
	"strings"
)

// codeGraphShellTools lists the declared tools that can run the shell commands
// the shared CodeGraph guidance orders: Claude Code names `Bash`, and Kiro's
// `@builtin` grants its built-in toolset, which includes shell execution.
var codeGraphShellTools = map[string]struct{}{
	"bash":     {},
	"@builtin": {},
}

// declaresShellTool reports whether a rendered native agent grants itself a
// shell tool in its frontmatter `tools:` line.
//
// An agent that declares no `tools:` line reports true: only an explicit tool
// list that omits every shell tool proves the agent cannot run what the shared
// CodeGraph guidance orders (see issue #6427).
func declaresShellTool(prompt string) bool {
	end := strings.Index(prompt, "\n---\n")
	if end < 0 {
		return true
	}
	for _, line := range strings.Split(prompt[:end], "\n") {
		if !strings.HasPrefix(line, "tools:") {
			continue
		}
		value := strings.TrimSpace(strings.TrimPrefix(line, "tools:"))
		for _, tool := range strings.FieldsFunc(value, func(r rune) bool {
			return r == ',' || r == '[' || r == ']'
		}) {
			if _, shell := codeGraphShellTools[strings.ToLower(strings.Trim(strings.TrimSpace(tool), `"'`))]; shell {
				return true
			}
		}
		return false
	}
	return true
}

// InjectCodeGraphToolGrant preserves native Markdown frontmatter and tool-free reviewers.
func InjectCodeGraphToolGrant(prompt string, agentID model.AgentID, guidance string) string {
	if strings.TrimSpace(guidance) == "" {
		return prompt
	}
	grant := ""
	switch agentID {
	case model.AgentClaudeCode:
		grant = "mcp__codegraph__codegraph_explore"
	case model.AgentKiroIDE:
		grant = "@codegraph"
	default:
		return prompt
	}
	end := strings.Index(prompt, "\n---\n")
	if end < 0 {
		return prompt
	}
	lines := strings.Split(prompt[:end], "\n")
	for i, line := range lines {
		if !strings.HasPrefix(line, "tools:") {
			continue
		}
		if strings.Contains(line, grant) {
			return prompt
		}
		if value := strings.TrimSpace(strings.TrimPrefix(line, "tools:")); value == "" || value == "[]" {
			return prompt
		}
		if agentID == model.AgentClaudeCode {
			lines[i] = line + ", " + grant
		} else if strings.HasSuffix(line, "]") {
			lines[i] = strings.TrimSuffix(line, "]") + `, "` + grant + `"]`
		} else {
			return prompt
		}
		return strings.Join(lines, "\n") + prompt[end:]
	}
	return prompt
}
