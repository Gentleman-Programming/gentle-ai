package uninstall

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/gentleman-programming/gentle-ai/v5/internal/agents"
	"github.com/gentleman-programming/gentle-ai/v5/internal/agents/antigravity"
	"github.com/gentleman-programming/gentle-ai/v5/internal/agents/claude"
	"github.com/gentleman-programming/gentle-ai/v5/internal/agents/pi"
	"github.com/gentleman-programming/gentle-ai/v5/internal/assets"
	"github.com/gentleman-programming/gentle-ai/v5/internal/backup"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/agentguidance"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/agenthooks"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/antigravityrules"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/communitytool"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/engram"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/filemerge"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/geminimodules"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/gga"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/legacyassets"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/opencodedefault"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/opencoderuntimeplugins"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/reviewassets"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/skills"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/telemetryruntime"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/theme"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
	opencodeactivation "github.com/gentleman-programming/gentle-ai/v5/internal/opencode"
	"github.com/gentleman-programming/gentle-ai/v5/internal/state"
	"github.com/gentleman-programming/gentle-ai/v5/internal/statecoord"
	"github.com/gentleman-programming/gentle-ai/v5/internal/system"
)

type Manager interface {
	PartialUninstall(agentIDs []model.AgentID, componentIDs []model.ComponentID) (Result, error)
	CompleteUninstall() (Result, error)
}

type Snapshotter interface {
	Create(snapshotDir string, paths []string) (backup.Manifest, error)
}

type Result struct {
	Manifest   backup.Manifest
	BackupPath string
	// RestoreRoots lists the directories a restore of Manifest legitimately
	// spans: the home root, plus the workspace root when this uninstall
	// actually snapshotted something there. RestoreService refuses manifest
	// entries outside its Roots, so a home-only fallback rejects the
	// workspace .mcp.json and settings a workspace-scoped uninstall backs up
	// (issue #2213). The values come from the plan's own inputs and backup
	// targets, never from the manifest, so a tampered manifest cannot widen
	// them.
	RestoreRoots                     []string
	ChangedFiles                     []string
	RemovedFiles                     []string
	RemovedDirectories               []string
	RetainedPiResources              []string
	OptionalPiPackageCleanupCommands []string
	ManualActions                    []string
	AgentsRemovedFromState           []model.AgentID
	// FailedAgents lists the agents whose cleanup did not complete. They are
	// deliberately left in state.json so the recorded state keeps matching the
	// disk, and each one is named in ManualActions with the command that
	// retries it.
	FailedAgents []model.AgentID
}

type Service struct {
	homeDir      string
	workspaceDir string
	backupRoot   string
	appVersion   string
	snapshotter  Snapshotter
	registry     *agents.Registry
	now          func() time.Time

	// engramUninstallScope controls whether Engram cleanup removes global
	// integration files/config (global) or project-local .engram data only.
	engramUninstallScope model.EngramUninstallScope
}

type opType int

const (
	opRewriteFile opType = iota
	opRemoveFile
	opRemoveTree
	// opRetireSDD runs after every file and tree removal, so the empty
	// directories it leaves are still pruned by opRemoveIfEmpty.
	opRetireSDD
	opRemoveIfEmpty
)

var (
	allManagedComponents = []model.ComponentID{
		model.ComponentPersona,
		model.ComponentEngram,
		model.ComponentContext7,
		model.ComponentPermission,
		model.ComponentSkills,
		model.ComponentTheme,
		model.ComponentClaudeTheme,
		model.ComponentOpenCodeGentleLogo,
		model.ComponentGGA,
	}
	fullAgentRemovalComponents = []model.ComponentID{
		model.ComponentPersona,
		model.ComponentEngram,
		model.ComponentContext7,
		model.ComponentPermission,
		model.ComponentSkills,
		model.ComponentTheme,
		model.ComponentClaudeTheme,
		model.ComponentOpenCodeGentleLogo,
	}
)

type operation struct {
	typeID opType
	path   string
	// linkRoot bounds where a symlink at path may lead; empty means the home.
	linkRoot string
	// keepLinks leaves a symlink at path to apply, which skips it: the backup
	// plan excluded its target.
	keepLinks bool
	// recorded is the backup entry for path, set once the backup is taken.
	recorded *backup.ManifestEntry
	// direct lists the files apply may change beyond path. Each must be as the
	// backup recorded it.
	direct []string
	// linked are the prompts of direct that were links when the backup was
	// planned. It may leave them out: apply edits only regular files.
	linked []legacyassets.SDDPromptFile
	// agents records which agents' cleanup contributed this operation. It is
	// what turns a flat operation list into a per-agent commit boundary: an
	// operation that fails only blocks the agents that own it. An operation
	// nobody owns blocks the whole batch, because nothing distinguishes whose
	// cleanup it was.
	agents []model.AgentID
	apply  func(path string) (changed bool, removed bool, err error)
	// report, when set, adds to the result what an operation changed
	// beyond its own path. It runs after apply, even when apply failed.
	report func(result *Result)
	// notes, when set, names what a successful apply kept for the user to
	// decide on.
	notes func() []string
}

// operationFailure records one operation that did not complete, so the run can
// keep going and still report exactly what was left undone.
type operationFailure struct {
	path   string
	agents []model.AgentID
	err    error
}

func NewService(homeDir, workspaceDir, appVersion string) (*Service, error) {
	registry, err := agents.NewDefaultRegistry()
	if err != nil {
		return nil, fmt.Errorf("create adapter registry: %w", err)
	}

	backupRoot := filepath.Join(homeDir, ".gentle-ai", "backups")
	if err := os.MkdirAll(backupRoot, 0o755); err != nil {
		return nil, fmt.Errorf("create backup root %q: %w", backupRoot, err)
	}

	return &Service{
		homeDir:              homeDir,
		workspaceDir:         workspaceDir,
		backupRoot:           backupRoot,
		appVersion:           appVersion,
		snapshotter:          backup.NewSnapshotter(),
		registry:             registry,
		now:                  time.Now,
		engramUninstallScope: model.EngramUninstallScopeGlobal,
	}, nil
}

func PartialUninstall(homeDir, workspaceDir, appVersion string, agentIDs []string, componentIDs []string) (Result, error) {
	svc, err := NewService(homeDir, workspaceDir, appVersion)
	if err != nil {
		return Result{}, err
	}

	agentsTyped := make([]model.AgentID, 0, len(agentIDs))
	for _, agentID := range agentIDs {
		agentsTyped = append(agentsTyped, model.AgentID(agentID))
	}

	componentsTyped := make([]model.ComponentID, 0, len(componentIDs))
	for _, componentID := range componentIDs {
		componentsTyped = append(componentsTyped, model.ComponentID(componentID))
	}

	return svc.PartialUninstall(agentsTyped, componentsTyped)
}

func PartialUninstallWithEngramScopeSelection(homeDir, workspaceDir, appVersion string, agentIDs []string, componentIDs []string, engramScope model.EngramUninstallScope) (Result, error) {
	svc, err := NewService(homeDir, workspaceDir, appVersion)
	if err != nil {
		return Result{}, err
	}

	agentsTyped := make([]model.AgentID, 0, len(agentIDs))
	for _, agentID := range agentIDs {
		agentsTyped = append(agentsTyped, model.AgentID(agentID))
	}

	componentsTyped := make([]model.ComponentID, 0, len(componentIDs))
	for _, componentID := range componentIDs {
		componentsTyped = append(componentsTyped, model.ComponentID(componentID))
	}

	return svc.PartialUninstallWithEngramScope(agentsTyped, componentsTyped, engramScope)
}

func CompleteUninstall(homeDir, workspaceDir, appVersion string) (Result, error) {
	svc, err := NewService(homeDir, workspaceDir, appVersion)
	if err != nil {
		return Result{}, err
	}
	return svc.CompleteUninstall()
}

func (s *Service) PartialUninstall(agentIDs []model.AgentID, componentIDs []model.ComponentID) (Result, error) {
	s.engramUninstallScope = model.EngramUninstallScopeGlobal

	return s.partialUninstall(agentIDs, componentIDs)
}

func (s *Service) PartialUninstallWithEngramScope(agentIDs []model.AgentID, componentIDs []model.ComponentID, engramScope model.EngramUninstallScope) (Result, error) {
	s.SetEngramUninstallScope(engramScope)
	defer func() {
		s.engramUninstallScope = model.EngramUninstallScopeGlobal
	}()

	return s.partialUninstall(agentIDs, componentIDs)
}

// partialUninstall is the shared body of PartialUninstall and
// PartialUninstallWithEngramScope. It resolves the requested components,
// downgrades any that are still shared with an agent this run is not
// removing (see reconcileSharedComponents), and executes the resulting plan.
func (s *Service) partialUninstall(agentIDs []model.AgentID, componentIDs []model.ComponentID) (Result, error) {
	if slices.Contains(componentIDs, model.ComponentSDD) {
		return Result{}, fmt.Errorf("component %q is retired and cannot be uninstalled; existing files and settings were preserved", model.ComponentSDD)
	}
	if len(agentIDs) == 0 {
		return Result{}, fmt.Errorf("partial uninstall requires at least one agent")
	}

	// explicitGGA tracks whether the caller itself named "gga" (as opposed to
	// it only being present because the component list defaulted to
	// allManagedComponents). It decides whether an unreadable install state
	// fails the whole command or is merely downgraded to a kept-GGA note.
	explicitGGA := slices.Contains(componentIDs, model.ComponentGGA)

	components := componentIDs
	if len(components) == 0 {
		components = slices.Clone(allManagedComponents)
	}
	components = expandVisualPolishUninstallComponents(components)

	components, sharedNote, err := s.reconcileSharedComponents(agentIDs, components, explicitGGA)
	if err != nil {
		return Result{}, err
	}

	plan, err := s.buildPlan(agentIDs, components)
	if err != nil {
		return Result{}, err
	}

	stateRemovals := stateAgentsToRemove(agentIDs, components)
	result, err := s.executePlan(plan, stateRemovals)
	if err != nil {
		return result, err
	}
	if sharedNote != "" {
		result.ManualActions = append(result.ManualActions, sharedNote)
	}
	return result, nil
}

// reconcileSharedComponents downgrades components that are shared across all
// installed agents (currently just GGA's global config) when at least one
// agent outside agentIDs is still installed. Ownership is derived from the
// persisted install state (state.json's InstalledAgents) rather than probing
// disk, so it stays correct even when files were hand-edited (#3534).
//
// A missing state file is treated as "no other agent is recorded", matching
// the pre-existing behavior of an install predating state.json. Any other
// read failure (corrupt JSON, permission error, ...) fails closed toward
// preservation: GGA is kept and a note explains why, and the rest of the
// uninstall still proceeds — unless the caller explicitly asked for
// "--components gga", in which case there is nothing safe left to do for
// that explicit request and the error is returned instead.
func (s *Service) reconcileSharedComponents(agentIDs []model.AgentID, componentIDs []model.ComponentID, explicitGGA bool) ([]model.ComponentID, string, error) {
	if !slices.Contains(componentIDs, model.ComponentGGA) {
		return componentIDs, "", nil
	}

	remaining, err := otherInstalledAgents(s.homeDir, agentIDs)
	if err != nil {
		if explicitGGA {
			return nil, "", fmt.Errorf("check remaining installed agents for shared GGA config: %w", err)
		}
		note := fmt.Sprintf(
			"No action needed: kept the shared GGA config (%s) because the install state could not be read (%v), so it is unclear whether another installed agent still depends on it.",
			gga.ConfigPath(s.homeDir), err,
		)
		return withoutComponent(componentIDs, model.ComponentGGA), note, nil
	}
	if len(remaining) == 0 {
		return componentIDs, "", nil
	}

	note := fmt.Sprintf(
		"No action needed: kept the shared GGA config (%s) because installed agent(s) still use it: %s. It is removed automatically once those agents are also uninstalled.",
		gga.ConfigPath(s.homeDir), strings.Join(remaining, ", "),
	)
	return withoutComponent(componentIDs, model.ComponentGGA), note, nil
}

// withoutComponent returns componentIDs with every occurrence of excluded
// removed, preserving order.
func withoutComponent(componentIDs []model.ComponentID, excluded model.ComponentID) []model.ComponentID {
	kept := make([]model.ComponentID, 0, len(componentIDs))
	for _, componentID := range componentIDs {
		if componentID != excluded {
			kept = append(kept, componentID)
		}
	}
	return kept
}

