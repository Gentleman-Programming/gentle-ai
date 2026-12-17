//go:build (linux && amd64) || (darwin && arm64)

package shellinstaller

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestUnixUpdateBusyFixture(t *testing.T) {
	if os.Getenv("GENTLE_BUSY_FIXTURE") != "1" {
		return
	}
	if _, err := io.WriteString(os.Stdout, "x"); err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
		t.Fatal(err)
	}
}

// A copy, not a symlink to the test binary: the executable belongs to
// this target. Closing stdin ends the fixture without signaling it.
func unixBusyProcess(t *testing.T, path string) int {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(path, "-test.run=^TestUnixUpdateBusyFixture$")
	cmd.Env = []string{"GENTLE_BUSY_FIXTURE=1"}
	cmd.Stderr = os.Stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		in.Close()
		if err := cmd.Wait(); err != nil {
			t.Error(err)
		}
	})
	var ready [1]byte
	if _, err := io.ReadFull(out, ready[:]); err != nil || ready[0] != 'x' {
		t.Fatalf("fixture not ready: %v", err)
	}
	return cmd.Process.Pid
}

func TestUnixUpdateBusyProcesses(t *testing.T) {
	roles := []string{"supervisor", "runtime/node/bin/node"}
	if runtime.GOOS == "linux" {
		roles = append(roles, "pnpm/store/bin/node")
	}
	for _, role := range roles {
		t.Run(role, func(t *testing.T) {
			root := filepath.Join(userUnixTempRoot(t), "shell")
			writeInstallFixture(t, root, userManifest{})
			other := unixBusyProcess(t, filepath.Join(root+"-other", role))
			if strings.HasPrefix(role, "pnpm/") {
				bin := filepath.Join(root, "pnpm/bin")
				if err := os.MkdirAll(bin, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink("../store/bin/node", filepath.Join(bin, "node")); err != nil {
					t.Fatal(err)
				}
			}
			t.Run("active", func(t *testing.T) {
				pid := unixBusyProcess(t, filepath.Join(root, role))
				active, err := UserUpdatePreflight(root)
				want := fmt.Sprintf("%s (PID %d)", filepath.Base(role), pid)
				if !active || err == nil || !strings.Contains(err.Error(), "exit Gentle Shell") ||
					!strings.Contains(err.Error(), want) || strings.Contains(err.Error(), fmt.Sprintf("(PID %d)", other)) {
					t.Errorf("active=%v refusal=%v", active, err)
				}
			})
			if active, err := UserUpdatePreflight(root); active || err != nil {
				t.Fatalf("only another target is running: active=%v err=%v", active, err)
			}
		})
	}
}

func TestUnixUpdateBusyLockRecheck(t *testing.T) {
	root := userUnixTempRoot(t)
	t.Run("launching", func(t *testing.T) {
		unixBusyLock(t, root, unix.LOCK_SH)
		if active, err := UserUpdatePreflight(root); !active || err == nil {
			t.Fatalf("session lock ignored: active=%v err=%v", active, err)
		}
	})
	if active, err := UserUpdatePreflight(root); active || err != nil {
		t.Fatalf("released launch: active=%v err=%v", active, err)
	}
}

func TestUnixUpdateBusyLateSession(t *testing.T) {
	for _, action := range []string{"replace", "overlay"} {
		t.Run(action, func(t *testing.T) {
			root := filepath.Join(userUnixTempRoot(t), "shell")
			writeInstallFixture(t, root, userManifest{})
			t.Setenv("GENTLE_AI_RECONFIGURE_TARGET", root)
			if active, err := UserUpdatePreflight(root); active || err != nil {
				t.Fatalf("initial check: active=%v err=%v", active, err)
			}
			unixBusyLock(t, root, unix.LOCK_EX)
			// The older supervisor does not participate in session locks.
			unixBusyProcess(t, filepath.Join(root, "supervisor"))
			before, err := userTreeStamp(root)
			if err != nil {
				t.Fatal(err)
			}
			if action == "replace" {
				var backup string
				var replaced bool
				backup, replaced, err = userBeginShellReplacement(root)
				if backup != "" || replaced {
					t.Errorf("retired active installation: %q", backup)
				}
			} else {
				var verifies, snapshots int
				var actions []string
				userUnixOverlaySeams(t, nil, &verifies, &actions, &snapshots)
				_, _, err = userUnixChannelOverlay(context.Background(), userUnixOverlayRequest(root, "main-preview"))
				if verifies != 1 || snapshots != 0 || len(actions) != 0 {
					t.Errorf("verifies=%d snapshots=%d actions=%v", verifies, snapshots, actions)
				}
			}
			if err == nil || !strings.Contains(err.Error(), "exit Gentle Shell") {
				t.Errorf("late session not refused: %v", err)
			}
			if after, err := userTreeStamp(root); err != nil || before != after {
				t.Fatalf("active installation changed: %v", err)
			}
		})
	}
}

func TestUnixUpdateBusyDuringOverlayAcquire(t *testing.T) {
	t.Setenv("TMPDIR", userUnixTempRoot(t))
	root, _ := userUnixOverlayFixture(t)
	t.Setenv("GENTLE_AI_RECONFIGURE_TARGET", root)
	unixBusyLock(t, root, unix.LOCK_EX)
	artifact := userUnixOverlayMainArtifact(t, strings.Repeat("a", 40))
	var verifies, snapshots int
	verify, download := userUnixOverlayVerify, userUnixOverlayDownload
	t.Cleanup(func() { userUnixOverlayVerify, userUnixOverlayDownload = verify, download })
	userUnixOverlayVerify = func(context.Context, string, userManifest) error {
		verifies++
		return nil
	}
	var before string
	userUnixOverlayDownload = func(context.Context) (userSnapshotArtifact, []byte, error) {
		snapshots++
		unixBusyProcess(t, filepath.Join(root, "supervisor"))
		var err error
		before, err = userTreeStamp(root)
		if err != nil {
			t.Fatal(err)
		}
		return artifact, nil, nil
	}
	_, _, err := userUnixChannelOverlay(context.Background(), userUnixOverlayRequest(root, "main-preview"))
	if err == nil || !strings.Contains(err.Error(), "exit Gentle Shell") || verifies != 1 || snapshots != 1 {
		t.Errorf("session during acquisition: verifies=%d snapshots=%d err=%v", verifies, snapshots, err)
	}
	if after, err := userTreeStamp(root); err != nil || before != after {
		t.Fatalf("active installation changed: %v", err)
	}
}

func TestUnixUpdateBusyBeforeActivation(t *testing.T) {
	t.Setenv("TMPDIR", userUnixTempRoot(t))
	root, _ := userUnixOverlayFixture(t)
	t.Setenv("GENTLE_AI_RECONFIGURE_TARGET", root)
	artifact := userUnixOverlayMainArtifact(t, strings.Repeat("a", 40))
	var verifies, snapshots int
	var actions []string
	userUnixOverlaySeams(t, &artifact, &verifies, &actions, &snapshots)
	userUnixOverlayCompose = func(context.Context, string, userManifest, userSnapshotArtifact) error {
		unixBusyProcess(t, filepath.Join(root, "supervisor"))
		return nil
	}
	_, _, err := userUnixChannelOverlay(context.Background(), userUnixOverlayRequest(root, "main-preview"))
	if err == nil || !strings.Contains(err.Error(), "exit Gentle Shell") || verifies != 1 || snapshots != 1 {
		t.Fatalf("activation: verifies=%d snapshots=%d err=%v", verifies, snapshots, err)
	}
	if got := userUnixOverlayPackages(t, root); len(got) != 1 || got[0] != filepath.Join(root, "prefix/lib/node_modules/gentle-pi") {
		t.Fatalf("changed active SDK: %v", got)
	}
	for _, name := range userUnixOverlayMainPaths {
		if _, err := os.Lstat(filepath.Join(root, name)); !os.IsNotExist(err) {
			t.Fatalf("staged path not rolled back: %s: %v", name, err)
		}
	}
}

func TestUnixUpdateBusyWorker(t *testing.T) {
	// Match the Linux supervisor: every thread must inherit NoNewPrivs
	// before the Go runtime starts, including the /proc/self/status leader.
	if runtime.GOOS == "linux" && os.Getenv("GENTLE_BUSY_WORKER") != "1" {
		self, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(userCapabilityDrop, "--no-new-privs", "--", self, "-test.run=^TestUnixUpdateBusyWorker$")
		cmd.Env = append(os.Environ(), "GENTLE_BUSY_WORKER=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("worker: %v\n%s", err, out)
		}
		return
	}
	root := filepath.Join(userUnixTempRoot(t), "shell")
	writeInstallFixture(t, root, userManifest{})
	t.Setenv("GENTLE_AI_RECONFIGURE_TARGET", root)
	req := userUnixOverlayRequest(root, "main-preview")
	userForceGGAInert(req.Experience)
	var err error
	req.Confirmation, err = InspectUserInstall(req)
	if err != nil {
		t.Fatal(err)
	}
	verifies, snapshots := 0, 0
	var actions []string
	userUnixOverlaySeams(t, nil, &verifies, &actions, &snapshots)
	for _, kind := range []string{"session", "launch lock"} {
		t.Run(kind, func(t *testing.T) {
			if kind == "session" {
				unixBusyProcess(t, filepath.Join(root, "supervisor"))
			} else {
				unixBusyLock(t, root, unix.LOCK_SH)
			}
			before, err := userTreeStamp(root)
			if err != nil {
				t.Fatal(err)
			}
			result, err := RunUserInstallDirect(context.Background(), req)
			if err == nil || !strings.Contains(err.Error(), "exit Gentle Shell") || result.State != "" {
				t.Errorf("worker result=%+v refusal=%v", result, err)
			}
			if after, err := userTreeStamp(root); err != nil || after != before || verifies != 0 || snapshots != 0 {
				t.Fatalf("update entered overlay or modified installation: verifies=%d snapshots=%d err=%v", verifies, snapshots, err)
			}
		})
	}
}

func unixBusyLock(t *testing.T, root string, mode int) {
	t.Helper()
	file, err := os.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { file.Close() })
	if err := unix.Flock(int(file.Fd()), mode|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
}

func TestUnixUpdateBusyLaunch(t *testing.T) {
	root := userUnixTempRoot(t)
	unixBusyLock(t, root, unix.LOCK_EX)
	ctx := context.Background()
	if err := userLaunch(ctx, root, nil, nil, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "update") {
		t.Errorf("launch not excluded: %v", err)
	}
	if runtime.GOOS == "linux" {
		if err := userLaunchPNPM(ctx, root, "pi", nil, nil, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "update") {
			t.Errorf("PNPM launch not excluded: %v", err)
		}
	}
}
