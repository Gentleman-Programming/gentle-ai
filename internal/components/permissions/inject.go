package permissions

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/gentleman-programming/gentle-ai/v5/internal/agents"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/filemerge"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/opencodeagents"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
	"github.com/gentleman-programming/gentle-ai/v5/internal/opencode"
)

type InjectionResult struct {
	Changed bool
	Files   []string
}

// TargetPath returns the file path that permission injection creates or updates
// for the adapter, or an empty string when the agent has no supported
// permission injection target. Codex has no target: gentle-ai relies on Codex's
// built-in default permissions and does not write its permissions config at all.
func TargetPath(homeDir string, adapter agents.Adapter) string {
	if agentOverlay(adapter.Agent()) == nil {
		return ""
	}
	return adapter.SettingsPath(homeDir)
}

// claudeCodeOverlayJSON sets Claude Code to bypassPermissions mode (auto-accept all).
// Valid modes: "acceptEdits", "bypassPermissions", "default", "dontAsk", "plan".
var claudeCodeOverlayJSON = []byte(`{
  "permissions": {
    "defaultMode": "bypassPermissions",
    "ask": [
      "Bash(rm -rf /)",
      "Bash(sudo rm -rf /)",
      "Bash(rm -rf ~)",
      "Bash(sudo rm -rf ~)"
    ],
    "deny": [
      "Read(.env)",
      "Read(.env.*)",
      "Edit(.env)",
      "Edit(.env.*)",
      "Read(~/.ssh/**)",
      "Edit(~/.ssh/**)",
      "Read(~/.credentials/**)",
      "Edit(~/.credentials/**)",
      "Read(~/Library/Keychains/**)",
      "Edit(~/Library/Keychains/**)",
      "Read(~/.aws/credentials)",
      "Edit(~/.aws/credentials)",
      "Read(~/.config/gh/hosts.yml)",
      "Edit(~/.config/gh/hosts.yml)",
      "Read(**/*.pem)",
      "Edit(**/*.pem)",
      "Read(**/*.key)",
      "Edit(**/*.key)",
      "Read(**/secrets/*)",
      "Edit(**/secrets/*)"
    ]
  }
}
`)

// geminiCLIOverlayJSON sets Gemini CLI to "auto_edit" mode (auto-approve edit tools).
var geminiCLIOverlayJSON = []byte(`{
  "general": {
    "defaultApprovalMode": "auto_edit"
  }
}
`)

// qwenCodeOverlayJSON sets Qwen Code to "auto_edit" mode (auto-approve edits, manual approval for shell commands).
var qwenCodeOverlayJSON = []byte(`{
  "permissions": {
    "defaultMode": "auto_edit"
  }
}
`)

// vscodeCopilotOverlayJSON enables auto-approve for VS Code Copilot chat tools.
var vscodeCopilotOverlayJSON = []byte(`{
  "chat.tools.autoApprove": true
}
`)

// agentOverlay returns the correct permission overlay for the given agent,
// or nil if the agent does not support permission injection via settings.json.
func agentOverlay(id model.AgentID) []byte {
	switch id {
	case model.AgentClaudeCode:
		return claudeCodeOverlayJSON
	case model.AgentOpenCode, model.AgentKilocode:
		return openCodeOverlayJSON
	case model.AgentGeminiCLI:
		return geminiCLIOverlayJSON
	case model.AgentQwenCode:
		return qwenCodeOverlayJSON
	case model.AgentAntigravity:
		// Antigravity manages permissions via IDE UI (Artifact Review Policy /
		// Terminal Command Auto Execution). No injectable settings.json schema.
		return nil
	case model.AgentVSCodeCopilot:
		return vscodeCopilotOverlayJSON
	case model.AgentCursor:
		// Cursor manages permissions via cli-config.json, not settings.json.
		return nil
	case model.AgentCodex:
		// Codex relies on its built-in default permissions. gentle-ai writes
		// nothing to Codex's permissions config — not a profile, and not the
		// legacy cleanup that used to strip one. Codex refuses to load a config
		// that defines a [permissions.*] profile without default_permissions,
		// so a cleanup removing the pointer while a user profile survived left
		// Codex unable to start (#1794). An old gentle-dev profile stays until
		// its owner removes it.
		return nil
	case model.AgentHermes:
		// Hermes permission format is undocumented — no overlay is injected (§14).
		return nil
	default:
		return nil
	}
}

