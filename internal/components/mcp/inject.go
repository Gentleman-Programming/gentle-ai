package mcp

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/BurntSushi/toml"
	"gopkg.in/yaml.v3"

	"github.com/gentleman-programming/gentle-ai/v5/internal/agents"
	"github.com/gentleman-programming/gentle-ai/v5/internal/agents/claude"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/filemerge"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
	"github.com/gentleman-programming/gentle-ai/v5/internal/system"
	"github.com/gentleman-programming/gentle-ai/v5/internal/versions"
)

type InjectionResult struct {
	Changed bool
	Files   []string
}

// Inject registers the Context7 MCP server for the adapter. targetDir is the
// scoped injection root (the home directory for user scope, the workspace for
// workspace scope). Claude Code user-scope registration goes to ~/.claude.json,
// the only user-scope file Claude Code reads MCP servers from (issue #1868);
// workspace scope writes project-scoped servers to <project-root>/.mcp.json,
// the file Claude Code loads project MCP servers from, then removes the inert
// mcpServers block the legacy workspace path wrote into .claude/settings.json
// (issue #2213).
func Inject(homeDir, targetDir string, adapter agents.Adapter) (InjectionResult, error) {
	return InjectAtSettingsPath(homeDir, targetDir, adapter, "")
}

// InjectAtSettingsPath keeps MCP assets in targetDir while merging OpenCode
// settings into the selected file when provided by the caller.
func InjectAtSettingsPath(homeDir, targetDir string, adapter agents.Adapter, selectedSettingsPath string) (InjectionResult, error) {
	if !adapter.SupportsMCP() {
		return InjectionResult{}, nil
	}

	switch adapter.MCPStrategy() {
	case model.StrategySeparateMCPFiles:
		if adapter.Agent() == model.AgentClaudeCode {
			if targetDir == homeDir {
				return injectClaudeUserConfig(homeDir, adapter)
			}
			return injectClaudeWorkspaceMCPJSON(targetDir, adapter)
		}
		return injectSeparateFile(targetDir, adapter)
	case model.StrategyMergeIntoSettings:
		return injectMergeIntoSettings(targetDir, adapter, selectedSettingsPath)
	case model.StrategyMCPConfigFile:
		return injectMCPConfigFile(targetDir, adapter)
	case model.StrategyTOMLFile:
		return injectTOMLFile(targetDir, adapter)
	case model.StrategyMergeIntoYAML:
		return injectYAMLFile(targetDir, adapter)
	default:
		return InjectionResult{}, fmt.Errorf("mcp injector does not support MCP strategy %d for agent %q", adapter.MCPStrategy(), adapter.Agent())
	}
}

// context7Args returns the pinned args slice for the Context7 MCP server.
func context7Args() []string {
	return []string{"-y", "--package=@upstash/context7-mcp@" + versions.Context7MCP, "--", "context7-mcp"}
}

// injectTOMLFile upserts the [mcp_servers.context7] block into a TOML-based
// agent config file (e.g. ~/.codex/config.toml) using Context7's remote MCP
// endpoint. The file is created if it does not yet exist.
func injectTOMLFile(homeDir string, adapter agents.Adapter) (InjectionResult, error) {
	if adapter.Agent() == model.AgentCodex {
		if err := system.ValidateCodexHome(homeDir); err != nil {
			return InjectionResult{}, err
		}
	}
	configPath := adapter.MCPConfigPath(homeDir, "context7")

	target := filemerge.ManagedTarget(homeDir, configPath)
	existingBytes, err := osReadFile(target)
	if err != nil {
		return InjectionResult{}, fmt.Errorf("read TOML config %q: %w", configPath, err)
	}

	var config map[string]any
	if _, err := toml.Decode(string(existingBytes), &config); err != nil {
		return InjectionResult{}, fmt.Errorf("parse TOML config %q: %w", configPath, err)
	}
	if entry, exists := context7Entry(config, "mcp_servers"); exists && !isManagedContext7Entry(entry) {
		return InjectionResult{Files: []string{configPath}}, nil
	}
	existing := string(existingBytes)
	updated := filemerge.UpsertCodexRemoteMCPServerBlock(existing, "context7", "https://mcp.context7.com/mcp")

	writeResult, err := filemerge.WriteFileAtomic(target, []byte(updated), 0o644)
	if err != nil {
		return InjectionResult{}, fmt.Errorf("write TOML config %q: %w", configPath, err)
	}

	return InjectionResult{Changed: writeResult.Changed, Files: []string{configPath}}, nil
}