// isStateNotFound reports whether err indicates the install state file does
// not exist. It uses errors.Is against fs.ErrNotExist (rather than
// os.IsNotExist) so a caller that wraps state.Read's error — e.g. via
// fmt.Errorf's %w — is still classified correctly instead of falling through
// to the "unreadable state" path.
func isStateNotFound(err error) bool {
	return errors.Is(err, fs.ErrNotExist)
}

// otherInstalledAgents returns the sorted IDs of agents recorded as installed
// in state.json that are not in agentIDs. It answers "which agents remain
// installed after this uninstall" for components shared across every
// installed agent.
func otherInstalledAgents(homeDir string, agentIDs []model.AgentID) ([]string, error) {
	current, err := state.Read(homeDir)
	if err != nil {
		if isStateNotFound(err) {
			return nil, nil
		}
		return nil, err
	}

	removing := make(map[string]struct{}, len(agentIDs))
	for _, agentID := range agentIDs {
		removing[string(agentID)] = struct{}{}
	}

	remaining := make([]string, 0, len(current.InstalledAgents))
	for _, installed := range current.InstalledAgents {
		if _, ok := removing[installed]; ok {
			continue
		}
		remaining = append(remaining, installed)
	}
	slices.Sort(remaining)
	return remaining, nil
}

// promptReadByOtherAgent reports whether an agent this run is not removing
// uses the same prompt file. It asks the discovery CodeGraph setup uses to
// choose the prompts it writes; when the install state is unreadable, every
// detected agent counts, so guidance is kept rather than taken from one.
func (s *Service) promptReadByOtherAgent(path string, agentIDs []model.AgentID) bool {
	prompt, err := os.Stat(path)
	if err != nil {
		return false
	}
	others := agents.DiscoverSelected(s.registry, s.homeDir)
	if agents.ReadSelectionScope(s.homeDir).Mode == agents.SelectionScopeUnavailable {
		others = agents.DiscoverInstalled(s.registry, s.homeDir)
	}
	for _, other := range others {
		adapter, ok := s.registry.Get(other.ID)
		if !ok || slices.Contains(agentIDs, other.ID) || !adapter.SupportsSystemPrompt() {
			continue
		}
		if info, err := os.Stat(adapter.SystemPromptFile(s.homeDir)); err == nil && os.SameFile(prompt, info) {
			return true
		}
	}
	return false
}

func expandVisualPolishUninstallComponents(components []model.ComponentID) []model.ComponentID {
	shouldExpand := false
	visualPolish := model.VisualPolishComponents()
	for _, component := range components {
		if component != model.ComponentClaudeTheme && slices.Contains(visualPolish, component) {
			shouldExpand = true
		}
	}
	if !shouldExpand {
		return components
	}

	expanded := slices.Clone(components)
	for _, component := range model.VisualPolishComponents() {
		if !slices.Contains(expanded, component) {
			expanded = append(expanded, component)
		}
	}
	return expanded
}

func (s *Service) SetEngramUninstallScope(scope model.EngramUninstallScope) {
	if scope == model.EngramUninstallScopeProject {
		s.engramUninstallScope = model.EngramUninstallScopeProject
		return
	}
	s.engramUninstallScope = model.EngramUninstallScopeGlobal
}

func (s *Service) CompleteUninstall() (Result, error) {
	s.engramUninstallScope = model.EngramUninstallScopeGlobal

	allAgents := s.registry.SupportedAgents()
	plan, err := s.buildPlan(allAgents, allManagedComponents)
	if err != nil {
		return Result{}, err
	}
	result, err := s.executePlan(plan, allAgents)
	if err != nil {
		return result, err
	}

	result.ManualActions = append(result.ManualActions, "To completely remove gentle-ai from your system, delete the executable (e.g., rm -f $(which gentle-ai))")
	return result, nil
}

type plan struct {
	backupTargets []string
	operations    []operation
	// antigravityRules republishes the Antigravity rules from the staging
	// file after its sections were removed; retireLegacyAntigravityPrompt
	// also strips the sections older releases appended to GEMINI.md.
	antigravityRules              bool
	retireLegacyAntigravityPrompt bool
	// geminiModules moves what older releases wrote into GEMINI.md to the
	// Gemini CLI staging file the operations target, then republishes the
	// modules from what is left.
	geminiModules bool
}

func (s *Service) buildPlan(agentIDs []model.AgentID, componentIDs []model.ComponentID) (plan, error) {
	if slices.Contains(componentIDs, model.ComponentSDD) {
		return plan{}, fmt.Errorf("component %q is retired and cannot be uninstalled; existing files and settings were preserved", model.ComponentSDD)
	}
	backupTargets := map[string]struct{}{}
	operationsByKey := map[string]operation{}

	for _, agentID := range agentIDs {
		adapter, ok := s.registry.Get(agentID)
		if !ok {
			return plan{}, fmt.Errorf("unsupported agent %q", agentID)
		}

		for _, componentID := range componentIDs {
			ops, targets, err := s.componentOperations(adapter, componentID)
			if err != nil {
				return plan{}, fmt.Errorf("plan uninstall for %q/%q: %w", agentID, componentID, err)
			}
			for _, target := range targets {
				files, err := expandBackupTarget(target)
				if err != nil {
					return plan{}, fmt.Errorf("expand backup target %q: %w", target, err)
				}
				for _, file := range files {
					backupTargets[file] = struct{}{}
				}
			}
			for _, op := range ops {
				op.agents = []model.AgentID{agentID}
				key := operationKey(op)
				existing, ok := operationsByKey[key]
				if !ok {
					operationsByKey[key] = op
					continue
				}
				if op.typeID == opRewriteFile {
					// Merge rewrite operations on the same file so both
					// mutations apply (e.g. persona + engram on system prompt).
					operationsByKey[key] = mergeRewriteOps(existing, op)
					continue
				}
				// Deduplicated non-rewrite operation: one apply still stands
				// for every agent that asked for it, so ownership widens.
				existing.agents = appendUniqueAgents(existing.agents, op.agents...)
				operationsByKey[key] = existing
			}
		}
	}

	for _, target := range globalBackupTargets(s.homeDir) {
		files, err := expandBackupTarget(target)
		if err != nil {
			return plan{}, fmt.Errorf("expand backup target %q: %w", target, err)
		}
		for _, file := range files {
			backupTargets[file] = struct{}{}
		}
	}

	backupTargets[state.Path(s.homeDir)] = struct{}{}
	if slices.Contains(agentIDs, model.AgentPi) {
		for _, target := range communitytool.PiCodeGraphPaths(s.homeDir, s.workspaceDir) {
			backupTargets[target] = struct{}{}
		}
		if piAdapter, ok := s.registry.Get(model.AgentPi); ok {
			backupTargets[piAdapter.SystemPromptFile(s.homeDir)] = struct{}{}
		}
	}
	if removesAllAgentComponents(componentIDs) {
		for _, agentID := range agentIDs {
			adapter, _ := s.registry.Get(agentID)
			var path string
			switch agentID {
			case model.AgentAntigravity:
				for _, asset := range agenthooks.AntigravityODDPaths(s.homeDir) {
					backupTargets[asset] = struct{}{}
					op := removeManagedAntigravityPluginAsset(asset, agenthooks.RemoveAntigravityODDAsset)
					op.agents = []model.AgentID{agentID}
					operationsByKey[operationKey(op)] = op
				}
			case model.AgentClaudeCode:
				path = adapter.SettingsPath(s.homeDir)
			case model.AgentCodex:
				path = filepath.Join(adapter.GlobalConfigDir(s.homeDir), "hooks.json")
			}
			if path != "" {
				backupTargets[path] = struct{}{}
				op := rewriteSkillRegistryHook(path, agentID)
				op.agents = []model.AgentID{agentID}
				key := operationKey(op)
				if existing, ok := operationsByKey[key]; ok {
					op = mergeRewriteOps(existing, op)
				}
				operationsByKey[key] = op
			}
		}
	}
	if removesAllAgentComponents(componentIDs) {
		for _, agentID := range agentIDs {
			adapter, _ := s.registry.Get(agentID)
			op, targets, ok := s.retiredSDDOperation(adapter)
			if !ok {
				continue
			}
			for _, target := range targets {
				backupTargets[target] = struct{}{}
			}
			// One retirement per runtime: runtimes sharing a config root
			// still retire their own inventories.
			operationsByKey["retire-sdd:"+string(agentID)] = op
		}
	}
	if removesAllAgentComponents(componentIDs) {
		for _, agentID := range agentIDs {
			if agentID != model.AgentOpenCode && agentID != model.AgentKilocode {
				continue
			}
			adapter, _ := s.registry.Get(agentID)
			for _, path := range settingsTargets(s.homeDir, adapter) {
				backupTargets[path] = struct{}{}
				op := removeOpenCodeFamilyAgents(path, agentID)
				op.agents = []model.AgentID{agentID}
				key := operationKey(op)
				if existing, ok := operationsByKey[key]; ok {
					op = mergeRewriteOps(existing, op)
				}
				operationsByKey[key] = op
			}
			for _, op := range retainedOpenCodePluginOperations(adapter, s.homeDir) {
				backupTargets[op.path] = struct{}{}
				operationsByKey[operationKey(op)] = op
			}
		}
	}
	if removesAllAgentComponents(componentIDs) {
		for _, agentID := range agentIDs {
			adapter, _ := s.registry.Get(agentID)
			// Pi's CodeGraph guidance is retired by UninstallPiCodeGraph.
			if agentID == model.AgentPi || !adapter.SupportsSystemPrompt() {
				continue
			}
			path := adapter.SystemPromptFile(s.homeDir)
			if s.promptReadByOtherAgent(path, agentIDs) {
				continue
			}
			backupTargets[path] = struct{}{}
			op := removeCodeGraphGuidance(path)
			op.agents = []model.AgentID{agentID}
			key := operationKey(op)
			if existing, ok := operationsByKey[key]; ok {
				op = mergeRewriteOps(existing, op)
			}
			operationsByKey[key] = op
		}
	}
	publishAntigravity := slices.Contains(agentIDs, model.AgentAntigravity)
	retireLegacyAntigravity := publishAntigravity && removesAllAgentComponents(componentIDs)
	if publishAntigravity {
		for _, path := range antigravityrules.ManagedPaths(s.homeDir) {
			backupTargets[path] = struct{}{}
		}
	}
	if retireLegacyAntigravity {
		backupTargets[antigravityrules.LegacyPromptPath(s.homeDir)] = struct{}{}
	}
	geminiModules := slices.Contains(agentIDs, model.AgentGeminiCLI)
	if geminiModules || retireLegacyAntigravity {
		for _, path := range geminimodules.ManagedPaths(s.homeDir) {
			backupTargets[path] = struct{}{}
		}
	}
	if slices.Contains(agentIDs, model.AgentClaudeCode) && removesAllAgentComponents(componentIDs) {
		// Only a complete Claude removal retires the module pilot (see
		// retireClaudeGlobalModules); snapshot every file it may change. An
		// unreadable ledger path fails the plan before any write.
		paths, err := agentguidance.ClaudeGlobalModulePaths(s.homeDir)
		if err != nil {
			return plan{}, err
		}
		for _, path := range paths {
			backupTargets[path] = struct{}{}
		}
	}
	if slices.Contains(agentIDs, model.AgentCodex) && removesAllAgentComponents(componentIDs) {
		// Global Codex guidance uses modules by default. Only a complete Codex
		// removal retires them; component-only uninstall preserves the ledger.
		paths, err := agentguidance.CodexGlobalModulePaths(s.homeDir)
		if err != nil {
			return plan{}, err
		}
		for _, path := range paths {
			backupTargets[path] = struct{}{}
		}
	}
	if slices.Contains(agentIDs, model.AgentOpenCode) && removesAllAgentComponents(componentIDs) {
		adapter, _ := s.registry.Get(model.AgentOpenCode)
		// Only a complete OpenCode removal rolls back defaults owned by an
		// earlier install. Snapshot the record alongside settings before writes.
		for _, path := range settingsTargets(s.homeDir, adapter) {
			defaultPlan, err := opencodedefault.PrepareUninstall(path)
			if err != nil {
				return plan{}, err
			}
			backupTargets[path] = struct{}{}
			backupTargets[opencodedefault.OwnershipPath(path)] = struct{}{}
			op := operation{typeID: opRewriteFile, path: path, agents: []model.AgentID{model.AgentOpenCode}, apply: func(path string) (bool, bool, error) {
				raw, err := os.ReadFile(path)
				if err != nil && !os.IsNotExist(err) {
					return false, false, err
				}
				return defaultPlan.Apply(raw, err == nil)
			}}
			key := operationKey(op)
			if existing, ok := operationsByKey[key]; ok {
				op = mergeRewriteOps(op, existing)
			}
			operationsByKey[key] = op
		}
		configDir := adapter.GlobalConfigDir(s.homeDir)
		if err := telemetryruntime.CheckManaged(configDir); err != nil {
			return plan{}, err
		}
		for _, op := range removeOwnedTelemetryRuntime(configDir) {
			backupTargets[op.path] = struct{}{}
			operationsByKey[operationKey(op)] = op
		}
		for _, path := range opencodeactivation.LauncherPaths(s.homeDir, runtime.GOOS) {
			backupTargets[path] = struct{}{}
			operationsByKey[operationKey(removeOwnedOpenCodeLauncher(path))] = removeOwnedOpenCodeLauncher(path)
		}
		// Only profiles that carry the canonical managed block are snapshotted
		// and rewritten; every other profile byte belongs to the user.
		for _, path := range opencodeactivation.ManagedProfilePaths(s.homeDir) {
			if runtime.GOOS == "windows" || !opencodeactivation.HasManagedProfileBlock(path) {
				continue
			}
			backupTargets[path] = struct{}{}
			operationsByKey[operationKey(removeOwnedOpenCodeProfileBlock(path))] = removeOwnedOpenCodeProfileBlock(path)
		}
	}

	orderedTargets := make([]string, 0, len(backupTargets))
	for target := range backupTargets {
		orderedTargets = append(orderedTargets, target)
	}
	slices.Sort(orderedTargets)

	operations := make([]operation, 0, len(operationsByKey))
	for _, op := range operationsByKey {
		operations = append(operations, op)
	}
	slices.SortFunc(operations, compareOperations)

	return plan{backupTargets: orderedTargets, operations: operations, antigravityRules: publishAntigravity, retireLegacyAntigravityPrompt: retireLegacyAntigravity, geminiModules: geminiModules}, nil
}

