//go:build !windows

package shellinstaller

import (
	"os"
	"path/filepath"
	"testing"
)

// TestMain drops the caller's desktop-host marker: every launch path forwards
// it verbatim, so a suite started from inside Gentle Shell would otherwise see
// it in the exact environments these tests compare. Tests that need the marker
// set it themselves. Staging reads the installing user's telemetry choice, so
// the suite runs with an empty home and no switches.
func TestMain(m *testing.M) {
	for _, name := range []string{"GENTLE_SHELL_INTERACTIVE_HOST", "DO_NOT_TRACK", "GENTLE_AI_TELEMETRY", "GENTLE_AI_HOME"} {
		_ = os.Unsetenv(name)
	}
	if os.Getenv("GENTLE_PRIVATE_GUEST") == "approved" {
		os.Exit(m.Run()) // The guest brings its own empty home and checks it.
	}
	home, err := os.MkdirTemp("", "gentle-ai-shellinstaller-home-")
	if err != nil {
		panic(err)
	}
	// Physical checks refuse the macOS /var alias of the temp folder.
	if home, err = filepath.EvalSymlinks(home); err != nil {
		panic(err)
	}
	if err := os.Setenv("HOME", home); err != nil {
		panic(err)
	}
	code := m.Run()
	_ = os.RemoveAll(home)
	os.Exit(code)
}
