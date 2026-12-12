//go:build linux || darwin

package shellinstaller

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
)

// System tools come only from these fixed directories, in this order; PATH is
// never consulted (#6429).
func TestUserSystemToolDirsAreFixed(t *testing.T) {
	want := []string{"/usr/bin", "/bin", "/run/current-system/sw/bin"}
	if !reflect.DeepEqual(userSystemToolDirs, want) {
		t.Fatalf("system tool directories = %q, want %q", userSystemToolDirs, want)
	}
}

// userSystemTools are every system tool the Linux manager route runs.
var userSystemTools = map[string]string{"setpriv": "ccc-util-linux", "systemctl": "ddd-systemd", "systemd-run": "ddd-systemd", "busctl": "ddd-systemd"}

// userSystemToolDirsFixture points the fixed directories at a temp tree.
func userSystemToolDirsFixture(t *testing.T, dirs ...string) {
	t.Helper()
	original := userSystemToolDirs
	userSystemToolDirs = dirs
	t.Cleanup(func() { userSystemToolDirs = original })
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
// (/run/current-system -> store -> sw -> bin/TOOL -> util-linux or systemd)
// below a physical temp root, with the store as a sticky group-writable
// directory, for every tool in userSystemTools.
func userSystemHelperTree(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store := filepath.Join(root, "nix/store")
	for _, dir := range []string{"usr/bin", "run", "nix/store/ccc-util-linux/bin", "nix/store/ddd-systemd/bin", "nix/store/bbb-system-path/bin", "nix/store/aaa-nixos-system"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0755); err != nil {
			t.Fatal(err)
		}
	}
	links := map[string]string{
		"nix/store/aaa-nixos-system/sw": filepath.Join(store, "bbb-system-path"),
		"run/current-system":            filepath.Join(store, "aaa-nixos-system"),
	}
	for tool, pkg := range userSystemTools {
		for _, file := range []string{"usr/bin/" + tool, "nix/store/" + pkg + "/bin/" + tool} {
			if err := os.WriteFile(filepath.Join(root, file), []byte("helper fixture"), 0755); err != nil {
				t.Fatal(err)
			}
		}
		links["nix/store/bbb-system-path/bin/"+tool] = "../../" + pkg + "/bin/" + tool
	}
	for link, target := range links {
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
			got, err := userTrustedSystemHelper("setpriv", candidates)
			if tc.refusal == nil {
				if want := filepath.Join(root, tc.want); err != nil || got != want {
					t.Fatalf("trusted helper = %q, %v; want %q", got, err, want)
				}
				userAssertRegular(t, got)
				return
			}
			if err == nil || got != "" {
				t.Fatalf("untrusted helper accepted: %q", got)
			}
			for _, want := range append([]string{"qualify system tool setpriv: no trusted setpriv among"}, tc.refusal...) {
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
	got, err := userTrustedSystemHelper("setpriv", []string{helper})
	if err == nil || got != "" || !strings.Contains(err.Error(), "not owned by root") {
		t.Fatalf("user-owned helper accepted: %q, %v", got, err)
	}
}

// Every tool the manager route runs resolves through the same fixed
// directories and walk: on a NixOS-like host through the profile into the
// sticky store, on a stock host to DIR/TOOL itself (#6429).
func TestUserSystemToolResolvesEveryManagerTool(t *testing.T) {
	for _, layout := range []struct {
		name string
		dirs []string
		want func(tool string) string
	}{
		{"nixos profile through the sticky store", []string{"absent/usr/bin", "absent/bin", "run/current-system/sw/bin"}, func(tool string) string { return "nix/store/" + userSystemTools[tool] + "/bin/" + tool }},
		{"stock usr bin", []string{"usr/bin", "bin", "run/current-system/sw/bin"}, func(tool string) string { return "usr/bin/" + tool }},
	} {
		t.Run(layout.name, func(t *testing.T) {
			root := userSystemHelperTree(t)
			userSystemOwnedFixture(t, nil)
			dirs := make([]string, 0, len(layout.dirs))
			for _, dir := range layout.dirs {
				dirs = append(dirs, filepath.Join(root, dir))
			}
			userSystemToolDirsFixture(t, dirs...)
			for tool := range userSystemTools {
				got, err := userSystemTool(tool)
				if want := filepath.Join(root, layout.want(tool)); err != nil || got != want {
					t.Fatalf("%s = %q, %v; want %q", tool, got, err, want)
				}
				userAssertRegular(t, got)
			}
		})
	}
}

// A tool absent from every fixed directory is refused by name, listing each
// candidate that was tried.
func TestUserSystemToolMissingNamesToolAndCandidates(t *testing.T) {
	root := userSystemHelperTree(t)
	userSystemOwnedFixture(t, nil)
	userSystemToolDirsFixture(t, filepath.Join(root, "usr/bin"), filepath.Join(root, "bin"), filepath.Join(root, "run/current-system/sw/bin"))
	got, err := userSystemTool("absent-tool")
	if err == nil || got != "" {
		t.Fatalf("missing tool accepted: %q", got)
	}
	for _, want := range []string{"qualify system tool absent-tool: no trusted absent-tool among ", filepath.Join(root, "usr/bin/absent-tool"), filepath.Join(root, "bin/absent-tool"), filepath.Join(root, "run/current-system/sw/bin/absent-tool")} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal %q does not name %q", err, want)
		}
	}
}

