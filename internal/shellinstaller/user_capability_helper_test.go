//go:build linux || darwin

package shellinstaller

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
)

// The capability-clearing helper comes only from these fixed absolute paths,
// in this order; PATH is never consulted (#6429).
func TestUserCapabilityDropCandidatesAreFixed(t *testing.T) {
	want := []string{"/usr/bin/setpriv", "/bin/setpriv", "/run/current-system/sw/bin/setpriv"}
	if !reflect.DeepEqual(userCapabilityDropCandidates, want) {
		t.Fatalf("capability-clearing helper candidates = %q, want %q", userCapabilityDropCandidates, want)
	}
}

// userSystemOwnedFixture lets a temp tree stand in for root-owned system
// files, which an unprivileged test cannot create: entries of the test user
// count as root-owned, except the named foreign paths.
func userSystemOwnedFixture(t *testing.T, foreign []string) {
	t.Helper()
	original := userSystemOwned
	userSystemOwned = func(path string, info os.FileInfo) bool {
		uid := info.Sys().(*syscall.Stat_t).Uid
		return (uid == 0 || uid == uint32(os.Getuid())) && !slices.Contains(foreign, path)
	}
	t.Cleanup(func() { userSystemOwned = original })
}

// userSystemHelperTree builds a stock /usr/bin layout and a NixOS-like chain
// (/run/current-system -> store -> sw -> bin/setpriv -> util-linux) below a
// physical temp root, with the store as a sticky group-writable directory.
func userSystemHelperTree(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store := filepath.Join(root, "nix/store")
	for _, dir := range []string{"usr/bin", "run", "nix/store/ccc-util-linux/bin", "nix/store/bbb-system-path/bin", "nix/store/aaa-nixos-system"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0755); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{"usr/bin/setpriv", "nix/store/ccc-util-linux/bin/setpriv"} {
		if err := os.WriteFile(filepath.Join(root, file), []byte("helper fixture"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	for link, target := range map[string]string{
		"nix/store/bbb-system-path/bin/setpriv": "../../ccc-util-linux/bin/setpriv",
		"nix/store/aaa-nixos-system/sw":         filepath.Join(store, "bbb-system-path"),
		"run/current-system":                    filepath.Join(store, "aaa-nixos-system"),
	} {
		if err := os.Symlink(target, filepath.Join(root, link)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(store, os.ModeSticky|0775); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestUserTrustedSystemHelper(t *testing.T) {
	const nixos = "run/current-system/sw/bin/setpriv"
	const target = "nix/store/ccc-util-linux/bin/setpriv"
	chmod := func(t *testing.T, path string, mode os.FileMode) {
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name       string
		candidates []string
		setup      func(t *testing.T, root string) []string
		want       string
		refusal    []string
	}{
		{name: "stock usr bin layout wins in order", candidates: []string{"usr/bin/setpriv", "bin/setpriv", nixos}, want: "usr/bin/setpriv"},
		{name: "nixos symlink chain through the sticky store", candidates: []string{"absent/usr/bin/setpriv", "absent/bin/setpriv", nixos}, want: target},
		{
			name: "user-owned helper", candidates: []string{nixos},
			setup:   func(t *testing.T, root string) []string { return []string{filepath.Join(root, target)} },
			refusal: []string{"not owned by root", target},
		},
		{
			name: "user-owned symlink hop", candidates: []string{nixos},
			setup: func(t *testing.T, root string) []string {
				return []string{filepath.Join(root, "nix/store/bbb-system-path/bin/setpriv")}
			},
			refusal: []string{"not owned by root", "nix/store/bbb-system-path/bin/setpriv"},
		},
		{
			name: "group-writable hop", candidates: []string{nixos},
			setup: func(t *testing.T, root string) []string {
				chmod(t, filepath.Join(root, "nix/store/bbb-system-path/bin"), 0775)
				return nil
			},
			refusal: []string{"group- or other-writable", "nix/store/bbb-system-path/bin"},
		},
		{
			name: "sticky ancestor must be root-owned", candidates: []string{nixos},
			setup:   func(t *testing.T, root string) []string { return []string{filepath.Join(root, "nix/store")} },
			refusal: []string{"not owned by root", "nix/store"},
		},
		{
			name: "group-writable helper file", candidates: []string{nixos},
			setup: func(t *testing.T, root string) []string {
				chmod(t, filepath.Join(root, target), 0775)
				return nil
			},
			refusal: []string{"group- or other-writable", target},
		},
		{
			name: "non-executable helper file", candidates: []string{"usr/bin/setpriv"},
			setup: func(t *testing.T, root string) []string {
				chmod(t, filepath.Join(root, "usr/bin/setpriv"), 0644)
				return nil
			},
			refusal: []string{"not a regular executable file", "usr/bin/setpriv"},
		},
		{name: "missing helper names every candidate", candidates: []string{"absent/usr/bin/setpriv", "absent/bin/setpriv", "absent/sw/bin/setpriv"}, refusal: []string{"absent/usr/bin/setpriv", "absent/bin/setpriv", "absent/sw/bin/setpriv"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := userSystemHelperTree(t)
			var foreign []string
			if tc.setup != nil {
				foreign = tc.setup(t, root)
			}
			userSystemOwnedFixture(t, foreign)
			candidates := make([]string, 0, len(tc.candidates))
			for _, candidate := range tc.candidates {
				candidates = append(candidates, filepath.Join(root, candidate))
			}
			got, err := userTrustedSystemHelper(candidates)
			if tc.refusal == nil {
				if want := filepath.Join(root, tc.want); err != nil || got != want {
					t.Fatalf("trusted helper = %q, %v; want %q", got, err, want)
				}
				return
			}
			if err == nil || got != "" {
				t.Fatalf("untrusted helper accepted: %q", got)
			}
			for _, want := range append([]string{"qualify capability-clearing helper"}, tc.refusal...) {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("refusal %q does not name %q", err, want)
				}
			}
		})
	}
}

// Without the fixture the real ownership predicate refuses a helper the
// current user owns: a user-writable location must never qualify as the
// capability-clearing helper.
func TestUserTrustedSystemHelperRefusesUserOwnedFiles(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root owns every fixture it creates")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	helper := filepath.Join(root, "setpriv")
	if err := os.WriteFile(helper, []byte("user helper fixture"), 0755); err != nil {
		t.Fatal(err)
	}
	got, err := userTrustedSystemHelper([]string{helper})
	if err == nil || got != "" || !strings.Contains(err.Error(), "not owned by root") {
		t.Fatalf("user-owned helper accepted: %q, %v", got, err)
	}
}
