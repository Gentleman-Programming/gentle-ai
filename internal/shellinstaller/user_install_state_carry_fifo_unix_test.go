//go:build linux || darwin

package shellinstaller

import (
	"syscall"
	"testing"
)

func stateCarryMakeNonRegular(t *testing.T, path string) {
	t.Helper()
	if err := syscall.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
}
