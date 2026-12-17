//go:build !windows && !linux && !darwin

package shellinstaller

import "errors"

func ReopenUserShell(string) error { return errors.ErrUnsupported }
