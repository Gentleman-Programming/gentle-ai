//go:build linux || darwin

package shellinstaller

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// carryWindowFixture builds a retired separate installation with one carried
// entry in agent/ and one in home/, carries it into a stage, and returns the
// window plus the retired root.
func carryWindowFixture(t *testing.T) (window *userCarryWindow, retired string) {
	t.Helper()
	retired, stage := stateCarryRoots(t)
	for _, root := range []string{retired, stage} {
		if err := os.MkdirAll(filepath.Join(root, "agent"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	stateCarryWrite(t, filepath.Join(retired, "agent", "auth.json"), "old", 0600)
	stateCarryWrite(t, filepath.Join(retired, "home", "note"), "old", 0600)
	stateCarryWrite(t, filepath.Join(retired, "home", "go", "cache"), "cache", 0600)
	window, err := userCarryOperatorState(context.Background(), retired, nil, true, stage, filepath.Join(stage, "agent"), &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	return window, retired
}

func TestUserCarryWindowReportsWritesAfterTheCarry(t *testing.T) {
	window, retired := carryWindowFixture(t)
	later := time.Now().Add(time.Hour)
	for _, name := range []string{"agent/auth.json", "home/note"} {
		path := filepath.Join(retired, name)
		if err := os.WriteFile(path, []byte("newer value"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, later, later); err != nil {
			t.Fatal(err)
		}
	}
	stateCarryWrite(t, filepath.Join(retired, "state", "created-later"), "x", 0600)
	stateCarryWrite(t, filepath.Join(retired, "home", "go", "cache"), "rebuilt cache", 0600)
	backup := retired + ".replaced-20260101T000000Z"
	if err := os.Rename(retired, backup); err != nil {
		t.Fatal(err)
	}
	var warn bytes.Buffer
	window.report(backup, &warn)
	for _, name := range []string{"agent/auth.json", "home/note", "state/created-later"} {
		want := filepath.Join(backup, name)
		if !strings.Contains(warn.String(), want) {
			t.Fatalf("warning does not name %s:\n%s", want, warn.String())
		}
	}
	if strings.Contains(warn.String(), "home/go") {
		t.Fatalf("a skipped cache was reported:\n%s", warn.String())
	}
}

func TestUserCarryWindowIsSilentWhenNothingChanged(t *testing.T) {
	window, retired := carryWindowFixture(t)
	backup := retired + ".replaced-20260101T000000Z"
	if err := os.Rename(retired, backup); err != nil {
		t.Fatal(err)
	}
	var warn bytes.Buffer
	window.report(backup, &warn)
	if warn.Len() != 0 {
		t.Fatalf("an unchanged carry warned:\n%s", warn.String())
	}
}

// A reused SDK copies the agent before provisioning; the window still covers
// it, so a write made after that copy is reported.
func TestUserCarryWindowCoversTheReusedAgent(t *testing.T) {
	retired, stage := stateCarryRoots(t)
	stateCarryWrite(t, filepath.Join(retired, "agent", "auth.json"), "old", 0600)
	window, err := userCarryOperatorState(context.Background(), retired, nil, false, stage, filepath.Join(stage, "agent"), &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	stateCarryWrite(t, filepath.Join(retired, "agent", "auth.json"), "newer value", 0600)
	backup := retired + ".replaced-20260101T000000Z"
	if err := os.Rename(retired, backup); err != nil {
		t.Fatal(err)
	}
	var warn bytes.Buffer
	window.report(backup, &warn)
	if want := filepath.Join(backup, "agent/auth.json"); !strings.Contains(warn.String(), want) {
		t.Fatalf("reused agent write not reported (want %s):\n%s", want, warn.String())
	}
}

func TestUserCarryWindowWithoutRecordedAgentReportsNothing(t *testing.T) {
	retired, stage := stateCarryRoots(t)
	window, err := userCarryOperatorState(context.Background(), retired, nil, true, stage, filepath.Join(stage, "agent"), &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	stateCarryWrite(t, filepath.Join(retired, "home", "note"), "x", 0600)
	backup := retired + ".replaced-20260101T000000Z"
	if err := os.Rename(retired, backup); err != nil {
		t.Fatal(err)
	}
	var warn bytes.Buffer
	window.report(backup, &warn)
	if warn.Len() != 0 {
		t.Fatalf("nothing was carried, yet the report says:\n%s", warn.String())
	}
}

// An unreadable backup directory is reported as unchecked, not silently
// skipped, and its carried entries are not claimed as removed.
func TestUserCarryWindowReportsUnreadableBackupSubtree(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads directories without read permission")
	}
	window, retired := carryWindowFixture(t)
	stateCarryWrite(t, filepath.Join(retired, "agent", "created-later"), "x", 0600)
	backup := retired + ".replaced-20260101T000000Z"
	if err := os.Rename(retired, backup); err != nil {
		t.Fatal(err)
	}
	locked := filepath.Join(backup, "agent")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0700) })
	var warn bytes.Buffer
	window.report(backup, &warn)
	if !strings.Contains(warn.String(), "Could not check agent") {
		t.Fatalf("unreadable subtree not reported:\n%s", warn.String())
	}
	if strings.Contains(warn.String(), "Removed after the carry: agent/auth.json") {
		t.Fatalf("unchecked entry claimed as removed:\n%s", warn.String())
	}
}

// Without the replaced path from the published manifest the comparison is not
// run against a placeholder backup; one warning says it could not be checked.
func TestUserCarryWindowWithoutPublishedBackupWarnsOnce(t *testing.T) {
	window, retired := carryWindowFixture(t)
	var warn bytes.Buffer
	userReportCarryWindow(window, retired, &warn)
	if strings.Contains(warn.String(), "Removed after the carry") || !strings.Contains(warn.String(), "Could not check the carried state") {
		t.Fatalf("want one comparison-failure warning:\n%s", warn.String())
	}
}

// A carried path that cannot be read while the baseline is taken is reported,
// so a later change below it is not silently missed.
func TestUserCarryWindowReportsUnreadableBaselinePath(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads directories without read permission")
	}
	retired, stage := stateCarryRoots(t)
	stateCarryWrite(t, filepath.Join(retired, "agent", "sessions", "one.jsonl"), "x", 0600)
	locked := filepath.Join(retired, "agent", "sessions")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0700) })
	var warn bytes.Buffer
	// A reused SDK: the agent was copied earlier, so only the baseline reads it.
	if _, err := userCarryOperatorState(context.Background(), retired, nil, false, stage, filepath.Join(stage, "agent"), &warn); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(warn.String(), "agent/sessions") {
		t.Fatalf("unreadable baseline path not reported:\n%s", warn.String())
	}
}

