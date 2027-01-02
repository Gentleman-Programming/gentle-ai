package agentguidance

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/components/filemerge"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

// Issue #306: the routing step writes through a symlinked CLAUDE.md, both with
// on-demand modules and with the monolithic orchestrator.
func TestInjectRoutingFollowsSymlinkedClaudePrompt(t *testing.T) {
	for _, modules := range []bool{false, true} {
		home := t.TempDir()
		prompt := filepath.Join(home, ".claude", "CLAUDE.md")
		target := filepath.Join(home, ".agents", "AGENTS.md")
		writeModuleTestFile(t, target, "# mine\n", 0o600)
		if err := os.MkdirAll(filepath.Dir(prompt), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, prompt); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		options := RoutingOptions{ReviewContract: fakeModuleContract, ClaudeGlobalModules: modules}
		for pass, wantChanged := range []bool{true, false} {
			result, err := InjectRoutingWithOptions(home, model.AgentClaudeCode, options)
			if err != nil || result.Changed != wantChanged || result.Files[0] != prompt {
				t.Fatalf("modules=%v pass=%d: result = %+v, %v; want changed=%v for %q", modules, pass, result, err, wantChanged, prompt)
			}
		}
		got, err := os.ReadFile(target)
		if err != nil || !strings.HasPrefix(string(got), "# mine\n") || !strings.Contains(string(got), "<!-- gentle-ai:agent-routing -->") {
			t.Fatalf("modules=%v: target missing user text or routing: %v", modules, err)
		}
		if link, err := os.Readlink(prompt); err != nil || link != target {
			t.Fatalf("modules=%v: link = %q, %v", modules, link, err)
		}
		_, err = os.Stat(filepath.Join(home, ".claude", "gentle-ai", "orchestrator"))
		if (err == nil) != modules {
			t.Fatalf("modules=%v: orchestrator directory stat = %v", modules, err)
		}
	}
}

// A failed transaction restores the file behind the link and keeps the link.
func TestOrchestratorCoreTransactionRestoresSymlinkedCore(t *testing.T) {
	f := newCoreTransactionFixture(t)
	data, err := os.ReadFile(f.corePath)
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(filepath.Dir(f.configDir), "dotfiles", "core.md")
	writeModuleTestFile(t, link, string(data), 0o600)
	if err := os.Remove(f.corePath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(link, f.corePath); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	target, err := filemerge.ResolveManagedPath(filepath.Dir(f.configDir), f.corePath)
	if err != nil {
		t.Fatal(err)
	}
	result, err := commitPreparedOrchestratorCoreAt(f.configDir, f.corePath, target, f.merge, func() (*orchestratorModuleInstall, error) {
		return prepareOrchestratorModuleInstall(f.configDir, f.bundle.modules)
	}, func() error {
		assertModuleFile(t, link, f.mergedCore(), 0o600)
		return errCoreTransactionInjected
	})
	if !errors.Is(err, errCoreTransactionInjected) || result.Changed {
		t.Fatalf("commit = %+v, %v; want a clean rollback", result, err)
	}
	assertModuleFile(t, link, string(data), 0o600)
	if got, err := os.Readlink(f.corePath); err != nil || got != link {
		t.Fatalf("core link = %q, %v; want %q", got, err, link)
	}
}
