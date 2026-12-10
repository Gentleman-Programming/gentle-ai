package shellinstaller

import (
	"os"
	"path/filepath"
	"testing"
)

// TestUserCapabilityHelperResolvesFromPath pins #6429: a host that does not
// ship the helper at the distribution path but has setpriv on PATH (NixOS)
// clears capabilities through that setpriv instead of refusing the install.
func TestUserCapabilityHelperResolvesFromPath(t *testing.T) {
	root := t.TempDir()
	distribution := filepath.Join(root, "usr-bin-setpriv")
	resolved := filepath.Join(root, "path-setpriv")
	absent := filepath.Join(root, "absent-setpriv")
	for _, path := range []string{distribution, resolved} {
		if err := os.WriteFile(path, []byte("helper fixture"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name, distribution, resolved, want string
	}{
		{"stocks distribution path first", distribution, resolved, distribution},
		{"nixos resolves setpriv from path", absent, resolved, resolved},
		{"no helper keeps the distribution refusal", absent, "", absent},
		{"relative path resolution is not used", absent, "setpriv", absent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := userCapabilityHelper(tc.distribution, tc.resolved); got != tc.want {
				t.Fatalf("capability helper = %q, want %q", got, tc.want)
			}
		})
	}
}
