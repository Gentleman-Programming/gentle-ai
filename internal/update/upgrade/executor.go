// Package upgrade provides the upgrade executor for managed tools.
// It sits ON TOP of the read-only internal/update package and is deliberately
// isolated from install, pipeline, planner, and config-sync code paths.
//
// Import boundary: this package MUST NOT import:
//   - github.com/gentleman-programming/gentle-ai/v5/internal/pipeline
//   - github.com/gentleman-programming/gentle-ai/v5/internal/planner
//   - github.com/gentleman-programming/gentle-ai/v5/internal/cli
package upgrade

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/gentleman-programming/gentle-ai/v5/internal/agents"
	"github.com/gentleman-programming/gentle-ai/v5/internal/agents/claude"
	"github.com/gentleman-programming/gentle-ai/v5/internal/assets"
	"github.com/gentleman-programming/gentle-ai/v5/internal/backup"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/agentguidance"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/antigravityrules"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/geminimodules"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/gga"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/legacyassets"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/opencodedefault"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/opencoderuntimeplugins"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/skills"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/theme"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
	"github.com/gentleman-programming/gentle-ai/v5/internal/opencode"
	"github.com/gentleman-programming/gentle-ai/v5/internal/state"
	"github.com/gentleman-programming/gentle-ai/v5/internal/system"
	"github.com/gentleman-programming/gentle-ai/v5/internal/update"
)

// Package-level vars for testability — same pattern as internal/update/detect.go.
// execCommand is used as: execCommand(name, args...) — identical signature to exec.Command.
// Swapping this var in tests controls which commands are actually run.
var execCommand = exec.Command

// snapshotCreator is the function used to create a backup snapshot before
// upgrade execution. Swapping this var in tests allows forcing snapshot
// failures to verify end-to-end warning surfacing in UpgradeReport.
var snapshotCreator = func(snapshotDir string, paths []string) (backup.Manifest, error) {
	return backup.NewSnapshotter().Create(snapshotDir, paths)
}

// AppVersion is the gentle-ai version written into backup manifests created by
// the upgrade executor. Set by app.go before calling Execute so that upgrade
// backups record the version that created them.
// Default "dev" matches the ldflags default in app.Version.
var AppVersion = "dev"

// ExecuteOptions controls optional upgrade executor behavior.
//
// Progress is for user-visible spinner/status output. BackupDiagnostics is for
// verbose backup walk diagnostics; nil keeps backup enumeration silent, which
// prevents background TUI jobs from writing over the Bubble Tea screen.
//
// SkipBackup, when true, skips both creating a pre-upgrade backup snapshot
// AND retention pruning of the backup directory. Use this when the user
// explicitly opts out of backup behavior for a single run (CLI: --no-backup).
// The default (false) preserves the original safe-by-default behavior.
type ExecuteOptions struct {
	Progress          io.Writer
	BackupDiagnostics io.Writer
	SkipBackup        bool
}

type executableUpdate struct {
	result               update.UpdateResult
	goInstallDestination string
}

// backupExcludeSubdirs lists subdirectory base names that should be skipped
// when walking agent config root directories for backup. These directories
// contain runtime state, caches, or session data that is not configuration
// and can be extremely large (e.g. ~/.claude/projects/ can exceed 1 GB).
//
// Only the base name is matched — e.g. "projects" skips any directory named
// "projects" at any depth within the walked tree.
//
// Known limitation: some names are generic (e.g. "tasks", "debug", "cache",
// "plans") and could theoretically match legitimate config subdirectories in
// future agent versions. This is an accepted tradeoff — the risk of hanging
// the upgrade on multi-GB runtime dirs outweighs the risk of missing a
// niche config subdir. Skipped directories can be written to an injected
// diagnostic writer for auditability.
//
// Must not be mutated after init. Tests must not modify this map; use a local
// copy or pass a separate map to enumerateFilesInDir instead.
var backupExcludeSubdirs = map[string]bool{
	// === Shared across agents ===
	"backups":      true, // backup snapshots themselves — never recurse into backups
	"cache":        true, // cached data
	"debug":        true, // debug logs
	"downloads":    true, // downloaded files
	"plugins":      true, // MCP plugin binaries (can be 60+ MB)
	"sessions":     true, // conversation session data
	"tasks":        true, // task tracking state
	"telemetry":    true, // telemetry data
	"node_modules": true, // npm dependencies (OpenCode, any Node-based agent)

	// === Claude Code (~/.claude/) ===
	"file-history":    true, // file change tracking
	"ide":             true, // IDE integration state
	"paste-cache":     true, // clipboard cache
	"plans":           true, // conversation plans
	"projects":        true, // per-project conversation state (can be 1+ GB)
	"session-env":     true, // session environment snapshots
	"shell-snapshots": true, // shell state snapshots
	"troubleshooting": true, // troubleshooting artifacts

	// === Gemini CLI / Antigravity (~/.gemini/, ~/.gemini/antigravity/) ===
	"browser_recordings":          true, // Antigravity browser recordings (can be 3+ GB)
	"antigravity-browser-profile": true, // Chromium profile data (250+ MB)
	"brain":                       true, // Antigravity memory/brain data (300+ MB)
	"conversations":               true, // Gemini conversation history
	"context_state":               true, // Gemini context state
	"html_artifacts":              true, // generated HTML artifacts
	"tmp":                         true, // Antigravity temporary runtime artifacts
}