func Inject(homeDir string, adapter agents.Adapter) (InjectionResult, error) {
	return InjectAtPath(TargetPath(homeDir, adapter), adapter)
}

// InjectAtPath writes the permission overlay to the caller-selected settings
// path while preserving each adapter's permission capability check. Only the
// OpenCode selected settings refuse symlinked, non-regular or locked files;
// other agents keep the shared writer behavior.
func InjectAtPath(settingsPath string, adapter agents.Adapter) (InjectionResult, error) {
	if settingsPath == "" {
		return InjectionResult{}, nil
	}

	overlay := agentOverlay(adapter.Agent())
	if overlay == nil {
		return InjectionResult{}, nil
	}
	if adapter.Agent() == model.AgentOpenCode {
		if err := filemerge.RefuseLockedSettingsFile(settingsPath); err != nil {
			return InjectionResult{}, err
		}
	}

	// Native V2 documents take the ordered `permissions` rule list: convert
	// the safety overlay to rules and merge them beside the user's rules.
	// Everything stays legacy for legacy documents and other adapters.
	if adapter.Agent() == model.AgentOpenCode {
		raw, readErr := os.ReadFile(settingsPath)
		if readErr != nil && !os.IsNotExist(readErr) {
			return InjectionResult{}, readErr
		}
		if readErr == nil {
			nativeOverlay, native, err := openCodeNativeOverlay(raw)
			if err != nil {
				return InjectionResult{}, err
			}
			if native {
				added, err := addedNativeRuleTriples(raw, nativeOverlay)
				if err != nil {
					return InjectionResult{}, err
				}
				writeResult, err := mergeJSONFile(settingsPath, nativeOverlay, filemerge.MergeJSONObjectsForPath)
				if err != nil {
					return InjectionResult{}, err
				}
				if len(added) > 0 {
					if err := recordAddedNativeRules(settingsPath, added); err != nil {
						return InjectionResult{}, err
					}
				}
				return InjectionResult{Changed: writeResult.Changed, Files: []string{settingsPath}}, nil
			}
		}
	}

	merge := filemerge.MergeJSONObjectsForPath
	switch adapter.Agent() {
	case model.AgentClaudeCode:
		merge = mergeClaudeCodePermissionsForPath
	case model.AgentOpenCode:
		merge = filemerge.MergeOpenCodeJSONDefaultsForPath
	case model.AgentKilocode:
		merge = filemerge.MergeJSONDefaultsForPath
	}
	if adapter.Agent() == model.AgentOpenCode || adapter.Agent() == model.AgentKilocode {
		defaultsMerge := merge
		merge = func(path string, base, overlay []byte) ([]byte, error) {
			base = upgradeUntouchedRemoteAsk(base)
			return defaultsMerge(path, base, withoutRulesLooserThanUserDefault(base, overlay))
		}
	}
	writeResult, err := mergeJSONFile(settingsPath, overlay, merge)
	if err != nil {
		return InjectionResult{}, err
	}

	return InjectionResult{Changed: writeResult.Changed, Files: []string{settingsPath}}, nil
}

