//go:build linux

package shellinstaller

import (
	"os"
	"testing"
)

// On a host that ships the stock helper, the real qualification (root
// ownership, no seam) accepts it and returns a regular file.
func TestQualifyCapabilityDropOnHost(t *testing.T) {
	if _, err := os.Lstat("/usr/bin/setpriv"); err != nil {
		t.Skip("host has no /usr/bin/setpriv")
	}
	helper, err := QualifyCapabilityDrop()
	if err != nil {
		t.Fatalf("stock helper refused: %v", err)
	}
	userAssertRegular(t, helper)
}
