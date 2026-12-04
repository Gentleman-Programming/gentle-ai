package reviewtransaction

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

var errStoreBusy = errors.New("access denied")

func injectStoreBusy(t *testing.T) *int {
	t.Helper()
	previous := storeBusyRetry
	sleeps := 0
	storeBusyRetry.Sleep = func(time.Duration) { sleeps++ }
	storeBusyRetry.Transient = func(err error) bool { return errors.Is(err, errStoreBusy) }
	t.Cleanup(func() { storeBusyRetry = previous })
	return &sleeps
}

func TestReplaceFileAtomicRetryingSucceedsAfterTransientAccessDenied(t *testing.T) {
	sleeps := injectStoreBusy(t)
	dir := t.TempDir()
	source, destination := filepath.Join(dir, "source"), filepath.Join(dir, "destination")
	if err := os.WriteFile(source, []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	attempts := 0
	previous := replaceFileAtomicOp
	replaceFileAtomicOp = func(from, to string) error {
		attempts++
		if attempts <= 2 {
			return errStoreBusy
		}
		return previous(from, to)
	}
	t.Cleanup(func() { replaceFileAtomicOp = previous })

	if err := replaceFileAtomicRetrying(source, destination); err != nil {
		t.Fatalf("replace error = %v", err)
	}
	if payload, err := os.ReadFile(destination); err != nil || string(payload) != "new" {
		t.Fatalf("destination = %q, %v", payload, err)
	}
	if attempts != 3 || *sleeps != 2 {
		t.Fatalf("attempts = %d, sleeps = %d; want 3 and 2", attempts, *sleeps)
	}
}

func TestReplaceFileAtomicRetryingReturnsOriginalErrorWhenPersistent(t *testing.T) {
	injectStoreBusy(t)
	previous := replaceFileAtomicOp
	attempts := 0
	replaceFileAtomicOp = func(string, string) error { attempts++; return errStoreBusy }
	t.Cleanup(func() { replaceFileAtomicOp = previous })

	if err := replaceFileAtomicRetrying("a", "b"); err != errStoreBusy {
		t.Fatalf("error = %v, want the original error", err)
	}
	if attempts != 6 {
		t.Fatalf("attempts = %d, want 6 (bounded)", attempts)
	}
}

func TestPublishNoReplaceRetryingRetriesTransientAccessDenied(t *testing.T) {
	injectStoreBusy(t)
	previous := publishNoReplaceOp
	attempts := 0
	publishNoReplaceOp = func(string, string) error {
		attempts++
		if attempts < 3 {
			return errStoreBusy
		}
		return nil
	}
	t.Cleanup(func() { publishNoReplaceOp = previous })

	if err := publishNoReplaceRetrying("a", "b"); err != nil || attempts != 3 {
		t.Fatalf("error = %v, attempts = %d; want nil after 3", err, attempts)
	}
}

func TestPublishNoReplaceRetryingDoesNotRetryExistingDestination(t *testing.T) {
	injectStoreBusy(t)
	previous := publishNoReplaceOp
	attempts := 0
	publishNoReplaceOp = func(string, string) error { attempts++; return os.ErrExist }
	t.Cleanup(func() { publishNoReplaceOp = previous })

	if err := publishNoReplaceRetrying("a", "b"); !errors.Is(err, os.ErrExist) || attempts != 1 {
		t.Fatalf("error = %v, attempts = %d; want exists after one attempt", err, attempts)
	}
}

func TestRemoveAllRetryingRetriesTransientAccessDenied(t *testing.T) {
	injectStoreBusy(t)
	dir := filepath.Join(t.TempDir(), "gone")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	previous := removeAllOp
	attempts := 0
	removeAllOp = func(path string) error {
		attempts++
		if attempts == 1 {
			return errStoreBusy
		}
		return previous(path)
	}
	t.Cleanup(func() { removeAllOp = previous })

	if err := removeAllRetrying(dir); err != nil || attempts != 2 {
		t.Fatalf("error = %v, attempts = %d", err, attempts)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dir still present: %v", err)
	}
}
