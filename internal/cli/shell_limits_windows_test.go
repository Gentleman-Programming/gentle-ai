package cli

import (
	"bytes"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/shellinstaller"
)

// The Windows Job Object limits committed memory, so there is no swap budget
// to set; --swap fails with a named continuation and saves nothing (#6150).
func TestShellLimitsWindowsRefusesSwap(t *testing.T) {
	home := shellLimitsHome(t)
	shellLimitsRefused(t, home, [][]string{{"limits", "--swap", "8G"}, {"limits", "--swap", "0"}, {"limits", "--memory", "4G", "--swap", "0"}})
	err := RunShell([]string{"limits", "--swap", "8G"}, &bytes.Buffer{})
	if want := "--swap is not available on Windows: the session job limits committed memory and has no separate swap budget; run gentle-ai shell limits --memory SIZE instead"; err == nil || err.Error() != want {
		t.Fatalf("--swap error = %v, want %q", err, want)
	}
}

func TestShellLimitsWindowsProcessFloor(t *testing.T) {
	home := shellLimitsHome(t)
	var out bytes.Buffer
	if err := RunShell([]string{"limits", "--tasks", "64"}, &out); err != nil {
		t.Fatalf("64 processes refused on Windows: %v", err)
	}
	if got, err := shellinstaller.LoadUserUnitLimits(home); err != nil || got.TasksMax != 64 {
		t.Fatalf("saved %+v (%v)", got, err)
	}
	err := RunShell([]string{"limits", "--tasks", "63"}, &bytes.Buffer{})
	if want := "tasks must be between 64 and 65536, got 63"; err == nil || err.Error() != want {
		t.Fatalf("--tasks 63 error = %v, want %q", err, want)
	}
}
