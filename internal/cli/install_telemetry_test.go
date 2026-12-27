package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/pipeline"
	"github.com/gentleman-programming/gentle-ai/v5/internal/system"
	"github.com/gentleman-programming/gentle-ai/v5/internal/telemetry"
)

const privacyPolicyURLForTest = "https://github.com/Gentleman-Programming/gentle-ai/blob/main/docs/privacy.md"

// runTelemetryInstall runs a real install of one harmless component in an
// isolated home with telemetry allowed, and returns its stderr.
func runTelemetryInstall(t *testing.T, args ...string) (string, error) {
	t.Helper()
	restoreCommand, restoreLookPath := runCommand, cmdLookPath
	t.Cleanup(func() { runCommand, cmdLookPath = restoreCommand, restoreLookPath })
	runCommand = func(string, ...string) error { return nil }
	cmdLookPath = missingBinaryLookPath

	capture, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	defer capture.Close()
	stderr := os.Stderr
	os.Stderr = capture
	defer func() { os.Stderr = stderr }()
	_, installErr := RunInstall(append([]string{"--agent", "opencode", "--component", "permissions"}, args...), system.DetectionResult{})
	output, err := os.ReadFile(capture.Name())
	if err != nil {
		t.Fatal(err)
	}
	return string(output), installErr
}

func telemetryInstallHome(t *testing.T) (string, *telemetry.RecordingSpawner) {
	t.Helper()
	home := telemetryTestHome(t)
	enableTelemetryForTest(t)
	spawner := telemetry.NewRecordingSpawner()
	previous := telemetry.DefaultSpawn
	telemetry.DefaultSpawn = spawner.Spawn
	t.Cleanup(func() { telemetry.DefaultSpawn = previous })
	return home, spawner
}

func TestInstallNoTelemetrySavesOptOutBeforeAnyStep(t *testing.T) {
	home, spawner := telemetryInstallHome(t)
	// An enrolled install would send on this run.
	if err := telemetry.Update(home, func(s *telemetry.State) { s.NoticeShown = true }); err != nil {
		t.Fatal(err)
	}
	previousPlan := installStagePlan
	t.Cleanup(func() { installStagePlan = previousPlan })
	savedFirst := false
	installStagePlan = func(runtime *installRuntime) pipeline.StagePlan {
		saved, err := telemetry.Load(home)
		savedFirst = err == nil && !saved.Enabled
		return previousPlan(runtime)
	}

	stderr, err := runTelemetryInstall(t, "--no-telemetry")
	if err != nil {
		t.Fatal(err)
	}
	if !savedFirst {
		t.Fatal("the opt-out was not saved before the install steps")
	}
	saved, err := telemetry.Load(home)
	if err != nil || saved.Enabled {
		t.Fatalf("opt-out was not persisted: %+v, %v", saved, err)
	}
	if strings.Contains(stderr, "anonymous usage metrics") || len(spawner.Calls()) != 0 {
		t.Fatalf("opted-out install showed the notice or sent telemetry (%d sends):\n%s", len(spawner.Calls()), stderr)
	}
}

func TestInstallNoTelemetryDryRunWritesNothing(t *testing.T) {
	home, _ := telemetryInstallHome(t)
	if _, err := runTelemetryInstall(t, "--no-telemetry", "--dry-run"); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(home); err != nil || len(entries) != 0 {
		t.Fatalf("dry run wrote to the home directory: %v, %v", entries, err)
	}
}

func TestInstallNoTelemetryStopsWhenOptOutCannotBeSaved(t *testing.T) {
	home, _ := telemetryInstallHome(t)
	if err := os.MkdirAll(telemetry.Path(home), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := runTelemetryInstall(t, "--no-telemetry")
	if err == nil || !strings.Contains(err.Error(), "save telemetry opt-out") {
		t.Fatalf("install did not report the unsaved opt-out: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".config")); !os.IsNotExist(err) {
		t.Fatalf("install continued without the opt-out: %v", err)
	}
}

func TestInstallWithoutNoTelemetryKeepsPreviousBehavior(t *testing.T) {
	t.Run("fresh install is enrolled with the notice", func(t *testing.T) {
		home, spawner := telemetryInstallHome(t)
		stderr, err := runTelemetryInstall(t)
		if err != nil {
			t.Fatal(err)
		}
		saved, err := telemetry.Load(home)
		if err != nil || !saved.Enabled || !saved.NoticeShown || len(spawner.Calls()) != 0 || strings.Count(stderr, telemetry.NoticeLine) != 1 {
			t.Fatalf("enrollment changed: %+v, sends %d, %v\n%s", saved, len(spawner.Calls()), err, stderr)
		}
	})
	t.Run("saved opt-out is untouched", func(t *testing.T) {
		home, spawner := telemetryInstallHome(t)
		if err := RunTelemetry([]string{"disable"}, &bytes.Buffer{}); err != nil {
			t.Fatal(err)
		}
		before, err := os.ReadFile(telemetry.Path(home))
		if err != nil {
			t.Fatal(err)
		}
		stderr, err := runTelemetryInstall(t)
		if err != nil {
			t.Fatal(err)
		}
		after, err := os.ReadFile(telemetry.Path(home))
		if err != nil || !bytes.Equal(before, after) || len(spawner.Calls()) != 0 || strings.Contains(stderr, telemetry.NoticeLine) {
			t.Fatalf("saved opt-out changed: %s -> %s, %v", before, after, err)
		}
	})
}

func TestInstallHelpDocumentsNoTelemetry(t *testing.T) {
	var help bytes.Buffer
	PrintInstallHelp(&help)
	for _, want := range []string{"--no-telemetry", privacyPolicyURLForTest} {
		if !strings.Contains(help.String(), want) {
			t.Fatalf("install help omits %q", want)
		}
	}
}