// injectYAMLFile upserts the context7 MCP server block into a YAML-based agent
// config file (e.g. ~/.hermes/config.yaml) via the filemerge YAML helpers.
// The file is created if it does not yet exist. The upsert is idempotent and
// comment-preserving — user content outside the managed block is untouched.
func injectYAMLFile(homeDir string, adapter agents.Adapter) (InjectionResult, error) {
	configPath := adapter.MCPConfigPath(homeDir, "context7")

	target := filemerge.ManagedTarget(homeDir, configPath)
	raw, err := os.ReadFile(target)
	var existingBytes []byte
	switch {
	case err == nil:
		existingBytes = raw
	case os.IsNotExist(err):
		existingBytes = nil
	default:
		return InjectionResult{}, fmt.Errorf("read YAML config %q: %w", configPath, err)
	}

	var config map[string]any
	if err := yaml.Unmarshal(existingBytes, &config); err != nil {
		return InjectionResult{}, fmt.Errorf("parse YAML config %q: %w", configPath, err)
	}
	if entry, exists := context7Entry(config, "mcp_servers"); exists && !isManagedContext7Entry(entry) {
		return InjectionResult{Files: []string{configPath}}, nil
	}
	existing := string(existingBytes)
	updated := filemerge.UpsertHermesContext7Block(existing)

	writeResult, err := filemerge.WriteFileAtomic(target, []byte(updated), 0o644)
	if err != nil {
		return InjectionResult{}, fmt.Errorf("write YAML config %q: %w", configPath, err)
	}

	return InjectionResult{Changed: writeResult.Changed, Files: []string{configPath}}, nil
}

// injectSeparateFile writes a standalone JSON file per MCP server.
func injectSeparateFile(homeDir string, adapter agents.Adapter) (InjectionResult, error) {
	path := adapter.MCPConfigPath(homeDir, "context7")
	target := filemerge.ManagedTarget(homeDir, path)
	base, err := osReadFile(target)
	if err != nil {
		return InjectionResult{}, err
	}
	if entry, parseErr := filemerge.UnmarshalJSONObject(base); len(base) > 0 && (parseErr != nil || !isManagedContext7Entry(entry)) {
		return InjectionResult{Files: []string{path}}, nil
	}
	writeResult, err := filemerge.WriteFileAtomic(target, DefaultContext7ServerJSON(), 0o644)
	if err != nil {
		return InjectionResult{}, err
	}

	return InjectionResult{Changed: writeResult.Changed, Files: []string{path}}, nil
}

// injectMergeIntoSettings merges MCP servers into a config file (OpenCode opencode.json, Gemini settings.json).
func injectMergeIntoSettings(homeDir string, adapter agents.Adapter, selectedSettingsPath string) (InjectionResult, error) {
	settingsPath := adapter.SettingsPath(homeDir)
	if adapter.Agent() == model.AgentOpenCode && selectedSettingsPath != "" {
		settingsPath = selectedSettingsPath
	}
	if settingsPath == "" {
		return InjectionResult{}, nil
	}

	// Only OpenCode settings refuse links, so they are never resolved here.
	if adapter.Agent() == model.AgentOpenCode {
		return injectOpenCodeMergeIntoSettings(settingsPath, settingsPath, adapter.Agent())
	}
	target := filemerge.ManagedTarget(homeDir, settingsPath)

	var result InjectionResult
	var err error
	switch adapter.Agent() {
	case model.AgentKilocode:
		result, err = injectOpenCodeMergeIntoSettings(settingsPath, target, adapter.Agent())
	case model.AgentOpenClaw:
		result, err = injectOpenClawMergeIntoSettings(settingsPath, target)
	default:
		var write filemerge.WriteResult
		write, err = mergeJSONFile(settingsPath, target, DefaultContext7OverlayJSON())
		result.Changed = write.Changed
	}
	if err != nil {
		return InjectionResult{}, err
	}
	result.Files = []string{settingsPath}
	return result, nil
}

