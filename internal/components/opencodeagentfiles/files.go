// Package opencodeagentfiles emits gentle-ai's wholesale-managed OpenCode
// subagents as individual Markdown agent files — the OpenCode V2 file-based
// agent format discovered under the global agents directory — instead of
// settings-document entries, and migrates older installs away from the
// settings copies.
package opencodeagentfiles

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/gentleman-programming/gentle-ai/v5/internal/agents"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/filemerge"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/mutationjournal"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/opencodeagents"
	"github.com/gentleman-programming/gentle-ai/v5/internal/managedownership"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
	"github.com/gentleman-programming/gentle-ai/v5/internal/opencode"
)

// OwnershipLedgerFilename identifies the managed-agent ownership record.
const OwnershipLedgerFilename = ".gentle-ai-managed-agent-ownership.json"

// Manifest lists the wholesale-managed subagents this package emits as
// individual agent files. gentle-orchestrator is deliberately absent: its
// prompt is marker-merged routing guidance delivered through the settings
// document, not a whole-file artifact.
var Manifest = []string{
	"gentle-ai-explore", "gentle-ai-verify", "gentle-ai-worker",
	"jd-fix-agent", "jd-judge-a", "jd-judge-b",
	"review-readability", "review-refuter", "review-reliability",
	"review-resilience", "review-risk", "review-validator",
}

// Result reports what an install touched. SettingsChanged marks the settings
// document rewrite (managed entries leaving the `agents` map); Files lists
// every agent file and ledger path the emitter wrote.
type Result struct {
	Changed         bool
	SettingsChanged bool
	Files           []string
	Skipped         []string
}

type ownershipLedger struct {
	Version int               `json:"version"`
	Files   map[string]string `json:"files"`
}

// agentPins are the user-selected model/variant overrides carried from a
// migrated settings entry into the emitted agent file.
type agentPins struct {
	model   string
	variant string
}

// Render renders one managed agent file exactly as the emitter writes it:
// frontmatter carrying the settings-entry fields (the OpenCode V2 agent-file
// format accepts the same fields as an `agents` configuration entry) and the
// embedded prompt as the document body, which becomes the agent's system
// prompt. Callers migrating a settings entry pass its pins via renderWithPins.
func Render(agent model.AgentID, name string) (string, error) {
	return renderWithPins(agent, name, agentPins{})
}

func renderWithPins(agent model.AgentID, name string, pins agentPins) (string, error) {
	entry, err := opencodeagents.NativeEntryByName(agent, name)
	if err != nil {
		return "", err
	}
	description, _ := entry["description"].(string)
	prompt, _ := entry["system"].(string)
	rules, _ := entry["permissions"].([]map[string]any)
	var b strings.Builder
	b.WriteString("---\n")
	fmt.Fprintf(&b, "description: %s\n", yamlString(description))
	b.WriteString("mode: subagent\n")
	b.WriteString("hidden: true\n")
	if pins.model != "" {
		fmt.Fprintf(&b, "model: %s\n", yamlString(pins.model))
	}
	if pins.variant != "" {
		fmt.Fprintf(&b, "variant: %s\n", yamlString(pins.variant))
	}
	b.WriteString("permissions:\n")
	for _, rule := range rules {
		action, _ := rule["action"].(string)
		resource, _ := rule["resource"].(string)
		effect, _ := rule["effect"].(string)
		fmt.Fprintf(&b, "  - action: %s\n    resource: %s\n    effect: %s\n", yamlString(action), yamlString(resource), yamlString(effect))
	}
	b.WriteString("---\n\n")
	b.WriteString(strings.TrimRight(prompt, "\n"))
	b.WriteString("\n")
	return b.String(), nil
}

// yamlString quotes a scalar as a YAML double-quoted string so pattern
// wildcards, flag permutations, and descriptions render safely.
func yamlString(value string) string {
	if value == "" {
		return `""`
	}
	return strconvQuoteYAML(value)
}

