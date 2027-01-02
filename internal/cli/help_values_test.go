package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/catalog"
)

// Every value a flag accepts can be read in its help, without looking it up.
func TestHelpListsTheValuesEachFlagAccepts(t *testing.T) {
	var install, sync bytes.Buffer
	PrintInstallHelp(&install)
	PrintSyncHelp(&sync)

	flagHelp := func(help, flag string) string {
		_, rest, found := strings.Cut(help, "\n  "+flag)
		if !found {
			t.Fatalf("help has no %s:\n%s", flag, help)
		}
		text, _, _ := strings.Cut(rest, "\n  --")
		return text
	}
	requireValue := func(text, value string) {
		t.Helper()
		for _, word := range strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune(" ,|\n", r) }) {
			if word == value {
				return
			}
		}
		t.Errorf("help does not list %q:\n%s", value, text)
	}

	for _, agent := range catalog.AllAgents() {
		requireValue(flagHelp(install.String(), "--agent, "), string(agent.ID))
		requireValue(flagHelp(sync.String(), "--agent, "), string(agent.ID))
	}
	for _, component := range catalog.MVPComponents() {
		requireValue(flagHelp(install.String(), "--component, "), string(component.ID))
	}
	for _, preset := range []string{"full-gentleman", "ecosystem-only", "minimal", "custom"} {
		if _, err := normalizePreset(preset); err != nil {
			t.Fatal(err)
		}
		requireValue(flagHelp(install.String(), "--preset "), preset)
	}
	for _, persona := range []string{"gentleman", "neutral", "custom"} {
		if _, _, err := normalizePersona(persona); err != nil {
			t.Fatal(err)
		}
		requireValue(flagHelp(install.String(), "--persona "), persona)
	}
}
