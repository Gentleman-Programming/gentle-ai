package skills

import (
	"fmt"
	"io/fs"
	"log"
	"path/filepath"
	"strings"

	"github.com/gentleman-programming/gentle-ai/v5/internal/agents"
	"github.com/gentleman-programming/gentle-ai/v5/internal/assets"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/filemerge"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
	"github.com/gentleman-programming/gentle-ai/v5/internal/system"
)

// IsSDDSkill identifies retired SDD skill IDs retained for compatibility.
// They are never installed, regardless of the requested capability.
func IsSDDSkill(id model.SkillID) bool {
	return strings.HasPrefix(string(id), "sdd-")
}

type InjectionResult struct {
	Changed bool
	Files   []string
	Skipped []model.SkillID
	// Kept lists the skill directories left untouched because the user owns
	// the skill installed there.
	Kept []string
}

// InjectWithCapability writes retained skill files for the given capability.
func InjectWithCapability(homeDir string, adapter agents.Adapter, skillIDs []model.SkillID, capability string) (InjectionResult, error) {
	if !adapter.SupportsSkills() {
		return InjectionResult{Skipped: skillIDs}, nil
	}

	skillDir := adapter.SkillsDir(homeDir)
	if skillDir == "" {
		return InjectionResult{Skipped: skillIDs}, nil
	}
	if adapter.Agent() == model.AgentCodex {
		if err := system.ValidateCodexHome(homeDir); err != nil {
			return InjectionResult{}, err
		}
	}
	result, err := InjectDirectoryWithCapability(skillDir, skillIDs, capability)
	if err != nil {
		return InjectionResult{}, err
	}
	support, err := injectSupportFiles(homeDir, adapter, skillDir, skillIDs)
	if err != nil {
		return InjectionResult{}, err
	}
	result.Changed = result.Changed || support.Changed
	result.Files = append(result.Files, support.Files...)
	return result, nil
}

type directoryAsset struct {
	destination string
	name        string // "<skill>/<file>", the ownership record key; skills only
	content     string
}

func readAsset(source string) (string, error) {
	content, err := assets.Read(source)
	if err != nil {
		return "", fmt.Errorf("read %q: %w", source, err)
	}
	if len(content) == 0 {
		return "", fmt.Errorf("embedded asset %q is empty", source)
	}
	return content, nil
}

// DirectoryPaths returns every file that directory injection may write.
func DirectoryPaths(skillDir string, skillIDs []model.SkillID, capability string) ([]string, error) {
	entries, _, err := directoryAssets(skillDir, skillIDs, capability)
	if err != nil {
		return nil, err
	}
	paths := make([]string, 0, len(entries))
	for _, entry := range entries {
		paths = append(paths, entry.destination)
	}
	if len(paths) > 0 {
		paths = append(paths, ledgerPath(skillDir))
	}
	return paths, nil
}

func directoryAssets(skillDir string, skillIDs []model.SkillID, capability string) ([]directoryAsset, []model.SkillID, error) {
	var result []directoryAsset
	var skipped []model.SkillID
	for _, id := range skillIDs {
		if IsSDDSkill(id) {
			continue
		}
		embedDir := "skills/" + string(id)
		entries, err := fs.ReadDir(assets.FS, embedDir)
		if err != nil {
			log.Printf("skills: skipping %q — embedded asset not found: %v", id, err)
			skipped = append(skipped, id)
			continue
		}
		if len(entries) == 0 {
			return nil, nil, fmt.Errorf("skill %q: embedded directory exists but is empty — build may be corrupt", id)
		}
		err = fs.WalkDir(assets.FS, embedDir, func(source string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() {
				return nil
			}
			relative, err := filepath.Rel(filepath.FromSlash(embedDir), filepath.FromSlash(source))
			if err != nil {
				return fmt.Errorf("resolve relative path for %q: %w", source, err)
			}
			content, err := readAsset(source)
			if err != nil {
				return err
			}
			if capability != "" {
				content = extractModelSection(content, capability)
			}
			result = append(result, directoryAsset{
				destination: filepath.Join(skillDir, string(id), relative),
				name:        string(id) + "/" + filepath.ToSlash(relative),
				content:     content,
			})
			return nil
		})
		if err != nil {
			return nil, nil, fmt.Errorf("skill %q: enumerate embedded directory: %w", id, err)
		}
	}
	return result, skipped, nil
}

// InjectDirectoryWithCapability writes skills directly to an already-selected
// skills directory. Operation-level compatibility refreshes use this to avoid
// routing the shared directory through every selected agent adapter.
func InjectDirectoryWithCapability(skillDir string, skillIDs []model.SkillID, capability string) (InjectionResult, error) {
	return InjectDirectoryWithCapabilityWithWriter(skillDir, skillIDs, capability, readFile, filemerge.WriteFileAtomic)
}

