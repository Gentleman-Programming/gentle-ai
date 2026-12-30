package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/backup"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
	"github.com/gentleman-programming/gentle-ai/v5/internal/state"
)

func TestRunSyncWarnsAboutMissingMomentumPin(t *testing.T) {
	home := installTestHome(t)
	restore := backup.UserHomeDirFn
	backup.UserHomeDirFn = func() (string, error) { return home, nil }
	t.Cleanup(func() { backup.UserHomeDirFn = restore })
	if err := state.Write(home, state.InstallState{InstalledAgents: []string{"claude-code"}, SelectionConfigured: true, Persona: "neutral"}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "my tools", "gentle-ai")
	pin := "'" + filepath.ToSlash(path) + "' momentum hook --agent claude-code"
	settings := filepath.Join(home, ".claude", "settings.json")
	mustWriteFile(t, settings, []byte(fmt.Sprintf(`{
  // Personal pins.
  "hooks":{"Stop":[{"hooks":[{"type":"command","command":%q}]}],
  "Interrupt":[{"hooks":[{"type":"command","command":%q}]}],
  "PostToolUse":[{"hooks":[{"type":"command","command":%q}]}],
  "PreToolUse":[{"matcher":"*","hooks":[{"type":"command","command":%q}]}],
  "PostToolUseFailure":[{"matcher":"*","hooks":[{"type":"command","command":%q}]}]}
}`, pin, "command "+pin, pin, pin, pin)))
	warning := fmt.Sprintf("WARNING: Claude Code Momentum executable %q is missing. The personal hook was preserved; update its path in settings.json.", filepath.ToSlash(path))
	for i, want := range []int{1, 1, 0} {
		if i == 2 {
			mustWriteFile(t, path, []byte("#!/bin/sh\n"))
		}
		result, err := RunSync([]string{"--agents", "claude-code"})
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Count(RenderSyncReport(result), warning); got != want {
			t.Errorf("sync %d: wanted %d warnings, got %v", i, want, result.ManualActions)
		}
		data, err := os.ReadFile(settings)
		if err != nil || !strings.Contains(string(data), "// Personal pins.") || strings.Count(string(data), pin) != 5 || strings.Count(string(data), " momentum hook --agent claude-code") != 8 {
			t.Fatalf("pins changed or duplicated: %s %v", data, err)
		}
	}
}

func TestRunSyncAddsClaudeHooksToJSONCSettings(t *testing.T) {
	home := installTestHome(t)
	restoreBackupHome := backup.UserHomeDirFn
	backup.UserHomeDirFn = func() (string, error) { return home, nil }
	t.Cleanup(func() { backup.UserHomeDirFn = restoreBackupHome })
	if err := state.Write(home, state.InstallState{
		InstalledAgents:     []string{string(model.AgentClaudeCode)},
		SelectionConfigured: true,
		Persona:             "neutral",
	}); err != nil {
		t.Fatalf("state.Write() error = %v", err)
	}
	const userText = "{\n  // Personal settings.\n  \"model\": \"opus\", /* chosen by hand */\n"
	settings := filepath.Join(home, ".claude", "settings.json")
	mustWriteFile(t, settings, []byte(userText+"}\n"))

	if _, err := RunSync([]string{"--agents", "claude-code"}); err != nil {
		t.Fatalf("RunSync() over JSONC Claude settings error = %v", err)
	}

	data, err := os.ReadFile(settings)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(data), userText) {
		t.Fatalf("sync did not preserve the JSONC settings text:\n%s", data)
	}
	for _, command := range []string{"gentle-ai review stop-hook --agent claude-code", "gentle-ai telemetry runtime claude --json", "gentle-ai skill-registry refresh"} {
		if !strings.Contains(string(data), command) {
			t.Fatalf("sync did not install hook %q:\n%s", command, data)
		}
	}
}
