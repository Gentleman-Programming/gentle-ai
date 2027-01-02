package agentguidance

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/gentleman-programming/gentle-ai/v5/internal/agents"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/filemerge"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/opencodedefault"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
	"github.com/gentleman-programming/gentle-ai/v5/internal/system"
)

// RoutingSectionID is the managed marker section that owns routing guidance.
// It is deliberately independent of the SDD sections so that installing or
// removing optional SDD assets can never add or drop routing guidance.
const RoutingSectionID = "agent-routing"

// routingModuleFile is the include module written for adapters whose system
// prompt is a Jinja router. It is derived from the section ID so the template
// include and the managed marker can never drift apart.
const routingModuleFile = RoutingSectionID + ".md"

// ErrInvalidTarget rejects an unusable installation root before any write, so
// a caller that lost its resolved home directory fails loudly instead of
// writing guidance into an unexpected location.
var ErrInvalidTarget = errors.New("invalid routing guidance target directory")

// ErrUnreadableSettings fails closed when an adapter's settings document cannot
// be decoded. Routing guidance is worth less than a user's configuration, so a
// document we cannot understand is never rewritten from an empty base.
var ErrUnreadableSettings = errors.New("unreadable agent settings document")

// ErrUnloadableGuidance fails closed when guidance would be written to a place
// the agent does not actually load. Silently installing unread guidance is the
// exact failure this component exists to prevent.
var ErrUnloadableGuidance = errors.New("routing guidance target is not loaded by the agent")

// Result mirrors the shape returned by the SDD injector so both installers can
// be aggregated by the same caller.
type Result struct {
	Changed bool
	Files   []string
}

// templateBootstrapper is the optional adapter capability that restores a Jinja
// router template from its embedded asset. Adapters that rewrite their entry
// template on every install must expose it, because guidance can only survive
// outside that template.
type templateBootstrapper interface {
	BootstrapTemplate(homeDir string) error
}

// RoutingOptions supplies a caller-resolved settings path for adapters whose
// guidance is delivered through a managed orchestrator definition. The adapter
// retains its normal targetDir-derived path when SettingsPath is empty.
//
// ReviewContract renders the native review execution contract embedded in the
// orchestrator of a receipt-driven development runtime. It takes precedence
// over the package-level fallback (SetReviewContractSource); installers must
// always set it.
type RoutingOptions struct {
	// OrchestratorCapability selects only generic instruction text. "small"
	// explicitly opts into the small variant; empty or unknown uses capable.
	// Runtime-specific assets ignore this hint. It does not configure models.
	OrchestratorCapability      string
	SettingsPath                string
	ReviewContract              ReviewContractSource
	CodexPhaseModelAssignments  map[string]string
	CodexModelAssignments       map[string]model.CodexEffort
	CodexCarrilModelAssignments map[string]string
	ClaudeModelAssignments      map[string]model.ClaudeModelAlias
	ClaudePhaseAssignments      map[string]model.ClaudePhaseAssignment
	// ClaudeGlobalModules opts the user-global Claude install into a core
	// CLAUDE.md plus on-demand modules under its config directory. Only a
	// caller installing the global scope may set it; every other agent and
	// the default keep the monolithic delivery.
	ClaudeGlobalModules bool
	// CodexGlobalModules selects a user-global AGENTS.md core plus on-demand
	// modules. CLI install and sync enable it by default only for global Codex;
	// workspace Codex guidance remains monolithic.
	CodexGlobalModules bool
	// OpenCodeReviewSkill moves the review lifecycle to a native OpenCode skill
	// when the settings document is the user-global one. Only a caller
	// installing the global scope may set it.
	OpenCodeReviewSkill bool
}

