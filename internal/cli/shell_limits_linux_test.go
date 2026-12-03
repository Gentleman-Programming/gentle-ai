package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/shellinstaller"
)

func TestShellLimitsLinuxSwapAndTaskFloor(t *testing.T) {
	home := shellLimitsHome(t)
	var out bytes.Buffer
	if err := RunShell([]string{"limits", "--swap", "8G"}, &out); err != nil {
		t.Fatalf("set swap: %v", err)
	}
	got, err := shellinstaller.LoadUserUnitLimits(home)
	if err != nil || got.SwapMaxBytes != 8<<30 || !strings.Contains(out.String(), "  swap     8G\n") {
		t.Fatalf("swap not saved: %+v %v\n%s", got, err, out.String())
	}
	// Below 512 the managed runtime cannot fork inside the unit (#5815).
	shellLimitsRefused(t, home, [][]string{{"limits", "--tasks", "64"}, {"limits", "--tasks", "511"}})
}
