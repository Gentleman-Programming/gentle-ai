//go:build linux || darwin

package shellinstaller

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
)

// userNixOSSystemBin is the NixOS system profile, where that distribution
// ships its system tools instead of /usr/bin (#6429).
const userNixOSSystemBin = "/run/current-system/sw/bin"

// userSystemToolDirs are the only directories a system tool the installer runs
// (setpriv, systemctl, systemd-run, busctl) is taken from, in order: the stock
// distribution directories, then the NixOS system profile. PATH is never
// consulted, so a user-controlled PATH entry cannot select a tool.
var userSystemToolDirs = []string{"/usr/bin", "/bin", userNixOSSystemBin}

// userSystemOwned reports whether an entry is owned by root. It is a seam for
// tests, which cannot create root-owned fixtures unprivileged.
var userSystemOwned = func(_ string, info os.FileInfo) bool {
	return info.Sys().(*syscall.Stat_t).Uid == 0
}

// QualifyCapabilityDrop resolves the trusted capability-clearing helper once
// and returns its physical path. Callers run exactly that path and never
// resolve the helper again.
func QualifyCapabilityDrop() (string, error) {
	return userSystemTool("setpriv")
}

// userSystemTool resolves the named system tool once from userSystemToolDirs
// and returns its physical path; callers run exactly that path.
func userSystemTool(name string) (string, error) {
	candidates := make([]string, 0, len(userSystemToolDirs))
	for _, dir := range userSystemToolDirs {
		candidates = append(candidates, filepath.Join(dir, name))
	}
	return userTrustedSystemHelper(name, candidates)
}

// userTrustedSystemHelper returns the physical path of the first candidate
// that qualifies as a system helper, or a refusal naming the tool and every
// candidate. This is not the supervisor custody check: that one accepts the
// current user's own files, which must never become a privileged helper.
func userTrustedSystemHelper(name string, candidates []string) (string, error) {
	var refusals []error
	for _, candidate := range candidates {
		resolved, err := userSystemExecutable(candidate)
		if err == nil {
			return resolved, nil
		}
		refusals = append(refusals, fmt.Errorf("%s: %w", candidate, err))
	}
	return "", fmt.Errorf("qualify system tool %s: no trusted %s among %s: %w", name, name, strings.Join(candidates, ", "), errors.Join(refusals...))
}

// userSystemExecutable returns the physical regular executable file path
// names, resolved by userSystemWalk.
func userSystemExecutable(path string) (string, error) {
	resolved, info, err := userSystemWalk(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return "", fmt.Errorf("not a regular executable file: %q mode=%v", resolved, info.Mode())
	}
	return resolved, nil
}

// userSystemDirectory returns the physical directory path names, resolved by
// userSystemWalk. Unlike an ancestor, the directory itself may not be
// group- or other-writable even when sticky: anything listed in it is trusted.
func userSystemDirectory(path string) (string, error) {
	resolved, info, err := userSystemWalk(path)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || info.Mode().Perm()&0022 != 0 {
		return "", fmt.Errorf("not a root-only directory: %q mode=%v", resolved, info.Mode())
	}
	return resolved, nil
}

// userSystemWalk resolves an absolute path component by component, as the
// kernel does, and returns the physical entry it names. Every entry the lookup
// crosses (each directory walked, each symlink followed and the final entry)
// must be owned by root, and no directory or file may be writable by group or
// other. Symlink permission bits are not checked: they carry no meaning, the
// containing directory does.
//
// Single exception: a root-owned sticky directory, such as the NixOS store
// (root:nixbld 1775), may be group- or other-writable when it is an ancestor,
// because the sticky bit stops anyone but root from renaming or removing the
// root-owned entries below it. Callers refuse it as the final entry.
//
// Since everything on the returned path can be changed only by root, using it
// later reaches the entry qualified here.
func userSystemWalk(path string) (string, os.FileInfo, error) {
	if !filepath.IsAbs(path) {
		return "", nil, fmt.Errorf("not an absolute path: %q", path)
	}
	// info always describes resolved: after a symlink it is re-read for the
	// directory the lookup continues from, never left as the link's own.
	resolved, pending := "/", strings.Split(path, "/")
	info, err := userSystemEntry(resolved)
	for hops := 0; err == nil && len(pending) > 0; {
		component := pending[0]
		pending = pending[1:]
		if component == "" || component == "." {
			if !info.IsDir() {
				err = fmt.Errorf("not a directory: %q", resolved)
			}
			continue
		}
		next := filepath.Join(resolved, component)
		var entry os.FileInfo
		if entry, err = userSystemEntry(next); err != nil {
			break
		}
		if entry.Mode()&os.ModeSymlink == 0 {
			resolved, info = next, entry
			continue
		}
		// 40 bounds symlink loops like the Linux kernel's MAXSYMLINKS.
		if hops++; hops > 40 {
			return "", nil, fmt.Errorf("too many symlinks: %q", path)
		}
		target, readErr := os.Readlink(next)
		if readErr != nil {
			return "", nil, readErr
		}
		if filepath.IsAbs(target) {
			resolved = "/"
		}
		info, err = userSystemEntry(resolved)
		pending = append(strings.Split(target, "/"), pending...)
	}
	if err != nil {
		return "", nil, err
	}
	return resolved, info, nil
}

// userSystemEntry checks one entry userSystemWalk crosses.
func userSystemEntry(path string) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !userSystemOwned(path, info) {
		return nil, fmt.Errorf("not owned by root: %q", path)
	}
	stickyDir := info.IsDir() && info.Mode()&os.ModeSticky != 0
	if info.Mode()&os.ModeSymlink == 0 && info.Mode().Perm()&0022 != 0 && !stickyDir {
		return nil, fmt.Errorf("group- or other-writable: %q mode=%v", path, info.Mode())
	}
	return info, nil
}

// userUnitPath is the delegated unit's PATH: the fixed /usr/bin:/bin, plus the
// NixOS system profile only when it qualifies as a root-only directory under
// the same walk. Every program the unit runs is started by absolute path; the
// one lookup by name inside the unit is the launcher publication's check that
// no other `gentle-shell` or `gs` command is already on PATH, which must also
// see the system commands NixOS keeps in its profile (ghostscript's `gs`).
func userUnitPath(profile string) string {
	if _, err := userSystemDirectory(profile); err == nil {
		return "/usr/bin:/bin:" + profile
	}
	return "/usr/bin:/bin"
}

// userSystemPath is the system part of the PATH every private process the
// installer starts (Node bootstrap, provisioning, launch) runs with: on Linux
// the unit PATH, so a NixOS host finds its tools in the qualified profile; on
// other kernels the fixed /usr/bin:/bin. The bootstrap helper accepts exactly
// these two values and replaces any other.
func userSystemPath() string {
	if runtime.GOOS != "linux" {
		return "/usr/bin:/bin"
	}
	return userUnitPath(userNixOSSystemBin)
}