func (s *Service) executePlan(p plan, agentsToRemove []model.AgentID) (Result, error) {
	snapshotDir := filepath.Join(s.backupRoot, s.now().UTC().Format("20060102150405.000000000"))
	manifest, err := s.snapshotter.Create(snapshotDir, p.backupTargets)
	if err != nil {
		return Result{}, fmt.Errorf("create uninstall snapshot: %w", err)
	}

	manifest.Source = backup.BackupSourceUninstall
	manifest.Description = "pre-uninstall snapshot"
	manifest.CreatedByVersion = s.appVersion
	if err := backup.WriteManifest(filepath.Join(snapshotDir, backup.ManifestFilename), manifest); err != nil {
		return Result{}, fmt.Errorf("write uninstall manifest metadata: %w", err)
	}

	result := Result{
		Manifest:     manifest,
		BackupPath:   snapshotDir,
		RestoreRoots: restoreRootsForPlan(s.homeDir, s.workspaceDir, p.backupTargets),
	}
	// A batch has no per-agent transaction, so aborting at the first failure
	// left later agents untouched, state.json stale, and no record of how far
	// the run got. Every operation is attempted, failures are attributed to the
	// agents that own them, and only agents with no failed operation commit
	// their state removal.
	failures := make([]operationFailure, 0)
	recorded := make(map[string]*backup.ManifestEntry, len(manifest.Entries))
	for i := range manifest.Entries {
		recorded[manifest.Entries[i].OriginalPath] = &manifest.Entries[i]
	}

	// Pi ownership hashes include the shared MCP file. Remove its managed entry
	// before other component cleanup (notably Engram) mutates that file, otherwise
	// an unrelated mutation is indistinguishable from user drift.
	if slices.Contains(agentsToRemove, model.AgentPi) {
		piResult, piErr := communitytool.UninstallPiCodeGraph(s.homeDir)
		if piErr != nil {
			failures = append(failures, operationFailure{
				path:   firstOrEmpty(communitytool.PiCodeGraphPaths(s.homeDir, s.workspaceDir)),
				agents: []model.AgentID{model.AgentPi},
				err:    fmt.Errorf("remove Pi CodeGraph integration: %w", piErr),
			})
		} else {
			result.ChangedFiles = append(result.ChangedFiles, piResult.Files...)
			result.ManualActions = append(result.ManualActions, piResult.ManualActions...)
		}

		// Pi's SupportsSystemPrompt() gate keeps componentOperations() from
		// ever queuing a rewrite for its SystemPromptFile, so a stale
		// gentle-ai block left there by an older install is never cleaned up
		// by the generic persona rewrite ops above. Retire it directly.
		if piAdapter, ok := s.registry.Get(model.AgentPi); ok {
			promptPath := piAdapter.SystemPromptFile(s.homeDir)
			var retireResult agentguidance.Result
			retireErr := s.checkDirectEdits(recorded, promptPath)
			if retireErr == nil {
				retireResult, retireErr = agentguidance.RetirePiSystemPromptBlocks(s.homeDir, piAdapter)
			}
			if retireErr != nil {
				failures = append(failures, operationFailure{
					path:   promptPath,
					agents: []model.AgentID{model.AgentPi},
					err:    fmt.Errorf("retire stale Pi system prompt blocks: %w", retireErr),
				})
			} else if retireResult.Changed {
				if _, statErr := os.Stat(promptPath); os.IsNotExist(statErr) {
					result.RemovedFiles = append(result.RemovedFiles, promptPath)
				} else {
					result.ChangedFiles = append(result.ChangedFiles, retireResult.Files...)
				}
			}
		}
	}

	var geminiFiles []string
	if p.geminiModules {
		migrated, err := geminimodules.MigrateLegacyRoot(s.homeDir)
		if err != nil {
			failures = append(failures, operationFailure{path: geminimodules.RootPath(s.homeDir), agents: []model.AgentID{model.AgentGeminiCLI}, err: err})
		}
		// Without the migration the operations miss the guidance, so the
		// modules are not republished from an incomplete staging file.
		p.geminiModules = err == nil
		geminiFiles = migrated.Files
	}

	for _, op := range p.operations {
		op.recorded = recorded[filepath.Clean(op.path)]
		err := s.checkDirectEdits(recorded, op.direct...)
		if err == nil {
			err = op.checkLinked(recorded)
		}
		var changed, removed bool
		if err == nil {
			changed, removed, err = s.applyOperation(op)
		}
		if op.report != nil {
			op.report(&result)
		}
		if err != nil {
			failures = append(failures, operationFailure{path: op.path, agents: op.agents, err: err})
			continue
		}
		if op.notes != nil {
			result.ManualActions = append(result.ManualActions, op.notes()...)
		}
		if op.typeID == opRemoveIfEmpty && !removed {
			if note, ok := manualActionForNonEmptyDirectory(op.path); ok {
				result.ManualActions = append(result.ManualActions, note)
			}
		}
		if !changed {
			continue
		}
		switch op.typeID {
		case opRewriteFile:
			result.ChangedFiles = append(result.ChangedFiles, op.path)
		case opRemoveFile:
			if removed {
				result.RemovedFiles = append(result.RemovedFiles, op.path)
			}
		case opRemoveTree, opRemoveIfEmpty:
			if removed {
				result.RemovedDirectories = append(result.RemovedDirectories, op.path)
			}
		}
	}

	if p.geminiModules {
		published, err := geminimodules.Publish(s.homeDir)
		reportPublishedFiles(&result, append(geminiFiles, published.Files...))
		if err != nil {
			failures = append(failures, operationFailure{path: geminimodules.ModulesDir(s.homeDir), agents: []model.AgentID{model.AgentGeminiCLI}, err: err})
		}
	}

	if p.antigravityRules {
		if err := s.publishAntigravityRules(&result, p.retireLegacyAntigravityPrompt); err != nil {
			failures = append(failures, operationFailure{
				path:   antigravityrules.RulesDir(s.homeDir),
				agents: []model.AgentID{model.AgentAntigravity},
				err:    err,
			})
		}
	}

	if slices.Contains(agentsToRemove, model.AgentClaudeCode) {
		if err := s.retireClaudeGlobalModules(&result, recorded); err != nil {
			failures = append(failures, operationFailure{
				path:   claude.NewAdapter().GlobalConfigDir(s.homeDir),
				agents: []model.AgentID{model.AgentClaudeCode},
				err:    fmt.Errorf("retire Claude orchestrator modules: %w", err),
			})
		}
	}
	if slices.Contains(agentsToRemove, model.AgentCodex) {
		if err := s.retireCodexGlobalModules(&result, recorded); err != nil {
			adapter, _ := s.registry.Get(model.AgentCodex)
			failures = append(failures, operationFailure{
				path:   adapter.GlobalConfigDir(s.homeDir),
				agents: []model.AgentID{model.AgentCodex},
				err:    fmt.Errorf("retire Codex orchestrator modules: %w", err),
			})
		}
	}

	if slices.Contains(agentsToRemove, model.AgentPi) {
		result.RetainedPiResources = retainedPiResources(s.homeDir, s.workspaceDir)
		result.OptionalPiPackageCleanupCommands = optionalPiPackageCleanupCommands()
	}

	result.FailedAgents = failedAgents(failures, agentsToRemove)
	result.ManualActions = append(result.ManualActions, failureManualActions(failures, agentsToRemove, s.homeDir)...)

	committable := make([]model.AgentID, 0, len(agentsToRemove))
	for _, agentID := range agentsToRemove {
		if !slices.Contains(result.FailedAgents, agentID) {
			committable = append(committable, agentID)
		}
	}

	removed, stateErr := updateStateAfterUninstall(s.homeDir, committable)
	result.AgentsRemovedFromState = removed
	result.ManualActions = dedupeSortedStrings(result.ManualActions)

	errs := make([]error, 0, len(failures)+1)
	for _, failure := range failures {
		errs = append(errs, failure.err)
	}
	if stateErr != nil {
		errs = append(errs, stateErr)
	}
	if len(errs) > 0 {
		return result, errors.Join(errs...)
	}
	return result, nil
}

// restoreRootsForPlan returns the caller-known directories a restore of this
// plan's snapshot may legitimately write under: the home root, plus the
// workspace root only when a backup target really lives there.
//
// The workspace root is added so the workspace files a workspace-scoped
// uninstall rewrites (<workspace>/.mcp.json and .claude/settings.json, issue
// #2213) validate on restore, and it is skipped whenever the workspace is
// unset or is the home directory itself. The product config directories a target
// lives under (%APPDATA%\gga and the kiro, Windsurf, VS Code and Trae User
// folders redirected outside the profile, issues #6024 and #6029) come
// from backup.WithConfigRoots, shared with the standalone restore. Everything is
// derived from the plan's inputs and targets rather than from the manifest, so
// the restore guard keeps refusing arbitrary paths.
func restoreRootsForPlan(homeDir, workspaceDir string, backupTargets []string) []string {
	roots := []string{homeDir}
	if workspaceDir != "" && filepath.Clean(workspaceDir) != filepath.Clean(homeDir) {
		for _, target := range backupTargets {
			if isPathWithinDir(workspaceDir, target) {
				roots = append(roots, workspaceDir)
				break
			}
		}
	}
	return backup.WithConfigRoots(roots, homeDir, backupTargets)
}