// configPathsForBackup returns the explicit Gentle AI-managed file paths that
// the backup snapshot must include before any upgrade execution.
//
// This is intentionally NOT a recursive backup of agent config directories.
// Upgrade backups are rollback artifacts for files Gentle AI may create or
// modify, not general-purpose backups of conversations, sessions, caches,
// sockets, package installs, or other runtime state.
//
// Agent scope: persisted installation selection is authoritative, including a
// deliberately configured empty selection. Filesystem detection is used only for
// missing or incidental pre-install state; unreadable state contributes no agent
// paths. This prevents snapshot bloat from agent config dirs that the user never
// actually installed via gentle-ai (issue #354: snapshots could reach ~25 GiB
// from unmanaged config dirs).
func configPathsForBackup(homeDir string, diagnostics ...io.Writer) []string {
	dw := firstWriter(diagnostics...)
	reg, err := agents.NewDefaultRegistry()
	if err != nil {
		writeBackupDiagnostic(dw, "backup: default agent registry unavailable: %v", err)
		return managedGlobalBackupPaths(homeDir)
	}

	// Determine the canonical agent set to back up from the shared persisted
	// selection contract. Only legacy or incidental state may widen to filesystem
	// detection; unreadable state remains intentionally empty.
	var managedAgentIDs []model.AgentID
	scope := agents.ReadSelectionScope(homeDir)
	switch scope.Mode {
	case agents.SelectionScopeConfigured:
		managedAgentIDs = scope.AgentIDs
		writeBackupDiagnostic(dw, "backup: using configured state.json agent scope (%d agents)", len(managedAgentIDs))
	case agents.SelectionScopeFilesystemFallback:
		for _, installed := range agents.DiscoverInstalled(reg, homeDir) {
			managedAgentIDs = append(managedAgentIDs, installed.ID)
		}
		writeBackupDiagnostic(dw, "backup: state.json does not define agent scope, falling back to filesystem detection (%d agents)", len(managedAgentIDs))
	case agents.SelectionScopeUnavailable:
		writeBackupDiagnostic(dw, "backup: state.json unreadable; skipping agent-specific backup paths")
	}

	paths := make(map[string]struct{})
	addPath := func(path string) {
		if strings.TrimSpace(path) == "" {
			return
		}
		paths[filepath.Clean(path)] = struct{}{}
	}
	addPaths := func(values ...string) {
		for _, value := range values {
			addPath(value)
		}
	}

	for _, agentID := range managedAgentIDs {
		adapter, ok := reg.Get(agentID)
		if !ok {
			continue
		}
		for _, path := range managedAgentBackupPaths(homeDir, adapter, dw) {
			addPath(path)
		}
	}

	addPaths(managedGlobalBackupPaths(homeDir)...)

	out := make([]string, 0, len(paths))
	for path := range paths {
		out = append(out, path)
	}
	return out
}

