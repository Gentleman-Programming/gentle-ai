package reviewassets_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/agents"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/reviewassets"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
	"github.com/gentleman-programming/gentle-ai/v5/internal/reviewerprovider"
)

// issue #6437: the Claude refuter is tool-less by design (tools: [], and
// RefuterProbeIsolated keeps Claude no-probe), so its shipped body must not
// demand that it inspect the target itself. It must decide from the supplied
// evidence, in the same words the provider's no-probe instruction uses.
func TestInstalledClaudeRefuterBodyDecidesFromSuppliedEvidence(t *testing.T) {
	const decide = "decide every claim from the supplied evidence"
	if !strings.Contains(reviewerprovider.RefuterProbeInstruction(model.AgentClaudeCode), decide) {
		t.Fatalf("provider no-probe instruction no longer says %q; realign the refuter asset with it", decide)
	}
	adapter, err := agents.NewAdapter(model.AgentClaudeCode)
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	if _, err := reviewassets.InstallNativeAgents(home, adapter, reviewassets.InstallOptions{}); err != nil {
		t.Fatalf("install Claude agent definitions: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(adapter.SubAgentsDir(home), "review-refuter.md"))
	if err != nil {
		t.Fatal(err)
	}
	body := string(data)
	if strings.Contains(body, "Attack each claim using concrete counter-evidence from the immutable target.") {
		t.Error("installed review-refuter.md demands inspection of the target from a tool-less agent")
	}
	if !strings.Contains(body, decide) {
		t.Errorf("installed review-refuter.md does not tell a tool-less refuter to %s", decide)
	}
}
