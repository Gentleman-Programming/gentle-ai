package reviewtransaction

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

type CompactMaintenanceResult struct {
	Schema    string `json:"schema"`
	Operation string `json:"operation"`
	LineageID string `json:"lineage_id"`
	Binding   string `json:"binding"`
}

func CompactMaintenance(ctx context.Context, repo, lineage string, authorize func(context.Context, string) error) (CompactMaintenanceResult, error) {
	result := CompactMaintenanceResult{Schema: "gentle-ai.review-maintenance/v1", Operation: "none", LineageID: lineage}
	if err := validateLineageID(lineage); err != nil {
		return result, err
	}
	lease, err := OpenRepositoryIdentityLease(ctx, repo)
	if err != nil {
		return result, err
	}
	id := lease.Identity()
	base := reviewAuthorityRootIn(id.GitCommonDir)
	dir := filepath.Join(base, "v2", lineage)
	store, maintenance := filepath.Join(base, "v2", "LOCK"), compactMaintenanceLockPath(base)
	quarantine := filepath.Join(base, "quarantine")
	if err := authorize(ctx, id.RepositoryRoot); err != nil {
		if errors.Is(err, ErrRDDDisabled) {
			return result, nil
		}
		return result, err
	}
	// guard:population maintenance-quarantine-root fail-closed: inspect only a canonical quarantine location while the request is live.
	if ctx.Err() != nil || ensureCanonicalReviewQuarantineRoot(base, quarantine) != nil {
		return result, ctx.Err()
	}
	locks := map[string]*os.File{store: nil, maintenance: nil}
	checked := []AuthorityLockEvidence{}
	for _, path := range []string{store, maintenance} {
		before, err := os.Lstat(path)
		if os.IsNotExist(err) {
			continue
		}
		// guard:population maintenance-lock-file fail-closed: never open an unsafe or non-regular lock.
		if err != nil || rarPathUnsafe(path, before) || !before.Mode().IsRegular() {
			return result, ctx.Err()
		}
		file, err := openRARPathNoFollow(path, false)
		if err != nil {
			return result, ctx.Err()
		}
		defer file.Close()
		locks[path] = file
		if !sameMaintenanceLock(file, before) {
			return result, ctx.Err()
		}
		// guard:population maintenance-lock-state fail-closed: locks may be absent; every existing lock must be released.
		if lock, _ := inventoryOpenLock(AuthorityVersionCompact, "", path, file); lock.Status != AuthorityLockReleased {
			return result, ctx.Err()
		} else if path == store {
			checked = append(checked, lock)
		}
	}
	directory := maintenanceDirectory(dir, true)
	// guard:population maintenance-residue-directory fail-closed: require an identifiable, empty directory, never a partial file or alias.
	if directory == "" {
		return result, ctx.Err()
	}
	report, err := inventoryAuthority(ctx, id.RepositoryRoot, checked)
	// guard:population isolated-incomplete-residue fail-closed: require exactly one entry in a complete inventory without diagnostics.
	if err != nil || !report.Complete || len(report.Diagnostics) != 0 || len(report.Entries) != 1 {
		return result, ctx.Err()
	}
	// guard:population maintenance-residue-entry fail-closed: only the requested compact path in incomplete state is eligible.
	if entry := report.Entries[0]; entry.Version != AuthorityVersionCompact || entry.Path != dir || entry.Status != AuthorityStatusIncomplete {
		return result, ctx.Err()
	}
	worktree := maintenanceDirectory(id.RepositoryRoot, false)
	// guard:population maintenance-stable-target fail-closed: require a known worktree, valid lease and the same empty directory on reinspection.
	if worktree == "" || lease.Validate(ctx) != nil || maintenanceDirectory(dir, true) != directory {
		return result, ctx.Err()
	}
	for path, file := range locks {
		live, err := os.Lstat(path)
		if file == nil && os.IsNotExist(err) {
			continue
		}
		// guard:population maintenance-inventory-lock fail-closed: each lock must remain absent or match its retained handle.
		if file == nil || err != nil || rarPathUnsafe(path, live) || !sameMaintenanceLock(file, live) {
			return result, ctx.Err()
		}
	}
	exact := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("review.reclaim:%s:%s:%q:%s", id.RepositoryRef, worktree, dir, directory))))
	marker := filepath.Join(quarantine, lineage+"-logical-"+exact)
	// guard:population maintenance-fresh-offer fail-closed: offer only a live, identified target whose marker is provably absent.
	if _, err := os.Lstat(marker); !os.IsNotExist(err) || ctx.Err() != nil {
		return result, ctx.Err()
	}
	result.Operation, result.Binding = "review.reclaim", exact
	return result, nil
}

func sameMaintenanceLock(file *os.File, live os.FileInfo) bool {
	info, err := file.Stat()
	// guard:population maintenance-lock-identity fail-closed: require a regular, single-link handle identifying the inspected file.
	return err == nil && info.Mode().IsRegular() && os.SameFile(info, live) && maintenanceIdentity(file, info) != ""
}

func maintenanceDirectory(path string, empty bool) string {
	before, err := os.Lstat(path)
	// guard:population maintenance-object-kind fail-closed: accept only safe directories.
	if err != nil || rarPathUnsafe(path, before) || !before.IsDir() {
		return ""
	}
	file, err := openRARPathNoFollow(path, true)
	if err != nil {
		return ""
	}
	defer file.Close()
	info, err := file.Stat()
	// guard:population maintenance-opened-identity fail-closed: the opened handle must identify the object inspected before opening.
	if err != nil || !os.SameFile(info, before) {
		return ""
	}
	key := maintenanceIdentity(file, info)
	if !empty || key == "" {
		return key
	}
	// guard:population maintenance-empty-directory fail-closed: only immediate EOF proves emptiness; any entry or read error disqualifies it.
	if _, err := file.Readdirnames(1); err != io.EOF {
		return ""
	}
	return fmt.Sprintf("%s:%d", key, info.ModTime().UnixNano())
}
