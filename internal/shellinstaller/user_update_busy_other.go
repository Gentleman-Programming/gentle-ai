//go:build !windows

package shellinstaller

import "errors"

// Only Windows updates need the interactive file-use check and relaunch.
func UserUpdatePreflight(string) (bool, error) { return false, nil }
func ReopenUserShell(string) error             { return errors.ErrUnsupported }