// isPathWithinDir reports lexical containment: path must sit strictly inside
// dir. It is deliberately lexical, because a backup target records where this
// plan would write even when the file does not exist yet.
func isPathWithinDir(dir, path string) bool {
	rel, err := filepath.Rel(filepath.Clean(dir), filepath.Clean(path))
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// publishAntigravityRules runs after the staging file lost its removed
// sections, so the published rules match what is left: an emptied staging
// file retires every owned rule. A complete removal also strips the sections
// older releases appended to GEMINI.md.
func (s *Service) publishAntigravityRules(result *Result, retireLegacy bool) error {
	published, err := antigravityrules.Publish(s.homeDir)
	if err != nil {
		return err
	}
	files := published.Files
	if retireLegacy {
		migrated, err := antigravityrules.MigrateLegacyPrompt(s.homeDir, antigravityrules.GeminiCLIManaged(s.homeDir, nil))
		if err != nil {
			return err
		}
		files = append(files, migrated.Files...)
		// The staging directory is Gentle AI's own; it stays only while it
		// holds guidance uninstall retains (routing), which is no leftover.
		stagingDir := filepath.Dir(antigravityrules.StagingPath(s.homeDir))
		if err := os.Remove(stagingDir); err == nil {
			result.RemovedDirectories = append(result.RemovedDirectories, stagingDir)
		}
		if !antigravityrules.GeminiCLIManaged(s.homeDir, nil) {
			// Nothing imports the modules an earlier Gemini CLI install left.
			retired, err := geminimodules.Retire(s.homeDir)
			files = append(files, retired.Files...)
			if err != nil {
				reportPublishedFiles(result, files)
				return err
			}
		}
	}
	reportPublishedFiles(result, files)
	return nil
}

// reportPublishedFiles records each path a publisher touched as it is on disk
// afterwards: removed or changed.
func reportPublishedFiles(result *Result, files []string) {
	for _, path := range slices.Compact(slices.Sorted(slices.Values(files))) {
		if _, statErr := os.Stat(path); os.IsNotExist(statErr) {
			result.RemovedFiles = append(result.RemovedFiles, path)
		} else {
			result.ChangedFiles = append(result.ChangedFiles, path)
		}
	}
}

// retireClaudeGlobalModules returns a complete Claude removal from the module
// pilot to the monolithic orchestrator, and does nothing without a module
// ledger. Each known path is reported as it is on disk afterwards: removed or
// changed when retirement touched it, and kept for manual review otherwise.
// Nothing else in the module directory is enumerated.
func (s *Service) retireClaudeGlobalModules(result *Result, recorded map[string]*backup.ManifestEntry) error {
	paths, err := agentguidance.ClaudeGlobalModulePaths(s.homeDir)
	if err != nil || paths == nil {
		return err
	}
	if err := s.checkDirectEdits(recorded, paths...); err != nil {
		return err
	}
	retired, err := agentguidance.RetireClaudeGlobalModules(s.homeDir, reviewassets.ReviewExecutionContractFor)
	return reportClaudeModuleRetirement(result, paths, retired, err)
}

func (s *Service) retireCodexGlobalModules(result *Result, recorded map[string]*backup.ManifestEntry) error {
	paths, err := agentguidance.CodexGlobalModulePaths(s.homeDir)
	if err != nil || paths == nil {
		return err
	}
	if err := s.checkDirectEdits(recorded, paths...); err != nil {
		return err
	}
	retired, err := agentguidance.RetireCodexGlobalModules(s.homeDir, reviewassets.ReviewExecutionContractFor)
	return reportOrchestratorModuleRetirement(result, model.AgentCodex, paths, retired, err)
}

// reportClaudeModuleRetirement records in result what retiring the module
// pilot did to paths, the files ClaudeGlobalModulePaths planned. A failed
// retirement that still reports Changed did not finish its rollback, so which
// files it left changed is unknown: none is reported as removed or changed,
// and the user is asked to inspect the core and the module directory.
func reportClaudeModuleRetirement(result *Result, paths []string, retired agentguidance.Result, err error) error {
	return reportOrchestratorModuleRetirement(result, model.AgentClaudeCode, paths, retired, err)
}

func reportOrchestratorModuleRetirement(result *Result, agent model.AgentID, paths []string, retired agentguidance.Result, err error) error {
	if err != nil {
		if retired.Changed {
			label := string(agent)
			switch agent {
			case model.AgentClaudeCode:
				label = "Claude"
			case model.AgentCodex:
				label = "Codex"
			}
			result.ManualActions = append(result.ManualActions, fmt.Sprintf(
				"Inspect %s and %s before rerunning the uninstall: the failed %s orchestrator module retirement did not finish its rollback, so they may be partially changed",
				paths[0], filepath.Dir(paths[len(paths)-1]), label))
		}
		return err
	}
	for _, path := range paths {
		_, statErr := os.Lstat(path)
		switch {
		case slices.Contains(retired.Files, path) && os.IsNotExist(statErr):
			result.RemovedFiles = append(result.RemovedFiles, path)
		case slices.Contains(retired.Files, path):
			if !slices.Contains(result.ChangedFiles, path) {
				result.ChangedFiles = append(result.ChangedFiles, path)
			}
		case statErr == nil:
			result.ManualActions = append(result.ManualActions, fmt.Sprintf(
				"Remove manually if no longer needed: %s (orchestrator module modified or not owned by Gentle AI, kept)", path))
		}
	}
	return nil
}

// failedAgents reports which agents cannot claim a completed uninstall. A
// failure that no agent owns blocks every agent in the batch: nothing
// distinguishes whose cleanup it belonged to, so none of them may be recorded
// as removed.
func failedAgents(failures []operationFailure, batch []model.AgentID) []model.AgentID {
	if len(failures) == 0 {
		return nil
	}
	blocked := make([]model.AgentID, 0, len(batch))
	for _, failure := range failures {
		if len(failure.agents) == 0 {
			blocked = appendUniqueAgents(blocked, batch...)
			continue
		}
		blocked = appendUniqueAgents(blocked, failure.agents...)
	}
	if len(blocked) == 0 {
		return nil
	}

	// Report in the order the caller named the agents so the summary reads in
	// the same order as the invocation, with any agent outside the batch last.
	ordered := make([]model.AgentID, 0, len(blocked))
	for _, agentID := range batch {
		if slices.Contains(blocked, agentID) {
			ordered = append(ordered, agentID)
		}
	}
	return appendUniqueAgents(ordered, blocked...)
}

func failureManualActions(failures []operationFailure, batch []model.AgentID, homeDir string) []string {
	actions := make([]string, 0, len(failures))
	for _, failure := range failures {
		owners := failure.agents
		if len(owners) == 0 {
			owners = batch
		}
		labels := make([]string, 0, len(owners))
		retry := make([]string, 0, len(owners))
		for _, agentID := range owners {
			labels = append(labels, string(agentID))
			retry = append(retry, "--agent "+string(agentID))
		}
		scope := strings.Join(labels, ", ")
		if scope == "" {
			scope = "this uninstall"
		}
		location := failure.path
		if location == "" {
			location = homeDir
		}
		command := "gentle-ai uninstall --all --yes"
		if len(retry) > 0 {
			command = "gentle-ai uninstall " + strings.Join(retry, " ") + " --yes"
		}
		actions = append(actions, fmt.Sprintf(
			"Uninstall did not complete for %s at %s: %v. Those agents are still recorded in %s. Resolve the file, then rerun `%s`.",
			scope, location, failure.err, state.Path(homeDir), command))
	}
	return actions
}

func appendUniqueAgents(existing []model.AgentID, additions ...model.AgentID) []model.AgentID {
	for _, agentID := range additions {
		if !slices.Contains(existing, agentID) {
			existing = append(existing, agentID)
		}
	}
	return existing
}

func firstOrEmpty(items []string) string {
	if len(items) == 0 {
		return ""
	}
	return items[0]
}

// retainedPiResources returns existing Pi-owned runtime and configuration paths
// that gentle-ai deliberately leaves intact because they can be shared with Pi,
// gentle-pi packages, or user-managed configuration.
func retainedPiResources(homeDir, workspaceDir string) []string {
	paths := []string{
		filepath.Join(homeDir, ".pi", "agent", "agents"),
		filepath.Join(homeDir, ".pi", "agent", "chains"),
		filepath.Join(homeDir, ".pi", "agent", "gentle-ai"),
		filepath.Join(homeDir, ".pi", "agent", "subagents.json"),
		filepath.Join(homeDir, ".pi", "gentle-ai"),
	}
	if workspaceDir != "" {
		paths = append(paths, filepath.Join(workspaceDir, ".pi", "gentle-ai"))
	}

	retained := make([]string, 0, len(paths))
	for _, path := range paths {
		if _, err := os.Lstat(path); err == nil || !os.IsNotExist(err) {
			retained = append(retained, path)
		}
	}
	return retained
}

// optionalPiPackageCleanupCommands mirrors the Pi adapter's uninstall package
// sources: the managed packages plus the retired pi-mcp-adapter that older
// releases installed. Each command remains separate because Pi 0.85.1
// supports `pi remove <source>`, not a bulk remove form.
func optionalPiPackageCleanupCommands() []string {
	sources := pi.UninstallPackageSources()
	commands := make([]string, 0, len(sources))
	for _, source := range sources {
		commands = append(commands, "pi remove "+source)
	}
	return commands
}

func manualActionForNonEmptyDirectory(path string) (string, bool) {
	if path == "" {
		return "", false
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return "", false
	}
	if len(entries) == 0 {
		return "", false
	}
	return fmt.Sprintf("Remove manually if no longer needed: %s (directory still contains non-managed files)", path), true
}

func dedupeSortedStrings(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	cloned := slices.Clone(items)
	slices.Sort(cloned)
	return slices.Compact(cloned)
}

// settingsTargets returns the JSON settings files generic cleaners may rewrite.
// Only the native path is classified: OpenCode's effective path is caller
// selected and kept as-is.
func settingsTargets(homeDir string, adapter agents.Adapter) []string {
	path := agents.JSONSettingsPath(homeDir, adapter)
	if path == "" {
		return nil
	}
	if adapter.Agent() != model.AgentOpenCode {
		return []string{path}
	}
	targets := []string{opencodeactivation.EffectiveSettingsPath(homeDir, "")}
	legacyJSON := filepath.Join(homeDir, ".config", "opencode", "opencode.json")
	if legacyJSON != targets[0] {
		if info, err := os.Stat(legacyJSON); err == nil && !info.IsDir() {
			targets = append(targets, legacyJSON)
		}
	}
	return dedupeSortedStrings(targets)
}

func (s *Service) componentOperations(adapter agents.Adapter, componentID model.ComponentID) ([]operation, []string, error) {
	if adapter.Agent() == model.AgentCodex {
		globalEngram := componentID == model.ComponentEngram && s.engramUninstallScope != model.EngramUninstallScopeProject
		if globalEngram || componentID == model.ComponentPersona || componentID == model.ComponentContext7 || componentID == model.ComponentSkills {
			if err := system.ValidateCodexHome(s.homeDir); err != nil {
				return nil, nil, err
			}
		}
	}
	ops := make([]operation, 0)
	targets := make([]string, 0)
	homeDir := s.homeDir

	switch componentID {
	case model.ComponentPersona:
		if adapter.Agent() == model.AgentOpenCode || adapter.Agent() == model.AgentKilocode {
			for _, path := range settingsTargets(homeDir, adapter) {
				targets = append(targets, path)
				ops = append(ops, removeOpenCodeGentleman(path, adapter.Agent()))
			}
		}
		if adapter.SupportsSystemPrompt() {
			path := adapter.SystemPromptFile(homeDir)
			targets = append(targets, path)
			ops = append(ops, rewriteMarkdownFile(path, func(content string) (string, bool) {
				updated, sectionsChanged := removeMarkdownSections(content, "persona")
				updated, personaChanged := removeManagedPersonaPreamble(updated)
				return updated, sectionsChanged || personaChanged
			}))
		}
		if adapter.SupportsOutputStyles() {
			path := filepath.Join(adapter.OutputStyleDir(homeDir), "gentleman.md")
			targets = append(targets, path)
			ops = append(ops, removeFile(path))
			ops = append(ops, removeDirIfEmpty(adapter.OutputStyleDir(homeDir)))
		}
		for _, path := range settingsTargets(homeDir, adapter) {
			targets = append(targets, path)
			jsonPaths := []jsonPath{{"outputStyle"}}
			ops = append(ops, rewriteJSONFile(path, jsonPaths...))
		}
	case model.ComponentContext7:
		targets = append(targets, context7Targets(adapter, homeDir)...)
		ops = append(ops, context7Operations(adapter, homeDir)...)
		legacyOps, legacyTargets, err := antigravityLegacyMCPOperations(adapter, homeDir, "context7")
		if err != nil {
			return nil, nil, err
		}
		ops = append(ops, legacyOps...)
		targets = append(targets, legacyTargets...)
		// Workspace-scoped installs write <workspace>/.mcp.json (issue
		// #2213). Clean the managed entry there and the legacy inert
		// settings.json block, preserving unrelated servers and any
		// user-authored context7 server.
		if adapter.Agent() == model.AgentClaudeCode && strings.TrimSpace(s.workspaceDir) != "" && s.workspaceDir != s.homeDir {
			workspaceMCPPath := filepath.Join(s.workspaceDir, ".mcp.json")
			targets = append(targets, workspaceMCPPath)
			ops = append(ops, inWorkspace(s.workspaceDir, guardManagedContext7Entry(rewriteJSONFile(workspaceMCPPath, jsonPath{"mcpServers", "context7"}))))
			if p := adapter.SettingsPath(s.workspaceDir); p != "" {
				targets = append(targets, p)
				ops = append(ops, inWorkspace(s.workspaceDir, guardManagedContext7Entry(rewriteJSONFile(p, jsonPath{"mcpServers", "context7"}))))
			}
		}
	case model.ComponentEngram:
		if s.engramUninstallScope == model.EngramUninstallScopeProject {
			projectDataPath := filepath.Join(s.workspaceDir, ".engram")
			if strings.TrimSpace(s.workspaceDir) != "" {
				targets = append(targets, projectDataPath)
				ops = append(ops, removeTree(projectDataPath))
			}
			break
		}

		targets = append(targets, engramTargets(adapter, homeDir)...)
		ops = append(ops, engramOperations(adapter, homeDir)...)
		legacyOps, legacyTargets, err := antigravityLegacyMCPOperations(adapter, homeDir, "engram")
		if err != nil {
			return nil, nil, err
		}
		ops = append(ops, legacyOps...)
		targets = append(targets, legacyTargets...)
		if adapter.SupportsSystemPrompt() {
			path := adapter.SystemPromptFile(homeDir)
			targets = append(targets, path)
			ops = append(ops, rewriteMarkdownFile(path, func(content string) (string, bool) {
				return removeMarkdownSections(content, "engram-protocol")
			}))
		}
	case model.ComponentPermission:
		for _, path := range settingsTargets(homeDir, adapter) {
			targets = append(targets, path)
			switch adapter.Agent() {
			case model.AgentClaudeCode:
				ops = append(ops, rewriteJSONFile(path, jsonPath{"permissions"}))
			case model.AgentOpenCode:
				ops = append(ops, rewriteJSONFile(path, jsonPath{"permission"}))
			case model.AgentGeminiCLI:
				ops = append(ops, rewriteJSONFile(path, jsonPath{"general", "defaultApprovalMode"}))
			case model.AgentVSCodeCopilot:
				ops = append(ops, rewriteJSONFile(path, jsonPath{"chat.tools.autoApprove"}))
			}
		}
	case model.ComponentTheme:
		for _, path := range settingsTargets(homeDir, adapter) {
			targets = append(targets, path)
			ops = append(ops, rewriteJSONFile(path, jsonPath{"theme"}))
		}
	case model.ComponentClaudeTheme:
		for _, path := range theme.VisualThemePaths(homeDir, adapter) {
			targets = append(targets, path)
			ops = append(ops, removeFile(path))
		}
		if paths := theme.VisualThemePaths(homeDir, adapter); len(paths) > 0 {
			ops = append(ops, removeDirIfEmpty(filepath.Dir(paths[0])))
		}
	case model.ComponentOpenCodeGentleLogo:
		if adapter.Agent() != model.AgentOpenCode {
			break
		}
		pluginPath := filepath.Join(homeDir, ".config", "opencode", "tui-plugins", "gentle-logo.tsx")
		targets = append(targets, pluginPath)
		ops = append(ops, removeFile(pluginPath), removeDirIfEmpty(filepath.Dir(pluginPath)))
	case model.ComponentSkills:
		if !adapter.SupportsSkills() {
			break
		}
		skillDir := adapter.SkillsDir(homeDir)
		if skillDir == "" {
			break
		}
		skillOps, skillTargets, err := skillDirOperations(skillDir)
		if err != nil {
			return nil, nil, err
		}
		ops = append(ops, skillOps...)
		targets = append(targets, skillTargets...)
		for _, root := range antigravityLegacyRoots(adapter, homeDir) {
			legacyOps, legacyTargets, err := skillDirOperations(filepath.Join(root, "skills"))
			if err != nil {
				return nil, nil, err
			}
			legacyOps, legacyTargets, err = guardRealPathOperations(root, legacyOps, legacyTargets)
			if err != nil {
				return nil, nil, err
			}
			ops = append(ops, legacyOps...)
			targets = append(targets, legacyTargets...)
		}
		commands, err := skills.AllSkillCommandPaths(homeDir, adapter)
		if err != nil {
			return nil, nil, err
		}
		for _, path := range commands {
			targets = append(targets, path)
			ops = append(ops, removeFile(path), removeDirIfEmpty(filepath.Dir(path)))
		}
	case model.ComponentGGA:
		for _, path := range globalBackupTargets(homeDir) {
			targets = append(targets, path)
			ops = append(ops, removeFile(path))
		}
		ops = append(ops, removeDirIfEmpty(filepath.Dir(gga.ConfigPath(homeDir))))
	default:
		return nil, nil, fmt.Errorf("unsupported component ID %q", componentID)
	}

	return ops, targets, nil
}

// skillDirOperations removes the embedded skills and shared references the
// skills component writes into skillDir. User-authored skills stay, including
// those install and sync keep under a managed name, which are reported.
func skillDirOperations(skillDir string) ([]operation, []string, error) {
	var ops []operation
	var targets []string
	entries, err := fs.ReadDir(assets.FS, "skills")
	if err != nil {
		return nil, nil, fmt.Errorf("read embedded skills: %w", err)
	}
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), "sdd-") || entry.Name() == "_shared" {
			continue
		}
		dirPath := filepath.Join(skillDir, entry.Name())
		files, kept, err := skills.ManagedFiles(skillDir, model.SkillID(entry.Name()))
		if err != nil {
			return nil, nil, err
		}
		if kept {
			ops = append(ops, keepUserSkill(dirPath))
			continue
		}
		// The directory may hold files the user added, or be a link into
		// another skills root: remove only the managed files really in it.
		skillOps := make([]operation, 0, len(files)+1)
		for _, path := range files {
			skillOps = append(skillOps, removeFile(path))
		}
		skillOps, files, err = guardRealPathOperations(dirPath, append(skillOps, pruneSkillDir(dirPath, files)), files)
		if err != nil {
			return nil, nil, err
		}
		targets = append(targets, files...)
		ops = append(ops, skillOps...)
		ops = append(ops, removeDirIfEmpty(skillDir))
	}
	// _shared may hold user-authored notes, so only the embedded references
	// the skills component writes are removed, never the whole directory.
	shared, err := skills.SharedReferencePaths(skillDir)
	if err != nil {
		return nil, nil, err
	}
	for _, path := range shared {
		targets = append(targets, path)
		ops = append(ops, removeFile(path))
	}
	// Upgraded installs may still hold the obsolete generated marker; install
	// only ever removes it as a regular file, so uninstall does the same.
	marker := skills.LegacySharedMarkerPath(skillDir)
	targets = append(targets, marker)
	ops = append(ops, removeRegularFile(marker))
	ops = append(ops, removeDirIfEmpty(filepath.Join(skillDir, "_shared")))
	return ops, targets, nil
}

