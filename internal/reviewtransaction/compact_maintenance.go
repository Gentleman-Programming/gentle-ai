package reviewtransaction

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

type CompactMaintenanceResult struct {
	Schema      string                         `json:"schema"`
	Operation   string                         `json:"operation"`
	LineageID   string                         `json:"lineage_id"`
	Binding     string                         `json:"binding"`
	Record      *CompactReclaimRecord          `json:"record,omitempty"`
	Replacement *CompactMaintenanceReplacement `json:"replacement,omitempty"`
}

func CompactMaintenance(ctx context.Context, repo, lineage, binding string, authorize func(context.Context, string) error, selectStart ...MaintenanceStartSelector) (CompactMaintenanceResult, error) {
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
	locks := map[string]*os.File{store: nil, maintenance: nil}
	// Pin the operation before inspection; a writer cannot switch routes.
	statePath := filepath.Join(dir, compactStateFileName)
	var abandon bool
	var stateFile string
	status := AuthorityStatusIncomplete
	var plan compactAbandonPlan
	var replacement *CompactMaintenanceReplacement
	current := func() string {
		if ctx.Err() != nil || ensureCanonicalReviewQuarantineRoot(base, quarantine) != nil {
			return ""
		}
		for path, held := range locks {
			if _, err := os.Lstat(path); os.IsNotExist(err) && held == nil {
				continue
			}
			key := maintenanceObject(path, false, false)
			if key == "" {
				return ""
			}
			if held != nil {
				info, err := held.Stat()
				if err != nil || key != maintenanceIdentity(held, info) {
					return ""
				}
			} else if l, exists := inventoryLock(AuthorityVersionCompact, "", path); exists && l.Status != AuthorityLockReleased {
				return ""
			}
		}
		directory := maintenanceObject(dir, true, !abandon)
		if directory == "" || abandon && maintenanceObject(statePath, false, false) != stateFile {
			return ""
		}
		report, err := InventoryAuthority(ctx, id.RepositoryRoot)
		// guard:population isolated-incomplete-residue fail-closed: Diagnostics can hide another entry.
		if err != nil || !report.Complete || len(report.Diagnostics) != 0 || !abandon && len(report.Entries) != 1 {
			return ""
		}
		var entry AuthorityInventoryEntry
		for _, candidate := range report.Entries {
			if candidate.Path == dir {
				if entry.Path != "" {
					return ""
				}
				entry = candidate
			}
		}
		if entry.Version != AuthorityVersionCompact || entry.LineageID != lineage || entry.Status != status {
			return ""
		}
		if held := locks[store] != nil; held && (len(report.Locks) != 1 || report.Locks[0].Status != AuthorityLockOwned) || !held && len(report.Locks) > 0 && report.Locks[0].Status != AuthorityLockReleased {
			return ""
		}
		worktree := maintenanceObject(id.RepositoryRoot, true, false)
		if abandon {
			plan, replacement = planMaintenanceAbandon(ctx, id.RepositoryRoot, base, id.RepositoryRef, entry, report.Entries, selectStart[0])
			if replacement == nil {
				return ""
			}
		}
		if worktree == "" || lease.Validate(ctx) != nil || maintenanceObject(dir, true, !abandon) != directory {
			return ""
		}
		if abandon {
			residue, err := compactAbandonResidue(dir)
			if err != nil || !pristineMaintenanceProof(plan.steps[0].proof, residue) || maintenanceObject(statePath, false, false) != stateFile {
				return ""
			}
			// Decoding alone cannot distinguish conflicting duplicate fields.
			_, canonical, encodeErr := makeCompactRecord(*plan.pristine)
			actual, readErr := readCompactRecordPayload(statePath)
			if encodeErr != nil || readErr != nil || !bytes.Equal(actual, canonical) {
				return ""
			}
			payload, err := json.Marshal(replacement)
			if err != nil {
				return ""
			}
			return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("review.abandon:%s:%s:%q:%s:%s:%s", id.RepositoryRef, worktree, dir, directory, stateFile, payload))))
		}
		return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("review.reclaim:%s:%s:%q:%s", id.RepositoryRef, worktree, dir, directory))))
	}
	if err := authorize(ctx, id.RepositoryRoot); err != nil {
		if errors.Is(err, ErrRDDDisabled) {
			return result, nil
		}
		return result, err
	}
	if len(selectStart) == 1 && selectStart[0] != nil && ensureCanonicalReviewQuarantineRoot(base, quarantine) == nil && maintenanceObject(dir, true, false) != "" {
		stateFile = maintenanceObject(statePath, false, false)
		if stateFile != "" {
			abandon, status = true, AuthorityStatusActive
		}
	}
	exact := current()
	marker := filepath.Join(quarantine, lineage+"-logical-"+exact)
	if _, err := os.Lstat(marker); !os.IsNotExist(err) || exact == "" || ctx.Err() != nil || binding != "" && binding != exact {
		return result, ctx.Err()
	}
	if binding == "" {
		result.Operation, result.Binding = "review.reclaim", exact
		if abandon {
			result.Operation, result.Replacement = "review.abandon", replacement
		}
		return result, nil
	}
	lock, err := acquireStoreLock(store)
	if err != nil {
		return result, err
	}
	defer lock.release()
	locks[store], locks[maintenance] = lock.file, lock.maintenance.lock.file
	check := func() error {
		if err := authorize(ctx, id.RepositoryRoot); err != nil {
			return err
		}
		if current() != binding && ctx.Err() == nil {
			return ErrConcurrentUpdate
		}
		return ctx.Err()
	}
	if err := check(); err != nil {
		return result, err
	}
	if abandon {
		audit, err := commitCompactAbandon(ctx, base, pristineMaintenanceRequest(lineage, plan.revision), plan)
		if audit.Status != "" {
			result.Operation, result.Binding, result.Record = "review.abandon", binding, &audit.CompactReclaimRecord
			if err == nil {
				result.Replacement = replacement
			}
		}
		return result, err
	}
	if err := mkdirAllSync(quarantine, 0755); err != nil {
		return result, err
	}
	parent, err := os.OpenRoot(quarantine)
	if err != nil {
		return result, err
	}
	defer parent.Close()
	opened, err := parent.Stat(".")
	live, statErr := os.Lstat(quarantine)
	if err != nil || statErr != nil || rarPathUnsafe(quarantine, live) || !os.SameFile(opened, live) {
		return result, ErrConcurrentUpdate
	}
	if err := errors.Join(parent.Mkdir(filepath.Base(marker), 0700), SyncReviewDirectory(quarantine)); err != nil {
		return result, err
	}
	// Anchor both exclusive writes to the same marker, never a redirected path.
	root, err := parent.OpenRoot(filepath.Base(marker))
	if err != nil {
		return result, err
	}
	defer root.Close()
	pinned, pinErr := root.Stat(".")
	validate := func() error {
		checkErr := check()
		live, err := os.Lstat(marker)
		if pinErr != nil || err != nil || rarPathUnsafe(marker, live) || !os.SameFile(pinned, live) {
			return ErrConcurrentUpdate
		}
		return errors.Join(checkErr, ctx.Err())
	}
	if err := validate(); err != nil {
		return result, err
	}
	record := CompactReclaimRecord{QuarantinePath: marker,
		Schema: CompactReclaimRecordSchema, Status: CompactReclaimPrepared, LineageID: lineage,
		Actor: "gentle-ai", Reason: "incomplete compact store maintenance", ReclaimedAt: time.Now().UTC(), SourcePath: dir, Residue: []string{},
	}
	evidence := make(map[*os.File][]byte)
	write := func() error {
		file, err := root.OpenFile("logical-"+record.Status+".json", os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if err != nil {
			return err
		}
		var encoded bytes.Buffer
		writeErr := json.NewEncoder(io.MultiWriter(file, &encoded)).Encode(record)
		evidence[file] = encoded.Bytes()
		return errors.Join(writeErr, file.Sync(), SyncReviewDirectory(marker))
	}
	closeEvidence := func(err error) error {
		for file := range evidence {
			err = errors.Join(err, file.Close())
		}
		return err
	}
	verify := func(phase string) error {
		if err := compactReclaimPhaseHook(ctx, phase, record); err != nil {
			return err
		}
		if err := validate(); err != nil {
			return err
		}
		for held, expected := range evidence {
			actual := make([]byte, len(expected)+1)
			n, readErr := held.ReadAt(actual, 0)
			info, statErr := held.Stat()
			entry, err := root.Lstat(filepath.Base(held.Name()))
			if readErr != io.EOF || !bytes.Equal(actual[:n], expected) || statErr != nil || err != nil || !entry.Mode().IsRegular() || !os.SameFile(info, entry) {
				return ErrConcurrentUpdate
			}
		}
		return ctx.Err()
	}
	if err := write(); err != nil {
		return result, closeEvidence(err)
	}
	prepared := record
	result.Operation, result.Binding, result.Record = "review.reclaim", binding, &prepared
	if err := compactReclaimPhaseHook(ctx, compactReclaimPhasePrepared, record); err != nil {
		return result, closeEvidence(err)
	}
	record.Status = CompactReclaimCommitted
	if err := verify(compactReclaimPhaseCommitted); err != nil {
		return result, closeEvidence(err)
	}
	// Exclusive creation can leave a partial file. Never claim prepared-only after this point.
	result.Record = nil
	if err = write(); err == nil {
		err = verify("published")
	}
	if err := closeEvidence(err); err != nil {
		return result, fmt.Errorf("maintenance publication uncertain: %w", err)
	}
	result.Record = &record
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
