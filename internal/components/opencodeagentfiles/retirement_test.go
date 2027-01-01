package opencodeagentfiles

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/agents/opencode"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/filemerge"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/opencodeagents"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
	opencodeconfig "github.com/gentleman-programming/gentle-ai/v5/internal/opencode"
)

func writeTestSettings(t *testing.T, path string, root map[string]any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	data, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func readTestSettings(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		t.Fatal(err)
	}
	return root
}

func managedTestEntry(t *testing.T, name string) map[string]any {
	t.Helper()
	entry, err := opencodeagents.NativeEntryByName(model.AgentOpenCode, name)
	if err != nil {
		t.Fatal(err)
	}
	return entry
}

// S8: a user-authored definition that merely wears the managed shape must be
// preserved; hidden + a non-empty system + a permissions array is not proof of
// ownership.
func TestRemoveManagedAgentsPreservesUserAuthoredNativeEntry(t *testing.T) {
	settingsPath := filepath.Join(t.TempDir(), "opencode.json")
	userEntry := map[string]any{
		"hidden":      true,
		"system":      "My worker instructions",
		"permissions": []any{},
	}
	writeTestSettings(t, settingsPath, map[string]any{
		"agents": map[string]any{"gentle-ai-worker": userEntry},
	})

	changed, err := RemoveManagedAgentsFromSettings(settingsPath, nil)
	if err != nil {
		t.Fatalf("RemoveManagedAgentsFromSettings: %v", err)
	}
	if changed {
		t.Fatal("user-authored native entry was reported as migrated")
	}
	got := readTestSettings(t, settingsPath)
	agents, _ := got["agents"].(map[string]any)
	if _, ok := agents["gentle-ai-worker"]; !ok {
		t.Fatal("user-authored native entry was deleted")
	}
}