// antigravityLegacyRoots returns the Antigravity variant directories that
// installs made before the shared ~/.gemini/config root wrote skills and MCP
// entries into. Install never writes there anymore; only uninstall cleans them.
func antigravityLegacyRoots(adapter agents.Adapter, homeDir string) []string {
	if adapter.Agent() != model.AgentAntigravity {
		return nil
	}
	return antigravity.LegacyVariantDirs(homeDir)
}

// antigravityLegacyMCPOperations removes one managed server from a legacy
// variant mcp_config.json. On migrated layouts that file is a symlink into the
// shared root, which the adapter path already cleans, so it is skipped.
func antigravityLegacyMCPOperations(adapter agents.Adapter, homeDir, server string) ([]operation, []string, error) {
	var ops []operation
	var targets []string
	for _, root := range antigravityLegacyRoots(adapter, homeDir) {
		path := filepath.Join(root, "mcp_config.json")
		guardedOps, guardedTargets, err := guardRealPathOperations(root, []operation{rewriteJSONFile(path, jsonPath{"mcpServers", server})}, []string{path})
		if err != nil {
			return nil, nil, err
		}
		ops = append(ops, guardedOps...)
		targets = append(targets, guardedTargets...)
	}
	return ops, targets, nil
}

// guardRealPathOperations keeps cleanup inside real files and directories
// under root. Backup targets are filtered at plan time, and every operation
// re-checks at apply time, so a link (from an Antigravity variant into
// ~/.gemini/config, or from a skill into another root) is never followed,
// rewritten, or replaced.
func guardRealPathOperations(root string, ops []operation, targets []string) ([]operation, []string, error) {
	kept := make([]string, 0, len(targets))
	for _, target := range targets {
		real, err := isRealPathBelow(root, target)
		if err != nil {
			return nil, nil, err
		}
		if real {
			kept = append(kept, target)
		}
	}
	guarded := make([]operation, 0, len(ops))
	for _, op := range ops {
		apply := op.apply
		op.keepLinks = true
		op.apply = func(path string) (bool, bool, error) {
			real, err := isRealPathBelow(root, path)
			if !real || err != nil {
				return false, false, err
			}
			return apply(path)
		}
		guarded = append(guarded, op)
	}
	return guarded, kept, nil
}

// isRealPathBelow reports whether path exists below root and neither root nor
// any entry between root and path is a symlink or Windows junction.
func isRealPathBelow(root, path string) (bool, error) {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false, err
	}
	current := root
	for _, part := range append([]string{"."}, strings.Split(rel, string(filepath.Separator))...) {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if os.IsNotExist(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return false, nil
		}
	}
	return true, nil
}

func context7Targets(adapter agents.Adapter, homeDir string) []string {
	switch adapter.MCPStrategy() {
	case model.StrategySeparateMCPFiles:
		if adapter.Agent() == model.AgentClaudeCode {
			return []string{claude.UserConfigPath(homeDir), adapter.SettingsPath(homeDir), adapter.MCPConfigPath(homeDir, "context7")}
		}
		return []string{adapter.MCPConfigPath(homeDir, "context7")}
	case model.StrategyMergeIntoSettings, model.StrategyMCPConfigFile:
		if adapter.Agent() == model.AgentOpenCode {
			return settingsTargets(homeDir, adapter)
		}
		return []string{adapter.MCPConfigPath(homeDir, "context7")}
	default:
		return nil
	}
}

func context7Operations(adapter agents.Adapter, homeDir string) []operation {
	switch adapter.MCPStrategy() {
	case model.StrategySeparateMCPFiles:
		if adapter.Agent() == model.AgentClaudeCode {
			legacyPath := adapter.MCPConfigPath(homeDir, "context7")
			return []operation{rewriteClaudeUserConfig(homeDir, jsonPath{"mcpServers", "context7"}), rewriteJSONFile(adapter.SettingsPath(homeDir), jsonPath{"mcpServers", "context7"}), removeManagedContext7File(legacyPath), removeDirIfEmpty(filepath.Dir(legacyPath))}
		}
		path := adapter.MCPConfigPath(homeDir, "context7")
		return []operation{removeFile(path), removeDirIfEmpty(filepath.Dir(path))}
	case model.StrategyMergeIntoSettings:
		if adapter.Agent() == model.AgentOpenCode {
			ops := make([]operation, 0)
			for _, path := range settingsTargets(homeDir, adapter) {
				ops = append(ops, rewriteJSONFile(path, jsonPath{"mcp", "context7"}))
			}
			return ops
		}
		path := adapter.SettingsPath(homeDir)
		return []operation{rewriteJSONFile(path, jsonPath{"mcpServers", "context7"})}
	case model.StrategyMCPConfigFile:
		path := adapter.MCPConfigPath(homeDir, "context7")
		switch adapter.Agent() {
		case model.AgentVSCodeCopilot:
			return []operation{rewriteJSONFile(path, jsonPath{"servers", "context7"})}
		case model.AgentAntigravity:
			return []operation{rewriteJSONFile(path, jsonPath{"mcpServers", "context7"})}
		default:
			return []operation{rewriteJSONFile(path, jsonPath{"mcpServers", "context7"})}
		}
	default:
		return nil
	}
}

