package shellinstaller

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// stateCarryRoots builds a retired installation root and a fresh stage root,
// each with the skeleton directories a stage owns.
func stateCarryRoots(t *testing.T) (retired, stage string) {
	t.Helper()
	parent := t.TempDir()
	if err := os.Chmod(parent, 0700); err != nil {
		t.Fatal(err)
	}
	parent, err := filepath.EvalSymlinks(parent)
	if err != nil {
		t.Fatal(err)
	}
	retired, stage = filepath.Join(parent, "retired"), filepath.Join(parent, "stage")
	for _, root := range []string{retired, stage} {
		for _, name := range userCarriedTreeRoots {
			if err := os.MkdirAll(filepath.Join(root, name), 0700); err != nil {
				t.Fatal(err)
			}
		}
	}
	return retired, stage
}

func stateCarryWrite(t *testing.T, path, data string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func TestUserCarryInstallStateKeepsHomeFileAndMode(t *testing.T) {
	retired, stage := stateCarryRoots(t)
	stateCarryWrite(t, filepath.Join(retired, "home/.claude/.credentials.json"), `{"token":"secret"}`, 0600)
	if err := userCarryInstallState(context.Background(), retired, stage, io.Discard, retired); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(stage, "home/.claude/.credentials.json")
	data, err := os.ReadFile(path)
	if err != nil || string(data) != `{"token":"secret"}` {
		t.Fatalf("credentials lost: %q %v", data, err)
	}
	if info, err := os.Stat(path); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0600) {
		t.Fatalf("credentials mode differs: %v %v", info, err)
	}
}

func TestUserCarryInstallStateKeepsHomeSymlink(t *testing.T) {
	retired, stage := stateCarryRoots(t)
	target := filepath.Join(t.TempDir(), "engram")
	if err := os.MkdirAll(filepath.Join(retired, "home"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(retired, "home/.engram")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	var warn bytes.Buffer
	if err := userCarryInstallState(context.Background(), retired, stage, &warn, retired); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		// The replacement inventory refuses reparse points, so Windows leaves links behind with a warning.
		if _, err := os.Lstat(filepath.Join(stage, "home/.engram")); !os.IsNotExist(err) {
			t.Fatalf("windows link carried: %v", err)
		}
		if !strings.Contains(warn.String(), ".engram") {
			t.Fatalf("no warning for the left-behind link: %q", warn.String())
		}
		return
	}
	if link, err := os.Readlink(filepath.Join(stage, "home/.engram")); err != nil || link != target {
		t.Fatalf("link lost: %q %v", link, err)
	}
}

func TestUserCarryInstallStateKeepsConfigProfiles(t *testing.T) {
	retired, stage := stateCarryRoots(t)
	stateCarryWrite(t, filepath.Join(retired, "config/profiles.json"), `{"active":"work"}`, 0600)
	if err := userCarryInstallState(context.Background(), retired, stage, io.Discard, retired); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(stage, "config/profiles.json")); err != nil || string(data) != `{"active":"work"}` {
		t.Fatalf("profiles lost: %q %v", data, err)
	}
}

func TestUserCarryInstallStateKeepsStateFile(t *testing.T) {
	retired, stage := stateCarryRoots(t)
	stateCarryWrite(t, filepath.Join(retired, "state/moshi/hook.json"), `{"hook":1}`, 0600)
	if err := userCarryInstallState(context.Background(), retired, stage, io.Discard, retired); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(stage, "state/moshi/hook.json")); err != nil || string(data) != `{"hook":1}` {
		t.Fatalf("state lost: %q %v", data, err)
	}
}

