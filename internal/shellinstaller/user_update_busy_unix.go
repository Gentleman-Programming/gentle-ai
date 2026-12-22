//go:build linux || darwin

package shellinstaller

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

var errUserShellActive = errors.New("exit Gentle Shell and Pi sessions from this installation before updating; retry from a terminal outside Gentle Shell")

// UserUpdatePreflight also covers older supervisors that don't take a launch
// lock. Only kernel-reported executable paths count, not process names or args.
func UserUpdatePreflight(root string) (bool, error) {
	if _, err := privateDirectory(root); err != nil {
		return false, err
	}
	if err := userCheckShellProcesses(root); err != nil {
		return errors.Is(err, errUserShellActive), err
	}
	// A launch may already hold its lock before its executable is visible.
	release, err := userSessionLock(root, true)
	if err != nil {
		return errors.Is(err, errUserShellActive), err
	}
	return false, release()
}

// The worker already owns the exclusive lock. Legacy launchers do not
// participate, so repeat this check immediately before changing the tree.
func userCheckShellProcesses(root string) error {
	holders, err := userShellProcesses(root)
	if err != nil {
		return fmt.Errorf("cannot check running Gentle Shell processes: %w", err)
	}
	if len(holders) != 0 {
		return fmt.Errorf("%s: %w", strings.Join(holders, ", "), errUserShellActive)
	}
	return nil
}

// The installation directory survives an in-place overlay and travels with
// the old tree on retirement. Recheck its identity after locking so a launch
// can't accidentally verify a new tree under a lock on the retired one.
func userSessionLock(root string, update bool) (func() error, error) {
	dir, err := os.OpenFile(root, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	mode := unix.LOCK_SH
	if update {
		mode = unix.LOCK_EX
	}
	if err := unix.Flock(int(dir.Fd()), mode|unix.LOCK_NB); err != nil {
		dir.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			if update {
				return nil, errUserShellActive
			}
			return nil, errors.New("Gentle Shell update in progress; retry launch after it finishes")
		}
		return nil, err
	}
	opened, statErr := dir.Stat()
	current, err := privateDirectory(root)
	if statErr != nil || err != nil || !os.SameFile(opened, current) {
		return nil, errors.Join(statErr, err, errors.New("Gentle Shell installation changed while locking"), dir.Close())
	}
	return dir.Close, nil
}
