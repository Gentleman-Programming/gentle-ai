//go:build windows

package shellinstaller

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/telemetry"
)

// telemetryStageProfile is the installing user's profile, with every switch clear.
func telemetryStageProfile(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	previous := userWindowsProfileFolder
	userWindowsProfileFolder = func() (string, error) { return home, nil }
	t.Cleanup(func() { userWindowsProfileFolder = previous })
	for _, name := range []string{"DO_NOT_TRACK", "GENTLE_AI_TELEMETRY", "CI", "GITHUB_ACTIONS", "GENTLE_AI_HOME"} {
		t.Setenv(name, "")
	}
	return home
}

func TestUserWindowsStageCarriesTelemetryOptOut(t *testing.T) {
	for _, tc := range []struct {
		name, key, value string
		saved, wantOff   bool
	}{
		{"saved opt-out", "", "", true, true},
		{"DO_NOT_TRACK", "DO_NOT_TRACK", "1", false, true},
		{"GENTLE_AI_TELEMETRY", "GENTLE_AI_TELEMETRY", "0", false, true},
		{"CI alone is not a user choice", "CI", "true", false, false},
		{"telemetry on", "", "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := telemetryStageProfile(t)
			if tc.saved {
				if err := telemetry.SetEnabled(home, false); err != nil {
					t.Fatal(err)
				}
			}
			if tc.key != "" {
				t.Setenv(tc.key, tc.value)
			}
			root := windowsExperienceStage(t)
			if err := userStageTelemetryOptOut(root); err != nil {
				t.Fatal(err)
			}
			staged, err := telemetry.LoadPolicyState(filepath.Join(root, "home"))
			if tc.wantOff && (err != nil || staged.Enabled) {
				t.Fatalf("stage lacks the opt-out: %+v, %v", staged, err)
			}
			if !tc.wantOff && !os.IsNotExist(err) {
				t.Fatalf("telemetry is on but the stage has a state file: %+v, %v", staged, err)
			}
		})
	}
}

func TestWindowsEnvironmentForwardsTelemetryOptOut(t *testing.T) {
	home := telemetryStageProfile(t)
	t.Setenv("GENTLE_AI_HOME", filepath.Join(home, "custom"))
	before, err := userWindowsEnvironment("")
	if err != nil {
		t.Skip(err)
	}
	if err := telemetry.SetEnabled(home, false); err != nil {
		t.Fatal(err)
	}
	got, err := userWindowsEnvironment("")
	if err != nil {
		t.Fatal(err)
	}
	added := slices.DeleteFunc(slices.Clone(got), func(entry string) bool { return slices.Contains(before, entry) })
	if want := []string{"GENTLE_AI_TELEMETRY=0"}; !slices.Equal(added, want) || len(got) != len(before)+1 {
		t.Fatalf("forwarded %q, want only %q added", added, want)
	}
}
