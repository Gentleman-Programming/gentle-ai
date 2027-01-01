package agenthooks

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/gentleman-programming/gentle-ai/v5/internal/components/filemerge"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

const oddManifest = `{
  "name": "gentle-ai-odd",
  "description": "Checks ODD delegation and reminds the orchestrator about exploration and task progress.",
  "version": "0.1.0"
}
`

func AntigravityODDPaths(home string) []string {
	dir := filepath.Join(home, ".gemini", "config", "plugins", "gentle-ai-odd")
	return []string{filepath.Join(dir, "hooks.json"), filepath.Join(dir, "plugin.json")}
}

func oddHooksJSON(cmd string) []byte {
	handlers := []any{oddHandler(cmd)}
	grouped := func(matcher string) []any { return []any{map[string]any{"matcher": matcher, "hooks": handlers}} }
	data, _ := json.MarshalIndent(map[string]any{"gentle-ai-odd": map[string]any{
		"PreInvocation": handlers,
		"PreToolUse":    grouped("invoke_subagent"),
		"PostToolUse":   grouped("*"),
	}}, "", "  ")
	return append(data, '\n')
}

// Compare against the original pin, even after the executable moved.
func managedODDAsset(path string, data []byte) bool {
	switch filepath.Base(path) {
	case "plugin.json":
		return string(data) == oddManifest
	case "hooks.json":
		var cfg map[string]struct{ PreInvocation []struct{ Command string } }
		if json.Unmarshal(data, &cfg) != nil {
			return false
		}
		handlers := cfg["gentle-ai-odd"].PreInvocation
		if len(handlers) != 1 {
			return false
		}
		cmd := handlers[0].Command
		return ownsODDCommand(model.AgentAntigravity, strings.TrimSuffix(cmd, " --gpui")) && bytes.Equal(data, oddHooksJSON(cmd))
	}
	return false
}

func inspectODDAsset(path string) (bool, error) {
	dir := filepath.Dir(path)
	// Reject redirects anywhere under home: .gemini/config/plugins/gentle-ai-odd.
	for range 4 {
		info, err := os.Lstat(dir)
		if err != nil && !os.IsNotExist(err) {
			return false, err
		}
		if err == nil && !info.IsDir() {
			return false, nil
		}
		dir = filepath.Dir(dir)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, nil
	}
	data, err := os.ReadFile(path)
	return managedODDAsset(path, data), err
}

func InstallAntigravityODD(home string) (Result, error) {
	paths := AntigravityODDPaths(home)
	// Check both before publishing either. A new manifest must not activate personal hooks.
	for _, path := range paths {
		owned, err := inspectODDAsset(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return Result{}, err
		}
		if !owned {
			return Result{}, fmt.Errorf("refusing to overwrite unmanaged Antigravity ODD asset %q", path)
		}
	}
	cmd, err := oddCommand(model.AgentAntigravity)
	if err != nil {
		return Result{}, err
	}
	if os.Getenv("GENTLE_AI_TODO_HOST") == "gpui" {
		cmd += " --gpui"
	}
	var result Result
	for i, data := range [][]byte{oddHooksJSON(cmd), []byte(oddManifest)} {
		wr, err := filemerge.WriteFileAtomic(paths[i], data, 0644)
		if err != nil {
			return result, err
		}
		if wr.Changed {
			result.Changed = true
			result.Files = append(result.Files, paths[i])
		}
	}
	return result, nil
}

func RemoveAntigravityODDAsset(path string) (bool, error) {
	owned, err := inspectODDAsset(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil || !owned {
		return false, err
	}
	err = os.Remove(path)
	return err == nil, err
}
