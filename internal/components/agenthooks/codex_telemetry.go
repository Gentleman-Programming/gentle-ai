package agenthooks

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"

	"github.com/gentleman-programming/gentle-ai/v5/internal/agents"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/filemerge"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
	"github.com/gentleman-programming/gentle-ai/v5/internal/system"
)

// InstallCodexTelemetry installs telemetry and Momentum hooks independently of SDD selection.
func InstallCodexTelemetry(homeDir string, adapter agents.Adapter) (Result, error) {
	return installCodexTelemetry(homeDir, adapter, filemerge.WriteFileAtomic)
}

func installCodexTelemetry(homeDir string, adapter agents.Adapter, write func(string, []byte, os.FileMode) (filemerge.WriteResult, error)) (Result, error) {
	if adapter.Agent() != model.AgentCodex {
		return Result{}, nil
	}
	if err := system.ValidateCodexHome(homeDir); err != nil {
		return Result{}, err
	}
	dir := adapter.GlobalConfigDir(homeDir)
	if info, err := os.Lstat(dir); err == nil && !info.IsDir() {
		return Result{}, fmt.Errorf("Codex home %q is not a directory", dir)
	} else if err != nil && !os.IsNotExist(err) {
		return Result{}, err
	}
	hooksPath := filepath.Join(dir, "hooks.json")
	data, err := readCodexFile(hooksPath, "hooks")
	if err != nil {
		return Result{}, err
	}
	root, err := decodeHookSettings(data)
	if err != nil {
		return Result{}, fmt.Errorf("parse Codex hooks %q: %w", hooksPath, err)
	}
	if root == nil {
		return Result{}, fmt.Errorf("Codex hooks %q must be an object", hooksPath)
	}
	hooksRaw, hasHooks := root["hooks"]
	hooksMap, _ := hooksRaw.(map[string]any)
	if hasHooks && hooksMap == nil {
		return Result{}, fmt.Errorf("Codex hooks %q has unsupported hooks shape: want object", hooksPath)
	}
	if hooksMap == nil {
		hooksMap = map[string]any{}
	}
	changed := false
	const telemetryCommand = `gentle-ai telemetry runtime codex --json`
	for _, event := range []string{"SubagentStop", "Stop"} {
		if codexHookCommandExists(hooksMap, event, telemetryCommand) {
			continue
		}
		raw, exists := hooksMap[event]
		entries, _ := raw.([]any)
		if exists && entries == nil {
			return Result{}, fmt.Errorf("Codex hooks %q has unsupported hooks.%s shape: want array", hooksPath, event)
		}
		entries = append(entries, map[string]any{"hooks": []any{map[string]any{
			"type": "command", "command": telemetryCommand, "async": true, "timeout": 4,
		}}})
		hooksMap[event] = entries
		changed = true
	}
	momentumChanged, err := appendMomentumHooks(hooksMap, adapter.Agent())
	if err != nil {
		return Result{}, fmt.Errorf("Codex hooks %q: %w", hooksPath, err)
	}
	configPath := filepath.Join(dir, "config.toml")
	var original, plan []byte
	if !IsCodexConfigSymlink(configPath) {
		original, err = readCodexFile(configPath, "config")
		if err != nil {
			return Result{}, err
		}
		plan, err = prepareCodexPlan(configPath, original)
		if err != nil {
			return Result{}, err
		}
	}
	var out []byte
	if changed || momentumChanged {
		out, err = encodeHookSettings(data, root, hooksMap)
		if err != nil {
			return Result{}, fmt.Errorf("rewrite Codex hooks %q: %w", hooksPath, err)
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return Result{}, err
	}
	var result Result
	for _, file := range []struct {
		path string
		data []byte
		mode os.FileMode
	}{{hooksPath, out, 0o644}, {configPath, plan, 0o600}} {
		if file.data == nil {
			continue
		}
		var wr filemerge.WriteResult
		if file.path == configPath {
			// Codex can change trust or plan settings while hooks are being written.
			// Merge against the latest bytes rather than restoring the old snapshot.
			if IsCodexConfigSymlink(configPath) {
				continue
			}
			var current []byte
			current, err = readCodexFile(configPath, "config")
			if err != nil {
				return result, err
			}
			if !bytes.Equal(current, original) {
				file.data, err = prepareCodexPlan(configPath, current)
				if err != nil {
					return result, err
				}
				if file.data == nil {
					continue
				}
			}
			wr, err = filemerge.WriteFileAtomicIfUnchanged(file.path, current, file.data, file.mode)
		} else {
			wr, err = write(file.path, file.data, file.mode)
		}
		if wr.Changed {
			result.Changed = true
			result.Files = append(result.Files, file.path)
		}
		if err != nil {
			return result, err
		}
	}
	return result, nil
}

func codexHookCommandExists(hooksMap map[string]any, event, command string) bool {
	entries, _ := hooksMap[event].([]any)
	for _, entry := range entries {
		entryMap, _ := entry.(map[string]any)
		hooks, _ := entryMap["hooks"].([]any)
		for _, hook := range hooks {
			hookMap, _ := hook.(map[string]any)
			if hookMap["command"] == command {
				return true
			}
		}
	}
	return false
}
