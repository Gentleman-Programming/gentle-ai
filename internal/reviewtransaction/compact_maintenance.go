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
	"slices"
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
	if err := authorize(ctx, id.RepositoryRoot); err != nil {
		if errors.Is(err, ErrRDDDisabled) {
			return result, nil
		}
		return result, err
	}
	// Pin the operation before inspection; a writer cannot switch routes.
	var abandon *maintenanceAbandon
	if _, err := os.Lstat(filepath.Join(dir, compactStateFileName)); err == nil && len(selectStart) == 1 {
		abandon = &maintenanceAbandon{selectStart: selectStart[0]}
	}
	exact, err := maintenanceBinding(ctx, lease, dir, quarantine, store, maintenance, nil, abandon)
	// guard:population maintenance-identified-target fail-closed: require a verified binding before marker admission.
	if err != nil || exact == "" {
		return result, err
	}
	marker := filepath.Join(quarantine, lineage+"-logical-"+exact)
	// guard:population maintenance-fresh-offer fail-closed: require a live, identified target, a provably absent marker and an exact match for any supplied binding.
	if _, err := os.Lstat(marker); !os.IsNotExist(err) || ctx.Err() != nil || binding != "" && binding != exact {
		return result, ctx.Err()
	}
	if binding == "" {
		result.Operation, result.Binding = "review.reclaim", exact
		if abandon != nil {
			result.Operation, result.Replacement = "review.abandon", abandon.replacement
		}
		return result, nil
	}
	lock, err := acquireStoreLock(store)
	if err != nil {
		return result, err
	}
	defer lock.release()
	owned := map[string]*os.File{store: lock.file, maintenance: lock.maintenance.lock.file}
	check := func() error {
		// guard:population maintenance-reauthorization fail-closed: require fresh mutation authorization for the repository root under lock.
		if err := authorize(ctx, id.RepositoryRoot); err != nil {
			return err
		}
		current, err := maintenanceBinding(ctx, lease, dir, quarantine, store, maintenance, owned, abandon)
		if err != nil {
			return err
		}
		// guard:population maintenance-locked-target fail-closed: the eligible target under lock must still match the supplied binding.
		if current != binding && ctx.Err() == nil {
			return ErrConcurrentUpdate
		}
		return ctx.Err()
	}
	if err := check(); err != nil {
		return result, err
	}
	if abandon != nil {
		return abandon.commit(ctx, base, binding, result)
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
	// guard:population maintenance-quarantine-parent fail-closed: the safe live quarantine path must identify the opened parent directory.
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
		// guard:population maintenance-marker-root fail-closed: the safe live marker path must identify the pinned marker directory.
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
			// guard:population maintenance-audit-evidence fail-closed: each held audit file must read back the exact encoded bytes through EOF and still match its regular file entry in the marker.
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

func maintenanceBinding(ctx context.Context, lease *RepositoryIdentityLease, dir, quarantine, store, maintenance string, owned map[string]*os.File, abandon *maintenanceAbandon) (result string, err error) {
	id := lease.Identity()
	base := reviewAuthorityRootIn(id.GitCommonDir)
	// guard:population maintenance-quarantine-root fail-closed: inspect only a canonical quarantine location while the request is live.
	if ctx.Err() != nil || ensureCanonicalReviewQuarantineRoot(base, quarantine) != nil {
		return result, ctx.Err()
	}
	locks := map[string]*os.File{store: nil, maintenance: nil}
	for _, path := range []string{store, maintenance} {
		before, err := os.Lstat(path)
		// guard:population maintenance-missing-lock fail-closed: only an unowned observation may accept absence.
		if os.IsNotExist(err) && owned == nil {
			continue
		}
		// guard:population maintenance-lock-file fail-closed: reject unsafe or non-regular paths before open; verify the handle before probing.
		if err != nil || rarPathUnsafe(path, before) || !before.Mode().IsRegular() {
			return result, ctx.Err()
		}
		if owned != nil {
			file := owned[path]
			// guard:population maintenance-held-lock fail-closed: match the live file to the execution handle without probing or closing it.
			if file == nil || !sameMaintenanceLock(file, before) {
				return result, ctx.Err()
			}
			locks[path] = file
			continue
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
		// guard:population maintenance-lock-state fail-closed: locks may be absent; every observed lock must be released.
		if lock, _ := inventoryOpenLock(AuthorityVersionCompact, "", path, file); lock.Status != AuthorityLockReleased {
			return result, ctx.Err()
		}
	}
	directory := maintenanceDirectory(dir, abandon == nil)
	// guard:population maintenance-residue-directory fail-closed: require an identifiable directory, empty unless abandoning, and no prepared batch before listing.
	if directory == "" || ensureNoPreparedCompactBatchReconciliation(base) != nil {
		return result, ctx.Err()
	}
	entries, err := os.ReadDir(filepath.Dir(dir))
	residue := slices.DeleteFunc(entries, func(e os.DirEntry) bool { return e.Name() == "LOCK" && e.Type().IsRegular() })
	listedLock := len(residue) != len(entries)
	// guard:population isolated-incomplete-residue fail-closed: require exactly the lineage directory and the store lock if observed.
	if err != nil || listedLock != (locks[store] != nil) ||
		len(residue) != 1 || residue[0].Name() != filepath.Base(dir) || !residue[0].IsDir() {
		return result, ctx.Err()
	}
	operation, evidence := "review.reclaim", ""
	if abandon != nil {
		operation, evidence = "review.abandon", abandon.inspect(ctx, id, base, dir)
		// guard:population maintenance-abandon-evidence fail-closed: require a complete pristine plan and replacement for the pinned route.
		if evidence == "" {
			return result, ctx.Err()
		}
	}
	worktree := maintenanceDirectory(id.RepositoryRoot, false)
	// guard:population maintenance-stable-target fail-closed: require a known worktree, valid lease and the same directory on reinspection.
	if worktree == "" || lease.Validate(ctx) != nil || maintenanceDirectory(dir, abandon == nil) != directory {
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
	exact := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s:%s:%s:%q:%s%s", operation, id.RepositoryRef, worktree, dir, directory, evidence))))
	return exact, nil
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
	// guard:population maintenance-state-absent fail-closed: require a missing state file, not just an empty listing or a denied lookup.
	if _, err := os.Lstat(filepath.Join(path, compactStateFileName)); !os.IsNotExist(err) {
		return ""
	}
	return fmt.Sprintf("%s:%d", key, info.ModTime().UnixNano())
}
