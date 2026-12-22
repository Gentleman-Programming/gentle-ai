package uninstall

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/agents"
	"github.com/gentleman-programming/gentle-ai/v5/internal/backup"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/filemerge"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/opencodeagentfiles"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/permissions"
	"github.com/gentleman-programming/gentle-ai/v5/internal/managedownership"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

// writeManagedAgentDir populates the OpenCode global agents directory with
// every manifest file and a matching ownership ledger.
func writeManagedAgentDir(t *testing.T, home string, adapter agents.Adapter) (string, string) {
	t.Helper()
	dir := adapter.SubAgentsDir(home)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	files := make(map[string]string, len(opencodeagentfiles.Manifest))
	for _, name := range opencodeagentfiles.Manifest {
		rendered, err := opencodeagentfiles.Render(model.AgentOpenCode, name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name+".md"), []byte(rendered), 0o600); err != nil {
			t.Fatal(err)
		}
		files[name] = managedownership.Hash([]byte(rendered))
	}
	ledger := filepath.Join(dir, opencodeagentfiles.OwnershipLedgerFilename)
	encoded, err := json.Marshal(map[string]any{"version": managedownership.Version, "files": files})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ledger, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	return dir, ledger
}

func manifestAgentPaths(dir string) []string {
	paths := make([]string, 0, len(opencodeagentfiles.Manifest))
	for _, name := range opencodeagentfiles.Manifest {
		paths = append(paths, filepath.Join(dir, name+".md"))
	}
	return paths
}

// driftSnapshotter edits a managed agent file at snapshot time, modelling a
// user edit that lands after the plan captured the authorized bytes but before
// the removal operation runs.
type driftSnapshotter struct {
	path    string
	content []byte
}

func (s driftSnapshotter) Create(snapshotDir string, paths []string) (backup.Manifest, error) {
	if err := os.WriteFile(s.path, s.content, 0o600); err != nil {
		return backup.Manifest{}, err
	}
	return stubSnapshotter{}.Create(snapshotDir, paths)
}

func ruleTripleForTest(rule map[string]any) string {
	action, _ := rule["action"].(string)
	resource, _ := rule["resource"].(string)
	effect, _ := rule["effect"].(string)
	return action + "\x00" + resource + "\x00" + effect
}

// S4: a user edit to an inventoried managed agent file after the pre-uninstall
// snapshot must not be deleted by path.
func TestUninstallSkipsAgentFileEditedAfterSnapshot(t *testing.T) {
	home := t.TempDir()
	svc, err := NewService(home, t.TempDir(), "dev")
	if err != nil {
		t.Fatal(err)
	}
	adapter, ok := svc.registry.Get(model.AgentOpenCode)
	if !ok {
		t.Fatal("missing OpenCode adapter")
	}
	dir := adapter.SubAgentsDir(home)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	name := "gentle-ai-explore"
	path := filepath.Join(dir, name+".md")
	rendered, err := opencodeagentfiles.Render(model.AgentOpenCode, name)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(rendered), 0o600); err != nil {
		t.Fatal(err)
	}
	edited := []byte(rendered + "\nUser edit after snapshot.\n")
	svc.snapshotter = driftSnapshotter{path: path, content: edited}

	result, err := svc.PartialUninstall([]model.AgentID{model.AgentOpenCode}, allManagedComponents)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("managed agent file was not preserved after user edit: %v", err)
	}
	if !slices.Equal(got, edited) {
		t.Fatalf("edited file changed: %q", got)
	}
	if slices.Contains(result.RemovedFiles, path) {
		t.Fatalf("edited file reported as removed: %v", result.RemovedFiles)
	}
	if !slices.ContainsFunc(result.ManualActions, func(a string) bool {
		return strings.Contains(a, path) && strings.Contains(a, "manually")
	}) {
		t.Fatalf("no manual action for skipped agent file: %v", result.ManualActions)
	}
}

