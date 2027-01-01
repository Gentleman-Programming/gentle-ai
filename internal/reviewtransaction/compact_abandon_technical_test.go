package reviewtransaction

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestTechnicalAbandonAuditsAndReplaysOnlyProviderAction(t *testing.T) {
	ctx := context.Background()
	repo := initSnapshotRepo(t)
	writeSnapshotFile(t, repo, "tracked.txt", "candidate\n")
	record, store := pristineReviewingFixture(t, repo, "technical-abandon")
	writeSnapshotFile(t, repo, "tracked.txt", "changed\n")
	before, err := os.ReadFile(store.StatePath())
	if err != nil {
		t.Fatal(err)
	}
	lineage := record.State.LineageID
	human := abandonFixtureRequest(record)
	human.ExpectedRevision = record.Revision
	if _, err := AbandonCompactStore(ctx, repo, human); err == nil {
		t.Fatal("human path bypassed binding")
	}
	got, err := AbandonPristineCompactStore(ctx, repo, lineage, record.Revision)
	if err != nil {
		t.Fatal(err)
	}
	proof := got.Abandonment
	if got.Status != CompactReclaimCommitted || got.Actor != "gentle-ai" || got.Reason != "pristine_maintenance" || got.ReclaimedAt.IsZero() || len(got.Cascaded) != 0 ||
		proof == nil || proof.Schema != "gentle-ai.review-pristine-maintenance/v1" || proof.AuthorizationBinding != "" || proof.LineageID != lineage || proof.Revision != record.Revision || proof.SnapshotIdentity != record.State.InitialSnapshot.Identity || proof.DiscardedWork.Unverifiable || proof.DiscardedWork.FindingsPresent || len(proof.DiscardedWork.CapturedLensResults) != 0 {
		t.Fatalf("incorrect maintenance audit: %+v, %+v", got, proof)
	}
	moved, err := os.ReadFile(filepath.Join(got.QuarantinePath, "residue", compactStateFileName))
	if err != nil || !bytes.Equal(moved, before) || !abandonEntryAbsent(t, repo, lineage) {
		t.Fatalf("quarantine did not preserve state: %v", err)
	}
	replay, err := AbandonPristineCompactStore(ctx, repo, lineage, record.Revision)
	if err != nil || !reflect.DeepEqual(replay, got) {
		t.Fatalf("replay = %+v, %v", replay, err)
	}
	if _, err := AbandonPristineCompactStore(ctx, repo, lineage, hash("b")); err == nil {
		t.Fatal("different revision replayed")
	}
	human.Actor, human.Reason = got.Actor, got.Reason
	human.MaintainerAuthorization = RenderCompactAbandonAuthorization(lineage, record.Revision, proof.SnapshotIdentity, got.Actor, got.Reason, proof.DiscardedWork)
	if _, err := AbandonCompactStore(ctx, repo, human); err == nil {
		t.Fatal("human path replayed maintenance")
	}
}

func TestTechnicalAbandonRefusesWithoutMovingAuthority(t *testing.T) {
	for _, name := range []string{"unchanged", "foreign", "rebuild error", "approved", "revision", "lock", "captured", "attempt", "journal", "linked state", "unreadable sibling", "corrupt", "correction", "cascade", "successor"} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			var repo, linked string
			if name == "foreign" {
				repo, linked = initRepositoryIdentityLeaseWorktree(t)
			} else {
				repo = initSnapshotRepo(t)
			}
			base, _, err := reviewAuthorityRoot(ctx, repo)
			if err != nil {
				t.Fatal(err)
			}
			var record CompactRecord
			var store CompactStore
			switch name {
			case "cascade", "successor":
				chain := recoveryChainFixture(t, repo, "blocked", 2)
				record = chain[0]
				if name == "successor" {
					record = chain[1]
				}
				store, err = CompactAuthoritativeStore(ctx, repo, record.State.LineageID)
				if err != nil {
					t.Fatal(err)
				}
			case "approved":
				writeSnapshotFile(t, repo, "tracked.txt", "candidate\n")
				record, store = approvedCompactFixture(t, repo, "blocked")
			case "correction":
				_, store, record = correctionRequiredAuthorityFixture(t, repo, "blocked")
			default:
				writeSnapshotFile(t, repo, "tracked.txt", "candidate\n")
				record, store = pristineReviewingFixture(t, repo, "blocked")
			}
			state := record.State
			switch name {
			case "foreign":
				repo = linked
			case "rebuild error":
				writeSnapshotFile(t, repo, ".git/index", "invalid index")
			case "revision":
				record.Revision = hash("b")
			case "lock":
				lock, err := acquireStoreLock(filepath.Join(base, "v2", "LOCK"))
				if err != nil {
					t.Fatal(err)
				}
				defer lock.release()
			case "captured", "attempt":
				if name == "captured" {
					captureCompactLens(t, store, state, 0)
				} else {
					ok, err := store.RecordUnachievableLensAttempt(ctx, CompactUnachievableLensAttemptRequest{
						ExpectedRevision: state.CapturePhaseRevision, TargetIdentity: state.InitialSnapshot.Identity,
						Lens: state.SelectedLenses[0], SelectedOrder: 0, SubjectHash: hash("a"), Reason: "relay_transport_bound_exceeded", Detail: "transport limit",
					})
					if err != nil || !ok {
						t.Fatalf("record attempt: %v", err)
					}
				}
				record, err = store.Load()
				if err != nil {
					t.Fatal(err)
				}
			case "journal":
				if err := os.WriteFile(filepath.Join(store.Dir, compactFinalizeJournalFileName), []byte("pending"), 0600); err != nil {
					t.Fatal(err)
				}
			case "linked state":
				outside := filepath.Join(t.TempDir(), compactStateFileName)
				if err := os.Rename(store.StatePath(), outside); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(outside, store.StatePath()); err != nil {
					t.Skipf("symlink unavailable: %v", err)
				}
			case "unreadable sibling":
				sibling := filepath.Join(base, "v2", "unknown")
				if err := os.Mkdir(sibling, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(sibling, compactStateFileName), []byte("{"), 0600); err != nil {
					t.Fatal(err)
				}
			case "corrupt":
				truncateCompactStateFile(t, store)
				record.Revision = compactAbandonUnavailable
			}
			if name != "unchanged" && name != "foreign" {
				writeSnapshotFile(t, repo, "tracked.txt", "drift\n")
			}
			before, err := os.ReadFile(store.StatePath())
			if err != nil {
				t.Fatal(err)
			}
			_, err = AbandonPristineCompactStore(ctx, repo, state.LineageID, record.Revision)
			if err == nil || name == "revision" && !errors.Is(err, ErrConcurrentUpdate) || name == "lock" && !errors.Is(err, ErrStoreLockContended) {
				t.Fatalf("refusal = %v", err)
			}
			after, err := os.ReadFile(store.StatePath())
			if err != nil || !bytes.Equal(before, after) {
				t.Fatalf("changed authority: %v", err)
			}
			if _, err := os.Stat(filepath.Join(base, "quarantine")); !os.IsNotExist(err) {
				t.Fatalf("unexpected quarantine: %v", err)
			}
		})
	}
}
