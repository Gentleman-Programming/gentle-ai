// Package fsbusy retries one filesystem operation that fails because another
// process (an antivirus scan, the search indexer, a running program) briefly
// holds the file. Only Windows classifies such failures as transient; on every
// other platform the operation runs exactly once.
package fsbusy

import "time"

// Delays is the bounded backoff between attempts, about 2.6 s in total. It is
// the schedule the Gentle Shell installer already uses for the same failures.
var Delays = []time.Duration{100 * time.Millisecond, 250 * time.Millisecond, 500 * time.Millisecond, 750 * time.Millisecond, 1000 * time.Millisecond}

// Policy decides which errors are transient and how long to wait between
// attempts. The zero value is not usable; start from Default.
type Policy struct {
	Delays    []time.Duration
	Sleep     func(time.Duration)
	Transient func(error) bool
}

// Default is the production policy.
var Default = Policy{Delays: Delays, Sleep: time.Sleep, Transient: Transient}

// Do runs operation and retries it while it fails with a transient error, at
// most len(Delays) more times. A non-transient error returns at once, and a
// still-transient error after the last attempt is returned unchanged.
func (policy Policy) Do(operation func() error) error {
	err := operation()
	for _, delay := range policy.Delays {
		if err == nil || !policy.Transient(err) {
			return err
		}
		policy.Sleep(delay)
		err = operation()
	}
	return err
}

// Do runs operation under the Default policy.
func Do(operation func() error) error { return Default.Do(operation) }