func engramTargets(adapter agents.Adapter, homeDir string) []string {
	targets := make([]string, 0, 3)
	switch adapter.MCPStrategy() {
	case model.StrategySeparateMCPFiles:
		if adapter.Agent() == model.AgentClaudeCode {
			return []string{claude.UserConfigPath(homeDir), adapter.MCPConfigPath(homeDir, "engram")}
		}
		targets = append(targets, adapter.MCPConfigPath(homeDir, "engram"))
	case model.StrategyMergeIntoSettings:
		targets = append(targets, settingsTargets(homeDir, adapter)...)
	case model.StrategyMCPConfigFile:
		targets = append(targets, adapter.MCPConfigPath(homeDir, "engram"))
		if adapter.Agent() == model.AgentAntigravity {
			targets = append(targets, engram.AntigravityPluginAssetPaths(homeDir)...)
			targets = append(targets, engram.AntigravityLegacyPluginAssetPaths(homeDir)...)
		}
	case model.StrategyTOMLFile:
		targets = append(targets,
			adapter.MCPConfigPath(homeDir, "engram"),
			filepath.Join(system.CodexConfigDir(homeDir), "engram-instructions.md"),
			filepath.Join(system.CodexConfigDir(homeDir), "engram-compact-prompt.md"),
		)
	}
	return targets
}

func engramOperations(adapter agents.Adapter, homeDir string) []operation {
	switch adapter.MCPStrategy() {
	case model.StrategySeparateMCPFiles:
		path := adapter.MCPConfigPath(homeDir, "engram")
		if adapter.Agent() == model.AgentClaudeCode {
			return []operation{rewriteClaudeUserConfig(homeDir, jsonPath{"mcpServers", "engram"}), removeManagedEngramFile(path)}
		}
		return []operation{removeFile(path), removeDirIfEmpty(filepath.Dir(path))}
	case model.StrategyMergeIntoSettings:
		if adapter.Agent() == model.AgentOpenCode {
			ops := make([]operation, 0)
			for _, path := range settingsTargets(homeDir, adapter) {
				ops = append(ops, rewriteJSONFile(path, jsonPath{"mcp", "engram"}))
			}
			return ops
		}
		path := adapter.SettingsPath(homeDir)
		return []operation{rewriteJSONFile(path, jsonPath{"mcpServers", "engram"})}
	case model.StrategyMCPConfigFile:
		path := adapter.MCPConfigPath(homeDir, "engram")
		if adapter.Agent() == model.AgentVSCodeCopilot {
			return []operation{rewriteJSONFile(path, jsonPath{"servers", "engram"})}
		}
		ops := []operation{rewriteJSONFile(path, jsonPath{"mcpServers", "engram"})}
		if adapter.Agent() == model.AgentAntigravity {
			// #779: since #5065 Antigravity Engram registration is
			// plugin-owned; the rewrite above only clears a legacy duplicate
			// entry. Remove the plugin assets install wrote, leaving any
			// edited asset (and so its directory) in place. #5930: the plugin
			// moved to the shared config root; a legacy copy that was never
			// migrated is retired the same way.
			for _, asset := range engram.AntigravityPluginAssetPaths(homeDir) {
				ops = append(ops, removeManagedAntigravityPluginAsset(asset, engram.RemoveManagedAntigravityPluginAsset))
			}
			ops = append(ops, removeDirIfEmpty(engram.AntigravityPluginDir(homeDir)))
			for _, asset := range engram.AntigravityLegacyPluginAssetPaths(homeDir) {
				ops = append(ops, removeManagedAntigravityPluginAsset(asset, engram.RemoveManagedAntigravityPluginAsset))
			}
			ops = append(ops, removeDirIfEmpty(engram.AntigravityLegacyPluginDir(homeDir)))
		}
		return ops
	case model.StrategyTOMLFile:
		configPath := adapter.MCPConfigPath(homeDir, "engram")
		instructionsPath := filepath.Join(system.CodexConfigDir(homeDir), "engram-instructions.md")
		compactPath := filepath.Join(system.CodexConfigDir(homeDir), "engram-compact-prompt.md")
		ops := []operation{
			rewriteTOMLFile(configPath, cleanCodexTOML),
			removeFile(instructionsPath),
			removeFile(compactPath),
		}
		// A CODEX_HOME override is the user's directory, and ValidateCodexHome
		// requires it to exist; only the default ~/.codex is pruned when empty.
		if !system.CodexHomeOverridden(homeDir) {
			ops = append(ops, removeDirIfEmpty(filepath.Dir(instructionsPath)))
		}
		return ops
	default:
		return nil
	}
}

// applyOperation runs op. A rewrite of a symlinked config file (a stow or
// dotfiles layout, issue #306) edits the regular file the link names and keeps
// the link, provided that file is inside the home or workspace being cleaned.
func (s *Service) applyOperation(op operation) (changed, removed bool, err error) {
	if op.typeID != opRewriteFile || op.keepLinks {
		return op.apply(op.path)
	}
	root := op.linkRoot
	if root == "" {
		root = s.homeDir
	}
	target, resolveErr := filemerge.ResolveManagedPath(root, op.path)
	if resolveErr != nil {
		// Nothing is written through a refused link. Operations that must read
		// the file fail, and report why the link was refused.
		if changed, removed, err = op.apply(op.path); err != nil {
			err = resolveErr
		}
		return changed, removed, err
	}
	if err := op.checkRecorded(target); err != nil {
		return false, false, err
	}
	return op.apply(target)
}

// checkDirectEdits applies checkRecorded to the paths of a cleanup that writes
// outside applyOperation, before it writes any of them.
func (s *Service) checkDirectEdits(recorded map[string]*backup.ManifestEntry, paths ...string) error {
	for _, path := range paths {
		target, err := filemerge.ResolveManagedPath(s.homeDir, path)
		if err != nil {
			continue // the cleanup refuses this link itself
		}
		op := operation{path: path, recorded: recorded[filepath.Clean(path)]}
		if err := op.checkRecorded(target); err != nil {
			return err
		}
	}
	return nil
}

// checkLinked refuses a linked prompt the backup left out that a file replaced.
func (op operation) checkLinked(recorded map[string]*backup.ManifestEntry) error {
	for _, prompt := range op.linked {
		if recorded[filepath.Clean(prompt.Path)] == nil && legacyassets.RetirablePromptFile(prompt.Root, prompt.Path) {
			return fmt.Errorf("refusing to edit %q: it changed after the backup, which does not hold it; run uninstall again", prompt.Path)
		}
	}
	return nil
}

// checkRecorded refuses a target whose content the backup does not hold, so an
// edit could not be undone: the path was a link to another file when the backup
// was taken, even if the link is gone now, or it was a link to nothing or to a
// directory.
func (op operation) checkRecorded(target string) error {
	if op.recorded == nil {
		return nil
	}
	info, err := os.Lstat(target)
	if os.IsNotExist(err) && op.recorded.ResolvedPath == "" {
		return nil // nothing to edit
	}
	if op.recorded.Kind != backup.PathKindRegularFile {
		if err != nil || info.IsDir() {
			return nil // the edit itself reports what it cannot read
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("refusing to edit %q: it is not a regular file", target) // reading a FIFO waits
		}
		return fmt.Errorf("refusing to edit %q: %q changed after the backup, which recorded no content for it; run uninstall again", target, op.path)
	}
	want := op.path
	if op.recorded.ResolvedPath != "" {
		want = op.recorded.ResolvedPath
	}
	if target != want {
		return fmt.Errorf("refusing to edit %q: %q changed after the backup, which recorded %q; run uninstall again", target, op.path, want)
	}
	return nil
}

// removeEmptied handles a config file that held only managed content. The file
// is removed, unless target was reached through a symlink at configured:
// deleting it would leave the user's link dangling, so it becomes an empty
// document of the configured format in one atomic write.
func removeEmptied(configured, target string) (changed, removed bool, err error) {
	if target == configured {
		if err := removeFileIfExists(target); err != nil {
			return false, false, err
		}
		return true, true, nil
	}
	empty := ""
	if ext := filepath.Ext(configured); ext == ".json" || ext == ".jsonc" {
		empty = "{}\n"
	}
	if _, err := filemerge.WriteFileAtomic(target, []byte(empty), 0o644); err != nil {
		return false, false, err
	}
	return true, false, nil
}

// inWorkspace marks op as editing a project file, so a link committed to the
// project cannot reach the user's home files.
func inWorkspace(workspaceDir string, op operation) operation {
	op.linkRoot = workspaceDir
	return op
}

// rewriteMarkdownFile writes what mutate returns as is: prompt files hold user
// text, whose line endings may be mixed, so mutate must not normalize them.
func rewriteMarkdownFile(path string, mutate func(content string) (string, bool)) operation {
	configured := path
	return operation{
		typeID: opRewriteFile,
		path:   path,
		apply: func(path string) (bool, bool, error) {
			content, err := readFileOrEmpty(path)
			if err != nil {
				return false, false, err
			}
			updated, changed := mutate(content)
			if !changed {
				return false, false, nil
			}
			if strings.TrimSpace(updated) == "" {
				return removeEmptied(configured, path)
			}
			_, err = filemerge.WriteFileAtomic(path, []byte(updated), 0o644)
			if err != nil {
				return false, false, err
			}
			return true, false, nil
		},
	}
}

const (
	codeGraphGuidanceOpen  = "<!-- gentle-ai:codegraph-guidance -->"
	codeGraphGuidanceClose = "<!-- /gentle-ai:codegraph-guidance -->"
)

// removeCodeGraphGuidance removes the block only when each marker appears once,
// on its own line, and they enclose exactly what a release wrote. Users quote
// markers and edit the block, and that text must survive.
func removeCodeGraphGuidance(path string) operation {
	kept := false
	op := rewriteMarkdownFile(path, func(content string) (string, bool) {
		opens, closes := strings.Count(content, codeGraphGuidanceOpen), strings.Count(content, codeGraphGuidanceClose)
		if opens == 1 && closes == 1 {
			if updated, ok := cutCodeGraphGuidance(content); ok {
				return updated, true
			}
		}
		kept = opens+closes > 0
		return content, false
	})
	op.notes = func() []string {
		if !kept {
			return nil
		}
		return []string{fmt.Sprintf("Kept the CodeGraph guidance in %s: its markers do not enclose exactly what a release wrote, so your own text could be removed with it. Delete it by hand if you no longer want it.", path)}
	}
	return op
}

// cutCodeGraphGuidance undoes what setup appended, a blank line and the block,
// and leaves every other byte as it was.
func cutCodeGraphGuidance(content string) (string, bool) {
	before, rest, _ := strings.Cut(content, codeGraphGuidanceOpen)
	body, after, closed := strings.Cut(rest, codeGraphGuidanceClose)
	body = strings.ReplaceAll(body, "\r\n", "\n")
	afterLine, ownLine := cutLeadingEOL(after)
	if !closed || (before != "" && !strings.HasSuffix(before, "\n")) || (after != "" && !ownLine) ||
		!strings.HasPrefix(body, "\n") || !strings.HasSuffix(body, "\n") ||
		!communitytool.IsReleasedCodeGraphGuidance(strings.TrimSuffix(body[1:], "\n")) {
		return content, false
	}
	// Without a blank line on the other side, this one separates user text.
	if _, blank := cutLeadingEOL(afterLine); afterLine == "" || blank {
		trimmed := strings.TrimSuffix(strings.TrimSuffix(before, "\n"), "\r")
		if strings.HasSuffix(trimmed, "\n") {
			before = trimmed
		}
	}
	return before + afterLine, true
}

func cutLeadingEOL(s string) (string, bool) {
	if rest, ok := strings.CutPrefix(s, "\r\n"); ok {
		return rest, true
	}
	return strings.CutPrefix(s, "\n")
}

