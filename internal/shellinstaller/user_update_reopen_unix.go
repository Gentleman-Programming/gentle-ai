//go:build linux || darwin

package shellinstaller

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
)

// ReopenUserShell runs in the foreground after the TUI releases its terminal.
// Verify the published binding, which selects the correct supervisor entry
// for this installation (including PNPM), without replaying any old arguments.
func ReopenUserShell(root string) error {
	if !privateHierarchyPath(root) {
		return errors.New("invalid Gentle Shell destination")
	}
	if _, err := userReadManifest(context.Background(), root); err != nil {
		return err
	}
	return userRunShellBinding(root)
}

func userRunShellBinding(root string) error {
	cmd := exec.Command(filepath.Join(root, "bin", "gentle-shell"))
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}
