package reviewtransaction

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// A candidate repo's local git config must not execute commands during review
// git operations (#6053). core.fsmonitor runs when git refreshes the index
// (diff/status/ls-files), so a repo that sets it to a marker-writing command
// must not produce the marker through a review git op.
func TestReviewGitNeutralizesRepoConfigExecution(t *testing.T) {
	requireSnapshotGit(t)
	repo := initSnapshotRepo(t)
	writeSnapshotFile(t, repo, "a.txt", "hi\n")
	gitSnapshot(t, repo, "add", "--", "a.txt")
	gitSnapshot(t, repo, "commit", "-m", "init")
	// A working-tree change makes `git diff` refresh the index, which invokes
	// the fsmonitor hook reliably (independent of the prior index state).
	writeSnapshotFile(t, repo, "a.txt", "changed\n")
	gitSnapshot(t, repo, "config", "core.fsmonitor", "sh -c 'touch FSMARKER'")
	marker := filepath.Join(repo, "FSMARKER")

	// Positive control: a plain git diff with the malicious config DOES execute
	// fsmonitor, proving the marker mechanism works and the test is not vacuous.
	gitSnapshot(t, repo, "diff")
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("positive control: fsmonitor did not execute even without the pin: %v", err)
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}

	// The review git op must neutralize fsmonitor: no marker may appear.
	if _, err := runGit(context.Background(), repo, nil, nil, "diff"); err != nil {
		t.Fatalf("runGit diff: %v", err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("candidate repo core.fsmonitor executed during a review git operation")
	}
}