func managedAgentBackupPaths(homeDir string, adapter agents.Adapter, diagnostics io.Writer) []string {
	paths := make([]string, 0)
	add := func(values ...string) {
		for _, value := range values {
			if strings.TrimSpace(value) != "" {
				paths = append(paths, value)
			}
		}
	}

	if adapter.SupportsSystemPrompt() {
		add(adapter.SystemPromptFile(homeDir))
	}
	add(adapter.SettingsPath(homeDir))

	if adapter.SystemPromptStrategy() == model.StrategyJinjaModules {
		configDir := adapter.GlobalConfigDir(homeDir)
		add(
			filepath.Join(configDir, "persona.md"),
			filepath.Join(configDir, "output-style.md"),
			filepath.Join(configDir, "strict-tdd-mode.md"),
			// The routing module carries both the orchestrator and routing
			// guidance the Jinja router includes; upgrades rewrite it.
			filepath.Join(configDir, "agent-routing.md"),
		)
	}

	if adapter.SupportsMCP() {
		add(adapter.MCPConfigPath(homeDir, "engram"), adapter.MCPConfigPath(homeDir, "context7"))
	}

	if adapter.SupportsOutputStyles() {
		add(filepath.Join(adapter.OutputStyleDir(homeDir), "gentleman.md"))
	}

	if adapter.SupportsSlashCommands() {
		add(presentPaths(legacyassets.SlashCommandPaths(adapter.Agent(), adapter.CommandsDir(homeDir)))...)
		commands, err := skills.AllSkillCommandPaths(homeDir, adapter)
		if err != nil {
			writeBackupDiagnostic(diagnostics, "backup: skipping skill commands for %s: %v", adapter.Agent(), err)
		}
		add(commands...)
	}

	if adapter.SupportsSubAgents() {
		for _, name := range embeddedFileNames(adapter.EmbeddedSubAgentsDir(), diagnostics) {
			add(filepath.Join(adapter.SubAgentsDir(homeDir), name))
		}
		// The upgraded binary's sync retires native SDD agents (#5157).
		add(presentPaths(legacyassets.RetiredSDDAgentPaths(adapter.Agent(), adapter.SubAgentsDir(homeDir)))...)
	}

	if adapter.SupportsSkills() {
		add(managedSkillBackupPaths(homeDir, adapter, diagnostics)...)
		// The upgraded binary's sync retires SDD skills (#5157).
		add(legacyassets.PresentRetiredSDDAssetPaths(adapter.Agent(), legacyassets.SDDAssetDirs{Skills: adapter.SkillsDir(homeDir)})...)
	}

	// It also retires Codex's SDD profiles and the SDD block of its lowercase
	// agents.md, and Kimi's SDD module and its legacy include (#5157).
	runtimeFiles := legacyassets.RetiredSDDRuntimeFiles(adapter.Agent(), homeDir)
	add(legacyassets.PresentRetiredSDDAssetPaths(adapter.Agent(), runtimeFiles.Dirs)...)
	for _, prompt := range [][2]string{{runtimeFiles.Dirs.CodexHome, runtimeFiles.Prompt}, {runtimeFiles.Dirs.KimiHome, runtimeFiles.Hub}} {
		if prompt[1] != "" && legacyassets.RetirablePromptFile(prompt[0], prompt[1]) {
			add(prompt[1])
		}
	}

	// The managed plugin install resolves the config directory through the
	// adapter and owns the plugin list; the snapshot must match it (#3219).
	if opencoderuntimeplugins.AgentReceivesManagedOpenCodePlugins(adapter.Agent()) {
		add(opencoderuntimeplugins.PluginPaths(homeDir, adapter)...)
	}

	switch adapter.Agent() {
	case model.AgentAntigravity:
		// The upgraded binary's sync republishes the staged guidance as agy
		// rules and retires the sections older releases appended to GEMINI.md.
		owned, err := antigravityrules.OwnedRulePaths(homeDir)
		if err != nil {
			writeBackupDiagnostic(diagnostics, "backup: skipping Antigravity rules: %v", err)
		}
		add(owned...)
		add(presentPaths([]string{antigravityrules.LegacyPromptPath(homeDir)})...)
	case model.AgentGeminiCLI:
		// The upgraded binary's sync moves the guidance older releases wrote
		// into GEMINI.md to the staging file and republishes the modules
		// GEMINI.md imports.
		if _, err := geminimodules.OwnedModulePaths(homeDir); err != nil {
			writeBackupDiagnostic(diagnostics, "backup: Gemini CLI module manifest unreadable: %v", err)
		}
		// Owned and to-be-written modules, the manifest, staging and root.
		add(presentPaths(geminimodules.ManagedPaths(homeDir))...)
	case model.AgentCodex:
		// Global Codex sync uses a core plus on-demand modules by default. Plan
		// every known path, present or not, so rollback removes files created by
		// the upgraded binary and restores the prior monolithic core.
		modulePaths, err := agentguidance.RoutingPathsWithOptions(homeDir, model.AgentCodex, agentguidance.RoutingOptions{CodexGlobalModules: true})
		if err != nil {
			writeBackupDiagnostic(diagnostics, "backup: skipping Codex module paths: %v", err)
		}
		add(modulePaths...)
	case model.AgentClaudeCode:
		add(claude.UserConfigPath(homeDir))
		add(theme.VisualThemePaths(homeDir, adapter)...)
		// The opt-in global module pilot rewrites the core and may write any
		// known module name plus its ledger, which records only the modules it
		// installed. Plan all of these paths, present or not, so a
		// manual restore of a pre-pilot snapshot brings back the monolithic core
		// without leaving the pilot behind. That restore deletes whatever exists
		// at those paths, including module files the user created or edited
		// after the snapshot; it is not atomic, and snapshots taken before this
		// list existed stay partial (#5256 S27).
		modulePaths, err := agentguidance.RoutingPathsWithOptions(homeDir, model.AgentClaudeCode, agentguidance.RoutingOptions{ClaudeGlobalModules: true})
		if err != nil {
			writeBackupDiagnostic(diagnostics, "backup: skipping Claude module paths: %v", err)
		}
		add(modulePaths...)
	case model.AgentOpenCode:
		add(theme.VisualThemePaths(homeDir, adapter)...)
		// The routing step records default-agent ownership beside the effective
		// settings path, which honors an absolute OPENCODE_CONFIG_DIR; the
		// snapshot must resolve it the same way.
		add(opencodedefault.OwnershipPath(opencode.EffectiveSettingsPath(homeDir, "")))
		// It also writes the review skill, unless something of the user is there.
		if path, err := agentguidance.OpenCodeReviewSkillPath(homeDir); err == nil {
			add(path)
		}
		add(
			filepath.Join(homeDir, ".config", "opencode", "tui-plugins", "gentle-logo.tsx"),
			filepath.Join(homeDir, ".config", "opencode", "tui.json"),
		)
		// Retirement never enters a prompts directory that is not a real
		// directory, and removes only prompts that exist.
		if dir := legacyassets.SharedPromptDir(homeDir); isRealDir(dir) {
			var prompts []string
			for _, phase := range legacyassets.SharedPromptPhases() {
				prompts = append(prompts, filepath.Join(dir, phase+".md"))
			}
			add(presentPaths(prompts)...)
		}
	}

	return paths
}

