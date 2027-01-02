package reviewtransaction

import (
	"context"
	"errors"
	"testing"
)

func TestMaintenanceAbandonDispatchBoundary(t *testing.T) {
	for _, scenario := range []string{"historical", "disabled under lock", "changed under lock"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, repo := t.Context(), dispatchRepo(t)
			store := compactAtomicStartStore(t, repo, "before")
			request := compactAtomicStartFixture(t, repo, "before")
			request.State.RuntimeAgent = "pi"
			if scenario == "historical" {
				old := request.State
				old.InitialAtomicStart = &request.Binding
				old.CapturePhaseRevision, _ = deriveCompactCapturePhaseRevision(old)
				if _, err := store.Replace("", "review/start", old); err != nil {
					t.Fatal(err)
				}
			}
			start, err := store.CreateOrReplayAtomicStart(ctx, request)
			if err != nil {
				t.Fatal(err)
			}
			writeSnapshotFile(t, repo, "candidate.go", "package changed\n")
			selectStart := func(context.Context, string, CompactState, Snapshot) string { return "after" }
			calls := 0
			authorize := func(context.Context, string) error {
				calls++
				if calls == 3 {
					if lock, err := acquireLocalStoreLock(store.lockPath); !errors.Is(err, ErrConcurrentUpdate) {
						if lock != nil {
							lock.release()
						}
						t.Fatalf("expected dispatch lock: %v", err)
					}
					if scenario == "disabled under lock" {
						return ErrRDDDisabled
					}
					writeSnapshotFile(t, repo, "candidate.go", "package again\n")
				}
				return nil
			}
			offer, err := CompactMaintenance(ctx, repo, "before", "", authorize, selectStart)
			if err != nil || (offer.Binding == "") != (scenario == "historical") {
				t.Fatalf("offer: %+v %v", offer, err)
			}
			if scenario != "historical" {
				want := ErrConcurrentUpdate
				if scenario == "disabled under lock" {
					want = ErrRDDDisabled
				}
				got, err := CompactMaintenance(ctx, repo, "before", offer.Binding, authorize, selectStart)
				if !errors.Is(err, want) || got.Record != nil || calls != 3 {
					t.Fatalf("execution: %+v %v calls=%d", got, err, calls)
				}
			}
			if after, err := store.Load(); err != nil || after.Revision != start.Record.Revision {
				t.Fatalf("lost authority: %v", err)
			}
		})
	}
}