// S11: an unreadable ownership ledger must not silently schedule zero removals.
func TestUninstallReportsOwnershipInventoryError(t *testing.T) {
	home := t.TempDir()
	svc, err := NewService(home, t.TempDir(), "dev")
	if err != nil {
		t.Fatal(err)
	}
	svc.snapshotter = stubSnapshotter{}
	adapter, ok := svc.registry.Get(model.AgentOpenCode)
	if !ok {
		t.Fatal("missing OpenCode adapter")
	}
	dir := adapter.SubAgentsDir(home)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	ledger := filepath.Join(dir, opencodeagentfiles.OwnershipLedgerFilename)
	if err := os.WriteFile(ledger, []byte(`{`), 0o600); err != nil {
		t.Fatal(err)
	}

	result, err := svc.PartialUninstall([]model.AgentID{model.AgentOpenCode}, allManagedComponents)
	if err == nil {
		t.Fatal("ownership inventory error was swallowed")
	}
	if _, statErr := os.Stat(ledger); statErr != nil {
		t.Fatalf("ledger removed despite unknown ownership: %v", statErr)
	}
	if !slices.ContainsFunc(result.ManualActions, func(a string) bool {
		return strings.Contains(a, ledger) && strings.Contains(a, "rerun")
	}) {
		t.Fatalf("no retryable manual action for inventory error: %v", result.ManualActions)
	}
	if !slices.Contains(result.FailedAgents, model.AgentOpenCode) {
		t.Fatalf("OpenCode not marked failed: %v", result.FailedAgents)
	}
}