// strconvQuoteYAML renders a double-quoted YAML scalar. YAML's double-quoted
// escaping matches Go's for the ASCII payloads gentle-ai writes.
func strconvQuoteYAML(value string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range value {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\t':
			b.WriteString(`\t`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// Install emits the managed subagents as individual agent files under the
// OpenCode global agents directory and removes their entries from the
// settings document, migrating older installs to the file-based layout.
// User-authored files are never touched: a file is rewritten only when the
// ownership ledger records its exact bytes or the bytes equal the managed
// render. Anything else, including a user's own agent under a managed name,
// is preserved and reported as skipped.
func Install(homeDir string, adapter agents.Adapter, settingsPath string) (Result, error) {
	result := Result{}
	if adapter.Agent() != model.AgentOpenCode {
		return result, nil
	}
	dir := adapter.SubAgentsDir(homeDir)
	if dir == "" {
		return result, errors.New("empty OpenCode agents directory")
	}
	// Pins are read before any file is rewritten: retirement removes the
	// settings entries that carry them, and re-runs recover them from the
	// installed files.
	pins := managedSettingsPins(settingsPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return result, fmt.Errorf("create OpenCode agents directory: %w", err)
	}
	journal := mutationjournal.New(dir)
	ledgerFile := filepath.Join(dir, OwnershipLedgerFilename)
	// The ledger is captured first; no agent mutation may precede its snapshot.
	if err := journal.Capture(ledgerFile); err != nil {
		return result, fmt.Errorf("capture ownership ledger: %w", err)
	}
	ledger, ledgerExists, err := managedownership.Read[ownershipLedger](ledgerFile, Manifest)
	if err != nil {
		return result, err
	}
	ledgerChanged := false
	skippedNames := make(map[string]bool)
	for _, name := range Manifest {
		path := filepath.Join(dir, name+".md")
		if err := journal.Validate(path); err != nil {
			return result, err
		}
		if err := journal.Capture(path); err != nil {
			return result, fmt.Errorf("capture agent file %s: %w", name, err)
		}
		data, exists, err := managedFile(path)
		if err != nil {
			return result, err
		}
		expected, known := ledger.Files[name]
		owned := !exists || (known && managedownership.Hash(data) == expected)
		if exists && !owned {
			result.Skipped = append(result.Skipped, path)
			skippedNames[name] = true
			continue
		}
		p := pins[name]
		if p == (agentPins{}) && exists {
			p = pinsFromFile(data)
		}
		content, err := renderWithPins(adapter.Agent(), name, p)
		if err != nil {
			return result, err
		}
		desired := []byte(content)
		if !exists || string(data) != string(desired) {
			if _, err := journal.WriteWithMode(path, desired, 0o644); err != nil {
				return result, fmt.Errorf("write agent file %s: %w", name, err)
			}
			result.Changed = true
			result.Files = append(result.Files, path)
		}
		// Hash the bytes at the installed destination rather than the template.
		actual, err := os.ReadFile(path)
		if err != nil {
			return result, fmt.Errorf("read installed agent %s: %w", name, err)
		}
		if string(actual) != string(desired) {
			return result, fmt.Errorf("agent file changed after write: %s", path)
		}
		hash := managedownership.Hash(actual)
		if ledger.Files[name] != hash {
			ledger.Files[name] = hash
			ledgerChanged = true
		}
	}
	if ledgerChanged && len(ledger.Files) == 0 && ledgerExists {
		// Every entry stopped being owned: an empty ledger owns nothing.
		if _, err := journal.Remove(ledgerFile); err != nil {
			return result, fmt.Errorf("remove ownership ledger: %w", err)
		}
		result.Changed = true
		result.Files = append(result.Files, ledgerFile)
	} else if ledgerChanged {
		encoded, err := json.MarshalIndent(ledger, "", "  ")
		if err != nil {
			return result, fmt.Errorf("encode ownership ledger: %w", err)
		}
		encoded = append(encoded, '\n')
		if _, err := journal.WriteWithMode(ledgerFile, encoded, 0o644); err != nil {
			return result, fmt.Errorf("write ownership ledger: %w", err)
		}
		result.Changed = true
		result.Files = append(result.Files, ledgerFile)
	}
	settingsChanged, err := RemoveManagedAgentsFromSettings(settingsPath, skippedNames)
	if err != nil {
		return result, err
	}
	result.SettingsChanged = settingsChanged
	result.Changed = result.Changed || settingsChanged
	return result, nil
}

// RemoveManagedAgentsFromSettings migrates the settings document to the
// file-based layout by removing owned managed subagent entries. On native
// documents both the `agents` map and the earlier singular `agent` map are
// visited; legacy documents keep their plural-map-only treatment. Removal is
// ownership-gated: an entry is removed only when its content matches the
// shipped template (model/variant pins aside) and its name was not skipped on
// the file side because a user-authored file owns that name. Native documents
// also receive the root settings-authority marker so subsequent Gentle AI
// writers and restore reads stay on this document after the last managed entry
// retires; legacy documents are untouched. An unparseable document is skipped
// (the settings writers fail closed on it elsewhere).
func RemoveManagedAgentsFromSettings(settingsPath string, skipNames map[string]bool) (bool, error) {
	raw, err := os.ReadFile(settingsPath)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	root, err := filemerge.UnmarshalJSONObject(raw)
	if err != nil {
		return false, nil
	}
	native := opencode.NativeConfig(root)
	keys := settingsAgentKeys(root)
	updated := raw
	changed := false
	for _, key := range keys {
		agents, _ := root[key].(map[string]any)
		namesToRemove := []string{}
		for _, name := range Manifest {
			entry, ok := agents[name]
			if !ok || skipNames[name] {
				// A user-authored agent file owns this name: the settings entry
				// survives alongside it.
				continue
			}
			entryMap, valid := entry.(map[string]any)
			if !valid || !isManagedAgentEntry(model.AgentOpenCode, name, entryMap) {
				// User-authored settings entry: survive.
				continue
			}
			namesToRemove = append(namesToRemove, name)
		}
		if len(namesToRemove) == 0 {
			continue
		}
		next, _, err := filemerge.RemoveJSONCMembers(updated, []string{key}, namesToRemove, true)
		if err != nil {
			return changed, err
		}
		if !bytes.Equal(next, updated) {
			updated, changed = next, true
		}
	}
	if changed && native && root[opencode.SettingsAuthorityMarker] != true {
		overlay, err := json.Marshal(map[string]any{opencode.SettingsAuthorityMarker: true})
		if err != nil {
			return changed, err
		}
		next, err := filemerge.MergeJSONObjectsForPath(settingsPath, updated, overlay)
		if err != nil {
			return changed, err
		}
		if !bytes.Equal(next, updated) {
			updated, changed = next, true
		}
	}
	if !changed {
		return false, nil
	}
	result, err := filemerge.WriteFileAtomic(settingsPath, updated, filemerge.ExistingFileMode(settingsPath, 0o644))
	return result.Changed, err
}

// settingsAgentKeys lists the settings maps that may hold managed entries.
// Native documents can still carry older singular-map definitions.
func settingsAgentKeys(root map[string]any) []string {
	keys := []string{"agents"}
	if opencode.NativeConfig(root) {
		keys = append(keys, "agent")
	}
	return keys
}

// managedSettingsPins collects model/variant pins from settings entries that
// carry ownership evidence or are pins-only assignment overlays, so migration
// can carry them into agent files.
func managedSettingsPins(settingsPath string) map[string]agentPins {
	pins := make(map[string]agentPins)
	raw, err := os.ReadFile(settingsPath)
	if err != nil {
		return pins
	}
	root, err := filemerge.UnmarshalJSONObject(raw)
	if err != nil {
		return pins
	}
	for _, key := range settingsAgentKeys(root) {
		agents, _ := root[key].(map[string]any)
		for _, name := range Manifest {
			entry, ok := agents[name].(map[string]any)
			if !ok || (!isManagedAgentEntry(model.AgentOpenCode, name, entry) && !pinsOnlyEntry(entry)) {
				continue
			}
			modelPin, variantPin := "", ""
			switch rawModel := entry["model"].(type) {
			case string:
				modelPin, variantPin = rawModel, ""
				if assignment, ok := model.ParseModelReference(rawModel); ok && assignment.Effort != "" {
					modelPin, variantPin = assignment.FullID(), assignment.Effort
				}
				if variantPin == "" {
					variantPin, _ = entry["variant"].(string)
				}
			case map[string]any:
				// Expanded native selectors normalize to the same frontmatter
				// shape the string form emits: FullID plus a separate variant.
				if assignment, ok := model.ParseModelReference(rawModel); ok {
					modelPin = assignment.FullID()
					variantPin = assignment.Effort
				}
			}
			if modelPin == "" && variantPin == "" {
				continue
			}
			if _, exists := pins[name]; !exists {
				pins[name] = agentPins{model: modelPin, variant: variantPin}
			}
		}
	}
	return pins
}

// pinsOnlyEntry recognizes the model/variant overlay written by the sync model
// assignment step. Such an entry has no prompt or permission fields to prove
// template ownership, but carries the user's selected pins for a managed name.
func pinsOnlyEntry(entry map[string]any) bool {
	if _, hasModel := entry["model"]; !hasModel {
		return false
	}
	for key := range entry {
		if key != "model" && key != "variant" {
			return false
		}
	}
	return true
}

// pinsFromFile recovers pins from the frontmatter of an installed agent file,
// so repeated installs do not drop overrides whose settings entry is gone.
func pinsFromFile(data []byte) agentPins {
	var pins agentPins
	inFrontmatter := false
	for _, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "---" {
			if inFrontmatter {
				break
			}
			inFrontmatter = true
			continue
		}
		if !inFrontmatter {
			continue
		}
		if value, ok := strings.CutPrefix(trimmed, "model: "); ok {
			if s, err := strconv.Unquote(value); err == nil {
				pins.model = s
			}
		} else if value, ok := strings.CutPrefix(trimmed, "variant: "); ok {
			if s, err := strconv.Unquote(value); err == nil {
				pins.variant = s
			}
		}
	}
	return pins
}

// isManagedAgentEntry recognizes the agent shapes the installers write, in
// both the native (system/permissions) and legacy (prompt/permission) forms.
// Shape alone is not ownership: the prompt and permission content must match
// the shipped template (model/variant pins aside), or the entry is user-owned
// and survives untouched.
func isManagedAgentEntry(agent model.AgentID, name string, entry map[string]any) bool {
	if system, ok := entry["system"].(string); ok && system != "" {
		if _, hasRules := entry["permissions"].([]any); hasRules {
			hidden, _ := entry["hidden"].(bool)
			if !hidden {
				return false
			}
			owned, err := opencodeagents.NativeShape(name, entry)
			if err == nil && owned {
				// Parity roles ship a native template that NativeShape checks.
				return true
			}
			// Other managed roles (review-refuter/validator) have no parity
			// spec, so compare exactly against their native template.
			return nativeTemplateMatches(agent, name, entry)
		}
	}
	if prompt, ok := entry["prompt"].(string); ok && prompt != "" {
		if _, hasRules := entry["permission"].(map[string]any); hasRules {
			owned, err := opencodeagents.Shape(name, entry)
			return err == nil && owned
		}
	}
	return false
}

func nativeTemplateMatches(agent model.AgentID, name string, entry map[string]any) bool {
	want, err := opencodeagents.NativeEntryByName(agent, name)
	if err != nil {
		return false
	}
	gotJSON, err := json.Marshal(withoutPins(entry))
	if err != nil {
		return false
	}
	wantJSON, err := json.Marshal(withoutPins(want))
	if err != nil {
		return false
	}
	return bytes.Equal(gotJSON, wantJSON)
}

func withoutPins(entry map[string]any) map[string]any {
	comparable := make(map[string]any, len(entry))
	for k, v := range entry {
		if k == "model" || k == "variant" {
			continue
		}
		comparable[k] = v
	}
	return comparable
}

// OwnedFile pairs an authorized agent file path with the bytes that proved
// ownership, so a later removal cannot be bound to a replaced file.
type OwnedFile struct {
	Path string
	Data []byte
}

// OwnedFiles inspects the OpenCode global agents directory and reports which
// managed agent files gentle-ai owns (per the ownership ledger or exact
// managed bytes), which files were preserved as user-authored, and where the
// ownership ledger lives. Uninstall uses this to remove only owned bytes; the
// ledger itself is returned separately so it is removed last.
func OwnedFiles(homeDir string, adapter agents.Adapter) (owned []OwnedFile, skipped []string, ledgerFile string, err error) {
	if adapter.Agent() != model.AgentOpenCode {
		return nil, nil, "", nil
	}
	dir := adapter.SubAgentsDir(homeDir)
	ledgerFile = filepath.Join(dir, OwnershipLedgerFilename)
	if info, statErr := os.Lstat(dir); statErr != nil || !info.IsDir() {
		return nil, nil, ledgerFile, nil
	}
	ledger, _, readErr := managedownership.Read[ownershipLedger](ledgerFile, Manifest)
	if readErr != nil {
		return nil, nil, ledgerFile, readErr
	}
	for _, name := range Manifest {
		path := filepath.Join(dir, name+".md")
		data, exists, fileErr := managedFile(path)
		if fileErr != nil || !exists {
			continue
		}
		expected, known := ledger.Files[name]
		if known && managedownership.Hash(data) == expected {
			owned = append(owned, OwnedFile{Path: path, Data: data})
			continue
		}
		rendered, renderErr := Render(adapter.Agent(), name)
		if renderErr == nil && string(data) == rendered {
			owned = append(owned, OwnedFile{Path: path, Data: data})
			continue
		}
		skipped = append(skipped, path)
	}
	return owned, skipped, ledgerFile, nil
}

func managedFile(path string) ([]byte, bool, error) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("stat agent file %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, false, fmt.Errorf("agent file is not a regular file: %s", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false, fmt.Errorf("read agent file %s: %w", path, err)
	}
	return data, true, nil
}
