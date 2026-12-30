package backup

import (
	"cmp"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// A restore puts back or removes the OpenCode review skill only while what is
// there is still ours: a file or linked folder the user put there stays, even
// one that quotes our marker. A link that takes it outside the restore roots does
// not stop the rest. A folder of another name restores as recorded.
func TestRestoreLeavesTheUsersOpenCodeReviewSkillAlone(t *testing.T) {
	const marker = "\n<!-- gentle-ai:managed-opencode-review-skill/v1 -->\n"
	const ours = "---\nname: gentle-ai-review\ndescription: d\n---\n" + marker + "\nours\n"
	const mine = "---\nname: gentle-ai-review\ndescription: d\n---\n\nmine\n" + marker
	for name, tc := range map[string]struct {
		before, now, want string // "" is no file
		linked            bool   // now is in a folder of the user's, linked in place of ours
		outside           bool   // and that folder is not under home
		skills            bool   // and the link is at skills, the folder above
		parent            string // "" is opencode
	}{
		"user file, skill absent in the snapshot": {now: mine, want: mine},
		"user file, skill in the snapshot":        {before: ours, now: mine, want: mine},
		"user folder, skill in the snapshot":      {before: ours, now: ours + mine, want: ours + mine, linked: true},
		"user folder outside the restore roots":   {before: ours, now: mine, want: mine, linked: true, outside: true},
		"skills folder moved outside the roots":   {before: ours, now: ours + "newer\n", want: ours + "newer\n", linked: true, outside: true, skills: true},
		"the same, skill absent in the snapshot":  {now: ours, want: ours, linked: true, outside: true, skills: true},
		"our file, skill absent in the snapshot":  {now: ours},
		"our file, skill in the snapshot":         {before: ours, now: ours + "newer\n", want: ours},
		"folder whose name ends like OpenCode's":  {before: "old\n", now: "new\n", want: "old\n", parent: "myopencode"},
	} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			skill := filepath.Join(home, ".config", cmp.Or(tc.parent, "opencode"), "skills", "gentle-ai-review", "SKILL.md")
			if tc.before != "" {
				writeConfigRootsFile(t, skill, tc.before)
			}
			manifest, err := NewSnapshotter().Create(filepath.Join(t.TempDir(), "snap"), []string{skill})
			if err != nil {
				t.Fatal(err)
			}
			if tc.linked {
				notes := filepath.Join(home, "notes")
				if tc.outside {
					notes = t.TempDir()
				}
				link, inside := filepath.Dir(skill), "SKILL.md"
				if tc.skills {
					link, inside = filepath.Dir(link), filepath.Join("gentle-ai-review", inside)
				}
				writeConfigRootsFile(t, filepath.Join(notes, inside), tc.now)
				if err := errors.Join(os.RemoveAll(link), os.MkdirAll(filepath.Dir(link), 0o755)); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(notes, link); err != nil {
					t.Skipf("needs symlink privileges: %v", err)
				}
			} else {
				writeConfigRootsFile(t, skill, tc.now)
			}
			if err := (RestoreService{Roots: []string{home}}).Restore(manifest); err != nil {
				t.Fatal(err)
			}
			if got, err := os.ReadFile(skill); string(got) != tc.want || (err != nil && !os.IsNotExist(err)) {
				t.Errorf("skill after the restore = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

// A read-only skills folder without our skill stays as it is, and the rest of the
// snapshot is restored.
func TestRestoreGoesOnPastAReadOnlySkillsFolder(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs POSIX permissions enforced for the current user")
	}
	home := t.TempDir()
	skills, other := filepath.Join(home, ".config", "opencode", "skills"), filepath.Join(home, "other.md")
	skill := filepath.Join(skills, "gentle-ai-review", "SKILL.md")
	writeConfigRootsFile(t, skill, "ours\n")
	writeConfigRootsFile(t, other, "before\n")
	manifest, err := NewSnapshotter().Create(filepath.Join(t.TempDir(), "snap"), []string{skill, other})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(skills, 0o755) })
	if err := errors.Join(os.RemoveAll(filepath.Dir(skill)), os.Chmod(skills, 0o555)); err != nil {
		t.Fatal(err)
	}
	writeConfigRootsFile(t, other, "after\n")
	if err := (RestoreService{Roots: []string{home}}).Restore(manifest); err != nil {
		t.Error(err)
	}
	if got, err := os.ReadFile(other); string(got) != "before\n" {
		t.Errorf("next entry = %q, %v; want it restored", got, err)
	}
	if info, err := os.Stat(skills); err != nil || info.Mode().Perm() != 0o555 {
		t.Errorf("skills folder = %v, %v; want it still read-only", info, err)
	}
}

// A skills link to a disk that is not connected stays as it is, and the rest of
// the snapshot is restored.
func TestRestoreGoesOnPastABrokenSkillsLink(t *testing.T) {
	home, target := t.TempDir(), filepath.Join(t.TempDir(), "disconnected")
	skills, other := filepath.Join(home, ".config", "opencode", "skills"), filepath.Join(home, "other.md")
	skill := filepath.Join(skills, "gentle-ai-review", "SKILL.md")
	writeConfigRootsFile(t, skill, "ours\n")
	writeConfigRootsFile(t, other, "before\n")
	manifest, err := NewSnapshotter().Create(filepath.Join(t.TempDir(), "snap"), []string{skill, other})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(skills); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, skills); err != nil {
		t.Skipf("needs symlink privileges: %v", err)
	}
	writeConfigRootsFile(t, other, "after\n")
	if err := (RestoreService{Roots: []string{home}}).Restore(manifest); err != nil {
		t.Error(err)
	}
	if got, err := os.ReadFile(other); string(got) != "before\n" {
		t.Errorf("next entry = %q, %v; want it restored", got, err)
	}
	if got, err := os.Readlink(skills); got != target {
		t.Errorf("link = %q, %v; want %q", got, err, target)
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Errorf("restore created the link target: %v", err)
	}
}

// Only a link of the user's is skipped: a manifest whose own path is outside the
// roots is refused, as for any other file.
func TestRestoreRefusesAnOpenCodeReviewSkillPathOutsideTheRoots(t *testing.T) {
	skill := filepath.Join(t.TempDir(), "opencode", "skills", "gentle-ai-review", "SKILL.md")
	writeConfigRootsFile(t, skill, "mine\n")
	manifest, err := NewSnapshotter().Create(filepath.Join(t.TempDir(), "snap"), []string{skill})
	if err != nil {
		t.Fatal(err)
	}
	if err := (RestoreService{Roots: []string{t.TempDir()}}).Restore(manifest); err == nil {
		t.Error("restore accepted a path outside its roots")
	}
}
