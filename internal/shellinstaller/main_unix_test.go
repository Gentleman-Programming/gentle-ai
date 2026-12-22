//go:build !windows

package shellinstaller

import (
	"os"
	"testing"
)

// TestMain drops the caller's desktop-host marker: every launch path forwards
// it verbatim, so a suite started from inside Gentle Shell would otherwise see
// it in the exact environments these tests compare. Tests that need the marker
// set it themselves.
func TestMain(m *testing.M) {
	_ = os.Unsetenv("GENTLE_SHELL_INTERACTIVE_HOST")
	os.Exit(m.Run())
}
