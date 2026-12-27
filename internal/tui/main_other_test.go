//go:build !windows

package tui

import (
	"os"
	"testing"
)

// TestMain gives the suite an empty home: the confirm screens read the saved
// telemetry choice and save a changed one.
func TestMain(m *testing.M) {
	_ = os.Unsetenv("GENTLE_AI_HOME")
	home, err := os.MkdirTemp("", "gentle-ai-tui-home-")
	if err != nil {
		panic(err)
	}
	if err := os.Setenv("HOME", home); err != nil {
		panic(err)
	}
	code := m.Run()
	_ = os.RemoveAll(home)
	os.Exit(code)
}
