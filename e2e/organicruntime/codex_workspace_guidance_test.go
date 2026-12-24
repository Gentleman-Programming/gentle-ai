package organicruntime_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestCodexLoadsWorkspaceGuidance asks Codex itself, not our adapter, which
// instructions it loads after a workspace install (#1841). `debug prompt-input`
// prints the model-visible input without calling a model.
func TestCodexLoadsWorkspaceGuidance(t *testing.T) {
	if testing.Short() || strings.TrimSpace(os.Getenv("GENTLE_AI_CODEX_RUNTIME_E2E")) != "1" {
		t.Skip("set GENTLE_AI_CODEX_RUNTIME_E2E=1 to run the native Codex discovery proof")
	}
	binary, err := exec.LookPath("codex")
	if err != nil {
		t.Fatal(err)
	}
	home, workspace, outside := t.TempDir(), t.TempDir(), t.TempDir()
	for _, dir := range []string{workspace, outside} {
		if _, err := organicGitOutput(context.Background(), dir, "init", "--quiet", "--initial-branch=main", "."); err != nil {
			t.Fatal(err)
		}
	}
	output, stderr, err := runOrganicCommand(t, organicBinary, workspace, organicEnvironment(home),
		"install", "--agent", "codex", "--scope", "workspace", "--components", "persona")
	if err != nil {
		t.Fatalf("install codex: %v\nstdout:\n%s\nstderr:\n%s", err, output, stderr)
	}

	// Codex reads a repository's .codex only once the project is trusted.
	codexHome := filepath.Join(home, ".codex")
	if err := os.MkdirAll(codexHome, 0o755); err != nil {
		t.Fatal(err)
	}
	trust := fmt.Sprintf("[projects.%q]\ntrust_level = \"trusted\"\n[projects.%q]\ntrust_level = \"trusted\"\n", workspace, outside)
	if err := os.WriteFile(filepath.Join(codexHome, "config.toml"), []byte(trust), 0o600); err != nil {
		t.Fatal(err)
	}
	load := func(dir string) []byte {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		command := exec.CommandContext(ctx, binary, "debug", "prompt-input", "hello")
		command.Dir = dir
		command.Env = append(organicEnvironment(home), "CODEX_HOME="+codexHome)
		loaded, err := command.Output()
		if err != nil {
			t.Fatalf("codex debug prompt-input in %s: %v", dir, err)
		}
		return loaded
	}
	// The closing marker is the last one written: it proves nothing was cut.
	first, last := []byte("<!-- gentle-ai:persona -->"), []byte("<!-- /gentle-ai:agent-routing -->")
	if loaded := load(workspace); !bytes.Contains(loaded, first) || !bytes.Contains(loaded, last) {
		t.Errorf("Codex loads the guidance start = %v, end = %v; want both", bytes.Contains(loaded, first), bytes.Contains(loaded, last))
	}
	if loaded := load(outside); bytes.Contains(loaded, first) {
		t.Error("workspace guidance reaches another repository")
	}
}
