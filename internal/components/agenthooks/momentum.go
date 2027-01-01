package agenthooks

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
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

func momentumSuffix(agent model.AgentID) string {
	return " momentum hook --agent " + string(agent)
}

func installerCommand(agent model.AgentID, path string) string {
	return hookCommand(path, managedPrefix, momentumSuffix(agent))
}

func hookCommand(path, prefix, suffix string) string {
	// Never persist a test runner or go run's temporary executable.
	name := filepath.Base(path)
	if !filepath.IsAbs(path) || (name != "gentle-ai" && name != "gentle-ai.exe") || strings.ContainsAny(path, "\r\n\x00") {
		return "gentle-ai" + suffix
	}
	path = filepath.ToSlash(path)
	for _, part := range strings.Split(path, "/") {
		if strings.HasPrefix(part, "go-build") && len(part) > len("go-build") && strings.Trim(part[len("go-build"):], "0123456789") == "" {
			return "gentle-ai" + suffix
		}
	}
	return prefix + "'" + strings.ReplaceAll(path, "'", `'\''`) + "'" + suffix
}

// OwnsMomentumHook limits cleanup to the commands and events installed for this host.
func OwnsMomentumHook(agent model.AgentID, event, command string) bool {
	if _, ok := momentumMatchers(agent)[event]; !ok {
		return false
	}
	if command == "gentle-ai"+momentumSuffix(agent) {
		return true
	}
	absolute, marked := strings.CutPrefix(command, managedPrefix)
	return marked && canonicalMomentumPath(agent, absolute) != ""
}

func canonicalMomentumPath(agent model.AgentID, command string) string {
	return canonicalHookPath(command, managedPrefix, momentumSuffix(agent))
}

func canonicalHookPath(command, prefix, suffix string) string {
	quoted, ok := strings.CutSuffix(command, "'"+suffix)
	if !ok || !strings.HasPrefix(quoted, "'") {
		return ""
	}
	path := strings.ReplaceAll(quoted[1:], `'\''`, "'")
	if hookCommand(path, prefix, suffix) != prefix+command {
		return ""
	}
	return path
}

func personalMomentumPath(agent model.AgentID, handler map[string]any) string {
	if handler["type"] != "command" {
		return ""
	}
	cmd, _ := handler["command"].(string)
	return canonicalMomentumPath(agent, strings.TrimPrefix(cmd, "command "))
}

// MissingClaudeMomentumPins reports absent personal executables without running them.
func MissingClaudeMomentumPins(settings string) []string {
	info, err := os.Lstat(settings)
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	data, err := os.ReadFile(settings)
	if err != nil {
		return nil
	}
	root, err := decodeHookSettings(data)
	if err != nil {
		return nil
	}
	hooks, _ := root["hooks"].(map[string]any)
	paths := make(map[string]bool)
	for event, entries := range hooks {
		groups, _ := entries.([]any)
		for _, raw := range groups {
			group, _ := raw.(map[string]any)
			if !coversMomentum(model.AgentClaudeCode, event, group) {
				continue
			}
			handlers, _ := group["hooks"].([]any)
			for _, entry := range handlers {
				handler, _ := entry.(map[string]any)
				if path := personalMomentumPath(model.AgentClaudeCode, handler); path != "" {
					paths[path] = true
				}
			}
		}
	}
	var missing []string
	for path := range paths {
		if _, err := os.Stat(path); os.IsNotExist(err) {
			missing = append(missing, path)
		}
	}
	sort.Strings(missing)
	return missing
}

// MomentumGroupMatches distinguishes managed tool coverage from personal filters.
func MomentumGroupMatches(agent model.AgentID, event string, group map[string]any) bool {
	want, ok := momentumMatchers(agent)[event]
	got, set := group["matcher"]
	return ok && ((!set && want == "") || got == want)
}

func matchAll(group map[string]any) bool {
	m, set := group["matcher"]
	return !set || m == "" || m == "*"
}