// InjectRoutingWithOptions installs the organic routing guidance for one
// supported agent under targetDir, which is the installation root the adapter
// resolves its configuration paths from, using a caller-resolved settings path
// when the adapter's effective configuration authority differs from its
// ordinary targetDir-derived path.
//
// Delivery is strategy-aware: writing one markdown file for every adapter would
// land the guidance in a scope the agent never loads, or inside a template its
// own installer rewrites from an embedded asset on the next sync.
//
// Every non-Pi runtime also receives its orchestrator instructions as a second
// managed section placed ahead of routing (see RenderOrchestrator); a v3.7.0
// sdd-orchestrator block is converted in place so exactly one remains.
//
// Only the marked sections are owned by Gentle AI: everything a user wrote
// around them is preserved verbatim, and a second identical injection is a no-op.
func InjectRoutingWithOptions(targetDir string, agent model.AgentID, options RoutingOptions) (Result, error) {
	// Conductor is detection/catalog-only: its workspaces inherit Claude Code
	// configuration, so there is no standalone guidance target to write. Skip
	// it cleanly instead of failing closed like an unknown delivery (see
	// isCatalogOnlyGuidanceTarget).
	if isCatalogOnlyGuidanceTarget(agent) {
		return Result{}, nil
	}

	// Render before resolving the delivery so an unsupported agent is rejected
	// without having touched the filesystem.
	rendered, err := RenderRouting(agent)
	if err != nil {
		return Result{}, err
	}
	if agent == model.AgentCodex {
		if err := system.ValidateCodexHome(targetDir); err != nil {
			return Result{}, err
		}
		rendered += "\n\n### Codex ODD worker assignments\n\nUse the exact model and reasoning_effort for the selected worker class when calling `spawn_agent`; set `fork_turns: \"none\"` for overrides. These assignments apply to ODD delegation, not native RDD review.\n\n" +
			model.RenderCodexODDAssignments(options.CodexPhaseModelAssignments, options.CodexModelAssignments, options.CodexCarrilModelAssignments)
	}
	if agent == model.AgentClaudeCode {
		rendered += "\n\n### Claude ODD worker assignments\n\nUse the selected role’s values as native Agent `model` and `effort` for ODD, not RDD. Omit `effort` for `default` or when Agent lacks it (requires Claude Code 2.1.292+). General delegation fills only unassigned roles.\n\n" +
			model.RenderClaudeODDAssignments(options.ClaudeModelAssignments, options.ClaudePhaseAssignments)
	}

	delivery, err := resolveRoutingDelivery(targetDir, agent, options)
	if err != nil {
		return Result{}, err
	}

	// Keep the boundary in the unconditional guidance carrier, independent of
	// persona and SDD selection. Nesting inside the owned routing section also
	// preserves it when other component writers retain that section.
	rendered = InjectRemoteAuthorization(rendered)

	// The orchestrator travels with routing into the same always-loaded scope
	// and the same write, so the two can never land in different files or be
	// half-applied. Pi is the only runtime without one: Gentle Shell owns it.
	// With Claude global modules that scope receives the core, which keeps
	// every critical policy, and the modules it points at.
	var orchestrator string
	var modules []orchestratorModule
	var skillWrite filemerge.WriteResult
	switch {
	case delivery.kind == deliveryOrchestratorModules:
		// Pointers name the absolute directory of the planned module paths.
		bundle, err := buildOrchestratorModules(agent, options.ReviewContract, filepath.Dir(delivery.paths[1]))
		if err != nil {
			return Result{}, err
		}
		orchestrator, modules = bundle.core, bundle.modules
	case delivery.kind == deliveryOrchestratorPrompt && len(delivery.paths) > 1:
		core, skill, err := buildOpenCodeReviewSkill(options.ReviewContract)
		if err != nil {
			return Result{}, err
		}
		// The skill first: a prompt must never point at one that is not there.
		skillWrite, err = filemerge.WriteFileAtomic(delivery.paths[1], []byte(skill), 0o644)
		if err == nil {
			orchestrator = core
			break
		}
		delivery.paths, delivery.modulesBlocked = delivery.paths[:1], err
		fallthrough
	case agent != model.AgentPi:
		orchestrator, err = RenderOrchestratorWithSource(agent, options.ReviewContract, options.OrchestratorCapability)
		if err != nil {
			return Result{}, err
		}
	}
	merge := func(existing string) string {
		if orchestrator != "" {
			existing = injectOrchestratorSection(existing, orchestrator)
		}
		// Releases before the boundary moved into the routing carrier wrote this
		// section at the top level of the same file. Clear it before the routing
		// write so one file never carries both copies (issue #6479): `rendered`
		// carries the current copy nested in the routing section.
		existing = filemerge.InjectMarkdownSection(existing, RemoteAuthorizationSectionID, "")
		return filemerge.InjectMarkdownSection(existing, RoutingSectionID, rendered)
	}

	switch delivery.kind {
	case deliveryOrchestratorPrompt:
		if delivery.modulesBlocked != nil {
			log.Printf("OpenCode review skill not installed, keeping the full review contract in %s: %v", delivery.paths[0], delivery.modulesBlocked)
		}
		result, err := injectOrchestratorPrompt(delivery, agent, merge)
		result.Changed = result.Changed || skillWrite.Changed
		return result, err
	case deliveryJinjaModule:
		return injectJinjaModule(targetDir, delivery, agent, merge)
	case deliveryOrchestratorModules:
		result, err := commitOrchestratorCoreAt(targetDir, filepath.Dir(delivery.paths[0]), delivery.paths[0], merge, modules)
		if err == nil || result.Changed || !keepsFullTextWithoutModules(targetDir, agent) {
			return result, err
		}
		// What only the attempt can show: a user file with other bytes at a
		// module path, or a directory that cannot be written.
		delivery.modulesBlocked = err
		orchestrator, err = RenderOrchestratorWithSource(agent, options.ReviewContract, options.OrchestratorCapability) // read by merge
		if err != nil {
			return Result{}, err
		}
	}
	if delivery.modulesBlocked != nil {
		log.Printf("orchestrator modules not installed, keeping the full orchestrator in %s: %v", delivery.paths[0], delivery.modulesBlocked)
	}
	return injectPromptSection(targetDir, delivery, merge)
}