// openCodeNativeOverlay converts the OpenCode safety overlay into the native
// ordered `permissions` rule list for documents that already are native V2.
// Existing user rules keep their order; missing overlay rules are inserted at
// their precedence position, and any rule looser than the user's action-wide
// default is dropped. The second return reports whether the document is
// native; a false value falls back to the legacy object merge.
func openCodeNativeOverlay(raw []byte) ([]byte, bool, error) {
	root, err := filemerge.UnmarshalJSONObject(raw)
	if err != nil {
		return nil, false, err
	}
	if !opencode.NativeConfig(root) {
		return nil, false, nil
	}
	if err := filemerge.RejectDuplicateJSONKeys(raw); err != nil {
		return nil, false, err
	}
	legacy, err := filemerge.UnmarshalJSONObject(openCodeOverlayJSON)
	if err != nil {
		return nil, false, err
	}
	permission, _ := legacy["permission"].(map[string]any)
	rules := opencodeagents.NativeRules(permission)
	existing, _ := root["permissions"].([]any)
	current := make([]map[string]any, 0, len(existing))
	for _, item := range existing {
		rule, _ := item.(map[string]any)
		if rule == nil {
			continue
		}
		current = append(current, rule)
	}
	rules = withoutNativeRulesLooserThanUserDefault(current, rules)
	overlay, err := json.Marshal(map[string]any{"permissions": opencodeagents.MergeRulesByPrecedence(current, rules)})
	if err != nil {
		return nil, false, err
	}
	return overlay, true, nil
}

const nativeRulesLedgerVersion = 1

type nativeRulesLedger struct {
	Version int      `json:"version"`
	Added   []string `json:"added"`
}

// NativeRulesLedgerPath is the sidecar recording the ordered native permission
// rules that injection actually added to settingsPath. A user-authored rule
// identical to a managed triple is deduplicated by the merge and never recorded.
func NativeRulesLedgerPath(settingsPath string) string {
	return filepath.Join(filepath.Dir(settingsPath), ".gentle-ai-native-rules-"+filepath.Base(settingsPath)+".json")
}

func addedNativeRuleTriples(beforeRaw, afterRaw []byte) (map[string]struct{}, error) {
	before, err := nativeRuleTripleCounts(beforeRaw)
	if err != nil {
		return nil, err
	}
	after, err := nativeRuleTripleCounts(afterRaw)
	if err != nil {
		return nil, err
	}
	added := make(map[string]struct{})
	for triple, count := range after {
		if count > before[triple] {
			added[triple] = struct{}{}
		}
	}
	return added, nil
}

func nativeRuleTripleCounts(raw []byte) (map[string]int, error) {
	root, err := filemerge.UnmarshalJSONObject(raw)
	if err != nil {
		return nil, fmt.Errorf("decode native permission document: %w", err)
	}
	rules, _ := root["permissions"].([]any)
	counts := make(map[string]int, len(rules))
	for _, item := range rules {
		rule, ok := item.(map[string]any)
		if !ok {
			continue
		}
		action, _ := rule["action"].(string)
		resource, _ := rule["resource"].(string)
		effect, _ := rule["effect"].(string)
		counts[action+"\x00"+resource+"\x00"+effect]++
	}
	return counts, nil
}

func recordAddedNativeRules(settingsPath string, added map[string]struct{}) error {
	ledgerPath := NativeRulesLedgerPath(settingsPath)
	recorded := make(map[string]struct{}, len(added))
	if raw, err := os.ReadFile(ledgerPath); err == nil {
		var existing nativeRulesLedger
		if err := json.Unmarshal(raw, &existing); err == nil && existing.Version == nativeRulesLedgerVersion {
			for _, triple := range existing.Added {
				recorded[triple] = struct{}{}
			}
		}
	}
	for triple := range added {
		recorded[triple] = struct{}{}
	}
	triples := make([]string, 0, len(recorded))
	for triple := range recorded {
		triples = append(triples, triple)
	}
	slices.Sort(triples)
	encoded, err := json.Marshal(nativeRulesLedger{Version: nativeRulesLedgerVersion, Added: triples})
	if err != nil {
		return fmt.Errorf("encode native permission rules ledger: %w", err)
	}
	if _, err := filemerge.WriteFileAtomic(ledgerPath, encoded, 0o600); err != nil {
		return fmt.Errorf("write native permission rules ledger: %w", err)
	}
	return nil
}