// presentPaths keeps the retired inventory paths that exist. Sync only
// removes what exists, and a restore deletes every path the snapshot recorded
// as absent, which would remove a file the user later created there.
func presentPaths(paths []string) []string {
	var present []string
	for _, path := range paths {
		if _, err := os.Lstat(path); err == nil {
			present = append(present, path)
		}
	}
	return present
}

func isRealDir(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.IsDir()
}

func managedGlobalBackupPaths(homeDir string) []string {
	return []string{
		state.Path(homeDir),
		gga.ConfigPath(homeDir),
		gga.AgentsTemplatePath(homeDir),
		gga.RuntimePRModePath(homeDir),
		gga.RuntimePS1Path(homeDir),
	}
}

func managedSkillBackupPaths(homeDir string, adapter agents.Adapter, diagnostics io.Writer) []string {
	skillDir := adapter.SkillsDir(homeDir)
	if skillDir == "" {
		return nil
	}

	paths := make([]string, 0)
	for _, id := range skills.AllSkillIDs() {
		embedDir := filepath.ToSlash(filepath.Join("skills", string(id)))
		walkEmbeddedFiles(embedDir, diagnostics, func(relPath string) {
			paths = append(paths, filepath.Join(skillDir, string(id), relPath))
		})
	}

	// The embedded skills/_shared listing is the single source of truth for the
	// shared inventory; deriving it here keeps a newly added shared file from
	// silently missing the upgrade backup.
	sharedFiles, sharedErr := assets.SharedSkillFileNames()
	if sharedErr != nil {
		writeBackupDiagnostic(diagnostics, "backup: skipping embedded path %s: %v", assets.SharedSkillDir, sharedErr)
	}
	for _, relPath := range sharedFiles {
		paths = append(paths, filepath.Join(skillDir, "_shared", filepath.FromSlash(relPath)))
	}

	return paths
}

func embeddedFileNames(embedDir string, diagnostics io.Writer) []string {
	var names []string
	walkEmbeddedFiles(embedDir, diagnostics, func(relPath string) {
		names = append(names, relPath)
	})
	return names
}

