package communitytool

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/gentleman-programming/gentle-ai/v5/internal/agents"
	"github.com/gentleman-programming/gentle-ai/v5/internal/agents/opencode"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/filemerge"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

const (
	codeGraphGuidanceSectionID   = "codegraph-guidance"
	legacyCodeGraphGuidanceStart = "<!-- CODEGRAPH_START -->"
	legacyCodeGraphGuidanceEnd   = "<!-- CODEGRAPH_END -->"
	upstreamCodeGraphSkipPhrase  = "If there is no `.codegraph/` directory, skip CodeGraph entirely"
	upstreamCodeGraphOrderPhrase = "BEFORE grep/find or reading files"
)

// GuidanceInjectionResult describes the managed agent-instruction updates made
// when the CodeGraph community tool is enabled.
type GuidanceInjectionResult struct {
	Changed bool
	Files   []string
}

// The guidance parts an agent holding only the CodeGraph MCP tool can follow:
// they order no shell command.
const (
	codeGraphGuidanceHeading = "## CodeGraph"
	codeGraphOrderingRule    = "When answering structural or codebase questions, use CodeGraph before broad filesystem searches. This is a hard ordering rule for repo maps, architecture, call flow, dependencies, symbol references, impact analysis, and “how does X work” questions."
	codeGraphMCPPreference   = "- Prefer the `codegraph_explore` MCP tool when it is available; it returns relevant source, call paths, and blast-radius context in one call."
)

// CodeGraphGuidanceMarkdown is the shared instruction block injected into every
// detected supported agent when the CodeGraph community tool is selected.
func CodeGraphGuidanceMarkdown() string {
	return strings.Join([]string{
		codeGraphGuidanceHeading,
		"",
		codeGraphOrderingRule,
		"",
		"CodeGraph-aware worktree placement:",
		"",
		"- Create Git worktrees that may need CodeGraph under the user's home directory. For a repository rooted there, place them as a sibling of the repository root at `<repo-parent>/<repo-name>-worktrees/<worktree-name>`, where `<repo-parent>` is the immediate parent directory of the repository root (repo `~/Projects/Rust/foo` → `~/Projects/Rust/foo-worktrees/<worktree-name>`). Never place a CodeGraph-dependent worktree under `/tmp`, `/var/tmp`, or `/tmp/opencode`; generic temporary-work guidance does not override this rule.",
		"- Every worktree needs its own `.codegraph/` index. Never copy, symlink, or reuse another checkout's index because its root and checked-out bytes may differ.",
		"",
		"CodeGraph intelligence surface:",
		"",
		codeGraphMCPPreference,
		"- If the MCP tool is unavailable, invoke the upstream CLI directly. Agents may use its read-only intelligence commands: `codegraph status`, `codegraph query`, `codegraph explore`, `codegraph node`, `codegraph files`, `codegraph callers`, `codegraph callees`, `codegraph impact`, and `codegraph affected`.",
		"- Do not use `gentle-ai codegraph` as a general proxy. Its `init` command exists only to validate the project root before initialization; intelligence queries belong to the upstream CLI.",
		"- Never run or recommend destructive or administrative lifecycle commands: `codegraph uninit`, `codegraph install`, `codegraph uninstall`, or `codegraph upgrade`. Reserve `codegraph index` for explicit index-corruption recovery, never routine use.",
		"",
		"Required order for structural/codebase questions:",
		"",
		"1. For project initialization, the explicit agent working directory is authoritative: use that directory as `<project-root>` (run `pwd` with the agent's shell tool if needed). Check `<cwd>/.git` (directory or worktree file) and `<cwd>/.codegraph/` before ancestor discovery. Never replace an initialization target with an enclosing repository. Only for an already-selected existing repository, resolve its root with `git rev-parse --show-toplevel || pwd`.",
		"   If the explicit initialization target is not a Git root, stop CodeGraph initialization and explain that local Git initialization is required (`git -C <cwd> init`); never retry initialization against the parent. Do not initialize Git merely to answer a structural/codebase question.",
		"2. Confirm the root is a real project/workspace. Do not ask the user before initializing CodeGraph in a real project. The user already decided this by enabling CodeGraph in Gentle AI, so it takes precedence over upstream text that leaves indexing to the user. Do not initialize CodeGraph in `$HOME`, temporary directories, or non-project folders.",
		"3. Check for `<project-root>/.codegraph/` before any broad Read/Glob/Grep filesystem exploration.",
		"4. If `.codegraph/` is missing and CodeGraph is enabled/available, immediately run `gentle-ai codegraph init --cwd <project-root>` once.",
		"5. Missing .codegraph/ is the trigger to initialize, not a reason to skip CodeGraph. Do not fall back just because `.codegraph/` is missing; a missing index is the trigger to lazy-initialize, not a reason to skip CodeGraph.",
		"6. MCP auto-sync requires a running daemon with an active file watcher. CLI intelligence commands read the existing index as-is and do not auto-sync. Before CLI intelligence reads, run `codegraph sync -q <project-root>`, including after edits. If sync fails, do not treat the existing index as current; explain the failure and fall back to normal filesystem tools. The presence of `.codegraph/` alone does not guarantee freshness. For MCP, run `codegraph sync -q <project-root>` when the watcher is disabled or stale files do not refresh normally.",
		"7. Use `codegraph_explore` after initialization, or the read-only upstream CLI commands when MCP tools are absent.",
		"8. Only fall back to normal filesystem tools after CodeGraph initialization or use fails, and briefly explain the fallback.",
		"",
		"Broad Read/Glob/Grep exploration before this CodeGraph check is explicitly discouraged for structural/codebase questions.",
	}, "\n")
}

