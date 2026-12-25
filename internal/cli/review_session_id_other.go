//go:build !unix && !windows

package cli

import "errors"

func reviewDirectoryID(string) (string, error) {
	return "", errors.ErrUnsupported
}