func rewriteJSONFile(path string, jsonPaths ...jsonPath) operation {
	configured := path
	return operation{
		typeID: opRewriteFile,
		path:   path,
		apply: func(path string) (bool, bool, error) {
			raw, err := readManagedFile(path)
			if err != nil {
				if os.IsNotExist(err) {
					return false, false, nil
				}
				return false, false, fmt.Errorf("read json file %q: %w", path, err)
			}
			updated, changed, err := removeJSONPaths(raw, jsonPaths...)
			if err != nil {
				return false, false, fmt.Errorf("clean json file %q: %w", path, err)
			}
			if !changed {
				return false, false, nil
			}
			if jsonIsEmptyObject(updated) {
				return removeEmptied(configured, path)
			}
			// Preserve the file's existing mode: an uninstall rewrite must
			// not widen permissions on a file the user or agent restricted.
			perm := os.FileMode(0o644)
			if info, statErr := os.Lstat(path); statErr == nil {
				perm = info.Mode().Perm()
			}
			_, err = filemerge.WriteFileAtomic(path, updated, perm)
			if err != nil {
				return false, false, err
			}
			return true, false, nil
		},
	}
}

// rewriteClaudeUserConfig removes managed entries from ~/.claude.json. Unlike
// rewriteJSONFile it never deletes the file when the result is empty: the
// registry belongs to Claude Code, so uninstall only ever writes the emptied
// object back with the file's mode preserved.
func rewriteClaudeUserConfig(homeDir string, jsonPaths ...jsonPath) operation {
	path := claude.UserConfigPath(homeDir)
	return operation{
		typeID: opRewriteFile,
		path:   path,
		apply: func(path string) (bool, bool, error) {
			raw, err := readManagedFile(path)
			if err != nil {
				if os.IsNotExist(err) {
					return false, false, nil
				}
				return false, false, fmt.Errorf("read json file %q: %w", path, err)
			}
			updated, changed, err := removeJSONPaths(raw, jsonPaths...)
			if err != nil {
				return false, false, fmt.Errorf("clean json file %q: %w", path, err)
			}
			if !changed {
				return false, false, nil
			}
			perm := os.FileMode(0o600)
			if info, statErr := os.Lstat(path); statErr == nil {
				perm = info.Mode().Perm()
			}
			if _, err := filemerge.WriteFileAtomic(path, updated, perm); err != nil {
				return false, false, err
			}
			return true, false, nil
		},
	}
}

func rewriteSkillRegistryHook(path string, agent model.AgentID) operation {
	configured := path
	return operation{
		typeID: opRewriteFile,
		path:   path,
		apply: func(path string) (bool, bool, error) {
			raw, err := readManagedFile(path)
			if err != nil {
				if os.IsNotExist(err) {
					return false, false, nil
				}
				return false, false, fmt.Errorf("read skill-registry hook config %q: %w", path, err)
			}
			updated, changed, err := removeSkillRegistryHook(raw, agent)
			if err != nil {
				return false, false, fmt.Errorf("clean skill-registry hook %q: %w", path, err)
			}
			if !changed {
				return false, false, nil
			}
			// An emptied object that still holds JSONC comments is user text.
			if jsonIsEmptyObject(updated) && json.Valid(updated) {
				return removeEmptied(configured, path)
			}
			_, err = filemerge.WriteFileAtomic(path, updated, 0o644)
			if err != nil {
				return false, false, err
			}
			return true, false, nil
		},
	}
}

// Only exact installed commands are removed; arbitrary user commands remain intact.
func managedRetainedHookCommand(cmd string) bool {
	return cmd == `gentle-ai skill-registry refresh --quiet --no-gitignore --cwd "${CLAUDE_PROJECT_DIR:-$PWD}" || true` ||
		cmd == `gentle-ai skill-registry refresh --quiet --no-gitignore --cwd "$PWD" || true` ||
		cmd == "gentle-ai review stop-hook --agent "+string(model.AgentClaudeCode) ||
		cmd == "gentle-ai telemetry runtime claude --json" ||
		cmd == "gentle-ai telemetry runtime codex --json"
}

// removeSkillRegistryHook removes the managed hook commands. Strict JSON is
// re-encoded; JSONC keeps every byte outside the hooks value and refuses,
// rather than normalizes, hooks spelled with escapes or holding comments.
func removeSkillRegistryHook(raw []byte, agent model.AgentID) ([]byte, bool, error) {
	strict := json.Valid(raw)
	root := map[string]any{}
	if strict {
		if err := json.Unmarshal(raw, &root); err != nil {
			return nil, false, err
		}
	} else {
		decoded, err := filemerge.UnmarshalJSONObject(raw)
		if err != nil {
			return nil, false, err
		}
		root = decoded
	}
	hooksMap, ok := root["hooks"].(map[string]any)
	if !ok {
		return raw, false, nil
	}
	events := make([]string, 0, len(hooksMap))
	for event := range hooksMap {
		events = append(events, event)
	}
	changed := false
	retainedEvents := []string{"UserPromptSubmit", "SessionStart", "Stop", "SubagentStop", "PreToolUse", "PostToolUse", "SessionEnd"}
	claude := agent == model.AgentClaudeCode
	for _, hookKey := range events {
		retained := slices.Contains(retainedEvents, hookKey)
		if !retained && !claude {
			continue
		}
		entries, ok := hooksMap[hookKey].([]any)
		if !ok || (claude && len(entries) == 0) {
			continue
		}
		keptEntries := make([]any, 0, len(entries))
		for _, entry := range entries {
			entryMap, ok := entry.(map[string]any)
			if !ok {
				keptEntries = append(keptEntries, entry)
				continue
			}
			hooks, ok := entryMap["hooks"].([]any)
			if !ok || (claude && len(hooks) == 0) {
				keptEntries = append(keptEntries, entry)
				continue
			}
			keptHooks := make([]any, 0, len(hooks))
			for _, hook := range hooks {
				hookMap, ok := hook.(map[string]any)
				cmd, _ := hookMap["command"].(string)
				ownedClaude := claude && (agenthooks.OwnsMomentumEntry(agent, hookKey, hookMap, entryMap) ||
					agenthooks.OwnsClaudeODDEntry(hookKey, hookMap, entryMap))
				if ok && ((retained && managedRetainedHookCommand(cmd)) || ownedClaude) {
					changed = true
					continue
				}
				keptHooks = append(keptHooks, hook)
			}
			if len(keptHooks) == 0 {
				changed = true
				continue
			}
			entryMap["hooks"] = keptHooks
			keptEntries = append(keptEntries, entryMap)
		}
		if len(keptEntries) == 0 {
			delete(hooksMap, hookKey)
		} else {
			hooksMap[hookKey] = keptEntries
		}
	}
	if !changed {
		return raw, false, nil
	}
	if !strict && len(hooksMap) == 0 {
		updated, kept, err := filemerge.RemoveJSONCMembers(raw, []string{"hooks"}, events, true)
		if err != nil {
			return nil, false, err
		}
		if len(kept) > 0 {
			return nil, false, fmt.Errorf("refuse to remove hooks %v spelled with escapes or holding comments; remove the Gentle AI hooks yourself", kept)
		}
		return updated, true, nil
	}
	if !strict {
		overlay, err := json.Marshal(map[string]any{"hooks": map[string]any{"__replace__": hooksMap}})
		if err != nil {
			return nil, false, err
		}
		updated, err := filemerge.MergeOpenCodeJSONCObjects(raw, overlay)
		if err != nil {
			return nil, false, err
		}
		return updated, true, nil
	}
	if len(hooksMap) == 0 {
		delete(root, "hooks")
	}
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return nil, false, err
	}
	return append(out, '\n'), true, nil
}

func rewriteTOMLFile(path string, mutate func(content string) (string, bool)) operation {
	configured := path
	return operation{
		typeID: opRewriteFile,
		path:   path,
		apply: func(path string) (bool, bool, error) {
			content, err := readFileOrEmpty(path)
			if err != nil {
				return false, false, err
			}
			eol := detectEOL(content)
			updated, changed := mutate(content)
			if !changed {
				return false, false, nil
			}
			updated = restoreEOL(updated, eol)
			if strings.TrimSpace(updated) == "" {
				return removeEmptied(configured, path)
			}
			_, err = filemerge.WriteFileAtomic(path, []byte(updated), 0o644)
			if err != nil {
				return false, false, err
			}
			return true, false, nil
		},
	}
}

// retainedOpenCodePluginOperations is an agent-removal boundary, independent of
// legacy SDD and skills. Plugin bytes no Gentle AI release shipped are never
// removed, and neither is a plugins path that is not a real directory: Install
// refuses a symlinked plugins directory as user-owned, so uninstall neither
// removes the link nor deletes through it.
func retainedOpenCodePluginOperations(adapter agents.Adapter, homeDir string) []operation {
	ops := make([]operation, 0)
	for _, path := range opencoderuntimeplugins.PluginPaths(homeDir, adapter) {
		ops = append(ops, removeReleasedOpenCodePlugin(path))
	}
	dirOp := removeDirIfEmpty(filepath.Join(adapter.GlobalConfigDir(homeDir), "plugins"))
	removeEmpty := dirOp.apply
	dirOp.apply = func(path string) (bool, bool, error) {
		if real, err := isRealDirectory(path); !real || err != nil {
			return false, false, err
		}
		return removeEmpty(path)
	}
	ops = append(ops, dirOp)
	// The model-variants cache is shared by the OpenCode family; only an
	// OpenCode removal clears it, as before Kilocode plugins were removed.
	if adapter.Agent() == model.AgentOpenCode {
		for _, path := range modelVariantsCachePaths(filepath.Join(homeDir, ".gentle-ai", "cache")) {
			ops = append(ops, removeFile(path))
		}
	}
	// Attribute every operation to the agent being removed, so a failure keeps
	// that agent's uninstall incomplete and names it in the rerun hint.
	for i := range ops {
		ops[i].agents = []model.AgentID{adapter.Agent()}
	}
	return ops
}

// isRealDirectory reports whether path is a directory and not a symlink to one.
func isRealDirectory(path string) (bool, error) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return info.IsDir(), nil
}

func removeReleasedOpenCodePlugin(path string) operation {
	return operation{typeID: opRemoveFile, path: path, agents: []model.AgentID{model.AgentOpenCode}, apply: func(path string) (bool, bool, error) {
		if real, err := isRealDirectory(filepath.Dir(path)); !real || err != nil {
			return false, false, err
		}
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			return false, false, nil
		}
		if err != nil {
			return false, false, err
		}
		if !info.Mode().IsRegular() {
			return false, false, nil
		}
		installed, err := os.ReadFile(path)
		if err != nil {
			return false, false, err
		}
		if !opencoderuntimeplugins.ReleasedPlugin(filepath.Base(path), installed) {
			return false, false, nil
		}
		if err := os.Remove(path); err != nil {
			return false, false, err
		}
		return true, true, nil
	}}
}

func modelVariantsCachePaths(cacheDir string) []string {
	paths := []string{
		filepath.Join(cacheDir, "model-variants.json"),
		filepath.Join(cacheDir, "model-variants.json.tmp"),
	}
	matches, err := filepath.Glob(filepath.Join(cacheDir, "model-variants.json.*.tmp"))
	if err != nil {
		return paths
	}
	for _, path := range matches {
		if !isModelVariantsRandomTempName(filepath.Base(path)) {
			continue
		}
		info, err := os.Stat(path)
		if err != nil || info.IsDir() {
			continue
		}
		paths = append(paths, path)
	}
	return paths
}

func isModelVariantsRandomTempName(name string) bool {
	const prefix = "model-variants.json."
	const suffix = ".tmp"
	if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, suffix) {
		return false
	}
	token := strings.TrimSuffix(strings.TrimPrefix(name, prefix), suffix)
	if len(token) != 6 {
		return false
	}
	for _, char := range token {
		if !((char >= '0' && char <= '9') || (char >= 'a' && char <= 'f')) {
			return false
		}
	}
	return true
}

func removeManagedContext7File(path string) operation {
	return operation{
		typeID: opRemoveFile,
		path:   path,
		apply: func(path string) (bool, bool, error) {
			content, err := os.ReadFile(path)
			if err != nil {
				if os.IsNotExist(err) {
					return false, false, nil
				}
				return false, false, err
			}
			if !isManagedContext7ServerJSON(content) {
				return false, false, nil
			}
			if err := removeFileIfExists(path); err != nil {
				return false, false, err
			}
			return true, true, nil
		},
	}
}

