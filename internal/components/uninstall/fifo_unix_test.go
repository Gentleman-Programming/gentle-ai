//go:build !windows

package uninstall

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gentleman-programming/gentle-ai/v5/internal/agents"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
	"github.com/gentleman-programming/gentle-ai/v5/internal/state"
)

// Opening a FIFO waits for a writer, so a prompt that is one is refused.
func TestUninstallRefusesFIFOPrompt(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	adapter, err := agents.NewAdapter(model.AgentCursor)
	if err != nil {
		t.Fatal(err)
	}
	prompt := adapter.SystemPromptFile(home)
	if err := os.MkdirAll(filepath.Dir(prompt), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(prompt, 0o600); err != nil {
		t.Skipf("FIFOs unavailable: %v", err)
	}
	if err := state.Write(home, state.InstallState{InstalledAgents: []string{string(model.AgentCursor)}}); err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(home, t.TempDir(), "dev")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := svc.PartialUninstall([]model.AgentID{model.AgentCursor}, nil)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Fatalf("error = %v; want refusal", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("uninstall waits for the FIFO")
	}
}
