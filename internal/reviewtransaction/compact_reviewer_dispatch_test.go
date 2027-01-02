package reviewtransaction

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func dispatchRepo(t *testing.T) string {
	t.Helper()
	repo := initSnapshotRepo(t)
	writeSnapshotFile(t, repo, "candidate.go", "package candidate\n")
	gitSnapshot(t, repo, "add", "candidate.go")
	return repo
}

func TestReviewerDispatch(t *testing.T) {
	repo := dispatchRepo(t)
	store := compactAtomicStartStore(t, repo, "dispatch")
	request := compactAtomicStartFixture(t, repo, "dispatch")
	request.State.RuntimeAgent = "pi"
	start, err := store.CreateOrReplayAtomicStart(t.Context(), request)
	if err != nil || start.Record.State.ReviewerDispatch != ReviewerUnissued {
		t.Fatalf("new Pi start: %q %v", start.Record.State.ReviewerDispatch, err)
	}
	if _, err := store.ExportTransport(); err == nil {
		t.Fatal("exported unissued authority")
	}
	unissued := CompactTransport{Schema: CompactTransportSchema, Record: start.Record}
	if err := WriteCompactTransportAtomic(filepath.Join(t.TempDir(), "transport.json"), unissued); err == nil {
		t.Fatal("accepted portable unissued authority")
	}
	capture := compactLensCaptureRequest(t, store, start.Record.State, 0)
	allow := func(context.Context, string) error { return nil }
	deny := func(context.Context, string) error {
		if lock, err := acquireLocalStoreLock(store.lockPath); !errors.Is(err, ErrConcurrentUpdate) {
			if lock != nil {
				lock.release()
			}
			t.Fatalf("authorization outside store lock: %v", err)
		}
		return context.Canceled
	}
	if err := store.RecordReviewerDispatch(t.Context(), start.Record, &capture.ArtifactSubject, deny); err != context.Canceled {
		t.Fatalf("denied dispatch: %v", err)
	}
	stale := capture.ArtifactSubject
	stale.AuthorityRevision = "stale"
	if err := store.RecordReviewerDispatch(t.Context(), start.Record, &stale, allow); !errors.Is(err, ErrConcurrentUpdate) {
		t.Fatalf("stale dispatch: %v", err)
	}
	if got, err := store.Load(); err != nil || got.Revision != start.Record.Revision {
		t.Fatalf("refusal consumed proof: %v", err)
	}
	done := make(chan error, 2)
	for range 2 {
		go func() {
			done <- store.RecordReviewerDispatch(t.Context(), start.Record, &capture.ArtifactSubject, allow)
		}()
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	if err := store.RecordReviewerDispatch(t.Context(), start.Record, &capture.ArtifactSubject, deny); err != context.Canceled {
		t.Fatalf("denied concurrent dispatch: %v", err)
	}
	replay, err := store.CreateOrReplayAtomicStart(t.Context(), request)
	if err != nil || !replay.Replayed || replay.Record.State.ReviewerDispatch != ReviewerIssued {
		t.Fatalf("dispatch replay: %q %v", replay.Record.State.ReviewerDispatch, err)
	}
	for _, mark := range []ReviewerDispatch{"", ReviewerUnissued, "invalid"} {
		next := replay.Record.State
		next.State, next.InvalidationReason, next.ReviewerDispatch = StateInvalidated, "obsolete", mark
		if _, err := store.Replace(replay.Record.Revision, "review/invalidate", next); !errors.Is(err, ErrInvalidSuccessor) {
			t.Fatalf("downgrade to %q: %v", mark, err)
		}
	}
	transport, err := store.ExportTransport()
	if err != nil {
		t.Fatal(err)
	}
	destination := dispatchRepo(t)
	gitSnapshot(t, destination, "commit", "-m", "deliver candidate")
	imported, err := ImportCompactTransport(t.Context(), destination, transport)
	if err != nil {
		t.Fatal(err)
	}
	if err := compactAtomicStartStore(t, destination, "dispatch").RecordReviewerDispatch(t.Context(), imported, &capture.ArtifactSubject, nil); err != nil {
		t.Fatalf("dispatch after import: %v", err)
	}
	if _, err := store.CaptureAdmittedReviewerResult(t.Context(), capture); err != nil {
		t.Fatalf("original capture no longer binds: %v", err)
	}
}

func TestReviewerDispatchHistoricalPiReplay(t *testing.T) {
	repo := dispatchRepo(t)
	store := compactAtomicStartStore(t, repo, "old-pi")
	request := compactAtomicStartFixture(t, repo, "old-pi")
	request.State.RuntimeAgent = "pi"
	old := request.State
	old.InitialAtomicStart = &request.Binding
	old.CapturePhaseRevision, _ = deriveCompactCapturePhaseRevision(old)
	revision, err := store.Replace("", "review/start", old)
	if err != nil {
		t.Fatal(err)
	}
	replay, err := store.CreateOrReplayAtomicStart(t.Context(), request)
	if err != nil || !replay.Replayed || replay.Record.Revision != revision || replay.Record.State.ReviewerDispatch != "" {
		t.Fatalf("retroactive opt-in: %v", err)
	}
	subject := compactLensCaptureRequest(t, store, old, 0).ArtifactSubject
	if err := store.RecordReviewerDispatch(t.Context(), replay.Record, &subject, nil); err != nil {
		t.Fatal(err)
	}
	if exported, err := store.ExportTransport(); err != nil || exported.Record.Revision != revision {
		t.Fatalf("historical record changed: %v", err)
	}
}
