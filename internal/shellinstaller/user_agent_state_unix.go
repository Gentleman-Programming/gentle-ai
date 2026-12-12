//go:build linux || darwin

package shellinstaller

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// userCarryAgentState carries the operator state of a retired installation's
// agent into a freshly provisioned stage agent (Unix custody guards).
func userCarryAgentState(ctx context.Context, from, to string) error {
	if err := userCarryCustody(from, to); err != nil {
		return err
	}
	return userCarryAgentStateEntries(ctx, from, to)
}

// userCarryCustody requires a retired directory and its stage counterpart to be
// owned absolute directories.
func userCarryCustody(from, to string) error {
	if !privateHierarchyPath(from) || !privateHierarchyPath(to) {
		return privateError("refused", fmt.Errorf("agent state carry requires owned absolute paths: %q -> %q", from, to))
	}
	if err := privateNativeDirectory(from); err != nil {
		return privateError("refused", fmt.Errorf("retired agent %q is absent or not owned: %w", from, err))
	}
	if err := privateNativeDirectory(to); err != nil {
		return privateError("refused", fmt.Errorf("stage agent %q is absent or not owned: %w", to, err))
	}
	return nil
}

// userCarryStamp is what the carry saw of one entry of the retired tree.
type userCarryStamp struct {
	mode  fs.FileMode
	size  int64
	mtime time.Time
}

// userCarryWindow remembers what the carry copied out of the retired
// installation so a write made after the carry can be reported. Detection
// needs no lock: it compares the retired copy, after publication, with what
// was carried.
type userCarryWindow struct {
	destination string
	roots       []string
	stamps      map[string]userCarryStamp
	excluded    map[string]bool
}

// userCarryOperatorState carries the retired separate installation's agent
// (when carryAgent) and home, config and state into the stage root, then
// returns the window to check after publication.
func userCarryOperatorState(ctx context.Context, destination string, existing *userManifest, carryAgent bool, root, agent string, warn io.Writer) (*userCarryWindow, error) {
	window := &userCarryWindow{destination: destination, roots: userCarriedTreeRoots, stamps: map[string]userCarryStamp{}, excluded: map[string]bool{}}
	recorded, ok := userRecordedAgent(destination, existing)
	if !ok {
		return nil, nil // Nothing is carried, so nothing can be lost.
	}
	if carryAgent {
		userShellDetail(ctx, 4, 5, "Carrying the installation's operator state")
		if err := userCarryAgentState(ctx, recorded, agent); err != nil {
			return nil, fmt.Errorf("operator state carry: %w", err)
		}
	}
	// A reused SDK copied the agent into the stage earlier; the window covers it
	// too, snapshotted here, the nearest point after that copy.
	if rel, err := filepath.Rel(destination, recorded); err == nil && rel != ".." && !strings.HasPrefix(rel, "../") {
		window.roots = append([]string{rel}, window.roots...)
		window.excluded[rel+"/bin"] = true // Installer-owned, never carried.
	}
	left, err := userCarryInstallState(ctx, destination, root, warn, destination+".replaced-<UTC timestamp>")
	if err != nil {
		return nil, fmt.Errorf("operator home/config/state carry: %w", err)
	}
	for path := range left {
		window.excluded[path] = true
	}
	for path := range userCarrySkipped {
		window.excluded[path] = true
	}
	window.walk(destination, func(rel string, stamp userCarryStamp) { window.stamps[rel] = stamp }, func(rel string, err error) {
		// Without a baseline below rel, a later change there cannot be told
		// apart: say so now and leave rel out of the comparison.
		window.excluded[rel] = true
		delete(window.stamps, rel)
		fmt.Fprintf(warn, "Could not record %s before publication (%v); changes below it after the carry will not be reported\n", rel, err)
	})
	return window, nil
}

// carryEntryInfo reads one carried entry's metadata. It is a seam for tests
// that need the read to fail, which no portable fixture can force.
var carryEntryInfo = func(_ string, entry fs.DirEntry) (fs.FileInfo, error) {
	return entry.Info()
}

