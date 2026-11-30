//go:build windows

package shellinstaller

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func stateCarryMakeNonRegular(t *testing.T, path string) {
	t.Helper()
	target := t.TempDir()
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", path, target).CombinedOutput(); err != nil {
		t.Skipf("junction unavailable: %v %s", err, out)
	}
	if info, err := os.Lstat(path); err != nil || info.Mode().Type()&os.ModeSymlink != 0 {
		t.Skipf("junction reported as symlink: %v", err)
	}
}

// A carried symlink would be recreated in the stage, where the replacement
// inventory refuses every reparse point; it is left behind with a warning.
func TestUserCarryInstallStateLeavesWindowsLinkBehind(t *testing.T) {
	retired, stage := stateCarryRoots(t)
	if err := os.Symlink(t.TempDir(), filepath.Join(retired, "home", "link")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	var warn bytes.Buffer
	if err := userCarryInstallState(context.Background(), retired, stage, &warn, retired); err != nil {
		t.Fatal(err)
	}
	if err := userWindowsInventory(stage, userWindowsInventoryCarried); err != nil {
		t.Fatalf("carried link broke the replacement inventory: %v", err)
	}
	if !strings.Contains(warn.String(), "home/link") {
		t.Fatalf("warning must name the link: %q", warn.String())
	}
}