// ManagedNativeRuleTriples returns the ordered native permission triples that
// may be removed for settingsPath. When injection recorded its additions in
// the sidecar ledger, only those triples are returned; otherwise the legacy
// content-based derivation is used for documents written before the ledger.
func ManagedNativeRuleTriples(raw []byte, adapter agents.Adapter, settingsPath string) (map[string]struct{}, error) {
	if adapter.Agent() != model.AgentOpenCode {
		return nil, nil
	}
	if settingsPath != "" {
		if ledgerRaw, err := os.ReadFile(NativeRulesLedgerPath(settingsPath)); err == nil {
			var ledger nativeRulesLedger
			if err := json.Unmarshal(ledgerRaw, &ledger); err != nil {
				return nil, fmt.Errorf("decode native permission rules ledger: %w", err)
			}
			if ledger.Version != nativeRulesLedgerVersion {
				return nil, fmt.Errorf("unsupported native permission rules ledger version %d", ledger.Version)
			}
			triples := make(map[string]struct{}, len(ledger.Added))
			for _, triple := range ledger.Added {
				triples[triple] = struct{}{}
			}
			return triples, nil
		} else if !os.IsNotExist(err) {
			return nil, fmt.Errorf("read native permission rules ledger: %w", err)
		}
	}
	dir, err := os.MkdirTemp("", "gentle-ai-perm-rules-")
	if err != nil {
		return nil, fmt.Errorf("create temp dir for permission rule derivation: %w", err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "opencode.json")
	if err := os.WriteFile(path, []byte("{\"permissions\":[]}\n"), 0o600); err != nil {
		return nil, fmt.Errorf("seed native permission document: %w", err)
	}
	if _, err := InjectAtPath(path, adapter); err != nil {
		return nil, fmt.Errorf("inject managed permission rules: %w", err)
	}
	injected, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read injected permission rules: %w", err)
	}
	counts, err := nativeRuleTripleCounts(injected)
	if err != nil {
		return nil, err
	}
	triples := make(map[string]struct{}, len(counts))
	for triple := range counts {
		triples[triple] = struct{}{}
	}
	return triples, nil
}

// withoutNativeRulesLooserThanUserDefault drops managed rules looser than a
// user's action-wide ("*") rule. Under the host's last-match semantics such a
// rule would follow the user's rule and turn a global deny or ask into a grant.
// A catch-all rule on action "*" raises the floor for every action. Floors
// follow the last applicable rule in host precedence order, not the strictest
// one ever seen: a user deny followed by an allow ends at allow.
func withoutNativeRulesLooserThanUserDefault(existing, incoming []map[string]any) []map[string]any {
	strictness := map[string]int{"allow": 0, "ask": 1, "deny": 2}
	floorFor := func(action string) int {
		floor := 0
		for _, rule := range existing {
			if resource, _ := rule["resource"].(string); resource != "*" {
				continue
			}
			ra, _ := rule["action"].(string)
			if ra != action && ra != "*" {
				continue
			}
			effect, _ := rule["effect"].(string)
			if level, ok := strictness[effect]; ok {
				floor = level
			}
		}
		return floor
	}
	kept := make([]map[string]any, 0, len(incoming))
	for _, rule := range incoming {
		action, _ := rule["action"].(string)
		effect, _ := rule["effect"].(string)
		if strictness[effect] < floorFor(action) {
			continue
		}
		kept = append(kept, rule)
	}
	return kept
}

// staleClaudeCodeDenyRules maps the cwd-relative home rules earlier releases
// wrote to their home-anchored replacements (#5280).
var staleClaudeCodeDenyRules = map[string]string{
	"Read(.ssh/*)":               "Read(~/.ssh/**)",
	"Edit(.ssh/*)":               "Edit(~/.ssh/**)",
	"Read(.credentials/*)":       "Read(~/.credentials/**)",
	"Edit(.credentials/*)":       "Edit(~/.credentials/**)",
	"Read(Library/Keychains/*)":  "Read(~/Library/Keychains/**)",
	"Edit(Library/Keychains/*)":  "Edit(~/Library/Keychains/**)",
	"Read(.aws/credentials)":     "Read(~/.aws/credentials)",
	"Edit(.aws/credentials)":     "Edit(~/.aws/credentials)",
	"Read(.config/gh/hosts.yml)": "Read(~/.config/gh/hosts.yml)",
	"Edit(.config/gh/hosts.yml)": "Edit(~/.config/gh/hosts.yml)",
}