// CodeGraphMCPGuidanceMarkdown is the part of CodeGraphGuidanceMarkdown for an
// agent that holds the CodeGraph MCP tool but no shell tool: the ordering rule
// and the codegraph_explore preference, without the shell command steps it
// cannot run (#6427).
func CodeGraphMCPGuidanceMarkdown() string {
	return strings.Join([]string{
		codeGraphGuidanceHeading,
		"",
		codeGraphOrderingRule,
		"",
		codeGraphMCPPreference,
	}, "\n")
}

// releasedCodeGraphGuidance holds the SHA-256 of every CodeGraphGuidanceMarkdown
// text a release shipped, the current one last. When the text changes, append
// its digest and keep the others: prompts still hold them.
var releasedCodeGraphGuidance = []string{
	"04560d5aa6b8d88fb1120dbc693103c9d90b8549918f3dfe8a2de47bf8f4cc43", // v1.43.0
	"0100817d6111325c02fbfa7b9b6944df98f3fb1b9be650949d98efc4b73dfd79", // v1.43.3
	"7ae9dc206ec50ab24ed32bf270eab473de28e133fb30e7593a5a57f40a2e3492", // v1.49.0
	"26b919c7bf776a1215bacc9f77860b82e4ad410b4173c956720c3e3957f84aa6", // v2.1.0
	"dd5080f0c7f7392a3dbe2e22d18be321419ab93f97bf5cae548a1feb024a7daa", // v2.1.1
	"acaa6cf3ba9b471e5377e9e4fc580850cbc614b03364839784771aef6a8ddb3a", // v4.1.0
	"4723f645a9e6e3c2f7721a632f047dd64bd86e6d12318bd3eafc7ffc60549f19", // v4.3.0
	"1ace26130a0dd0f03f2f6f1cee209738f153845b988b6074523ff63e91adfae3", // after v5.4.0
}

// IsReleasedCodeGraphGuidance reports whether text is exactly what some release
// wrote between the guidance markers.
func IsReleasedCodeGraphGuidance(text string) bool {
	digest := sha256.Sum256([]byte(text))
	return slices.Contains(releasedCodeGraphGuidance, hex.EncodeToString(digest[:]))
}

// InjectCodeGraphGuidanceIfSelected is the central community-tool hook for
// agent guidance. It is a no-op unless CodeGraph is among the selected tools.
func InjectCodeGraphGuidanceIfSelected(homeDir string, selected []model.CommunityToolID) (GuidanceInjectionResult, error) {
	if !slices.Contains(selected, model.CommunityToolCodeGraph) {
		return GuidanceInjectionResult{}, nil
	}
	return InjectCodeGraphGuidance(homeDir)
}

// RefreshCodeGraphGuidanceIfConfigured refreshes CodeGraph guidance during
// managed sync flows without requiring persisted Community Tools selection.
//
// It is deliberately conservative: guidance is refreshed only when the
// CodeGraph CLI is available and at least one detected supported agent already
// has CodeGraph wiring or a managed guidance marker. This prevents normal sync
// from introducing CodeGraph prompts for users who never installed/enabled it.
func RefreshCodeGraphGuidanceIfConfigured(homeDir string, detector Detector) (GuidanceInjectionResult, bool, error) {
	if !HasConfiguredCodeGraph(homeDir, detector) && !hasAvailableCodeGraphGuidance(homeDir, detector) {
		return GuidanceInjectionResult{}, false, nil
	}

	result, err := InjectCodeGraphGuidance(homeDir)
	return result, true, err
}