// A backup that no longer exists is one comparison failure, not a removal of
// every carried entry.
func TestUserCarryWindowMissingBackupWarnsOnce(t *testing.T) {
	window, retired := carryWindowFixture(t)
	var warn bytes.Buffer
	window.report(retired+".replaced-gone", &warn)
	if strings.Contains(warn.String(), "Removed after the carry") || !strings.Contains(warn.String(), "Could not check the carried state") {
		t.Fatalf("want one comparison-failure warning:\n%s", warn.String())
	}
}

// Entries whose metadata cannot be read while the baseline is taken (a
// listable but unsearchable directory) are reported, not silently dropped.
func TestUserCarryWindowReportsUnreadableBaselineMetadata(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads metadata without search permission")
	}
	retired, stage := stateCarryRoots(t)
	stateCarryWrite(t, filepath.Join(retired, "agent", "sessions", "one.jsonl"), "x", 0600)
	unsearchable := filepath.Join(retired, "agent", "sessions")
	if err := os.Chmod(unsearchable, 0400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(unsearchable, 0700) })
	var warn bytes.Buffer
	if _, err := userCarryOperatorState(context.Background(), retired, nil, false, stage, filepath.Join(stage, "agent"), &warn); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(warn.String(), "agent/sessions/one.jsonl") {
		t.Fatalf("unreadable baseline metadata not reported:\n%s", warn.String())
	}
}

// A directory whose metadata cannot be read is skipped whole: if access returns
// before the walk reaches it, its children must not be stamped and later
// reported as removed after the carry (#6364).
func TestUserCarryWindowSkipsChildrenOfAnUnreadableDirectory(t *testing.T) {
	retired, stage := stateCarryRoots(t)
	stateCarryWrite(t, filepath.Join(retired, "agent", "sessions", "one.jsonl"), "x", 0600)
	stateCarryWrite(t, filepath.Join(retired, "agent", "sessions", "nested", "two.jsonl"), "x", 0600)
	unreadable := filepath.Join(retired, "agent", "sessions")

	original := carryEntryInfo
	carryEntryInfo = func(path string, entry fs.DirEntry) (fs.FileInfo, error) {
		if path == unreadable {
			return nil, fs.ErrPermission
		}
		return entry.Info()
	}
	t.Cleanup(func() { carryEntryInfo = original })

	var warn bytes.Buffer
	window, err := userCarryOperatorState(context.Background(), retired, nil, false, stage, filepath.Join(stage, "agent"), &warn)
	if err != nil {
		t.Fatal(err)
	}
	if window == nil {
		t.Fatal("expected a carry window")
	}
	for rel := range window.stamps {
		if rel == "agent/sessions" || strings.HasPrefix(rel, "agent/sessions/") {
			t.Fatalf("stamped below an unreadable directory: %s", rel)
		}
	}
	if !window.excluded["agent/sessions"] {
		t.Fatalf("unreadable directory not excluded from the comparison: %v", window.excluded)
	}
	if !strings.Contains(warn.String(), "agent/sessions") {
		t.Fatalf("unreadable directory not reported:\n%s", warn.String())
	}
}