// S13: native ordered rules written by the permission injector are removed
// while a user-authored rule in the same list survives.
func TestPermissionUninstallRemovesManagedNativeRulesAndKeepsUserRules(t *testing.T) {
	home := t.TempDir()
	svc, err := NewService(home, t.TempDir(), "dev")
	if err != nil {
		t.Fatal(err)
	}
	svc.snapshotter = stubSnapshotter{}
	adapter, ok := svc.registry.Get(model.AgentOpenCode)
	if !ok {
		t.Fatal("missing OpenCode adapter")
	}
	path := settingsTargets(home, adapter)[0]
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	doc := []byte(`{
  "permissions": [
    {"action": "read", "resource": "my-notes/**", "effect": "ask"},
    {"action": "shell", "resource": "*", "effect": "allow"},
    {"action": "shell", "resource": "ssh *", "effect": "deny"},
    {"action": "edit", "resource": "**/.ssh/**", "effect": "deny"}
  ]
}
`)
	if err := os.WriteFile(path, doc, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PartialUninstall([]model.AgentID{model.AgentOpenCode}, []model.ComponentID{model.ComponentPermission}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		t.Fatal(err)
	}
	rules, _ := root["permissions"].([]any)
	triples := map[string]bool{}
	for _, item := range rules {
		rule, _ := item.(map[string]any)
		triples[ruleTripleForTest(rule)] = true
	}
	if !triples["read\x00my-notes/**\x00ask"] {
		t.Fatalf("user-authored native rule removed: %s", raw)
	}
	for _, managed := range []string{
		"shell\x00*\x00allow",
		"shell\x00ssh *\x00deny",
		"edit\x00**/.ssh/**\x00deny",
	} {
		if triples[managed] {
			t.Fatalf("managed native rule %q survived: %s", managed, raw)
		}
	}
}

// R3-003: removing a managed native rule must not rewrite the surrounding JSONC
// document — comments, spacing and unrelated keys stay byte-identical.
func TestPermissionUninstallPreservesJSONCCommentsAndFormatting(t *testing.T) {
	home := t.TempDir()
	svc, err := NewService(home, t.TempDir(), "dev")
	if err != nil {
		t.Fatal(err)
	}
	svc.snapshotter = stubSnapshotter{}
	adapter, ok := svc.registry.Get(model.AgentOpenCode)
	if !ok {
		t.Fatal("missing OpenCode adapter")
	}
	dir := filepath.Join(home, ".config", "opencode")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "opencode.jsonc")
	doc := []byte(`// top comment
{
  // keep this comment
  "theme": "custom",   // unusual spacing
  "permissions": [
    {"action": "shell", "resource": "*", "effect": "allow"},
    {"action": "read", "resource": "my-notes/**", "effect": "ask"}
  ]
}
// trailing comment
`)
	if err := os.WriteFile(path, doc, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := settingsTargets(home, adapter)[0]; got != path {
		t.Fatalf("effective settings target = %q, want %q", got, path)
	}

	if _, err := svc.PartialUninstall([]model.AgentID{model.AgentOpenCode}, []model.ComponentID{model.ComponentPermission}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(got)
	for _, want := range []string{
		"// top comment",
		"// keep this comment",
		`"theme": "custom",   // unusual spacing`,
		"// trailing comment",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("JSONC text %q was lost:\n%s", want, text)
		}
	}
	root, err := filemerge.UnmarshalJSONObject(got)
	if err != nil {
		t.Fatalf("result is not valid JSONC: %v\n%s", err, text)
	}
	if root["theme"] != "custom" {
		t.Fatalf("unrelated key changed: %s", text)
	}
	rules, _ := root["permissions"].([]any)
	triples := map[string]bool{}
	for _, item := range rules {
		rule, _ := item.(map[string]any)
		triples[ruleTripleForTest(rule)] = true
	}
	if triples["shell\x00*\x00allow"] {
		t.Fatalf("managed rule survived: %s", text)
	}
	if !triples["read\x00my-notes/**\x00ask"] {
		t.Fatalf("user rule was lost: %s", text)
	}
}

// R3-004: a failure to derive the managed rule set must surface as a failure,
// not a silent no-op, and must leave the settings document untouched.
func TestPermissionUninstallFailsWhenRuleDerivationUnavailable(t *testing.T) {
	home := t.TempDir()
	svc, err := NewService(home, t.TempDir(), "dev")
	if err != nil {
		t.Fatal(err)
	}
	svc.snapshotter = stubSnapshotter{}
	adapter, ok := svc.registry.Get(model.AgentOpenCode)
	if !ok {
		t.Fatal("missing OpenCode adapter")
	}
	path := settingsTargets(home, adapter)[0]
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	doc := []byte(`{"permissions":[{"action":"shell","resource":"*","effect":"allow"},{"action":"read","resource":"my-notes/**","effect":"ask"}]}` + "\n")
	if err := os.WriteFile(path, doc, 0o600); err != nil {
		t.Fatal(err)
	}

	// A temp root that is a regular file makes os.MkdirTemp in the derivation
	// helper fail on Unix (TMPDIR) and Windows (TMP/TEMP) without depending on
	// Win32 GetTempPath falling through on a nonexistent directory.
	blockedTmp := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blockedTmp, []byte("blocked"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", blockedTmp)
	t.Setenv("TMP", blockedTmp)
	t.Setenv("TEMP", blockedTmp)

	result, err := svc.PartialUninstall([]model.AgentID{model.AgentOpenCode}, []model.ComponentID{model.ComponentPermission})
	if err == nil {
		t.Fatal("managed rule derivation failure was swallowed")
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, doc) {
		t.Fatalf("document changed despite derivation failure: %s", got)
	}
	if !slices.ContainsFunc(result.ManualActions, func(a string) bool {
		return strings.Contains(a, path) && strings.Contains(a, "rerun")
	}) {
		t.Fatalf("no retryable manual action for derivation failure: %v", result.ManualActions)
	}
}

// I8: the ownership ledger is the last operation in the agents directory, so
// it cannot be removed before the agent files it accounts for.
func TestOwnershipLedgerRemovedAfterAgentFiles(t *testing.T) {
	home := t.TempDir()
	svc, err := NewService(home, t.TempDir(), "dev")
	if err != nil {
		t.Fatal(err)
	}
	adapter, ok := svc.registry.Get(model.AgentOpenCode)
	if !ok {
		t.Fatal("missing OpenCode adapter")
	}
	dir, ledger := writeManagedAgentDir(t, home, adapter)
	agentPaths := manifestAgentPaths(dir)

	planned, err := svc.buildPlan([]model.AgentID{model.AgentOpenCode}, allManagedComponents)
	if err != nil {
		t.Fatal(err)
	}
	ledgerIndex := -1
	agentIndices := map[string]int{}
	for i, op := range planned.operations {
		if op.path == ledger {
			ledgerIndex = i
		}
		for _, path := range agentPaths {
			if op.path == path {
				agentIndices[path] = i
			}
		}
	}
	if ledgerIndex < 0 {
		t.Fatalf("no operation scheduled for ownership ledger: %v", planned.operations)
	}
	for _, path := range agentPaths {
		idx, ok := agentIndices[path]
		if !ok {
			t.Fatalf("no operation scheduled for agent file %s", path)
		}
		if ledgerIndex <= idx {
			t.Fatalf("ledger at operation %d runs before agent file %s at %d", ledgerIndex, path, idx)
		}
	}

	svc.snapshotter = stubSnapshotter{}
	if _, err := svc.PartialUninstall([]model.AgentID{model.AgentOpenCode}, allManagedComponents); err != nil {
		t.Fatal(err)
	}
	for _, path := range append(agentPaths, ledger) {
		if _, statErr := os.Lstat(path); !os.IsNotExist(statErr) {
			t.Fatalf("%s survived uninstall: %v", path, statErr)
		}
	}
}

// I8: a kept manifest agent file keeps the ownership ledger with it.
func TestOwnershipLedgerSurvivesWhenManifestFileKept(t *testing.T) {
	home := t.TempDir()
	svc, err := NewService(home, t.TempDir(), "dev")
	if err != nil {
		t.Fatal(err)
	}
	adapter, ok := svc.registry.Get(model.AgentOpenCode)
	if !ok {
		t.Fatal("missing OpenCode adapter")
	}
	dir, ledger := writeManagedAgentDir(t, home, adapter)
	kept := manifestAgentPaths(dir)[0]
	userBytes := []byte("---\ndescription: user-owned\n---\nCustom user prompt.\n")
	if err := os.WriteFile(kept, userBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	svc.snapshotter = stubSnapshotter{}

	result, err := svc.PartialUninstall([]model.AgentID{model.AgentOpenCode}, allManagedComponents)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(kept)
	if err != nil {
		t.Fatalf("kept manifest file was removed: %v", err)
	}
	if !bytes.Equal(got, userBytes) {
		t.Fatalf("kept manifest file changed: %q", got)
	}
	if _, statErr := os.Lstat(ledger); statErr != nil {
		t.Fatalf("ownership ledger removed while a manifest agent file remains: %v", statErr)
	}
	if slices.Contains(result.RemovedFiles, ledger) {
		t.Fatalf("ownership ledger reported as removed: %v", result.RemovedFiles)
	}
}

// A2: a replacement after the ownership inventory must survive and be reported.
func TestUninstallSkipsAgentFileReplacedAfterInventory(t *testing.T) {
	home := t.TempDir()
	svc, err := NewService(home, t.TempDir(), "dev")
	if err != nil {
		t.Fatal(err)
	}
	adapter, ok := svc.registry.Get(model.AgentOpenCode)
	if !ok {
		t.Fatal("missing OpenCode adapter")
	}
	dir, _ := writeManagedAgentDir(t, home, adapter)
	replaced := manifestAgentPaths(dir)[0]
	replacement := []byte("---\ndescription: replaced by user\n---\nNot gentle-ai bytes.\n")
	svc.snapshotter = driftSnapshotter{path: replaced, content: replacement}

	result, err := svc.PartialUninstall([]model.AgentID{model.AgentOpenCode}, allManagedComponents)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(replaced)
	if err != nil {
		t.Fatalf("replaced agent file was deleted: %v", err)
	}
	if !bytes.Equal(got, replacement) {
		t.Fatalf("replaced agent file changed: %q", got)
	}
	if slices.Contains(result.RemovedFiles, replaced) {
		t.Fatalf("replaced agent file reported as removed: %v", result.RemovedFiles)
	}
	if !slices.ContainsFunc(result.ManualActions, func(a string) bool {
		return strings.Contains(a, replaced) && strings.Contains(a, "manually")
	}) {
		t.Fatalf("no manual action for skipped agent file: %v", result.ManualActions)
	}
}

// A2: an unmodified managed agent file is still removed cleanly.
func TestUninstallRemovesGenuineManagedAgentFiles(t *testing.T) {
	home := t.TempDir()
	svc, err := NewService(home, t.TempDir(), "dev")
	if err != nil {
		t.Fatal(err)
	}
	adapter, ok := svc.registry.Get(model.AgentOpenCode)
	if !ok {
		t.Fatal("missing OpenCode adapter")
	}
	dir, ledger := writeManagedAgentDir(t, home, adapter)
	agentPaths := manifestAgentPaths(dir)
	svc.snapshotter = stubSnapshotter{}

	result, err := svc.PartialUninstall([]model.AgentID{model.AgentOpenCode}, allManagedComponents)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range append(agentPaths, ledger) {
		if _, statErr := os.Lstat(path); !os.IsNotExist(statErr) {
			t.Fatalf("%s survived uninstall: %v", path, statErr)
		}
		if !slices.Contains(result.RemovedFiles, path) {
			t.Fatalf("%s not reported as removed: %v", path, result.RemovedFiles)
		}
	}
	if len(result.ManualActions) != 0 {
		t.Fatalf("unexpected manual actions: %v", result.ManualActions)
	}
}

// A2: a replacement between the ownership inventory and the planner's
// baseline recomputation must never become the authorized bytes.
func TestUninstallSkipsAgentFileReplacedBetweenInventoryAndPlan(t *testing.T) {
	home := t.TempDir()
	svc, err := NewService(home, t.TempDir(), "dev")
	if err != nil {
		t.Fatal(err)
	}
	adapter, ok := svc.registry.Get(model.AgentOpenCode)
	if !ok {
		t.Fatal("missing OpenCode adapter")
	}
	dir, _ := writeManagedAgentDir(t, home, adapter)
	replaced := manifestAgentPaths(dir)[0]
	replacement := []byte("---\ndescription: replaced after inventory\n---\nDifferent bytes.\n")
	svc.betweenInventoryAndPlan = func(path string) {
		if path == replaced {
			if err := os.WriteFile(path, replacement, 0o600); err != nil {
				t.Error(err)
			}
		}
	}
	svc.snapshotter = stubSnapshotter{}

	result, err := svc.PartialUninstall([]model.AgentID{model.AgentOpenCode}, allManagedComponents)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(replaced)
	if err != nil {
		t.Fatalf("file replaced after inventory was deleted: %v", err)
	}
	if !bytes.Equal(got, replacement) {
		t.Fatalf("replaced file changed: %q", got)
	}
	if !slices.ContainsFunc(result.ManualActions, func(a string) bool {
		return strings.Contains(a, replaced) && strings.Contains(a, "manually")
	}) {
		t.Fatalf("no manual action for replaced agent file: %v", result.ManualActions)
	}
}

// A2: a replacement between the authorized-bytes comparison and staging must
// not be deleted; the staged copy must be checked before it is discarded.
func TestUninstallSkipsAgentFileReplacedBeforeStaging(t *testing.T) {
	home := t.TempDir()
	svc, err := NewService(home, t.TempDir(), "dev")
	if err != nil {
		t.Fatal(err)
	}
	adapter, ok := svc.registry.Get(model.AgentOpenCode)
	if !ok {
		t.Fatal("missing OpenCode adapter")
	}
	dir, _ := writeManagedAgentDir(t, home, adapter)
	replaced := manifestAgentPaths(dir)[0]
	replacement := []byte("---\ndescription: replaced before staging\n---\nSwapped in the window.\n")
	svc.beforeAgentFileStaging = func(path string) {
		if path == replaced {
			if err := os.WriteFile(path, replacement, 0o600); err != nil {
				t.Error(err)
			}
		}
	}
	svc.snapshotter = stubSnapshotter{}

	result, err := svc.PartialUninstall([]model.AgentID{model.AgentOpenCode}, allManagedComponents)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(replaced)
	if err != nil {
		t.Fatalf("file replaced before staging was deleted: %v", err)
	}
	if !bytes.Equal(got, replacement) {
		t.Fatalf("replaced file changed: %q", got)
	}
	if !slices.ContainsFunc(result.ManualActions, func(a string) bool {
		return strings.Contains(a, replaced) && strings.Contains(a, "manually")
	}) {
		t.Fatalf("no manual action for replaced agent file: %v", result.ManualActions)
	}
}

// I9: a user-authored rule identical to a managed triple belongs to the user;
// the injector deduplicates it, so uninstall must not delete it, while the
// managed rules that injection actually added are removed.
func TestPermissionUninstallKeepsUserRuleIdenticalToManagedRule(t *testing.T) {
	home := t.TempDir()
	svc, err := NewService(home, t.TempDir(), "dev")
	if err != nil {
		t.Fatal(err)
	}
	svc.snapshotter = stubSnapshotter{}
	adapter, ok := svc.registry.Get(model.AgentOpenCode)
	if !ok {
		t.Fatal("missing OpenCode adapter")
	}
	path := settingsTargets(home, adapter)[0]
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	doc := []byte(`{"permissions":[
  {"action": "shell", "resource": "*", "effect": "allow"},
  {"action": "read", "resource": "my-notes/**", "effect": "ask"}
]}` + "\n")
	if err := os.WriteFile(path, doc, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := permissions.InjectAtPath(path, adapter); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PartialUninstall([]model.AgentID{model.AgentOpenCode}, []model.ComponentID{model.ComponentPermission}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	root, err := filemerge.UnmarshalJSONObject(raw)
	if err != nil {
		t.Fatal(err)
	}
	rules, _ := root["permissions"].([]any)
	triples := map[string]bool{}
	for _, item := range rules {
		rule, _ := item.(map[string]any)
		triples[ruleTripleForTest(rule)] = true
	}
	if !triples["shell\x00*\x00allow"] {
		t.Fatalf("user-authored rule identical to a managed triple was removed: %s", raw)
	}
	if !triples["read\x00my-notes/**\x00ask"] {
		t.Fatalf("user-authored rule was removed: %s", raw)
	}
	for _, managed := range []string{
		"shell\x00ssh *\x00deny",
		"edit\x00**/.ssh/**\x00deny",
	} {
		if triples[managed] {
			t.Fatalf("managed native rule %q survived: %s", managed, raw)
		}
	}
	ledger := permissions.NativeRulesLedgerPath(path)
	if _, statErr := os.Lstat(ledger); !os.IsNotExist(statErr) {
		t.Fatalf("permission rules ledger survived uninstall: %v", statErr)
	}
}

// Regression: the legacy singular permission key is still cleaned for legacy
// documents, and unrelated settings are left intact.
func TestPermissionUninstallStillRemovesLegacyPermissionKey(t *testing.T) {
	home := t.TempDir()
	svc, err := NewService(home, t.TempDir(), "dev")
	if err != nil {
		t.Fatal(err)
	}
	svc.snapshotter = stubSnapshotter{}
	adapter, ok := svc.registry.Get(model.AgentOpenCode)
	if !ok {
		t.Fatal("missing OpenCode adapter")
	}
	path := settingsTargets(home, adapter)[0]
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	doc := []byte(`{"permission":{"bash":{"*":"allow"}},"theme":"custom"}` + "\n")
	if err := os.WriteFile(path, doc, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PartialUninstall([]model.AgentID{model.AgentOpenCode}, []model.ComponentID{model.ComponentPermission}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		t.Fatal(err)
	}
	if _, exists := root["permission"]; exists {
		t.Fatalf("legacy permission key survived: %s", raw)
	}
	if root["theme"] != "custom" {
		t.Fatalf("unrelated setting changed: %s", raw)
	}
}
