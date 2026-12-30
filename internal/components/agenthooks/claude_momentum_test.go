package agenthooks

import (
	"os"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/components/filemerge"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

func TestClaudeTodoToolsDefault(t *testing.T) {
	for _, tt := range []struct {
		name, seed string
		workspace  bool
		want       any
	}{
		{"global", `{"env":{"OTHER":"keep"}}`, false, "1"},
		{"explicit", `{"env":{"OTHER":"keep","CLAUDE_CODE_ENABLE_TODO_TOOLS":"0"}}`, false, "0"},
		{"workspace", `{"env":{"OTHER":"keep"}}`, true, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			home := t.TempDir()
			adapter, path := hookSettingsPath(t, home, model.AgentClaudeCode)
			install := InstallRetainedClaudeHooks
			if tt.workspace {
				install = InstallWorkspaceClaudeHooks
			}
			seed := "// personal settings\n" + tt.seed
			if err := os.WriteFile(path, []byte(seed), 0o644); err != nil {
				t.Fatal(err)
			}
			if result, err := install(home, adapter); err != nil || !result.Changed {
				t.Fatalf("install: %+v %v", result, err)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			root, err := filemerge.UnmarshalJSONObject(data)
			if err != nil || !strings.HasPrefix(string(data), "// personal settings\n") {
				t.Fatalf("JSONC not preserved: %v\n%s", err, data)
			}
			env, _ := root["env"].(map[string]any)
			if env["OTHER"] != "keep" || env["CLAUDE_CODE_ENABLE_TODO_TOOLS"] != tt.want {
				t.Fatalf("unexpected env: %v", env)
			}
		})
	}
}