func walkEmbeddedFiles(embedDir string, diagnostics io.Writer, visit func(relPath string)) {
	if strings.TrimSpace(embedDir) == "" {
		return
	}
	cleanEmbedDir := filepath.ToSlash(filepath.Clean(embedDir))
	err := fs.WalkDir(assets.FS, cleanEmbedDir, func(assetPath string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		relPath, relErr := filepath.Rel(filepath.FromSlash(cleanEmbedDir), filepath.FromSlash(assetPath))
		if relErr != nil {
			return relErr
		}
		visit(relPath)
		return nil
	})
	if err != nil {
		writeBackupDiagnostic(diagnostics, "backup: skipping embedded path %s: %v", cleanEmbedDir, err)
	}
}

// enumerateFilesInDir returns the paths of all regular files (recursively) in dir.
// Returns an error if dir cannot be read (e.g. it doesn't exist).
//
// excludeDirNames is a set of directory base names to skip entirely at ANY depth.
// When a directory's base name matches, the entire subtree is pruned via
// filepath.SkipDir. The names in this set are chosen to be unambiguously
// runtime/cache directories (e.g. "projects", "browser_recordings", "node_modules")
// that would never be confused with legitimate config directories.
// Skipped directories can be written to an injected diagnostic writer for
// auditability. By default, enumeration is silent so TUI callers are safe.
//
// Symlink handling:
//   - Symlinks to directories (including Windows junctions/reparse points) are
//     skipped entirely — their targets are not traversed. This prevents backup
//     failures when agent config directories contain junctioned skill directories
//     (e.g. ~/.claude/skills → some other directory).
//   - Symlinks to regular files ARE included — this supports dotfile managers
//     (stow, chezmoi, bare git) where config files like CLAUDE.md may be symlinks
//     to files in a dotfiles repository.
func enumerateFilesInDir(dir string, excludeDirNames map[string]bool, diagnostics ...io.Writer) ([]string, error) {
	var files []string
	cleanDir := filepath.Clean(dir)
	dw := firstWriter(diagnostics...)

	err := filepath.WalkDir(cleanDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			// Log unreadable entries but don't abort the walk — partial backup
			// is better than no backup.
			writeBackupDiagnostic(dw, "backup: skipping unreadable path %s: %v", path, err)
			return nil
		}
		// Symlink handling: skip directory symlinks, include file symlinks.
		if d.Type()&os.ModeSymlink != 0 {
			// Resolve the symlink to determine if it points to a file or directory.
			resolved, statErr := os.Stat(path)
			if statErr != nil {
				// Broken symlink — skip silently.
				return nil
			}
			if resolved.IsDir() {
				// Symlink to directory — skip to avoid traversing into external trees.
				return nil
			}
			// Symlink to regular file — include it (supports dotfile managers).
			files = append(files, path)
			return nil
		}
		// Skip excluded directories at any depth. The root dir itself is never
		// excluded (path == cleanDir on the first callback invocation).
		if d.IsDir() && path != cleanDir && excludeDirNames[strings.ToLower(d.Name())] {
			writeBackupDiagnostic(dw, "backup: excluding directory %s (matched exclude list)", path)
			return filepath.SkipDir
		}
		if !d.IsDir() {
			files = append(files, path)
		}
		return nil
	})

	return files, err
}

func firstWriter(writers ...io.Writer) io.Writer {
	for _, w := range writers {
		if w != nil {
			return w
		}
	}
	return io.Discard
}

func writeBackupDiagnostic(w io.Writer, format string, args ...any) {
	if w == nil || w == io.Discard {
		return
	}
	_, _ = fmt.Fprintf(w, format+"\n", args...)
}

// Execute evaluates UpdateResults, snapshots config before execution, then runs
// the appropriate upgrade strategy for each eligible tool.
//
// Reporting rules:
//   - Status UpdateAvailable → attempt upgrade; report Succeeded/Failed/Skipped(manual)
//   - Status DevBuild → report as UpgradeSkipped with ManualHint (dev/source build)
//   - Status VersionUnknown → report as UpgradeSkipped with ManualHint (manual attention required)
//   - Status UpToDate, NotInstalled, CheckFailed → omitted from report
//   - dryRun=true → no exec; eligible tools reported as UpgradeSkipped
//
// The backup snapshot is created before any executable upgrade — this is the
// architectural guarantee that config is safe even if an upgrade fails mid-way.
// Windows gentle-ai provenance is preflighted first because its manual fallback
// must remain a true zero-mutation outcome.
func Execute(ctx context.Context, results []update.UpdateResult, profile system.PlatformProfile, homeDir string, dryRun bool, progress ...io.Writer) UpgradeReport {
	options := ExecuteOptions{}
	if len(progress) > 0 && progress[0] != nil {
		options.Progress = progress[0]
	}
	return ExecuteWithOptions(ctx, results, profile, homeDir, dryRun, options)
}

