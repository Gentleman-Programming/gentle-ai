package tui

import (
	"context"
	"os"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/gentleman-programming/gentle-ai/v5/internal/cli"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
	"github.com/gentleman-programming/gentle-ai/v5/internal/pipeline"
	"github.com/gentleman-programming/gentle-ai/v5/internal/planner"
	"github.com/gentleman-programming/gentle-ai/v5/internal/shellinstaller"
	"github.com/gentleman-programming/gentle-ai/v5/internal/system"
	"github.com/gentleman-programming/gentle-ai/v5/internal/telemetry"
)

const privacyPolicyURLForTest = "https://github.com/Gentleman-Programming/gentle-ai/blob/main/docs/privacy.md"

func allowTelemetry(t *testing.T) {
	t.Helper()
	for _, name := range []string{"DO_NOT_TRACK", "GENTLE_AI_TELEMETRY", "CI", "GITHUB_ACTIONS", "GENTLE_AI_HOME"} {
		t.Setenv(name, "")
	}
}

func installTelemetryHome(t *testing.T) string {
	t.Helper()
	allowTelemetry(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return home
}

func saveTelemetrySetting(t *testing.T, home string, enabled bool) {
	t.Helper()
	if err := telemetry.SetEnabled(home, enabled); err != nil {
		t.Fatal(err)
	}
}

func assertTelemetrySetting(t *testing.T, home string, enabled bool) {
	t.Helper()
	saved, err := telemetry.Load(home)
	if err != nil || saved.Enabled != enabled {
		t.Fatalf("saved telemetry = %+v, %v; want enabled=%v", saved, err, enabled)
	}
}

func assertNoTelemetryState(t *testing.T, home string) {
	t.Helper()
	if _, err := os.Lstat(telemetry.Path(home)); !os.IsNotExist(err) {
		t.Fatalf("telemetry state was written: %v", err)
	}
}

// openInstallReview reaches Review and Confirm from the RDD choice, the only
// screen that opens it.
func openInstallReview(t *testing.T) Model {
	t.Helper()
	m := NewModel(system.DetectionResult{}, "dev")
	m.Screen = ScreenInstallReviewMode
	m.Selection.Agents = []model.AgentID{model.AgentClaudeCode}
	m.DependencyPlan.Agents = m.Selection.Agents
	m = pressInstallKey(m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.Screen != ScreenReview {
		t.Fatalf("screen = %v, want Review", m.Screen)
	}
	return m
}

func pressInstallKey(m Model, key tea.KeyMsg) Model {
	next, _ := m.Update(key)
	return next.(Model)
}

var telemetryToggleKey = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'t'}}

func TestInstallReviewSavesTelemetryChoiceBeforeInstalling(t *testing.T) {
	home := installTelemetryHome(t)
	m := openInstallReview(t)
	assertViewContains(t, m.View(), "Anonymous telemetry", "On", privacyPolicyURLForTest, "t: turn telemetry off")
	m = pressInstallKey(m, telemetryToggleKey)
	assertViewContains(t, m.View(), "Off", "t: turn telemetry on")
	assertNoTelemetryState(t, home) // Nothing is saved before Install.

	ran := false
	m.ExecuteFn = func(model.Selection, planner.ResolvedPlan, system.DetectionResult, model.OpenCodeBackgroundIntent, model.OpenCodeBackgroundIntent, model.PiBackgroundIntent, model.PiBackgroundIntent, pipeline.ProgressFunc) pipeline.ExecutionResult {
		ran = true
		assertTelemetrySetting(t, home, false)
		return pipeline.ExecutionResult{}
	}
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if next.(Model).Screen != ScreenInstalling || cmd == nil {
		t.Fatalf("install did not start: %v", next.(Model).Screen)
	}
	assertTelemetrySetting(t, home, false)
	cmd().(tea.BatchMsg)[0]()
	if !ran {
		t.Fatal("install step did not run")
	}
}

func TestInstallReviewTelemetryStartsFromSavedOptOut(t *testing.T) {
	home := installTelemetryHome(t)
	saveTelemetrySetting(t, home, false)
	m := openInstallReview(t)
	assertViewContains(t, m.View(), "Off", "t: turn telemetry on")
	started := pressInstallKey(m, tea.KeyMsg{Type: tea.KeyEnter})
	if started.Screen != ScreenInstalling {
		t.Fatalf("install did not start: %v", started.Screen)
	}
	assertTelemetrySetting(t, home, false) // Installing never re-enables it.

	started = pressInstallKey(pressInstallKey(m, telemetryToggleKey), tea.KeyMsg{Type: tea.KeyEnter})
	if started.Screen != ScreenInstalling {
		t.Fatalf("install did not start: %v", started.Screen)
	}
	assertTelemetrySetting(t, home, true) // The user turned it back on.
}

func TestInstallReviewUntouchedTelemetryWritesNothing(t *testing.T) {
	home := installTelemetryHome(t)
	if m := pressInstallKey(openInstallReview(t), tea.KeyMsg{Type: tea.KeyEnter}); m.Screen != ScreenInstalling {
		t.Fatalf("install did not start: %v", m.Screen)
	}
	assertNoTelemetryState(t, home)
}

func TestInstallReviewCancelDiscardsTelemetryChoice(t *testing.T) {
	home := installTelemetryHome(t)
	m := pressInstallKey(openInstallReview(t), telemetryToggleKey)
	m = pressInstallKey(m, tea.KeyMsg{Type: tea.KeyEsc})
	assertNoTelemetryState(t, home)
	m = pressInstallKey(m, tea.KeyMsg{Type: tea.KeyEnter})
	assertViewContains(t, m.View(), "t: turn telemetry off") // Back to the saved setting.
}