func hasAvailableCodeGraphGuidance(homeDir string, detector Detector) bool {
	status := DetectStatus(model.CommunityToolCodeGraph, homeDir, detector)
	return status.CLI == AvailabilityAvailable && HasAnyCodeGraphGuidance(homeDir)
}

func HasConfiguredCodeGraph(homeDir string, detector Detector) bool {
	status := DetectStatus(model.CommunityToolCodeGraph, homeDir, detector)
	if status.CLI != AvailabilityAvailable {
		return false
	}
	for _, agent := range status.Agents {
		if agent.Detected && agent.Configured {
			return true
		}
	}
	return hasDetectedCodeGraphToolWiring(homeDir)
}

func HasLegacyCodeGraphGuidance(homeDir string) bool {
	for _, path := range CodeGraphGuidancePaths(homeDir) {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		if containsLegacyCodeGraphGuidance(string(data)) {
			return true
		}
	}
	return false
}

func HasAnyCodeGraphGuidance(homeDir string) bool {
	return HasManagedCodeGraphGuidance(homeDir) || HasLegacyCodeGraphGuidance(homeDir)
}

func HasManagedCodeGraphGuidance(homeDir string) bool {
	for _, path := range CodeGraphGuidancePaths(homeDir) {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		if strings.Contains(string(data), "<!-- gentle-ai:"+codeGraphGuidanceSectionID+" -->") {
			return true
		}
	}
	return false
}

func CleanLegacyCodeGraphGuidance(homeDir string) (GuidanceInjectionResult, error) {
	result := GuidanceInjectionResult{}
	for _, path := range CodeGraphGuidancePaths(homeDir) {
		target, err := filemerge.ResolveManagedPath(homeDir, path)
		if err != nil {
			return result, err
		}
		existing, err := readTextFileOrEmpty(target)
		if err != nil {
			return result, err
		}
		cleaned := stripLegacyCodeGraphGuidance(existing)
		if cleaned == existing {
			continue
		}

		writeResult, err := filemerge.WriteFileAtomic(target, []byte(cleaned), 0o644)
		if err != nil {
			return result, err
		}
		result.Changed = result.Changed || writeResult.Changed
		if writeResult.Changed {
			result.Files = append(result.Files, path)
		}
	}
	return result, nil
}

// InjectCodeGraphGuidance writes the shared CodeGraph lifecycle guidance to the
// supported agents the user selected at install time.
//
// agents.DiscoverSelected intersects the persisted selection with existing
// config directories, keeping the original property — standalone Community
// Tools setup never creates configs for tools the user does not use — while
// also honouring the selection, so guidance never lands in an IDE the user
// declined. Installs predating state persistence have no
// selection to honour, and there guidance still reaches every detected agent.
func InjectCodeGraphGuidance(homeDir string) (GuidanceInjectionResult, error) {
	reg, err := agents.NewDefaultRegistry()
	if err != nil {
		return GuidanceInjectionResult{}, err
	}

	installed := agents.DiscoverSelected(reg, homeDir)
	result := GuidanceInjectionResult{}
	for _, installedAgent := range installed {
		adapter, ok := reg.Get(installedAgent.ID)
		if !ok || !isCodeGraphCompatibleAgent(installedAgent.ID) || !adapter.SupportsSystemPrompt() || installedAgent.ID == model.AgentPi {
			continue
		}

		file, changed, err := injectCodeGraphGuidanceForAgent(homeDir, adapter)
		if err != nil {
			return result, fmt.Errorf("inject CodeGraph guidance for %s: %w", installedAgent.ID, err)
		}
		if file == "" {
			continue
		}
		result.Changed = result.Changed || changed
		result.Files = append(result.Files, file)
	}

	return result, nil
}

// CodeGraphGuidancePaths returns the system prompt files that the CodeGraph
// guidance injector and the legacy-guidance cleaner may WRITE, scoped to the
// selected supported agents.
func CodeGraphGuidancePaths(homeDir string) []string {
	reg, err := agents.NewDefaultRegistry()
	if err != nil {
		return nil
	}
	return codeGraphGuidancePathsFor(reg, homeDir, agents.DiscoverSelected(reg, homeDir))
}

