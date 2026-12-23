package opencodeagentfiles

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/agents"
	"github.com/gentleman-programming/gentle-ai/v5/internal/managedownership"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

// The verifier is emitted as a native V2 agent file, and that file is what runs.
// Its shared verification method must be inlined there, not left as a carrier.
func TestRenderInlinesVerifyMethod(t *testing.T) {
	rendered, err := Render(model.AgentOpenCode, "gentle-ai-verify")
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if strings.Contains(rendered, "{{GENTLE_AI_VERIFY_METHOD}}") {
		t.Fatal("rendered verifier still carries the unexpanded verification method marker")
	}
	if !strings.Contains(rendered, "# Shared Verification Method") {
		t.Fatal("rendered verifier does not contain the shared verification method")
	}
}

func TestOwnedFilesReturnsAuthorizedBytesWithoutLedger(t *testing.T) {
	home := t.TempDir()
	registry, err := agents.NewDefaultRegistry()
	if err != nil {
		t.Fatal(err)
	}
	adapter, ok := registry.Get(model.AgentOpenCode)
	if !ok {
		t.Fatal("missing OpenCode adapter")
	}
	dir := adapter.SubAgentsDir(home)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	name := "gentle-ai-explore"
	rendered, err := Render(model.AgentOpenCode, name)
	if err != nil {
		t.Fatal(err)
	}
	data := []byte(rendered)
	path := filepath.Join(dir, name+".md")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	ledger := filepath.Join(dir, OwnershipLedgerFilename)
	encoded, err := json.Marshal(map[string]any{
		"version": managedownership.Version,
		"files":   map[string]string{name: managedownership.Hash(data)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ledger, encoded, 0o600); err != nil {
		t.Fatal(err)
	}

	owned, skipped, ledgerFile, err := OwnedFiles(home, adapter)
	if err != nil {
		t.Fatal(err)
	}
	if ledgerFile != ledger {
		t.Fatalf("ledgerFile = %q, want %q", ledgerFile, ledger)
	}
	if len(skipped) != 0 {
		t.Fatalf("unexpected skipped files: %v", skipped)
	}
	if len(owned) != 1 || owned[0].Path != path || !bytes.Equal(owned[0].Data, data) {
		t.Fatalf("owned = %+v, want one authorized entry for %s", owned, path)
	}
}