// guardManagedContext7Entry runs op only when the context7 entry under
// mcpServers matches the managed shape, so a project file uninstall never
// deletes a context7 server the user authored by hand. A missing, unparsable,
// or unmanaged entry leaves the file untouched (issue #2213).
func guardManagedContext7Entry(op operation) operation {
	apply := op.apply
	op.apply = func(path string) (bool, bool, error) {
		raw, err := readManagedFile(path)
		if err != nil {
			if os.IsNotExist(err) {
				return false, false, nil
			}
			return false, false, err
		}
		root, err := unmarshalJSONObject(raw)
		if err != nil {
			return false, false, nil
		}
		servers, ok := root["mcpServers"].(map[string]any)
		if !ok {
			return false, false, nil
		}
		entry, ok := servers["context7"]
		if !ok {
			return false, false, nil
		}
		encoded, err := json.Marshal(entry)
		if err != nil || !isManagedContext7ServerJSON(encoded) {
			return false, false, nil
		}
		return apply(path)
	}
	return op
}

func removeManagedAntigravityPluginAsset(path string, remove func(string) (bool, error)) operation {
	return operation{
		typeID: opRemoveFile,
		path:   path,
		apply: func(path string) (bool, bool, error) {
			removed, err := remove(path)
			return removed, removed, err
		},
	}
}

func removeManagedEngramFile(path string) operation {
	return operation{
		typeID: opRemoveFile,
		path:   path,
		apply: func(path string) (bool, bool, error) {
			removed, err := engram.RemoveManagedLegacyClaudeConfig(path)
			return removed, removed, err
		},
	}
}

func isManagedContext7ServerJSON(content []byte) bool {
	var root map[string]any
	if err := json.Unmarshal(content, &root); err != nil {
		return false
	}
	if command, _ := root["command"].(string); command != "npx" {
		return false
	}
	rawArgs, ok := root["args"].([]any)
	if !ok || len(rawArgs) != 4 {
		return false
	}
	args := make([]string, 0, len(rawArgs))
	for _, raw := range rawArgs {
		arg, ok := raw.(string)
		if !ok {
			return false
		}
		args = append(args, arg)
	}
	return args[0] == "-y" &&
		strings.HasPrefix(args[1], "--package=@upstash/context7-mcp@") &&
		args[2] == "--" &&
		args[3] == "context7-mcp"
}

func removeFile(path string) operation {
	return operation{
		typeID: opRemoveFile,
		path:   path,
		apply: func(path string) (bool, bool, error) {
			_, statErr := os.Stat(path)
			if statErr != nil {
				if os.IsNotExist(statErr) {
					return false, false, nil
				}
				return false, false, statErr
			}
			if err := removeFileIfExists(path); err != nil {
				return false, false, err
			}
			return true, true, nil
		},
	}
}

// removeRegularFile removes path only when it is a regular file, leaving
// symlinks, directories, and other non-regular entries untouched.
func removeRegularFile(path string) operation {
	return operation{
		typeID: opRemoveFile,
		path:   path,
		apply: func(path string) (bool, bool, error) {
			info, err := os.Lstat(path)
			if os.IsNotExist(err) {
				return false, false, nil
			}
			if err != nil {
				return false, false, err
			}
			if !info.Mode().IsRegular() {
				return false, false, nil
			}
			if err := removeFileIfExists(path); err != nil {
				return false, false, err
			}
			return true, true, nil
		},
	}
}

func removeTree(path string) operation {
	return operation{
		typeID: opRemoveTree,
		path:   path,
		apply: func(path string) (bool, bool, error) {
			if _, err := os.Stat(path); err != nil {
				if os.IsNotExist(err) {
					return false, false, nil
				}
				return false, false, err
			}
			if err := os.RemoveAll(path); err != nil {
				return false, false, fmt.Errorf("remove directory tree %q: %w", path, err)
			}
			return true, true, nil
		},
	}
}

// keepUserSkill changes nothing and tells the user which skill stayed.
func keepUserSkill(dir string) operation {
	return operation{
		typeID: opRemoveTree,
		path:   dir,
		apply:  func(string) (bool, bool, error) { return false, false, nil },
		notes: func() []string {
			return []string{fmt.Sprintf("Skill %q at %s was kept: gentle-ai cannot verify it installed these files. Remove the directory yourself if you no longer need it.", filepath.Base(dir), dir)}
		},
	}
}

// pruneSkillDir removes the directories left empty once files are gone,
// deepest first. As one operation it reports a skill directory that still
// holds user files once, not once per level.
func pruneSkillDir(skillPath string, files []string) operation {
	var nested, removed []string
	for _, file := range files {
		for dir := filepath.Dir(file); dir != skillPath; dir = filepath.Dir(dir) {
			nested = append(nested, dir)
		}
	}
	slices.Sort(nested)
	nested = slices.Compact(nested)
	slices.Reverse(nested)

	op := removeDirIfEmpty(skillPath)
	prune := op.apply
	op.apply = func(path string) (bool, bool, error) {
		for _, dir := range nested {
			real, err := isRealPathBelow(path, dir)
			if err != nil {
				return false, false, err
			}
			if !real {
				continue
			}
			ok, _, err := prune(dir)
			if err != nil {
				return false, false, err
			}
			if ok {
				removed = append(removed, dir)
			}
		}
		return prune(path)
	}
	op.report = func(result *Result) { result.RemovedDirectories = append(result.RemovedDirectories, removed...) }
	return op
}

func removeDirIfEmpty(path string) operation {
	return operation{
		typeID: opRemoveIfEmpty,
		path:   path,
		apply: func(path string) (bool, bool, error) {
			if path == "" {
				return false, false, nil
			}
			removed, err := removeDirIfEmptyRecursive(path)
			return removed, removed, err
		},
	}
}

func removeDirIfEmptyRecursive(path string) (bool, error) {
	entries, err := os.ReadDir(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	if len(entries) != 0 {
		return false, nil
	}
	if err := os.Remove(path); err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, fmt.Errorf("remove empty directory %q: %w", path, err)
	}
	return true, nil
}

func readFileOrEmpty(path string) (string, error) {
	data, err := readManagedFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", fmt.Errorf("read file %q: %w", path, err)
	}
	return string(data), nil
}

func removeFileIfExists(path string) error {
	err := os.Remove(path)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove file %q: %w", path, err)
	}
	return nil
}

func expandBackupTarget(path string) ([]string, error) {
	if path == "" {
		return nil, nil
	}
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return []string{path}, nil
		}
		return nil, err
	}
	if !info.IsDir() {
		return []string{path}, nil
	}

	files := make([]string, 0)
	err = filepath.WalkDir(path, func(current string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		files = append(files, current)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		// Directory exists but contains no files; return no backup targets.
		// The snapshotter expects file paths, not empty directories.
		return []string{}, nil
	}
	return files, nil
}

func operationKey(op operation) string {
	return fmt.Sprintf("%d:%s", op.typeID, op.path)
}

// mergeRewriteOps composes two rewrite operations on the same file path.
// Both apply functions run sequentially: 'a' writes first, then 'b' reads
// the updated file from disk and applies its own mutation. This works because
// rewriteMarkdownFile and rewriteJSONFile always read fresh from disk.
func mergeRewriteOps(a, b operation) operation {
	return operation{
		typeID:    opRewriteFile,
		path:      a.path,
		linkRoot:  a.linkRoot,
		keepLinks: a.keepLinks || b.keepLinks,
		agents:    appendUniqueAgents(slices.Clone(a.agents), b.agents...),
		apply: func(path string) (bool, bool, error) {
			changed1, removed1, err1 := a.apply(path)
			if err1 != nil {
				return changed1, removed1, err1
			}
			// If the first op removed the file entirely, the second op
			// has nothing left to rewrite.
			if removed1 {
				return changed1, removed1, nil
			}
			changed2, removed2, err2 := b.apply(path)
			return changed1 || changed2, removed2, err2
		},
		notes: func() []string {
			var notes []string
			for _, op := range []operation{a, b} {
				if op.notes != nil {
					notes = append(notes, op.notes()...)
				}
			}
			return notes
		},
	}
}

func compareOperations(a, b operation) int {
	if a.typeID != b.typeID {
		return int(a.typeID) - int(b.typeID)
	}
	if a.typeID == opRemoveIfEmpty {
		// Deepest path first: a child directory such as skills/_shared must be
		// evaluated before its parent, or the parent is still non-empty when
		// checked and survives an uninstall that emptied it.
		return strings.Compare(b.path, a.path)
	}
	return strings.Compare(a.path, b.path)
}

func removesAllAgentComponents(componentIDs []model.ComponentID) bool {
	if len(componentIDs) == 0 {
		return true
	}
	for _, componentID := range fullAgentRemovalComponents {
		if !slices.Contains(componentIDs, componentID) {
			return false
		}
	}
	return true
}

func globalBackupTargets(homeDir string) []string {
	return []string{
		gga.ConfigPath(homeDir),
		gga.AgentsTemplatePath(homeDir),
	}
}

// One transactional removal of the pair, projected as two file results for the
// existing uninstall reporter. Validation happens at execution, not plan time.
func removeOwnedTelemetryRuntime(configDir string) []operation {
	var attempted bool
	var removed []string
	var err error
	var operations []operation
	for _, path := range telemetryruntime.ManagedPaths(configDir) {
		operations = append(operations, operation{
			typeID: opRemoveFile, path: path, agents: []model.AgentID{model.AgentOpenCode},
			apply: func(path string) (bool, bool, error) {
				if !attempted {
					attempted = true
					removed, err = telemetryruntime.RemoveManaged(configDir)
				}
				changed := slices.Contains(removed, path)
				return changed, changed, err
			},
		})
	}
	return operations
}

func removeOwnedOpenCodeLauncher(path string) operation {
	return operation{
		typeID: opRemoveFile,
		path:   path,
		agents: []model.AgentID{model.AgentOpenCode},
		apply: func(path string) (bool, bool, error) {
			result, err := opencodeactivation.RemoveManagedLauncher(path)
			if err != nil || !result.Removed() {
				return false, false, err
			}
			return true, true, nil
		},
	}
}

func removeOwnedOpenCodeProfileBlock(path string) operation {
	return operation{
		typeID: opRewriteFile,
		path:   path,
		agents: []model.AgentID{model.AgentOpenCode},
		apply: func(path string) (bool, bool, error) {
			changed, err := opencodeactivation.RemoveManagedProfileBlock(path)
			return changed, false, err
		},
	}
}

func stateAgentsToRemove(agentIDs []model.AgentID, componentIDs []model.ComponentID) []model.AgentID {
	selected := make(map[model.ComponentID]struct{}, len(componentIDs))
	for _, componentID := range componentIDs {
		selected[componentID] = struct{}{}
	}
	for _, required := range fullAgentRemovalComponents {
		if required == model.ComponentSDD {
			continue
		}
		if _, ok := selected[required]; !ok {
			return nil
		}
	}
	return slices.Clone(agentIDs)
}

func updateStateAfterUninstall(homeDir string, toRemove []model.AgentID) ([]model.AgentID, error) {
	if len(toRemove) == 0 {
		return nil, nil
	}

	// removed must be declared outside the closure so it survives the lock;
	// it is only assigned once the corresponding write has succeeded.
	var removed []model.AgentID
	err := statecoord.WithLock(homeDir, func() error {
		// Re-read the latest state inside the lock so a concurrent writer's
		// change is not clobbered by a stale snapshot taken before the lock.
		current, err := state.Read(homeDir)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return fmt.Errorf("read install state: %w", err)
		}

		removeSet := make(map[string]struct{}, len(toRemove))
		for _, agentID := range toRemove {
			removeSet[string(agentID)] = struct{}{}
		}

		kept := make([]string, 0, len(current.InstalledAgents))
		removedHere := make([]model.AgentID, 0, len(toRemove))
		for _, installed := range current.InstalledAgents {
			if _, ok := removeSet[installed]; ok {
				removedHere = append(removedHere, model.AgentID(installed))
				continue
			}
			kept = append(kept, installed)
		}
		if len(removedHere) == 0 {
			return nil
		}

		updated := current
		updated.InstalledAgents = kept
		if slices.Contains(toRemove, model.AgentOpenCode) {
			updated.BackgroundIntent = ""
		}
		if err := state.Write(homeDir, updated); err != nil {
			return fmt.Errorf("write install state: %w", err)
		}
		removed = removedHere
		return nil
	})
	if err != nil {
		return nil, err
	}
	return removed, nil
}
