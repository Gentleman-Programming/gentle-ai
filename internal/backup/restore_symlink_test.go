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

// linkedConfig creates home/.agent/config.md -> ../dotfiles/config.md.
func linkedConfig(t *testing.T) (home, link, target string) {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	link, target = filepath.Join(home, ".agent", "config.md"), filepath.Join(home, "dotfiles", "config.md")
	for _, dir := range []string{filepath.Dir(link), filepath.Dir(target)} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(target, []byte("before"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..", "dotfiles", "config.md"), link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	return home, link, target
}

// A link replaced by a regular file is no longer what the backup recorded.
func TestRestoreRefusesRegularFileThatReplacedRecordedLink(t *testing.T) {
	home, link, target := linkedConfig(t)
	manifest, err := NewSnapshotter().Create(filepath.Join(home, "backup"), []string{link})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	for path, content := range map[string]string{link: "precious", target: "after"} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	err = (RestoreService{Roots: []string{home}}).Restore(manifest)
	if err == nil || !strings.Contains(err.Error(), "does not record") {
		t.Fatalf("Restore() error = %v; want refusal", err)
	}
	for path, want := range map[string]string{link: "precious", target: "after"} {
		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Fatalf("%s = %q, %v; want %q", path, got, err, want)
		}
	}
}

// Rolling back an uninstall that removed a link must bring the link back, not
// leave a regular copy beside the file it named.
func TestRestoreRecreatesRemovedLink(t *testing.T) {
	home, link, target := linkedConfig(t)
	manifest, err := NewSnapshotter().Create(filepath.Join(home, "backup"), []string{link})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("after"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := (RestoreService{Roots: []string{home}}).Restore(manifest); err != nil {
		t.Fatal(err)
	}
	if got, err := os.Readlink(link); err != nil || got != filepath.Join("..", "dotfiles", "config.md") {
		t.Fatalf("link = %q, %v; want the recorded text", got, err)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "before" {
		t.Fatalf("target = %q, %v", got, err)
	}
}

// A manifest whose link text does not lead to its recorded file creates nothing.
func TestRestoreDoesNotCreateLinkToAnotherFile(t *testing.T) {
	home, link, _ := linkedConfig(t)
	manifest, err := NewSnapshotter().Create(filepath.Join(home, "backup"), []string{link})
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.md")
	if err := os.WriteFile(outside, []byte("precious"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(outside)
	if err != nil {
		t.Fatal(err)
	}
	recorded := manifest.Entries[0].ResolvedPath
	for _, claimed := range []string{recorded, resolved} {
		manifest.Entries[0].LinkTarget, manifest.Entries[0].ResolvedPath = outside, claimed
		if err := (RestoreService{Roots: []string{home}}).Restore(manifest); err == nil {
			t.Fatalf("claimed %q: Restore() succeeded; want refusal", claimed)
		}
		if _, err := os.Lstat(link); !os.IsNotExist(err) {
			t.Fatalf("claimed %q: link was created: %v", claimed, err)
		}
		if got, err := os.ReadFile(outside); err != nil || string(got) != "precious" {
			t.Fatalf("outside = %q, %v", got, err)
		}
	}
}

// ".." after a directory link is resolved by the system, not by cleaning the
// text: cleaned, this link names the recorded file; followed, it leaves home.
func TestRestoreDoesNotCreateLinkThatLeavesThroughAnotherLink(t *testing.T) {
	home, link, target := linkedConfig(t)
	manifest, err := NewSnapshotter().Create(filepath.Join(home, "backup"), []string{link})
	if err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(outside, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(outside, "dotfiles"), 0o755); err != nil {
		t.Fatal(err)
	}
	escaped := filepath.Join(outside, "dotfiles", "config.md")
	if err := os.WriteFile(escaped, []byte("precious"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "sub"), filepath.Join(home, "dirlink")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	separator := string(filepath.Separator)
	manifest.Entries[0].LinkTarget = strings.Join([]string{"..", "dirlink", "..", "dotfiles", "config.md"}, separator)
	restoreErr := (RestoreService{Roots: []string{home}}).Restore(manifest)
	// Windows cleans ".." first, so there the link is the recorded one.
	if resolved, err := filepath.EvalSymlinks(link); err == nil && resolved != target {
		t.Fatalf("link leads to %q", resolved)
	} else if err != nil && restoreErr == nil {
		t.Fatal("Restore() succeeded without restoring the entry")
	}
	if got, err := os.ReadFile(escaped); err != nil || string(got) != "precious" {
		t.Fatalf("outside = %q, %v", got, err)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(link), "*probe*")); len(left) != 0 {
		t.Fatalf("probe left behind: %v", left)
	}
}

// The archive reads the recorded file, so a link retargeted during the snapshot
// cannot store another file's content under it.
func TestSnapshotArchivesTheRecordedFile(t *testing.T) {
	_, link, target := linkedConfig(t)
	entry, archived, err := NewSnapshotter().buildEntry(link)
	if err != nil {
		t.Fatal(err)
	}
	if entry.ResolvedPath != target || archived.SourcePath != target {
		t.Fatalf("recorded %q, archived %q; want both %q", entry.ResolvedPath, archived.SourcePath, target)
	}
}

// Identical bytes behind another destination are not the same backup: it could
// not restore the file the link names now.
func TestChecksumDistinguishesLinkDestinations(t *testing.T) {
	home, link, target := linkedConfig(t)
	linked, err := ComputeChecksum([]string{link})
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := NewSnapshotter().Create(filepath.Join(home, "backup"), []string{link})
	if err != nil || manifest.Checksum != linked {
		t.Fatalf("snapshot checksum = %q, %v; want %q so an unchanged link is a duplicate", manifest.Checksum, err, linked)
	}
	other := filepath.Join(home, "other.md")
	if err := os.WriteFile(other, []byte("before"), 0o600); err != nil {
		t.Fatal(err)
	}
	seen := map[string]string{linked: target}
	for _, next := range []string{"link to other", "regular file"} {
		if err := os.Remove(link); err != nil {
			t.Fatal(err)
		}
		if next == "regular file" {
			err = os.WriteFile(link, []byte("before"), 0o600)
		} else {
			err = os.Symlink(other, link)
		}
		if err != nil {
			t.Fatal(err)
		}
		got, err := ComputeChecksum([]string{link})
		if err != nil {
			t.Fatal(err)
		}
		if previous, ok := seen[got]; ok {
			t.Fatalf("%s has the checksum of %s", next, previous)
		}
		seen[got] = next
	}
}

// The probe must not collide with a file that already has its name, even when
// that file is the one the link names.
func TestRestoreRecreatesLinkToFileNamedLikeTheProbe(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, "config.md")
	target := link + ".gentle-ai-probe"
	if err := os.WriteFile(target, []byte("before"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	manifest, err := NewSnapshotter().Create(filepath.Join(home, "backup"), []string{link})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("after"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := (RestoreService{Roots: []string{home}}).Restore(manifest); err != nil {
		t.Fatal(err)
	}
	if got, err := os.Readlink(link); err != nil || got != target {
		t.Fatalf("link = %q, %v", got, err)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "before" {
		t.Fatalf("target = %q, %v", got, err)
	}
	if left, _ := filepath.Glob(link + ".gentle-ai-probe-*"); len(left) != 0 {
		t.Fatalf("probe left behind: %v", left)
	}
}
