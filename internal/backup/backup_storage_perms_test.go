package backup

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// Backups hold user config (e.g. ~/.claude.json), so the storage directories and
// files must be owner-only; other accounts must not be able to read them (#6131).
// The restore side keeps writing destinations with each entry's recorded mode.
func TestBackupStorageIsOwnerOnly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits are not enforced on Windows")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "src.txt")
	if err := os.WriteFile(src, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	archiveDir := filepath.Join(dir, "snap")
	archivePath := filepath.Join(archiveDir, "archive.tar.gz")
	if err := CreateArchive(archivePath, []ArchiveEntry{{RelPath: "src.txt", SourcePath: src, Mode: 0o600}}); err != nil {
		t.Fatal(err)
	}
	assertPerm(t, archiveDir, 0o700)
	assertPerm(t, archivePath, 0o600)

	manifestPath := filepath.Join(archiveDir, "manifest.json")
	if err := WriteManifest(manifestPath, Manifest{ID: "snap"}); err != nil {
		t.Fatal(err)
	}
	assertPerm(t, manifestPath, 0o600)

	snapDir := filepath.Join(dir, "snapshot")
	s := Snapshotter{now: func() time.Time { return time.Unix(0, 0).UTC() }}
	if _, err := s.Create(snapDir, []string{src}); err != nil {
		t.Fatal(err)
	}
	assertPerm(t, snapDir, 0o700)
}

func assertPerm(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Errorf("%s perm = %o, want %o", path, got, want)
	}
}