// keepsFullTextWithoutModules reports whether agent keeps the full orchestrator
// when its modules cannot be installed: Claude homes that never had them used
// to install fine. With a module ledger it fails closed, as Codex does.
func keepsFullTextWithoutModules(targetDir string, agent model.AgentID) bool {
	if agent != model.AgentClaudeCode {
		return false
	}
	_, _, installed, err := globalModuleLedger(targetDir, agent)
	return err == nil && !installed
}

// RoutingPathsWithOptions reports the exact filesystem paths
// InjectRoutingWithOptions would write for one supported agent under
// targetDir, including any caller-resolved effective settings path, without
// creating or touching anything.
//
// Install and sync must snapshot every file they are about to rewrite. Routing
// guidance is delivered outside the component loop, so a selection whose
// components do not happen to cover the same file would otherwise be rewritten
// without a backup and could never be rolled back. Both answers come from the
// same delivery resolution, so the backup contract cannot drift away from what
// the injector actually writes.
func RoutingPathsWithOptions(targetDir string, agent model.AgentID, options RoutingOptions) ([]string, error) {
	if isCatalogOnlyGuidanceTarget(agent) {
		// Same catalog-only skip as InjectRoutingWithOptions: no guidance
		// target exists, so the backup snapshot must declare no path.
		return nil, nil
	}

	delivery, err := resolveRoutingDelivery(targetDir, agent, options)
	if err != nil {
		return nil, err
	}
	return delivery.paths, nil
}

// isCatalogOnlyGuidanceTarget reports whether an agent is detection and
// catalog only, with no standalone guidance target for install/sync to write.
// Conductor inherits Claude Code configuration for the workspaces it manages,
// and its capability manifest claims no managed system prompt; the skip must
// track that canonical contract (guarded by
// TestConductorIsTheOnlyCatalogOnlyGuidanceTarget).
func isCatalogOnlyGuidanceTarget(agent model.AgentID) bool {
	return agent == model.AgentConductor
}

// routingDeliveryKind names the three scopes an agent actually loads guidance
// from. Writing one markdown file for every adapter would land the guidance
// where the agent never reads it, or inside a template its own installer
// rewrites on the next sync.
type routingDeliveryKind int

const (
	deliveryPromptSection routingDeliveryKind = iota
	deliveryJinjaModule
	// deliveryOrchestratorPrompt paths are the settings document and, when its
	// prompt points at it, the OpenCode review skill.
	deliveryOrchestratorPrompt
	// deliveryOrchestratorModules is a user-global core plus modules; its paths
	// are the core, every known module name and the ledger.
	deliveryOrchestratorModules
)

// routingDelivery is the single resolution of how and where guidance reaches
// one agent. It is intentionally pure so the path reporter and the injector can
// share it without the reporter gaining write side effects.
type routingDelivery struct {
	kind    routingDeliveryKind
	adapter agents.Adapter
	// bootstrapper is set only for deliveryJinjaModule, where the router
	// template must be restored before the module is worth writing.
	bootstrapper templateBootstrapper
	paths        []string
	// modulesBlocked is why requested modules are not delivered.
	modulesBlocked error
}

