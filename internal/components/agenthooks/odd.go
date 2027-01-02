package agenthooks

import (
	"encoding/json"
	"os"
	"strings"

	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

const oddPrefix = "GENTLE_AI_ODD_MANAGED=1 "

func oddSuffix(agent model.AgentID) string { return " odd hook --agent " + string(agent) }

func oddCommand(agent model.AgentID) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	cmd := bindHook(exe, oddPrefix, oddSuffix(agent))
	// Claude shares its settings with personal handlers. Mark PATH bindings too.
	if agent == model.AgentClaudeCode && cmd == "gentle-ai"+oddSuffix(agent) {
		cmd = oddPrefix + cmd
	}
	return cmd, nil
}

func ownsODDCommand(agent model.AgentID, cmd string) bool {
	suffix := oddSuffix(agent)
	bare := "gentle-ai" + suffix
	if agent == model.AgentClaudeCode {
		bare = oddPrefix + bare
	}
	absolute, marked := strings.CutPrefix(cmd, oddPrefix)
	return cmd == bare || marked && canonicalHookPath(absolute, oddPrefix, suffix) != ""
}

func oddHandler(cmd string) map[string]any {
	return map[string]any{"type": "command", "command": cmd, "timeout": 10}
}

var claudeODDMatchers = map[string]string{"UserPromptSubmit": "", "PreToolUse": "^(Agent|Task)$", "PostToolUse": ""}

// OwnsClaudeODDEntry excludes user filters and customized handlers.
func OwnsClaudeODDEntry(event string, h, g map[string]any) bool {
	want, ok := claudeODDMatchers[event]
	cmd, _ := h["command"].(string)
	// Strict JSON decodes numbers as float64; JSONC preserves the number token.
	timeout := h["timeout"]
	return ok && len(g) == 2 && g["matcher"] == want &&
		len(h) == 3 && h["type"] == "command" && (timeout == float64(10) || timeout == json.Number("10")) &&
		ownsODDCommand(model.AgentClaudeCode, cmd)
}

// Momentum has already validated the three shared event arrays.
func appendClaudeODD(hooks map[string]any) (bool, error) {
	cmd, err := oddCommand(model.AgentClaudeCode)
	if err != nil {
		return false, err
	}
	changed := false
	for event, matcher := range claudeODDMatchers {
		groups, _ := hooks[event].([]any)
		found := false
		for _, raw := range groups {
			group, _ := raw.(map[string]any)
			handlers, _ := group["hooks"].([]any)
			for _, entry := range handlers {
				h, _ := entry.(map[string]any)
				if OwnsClaudeODDEntry(event, h, group) {
					found = true
					if h["command"] != cmd {
						h["command"] = cmd
						changed = true
					}
				}
			}
		}
		if !found {
			hooks[event] = append(groups, map[string]any{"matcher": matcher, "hooks": []any{oddHandler(cmd)}})
			changed = true
		}
	}
	return changed, nil
}
