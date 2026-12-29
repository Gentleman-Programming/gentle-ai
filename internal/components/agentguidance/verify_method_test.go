package agentguidance

import (
	"strings"
	"testing"
)

func TestInstalledVerifierMethodHandoff(t *testing.T) {
	for _, agent := range orchestratorRuntimes(t) {
		t.Run(string(agent), func(t *testing.T) {
			home := t.TempDir()
			method := installedVerifierMethod(t, home, agent)
			if method == "" {
				return // Unsupported adapters do not gain a skill installation route.
			}
			for _, capability := range []string{"", "small"} {
				result, err := InjectRoutingWithOptions(home, agent, RoutingOptions{OrchestratorCapability: capability})
				if err != nil {
					t.Fatal(err)
				}
				prompt := deliveredGuidance(t, result.Files[0])
				for _, want := range []string{"_shared/verify-method.md", "change kind", "pastes or references", "returned probes to the writer"} {
					if !strings.Contains(prompt, want) {
						t.Errorf("capability %q lacks handoff %q", capability, want)
					}
				}
			}
			for _, want := range []string{"## Spec-derived probes", "## Evidence by change kind", "## Severity", "stored data stays byte-identical", "baseline copy the parent named", "EVERY spec item", "ready-to-commit regression tests", "every removed or rewritten sentence", "user's exact failing command", "mktemp -d", "No network, no installs", "never delete it yourself"} {
				if !strings.Contains(method, want) {
					t.Errorf("installed method lacks %q", want)
				}
			}
		})
	}
}
