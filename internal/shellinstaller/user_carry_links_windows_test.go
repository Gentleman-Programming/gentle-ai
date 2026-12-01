//go:build windows

package shellinstaller

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

// A user symlink below home survives the carry and passes both the carried
// (pre-publication) and the launch (post-publication) inventories.
func TestUserCarryInstallStateCarriesWindowsSymlink(t *testing.T) {
	retired, stage := stateCarryRoots(t)
	target := t.TempDir()
	userWindowsSymlinkOrSkip(t, target, filepath.Join(retired, "home", ".engram"))
	var warn bytes.Buffer
	if _, err := userCarryInstallState(context.Background(), retired, stage, &warn, retired); err != nil {
		t.Fatal(err)
	}
	if link, err := os.Readlink(filepath.Join(stage, "home", ".engram")); err != nil || link != target {
		t.Fatalf("link lost: %q %v", link, err)
	}
	if warn.Len() != 0 {
		t.Fatalf("carried link must not warn: %q", warn.String())
	}
	for _, mode := range []userWindowsInventoryMode{userWindowsInventoryCarried, userWindowsInventoryLaunch} {
		if err := userWindowsInventory(stage, mode); err != nil {
			t.Fatalf("inventory mode %d refused a carried user symlink: %v", mode, err)
		}
	}
}

// Only symlinks strictly below home, config or state are admitted; the skipped
// caches, including their roots, keep the artefact guards.
func TestUserWindowsInventoryRefusesSymlinkOutsideCarriedRoots(t *testing.T) {
	for _, relative := range []string{"agent/sessions/link", "tmp/link", "agent/link", "runtime/link", "home/go", "state/go-build", "home/go/link", "home/GO", "State/Go-Build/link", "confİg/link"} {
		t.Run(relative, func(t *testing.T) {
			_, stage := stateCarryRoots(t)
			link := filepath.Join(stage, filepath.FromSlash(relative))
			if err := os.MkdirAll(filepath.Dir(link), 0700); err != nil {
				t.Fatal(err)
			}
			userWindowsSymlinkOrSkip(t, t.TempDir(), link)
			if err := userWindowsInventory(stage, userWindowsInventoryLaunch); err == nil {
				t.Fatal("launch inventory admitted a symlink outside the carried roots")
			}
		})
	}
}

func TestUserWindowsInventoryRefusesCarriedRootSymlink(t *testing.T) {
	_, stage := stateCarryRoots(t)
	root := filepath.Join(stage, "home")
	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	userWindowsSymlinkOrSkip(t, t.TempDir(), root)
	if err := userWindowsInventory(stage, userWindowsInventoryCarried); err == nil {
		t.Fatal("inventory admitted a carried root that is a symlink")
	}
}

// A junction below home stays refused in both inventories.
func TestUserWindowsInventoryRefusesJunctionBelowHome(t *testing.T) {
	_, stage := stateCarryRoots(t)
	stateCarryMakeNonRegular(t, filepath.Join(stage, "home", "junction"))
	for _, mode := range []userWindowsInventoryMode{userWindowsInventoryCarried, userWindowsInventoryLaunch} {
		if err := userWindowsInventory(stage, mode); err == nil {
			t.Fatalf("inventory mode %d admitted a junction", mode)
		}
	}
}
