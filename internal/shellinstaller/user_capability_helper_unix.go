//go:build linux || darwin

package shellinstaller

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// userCapabilityDropCandidates are the only places the capability-clearing
// helper (util-linux setpriv) is taken from, in order: the stock distribution
// paths, then the NixOS system profile (#6429). PATH is never consulted, so a
// user-controlled PATH entry cannot select the helper.
var userCapabilityDropCandidates = []string{"/usr/bin/setpriv", "/bin/setpriv", "/run/current-system/sw/bin/setpriv"}

// userSystemOwned reports whether an entry is owned by root. It is a seam for
// tests, which cannot create root-owned fixtures unprivileged.
var userSystemOwned = func(_ string, info os.FileInfo) bool {
	return info.Sys().(*syscall.Stat_t).Uid == 0
}

// QualifyCapabilityDrop resolves the trusted capability-clearing helper once
// and returns its physical path. Callers run exactly that path and never
// resolve the helper again.
func QualifyCapabilityDrop() (string, error) {
	return userTrustedSystemHelper(userCapabilityDropCandidates)
}

// userTrustedSystemHelper returns the physical path of the first candidate
// that qualifies as a system helper, or a refusal naming every candidate. This
// is not the supervisor custody check: that one accepts the current user's own
// files, which must never become the privileged helper.
func userTrustedSystemHelper(candidates []string) (string, error) {
	var refusals []error
	for _, candidate := range candidates {
		resolved, err := userSystemExecutable(candidate)
		if err == nil {
			return resolved, nil
		}
		refusals = append(refusals, fmt.Errorf("%s: %w", candidate, err))
	}
	return "", fmt.Errorf("qualify capability-clearing helper: no trusted helper among %s: %w", strings.Join(candidates, ", "), errors.Join(refusals...))
}

// userSystemExecutable resolves an absolute path component by component and
// returns the physical regular file it names. Every entry the lookup crosses
// (each directory walked, each symlink followed and the final file) must be
// owned by root, and no directory or file may be writable by group or other;
// the final file must also be a regular executable file. Symlink permission
// bits are not checked: they carry no meaning, the containing directory does.
//
// Single exception: a root-owned sticky directory, such as the NixOS store
// (root:nixbld 1775), may be group- or other-writable when it is an ancestor,
// because the sticky bit stops anyone but root from renaming or removing the
// root-owned entries below it. It never qualifies the final file.
//
// Since everything on the returned path can be changed only by root, running
// it later executes the file qualified here.
func userSystemExecutable(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("not an absolute path: %q", path)
	}
	resolved, pending := "/", strings.Split(path, "/")
	info, err := userSystemEntry(resolved)
	for hops := 0; err == nil && len(pending) > 0; {
		component := pending[0]
		pending = pending[1:]
		if component == "" || component == "." {
			continue
		}
		next := filepath.Join(resolved, component)
		if info, err = userSystemEntry(next); err != nil {
			break
		}
		if info.Mode()&os.ModeSymlink == 0 {
			resolved = next
			continue
		}
		// 40 bounds symlink loops like the Linux kernel's MAXSYMLINKS.
		if hops++; hops > 40 {
			return "", fmt.Errorf("too many symlinks: %q", path)
		}
		target, readErr := os.Readlink(next)
		if readErr != nil {
			return "", readErr
		}
		if filepath.IsAbs(target) {
			resolved = "/"
		}
		pending = append(strings.Split(target, "/"), pending...)
	}
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return "", fmt.Errorf("not a regular executable file: %q mode=%v", resolved, info.Mode())
	}
	return resolved, nil
}

// userSystemEntry checks one entry userSystemExecutable crosses.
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
