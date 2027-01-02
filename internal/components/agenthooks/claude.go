package agenthooks

import (
	"fmt"
	"os"

	"github.com/gentleman-programming/gentle-ai/v5/internal/agents"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/filemerge"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

// InstallRetainedClaudeHooks installs global review, telemetry, Momentum and ODD hooks.
func InstallRetainedClaudeHooks(homeDir string, adapter agents.Adapter) (Result, error) {
	return installClaudeHooks(homeDir, adapter, true)
}

// InstallWorkspaceClaudeHooks keeps review and telemetry local. Momentum is global
// because uninstall has no record of which workspaces it may safely edit.
func InstallWorkspaceClaudeHooks(workspaceDir string, adapter agents.Adapter) (Result, error) {
	return installClaudeHooks(workspaceDir, adapter, false)
}

func installClaudeHooks(homeDir string, adapter agents.Adapter, global bool) (Result, error) {
	if adapter.Agent() != model.AgentClaudeCode {
		return Result{}, nil
	}
	path := adapter.SettingsPath(homeDir)
	if path == "" {
		return Result{}, nil
	}
	var data []byte
	target, err := filemerge.ResolveManagedPath(homeDir, path)
	if err != nil {
		return Result{}, err
	}
	info, err := os.Lstat(target)
	if err != nil && !os.IsNotExist(err) {
		return Result{}, err
	}
	if err == nil {
		if !info.Mode().IsRegular() {
			return Result{}, fmt.Errorf("hook settings %q is not a regular file", path)
		}
		if data, err = os.ReadFile(target); err != nil {
			return Result{}, err
		}
	}
	root, err := decodeHookSettings(data)
	if err != nil {
		return Result{}, fmt.Errorf("parse Claude settings %q: %w", path, err)
	}
	if root == nil {
		return Result{}, fmt.Errorf("Claude settings %q must be an object", path)
	}
	raw, exists := root["hooks"]
	hooks, ok := raw.(map[string]any)
	if exists && !ok {
		return Result{}, fmt.Errorf("Claude settings %q has unsupported hooks shape: want object", path)
	}
	if !ok {
		hooks = map[string]any{}
	}
	command := fmt.Sprintf("gentle-ai review stop-hook --agent %s", adapter.Agent())
	entries := []struct {
		key, matcher, command string
		timeout               int
		async                 bool
	}{
		{"Stop", "", command, 60, false},
		{"SessionStart", "startup|resume|clear|compact", command, 30, false},
		{"SubagentStop", "", "gentle-ai telemetry runtime claude --json", 5, true},
		{"Stop", "", "gentle-ai telemetry runtime claude --json", 5, true},
	}
	changed := false
	for _, e := range entries {
		raw, exists := hooks[e.key]
		list, ok := raw.([]any)
		if exists && !ok {
			return Result{}, fmt.Errorf("Claude settings %q has unsupported hooks.%s shape: want array", path, e.key)
		}
		if claudeHookListContains(list, e.command) {
			continue
		}
		hook := map[string]any{"type": "command", "command": e.command, "timeout": e.timeout}
		if e.async {
			hook["async"] = true
		}
		hooks[e.key] = append(list, map[string]any{"matcher": e.matcher, "hooks": []any{hook}})
		changed = true
	}
	preserveEnv := false
	if global {
		momentumChanged, err := appendMomentumHooks(hooks, adapter.Agent())
		if err != nil {
			return Result{}, fmt.Errorf("Claude settings %q: %w", path, err)
		}
		changed = changed || momentumChanged
		oddChanged, err := appendClaudeODD(hooks)
		if err != nil {
			return Result{}, fmt.Errorf("Claude settings %q: %w", path, err)
		}
		changed = changed || oddChanged

		const todoTools = "CLAUDE_CODE_ENABLE_TODO_TOOLS"
		raw, exists := root["env"]
		env, ok := raw.(map[string]any)
		if exists && !ok {
			return Result{}, fmt.Errorf("Claude settings %q has unsupported env shape: want object", path)
		}
		if _, set := env[todoTools]; !set {
			if exists {
				data, err = filemerge.InsertJSONCStringMember(data, "env", todoTools, "1")
			} else {
				data, err = filemerge.MergeOpenCodeJSONCObjects(data, []byte(`{"env":{"`+todoTools+`":"1"}}`))
			}
			if err != nil {
				return Result{}, fmt.Errorf("rewrite Claude settings %q: %w", path, err)
			}
			preserveEnv = exists
			if !exists {
				root, err = decodeHookSettings(data)
				if err != nil {
					return Result{}, fmt.Errorf("parse updated Claude settings %q: %w", path, err)
				}
			}
			changed = true
		}
	}
	if !changed {
		return Result{Files: []string{path}}, nil
	}
	var out []byte
	if preserveEnv {
		// Keep the original env spelling even in strict JSON.
		out, err = encodeJSONCHookSettings(data, hooks)
	} else {
		out, err = encodeHookSettings(data, root, hooks)
	}
	if err != nil {
		return Result{}, fmt.Errorf("rewrite Claude settings %q: %w", path, err)
	}
	wr, err := filemerge.WriteFileAtomic(target, out, 0644)
	if err != nil {
		return Result{}, err
	}
	return Result{Changed: wr.Changed, Files: []string{path}}, nil
}

func claudeHookListContains(entries []any, command string) bool {
	for _, entry := range entries {
		item, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		hooks, ok := item["hooks"].([]any)
		if !ok {
			continue
		}
		for _, hook := range hooks {
			h, ok := hook.(map[string]any)
			if ok && h["command"] == command {
				return true
			}
		}
	}
	return false
}
