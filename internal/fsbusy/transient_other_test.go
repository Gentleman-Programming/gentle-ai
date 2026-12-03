//go:build !windows

package fsbusy

import (
	"syscall"
	"testing"
)

func TestDefaultRunsOnceOffWindows(t *testing.T) {
	calls := 0
	err := Default.Do(func() error { calls++; return syscall.EACCES })
	if err != syscall.EACCES || calls != 1 {
		t.Fatalf("err = %v, calls = %d; want the unchanged error after one attempt", err, calls)
	}
}
