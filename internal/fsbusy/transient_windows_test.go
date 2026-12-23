//go:build windows

package fsbusy

import (
	"errors"
	"os"
	"testing"

	"golang.org/x/sys/windows"
)

func TestTransientClassifiesWindowsBusyErrors(t *testing.T) {
	for _, code := range []error{windows.ERROR_SHARING_VIOLATION, windows.ERROR_LOCK_VIOLATION, windows.ERROR_ACCESS_DENIED} {
		if !Transient(&os.LinkError{Op: "rename", Err: code}) {
			t.Fatalf("%v not transient", code)
		}
	}
	for _, other := range []error{windows.ERROR_ALREADY_EXISTS, os.ErrNotExist, errors.New("x")} {
		if Transient(other) {
			t.Fatalf("%v unexpectedly transient", other)
		}
	}
}