// S7: a genuine managed entry's model/variant pins travel into the emitted
// agent file; the entry is still retired from settings.
func TestInstallCarriesModelAndVariantIntoAgentFile(t *testing.T) {
	home := t.TempDir()
	settingsPath := filepath.Join(home, "opencode.json")
	entry := managedTestEntry(t, "gentle-ai-worker")
	entry["model"] = "local/worker"
	entry["variant"] = "fast"
	writeTestSettings(t, settingsPath, map[string]any{
		"agents": map[string]any{"gentle-ai-worker": entry},
	})

	adapter := opencode.NewAdapter()
	if _, err := Install(home, adapter, settingsPath); err != nil {
		t.Fatalf("Install: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(adapter.SubAgentsDir(home), "gentle-ai-worker.md"))
	if err != nil {
		t.Fatal(err)
	}
	content := string(data)
	if !strings.Contains(content, `model: "local/worker"`) {
		t.Fatalf("rendered agent file lost the model pin:\n%s", content)
	}
	if !strings.Contains(content, `variant: "fast"`) {
		t.Fatalf("rendered agent file lost the variant pin:\n%s", content)
	}
	got := readTestSettings(t, settingsPath)
	agents, _ := got["agents"].(map[string]any)
	if _, ok := agents["gentle-ai-worker"]; ok {
		t.Fatal("managed settings entry with pins was not retired")
	}

	// Repeated installs must not drop pins once the settings entry is gone.
	for i := 2; i <= 3; i++ {
		if _, err := Install(home, adapter, settingsPath); err != nil {
			t.Fatalf("Install %d: %v", i, err)
		}
		data, err = os.ReadFile(filepath.Join(adapter.SubAgentsDir(home), "gentle-ai-worker.md"))
		if err != nil {
			t.Fatal(err)
		}
		content = string(data)
		if !strings.Contains(content, `model: "local/worker"`) || !strings.Contains(content, `variant: "fast"`) {
			t.Fatalf("install %d dropped the pins:\n%s", i, content)
		}
	}
}

// S7: an expanded (object-form) model pin keeps its provider, model and
// variant in the emitted agent file, including after the settings entry is
// retired on the following installs.
func TestInstallCarriesObjectFormModelPinIntoAgentFile(t *testing.T) {
	home := t.TempDir()
	settingsPath := filepath.Join(home, "opencode.json")
	entry := managedTestEntry(t, "gentle-ai-worker")
	entry["model"] = map[string]any{
		"providerID": "local",
		"model":      "worker",
		"variant":    "fast",
	}
	writeTestSettings(t, settingsPath, map[string]any{
		"agents": map[string]any{"gentle-ai-worker": entry},
	})

	adapter := opencode.NewAdapter()
	for i := 1; i <= 3; i++ {
		if _, err := Install(home, adapter, settingsPath); err != nil {
			t.Fatalf("Install %d: %v", i, err)
		}
		data, err := os.ReadFile(filepath.Join(adapter.SubAgentsDir(home), "gentle-ai-worker.md"))
		if err != nil {
			t.Fatal(err)
		}
		content := string(data)
		if !strings.Contains(content, `model: "local/worker"`) {
			t.Fatalf("install %d: object-form model pin lost:\n%s", i, content)
		}
		if !strings.Contains(content, `variant: "fast"`) {
			t.Fatalf("install %d: object-form variant pin lost:\n%s", i, content)
		}
	}
}

// S7: an object-form pin without a variant must not invent one.
func TestInstallObjectFormModelPinWithoutVariant(t *testing.T) {
	home := t.TempDir()
	settingsPath := filepath.Join(home, "opencode.json")
	entry := managedTestEntry(t, "gentle-ai-worker")
	entry["model"] = map[string]any{"providerID": "local", "model": "worker"}
	writeTestSettings(t, settingsPath, map[string]any{
		"agents": map[string]any{"gentle-ai-worker": entry},
	})

	adapter := opencode.NewAdapter()
	if _, err := Install(home, adapter, settingsPath); err != nil {
		t.Fatalf("Install: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(adapter.SubAgentsDir(home), "gentle-ai-worker.md"))
	if err != nil {
		t.Fatal(err)
	}
	content := string(data)
	if !strings.Contains(content, `model: "local/worker"`) {
		t.Fatalf("object-form model pin lost:\n%s", content)
	}
	if strings.Contains(testFrontmatter(content), "variant:") {
		t.Fatalf("variant invented for a pin without one:\n%s", testFrontmatter(content))
	}
}

// A5: model assignment writes a pins-only native entry before file
// publication. Migration must carry its selector into the agent file.
func TestInstallCarriesPinsOnlyAssignmentEntryIntoAgentFile(t *testing.T) {
	home := t.TempDir()
	settingsPath := filepath.Join(home, "opencode.json")
	writeTestSettings(t, settingsPath, map[string]any{
		"providers": map[string]any{},
		"agents": map[string]any{
			"gentle-ai-worker": map[string]any{"model": "local/worker#fast"},
		},
	})

	adapter := opencode.NewAdapter()
	for i := 1; i <= 2; i++ {
		if _, err := Install(home, adapter, settingsPath); err != nil {
			t.Fatalf("Install %d: %v", i, err)
		}
		data, err := os.ReadFile(filepath.Join(adapter.SubAgentsDir(home), "gentle-ai-worker.md"))
		if err != nil {
			t.Fatal(err)
		}
		content := string(data)
		if !strings.Contains(content, `model: "local/worker"`) {
			t.Fatalf("install %d: pins-only assignment lost the model pin:\n%s", i, content)
		}
		if !strings.Contains(content, `variant: "fast"`) {
			t.Fatalf("install %d: pins-only assignment lost the variant pin:\n%s", i, content)
		}
	}
}

// I4: legacy managed definitions ship hidden:false for gentle-ai-* roles.
// Ownership recognition must reach Shape rather than gating on hidden.
func TestRemoveManagedAgentsRetiresLegacyEntryWithHiddenFalse(t *testing.T) {
	var spec opencodeagents.Spec
	for _, candidate := range opencodeagents.Parity(model.AgentOpenCode) {
		if candidate.Name == "gentle-ai-worker" {
			spec = candidate
			break
		}
	}
	entry, err := opencodeagents.Entry(spec)
	if err != nil {
		t.Fatal(err)
	}
	if hidden, _ := entry["hidden"].(bool); hidden {
		t.Fatal("fixture expected hidden:false for gentle-ai-worker")
	}
	if !isManagedAgentEntry(model.AgentOpenCode, "gentle-ai-worker", entry) {
		t.Fatal("legacy managed definition with hidden:false was not recognized")
	}

	settingsPath := filepath.Join(t.TempDir(), "opencode.json")
	writeTestSettings(t, settingsPath, map[string]any{
		"providers": map[string]any{},
		"agent": map[string]any{
			"gentle-ai-worker": entry,
			"custom-worker":    map[string]any{"prompt": "mine", "permission": map[string]any{}},
		},
	})
	changed, err := RemoveManagedAgentsFromSettings(settingsPath, nil)
	if err != nil {
		t.Fatalf("RemoveManagedAgentsFromSettings: %v", err)
	}
	if !changed {
		t.Fatal("legacy managed definition was not retired")
	}
	got := readTestSettings(t, settingsPath)
	singular, _ := got["agent"].(map[string]any)
	if _, ok := singular["gentle-ai-worker"]; ok {
		t.Fatal("legacy managed definition survived retirement")
	}
	if _, ok := singular["custom-worker"]; !ok {
		t.Fatal("user-authored legacy definition was dropped")
	}
}

func testFrontmatter(content string) string {
	if !strings.HasPrefix(content, "---\n") {
		return ""
	}
	end := strings.Index(content[4:], "\n---")
	if end < 0 {
		return ""
	}
	return content[4 : 4+end]
}

// S3: on a native document the singular `agent` map is visited too, so an
// earlier unmarked managed definition cannot remain beside the new file.
func TestRemoveManagedAgentsRetiresSingularMapOnNativeDocument(t *testing.T) {
	settingsPath := filepath.Join(t.TempDir(), "opencode.json")
	writeTestSettings(t, settingsPath, map[string]any{
		"permissions": []any{},
		"agent": map[string]any{
			"jd-fix-agent": managedTestEntry(t, "jd-fix-agent"),
			"gentle-orchestrator": map[string]any{
				"mode":   "primary",
				"prompt": "{file:./AGENTS.md}",
				"hidden": false,
				"agent":  map[string]any{"permission": map[string]any{"task": "deny"}},
			},
		},
		"agents": map[string]any{"general": map[string]any{"description": "user-owned"}},
	})

	changed, err := RemoveManagedAgentsFromSettings(settingsPath, nil)
	if err != nil {
		t.Fatalf("RemoveManagedAgentsFromSettings: %v", err)
	}
	if !changed {
		t.Fatal("stale singular-map definition was not retired")
	}
	got := readTestSettings(t, settingsPath)
	singular, _ := got["agent"].(map[string]any)
	if _, ok := singular["jd-fix-agent"]; ok {
		t.Fatal("stale singular-map definition survived retirement")
	}
	if _, ok := singular["gentle-orchestrator"]; !ok {
		t.Fatal("non-manifest singular-map entry was dropped")
	}
}

// Existing behaviour: a genuine managed entry in the plural map (here a
// non-parity role, which needs the exact-template check) is still retired.
func TestRemoveManagedAgentsRetiresGenuinePluralEntry(t *testing.T) {
	settingsPath := filepath.Join(t.TempDir(), "opencode.json")
	writeTestSettings(t, settingsPath, map[string]any{
		"agents": map[string]any{
			"review-validator": managedTestEntry(t, "review-validator"),
			"general":          map[string]any{"description": "user-owned"},
		},
	})

	changed, err := RemoveManagedAgentsFromSettings(settingsPath, nil)
	if err != nil {
		t.Fatalf("RemoveManagedAgentsFromSettings: %v", err)
	}
	if !changed {
		t.Fatal("genuine managed plural entry was not retired")
	}
	got := readTestSettings(t, settingsPath)
	agents, _ := got["agents"].(map[string]any)
	if _, ok := agents["review-validator"]; ok {
		t.Fatal("genuine managed plural entry survived retirement")
	}
	if _, ok := agents["general"]; !ok {
		t.Fatal("user-owned agent was dropped from the plural map")
	}
}

// A4/I11: retiring the last managed settings entry on a native JSONC document
// must leave a stable root authority marker behind so later writes and restore
// reads do not switch to a competing opencode.json.
func TestInstallKeepsSettingsAuthorityMarkerOnNativeJSONC(t *testing.T) {
	home := t.TempDir()
	settingsPath := filepath.Join(home, "opencode.jsonc")
	entry, err := json.Marshal(managedTestEntry(t, "gentle-ai-worker"))
	if err != nil {
		t.Fatal(err)
	}
	content := `{
  // User-owned comment above permissions.
  "permissions": [],
  "agents": {
    "gentle-ai-worker": ` + string(entry) + `,
    "custom": {"description": "user-owned"},
  },
}`
	if err := os.WriteFile(settingsPath, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	adapter := opencode.NewAdapter()
	if _, err := Install(home, adapter, settingsPath); err != nil {
		t.Fatalf("Install: %v", err)
	}
	data, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	got := string(data)
	if !strings.Contains(got, `"__gentle_ai_settings_authority": true`) {
		t.Fatalf("native settings lost the authority marker:\n%s", got)
	}
	if !strings.Contains(got, "// User-owned comment above permissions.") {
		t.Fatalf("Install dropped the user comment:\n%s", got)
	}
	root, err := filemerge.UnmarshalJSONObject(data)
	if err != nil {
		t.Fatalf("merged JSONC is unparseable: %v", err)
	}
	if root[opencodeconfig.SettingsAuthorityMarker] != true {
		t.Fatalf("authority marker = %v, want true", root[opencodeconfig.SettingsAuthorityMarker])
	}
	agents, _ := root["agents"].(map[string]any)
	if _, ok := agents["gentle-ai-worker"]; ok {
		t.Fatal("managed settings entry survived retirement")
	}
	if _, ok := agents["custom"]; !ok {
		t.Fatal("user-owned settings entry was dropped")
	}

	// Reinjection on the migrated document is byte-idempotent.
	if _, err := Install(home, adapter, settingsPath); err != nil {
		t.Fatalf("second Install: %v", err)
	}
	again, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(again) != got {
		t.Fatalf("second Install changed the settings document:\n%s\nwant:\n%s", again, got)
	}
}

// A4/I11: the authority marker is native-only; legacy V1 documents keep their
// original shape so a V1 host is not handed a V2-only root key.
func TestRemoveManagedAgentsLeavesLegacyDocumentUnmarked(t *testing.T) {
	settingsPath := filepath.Join(t.TempDir(), "opencode.json")
	var spec opencodeagents.Spec
	for _, candidate := range opencodeagents.Parity(model.AgentOpenCode) {
		if candidate.Name == "gentle-ai-worker" {
			spec = candidate
			break
		}
	}
	entry, err := opencodeagents.Entry(spec)
	if err != nil {
		t.Fatal(err)
	}
	writeTestSettings(t, settingsPath, map[string]any{
		"agent": map[string]any{"gentle-ai-worker": entry},
	})

	if _, err := RemoveManagedAgentsFromSettings(settingsPath, nil); err != nil {
		t.Fatalf("RemoveManagedAgentsFromSettings: %v", err)
	}
	root := readTestSettings(t, settingsPath)
	if _, ok := root[opencodeconfig.SettingsAuthorityMarker]; ok {
		t.Fatal("legacy settings document received the native authority marker")
	}
}