func ExecuteWithOptions(ctx context.Context, results []update.UpdateResult, profile system.PlatformProfile, homeDir string, dryRun bool, options ExecuteOptions) UpgradeReport {
	// progress writer for real-time status output (optional, defaults to no-op).
	pw := firstWriter(options.Progress)
	// Separate tools into executable (UpdateAvailable),
	// dev-build (DevBuild), and version-unknown tools. Non-actionable but user-visible
	// states are included in the report as UpgradeSkipped so the upgrade flow never
	// fails silently.
	var executable []executableUpdate
	var devBuilds []update.UpdateResult
	var versionUnknowns []update.UpdateResult
	for _, r := range results {
		switch r.Status {
		case update.UpdateAvailable:
			executable = append(executable, executableUpdate{result: r})
		case update.DevBuild:
			devBuilds = append(devBuilds, r)
		case update.VersionUnknown:
			versionUnknowns = append(versionUnknowns, r)
			// UpToDate, NotInstalled, CheckFailed → omit from report
		}
	}

	// If nothing is executable, dev-built, or version-unknown, return empty report.
	if len(executable) == 0 && len(devBuilds) == 0 && len(versionUnknowns) == 0 {
		return UpgradeReport{DryRun: dryRun}
	}

	var preflightSkips []ToolUpgradeResult
	if !dryRun {
		executable, preflightSkips = preflightGentleAIUpgrades(executable, profile)
	}

	// Create backup snapshot BEFORE any execution (only when there are executables).
	// When SkipBackup is set the entire backup subsystem is bypassed for this run:
	// no snapshot, no retention pruning, the backups directory is left untouched.
	backupID := ""
	backupWarning := ""
	if !dryRun && len(executable) > 0 && !options.SkipBackup {
		sp := NewSpinner(pw, "Creating pre-upgrade backup")
		snapshotDir := filepath.Join(homeDir, ".gentle-ai", "backups",
			fmt.Sprintf("upgrade-%s", time.Now().UTC().Format("20060102T150405Z")))
		manifest, err := snapshotCreator(snapshotDir, configPathsForBackup(homeDir, options.BackupDiagnostics))
		if err != nil {
			sp.Finish(false)
			backupWarning = fmt.Sprintf("pre-upgrade backup failed — upgrade will run without a backup: %s", err)
		} else {
			manifest.Source = backup.BackupSourceUpgrade
			manifest.Description = "pre-upgrade snapshot"
			manifest.CreatedByVersion = AppVersion
			manifestPath := filepath.Join(snapshotDir, backup.ManifestFilename)
			if wErr := backup.WriteManifest(manifestPath, manifest); wErr != nil {
				writeBackupDiagnostic(options.BackupDiagnostics, "backup: failed to write upgrade metadata to manifest: %v", wErr)
				backupWarning = fmt.Sprintf("backup created but metadata update failed: %s", wErr)
				sp.FinishSkipped()
			} else {
				sp.Finish(true)
			}
			backupID = manifest.ID
		}

		// Retention pruning: remove oldest unpinned backups beyond the limit.
		// This runs whether or not the snapshot itself succeeded — when the
		// snapshot fails due to disk pressure caused by prior accumulated
		// backups, pruning is the recovery path. Non-fatal: a prune failure
		// must not prevent the upgrade from completing.
		backupRoot := filepath.Join(homeDir, ".gentle-ai", "backups")
		if _, pruneErr := backup.Prune(backupRoot, backup.DefaultRetentionCount); pruneErr != nil {
			log.Printf("backup: prune: %v", pruneErr)
		}
	}

	// Build results slice: dev-build skips first (no exec), then executable tools.
	toolResults := make([]ToolUpgradeResult, 0, len(executable)+len(devBuilds)+len(versionUnknowns)+len(preflightSkips))

	// Dev-build tools: always UpgradeSkipped with a source-build hint.
	for _, r := range devBuilds {
		toolResults = append(toolResults, ToolUpgradeResult{
			ToolName:   r.Tool.Name,
			OldVersion: r.InstalledVersion,
			NewVersion: r.LatestVersion,
			Method:     effectiveMethod(r.Tool, profile),
			Status:     UpgradeSkipped,
			ManualHint: fmt.Sprintf("source build — upgrade manually or install a release binary from https://github.com/Gentleman-Programming/%s/releases", r.Tool.Repo),
		})
	}

	// VersionUnknown tools: surface them as skipped so the user gets a clear hint
	// instead of a silent omission from the upgrade report.
	for _, r := range versionUnknowns {
		hint := update.BetaReleaseUnknownHint(r)
		if hint == "" {
			hint = fmt.Sprintf("installed binary was found but its version could not be determined — check `%s` and reinstall if it is a stale source/dev build", detectCommandHint(r.Tool))
		}
		toolResults = append(toolResults, ToolUpgradeResult{
			ToolName:   r.Tool.Name,
			OldVersion: r.InstalledVersion,
			NewVersion: r.LatestVersion,
			Method:     effectiveMethod(r.Tool, profile),
			Status:     UpgradeSkipped,
			ManualHint: hint,
		})
	}

	toolResults = append(toolResults, preflightSkips...)

	// Executable tools: run upgrade strategy.
	for _, candidate := range executable {
		r := candidate.result
		method := effectiveMethod(r.Tool, profile)
		msg := fmt.Sprintf("Upgrading %s via %s (%s → %s)", r.Tool.Name, method, r.InstalledVersion, r.LatestVersion)
		sp := NewSpinner(pw, msg)
		toolResult := executeOne(ctx, r, profile, dryRun, candidate.goInstallDestination)

		// Check if the upgrade succeeded but requires immediate exit.
		// This must be handled BEFORE calling sp.Finish() so the spinner can terminate properly.
		if toolResult.Status == UpgradeSucceeded && toolResult.ExitRequested {
			// Finish the spinner with success before exiting.
			sp.Finish(true)
			toolResults = append(toolResults, toolResult)
			return UpgradeReport{
				BackupID:      backupID,
				BackupWarning: backupWarning,
				Results:       toolResults,
				DryRun:        dryRun,
				ExitRequested: true,
			}
		}

		switch toolResult.Status {
		case UpgradeSucceeded:
			sp.Finish(true)
		case UpgradeSkipped:
			// Intentional skip (manual fallback, dry-run, dev-build) — NOT a failure.
			// Render with skip marker (--) instead of failure marker (✗).
			sp.FinishSkipped()
		default:
			sp.Finish(false)
		}
		toolResults = append(toolResults, toolResult)
	}

	return UpgradeReport{
		BackupID:      backupID,
		BackupWarning: backupWarning,
		Results:       toolResults,
		DryRun:        dryRun,
	}
}