// resolveRoutingDelivery selects the delivery strategy and its target paths.
//
// It fails closed on anything that would make the guidance unreachable, because
// an unreachable target is exactly the failure this component exists to
// prevent — and reporting a path the injector cannot write is the same defect
// seen from the backup side.
func resolveRoutingDelivery(targetDir string, agent model.AgentID, options RoutingOptions) (routingDelivery, error) {
	if strings.TrimSpace(targetDir) == "" {
		return routingDelivery{}, fmt.Errorf("%w: %q", ErrInvalidTarget, targetDir)
	}

	adapter, err := agents.NewAdapter(agent)
	if err != nil {
		return routingDelivery{}, fmt.Errorf("resolve routing guidance adapter for %q: %w", agent, err)
	}

	switch {
	case DeliversThroughOrchestratorPrompt(agent):
		settingsPath := options.SettingsPath
		if strings.TrimSpace(settingsPath) == "" {
			settingsPath = adapter.SettingsPath(targetDir)
		}
		if strings.TrimSpace(settingsPath) == "" {
			return routingDelivery{}, fmt.Errorf("%w: adapter %q exposes no settings path", ErrInvalidTarget, agent)
		}
		delivery := routingDelivery{kind: deliveryOrchestratorPrompt, adapter: adapter, paths: []string{settingsPath}}
		// Any other settings document keeps the full text: a project's can reach
		// people who do not have the skill.
		if agent == model.AgentOpenCode && options.OpenCodeReviewSkill && filepath.Dir(settingsPath) == adapter.GlobalConfigDir(targetDir) {
			skillPath, err := OpenCodeReviewSkillPath(targetDir)
			if err == nil {
				delivery.paths = append(delivery.paths, skillPath)
			}
			delivery.modulesBlocked = err
		}
		return delivery, nil

	case adapter.SystemPromptStrategy() == model.StrategyJinjaModules:
		bootstrapper, ok := adapter.(templateBootstrapper)
		if !ok {
			return routingDelivery{}, fmt.Errorf("%w: adapter %q renders Jinja modules but cannot bootstrap its router template", ErrUnloadableGuidance, agent)
		}
		configDir := adapter.GlobalConfigDir(targetDir)
		if strings.TrimSpace(configDir) == "" {
			return routingDelivery{}, fmt.Errorf("%w: adapter %q exposes no global config dir", ErrInvalidTarget, agent)
		}
		return routingDelivery{
			kind:         deliveryJinjaModule,
			adapter:      adapter,
			bootstrapper: bootstrapper,
			paths:        []string{filepath.Join(configDir, routingModuleFile), adapter.SystemPromptFile(targetDir)},
		}, nil

	case (agent == model.AgentClaudeCode && options.ClaudeGlobalModules) ||
		(agent == model.AgentCodex && options.CodexGlobalModules):
		configDir := adapter.GlobalConfigDir(targetDir)
		if !filepath.IsAbs(configDir) {
			return routingDelivery{}, fmt.Errorf("%w: %s global modules need an absolute config dir, got %q", ErrInvalidTarget, agent, configDir)
		}
		corePath := adapter.SystemPromptFile(targetDir)
		if !filepath.IsAbs(corePath) || filepath.Dir(corePath) != configDir {
			return routingDelivery{}, fmt.Errorf("%w: %s global module core %q is outside config dir %q", ErrInvalidTarget, agent, corePath, configDir)
		}
		paths := orchestratorCorePathsFor(configDir, filepath.Base(corePath))
		// The core must be able to name the module directory, and install and
		// sync read these paths for their snapshot first. The removal plan
		// writes nothing and rejects any path they cannot read. Every module and
		// the ledger go into moduleDir, which the atomic writer would leave 0755.
		if moduleDir := filepath.Dir(paths[1]); keepsFullTextWithoutModules(targetDir, agent) {
			err := validateOrchestratorModuleDir(moduleDir)
			if err == nil {
				_, err = prepareOrchestratorModuleRemoval(configDir)
			}
			if info, statErr := os.Stat(moduleDir); err == nil && statErr == nil && info.Mode().Perm()&0o200 == 0 {
				err = fmt.Errorf("orchestrator module directory %s is read-only", moduleDir)
			}
			if err != nil {
				return routingDelivery{kind: deliveryPromptSection, adapter: adapter, paths: []string{corePath}, modulesBlocked: err}, nil
			}
		}
		return routingDelivery{kind: deliveryOrchestratorModules, adapter: adapter, paths: paths}, nil

	default:
		promptPath := adapter.SystemPromptFile(targetDir)
		if strings.TrimSpace(promptPath) == "" {
			return routingDelivery{}, fmt.Errorf("%w: adapter %q exposes no system prompt file", ErrInvalidTarget, agent)
		}
		return routingDelivery{kind: deliveryPromptSection, adapter: adapter, paths: []string{promptPath}}, nil
	}
}

