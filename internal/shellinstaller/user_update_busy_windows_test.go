package shellinstaller

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestUpdateBusyBeforeReplacement(t *testing.T) {
	root := userWindowsLaunchFixture(t)
	t.Setenv("GENTLE_AI_RECONFIGURE_TARGET", root)
	userWindowsFakeLockHolders(t, nil, nil)
	userWindowsFakeOwnProcesses(t, []userWindowsLockHolder{{PID: 42, Name: "node.exe"}}, nil)
	_, _, err := userWindowsChannelOverlay(context.Background(), UserInstallRequest{Destination: root, Channel: "main"})
	if err == nil || !strings.Contains(err.Error(), "node.exe (PID 42)") {
		t.Errorf("overlay did not stop before provision verification: %v", err)
	}
	if _, _, err := userWindowsRetireReplacement(root, time.Now()); err == nil || !strings.Contains(err.Error(), "node.exe (PID 42)") {
		t.Errorf("retire did not refuse the running installation: %v", err)
	}
	if err := userWindowsVerifyLaunch(context.Background(), root); err != nil {
		t.Fatalf("original launch no longer intact: %v", err)
	}
}

func TestUpdatePreflightUnrelatedFileHolder(t *testing.T) {
	root := userWindowsLaunchFixture(t)
	userWindowsFakeLockHolders(t, []userWindowsLockHolder{{PID: 123, Name: "node.exe"}}, nil)
	active, err := UserUpdatePreflight(root)
	if active || err == nil || !strings.Contains(err.Error(), "node.exe (PID 123)") {
		t.Fatalf("unrelated Node holding a file: active=%v err=%v", active, err)
	}
}

func TestUpdateRelaunchVerifiedDestination(t *testing.T) {
	root := userWindowsLaunchFixture(t)
	image := filepath.Join(root, "supervisor.exe")
	start := userWindowsReopenProcess
	t.Cleanup(func() { userWindowsReopenProcess = start })
	refused := errors.New("fixture console unavailable")
	calls := 0
	userWindowsReopenProcess = func(app, line *uint16, _, _ *windows.SecurityAttributes, inherit bool, flags uint32, _, _ *uint16, startup *windows.StartupInfo, _ *windows.ProcessInformation) error {
		calls++
		args, err := windows.DecomposeCommandLine(windows.UTF16PtrToString(line))
		if err != nil || windows.UTF16PtrToString(app) != image || !slices.Equal(args, []string{image, "shell", "launch", root, "gentle-shell"}) || inherit || flags != windows.CREATE_NEW_CONSOLE || startup.Flags != 0 {
			t.Fatalf("unexpected launch %q, flags %x, inherited handles %v: %v", args, flags, inherit, err)
		}
		return refused
	}
	if err := ReopenUserShell(root); !errors.Is(err, refused) || calls != 1 {
		t.Fatalf("verified launch: calls=%d err=%v", calls, err)
	}
	userWindowsLaunchFixtureFile(t, root, "supervisor.exe", []byte("changed"))
	if err := ReopenUserShell(root); err == nil || calls != 1 {
		t.Fatalf("changed supervisor not refused: calls=%d err=%v", calls, err)
	}
}

func TestUpdateBusyWorkingDirectory(t *testing.T) {
	root := userWindowsLaunchFixture(t)
	userWindowsFakeLockHolders(t, nil, nil)
	t.Chdir(root)
	if _, _, err := userWindowsRetireReplacement(root, time.Now()); err == nil || !strings.Contains(err.Error(), "before updating") {
		t.Fatalf("cwd-only lock was not caught before rename: %v", err)
	}
	if err := os.Chdir(".."); err != nil {
		t.Fatal(err)
	}
	if _, _, err := userWindowsRetireReplacement(root, time.Now()); err != nil {
		t.Fatalf("released directory still busy: %v", err)
	}
}
