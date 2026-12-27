//go:build linux || darwin

package shellinstaller

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/telemetry"
)

// telemetryStageHome is the installing user's home, with every switch clear.
func telemetryStageHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, name := range []string{"DO_NOT_TRACK", "GENTLE_AI_TELEMETRY", "CI", "GITHUB_ACTIONS", "GENTLE_AI_HOME"} {
		t.Setenv(name, "")
	}
	return home
}

func saveHostTelemetry(t *testing.T, home string, enabled bool) {
	t.Helper()
	if err := telemetry.SetEnabled(home, enabled); err != nil {
		t.Fatal(err)
	}
}

func TestUserInstallStageCarriesTelemetryOptOut(t *testing.T) {
	profile := UserExperience{Persona: "neutral", BackgroundSubagents: "on", GlobalRDD: "on", Context7: "on"}
	for _, tc := range []struct {
		name, key, value string
		saved, wantOff   bool
		profile          *UserExperience
	}{
		{"saved opt-out", "", "", true, true, &profile},
		{"saved opt-out without a profile", "", "", true, true, nil},
		{"DO_NOT_TRACK", "DO_NOT_TRACK", "1", false, true, nil},
		{"GENTLE_AI_TELEMETRY", "GENTLE_AI_TELEMETRY", "0", false, true, nil},
		{"CI alone is not a user choice", "CI", "true", false, false, nil},
		{"telemetry on", "", "", false, false, &profile},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := telemetryStageHome(t)
			if tc.saved {
				saveHostTelemetry(t, home, false)
			}
			if tc.key != "" {
				t.Setenv(tc.key, tc.value)
			}
			root := installStagePath(t)
			if err := userPrepareInstallStage(context.Background(), root, "separate", tc.profile); err != nil {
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

// GENTLE_AI_HOME moves the installing user's state, never the private home's.
func TestUserInstallStageTelemetryOptOutIgnoresHostStateOverride(t *testing.T) {
	home := telemetryStageHome(t)
	t.Setenv("GENTLE_AI_HOME", filepath.Join(home, "custom"))
	saveHostTelemetry(t, home, false)
	root := installStagePath(t)
	if err := userPrepareInstallStage(context.Background(), root, "separate", nil); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GENTLE_AI_HOME", "")
	if staged, err := telemetry.LoadPolicyState(filepath.Join(root, "home")); err != nil || staged.Enabled {
		t.Fatalf("stage lacks the opt-out: %+v, %v", staged, err)
	}
}

// An update carries the previous private home over the fresh stage.
func TestUserInstallUpdateKeepsTargetTelemetryOptOut(t *testing.T) {
	telemetryStageHome(t) // Telemetry is on for the installing user.
	retired, root := userUnixTempRoot(t), installStagePath(t)
	if err := os.Chmod(retired, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(retired, "home"), 0700); err != nil {
		t.Fatal(err)
	}
	saveHostTelemetry(t, filepath.Join(retired, "home"), false)
	if err := userPrepareInstallStage(context.Background(), root, "separate", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := userCarryInstallState(context.Background(), retired, root, os.Stderr, retired); err != nil {
		t.Fatal(err)
	}
	if kept, err := telemetry.Load(filepath.Join(root, "home")); err != nil || kept.Enabled {
		t.Fatalf("update re-enabled telemetry: %+v, %v", kept, err)
	}
}

func TestUserInstallStageFailsWhenTelemetryOptOutCannotBeWritten(t *testing.T) {
	home := telemetryStageHome(t)
	saveHostTelemetry(t, home, false)
	root := installStagePath(t)
	if err := userStageSkeleton(root); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "home", ".gentle-ai"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := userStagePreferences(context.Background(), root, "separate", nil, nil); err == nil {
		t.Fatal("an unwritten opt-out was swallowed")
	}
}

// The delegated unit runs under env -i, so it cannot find the user's state on
// its own: the caller resolves the choice and forwards only the result.
func TestUserServiceIntentEnvironmentForwardsTelemetryOptOut(t *testing.T) {
	for _, tc := range []struct {
		name, variable, value string
		saved                 bool
		want                  []string
	}{
		{"opt-out saved under GENTLE_AI_HOME", "", "", true, []string{"GENTLE_AI_TELEMETRY=0"}},
		{"DO_NOT_TRACK", "DO_NOT_TRACK", "1", false, []string{"GENTLE_AI_TELEMETRY=0"}},
		{"GENTLE_AI_TELEMETRY", "GENTLE_AI_TELEMETRY", "0", false, []string{"GENTLE_AI_TELEMETRY=0"}},
		{"CI alone is not a user choice", "CI", "true", false, nil},
		{"telemetry on", "", "", false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := telemetryStageHome(t)
			t.Setenv("GENTLE_AI_HOME", filepath.Join(home, "custom"))
			before := userServiceIntentEnvironment(home)
			if tc.saved {
				saveHostTelemetry(t, home, false)
			}
			if tc.variable != "" {
				t.Setenv(tc.variable, tc.value)
			}
			got := userServiceIntentEnvironment(home)
			added := slices.DeleteFunc(slices.Clone(got), func(entry string) bool { return slices.Contains(before, entry) })
			if !slices.Equal(added, tc.want) || len(got) != len(before)+len(tc.want) {
				t.Fatalf("forwarded %q, want only %q added", added, tc.want)
			}
		})
	}
}
