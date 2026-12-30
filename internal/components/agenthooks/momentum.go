package agenthooks

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

func momentumMatchers(agent model.AgentID) map[string]string {
	if agent == model.AgentClaudeCode {
		return map[string]string{
			"UserPromptSubmit": "", "PreToolUse": "", "PostToolUse": "^(TaskUpdate|TodoWrite)$", "Stop": "",
			"PostToolUseFailure": "", "PermissionDenied": "", "Interrupt": "", "StopFailure": "",
		}
	}
	return nil
}

const momentumTail = " momentum hook --agent claude-code"

func installerCommand(path string) string {
	// Never persist a test runner or go run's temporary executable.
	name := filepath.Base(path)
	if !filepath.IsAbs(path) || (name != "gentle-ai" && name != "gentle-ai.exe") || strings.ContainsAny(path, "\r\n\x00") {
		return "gentle-ai" + momentumTail
	}
	path = filepath.ToSlash(path)
	for _, part := range strings.Split(path, "/") {
		if strings.HasPrefix(part, "go-build") && len(part) > len("go-build") && strings.Trim(part[len("go-build"):], "0123456789") == "" {
			return "gentle-ai" + momentumTail
		}
	}
	return "'" + strings.ReplaceAll(path, "'", `'\''`) + "'" + momentumTail
}

// OwnsMomentumHook limits cleanup to the commands and events installed for this host.
func OwnsMomentumHook(agent model.AgentID, event, command string) bool {
	if _, ok := momentumMatchers(agent)[event]; !ok {
		return false
	}
	if command == "gentle-ai"+momentumTail {
		return true
	}
	command = strings.TrimPrefix(command, migratedPrefix)
	quoted, ok := strings.CutSuffix(command, "'"+momentumTail)
	if !ok || !strings.HasPrefix(quoted, "'") {
		return false
	}
	path := strings.ReplaceAll(quoted[1:], `'\''`, "'")
	return installerCommand(path) == command
}

// MomentumGroupMatches distinguishes managed tool coverage from personal filters.
func MomentumGroupMatches(agent model.AgentID, event string, group map[string]any) bool {
	want, ok := momentumMatchers(agent)[event]
	got, set := group["matcher"]
	return ok && ((!set && want == "") || got == want)
}

// Bash's command builtin distinguishes a migrated legacy handler with
// extra settings from a user's explicitly pinned executable.
const migratedPrefix = "command "

// OwnsMomentumEntry keeps legacy bare-command cleanup for unfiltered groups.
func OwnsMomentumEntry(agent model.AgentID, event string, handler, group map[string]any) bool {
	cmd, _ := handler["command"].(string)
	if handler["type"] != "command" || (cmd != "gentle-ai"+momentumTail && len(handler) != 2 && !strings.HasPrefix(cmd, migratedPrefix)) {
		return false
	}
	_, filtered := group["matcher"]
	return OwnsMomentumHook(agent, event, cmd) &&
		(MomentumGroupMatches(agent, event, group) || (!filtered && cmd == "gentle-ai"+momentumTail))
}

// Append synchronous groups in the host's existing atomic settings update.
func appendMomentumHooks(hooks map[string]any, agent model.AgentID) (bool, error) {
	exe, err := os.Executable()
	if err != nil {
		return false, fmt.Errorf("locate Momentum executable: %w", err)
	}
	return reconcileMomentumHooks(hooks, agent, installerCommand(exe))
}

func reconcileMomentumHooks(hooks map[string]any, agent model.AgentID, command string) (bool, error) {
	changed := false
	for event, matcher := range momentumMatchers(agent) {
		raw, exists := hooks[event]
		groups, ok := raw.([]any)
		if exists && !ok {
			return false, fmt.Errorf("unsupported hooks.%s shape: want array", event)
		}
		found := false
		for _, rawGroup := range groups {
			group, _ := rawGroup.(map[string]any)
			if !MomentumGroupMatches(agent, event, group) {
				continue
			}
			handlers, _ := group["hooks"].([]any)
			for _, rawHandler := range handlers {
				handler, _ := rawHandler.(map[string]any)
				old, _ := handler["command"].(string)
				if handler["type"] != "command" || !OwnsMomentumHook(agent, event, old) {
					continue
				}
				found = true
				// A customized absolute pin covers this event but belongs to the user.
				if !OwnsMomentumEntry(agent, event, handler, group) {
					continue
				}
				target := command
				if len(handler) != 2 && command != "gentle-ai"+momentumTail {
					target = migratedPrefix + command
				}
				if old != target {
					handler["command"] = target
					changed = true
				}
			}
		}
		if found {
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