// injectOpenCodeMergeIntoSettings serves OpenCode and its Kilocode fork. Both
// refuse symlinked settings; only OpenCode's are also checked for locks here.
func injectOpenCodeMergeIntoSettings(settingsPath, target string, agent model.AgentID) (InjectionResult, error) {
	if agent == model.AgentOpenCode {
		if err := filemerge.RefuseLockedSettingsFile(settingsPath); err != nil {
			return InjectionResult{}, err
		}
	}
	baseJSON, err := osReadFile(target)
	if err != nil {
		return InjectionResult{}, err
	}

	merged, err := mergeContext7JSON(settingsPath, baseJSON, OpenCodeContext7OverlayJSON())
	if err != nil {
		return InjectionResult{}, err
	}

	settingsWrite, err := filemerge.WriteFileAtomic(target, merged, filemerge.ExistingFileMode(target, 0o644))
	if err != nil {
		return InjectionResult{}, err
	}

	return InjectionResult{Changed: settingsWrite.Changed, Files: []string{settingsPath}}, nil
}

func mergeSettingsJSON(path string, baseJSON, overlay []byte) ([]byte, error) {
	return filemerge.MergeJSONObjectsForPath(path, baseJSON, overlay)
}

func injectOpenClawMergeIntoSettings(settingsPath, target string) (InjectionResult, error) {
	baseJSON, err := osReadFile(target)
	if err != nil {
		return InjectionResult{}, err
	}

	root, _ := filemerge.UnmarshalJSONObject(baseJSON)
	_, legacy := root["mcpServers"]
	if entry, exists := context7Entry(root, "mcp", "servers"); exists && !legacy && !isManagedContext7Entry(entry) {
		return InjectionResult{Files: []string{settingsPath}}, nil
	}
	normalized, err := migrateOpenClawLegacyMCPServers(settingsPath, baseJSON)
	if err != nil {
		return InjectionResult{}, err
	}

	merged, err := mergeContext7JSON(settingsPath, normalized, OpenClawContext7OverlayJSON())
	if err != nil {
		return InjectionResult{}, err
	}

	settingsWrite, err := filemerge.WriteFileAtomic(target, merged, filemerge.ExistingFileMode(target, 0o644))
	if err != nil {
		return InjectionResult{}, err
	}

	return InjectionResult{Changed: settingsWrite.Changed, Files: []string{settingsPath}}, nil
}

func migrateOpenClawLegacyMCPServers(settingsPath string, baseJSON []byte) ([]byte, error) {
	normalized, err := filemerge.MergeJSONObjectsForPath(settingsPath, baseJSON, []byte("{}"))
	if err != nil {
		return nil, err
	}

	root, err := filemerge.UnmarshalJSONObject(normalized)
	if err != nil {
		return nil, fmt.Errorf("unmarshal openclaw settings json: %w", err)
	}

	legacyServers, ok := root["mcpServers"].(map[string]any)
	if !ok {
		return normalized, nil
	}

	mcp, ok := root["mcp"].(map[string]any)
	if !ok {
		mcp = map[string]any{}
		root["mcp"] = mcp
	}

	servers, ok := mcp["servers"].(map[string]any)
	if !ok {
		servers = map[string]any{}
		mcp["servers"] = servers
	}

	for name, server := range legacyServers {
		if _, exists := servers[name]; !exists {
			servers[name] = server
		}
	}
	delete(root, "mcpServers")

	migrated, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal migrated openclaw settings json: %w", err)
	}

	return append(migrated, '\n'), nil
}