// The unit PATH stays the fixed /usr/bin:/bin on a stock host and carries the
// NixOS system profile only when that directory qualifies.
func TestUserUnitPath(t *testing.T) {
	for _, tc := range []struct {
		name    string
		profile string
		setup   func(t *testing.T, root string) []string
		want    string
	}{
		{name: "stock host without the profile", profile: "absent/run/current-system/sw/bin", want: "/usr/bin:/bin"},
		{name: "nixos profile qualifies", profile: "run/current-system/sw/bin", want: "/usr/bin:/bin:ROOT/run/current-system/sw/bin"},
		{
			name: "user-owned profile hop", profile: "run/current-system/sw/bin", want: "/usr/bin:/bin",
			setup: func(t *testing.T, root string) []string { return []string{filepath.Join(root, "run/current-system")} },
		},
		{
			name: "group-writable profile directory", profile: "run/current-system/sw/bin", want: "/usr/bin:/bin",
			setup: func(t *testing.T, root string) []string {
				if err := os.Chmod(filepath.Join(root, "nix/store/bbb-system-path/bin"), os.ModeSticky|0775); err != nil {
					t.Fatal(err)
				}
				return nil
			},
		},
		{name: "profile is a file", profile: "usr/bin/setpriv", want: "/usr/bin:/bin"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := userSystemHelperTree(t)
			var foreign []string
			if tc.setup != nil {
				foreign = tc.setup(t, root)
			}
			userSystemOwnedFixture(t, foreign)
			if got, want := userUnitPath(filepath.Join(root, tc.profile)), strings.ReplaceAll(tc.want, "ROOT", root); got != want {
				t.Fatalf("unit PATH = %q, want %q", got, want)
			}
		})
	}
}

// The private processes (Node bootstrap, provisioning, launch) run with the
// unit's system PATH on Linux, so a NixOS host reaches its profile only once it
// qualifies; a stock host and every other kernel keep /usr/bin:/bin (#6429).
func TestUserSystemPathFeedsPrivateEnvironment(t *testing.T) {
	want := "/usr/bin:/bin"
	if runtime.GOOS == "linux" {
		want = userUnitPath(userNixOSSystemBin)
	}
	if got := userSystemPath(); got != want {
		t.Fatalf("system PATH = %q, want %q", got, want)
	}
	if env := userEnvironment("/stage", "/prefix", "/agent"); !slices.Contains(env, "PATH=/stage/runtime/node/bin:"+want) {
		t.Fatalf("private environment PATH = %q, want the Node directory then %q", env, want)
	}
}

// The walk follows the kernel's lookup: relative hops through .. stay
// physical, and a path that does not end at a regular executable is refused
// with a diagnostic naming the entry actually reached and its own mode.
func TestUserSystemExecutableWalk(t *testing.T) {
	for _, tc := range []struct {
		name, link, target, refusal string
		want                        string
	}{
		{name: "relative hop through dotdot is physical", link: "d/up", target: "../usr/bin/setpriv", want: "usr/bin/setpriv"},
		{name: "symlink to dot", link: "d/dot", target: ".", refusal: `not a regular executable file: "ROOT/d" mode=d`},
		{name: "symlink to root", link: "d/slash", target: "/", refusal: `not a regular executable file: "/" mode=d`},
		{name: "symlink loop", link: "d/loop", target: "loop", refusal: "too many symlinks"},
		{name: "component below a regular file", link: "d/file/x", refusal: "not a directory"},
		{name: "trailing slash after a regular file", link: "d/slashed", target: "file/", refusal: "not a directory"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := userSystemHelperTree(t)
			userSystemOwnedFixture(t, nil)
			if err := os.MkdirAll(filepath.Join(root, "d"), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, "d/file"), []byte("not a directory"), 0755); err != nil {
				t.Fatal(err)
			}
			if tc.target != "" {
				if err := os.Symlink(tc.target, filepath.Join(root, tc.link)); err != nil {
					t.Fatal(err)
				}
			}
			got, err := userSystemExecutable(filepath.Join(root, tc.link))
			if tc.refusal == "" {
				if want := filepath.Join(root, tc.want); err != nil || got != want {
					t.Fatalf("walk = %q, %v; want %q", got, err, want)
				}
				userAssertRegular(t, got)
				return
			}
			if want := strings.ReplaceAll(tc.refusal, "ROOT", root); err == nil || got != "" || !strings.Contains(err.Error(), want) {
				t.Fatalf("walk = %q, %v; want refusal %q", got, err, want)
			}
		})
	}
}

// userAssertRegular checks an accepted helper is a regular file itself, not a
// link the caller would still have to follow.
func userAssertRegular(t *testing.T, path string) {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		t.Fatalf("accepted helper %q is not a regular file: %v %v", path, info, err)
	}
}
