//go:build !windows

package shellinstaller

import "errors"

func ReopenUserShell(string) error { return errors.ErrUnsupported }
