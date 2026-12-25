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
// skillDir: those it ships, those it recorded and may have stopped shipping,
// and the record itself. For a skill install and sync keep as the user's it
// lists nothing and reports userOwned.
func ManagedFiles(skillDir string, id model.SkillID) (paths []string, userOwned bool, err error) {
	files, _, err := directoryAssets(skillDir, []model.SkillID{id}, "")
	if err != nil {
		return nil, false, err
	}
	managed, userOwned, err := readOwnership(skillDir, id, files, readFile)
	if err != nil || userOwned {
		return nil, userOwned, err
	}
	paths = append(paths, ledgerPath(skillDir, id))
	for name := range managed.Files {
		paths = append(paths, filepath.Join(skillDir, filepath.FromSlash(name)))
	}
	slices.Sort(paths)
	return paths, false, nil
}

// readOwnership is the one ownership decision for every skills directory. A
// skill is Gentle AI's when every file it ships or has recorded, if present,
// holds the recorded bytes or the bytes about to be written. Without a record
// it predates them, and is recognized by the author its SKILL.md names; a
// record that cannot be decoded proves nothing. For a skill that is Gentle
// AI's, managed is the record to keep once files are written.
func readOwnership(skillDir string, id model.SkillID, files []directoryAsset, read ReadFunc) (managed managedownership.Ledger, userOwned bool, err error) {
	path := ledgerPath(skillDir, id)
	data, recorded, err := read(path)
	if err != nil {
		return managed, false, fmt.Errorf("read skill ownership record %q: %w", path, err)
	}
	var ledger managedownership.Ledger
	if recorded {
		ledger, err = managedownership.Decode[managedownership.Ledger](data, func(string) bool { return true })
		if err != nil {
			return managed, true, nil
		}
	}
	managed = managedownership.Ledger{Version: managedownership.Version, Files: map[string]string{}}
	for name, hash := range ledger.Files {
		// A recorded name is not a safe path.
		if relative, ok := strings.CutPrefix(name, string(id)+"/"); ok && filepath.IsLocal(filepath.FromSlash(relative)) {
			managed.Files[name] = hash
		}
	}
	var shippedAuthor, author string
	for _, file := range files {
		managed.Files[file.name] = contentHash(file.content)
		if file.name == string(id)+"/SKILL.md" {
			shippedAuthor = skillAuthor(file.content)
		}
	}
	var found, differs bool
	for name, hash := range managed.Files {
		path := filepath.Join(skillDir, filepath.FromSlash(name))
		data, exists, err := read(path)
		if err != nil {
			return managed, false, fmt.Errorf("read installed skill file %q: %w", path, err)
		}
		if !exists {
			continue
		}
		if current := contentHash(string(data)); current != ledger.Files[name] && current != hash {
			differs = true
		}
		if name == string(id)+"/SKILL.md" {
			found, author = true, skillAuthor(string(data))
		} else if _, listed := ledger.Files[name]; listed {
			found = true // unrecorded, it could be the user's copy
		}
	}
	if !found {
		userOwned, err = holdsUserFiles(filepath.Join(skillDir, string(id)))
		return managed, userOwned, err
	}
	return managed, differs && (recorded || author == "" || author != shippedAuthor), nil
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
