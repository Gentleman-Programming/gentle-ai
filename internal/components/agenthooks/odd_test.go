package agenthooks

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

func TestODDClaudeRequiresSynchronousCoverage(t *testing.T) {
	const cmd = "gentle-ai odd hook --agent claude-code"
	const managed = `{"matcher":"^(Agent|Task)$","hooks":[{"type":"command","command":"GENTLE_AI_ODD_MANAGED=1 ` + cmd + `","timeout":10}]}`
	for name, personal := range map[string]string{
		"unmarked": `{"matcher":"^(Agent|Task)$","hooks":[{"type":"command","command":"` + cmd + `","timeout":10}]}`,
		"async":    `{"matcher":"^(Agent|Task)$","hooks":[{"type":"command","command":"` + cmd + `","async":true}]}`,
		"partial":  `{"matcher":"^Agent$","hooks":[{"type":"command","command":"` + cmd + `","timeout":10}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			adapter, path := hookSettingsPath(t, home, model.AgentClaudeCode)
			if err := os.WriteFile(path, []byte(`{"hooks":{"PreToolUse":[`+personal+`]}}`), 0644); err != nil {
				t.Fatal(err)
			}
			for i := range 2 {
				if result, err := InstallRetainedClaudeHooks(home, adapter); err != nil || result.Changed != (i == 0) {
					t.Fatalf("install %d: %+v %v", i+1, result, err)
				}
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var settings struct {
				Hooks struct{ PreToolUse []json.RawMessage }
			}
			if err := json.Unmarshal(data, &settings); err != nil {
				t.Fatal(err)
			}
			var got, want []any
			for _, group := range settings.Hooks.PreToolUse {
				if strings.Contains(string(group), cmd) {
					var entry any
					if err := json.Unmarshal(group, &entry); err != nil {
						t.Fatal(err)
					}
					got = append(got, entry)
				}
			}
			if err := json.Unmarshal([]byte("["+personal+","+managed+"]"), &want); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("PreToolUse ODD groups = %v, want %v", got, want)
			}
		})
	}
}

func TestODDClaudeRebind(t *testing.T) {
	home := t.TempDir()
	adapter, path := hookSettingsPath(t, home, model.AgentClaudeCode)
	old := filepath.ToSlash(filepath.Join(home, "old", "gentle-ai"))
	seed := `{"hooks":{"PreToolUse":[{"matcher":"^(Agent|Task)$","hooks":[{"type":"command","command":"GENTLE_AI_ODD_MANAGED=1 '` + old + `' odd hook --agent claude-code","timeout":10},{"type":"command","command":"echo keep"}]}]}}`
	if err := os.WriteFile(path, []byte(seed), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := InstallRetainedClaudeHooks(home, adapter); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "/old/") || strings.Count(string(b), "gentle-ai odd hook --agent claude-code") != 3 || strings.Count(string(b), "echo keep") != 1 {
		t.Fatalf("incorrect update: %s", b)
	}
}
