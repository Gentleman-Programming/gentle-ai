package fsbusy

import (
	"errors"
	"io/fs"
	"testing"
	"time"
)

var errBusy = errors.New("busy")

func testPolicy(sleeps *[]time.Duration) Policy {
	return Policy{
		Delays:    Delays,
		Sleep:     func(delay time.Duration) { *sleeps = append(*sleeps, delay) },
		Transient: func(err error) bool { return errors.Is(err, errBusy) },
	}
}

func TestDoSucceedsWhenTransientErrorClearsAfterNAttempts(t *testing.T) {
	var sleeps []time.Duration
	calls := 0
	err := testPolicy(&sleeps).Do(func() error {
		calls++
		if calls <= 3 {
			return errBusy
		}
		return nil
	})
	if err != nil || calls != 4 || len(sleeps) != 3 {
		t.Fatalf("err = %v, calls = %d, sleeps = %v; want nil, 4, 3 sleeps", err, calls, sleeps)
	}
}

func TestDoReturnsOriginalErrorWhenTransientErrorPersists(t *testing.T) {
	var sleeps []time.Duration
	calls := 0
	err := testPolicy(&sleeps).Do(func() error { calls++; return errBusy })
	if err != errBusy {
		t.Fatalf("err = %v, want the original error unchanged", err)
	}
	if calls != len(Delays)+1 || len(sleeps) != len(Delays) {
		t.Fatalf("calls = %d, sleeps = %d; want %d and %d", calls, len(sleeps), len(Delays)+1, len(Delays))
	}
}

func TestDoReturnsNonTransientErrorImmediately(t *testing.T) {
	var sleeps []time.Duration
	calls := 0
	err := testPolicy(&sleeps).Do(func() error { calls++; return fs.ErrNotExist })
	if err != fs.ErrNotExist || calls != 1 || len(sleeps) != 0 {
		t.Fatalf("err = %v, calls = %d, sleeps = %d; want one attempt", err, calls, len(sleeps))
	}
}