// injectClaudeUserConfig registers Context7 in ~/.claude.json, the only
// user-scope location Claude Code reads MCP servers from — settings.json
// silently ignores the top-level mcpServers key earlier versions wrote
// (issue #1868).
func injectClaudeUserConfig(homeDir string, adapter agents.Adapter) (InjectionResult, error) {
	overlay := []byte(`{"mcpServers":{"context7":{"__replace__":` + string(DefaultContext7ServerJSON()) + `}}}`)
	writeResult, configPath, err := claude.MergeUserMCPServer(homeDir, "context7", overlay, isManagedContext7Entry)
	if err != nil {
		return InjectionResult{}, err
	}

	changed := writeResult.Changed
	files := []string{configPath}
	// Best-effort: the block is inert, so a settings.json that cannot be
	// rewritten must not fail the injection that already succeeded above.
	settingsPath := adapter.SettingsPath(homeDir)
	if settingsChanged, cleanupErr := removeInertSettingsMCPServers(homeDir, settingsPath, configPath); cleanupErr == nil && settingsChanged {
		changed = true
		files = append(files, settingsPath)
	}

	return InjectionResult{Changed: changed, Files: files}, nil
}

// injectClaudeWorkspaceMCPJSON registers Context7 in <project-root>/.mcp.json,
// the file Claude Code loads project-scoped MCP servers from. The merge
// preserves unrelated servers and any other top-level config the user authored,
// and a backup is already snapshotted by the installer before this step runs.
// It also removes the inert mcpServers block the legacy workspace path wrote
// into <project-root>/.claude/settings.json, which Claude Code ignores for MCP
// discovery (issue #2213).
func injectClaudeWorkspaceMCPJSON(workspaceDir string, adapter agents.Adapter) (InjectionResult, error) {
	mcpPath := filepath.Join(workspaceDir, ".mcp.json")
	target, err := filemerge.ResolveManagedPath(workspaceDir, mcpPath)
	if err != nil {
		return InjectionResult{}, err
	}
	mcpWrite, err := mergeJSONFile(mcpPath, target, DefaultContext7OverlayJSON())
	if err != nil {
		return InjectionResult{}, fmt.Errorf("merge context7 into %q: %w", mcpPath, err)
	}

	changed := mcpWrite.Changed
	files := []string{mcpPath}
	// Best-effort cleanup of the inert settings.json block the legacy path wrote.
	settingsPath := adapter.SettingsPath(workspaceDir)
	if settingsChanged, cleanupErr := removeInertSettingsMCPServers(workspaceDir, settingsPath, mcpPath); cleanupErr == nil && settingsChanged {
		changed = true
		files = append(files, settingsPath)
	}
	return InjectionResult{Changed: changed, Files: files}, nil
}

// releasedContext7ManagedDefaults contains complete persisted entries in canonical
// JSON key order, not overlay directives. Extra fields or different pins never match.
var releasedContext7ManagedDefaults = []string{
	`{"args":["-y","@upstash/context7-mcp"],"command":"npx"}`,                                     // v1.0.0: mcp/context7.go
	`{"args":["-y","--package=@upstash/context7-mcp@2.2.5","--","context7-mcp"],"command":"npx"}`, // v1.30.0: mcp/context7.go + versions.Context7MCP; Codex v1.36.0, Hermes v3.7.0
	`{"enabled":true,"type":"remote","url":"https://mcp.context7.com/mcp"}`,                       // v1.6.0: mcp/context7.go (OpenCode)
	`{"type":"http","url":"https://mcp.context7.com/mcp"}`,                                        // v1.6.0: mcp/context7.go (VS Code)
	`{"serverUrl":"https://mcp.context7.com/mcp"}`,                                                // v1.10.0: mcp/context7.go (Antigravity)
	`{"transport":"http","url":"https://mcp.context7.com/mcp"}`,                                   // v1.30.0: mcp/context7.go (Kimi)
	`{"url":"https://mcp.context7.com/mcp"}`,                                                      // v1.37.0: mcp/inject.go (Codex)
}

func isManagedContext7Entry(entry any) bool {
	canonical, err := json.Marshal(entry)
	return err == nil && slices.Contains(releasedContext7ManagedDefaults, string(canonical))
}

