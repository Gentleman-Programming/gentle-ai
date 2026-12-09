package reviewtransaction

import (
	"os"

	"github.com/gentleman-programming/gentle-ai/v5/internal/fsbusy"
)

// A review-store write can be refused for a moment on Windows while an
// antivirus scan or the search indexer holds the file (ERROR_ACCESS_DENIED,
// ERROR_SHARING_VIOLATION). Atomic replaces, content-addressed publishes and
// the frozen-context scratch cleanup retry through this one bounded policy;
// off Windows it never retries.
var storeBusyRetry = fsbusy.Default

// Seams over the platform operations, so tests can inject a transient failure.
var (
	replaceFileAtomicOp = replaceFileAtomic
	publishNoReplaceOp  = publishNoReplace
	removeAllOp         = os.RemoveAll
)

func replaceFileAtomicRetrying(source, destination string) error {
	return storeBusyRetry.Do(func() error { return replaceFileAtomicOp(source, destination) })
}

func publishNoReplaceRetrying(source, destination string) error {
	return storeBusyRetry.Do(func() error { return publishNoReplaceOp(source, destination) })
}

func removeAllRetrying(path string) error {
	return storeBusyRetry.Do(func() error { return removeAllOp(path) })
}
