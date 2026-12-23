//go:build windows

package fsbusy

import (
	"errors"

	"golang.org/x/sys/windows"
)

// Transient reports whether err is a sharing, lock or access violation that a
// closing handle can clear.
func Transient(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_LOCK_VIOLATION) || errors.Is(err, windows.ERROR_ACCESS_DENIED)
}
