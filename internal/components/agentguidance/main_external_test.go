package agentguidance_test

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/agents"
	"github.com/gentleman-programming/gentle-ai/v5/internal/agents/codex"
	"github.com/gentleman-programming/gentle-ai/v5/internal/assets"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/agentguidance"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/reviewassets"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/skills"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
	"github.com/gentleman-programming/gentle-ai/v5/internal/testenv"
)

// TestMain wires the production review contract source the installer
// registers, so rendered prompts in this package match what users receive.
// It also neutralizes ambient agent runtime-dir overrides (PI_CODING_AGENT_DIR
// and friends): this package's many catalog.AllAgents() loops resolve Pi's
// config path, and a developer shell exporting that var (Gentle Shell does)
// would otherwise redirect these tests into the real ~/.pi. Finally, it pins a
// supported Codex runtime version, because the Codex GPT-5.6 check shells out
// to `codex --version` and would otherwise let the host binary decide results.
func TestMain(m *testing.M) {
	testenv.Isolate()
	_ = codex.SetRuntimeVersionCommandForTest("codex-cli 0.144.0", nil)
	agentguidance.SetReviewContractSource(reviewassets.ReviewExecutionContractFor)
	agentguidance.SetInstalledVerifierMethod(installedVerifierMethod)
	os.Exit(m.Run())
}

// Resolve the actual installed reference, not a repository-only source path.
func installedVerifierMethod(t *testing.T, home string, agent model.AgentID) string {
	t.Helper()
	adapter, err := agents.NewAdapter(agent)
	if err != nil {
		t.Fatal(err)
	}
	result, err := skills.Inject(home, adapter, []model.SkillID{model.SkillGoTesting})
	if err != nil {
		t.Fatal(err)
	}
	if !adapter.SupportsSkills() || adapter.SkillsDir(home) == "" {
		if len(result.Files) != 0 {
			t.Fatal("unsupported skills capability wrote files")
		}
		return ""
	}
	path := filepath.Join(adapter.SkillsDir(home), "_shared", "verify-method.md")
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("installed verification method: %v", err)
	}
	want, err := fs.ReadFile(assets.FS, "skills/_shared/verify-method.md")
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("installed method differs from embedded source: %v", err)
	}
	return string(got)
}