func TestInstallReviewShowsEnvironmentKillSwitchWithoutToggle(t *testing.T) {
	for name, value := range map[string]string{"DO_NOT_TRACK": "1", "GENTLE_AI_TELEMETRY": "0", "CI": "true"} {
		t.Run(name, func(t *testing.T) {
			home := installTelemetryHome(t)
			t.Setenv(name, value)
			m := openInstallReview(t)
			for range 2 { // The toggle key has no effect either.
				assertViewContains(t, m.View(), "Anonymous telemetry", "Off (set by "+name+")", privacyPolicyURLForTest)
				assertViewOmits(t, m.View(), "turn telemetry")
				m = pressInstallKey(m, telemetryToggleKey)
			}
			if m = pressInstallKey(m, tea.KeyMsg{Type: tea.KeyEnter}); m.Screen != ScreenInstalling {
				t.Fatalf("install did not start: %v", m.Screen)
			}
			assertNoTelemetryState(t, home)
		})
	}
}

func TestInstallReviewReportsUnsavedTelemetryOptOut(t *testing.T) {
	home := installTelemetryHome(t)
	m := pressInstallKey(openInstallReview(t), telemetryToggleKey)
	if err := os.MkdirAll(telemetry.Path(home), 0o755); err != nil {
		t.Fatal(err)
	}
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	m = next.(Model)
	if m.Screen != ScreenReview || cmd != nil {
		t.Fatalf("install started without the saved opt-out: %v", m.Screen)
	}
	assertViewContains(t, m.View(), "telemetry choice was not saved; nothing was installed")
}

func openTelemetryPlan(t *testing.T) (Model, shellinstaller.UserInstallRequest, string) {
	t.Helper()
	allowTelemetry(t)
	t.Setenv(shellinstaller.RootRiskEnv, shellinstaller.RootRiskBinding) // The root gate has its own tests.
	t.Setenv("USERPROFILE", t.TempDir())                                 // The Windows home; the plan sets HOME.
	m, request := openInstallationPlan(t)
	return m, request, homeDir()
}

func TestShellPlanSavesTelemetryChoiceBeforeInstalling(t *testing.T) {
	m, _, home := openTelemetryPlan(t)
	assertViewContains(t, m.View(), "Anonymous telemetry", "On", privacyPolicyURLForTest, "t: turn telemetry off", "Enter: install")
	m = pressInstallKey(m, telemetryToggleKey)
	assertViewContains(t, m.View(), "Off", "t: turn telemetry on")
	for _, key := range []tea.KeyType{tea.KeyEsc, tea.KeyCtrlC} {
		pressInstallKey(m, tea.KeyMsg{Type: key})
		assertNoTelemetryState(t, home) // Cancelling saves nothing.
	}
	enabledAtRun := make(chan bool, 1)
	m = m.WithShellInstallRunner(func(context.Context, shellinstaller.UserInstallRequest, func(shellinstaller.UserInstallProgress)) error {
		saved, err := telemetry.Load(home)
		enabledAtRun <- err != nil || saved.Enabled
		return nil
	})
	if m = pressInstallKey(m, tea.KeyMsg{Type: tea.KeyEnter}); m.shellInstallRun == nil {
		t.Fatal("install did not start")
	}
	if <-enabledAtRun {
		t.Fatal("the opt-out was not saved before the shell install ran")
	}
}

func TestShellPlanReportsUnsavedTelemetryOptOut(t *testing.T) {
	m, _, home := openTelemetryPlan(t)
	m = pressInstallKey(m, telemetryToggleKey)
	if err := os.MkdirAll(telemetry.Path(home), 0o755); err != nil {
		t.Fatal(err)
	}
	m = pressInstallKey(m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.shellInstallRun != nil || m.ShellInstallSelection().Confirmed {
		t.Fatal("shell install started without the saved opt-out")
	}
	assertViewContains(t, m.View(), "Installation plan", "telemetry choice was not saved; nothing was installed")
	m.Height = 9 // A short terminal drops steps, never the reason or the controls.
	assertViewContains(t, m.View(), "Installation plan", privacyPolicyURLForTest, "telemetry choice was not saved; nothing was installed", "Enter: install")
	if rows := strings.Count(m.View(), "\n") + 1; rows > m.Height {
		t.Fatalf("plan uses %d rows, want at most %d", rows, m.Height)
	}
}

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

// The older destination form confirms on its own Ready screen.
func TestShellReadyShowsAndSavesTelemetryChoice(t *testing.T) {
	m, request, home := openTelemetryPlan(t)
	m.shellPlan, m.shellInstallModel = nil, cli.NewShellInstallModelWithRequest(nil, request)
	m = pressInstallKey(m, tea.KeyMsg{Type: tea.KeyEnter})
	assertViewContains(t, m.View(), "Ready", "Anonymous telemetry", privacyPolicyURLForTest, "t: turn telemetry off")
	m = pressInstallKey(m, telemetryToggleKey)
	// Going back to edit and reviewing again keeps the pending choice.
	m = pressInstallKey(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	m = pressInstallKey(m, tea.KeyMsg{Type: tea.KeyEnter})
	assertViewContains(t, m.View(), "Ready", "t: turn telemetry on")
	assertNoTelemetryState(t, home)
	if m = pressInstallKey(m, tea.KeyMsg{Type: tea.KeyEnter}); !m.ShellInstallSelection().Confirmed {
		t.Fatal("Ready did not confirm")
	}
	assertTelemetrySetting(t, home, false)
}