// codeGraphGuidancePathsFor resolves guidance paths for a given agent set, so
// the write and backup scopes share one resolution.
func codeGraphGuidancePathsFor(reg *agents.Registry, homeDir string, installed []agents.InstalledAgent) []string {
	paths := make([]string, 0, len(installed))
	for _, installedAgent := range installed {
		adapter, ok := reg.Get(installedAgent.ID)
		if !ok || !isCodeGraphCompatibleAgent(installedAgent.ID) || !adapter.SupportsSystemPrompt() {
			continue
		}
		path := adapter.SystemPromptFile(homeDir)
		if strings.TrimSpace(path) != "" {
			paths = append(paths, path)
		}
	}
	return paths
}

// CodeGraphManagedPaths returns every file CodeGraph setup or managed guidance
// may update, for every DETECTED agent. Sync and install use it purely as the
// backup and changed-file accounting set. It is deliberately broader than the
// write set: what we back up must cover what the third-party installer might
// touch, not only what we intend to write — its blind-install path passes no
// --target and picks its own agents.
func CodeGraphManagedPaths(homeDir string) []string {
	reg, err := agents.NewDefaultRegistry()
	if err != nil {
		return nil
	}

	detected := agents.DiscoverInstalled(reg, homeDir)
	paths := codeGraphGuidancePathsFor(reg, homeDir, detected)
	for _, installedAgent := range detected {
		adapter, ok := reg.Get(installedAgent.ID)
		if !ok || !isCodeGraphCompatibleAgent(installedAgent.ID) {
			continue
		}
		paths = append(paths, codeGraphToolWiringPaths(homeDir, adapter)...)
	}

	seen := make(map[string]struct{}, len(paths))
	managed := make([]string, 0, len(paths))
	for _, path := range paths {
		if strings.TrimSpace(path) == "" {
			continue
		}
		if _, exists := seen[path]; exists {
			continue
		}
		seen[path] = struct{}{}
		managed = append(managed, path)
	}
	slices.Sort(managed)
	return managed
}

func NeedsOpenCodeCodeGraphReconcile(homeDir string) bool {
	reg, err := agents.NewDefaultRegistry()
	if err != nil {
		return false
	}
	adapter, ok := reg.Get(model.AgentOpenCode)
	if !ok {
		return false
	}
	detected := slices.ContainsFunc(agents.DiscoverSelected(reg, homeDir), func(agent agents.InstalledAgent) bool {
		return agent.ID == model.AgentOpenCode
	})
	if !detected {
		return false
	}
	_, configured := hasCodeGraphToolWiring(homeDir, adapter)
	return !configured
}

// ReconcileOpenCodeCodeGraph delegates JSON/JSONC editing to CodeGraph's own
// installer so comments and unrelated user configuration remain untouched.
func ReconcileOpenCodeCodeGraph(homeDir string, runner Runner) (GuidanceInjectionResult, error) {
	if !NeedsOpenCodeCodeGraphReconcile(homeDir) {
		return GuidanceInjectionResult{}, nil
	}
	if err := opencode.NewAdapter().NativeCodeGraphWiringError(homeDir); err != nil {
		return GuidanceInjectionResult{}, err
	}
	if runner == nil {
		return GuidanceInjectionResult{}, fmt.Errorf("OpenCode CodeGraph reconciliation runner is not configured")
	}

	paths := CodeGraphManagedPaths(homeDir)
	before := readCodeGraphManagedFiles(paths)
	if err := runner.Run("codegraph", "install", "--target", "opencode", "--location", "global", "--yes"); err != nil {
		return GuidanceInjectionResult{}, fmt.Errorf("reconcile OpenCode CodeGraph MCP wiring: %w", err)
	}
	if NeedsOpenCodeCodeGraphReconcile(homeDir) {
		return GuidanceInjectionResult{}, fmt.Errorf("CodeGraph installer did not create effective OpenCode MCP wiring")
	}

	result := GuidanceInjectionResult{}
	for _, path := range paths {
		after, err := os.ReadFile(path)
		if err != nil && !os.IsNotExist(err) {
			return result, fmt.Errorf("read reconciled CodeGraph file %q: %w", path, err)
		}
		if string(after) == before[path] {
			continue
		}
		result.Changed = true
		result.Files = append(result.Files, path)
	}
	return result, nil
}

