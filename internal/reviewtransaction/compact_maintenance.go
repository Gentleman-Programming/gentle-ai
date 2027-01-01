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
	current := func() string {
		if ctx.Err() != nil || ensureCanonicalReviewQuarantineRoot(base, quarantine) != nil {
			return ""
		}
		for _, path := range []string{store, maintenance} {
			if _, err := os.Lstat(path); os.IsNotExist(err) {
				continue
			}
			if maintenanceObject(path, false, false) == "" {
				return ""
			}
			if l, exists := inventoryLock(AuthorityVersionCompact, "", path); exists && l.Status != AuthorityLockReleased {
				return ""
			}
		}
		directory := maintenanceObject(dir, true, true)
		if directory == "" {
			return ""
		}
		report, err := InventoryAuthority(ctx, id.RepositoryRoot)
		// guard:population isolated-incomplete-residue fail-closed: Diagnostics can hide another entry.
		if err != nil || !report.Complete || len(report.Diagnostics) != 0 || len(report.Entries) != 1 {
			return ""
		}
		entry := report.Entries[0]
		if entry.Version != AuthorityVersionCompact || entry.Path != dir || entry.Status != AuthorityStatusIncomplete {
			return ""
		}
		if len(report.Locks) > 0 && report.Locks[0].Status != AuthorityLockReleased {
			return ""
		}
		worktree := maintenanceObject(id.RepositoryRoot, true, false)
		if worktree == "" || lease.Validate(ctx) != nil || maintenanceObject(dir, true, true) != directory {
			return ""
		}
		return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("review.reclaim:%s:%s:%q:%s", id.RepositoryRef, worktree, dir, directory))))
	}
	if err := authorize(ctx, id.RepositoryRoot); err != nil {
		if errors.Is(err, ErrRDDDisabled) {
			return result, nil
		}
		return result, err
	}
	exact := current()
	marker := filepath.Join(quarantine, lineage+"-logical-"+exact)
	if _, err := os.Lstat(marker); !os.IsNotExist(err) || exact == "" || ctx.Err() != nil {
		return result, ctx.Err()
	}
	result.Operation, result.Binding = "review.reclaim", exact
	return result, nil
}

func maintenanceObject(path string, directory, empty bool) string {
	before, err := os.Lstat(path)
	if err != nil || rarPathUnsafe(path, before) || (directory && !before.IsDir()) || (!directory && !before.Mode().IsRegular()) {
		return ""
	}
	file, err := openRARPathNoFollow(path, directory)
	if err != nil {
		return ""
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !os.SameFile(info, before) {
		return ""
	}
	key := maintenanceIdentity(file, info)
	if !empty || key == "" {
		return key
	}
	if _, err := file.Readdirnames(1); err != io.EOF {
		return ""
	}
	return fmt.Sprintf("%s:%d", key, info.ModTime().UnixNano())
}