func coversMomentum(agent model.AgentID, event string, group map[string]any) bool {
	_, supported := momentumMatchers(agent)[event]
	return supported && (matchAll(group) || MomentumGroupMatches(agent, event, group))
}

// Only installer-generated absolute paths carry this shell-local assignment.
const managedPrefix = "GENTLE_AI_MOMENTUM_MANAGED=1 "

// OwnsMomentumEntry keeps legacy bare-command cleanup for unfiltered groups.
func OwnsMomentumEntry(agent model.AgentID, event string, handler, group map[string]any) bool {
	cmd, _ := handler["command"].(string)
	if handler["type"] != "command" {
		return false
	}
	return OwnsMomentumHook(agent, event, cmd) &&
		(MomentumGroupMatches(agent, event, group) || (matchAll(group) && cmd == "gentle-ai"+momentumSuffix(agent)))
}

// Append synchronous groups in the host's existing atomic settings update.
func appendMomentumHooks(hooks map[string]any, agent model.AgentID) (bool, error) {
	exe, err := os.Executable()
	if err != nil {
		return false, fmt.Errorf("locate Momentum executable: %w", err)
	}
	return reconcileMomentumHooks(hooks, agent, bindingCommand(agent, exe))
}

// Check custody only when binding. Cleanup must still recognize a removed
// executable. Even a sticky shared directory permits reuse after deletion.
func bindingCommand(agent model.AgentID, exe string) string {
	return bindHook(exe, managedPrefix, momentumSuffix(agent))
}

func bindHook(exe, prefix, suffix string) string {
	bare := "gentle-ai" + suffix
	if hookCommand(exe, prefix, suffix) == bare {
		return bare
	}
	resolved, err := filepath.EvalSymlinks(exe)
	if err != nil || os.Geteuid() < 0 {
		return bare
	}
	for path := resolved; ; path = filepath.Dir(path) {
		info, err := os.Lstat(path)
		if err != nil || info.Mode().Perm()&0022 != 0 || info.Mode()&os.ModeSymlink != 0 {
			return bare
		}
		// FileInfo.Sys is platform-specific. Never infer ownership from
		// permission bits alone on hosts without Unix uid metadata.
		stat := reflect.Indirect(reflect.ValueOf(info.Sys()))
		if stat.Kind() != reflect.Struct {
			return bare
		}
		uid := stat.FieldByName("Uid")
		if !uid.CanUint() || (uid.Uint() != 0 && uid.Uint() != uint64(os.Geteuid())) {
			return bare
		}
		if filepath.Dir(path) == path {
			return hookCommand(resolved, prefix, suffix)
		}
	}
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
		var legacy map[string]any
		kept := groups[:0]
		for _, rawGroup := range groups {
			group, _ := rawGroup.(map[string]any)
			matches := MomentumGroupMatches(agent, event, group)
			handlers, _ := group["hooks"].([]any)
			remaining := handlers[:0]
			for _, rawHandler := range handlers {
				handler, _ := rawHandler.(map[string]any)
				old, _ := handler["command"].(string)
				owned := OwnsMomentumEntry(agent, event, handler, group)
				if owned && !matches {
					// Move only the unfiltered legacy command, never its siblings.
					legacy = handler
					changed = true
					continue
				}
				remaining = append(remaining, rawHandler)
				if owned {
					found = true
					if old != command {
						handler["command"] = command
						changed = true
					}
				} else if coversMomentum(agent, event, group) && personalMomentumPath(agent, handler) != "" {
					// Unmarked absolute paths cover the event but are personal pins.
					found = true
				}
			}
			if len(remaining) != len(handlers) {
				if len(remaining) == 0 {
					continue
				}
				group["hooks"] = remaining
			}
			kept = append(kept, rawGroup)
		}
		if found {
			hooks[event] = kept
			continue
		}
		if legacy == nil {
			legacy = map[string]any{"type": "command"}
		}
		legacy["command"] = command
		group := map[string]any{"hooks": []any{legacy}}
		if matcher != "" {
			group["matcher"] = matcher
		}
		hooks[event] = append(kept, group)
		changed = true
	}
	return changed, nil
}
