//go:build windows

package shellinstaller

import (
	"os"
	"os/exec"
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