// mergeClaudeCodePermissionsForPath seeds deny only when absent. Existing lists,
// including an explicit empty list, belong to the user; reinjection must neither
// replace them nor append defaults that undo a deliberately narrowed policy. It
// anchors stale package deny rules in place and appends managed ask rules after
// the user's ones, dropping duplicates on reinjection.
func mergeClaudeCodePermissionsForPath(path string, base, overlay []byte) ([]byte, error) {
	existing, err := filemerge.UnmarshalJSONObject(base)
	if err != nil {
		return filemerge.MergeJSONObjectsForPath(path, base, overlay)
	}
	permissions, _ := existing["permissions"].(map[string]any)
	defaults, err := filemerge.UnmarshalJSONObject(overlay)
	if err != nil {
		return nil, err
	}
	if defaultPermissions, ok := defaults["permissions"].(map[string]any); ok {
		if _, exists := permissions["deny"]; exists {
			delete(defaultPermissions, "deny")
			if deny, ok := permissions["deny"].([]any); ok {
				defaultPermissions["deny"] = anchorStaleClaudeCodeDenyRules(deny)
			}
		}
		if managedAsk, ok := defaultPermissions["ask"].([]any); ok {
			if userAsk, ok := permissions["ask"].([]any); ok {
				seen := make(map[string]bool, len(userAsk)+len(managedAsk))
				combined := make([]any, 0, len(userAsk)+len(managedAsk))
				for _, rules := range [][]any{userAsk, managedAsk} {
					for _, rule := range rules {
						name, _ := rule.(string)
						if name != "" && seen[name] {
							continue
						}
						if name != "" {
							seen[name] = true
						}
						combined = append(combined, rule)
					}
				}
				defaultPermissions["ask"] = combined
			}
		}
	}
	overlay, err = json.Marshal(defaults)
	if err != nil {
		return nil, err
	}
	return filemerge.MergeJSONObjectsForPath(path, base, overlay)
}

func anchorStaleClaudeCodeDenyRules(deny []any) []any {
	present := map[string]bool{}
	for _, rule := range deny {
		if name, ok := rule.(string); ok {
			present[name] = true
		}
	}
	anchored := make([]any, 0, len(deny))
	for _, rule := range deny {
		name, _ := rule.(string)
		if replacement, stale := staleClaudeCodeDenyRules[name]; stale {
			if present[replacement] {
				continue
			}
			present[replacement] = true
			rule = replacement
		}
		anchored = append(anchored, rule)
	}
	return anchored
}

// upgradeUntouchedRemoteAsk rewrites the v5.1.0 remote-command overlay from
// "ask" to "deny" (#4324, #5285). The defaults merge never overwrites existing
// values and the last match wins, so an upgraded install would otherwise keep
// asking for ssh/scp/sftp/rsync while fresh installs deny them. Only the
// untouched fingerprint is migrated: all eight keys present with the value
// "ask". If any key is missing or has another value the user customized it, so
// base is returned unchanged. Key order is preserved because it decides which
// rule wins. Any parse problem also returns base unchanged.
func upgradeUntouchedRemoteAsk(base []byte) []byte {
	root, ok := parseOrderedObject(base)
	if !ok {
		return base
	}
	permission, ok := root.get("permission")
	if !ok {
		return base
	}
	permissionObject, ok := parseOrderedObject(permission)
	if !ok {
		return base
	}
	bash, ok := permissionObject.get("bash")
	if !ok {
		return base
	}
	bashObject, ok := parseOrderedObject(bash)
	if !ok {
		return base
	}
	fingerprint := map[string]bool{}
	for _, command := range openCodeRemoteCommands {
		fingerprint[command] = true
		fingerprint[command+" *"] = true
	}
	seen := 0
	for _, entry := range bashObject {
		if !fingerprint[entry.key] {
			continue
		}
		if string(entry.value) != `"ask"` {
			return base
		}
		seen++
	}
	if seen != len(fingerprint) {
		return base
	}
	for i, entry := range bashObject {
		if fingerprint[entry.key] {
			bashObject[i].value = json.RawMessage(`"deny"`)
		}
	}
	permissionObject.set("bash", bashObject.encode())
	root.set("permission", permissionObject.encode())
	return root.encode()
}