func readCodeGraphManagedFiles(paths []string) map[string]string {
	files := make(map[string]string, len(paths))
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err == nil {
			files[path] = string(data)
		}
	}
	return files
}

func injectCodeGraphGuidanceForAgent(homeDir string, adapter agents.Adapter) (string, bool, error) {
	promptPath := adapter.SystemPromptFile(homeDir)
	if strings.TrimSpace(promptPath) == "" {
		return "", false, nil
	}

	target, err := filemerge.ResolveManagedPath(homeDir, promptPath)
	if err != nil {
		return "", false, err
	}
	existing, err := readTextFileOrEmpty(target)
	if err != nil {
		return "", false, err
	}
	cleaned := stripLegacyCodeGraphGuidance(existing)
	updated := filemerge.InjectMarkdownSection(cleaned, codeGraphGuidanceSectionID, CodeGraphGuidanceMarkdown())

	writeResult, err := filemerge.WriteFileAtomic(target, []byte(updated), 0o644)
	if err != nil {
		return "", false, err
	}
	return promptPath, writeResult.Changed, nil
}

func readTextFileOrEmpty(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err == nil {
		return string(data), nil
	}
	if os.IsNotExist(err) {
		return "", nil
	}
	return "", fmt.Errorf("read %q: %w", path, err)
}

func containsLegacyCodeGraphGuidance(content string) bool {
	return strings.Contains(content, legacyCodeGraphGuidanceStart) ||
		strings.Contains(content, legacyCodeGraphGuidanceEnd) ||
		containsUnmarkedUpstreamCodeGraphGuidance(content)
}

func stripLegacyCodeGraphGuidance(content string) string {
	for {
		startIdx := strings.Index(content, legacyCodeGraphGuidanceStart)
		if startIdx < 0 {
			break
		}

		searchFrom := startIdx + len(legacyCodeGraphGuidanceStart)
		relEndIdx := strings.Index(content[searchFrom:], legacyCodeGraphGuidanceEnd)
		if relEndIdx < 0 {
			content = content[:startIdx] + content[searchFrom:]
			continue
		}

		endIdx := searchFrom + relEndIdx
		before := strings.TrimRight(content[:startIdx], "\r\n")
		after := strings.TrimLeft(content[endIdx+len(legacyCodeGraphGuidanceEnd):], "\r\n")

		switch {
		case before == "":
			content = after
		case after == "":
			content = before
		default:
			content = before + "\n\n" + after
		}
	}

	content = strings.ReplaceAll(content, legacyCodeGraphGuidanceStart, "")
	content = strings.ReplaceAll(content, legacyCodeGraphGuidanceEnd, "")
	for strings.Contains(content, "\n\n\n") {
		content = strings.ReplaceAll(content, "\n\n\n", "\n\n")
	}
	return stripUnmarkedUpstreamCodeGraphGuidance(content)
}

func containsUnmarkedUpstreamCodeGraphGuidance(content string) bool {
	return findUnmarkedUpstreamCodeGraphGuidanceStart(content) >= 0
}

func stripUnmarkedUpstreamCodeGraphGuidance(content string) string {
	for {
		startIdx := findUnmarkedUpstreamCodeGraphGuidanceStart(content)
		if startIdx < 0 {
			return collapseBlankLines(content)
		}

		endIdx := findNextMarkdownHeading(content, startIdx+len("## CodeGraph"))
		if endIdx < 0 {
			endIdx = len(content)
		}
		cleanedSection, changed := stripKnownUpstreamCodeGraphLines(content[startIdx:endIdx])
		if !changed {
			return collapseBlankLines(content)
		}
		if cleanedSection != "" {
			after := content[endIdx:]
			if after != "" && !strings.HasSuffix(cleanedSection, "\n") && !strings.HasPrefix(after, "\n") {
				cleanedSection += "\n"
			}
			content = content[:startIdx] + cleanedSection + after
			continue
		}

		before := strings.TrimRight(content[:startIdx], "\r\n")
		after := strings.TrimLeft(content[endIdx:], "\r\n")
		switch {
		case before == "":
			content = after
		case after == "":
			content = before
		default:
			content = before + "\n\n" + after
		}
	}
}