// DeliversThroughOrchestratorPrompt reports whether an agent reads its
// always-on instructions from the managed orchestrator agent definition inside
// its settings document rather than from a global prompt file. For these
// adapters the global prompt file is a separate, non-always-loaded scope, so
// guidance placed there would simply never reach the model. It is exported so
// installers can resolve the delivery root for these agents without keeping a
// second copy of the agent list that could drift from this dispatch.
func DeliversThroughOrchestratorPrompt(agent model.AgentID) bool {
	return agent == model.AgentOpenCode || agent == model.AgentKilocode
}

// guidanceMerge folds every managed guidance section into existing content.
type guidanceMerge func(existing string) string

// injectPromptSection is the default delivery: managed marker sections inside
// the adapter's own system prompt file.
func injectPromptSection(targetDir string, delivery routingDelivery, merge guidanceMerge) (Result, error) {
	promptPath := delivery.paths[0]

	target, err := filemerge.ResolveManagedPath(targetDir, promptPath)
	if err != nil {
		return Result{}, err
	}
	existing, err := readFileOrEmpty(target)
	if err != nil {
		return Result{}, err
	}

	updated := merge(existing)

	writeResult, err := filemerge.WriteFileAtomic(target, []byte(updated), filemerge.ExistingFileMode(target, 0o644))
	if err != nil {
		return Result{}, err
	}

	return Result{Changed: writeResult.Changed, Files: []string{promptPath}}, nil
}

// injectJinjaModule delivers guidance as a standalone include module.
//
// A Jinja adapter's system prompt file is a router that its installer rewrites
// verbatim from an embedded asset on every run, so anything injected into that
// file is destroyed by the next sync. The module survives because the router
// only references it.
func injectJinjaModule(targetDir string, delivery routingDelivery, agent model.AgentID, merge guidanceMerge) (Result, error) {
	hubPath := delivery.adapter.SystemPromptFile(targetDir)
	hubBefore, err := readBytesOrEmpty(hubPath)
	if err != nil {
		return Result{}, err
	}

	// Bootstrap first: the module is only ever read through the router template,
	// so the template must exist before the module is worth writing.
	if err := delivery.bootstrapper.BootstrapTemplate(targetDir); err != nil {
		return Result{}, fmt.Errorf("bootstrap routing guidance template for %q: %w", agent, err)
	}

	if err := requireModuleIsIncluded(delivery.adapter, agent, targetDir); err != nil {
		return Result{}, err
	}

	modulePath := delivery.paths[0]
	existing, err := readFileOrEmpty(modulePath)
	if err != nil {
		return Result{}, err
	}

	updated := merge(existing)

	writeResult, err := filemerge.WriteFileAtomic(modulePath, []byte(updated), filemerge.ExistingFileMode(modulePath, 0o644))
	if err != nil {
		return Result{}, err
	}

	// Some Jinja-module adapters (current kimi-code) read a plain AGENTS.md hub
	// rather than evaluating {% include %} at runtime. Refresh the hub after the
	// module write so those adapters load the newly written module content while
	// legacy Jinja runtimes retain their router template unchanged.
	if err := delivery.bootstrapper.BootstrapTemplate(targetDir); err != nil {
		return Result{}, fmt.Errorf("refresh routing guidance template for %q: %w", agent, err)
	}
	hubAfter, err := readBytesOrEmpty(hubPath)
	if err != nil {
		return Result{}, err
	}

	return Result{Changed: writeResult.Changed || !bytes.Equal(hubBefore, hubAfter), Files: delivery.paths}, nil
}