// removeInertSettingsMCPServers removes an inert, managed-only settings block.
// Unparsable settings and customized entries are left untouched, and so is a
// settings file linked to registryPath: there the block is the active one.
func removeInertSettingsMCPServers(root, settingsPath, registryPath string) (bool, error) {
	if settingsPath == "" || sameFile(settingsPath, registryPath) {
		return false, nil
	}
	target := filemerge.ManagedTarget(root, settingsPath)
	raw, err := osReadFile(target)
	if err != nil {
		return false, err
	}
	settings, err := filemerge.UnmarshalJSONObject(raw)
	if err != nil {
		return false, nil
	}
	servers, ok := settings["mcpServers"].(map[string]any)
	if !ok || len(servers) != 1 {
		return false, nil
	}
	entry, ok := servers["context7"]
	if !ok || !isManagedContext7Entry(entry) {
		return false, nil
	}
	delete(settings, "mcpServers")

	encoded, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return false, fmt.Errorf("marshal cleaned settings json: %w", err)
	}

	writeResult, err := filemerge.WriteFileAtomic(target, append(encoded, '\n'), filemerge.ExistingFileMode(target, 0o644))
	if err != nil {
		return false, err
	}

	return writeResult.Changed, nil
}

// sameFile reports whether both paths lead to one existing file.
func sameFile(a, b string) bool {
	infoA, errA := os.Stat(a)
	infoB, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(infoA, infoB)
}

// injectMCPConfigFile writes to a dedicated mcp.json config file (Cursor pattern).
func injectMCPConfigFile(homeDir string, adapter agents.Adapter) (InjectionResult, error) {
	path := adapter.MCPConfigPath(homeDir, "context7")
	if path == "" {
		return InjectionResult{}, nil
	}

	overlay := DefaultContext7OverlayJSON()
	if adapter.Agent() == model.AgentVSCodeCopilot {
		overlay = VSCodeContext7OverlayJSON()
	}
	if adapter.Agent() == model.AgentAntigravity {
		overlay = AntigravityContext7OverlayJSON()
	}
	if adapter.Agent() == model.AgentKimi {
		overlay = KimiContext7OverlayJSON()
	}

	// For mcp.json pattern, merge the server config as a named entry.
	target := filemerge.ManagedTarget(homeDir, path)
	settingsWrite, err := mergeJSONFile(path, target, overlay)
	if err != nil {
		return InjectionResult{}, err
	}

	return InjectionResult{Changed: settingsWrite.Changed, Files: []string{path}}, nil
}

// mergeJSONFile merges overlay into target, the file path resolves to. The
// configured path, not the link target, selects the document format.
func mergeJSONFile(path, target string, overlay []byte) (filemerge.WriteResult, error) {
	baseJSON, err := osReadFile(target)
	if err != nil {
		return filemerge.WriteResult{}, err
	}

	merged, err := mergeContext7JSON(path, baseJSON, overlay)
	if err != nil {
		return filemerge.WriteResult{}, err
	}

	return filemerge.WriteFileAtomic(target, merged, filemerge.ExistingFileMode(target, 0o644))
}

func context7Entry(root map[string]any, keys ...string) (any, bool) {
	for _, key := range keys {
		root, _ = root[key].(map[string]any)
	}
	entry, exists := root["context7"]
	return entry, exists
}

func mergeContext7JSON(path string, base, overlay []byte) ([]byte, error) {
	// Keep the existing JSONC refusal checks even when no write is needed.
	merged, err := mergeSettingsJSON(path, base, overlay)
	if err != nil {
		return nil, err
	}
	root, err := filemerge.UnmarshalJSONObject(base)
	defaults, _ := filemerge.UnmarshalJSONObject(overlay)
	if err == nil {
		for _, keys := range [][]string{{"mcpServers"}, {"servers"}, {"mcp"}, {"mcp", "servers"}} {
			if target, installs := context7Entry(defaults, keys...); installs {
				if entry, exists := context7Entry(root, keys...); exists {
					if !isManagedContext7Entry(entry) {
						return base, nil
					}
					// Replace the whole recognized default, never retaining legacy keys.
					server := target.(map[string]any)
					if _, replaces := server["__replace__"]; !replaces {
						replacement := maps.Clone(server)
						clear(server)
						server["__replace__"] = replacement
						overlay, err = json.Marshal(defaults)
						if err != nil {
							return nil, err
						}
						return mergeSettingsJSON(path, base, overlay)
					}
				}
			}
		}
	}
	return merged, nil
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