// preflightGentleAIUpgrades removes unsupported source-build and unsafe Windows
// self-upgrades before backups. A manual fallback must not create or prune a
// backup because no upgrade will be attempted.
func preflightGentleAIUpgrades(executable []executableUpdate, profile system.PlatformProfile) ([]executableUpdate, []ToolUpgradeResult) {
	remaining := make([]executableUpdate, 0, len(executable))
	skipped := make([]ToolUpgradeResult, 0)
	for _, candidate := range executable {
		r := candidate.result
		if needsSourceBuildManualUpgrade(r, profile) {
			skipped = append(skipped, ToolUpgradeResult{
				ToolName: r.Tool.Name, OldVersion: r.InstalledVersion,
				NewVersion: r.LatestVersion, Method: effectiveMethod(r.Tool, profile),
				Status: UpgradeSkipped, ManualHint: gentleAISourceBuildUpgradeHint(r),
			})
			continue
		}
		if profile.OS != "windows" || r.Tool.Name != "gentle-ai" || effectiveMethod(r.Tool, profile) != update.InstallGoInstall {
			remaining = append(remaining, candidate)
			continue
		}

		destination, err := preflightWindowsGentleAIGoInstall(r, profile)
		if err != nil {
			if hint, ok := AsManualFallback(err); ok {
				skipped = append(skipped, ToolUpgradeResult{
					ToolName:   r.Tool.Name,
					OldVersion: r.InstalledVersion,
					NewVersion: r.LatestVersion,
					Method:     effectiveMethod(r.Tool, profile),
					Status:     UpgradeSkipped,
					ManualHint: hint,
				})
				continue
			}
		}

		candidate.goInstallDestination = destination
		remaining = append(remaining, candidate)
	}
	return remaining, skipped
}