func TestUserCarryInstallStateSkipsRebuildableCaches(t *testing.T) {
	retired, stage := stateCarryRoots(t)
	stateCarryWrite(t, filepath.Join(retired, "home/go/pkg/mod/m.txt"), "cache", 0600)
	stateCarryWrite(t, filepath.Join(retired, "state/go-build/ab/x"), "cache", 0600)
	stateCarryWrite(t, filepath.Join(retired, "home/gopher.txt"), "user", 0600)
	if err := userCarryInstallState(context.Background(), retired, stage, io.Discard, retired); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"home/go", "state/go-build"} {
		if _, err := os.Lstat(filepath.Join(stage, name)); !os.IsNotExist(err) {
			t.Fatalf("%s must not be carried: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(stage, "home/gopher.txt")); err != nil {
		t.Fatalf("a user file named like a cache was dropped: %v", err)
	}
}

// The stage already holds installer-written or SDK-reused state files that the
// retired installation also has; the fresh copy wins and the warning names it.
func TestUserCarryInstallStateFreshCopyWinsCollisions(t *testing.T) {
	for _, name := range []string{"state/global-graph.json", "state/prior-global-graph.json", "state/main-source-compare-cache.json", "state/selection.json", "home/.gentle-ai/state.json", "config/user.npmrc"} {
		t.Run(strings.NewReplacer("/", "_", ".", "_").Replace(name), func(t *testing.T) {
			retired, stage := stateCarryRoots(t)
			stateCarryWrite(t, filepath.Join(retired, filepath.FromSlash(name)), "old", 0600)
			stateCarryWrite(t, filepath.Join(stage, filepath.FromSlash(name)), "fresh", 0600)
			backup := retired + ".replaced-<UTC>"
			stateCarryWrite(t, filepath.Join(retired, "config/profiles.json"), "profiles", 0600)
			var warn bytes.Buffer
			if err := userCarryInstallState(context.Background(), retired, stage, &warn, backup); err != nil {
				t.Fatalf("collision aborted the carry: %v", err)
			}
			if data, _ := os.ReadFile(filepath.Join(stage, filepath.FromSlash(name))); string(data) != "fresh" {
				t.Fatalf("fresh copy replaced: %q", data)
			}
			if !strings.Contains(warn.String(), name) || !strings.Contains(warn.String(), backup) {
				t.Fatalf("warning must name the path and the backup: %q", warn.String())
			}
			if data, err := os.ReadFile(filepath.Join(stage, "config/profiles.json")); err != nil || string(data) != "profiles" {
				t.Fatalf("user-only profiles not carried: %q %v", data, err)
			}
		})
	}
}

func TestUserCarryInstallStateSkipsNonRegularEntry(t *testing.T) {
	retired, stage := stateCarryRoots(t)
	stateCarryMakeNonRegular(t, filepath.Join(retired, "home/odd"))
	stateCarryWrite(t, filepath.Join(retired, "home/kept.txt"), "kept", 0600)
	var warn bytes.Buffer
	if err := userCarryInstallState(context.Background(), retired, stage, &warn, retired); err != nil {
		t.Fatalf("non-regular entry aborted the carry: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(stage, "home/odd")); !os.IsNotExist(err) {
		t.Fatalf("non-regular entry carried: %v", err)
	}
	if !strings.Contains(warn.String(), "home/odd") {
		t.Fatalf("warning must name the entry: %q", warn.String())
	}
	if _, err := os.Stat(filepath.Join(stage, "home/kept.txt")); err != nil {
		t.Fatalf("regular sibling lost: %v", err)
	}
}

func TestUserCarryAgentStateStillMergesAndRefusesCollisions(t *testing.T) {
	retired, stage := stateCarryRoots(t)
	from, to := filepath.Join(retired, "agent"), filepath.Join(stage, "agent")
	stateCarryWrite(t, filepath.Join(from, "settings.json"), `{"models":{"default":"x"},"packages":["old"]}`, 0600)
	stateCarryWrite(t, filepath.Join(to, "settings.json"), `{"packages":["fresh"]}`, 0600)
	stateCarryWrite(t, filepath.Join(from, "auth.json"), "secret", 0600)
	if err := userCarryAgentState(context.Background(), from, to); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(to, "settings.json"))
	if !strings.Contains(string(data), `"models"`) || !strings.Contains(string(data), `"fresh"`) || strings.Contains(string(data), `"old"`) {
		t.Fatalf("settings merge differs: %s", data)
	}
	stateCarryWrite(t, filepath.Join(from, "stray.txt"), "y", 0600)
	stateCarryWrite(t, filepath.Join(to, "stray.txt"), "x", 0600)
	if err := userCarryAgentState(context.Background(), from, to); err == nil {
		t.Fatal("an agent collision must still be refused")
	}
}