// InjectDirectoryWithWriter refreshes the shared ~/.agents/skills
// compatibility root with a caller-selected reader and writer, keeping its
// physical-directory contract. Besides the selected skills it writes the
// skills/_shared references bound to the generic runtime slot, because every
// runtime reads this root (v3.7.0 behavior, #4471). It then removes the
// obsolete LegacySharedMarkerPath through removeFile, so every transaction
// implementation converges on the same on-disk result. removeFile reports
// whether a file was removed and is responsible for only removing a regular
// file.
func InjectDirectoryWithWriter(skillDir string, skillIDs []model.SkillID, read ReadFunc, writeFile func(string, []byte, fs.FileMode) (filemerge.WriteResult, error), removeFile func(string) (bool, error)) (InjectionResult, error) {
	result, err := InjectDirectoryWithCapabilityWithWriter(skillDir, skillIDs, "", read, writeFile)
	if err != nil {
		return InjectionResult{}, err
	}
	shared, err := injectSharedReferences(skillDir, compatibilityRuntimeSlot, writeFile)
	if err != nil {
		return InjectionResult{}, err
	}
	result.Changed = result.Changed || shared.Changed
	result.Files = append(result.Files, shared.Files...)
	marker := LegacySharedMarkerPath(skillDir)
	removed, err := removeFile(marker)
	if err != nil {
		return InjectionResult{}, fmt.Errorf("remove legacy compatibility shared marker: %w", err)
	}
	if removed {
		result.Changed = true
		result.Files = append(result.Files, marker)
	}
	return result, nil
}

// InjectDirectoryWithCapabilityWithWriter writes skills with a caller-selected
// reader and writer, and records what it wrote. A skill the user owns is left
// as it is and listed in Kept.
func InjectDirectoryWithCapabilityWithWriter(skillDir string, skillIDs []model.SkillID, capability string, read ReadFunc, writeFile func(string, []byte, fs.FileMode) (filemerge.WriteResult, error)) (InjectionResult, error) {
	ledger, err := readOwnership(skillDir, read)
	if err != nil {
		return InjectionResult{}, err
	}
	result := InjectionResult{}
	recorded := false
	for _, id := range skillIDs {
		files, skipped, err := directoryAssets(skillDir, []model.SkillID{id}, capability)
		if err != nil {
			return InjectionResult{}, err
		}
		result.Skipped = append(result.Skipped, skipped...)
		if len(files) == 0 {
			continue
		}
		kept, err := isUserSkill(skillDir, id, files, ledger, read)
		if err != nil {
			return InjectionResult{}, err
		}
		if kept {
			result.Kept = append(result.Kept, filepath.Join(skillDir, string(id)))
			continue
		}
		for _, file := range files {
			if err := result.write(writeFile, file.destination, file.content); err != nil {
				return InjectionResult{}, err
			}
			if hash := contentHash(file.content); ledger.Files[file.name] != hash {
				ledger.Files[file.name] = hash
				recorded = true
			}
		}
	}
	if recorded {
		encoded, err := encodeOwnership(ledger)
		if err != nil {
			return InjectionResult{}, err
		}
		if err := result.write(writeFile, ledgerPath(skillDir), encoded); err != nil {
			return InjectionResult{}, err
		}
	}
	return result, nil
}

// Inject writes the embedded SKILL.md files for each requested skill
// to the correct directory for the given agent adapter.
//
// The skills directory is determined by adapter.SkillsDir(), removing
// the need for any agent-specific switch statements.
//
// Retired SDD skill IDs are skipped; they cannot be restored by explicit selection.
//
// Individual skill failures (e.g., missing embedded asset) are logged
// and skipped rather than aborting the entire operation. A skill the user owns
// is never written; see InjectionResult.Kept.
func Inject(homeDir string, adapter agents.Adapter, skillIDs []model.SkillID) (InjectionResult, error) {
	return InjectWithCapability(homeDir, adapter, skillIDs, "")
}

// SkillPathForAgent returns the filesystem path where a skill file would be written.
func SkillPathForAgent(homeDir string, adapter agents.Adapter, id model.SkillID) string {
	skillDir := adapter.SkillsDir(homeDir)
	if skillDir == "" {
		return ""
	}
	return filepath.Join(skillDir, string(id), "SKILL.md")
}

// extractModelSection extracts the section matching the given capability
// ("capable" or "small") from content containing <!-- section:model-capable -->
// and <!-- section:model-small --> markers. If no matching section is found,
// the full content is returned.
func extractModelSection(content, capability string) string {
	return filemerge.ExtractHTMLCommentSection(content, "model-"+capability)
}