type orderedEntry struct {
	key   string
	value json.RawMessage
}

type orderedObject []orderedEntry

func (o orderedObject) get(key string) (json.RawMessage, bool) {
	for _, entry := range o {
		if entry.key == key {
			return entry.value, true
		}
	}
	return nil, false
}

func (o orderedObject) set(key string, value []byte) {
	for i := range o {
		if o[i].key == key {
			o[i].value = value
		}
	}
}

func (o orderedObject) encode() []byte {
	var encoded bytes.Buffer
	encoded.WriteByte('{')
	for i, entry := range o {
		if i > 0 {
			encoded.WriteByte(',')
		}
		name, _ := json.Marshal(entry.key)
		encoded.Write(name)
		encoded.WriteByte(':')
		encoded.Write(entry.value)
	}
	encoded.WriteByte('}')
	return encoded.Bytes()
}

// parseOrderedObject reads a JSON object keeping its key order. It reports
// false for anything that is not a well-formed object with unique keys.
func parseOrderedObject(raw []byte) (orderedObject, bool) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return nil, false
	}
	object := orderedObject{}
	seen := map[string]bool{}
	for decoder.More() {
		token, err := decoder.Token()
		key, isString := token.(string)
		if err != nil || !isString || seen[key] {
			return nil, false
		}
		seen[key] = true
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, false
		}
		object = append(object, orderedEntry{key: key, value: value})
	}
	if token, err := decoder.Token(); err != nil || token != json.Delim('}') {
		return nil, false
	}
	return object, true
}

// withoutRulesLooserThanUserDefault drops overlay tool rules looser than the
// user's root permission "*" (deny is stricter than ask, ask than allow).
// Merged into a tool map the user scoped, such a rule follows the root "*" and,
// as the last match, would loosen the user's default.
func withoutRulesLooserThanUserDefault(base, overlay []byte) []byte {
	strictness := map[string]int{"allow": 0, "ask": 1, "deny": 2}
	root, err := filemerge.UnmarshalJSONObject(base)
	if err != nil {
		return overlay
	}
	permission, _ := root["permission"].(map[string]any)
	rootAction, _ := permission["*"].(string)
	if patterns, ok := permission["*"].(map[string]any); ok {
		rootAction, _ = patterns["*"].(string)
	}
	floor, ok := strictness[rootAction]
	if !ok || floor == 0 {
		return overlay
	}
	defaults, err := filemerge.UnmarshalJSONObject(overlay)
	if err != nil {
		return overlay
	}
	rules, _ := defaults["permission"].(map[string]any)
	for _, value := range rules {
		patterns, _ := value.(map[string]any)
		for pattern, action := range patterns {
			if name, _ := action.(string); strictness[name] < floor {
				delete(patterns, pattern)
			}
		}
	}
	encoded, err := json.Marshal(defaults)
	if err != nil {
		return overlay
	}
	return encoded
}

func mergeJSONFile(path string, overlay []byte, merge func(string, []byte, []byte) ([]byte, error)) (filemerge.WriteResult, error) {
	baseJSON, err := osReadFile(path)
	if err != nil {
		return filemerge.WriteResult{}, err
	}

	merged, err := merge(path, baseJSON, overlay)
	if err != nil {
		return filemerge.WriteResult{}, err
	}

	return filemerge.WriteFileAtomic(path, merged, filemerge.ExistingFileMode(path, 0o644))
}

var osReadFile = func(path string) ([]byte, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read json file %q: %w", path, err)
	}

	return content, nil
}
