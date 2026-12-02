package cli

import (
	"bytes"
	"testing"
)

// macOS supervision uses its own rlimits; the setting does not apply there.
func TestShellLimitsDarwinRefuses(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var out bytes.Buffer
	err := RunShell([]string{"limits"}, &out)
	if want := "gentle-ai shell limits applies to the Linux and Windows Gentle Shell only"; err == nil || err.Error() != want || out.Len() != 0 {
		t.Fatalf("darwin limits = %v %q, want %q", err, out.String(), want)
	}
}
