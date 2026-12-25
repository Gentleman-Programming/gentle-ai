package skills

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/gentleman-programming/gentle-ai/v5/internal/managedownership"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

// OwnershipLedgerFilename identifies the record each skills directory keeps of
// the skill files Gentle AI wrote there, by "<skill>/<file>" and SHA-256, in
// the managed-ownership ledger format the native agents use.
const OwnershipLedgerFilename = ".gentle-ai-skill-ownership.json"

func ledgerPath(skillDir string) string { return filepath.Join(skillDir, OwnershipLedgerFilename) }

// ReadFunc reads one file for an ownership decision and reports whether it
// exists.
type ReadFunc func(path string) ([]byte, bool, error)

func readFile(path string) ([]byte, bool, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	return data, err == nil, err
}

// readOwnership loads the ledger of skillDir; a missing one is empty. Names
// are only looked up, never turned into paths, so entries another release
// recorded are accepted.
func readOwnership(skillDir string, read ReadFunc) (managedownership.Ledger, error) {
	path := ledgerPath(skillDir)
	data, exists, err := read(path)
	if err == nil && !exists {
		return managedownership.Ledger{Version: managedownership.Version, Files: map[string]string{}}, nil
	}
	var ledger managedownership.Ledger
	if err == nil {
		ledger, err = managedownership.Decode[managedownership.Ledger](data, func(string) bool { return true })
	}
	if err != nil {
		return ledger, fmt.Errorf("read skill ownership record %q: %w; no skill was changed there. Back up the skills you edited in that directory, move the record away, then rerun the command", path, err)
	}
	return ledger, nil
}

func encodeOwnership(ledger managedownership.Ledger) (string, error) {
	encoded, err := json.MarshalIndent(ledger, "", "  ")
	if err != nil {
		return "", fmt.Errorf("encode skill ownership record: %w", err)
	}
	return string(encoded) + "\n", nil
}

// UserOwned reports whether the skill directory id under skillDir is the
// user's, so uninstall keeps exactly what install and sync keep.
func UserOwned(skillDir string, id model.SkillID) (bool, error) {
	files, _, err := directoryAssets(skillDir, []model.SkillID{id}, "")
	if err != nil {
		return false, err
	}
	ledger, err := readOwnership(skillDir, readFile)
	if err != nil {
		return false, err
	}
	return isUserSkill(skillDir, id, files, ledger, readFile)
}

// isUserSkill is the one ownership decision for every skills directory. A skill
// is Gentle AI's when each managed file present holds the recorded bytes or
// the bytes about to be written (another agent's directory may link here).
// Releases before the record existed are recognized by the author their
// SKILL.md names; once a skill is recorded, only the bytes count.
func isUserSkill(skillDir string, id model.SkillID, files []directoryAsset, ledger managedownership.Ledger, read ReadFunc) (bool, error) {
	var found, recorded, differs, managedAuthor bool
	for _, file := range files {
		hash, listed := ledger.Files[file.name]
		recorded = recorded || listed
		data, exists, err := read(file.destination)
		if err != nil {
			return false, fmt.Errorf("read installed skill file %q: %w", file.destination, err)
		}
		if !exists {
			continue
		}
		found = true
		if string(data) != file.content && (!listed || managedownership.Hash(data) != hash) {
			differs = true
		}
		if file.name == string(id)+"/SKILL.md" {
			author := skillAuthor(string(data))
			managedAuthor = author != "" && author == skillAuthor(file.content)
		}
	}
	if !found {
		return holdsFiles(filepath.Join(skillDir, string(id)))
	}
	return differs && (recorded || !managedAuthor), nil
}

// holdsFiles reports whether dir contains any file. Directories alone do not
// count: a rolled-back install leaves them empty.
func holdsFiles(dir string) (bool, error) {
	found := false
	err := filepath.WalkDir(dir, func(_ string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			found = true
			return fs.SkipAll
		}
		return nil
	})
	if os.IsNotExist(err) {
		return false, nil
	}
	return found, err
}

// skillAuthor returns metadata.author from SKILL.md frontmatter, or "".
func skillAuthor(content string) string {
	body, ok := strings.CutPrefix(strings.ReplaceAll(content, "\r\n", "\n"), "---\n")
	front, _, closed := strings.Cut(body, "\n---")
	var skill struct {
		Metadata struct {
			Author string `yaml:"author"`
		} `yaml:"metadata"`
	}
	if !ok || !closed || yaml.Unmarshal([]byte(front), &skill) != nil {
		return ""
	}
	return skill.Metadata.Author
}
