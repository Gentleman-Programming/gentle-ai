package backup

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Issue #306: restoring a symlinked config file writes the file it names and
// keeps the link, and an entry that cannot be restored does not stop the rest.
func TestRestoreFollowsSymlinkAndContinuesPastFailures(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	previousBackupRoot := BackupRootFn
	BackupRootFn = func() (string, error) { return filepath.Join(home, ".gentle-ai", "backups"), nil }
	t.Cleanup(func() { BackupRootFn = previousBackupRoot })
	write := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(path string) string {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	outside := filepath.Join(base, "outside.md")
	target := filepath.Join(home, "dotfiles", "CLAUDE.md")
	escape := filepath.Join(home, ".a-escape.md") // directly under the root
	blocked := filepath.Join(home, ".b", "blocked.md")
	linked := filepath.Join(home, ".claude", "CLAUDE.md")
	last := filepath.Join(home, ".z", "last.md")
	for _, path := range []string{outside, target, escape, blocked, linked, last} {
		write(path, "before")
	}
	for _, link := range []struct{ target, path string }{{outside, escape}, {target, linked}} {
		if err := os.Remove(link.path); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(link.target, link.path); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
	}
	paths := []string{escape, blocked, linked, last}
	for _, compressed := range []bool{true, false} {
		manifest, err := NewSnapshotter().Create(filepath.Join(home, ".gentle-ai", "backups", "one"), paths)
		if err != nil {
			t.Fatal(err)
		}
		if !compressed {
			temp := filepath.Join(home, ".gentle-ai", "backups", "plain")
			if _, err := ExtractArchive(filepath.Join(manifest.RootDir, ArchiveFilename), temp); err != nil {
				t.Fatal(err)
			}
			manifest.Compressed = false
			for i := range manifest.Entries {
				manifest.Entries[i].SnapshotPath = filepath.Join(temp, filepath.FromSlash(manifest.Entries[i].SnapshotPath))
			}
		}
		for _, path := range []string{outside, target, last} {
			write(path, "after")
		}
		if err := os.Remove(blocked); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(blocked, "child"), 0o755); err != nil {
			t.Fatal(err)
		}
		err = (RestoreService{Roots: []string{home}}).Restore(manifest)
		if err == nil || !strings.Contains(err.Error(), "escape.md") || !strings.Contains(err.Error(), "blocked.md") {
			t.Fatalf("compressed=%v: Restore() error = %v; want both failed entries named", compressed, err)
		}
		if got := read(outside); got != "after" {
			t.Fatalf("compressed=%v: file outside home was written: %q", compressed, got)
		}
		if got := read(last); got != "before" || read(target) != "before" {
			t.Fatalf("compressed=%v: last = %q, target = %q; want both restored", compressed, got, read(target))
		}
		if link, err := os.Readlink(linked); err != nil || link != target {
			t.Fatalf("compressed=%v: link = %q, %v", compressed, link, err)
		}
		if err := os.RemoveAll(blocked); err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{outside, target, blocked, last} {
			write(path, "before")
		}
	}
}

// A link created or retargeted after the backup names a file the backup never
// recorded, so a restore must not overwrite it.
func TestRestoreRefusesLinkTheBackupDidNotRecord(t *testing.T) {
	for _, wasLink := range []bool{true, false} {
		home := t.TempDir()
		path := filepath.Join(home, "config.md")
		original := filepath.Join(home, "original.md")
		unrelated := filepath.Join(home, "unrelated.md")
		for file, content := range map[string]string{original: "before", unrelated: "precious"} {
			if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if wasLink {
			if err := os.Symlink(original, path); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}
		} else if err := os.WriteFile(path, []byte("before"), 0o600); err != nil {
			t.Fatal(err)
		}
		manifest, err := NewSnapshotter().Create(filepath.Join(home, "backup"), []string{path})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(unrelated, path); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		err = (RestoreService{Roots: []string{home}}).Restore(manifest)
		if err == nil || !strings.Contains(err.Error(), "does not record") {
			t.Fatalf("wasLink=%v: Restore() error = %v; want refusal", wasLink, err)
		}
		if got, err := os.ReadFile(unrelated); err != nil || string(got) != "precious" {
			t.Fatalf("wasLink=%v: unrelated file = %q, %v", wasLink, got, err)
		}
	}
}