func detectCommandHint(tool update.ToolInfo) string {
	if len(tool.DetectCmd) == 0 {
		return tool.Name
	}

	return strings.Join(tool.DetectCmd, " ")
}

// executeOne runs the upgrade for a single tool.
func executeOne(ctx context.Context, r update.UpdateResult, profile system.PlatformProfile, dryRun bool, preflightDestination ...string) ToolUpgradeResult {
	base := ToolUpgradeResult{
		ToolName:   r.Tool.Name,
		OldVersion: r.InstalledVersion,
		NewVersion: r.LatestVersion,
		Method:     effectiveMethod(r.Tool, profile),
	}

	if dryRun {
		base.Status = UpgradeSkipped
		return base
	}
	outcome, err := runStrategyWithOutcome(ctx, r, profile, preflightDestination...)
	if err != nil {
		// Distinguish manual fallback (informational skip) from real failures.
		if hint, ok := AsManualFallback(err); ok {
			base.Status = UpgradeSkipped
			base.ManualHint = hint
			// Err is intentionally nil: a manual skip is not an error condition.
		} else {
			base.Status = UpgradeFailed
			base.Err = err
		}
	} else {
		base.NewVersion = r.LatestVersion
		base.Status = UpgradeSucceeded
		base.ExitRequested = outcome.exitRequested
	}

	return base
}

// effectiveMethod resolves the actual upgrade strategy for a tool on a given platform.
// Priority order: brew-owned package → gentle-ai self-upgrade policy →
// go-install → declared method.
//
//  1. Homebrew is used only when Homebrew confirms it owns this specific tool.
//  2. gentle-ai's own upgrade never falls through to the generic rules below; it
//     is resolved entirely by gentleAISelfUpgradeMethod: configured release
//     anchors keep Linux/macOS on signed downloads; exact UNSET source builds
//     may use Go's pinned module installation.
//  3. For every other tool: when Go is available on PATH and the tool declares a
//     GoImportPath, go-install is preferred over a direct binary download.
//  4. Otherwise the tool's declared InstallMethod is used as-is.
func effectiveMethod(tool update.ToolInfo, profile system.PlatformProfile) update.InstallMethod {
	if profile.PackageManager == "brew" && homebrewPackageInstalled(tool.Name) {
		return update.InstallBrew
	}
	if tool.Name == "gentle-ai" {
		return gentleAISelfUpgradeMethod(tool, profile)
	}
	if profile.GoAvailable && tool.GoImportPath != "" {
		return update.InstallGoInstall
	}
	return tool.InstallMethod
}

// gentleAISelfUpgradeMethod resolves how gentle-ai upgrades itself, once
// Homebrew ownership has already been ruled out.
//
// Trust anchors differ by build and platform:
//
//   - Linux/macOS release builds keep InstallBinary and minisign verification.
//     Only source builds carrying the exact UNSET sentinel may use a pinned
//     Go install when Go and an import path are available. Empty, malformed,
//     or placeholder keys still take the binary path and fail authentication;
//     signature failures never trigger a Go fallback.
//
//   - On Windows, an active executable owned by Scoop is upgraded by Scoop. The
//     ownership check resolves both the executable and Scoop's current package
//     directory, so a separate AppData or Go installation is never redirected.
//     Otherwise, with Go on PATH, a pinned `go install <importPath>@vX.Y.Z` is
//     the automatic upgrade. That is not an unverified install: goInstallUpgrade
//     deliberately does not touch cmd.Env, so the Go checksum database
//     (sum.golang.org) still verifies the module against its transparency log.
//     `go install` can write somewhere the shell does not resolve, which is why
//     goInstallUpgrade verifies the destination afterwards and warns on mismatch.
//
//   - Windows without Go on PATH, or without a declared GoImportPath, returns
//     InstallBinary, which binaryUpgrade turns into an explicit refusal naming
//     the runnable source-install command. Nothing is downloaded or executed.
//
// Returning InstallBinary in every non-go-install case is also what disables a
// legacy InstallScript declaration on Windows, where scriptUpgrade has no bash
// and would point the user at a releases page that publishes no Windows assets.
func gentleAISelfUpgradeMethod(tool update.ToolInfo, profile system.PlatformProfile) update.InstallMethod {
	if profile.OS == "windows" && scoopGentleAIOwned() {
		return update.InstallScoop
	}
	if (profile.OS == "windows" || isUnanchoredSourceBuild(profile)) && profile.GoAvailable && tool.GoImportPath != "" {
		return update.InstallGoInstall
	}
	return update.InstallBinary
}
