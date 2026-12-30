package backup

import (
	"cmp"
	"os"
	"path/filepath"
	"testing"
)

// A restore puts back or removes the OpenCode review skill only while what is
// there is still ours: a file or linked folder the user put there stays, even
// one that quotes our marker. A folder of another name restores as recorded.
func TestRestoreLeavesTheUsersOpenCodeReviewSkillAlone(t *testing.T) {
	const marker = "\n<!-- gentle-ai:managed-opencode-review-skill/v1 -->\n"
	const ours = "---\nname: gentle-ai-review\ndescription: d\n---\n" + marker + "\nours\n"
	const mine = "---\nname: gentle-ai-review\ndescription: d\n---\n\nmine\n" + marker
	for name, tc := range map[string]struct {
		before, now, want string // "" is no file
		linked            bool   // now is in a folder of the user's, linked in place of ours
		outside           bool   // and that folder is not under home
		parent            string // "" is opencode
	}{
		"user file, skill absent in the snapshot": {now: mine, want: mine},
		"user file, skill in the snapshot":        {before: ours, now: mine, want: mine},
		"user folder, skill in the snapshot":      {before: ours, now: ours + mine, want: ours + mine, linked: true},
		"user folder outside the restore roots":   {before: ours, now: mine, want: mine, linked: true, outside: true},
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
				writeConfigRootsFile(t, filepath.Join(notes, "SKILL.md"), tc.now)
				if err := os.RemoveAll(filepath.Dir(skill)); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(notes, filepath.Dir(skill)); err != nil {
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
