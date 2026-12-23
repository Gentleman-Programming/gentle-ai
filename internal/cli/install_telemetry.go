package cli

import (
	"fmt"
	"os"

	"github.com/gentleman-programming/gentle-ai/v5/internal/telemetry"
)

// InstallTelemetry is the telemetry choice an interactive install shows where
// the user confirms. It starts from the saved setting and writes nothing until
// Save. A nil choice shows and saves nothing.
type InstallTelemetry struct {
	enabled bool
	saved   bool
	// unsure is set by a failed save, which may still have changed the file.
	unsure bool
	// envSource is the environment switch that already disables telemetry;
	// while one is set, the choice cannot be changed here.
	envSource telemetry.Source
	err       error
}

// LoadInstallTelemetry reads the current effective setting.
func LoadInstallTelemetry() *InstallTelemetry {
	if env := telemetry.Decide(os.Getenv, telemetry.State{Enabled: true}); !env.Enabled {
		return &InstallTelemetry{envSource: env.Source}
	}
	_, enabled := telemetryEnabledHomeDir()
	return &InstallTelemetry{enabled: enabled, saved: enabled}
}

// Toggle returns the opposite, still unsaved, choice.
func (t *InstallTelemetry) Toggle() *InstallTelemetry {
	if t == nil || t.envSource != "" {
		return t
	}
	return &InstallTelemetry{enabled: !t.enabled, saved: t.saved, unsure: t.unsure}
}

// Save persists a changed choice, or any choice after a failed save. On false the install must not start: the
// returned choice shows why.
func (t *InstallTelemetry) Save() (*InstallTelemetry, bool) {
	if t == nil || t.enabled == t.saved && !t.unsure {
		return t, true
	}
	home, err := osUserHomeDir()
	if err == nil {
		err = telemetry.SetEnabled(home, t.enabled)
	}
	if err != nil {
		return &InstallTelemetry{enabled: t.enabled, saved: t.saved, unsure: true, err: err}, false
	}
	return &InstallTelemetry{enabled: t.enabled, saved: t.enabled}, true
}

// Lines renders the choice. The policy URL has its own line so that it fits
// an 80-column terminal.
func (t *InstallTelemetry) Lines() []string {
	if t == nil {
		return nil
	}
	status := "On  (t: turn telemetry off)"
	if t.envSource != "" {
		status = fmt.Sprintf("Off (set by %s)", t.envSource)
	} else if !t.enabled {
		status = "Off  (t: turn telemetry on)"
	}
	lines := []string{"Anonymous telemetry: " + status, "Privacy policy:", "  " + telemetry.PrivacyPolicyURL}
	if t.err != nil {
		lines = append(lines, "Error: telemetry choice was not saved; nothing was installed: "+t.err.Error())
	}
	return lines
}