func stripKnownUpstreamCodeGraphLines(section string) (string, bool) {
	lines := strings.Split(section, "\n")
	remove := make([]bool, len(lines))
	changed := false
	for idx, line := range lines {
		if isKnownUpstreamCodeGraphLine(line) {
			remove[idx] = true
			changed = true
		}
	}
	if !changed {
		return section, false
	}
	for idx, line := range lines {
		if strings.TrimSpace(line) != "" {
			continue
		}
		if (idx > 0 && remove[idx-1]) || (idx+1 < len(remove) && remove[idx+1]) {
			remove[idx] = true
		}
	}

	kept := make([]string, 0, len(lines))
	for idx, line := range lines {
		if remove[idx] {
			continue
		}
		kept = append(kept, line)
	}

	manualLines := trimBlankLines(kept[1:])
	if len(manualLines) == 0 {
		return "", true
	}
	return "## CodeGraph\n\n" + strings.Join(manualLines, "\n"), true
}

func trimBlankLines(lines []string) []string {
	start := 0
	for start < len(lines) && strings.TrimSpace(lines[start]) == "" {
		start++
	}
	end := len(lines)
	for end > start && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	return lines[start:end]
}

func isKnownUpstreamCodeGraphLine(line string) bool {
	trimmed := strings.TrimSpace(line)
	return isKnownUpstreamCodeGraphIntroLine(trimmed) ||
		strings.HasPrefix(trimmed, "- **MCP tool** (when available): `codegraph_explore` answers most code questions in one call") ||
		strings.HasPrefix(trimmed, "- **Shell** (always works): `codegraph explore ") ||
		isKnownUpstreamCodeGraphSkipLine(trimmed)
}

func isKnownUpstreamCodeGraphIntroLine(line string) bool {
	return strings.HasPrefix(line, "In repositories indexed by CodeGraph") &&
		strings.Contains(line, upstreamCodeGraphOrderPhrase)
}

func isKnownUpstreamCodeGraphSkipLine(line string) bool {
	return strings.HasPrefix(line, upstreamCodeGraphSkipPhrase)
}

func findUnmarkedUpstreamCodeGraphGuidanceStart(content string) int {
	searchFrom := 0
	for {
		relStart := strings.Index(content[searchFrom:], "## CodeGraph")
		if relStart < 0 {
			return -1
		}
		startIdx := searchFrom + relStart
		endIdx := findNextMarkdownHeading(content, startIdx+len("## CodeGraph"))
		if endIdx < 0 {
			endIdx = len(content)
		}
		section := content[startIdx:endIdx]
		if containsKnownUpstreamCodeGraphDuplicate(section) {
			return startIdx
		}
		searchFrom = startIdx + len("## CodeGraph")
	}
}

func containsKnownUpstreamCodeGraphDuplicate(section string) bool {
	hasIntro := false
	hasSkip := false
	for _, line := range strings.Split(section, "\n") {
		trimmed := strings.TrimSpace(line)
		hasIntro = hasIntro || isKnownUpstreamCodeGraphIntroLine(trimmed)
		hasSkip = hasSkip || isKnownUpstreamCodeGraphSkipLine(trimmed)
	}
	return hasIntro && hasSkip
}

func findNextMarkdownHeading(content string, from int) int {
	for from < len(content) {
		relNewline := strings.IndexByte(content[from:], '\n')
		if relNewline < 0 {
			return -1
		}
		lineStart := from + relNewline + 1
		lineEnd := len(content)
		if relNext := strings.IndexByte(content[lineStart:], '\n'); relNext >= 0 {
			lineEnd = lineStart + relNext
		}
		if strings.HasPrefix(strings.TrimSpace(content[lineStart:lineEnd]), "#") {
			return lineStart
		}
		from = lineStart
	}
	return -1
}

func collapseBlankLines(content string) string {
	for strings.Contains(content, "\n\n\n") {
		content = strings.ReplaceAll(content, "\n\n\n", "\n\n")
	}
	return content
}

func hasCodeGraphGuidance(path string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	content := strings.ToLower(string(data))
	return strings.Contains(content, "gentle-ai:"+codeGraphGuidanceSectionID) ||
		(strings.Contains(content, "codegraph") && strings.Contains(content, "gentle-ai codegraph init --cwd <project-root>"))
}

func codeGraphGuidancePath(homeDir string, adapter agents.Adapter) string {
	path := adapter.SystemPromptFile(homeDir)
	if strings.TrimSpace(path) != "" {
		return path
	}
	return filepath.Join(adapter.GlobalConfigDir(homeDir), "AGENTS.md")
}
