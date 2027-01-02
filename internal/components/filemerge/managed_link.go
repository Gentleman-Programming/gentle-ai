package filemerge

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ResolveManagedPath returns the file a managed config mutation of path must
// read and write. A path that is not a symlink is returned unchanged, so its
// callers keep their previous behavior.
//
// A symlink (a stow or dotfiles layout, issue #306) resolves to its final
// target, but only when that target is an existing regular file inside root,
// the home or workspace directory the mutation was asked to configure. A link
// checked into a cloned workspace therefore cannot redirect a workspace
// install to a file in the user's home.
//
// WriteFileAtomic itself keeps refusing symlinks. Callers opt in by resolving
// once and then using the returned path for both the read and the write, which
// preserves the link, keeps the target's permissions, and stops a link that is
// retargeted in between from receiving content merged from another file.
//
// Do not use this for writers that replace a shared prompt as a whole: through
// a link they would discard what other tools keep in that file.
//
// OpenCode and Kilocode settings must be regular files for every command, so a
// link at opencode.json, opencode.jsonc or one of Kilocode's supported settings
// names (kilo.jsonc, kilo.json, config.json) is always refused.
func ResolveManagedPath(root, path string) (string, error) {
	target, err := ResolveLinkWithin(root, path)
	if name := filepath.Base(path); err == nil && target != path && isOpenCodeFamilySettingsName(name) {
		return "", fmt.Errorf("refusing to follow symlink %q: OpenCode and Kilocode settings must be a regular file", path)
	}
	return target, err
}

func isOpenCodeFamilySettingsName(name string) bool {
	switch name {
	case "opencode.json", "opencode.jsonc", "kilo.json", "kilo.jsonc", "config.json":
		return true
	}
	return false
}

// ResolveLinkWithin is ResolveManagedPath without its per-file policy. Restore
// uses it, because a backup may hold a linked file that no command edits.
func ResolveLinkWithin(root, path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		// The writer reports any stat failure with its own context.
		return path, nil
	}
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", fmt.Errorf("refusing to follow symlink %q: %w", path, err)
	}
	targetInfo, err := os.Lstat(target)
	if err != nil {
		return "", fmt.Errorf("refusing to follow symlink %q: %w", path, err)
	}
	if !targetInfo.Mode().IsRegular() {
		return "", fmt.Errorf("refusing to follow symlink %q: target %q is not a regular file", path, target)
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", fmt.Errorf("refusing to follow symlink %q: resolve %q: %w", path, root, err)
	}
	rel, err := filepath.Rel(realRoot, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("refusing to follow symlink %q: target %q is outside %q", path, target, root)
	}
	return target, nil
}

// ManagedTarget is ResolveManagedPath for mutations that may turn out to be
// no-ops. A refused link yields path itself: reads behave as they did before
// links were supported, and if there is something to write WriteFileAtomic
// refuses the link.
func ManagedTarget(root, path string) string {
	target, err := ResolveManagedPath(root, path)
	if err != nil {
		return path
	}
	return target
}