// walk visits every carried entry below base, skipping what the carry did not
// copy. A path that cannot be read goes to failed (when set) instead of being
// skipped silently; a missing carried root is not a failure.
func (w *userCarryWindow) walk(base string, visit func(rel string, stamp userCarryStamp), failed func(rel string, err error)) {
	for _, name := range w.roots {
		_ = filepath.WalkDir(filepath.Join(base, name), func(path string, entry fs.DirEntry, err error) error {
			rel, relErr := filepath.Rel(base, path)
			if relErr != nil {
				return nil
			}
			if err != nil {
				if failed != nil && !(rel == name && errors.Is(err, fs.ErrNotExist)) {
					failed(filepath.ToSlash(rel), err)
				}
				// A directory read can fail after returning some entries; do not
				// visit them below a path that was just reported as failed.
				if entry != nil && entry.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if w.excluded[filepath.ToSlash(rel)] {
				if entry.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			info, infoErr := carryEntryInfo(path, entry)
			if infoErr != nil {
				if failed != nil {
					failed(filepath.ToSlash(rel), infoErr)
				}
				// A directory that cannot be stamped must not be descended into:
				// its children would be stamped alone, and the report would call
				// them removed after the carry.
				if entry.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			stamp := userCarryStamp{mode: info.Mode().Type()}
			if !info.IsDir() { // A directory's own size and mtime follow its entries.
				stamp.size, stamp.mtime = info.Size(), info.ModTime()
			}
			visit(filepath.ToSlash(rel), stamp)
			return nil
		})
	}
}

// report prints one line per carried entry of the published backup that
// differs from what was carried: changed, created or removed after the carry.
// The update has already succeeded; the lines only name where the newer copy
// lives.
func (w *userCarryWindow) report(backup string, warn io.Writer) {
	if w == nil {
		return
	}
	// A carried root missing from an existing backup is a removal; a missing
	// backup is not, it only means nothing can be compared.
	if info, err := os.Stat(backup); err != nil || !info.IsDir() {
		fmt.Fprintf(warn, "Could not check the carried state for changes after the carry: the replaced installation %s is unavailable (%v)\n", backup, err)
		return
	}
	seen := map[string]bool{}
	var unchecked []string
	w.walk(backup, func(rel string, now userCarryStamp) {
		seen[rel] = true
		then, carried := w.stamps[rel]
		switch {
		case !carried:
			fmt.Fprintf(warn, "Created after the carry: %s is not in the published installation; the copy remains in %s\n", rel, filepath.Join(backup, rel))
		case then.mode != now.mode || then.size != now.size || !then.mtime.Equal(now.mtime):
			fmt.Fprintf(warn, "Changed after the carry: %s in the published installation is older; the newer copy remains in %s\n", rel, filepath.Join(backup, rel))
		}
	}, func(rel string, err error) {
		unchecked = append(unchecked, rel)
		fmt.Fprintf(warn, "Could not check %s for changes after the carry (%v); compare it with %s\n", rel, err, filepath.Join(backup, rel))
	})
	for rel := range w.stamps {
		if !seen[rel] && !userCarryBelowAny(rel, unchecked) {
			fmt.Fprintf(warn, "Removed after the carry: %s is still in the published installation; the removal is only in %s\n", rel, backup)
		}
	}
}

// userReportCarryWindow compares the carried state with the backup the
// publication actually retired.
func userReportCarryWindow(window *userCarryWindow, destination string, warn io.Writer) {
	if window == nil {
		return
	}
	// Without the backup the publication retired there is nothing to compare
	// with: warn instead of comparing against a path that does not exist.
	published, err := userReadInstallationManifest(destination)
	if err != nil || published.Replaced == "" {
		fmt.Fprintf(warn, "Could not check the carried state for changes after the carry: the replaced installation is unknown (%v); compare it with the newest %s.replaced-* backup\n", err, destination)
		return
	}
	window.report(published.Replaced, warn)
}

// userCarryBelowAny reports whether rel is one of roots or below one of them.
func userCarryBelowAny(rel string, roots []string) bool {
	for _, root := range roots {
		if rel == root || strings.HasPrefix(rel, root+"/") {
			return true
		}
	}
	return false
}
