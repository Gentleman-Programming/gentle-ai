package skills

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/gentleman-programming/gentle-ai/v5/internal/managedownership"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

// OwnershipLedgerFilename identifies the record inside each skill directory of
// the files Gentle AI wrote there, by "<skill>/<file>" and SHA-256, in the
// managed-ownership ledger format the native agents use. It lives with the
// files so every link to the directory reaches the same record.
const OwnershipLedgerFilename = ".gentle-ai-ownership.json"

func ledgerPath(skillDir string, id model.SkillID) string {
	return filepath.Join(skillDir, string(id), OwnershipLedgerFilename)
}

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

// readOwnership loads the record of skill id; without one, Files is nil.
// Entries another release recorded are accepted, so a name is not a safe path.
func readOwnership(skillDir string, id model.SkillID, read ReadFunc) (managedownership.Ledger, error) {
	path := ledgerPath(skillDir, id)
	data, exists, err := read(path)
	if err == nil && !exists {
		return managedownership.Ledger{}, nil
	}
	var ledger managedownership.Ledger
	if err == nil {
		ledger, err = managedownership.Decode[managedownership.Ledger](data, func(string) bool { return true })
	}
	if err != nil {
		return ledger, fmt.Errorf("read skill ownership record %q: %w; no skill was changed in %q. If you edited that skill, back it up; then move the record away and rerun the command", path, err, skillDir)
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

// contentHash is the recorded and compared hash of a skill file. Git may
// convert committed workspace skills to CRLF, which is not an edit.
func contentHash(content string) string {
	return managedownership.Hash([]byte(normalizeEOL(content)))
}

func normalizeEOL(content string) string { return strings.ReplaceAll(content, "\r\n", "\n") }

// ManagedFiles lists the files of skill id that uninstall may remove from
// skillDir: the embedded ones, those the record still proves, which a later
// release may have stopped shipping, and the record itself. For a skill
// install and sync keep as the user's it lists nothing and reports userOwned.
func ManagedFiles(skillDir string, id model.SkillID) (paths []string, userOwned bool, err error) {
	files, _, err := directoryAssets(skillDir, []model.SkillID{id}, "")
	if err != nil {
		return nil, false, err
	}
	ledger, err := readOwnership(skillDir, id, readFile)
	if err != nil {
		return nil, false, err
	}
	userOwned, err = isUserSkill(skillDir, id, files, ledger, readFile)
	if err != nil || userOwned {
		return nil, userOwned, err
	}
	paths = append(paths, ledgerPath(skillDir, id))
	for _, file := range files {
		paths = append(paths, file.destination)
	}
	for name, hash := range ledger.Files {
		relative, ok := strings.CutPrefix(name, string(id)+"/")
		if relative = filepath.FromSlash(relative); !ok || !filepath.IsLocal(relative) {
			continue
		}
		path := filepath.Join(skillDir, string(id), relative)
		data, exists, err := readFile(path)
		if err != nil {
			return nil, false, fmt.Errorf("read recorded skill file %q: %w", path, err)
		}
		if exists && contentHash(string(data)) == hash {
			paths = append(paths, path)
		}
	}
	slices.Sort(paths)
	return slices.Compact(paths), false, nil
}

// isUserSkill is the one ownership decision for every skills directory. A skill
// is Gentle AI's when each managed file present holds the recorded bytes or
// the bytes about to be written. Without a record it predates them, and is
// recognized by the author its SKILL.md names.
func isUserSkill(skillDir string, id model.SkillID, files []directoryAsset, ledger managedownership.Ledger, read ReadFunc) (bool, error) {
	var found, differs, managedAuthor bool
	for _, file := range files {
		data, exists, err := read(file.destination)
		if err != nil {
			return false, fmt.Errorf("read installed skill file %q: %w", file.destination, err)
		}
		if !exists {
			continue
		}
		found = true
		if current := contentHash(string(data)); current != ledger.Files[file.name] && current != contentHash(file.content) {
			differs = true
		}
		if file.name == string(id)+"/SKILL.md" {
			author := skillAuthor(string(data))
			managedAuthor = author != "" && author == skillAuthor(file.content)
		}
	}
	if !found {
		return holdsUserFiles(filepath.Join(skillDir, string(id)))
	}
	return differs && (ledger.Files != nil || !managedAuthor), nil
}

// holdsUserFiles reports whether dir, or the directory it links to, contains
// any file besides the record. Directories alone do not count: a rolled-back
// install leaves them empty.
func holdsUserFiles(dir string) (bool, error) {
	found := false
	err := fs.WalkDir(os.DirFS(dir), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() && path != OwnershipLedgerFilename {
			found = true
			return fs.SkipAll
		}
		return nil
	})
	if os.IsNotExist(err) {
		// A dangling link is still something the user put there.
		_, err = os.Lstat(dir)
		if os.IsNotExist(err) {
			return false, nil
		}
		return err == nil, err
	}
	return found, err
}

// skillAuthor returns metadata.author from SKILL.md frontmatter, or "".
func skillAuthor(content string) string {
	body, ok := strings.CutPrefix(normalizeEOL(content), "---\n")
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
