package cli

import (
	"os"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/gentleman-programming/gentle-ai/v5/internal/shellinstaller"
	"github.com/gentleman-programming/gentle-ai/v5/internal/telemetry"
)

func pressShellInstallKey(m tea.Model, key rune) (shellInstallModel, tea.Cmd) {
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{key}})
	return next.(shellInstallModel), cmd
}

// shellInstallReview is the selector on its review screen, as Enter leaves it.
func shellInstallReview(t *testing.T) (shellInstallModel, string) {
	t.Helper()
	home, _ := telemetryInstallHome(t)
	t.Setenv(shellinstaller.RootRiskEnv, shellinstaller.RootRiskBinding) // The root gate has its own tests.
	m := newShellInstallSelectionModel(func() {})
	m.review, m.telemetry = true, LoadInstallTelemetry()
	return m, home
}

func TestShellInstallReviewShowsAndSavesTelemetryChoice(t *testing.T) {
	m, home := shellInstallReview(t)
	for _, want := range []string{"Anonymous telemetry: On", privacyPolicyURLForTest, "t: turn telemetry off"} {
		if !strings.Contains(m.View(), want) {
			t.Fatalf("review omits %q:\n%s", want, m.View())
		}
	}
	m, cmd := pressShellInstallKey(m, 't')
	if cmd != nil || !m.review || m.confirmed || !strings.Contains(m.View(), "Anonymous telemetry: Off") {
		t.Fatalf("toggle left the review or did not apply:\n%s", m.View())
	}
	if _, err := os.Lstat(telemetry.Path(home)); !os.IsNotExist(err) {
		t.Fatalf("toggle saved before confirmation: %v", err)
	}
	m, cmd = pressShellInstallKey(m, 'y')
	saved, err := telemetry.Load(home)
	if cmd == nil || !m.confirmed || err != nil || saved.Enabled {
		t.Fatalf("confirmation did not save the opt-out: confirmed=%v %+v, %v", m.confirmed, saved, err)
	}
}

func TestShellInstallReviewStopsWhenTelemetryChoiceIsNotSaved(t *testing.T) {
	m, home := shellInstallReview(t)
	m, _ = pressShellInstallKey(m, 't')
	if err := os.MkdirAll(telemetry.Path(home), 0o755); err != nil {
		t.Fatal(err)
	}
	m, cmd := pressShellInstallKey(m, 'y')
	if cmd != nil || m.confirmed || !m.review || !strings.Contains(m.View(), "telemetry choice was not saved; nothing was installed") {
		t.Fatalf("install continued without the opt-out:\n%s", m.View())
	}
}
