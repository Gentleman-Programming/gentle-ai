package agenthooks

import (
	"fmt"

	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

func momentumMatchers(agent model.AgentID) map[string]string {
	switch agent {
	case model.AgentClaudeCode:
		return map[string]string{
			"UserPromptSubmit": "", "PreToolUse": "", "PostToolUse": "^(TaskUpdate|TodoWrite)$", "Stop": "",
			"PostToolUseFailure": "", "PermissionDenied": "", "Interrupt": "", "StopFailure": "",
		}
	case model.AgentCodex:
		return map[string]string{
			"UserPromptSubmit": "", "PreToolUse": "", "PostToolUse": "^update_plan$", "Stop": "", "Interrupt": "",
		}
	}
	return nil
}

func momentumCommand(agent model.AgentID) string {
	return "gentle-ai momentum hook --agent " + string(agent)
}

// OwnsMomentumHook limits cleanup to the commands and events installed for this host.
func OwnsMomentumHook(agent model.AgentID, event, command string) bool {
	if command != momentumCommand(agent) {
		return false
	}
	_, ok := momentumMatchers(agent)[event]
	return ok
}

// Append synchronous groups in the host's existing atomic settings update.
func appendMomentumHooks(hooks map[string]any, agent model.AgentID) (bool, error) {
	changed := false
	command := momentumCommand(agent)
	for event, matcher := range momentumMatchers(agent) {
		raw, exists := hooks[event]
		groups, ok := raw.([]any)
		if exists && !ok {
			return false, fmt.Errorf("unsupported hooks.%s shape: want array", event)
		}
		if claudeHookListContains(groups, command) {
			continue
		}
		group := map[string]any{"hooks": []any{map[string]any{"type": "command", "command": command}}}
		if matcher != "" {
			group["matcher"] = matcher
		}
		hooks[event] = append(groups, group)
		changed = true
	}
	return changed, nil
}
