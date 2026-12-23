package tui

import (
	"os"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/gentleman-programming/gentle-ai/v5/internal/telemetry"
)

// A failed save leaves the file in doubt, so returning to the earlier choice
// must still write it.
func TestInstallReviewRestoresOptOutAfterFailedSave(t *testing.T) {
	home := installTelemetryHome(t)
	saveTelemetrySetting(t, home, false)
	path := telemetry.Path(home)
	m := pressInstallKey(openInstallReview(t), telemetryToggleKey)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	m = pressInstallKey(m, tea.KeyMsg{Type: tea.KeyEnter})
	assertViewContains(t, m.View(), "telemetry choice was not saved")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	m = pressInstallKey(m, telemetryToggleKey)
	pressInstallKey(m, tea.KeyMsg{Type: tea.KeyEnter})
	assertTelemetrySetting(t, home, false)
}
