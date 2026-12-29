package backup

import (
	"os"
	"path/filepath"
	"testing"
)

// A restore puts back or removes the OpenCode review skill only while what is
// there is still ours: a file or linked folder the user put there stays.
func TestRestoreLeavesTheUsersOpenCodeReviewSkillAlone(t *testing.T) {
	const ours = "---\nname: gentle-ai-review\n---\n\n<!-- gentle-ai:managed-opencode-review-skill/v1 -->\n\nours\n"
	for name, tc := range map[string]struct {
		before, now, want string // "" is no file
		linked            bool   // now is in a folder of the user's, linked in place of ours
	}{
		"user file, skill absent in the snapshot": {now: "mine\n", want: "mine\n"},
		"user file, skill in the snapshot":        {before: ours, now: "mine\n", want: "mine\n"},
		"user folder, skill in the snapshot":      {before: ours, now: "mine\n", want: "mine\n", linked: true},
		"our file, skill absent in the snapshot":  {now: ours},
		"our file, skill in the snapshot":         {before: ours, now: ours + "newer\n", want: ours},
	} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			skill := filepath.Join(home, ".config", "opencode", "skills", "gentle-ai-review", "SKILL.md")
			if tc.before != "" {
				writeConfigRootsFile(t, skill, tc.before)
			}
			manifest, err := NewSnapshotter().Create(filepath.Join(t.TempDir(), "snap"), []string{skill})
			if err != nil {
				t.Fatal(err)
			}
			if tc.linked {
				writeConfigRootsFile(t, filepath.Join(home, "notes", "SKILL.md"), tc.now)
				if err := os.RemoveAll(filepath.Dir(skill)); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(filepath.Join(home, "notes"), filepath.Dir(skill)); err != nil {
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