// requireModuleIsIncluded verifies the freshly bootstrapped router template
// references the guidance module. Without the reference the module is inert, so
// failing here is preferable to reporting a successful install of guidance no
// agent will ever read.
func requireModuleIsIncluded(adapter agents.Adapter, agent model.AgentID, targetDir string) error {
	templatePath := adapter.SystemPromptFile(targetDir)
	if strings.TrimSpace(templatePath) == "" {
		return fmt.Errorf("%w: adapter %q exposes no router template", ErrUnloadableGuidance, agent)
	}

	template, err := readFileOrEmpty(templatePath)
	if err != nil {
		return err
	}
	if !strings.Contains(template, routingModuleFile) {
		return fmt.Errorf("%w: router template %q does not include %q", ErrUnloadableGuidance, templatePath, routingModuleFile)
	}
	return nil
}

// injectOrchestratorPrompt delivers guidance inside the managed orchestrator
// agent definition of the adapter's settings document — the always-loaded scope
// for the OpenCode family. Every other key in that document is preserved.
// A JSONC settings path is rewritten with the JSONC-preserving merge, so user
// comments and trailing commas around the touched agent value survive; a
// document the rewrite cannot safely touch (malformed, duplicate keys, escaped
// spellings of touched keys, comments inside the touched agent value) fails
// closed with an error and is never written.
func injectOrchestratorPrompt(delivery routingDelivery, agent model.AgentID, merge guidanceMerge) (Result, error) {
	settingsPath := delivery.paths[0]

	raw, err := readBytesOrEmpty(settingsPath)
	if err != nil {
		return Result{}, err
	}

	// Decode before merging: a document we cannot parse must abort the install
	// instead of being silently rebuilt from an empty base, which would discard
	// the user's entire agent configuration.
	settings, err := filemerge.UnmarshalJSONObject(raw)
	if err != nil {
		return Result{}, fmt.Errorf("%w %q: %w", ErrUnreadableSettings, settingsPath, err)
	}

	existingPrompt, err := managedOrchestratorPrompt(settings, settingsPath)
	if err != nil {
		return Result{}, err
	}

	updatedPrompt := merge(existingPrompt)

	overlay, err := json.Marshal(map[string]any{
		"agent": map[string]any{
			opencodedefault.ManagedAgent: map[string]any{"prompt": updatedPrompt},
		},
	})
	if err != nil {
		return Result{}, fmt.Errorf("encode routing guidance overlay for %q: %w", agent, err)
	}

	merged, err := filemerge.MergeJSONObjectsForPath(settingsPath, raw, overlay)
	if err != nil {
		return Result{}, fmt.Errorf("merge routing guidance into %q: %w", settingsPath, err)
	}

	writeResult, err := filemerge.WriteFileAtomic(settingsPath, merged, filemerge.ExistingFileMode(settingsPath, 0o644))
	if err != nil {
		return Result{}, err
	}

	return Result{Changed: writeResult.Changed, Files: delivery.paths}, nil
}

// managedOrchestratorPrompt reads the current prompt of the managed
// orchestrator agent. A missing agent map, agent, or prompt is a legitimate
// first install and yields empty content; a value of an unexpected type is not
// something this component may overwrite, so it fails closed.
func managedOrchestratorPrompt(settings map[string]any, settingsPath string) (string, error) {
	agentsRaw, ok := settings["agent"]
	if !ok || agentsRaw == nil {
		return "", nil
	}
	agentsMap, ok := agentsRaw.(map[string]any)
	if !ok {
		return "", fmt.Errorf("%w %q: %q is not an object", ErrUnreadableSettings, settingsPath, "agent")
	}

	orchestratorRaw, ok := agentsMap[opencodedefault.ManagedAgent]
	if !ok || orchestratorRaw == nil {
		return "", nil
	}
	orchestratorMap, ok := orchestratorRaw.(map[string]any)
	if !ok {
		return "", fmt.Errorf("%w %q: agent %q is not an object", ErrUnreadableSettings, settingsPath, opencodedefault.ManagedAgent)
	}

	promptRaw, ok := orchestratorMap["prompt"]
	if !ok || promptRaw == nil {
		return "", nil
	}
	prompt, ok := promptRaw.(string)
	if !ok {
		return "", fmt.Errorf("%w %q: agent %q has a non-string prompt", ErrUnreadableSettings, settingsPath, opencodedefault.ManagedAgent)
	}
	return prompt, nil
}

// readFileOrEmpty treats a missing prompt file as empty content: the first
// install legitimately has nothing to merge into.
func readFileOrEmpty(path string) (string, error) {
	data, err := readBytesOrEmpty(path)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func readBytesOrEmpty(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read file %q: %w", path, err)
	}
	return data, nil
}
