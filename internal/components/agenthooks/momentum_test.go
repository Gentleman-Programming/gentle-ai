package agenthooks

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

const momentumTail = " momentum hook --agent claude-code"

func installerCommand(agent model.AgentID, path string) string {
	return hookCommand(path, managedPrefix, momentumSuffix(agent))
}

func TestMomentumKeepsPersonalMatcher(t *testing.T) {
	personal := installerCommand(model.AgentClaudeCode, filepath.Join(t.TempDir(), "gentle-ai"))
	handler := map[string]any{"command": personal, "type": "command"}
	group := map[string]any{"matcher": "Bash", "hooks": []any{handler}}
	hooks := map[string]any{"PostToolUse": []any{group}}
	for _, want := range []bool{true, false} {
		changed, err := appendMomentumHooks(hooks, model.AgentClaudeCode)
		groups := hooks["PostToolUse"].([]any)
		if err != nil || changed != want || len(groups) != 2 || handler["command"] != personal || group["matcher"] != "Bash" {
			t.Fatalf("personal hook changed or required group missing: %v %v", groups, err)
		}
		managed := groups[1].(map[string]any)
		if managed["matcher"] != "^(TaskUpdate|TodoWrite)$" || !claudeHookListContains(groups[1:], "gentle-ai"+momentumTail) {
			t.Fatalf("wrong managed group: %v", managed)
		}
	}
}

func TestMomentumPreservesUnmarkedPins(t *testing.T) {
	const agent = model.AgentClaudeCode
	for _, prefix := range []string{"", "command "} {
		pin := prefix + "'" + filepath.ToSlash(filepath.Join(t.TempDir(), "gentle-ai")) + "'" + momentumTail
		handler := map[string]any{"type": "command", "command": pin}
		group := map[string]any{"hooks": []any{handler}}
		hooks := map[string]any{"Stop": []any{group}}
		for _, want := range []bool{true, false} {
			changed, err := appendMomentumHooks(hooks, agent)
			if err != nil || changed != want || len(hooks["Stop"].([]any)) != 1 || handler["command"] != pin || OwnsMomentumEntry(agent, "Stop", handler, group) {
				t.Errorf("personal pin %q changed, duplicated or claimed: %v %v", pin, hooks["Stop"], err)
			}
		}
	}
}

func TestMomentumMovesUnfilteredLegacyHandler(t *testing.T) {
	const agent = model.AgentClaudeCode
	legacy := map[string]any{"type": "command", "command": "gentle-ai" + momentumTail, "timeout": 8}
	other := map[string]any{"type": "command", "command": "echo keep"}
	group := map[string]any{"hooks": []any{legacy, other}}
	hooks := map[string]any{"PostToolUse": []any{group}}
	next := installerCommand(agent, filepath.Join(t.TempDir(), "gentle-ai"))
	for _, want := range []bool{true, false} {
		changed, err := reconcileMomentumHooks(hooks, agent, next)
		groups := hooks["PostToolUse"].([]any)
		if err != nil || changed != want || len(groups) != 2 || group["matcher"] != nil || len(group["hooks"].([]any)) != 1 || !claudeHookListContains(groups[:1], "echo keep") {
			t.Fatalf("shared group: %v %v", groups, err)
		}
		managed := groups[1].(map[string]any)
		items := managed["hooks"].([]any)
		if len(items) != 1 || managed["matcher"] != "^(TaskUpdate|TodoWrite)$" || !claudeHookListContains(groups[1:], next) || items[0].(map[string]any)["timeout"] != 8 {
			t.Fatalf("migration: %v", managed)
		}
	}
}

func TestMomentumMatchAllLegacy(t *testing.T) {
	const agent = model.AgentClaudeCode
	for _, matcher := range []string{"", "*"} {
		bare := map[string]any{"type": "command", "command": "gentle-ai" + momentumTail}
		group := map[string]any{"matcher": matcher, "hooks": []any{bare}}
		hooks := map[string]any{"PostToolUse": []any{group}}
		if !OwnsMomentumEntry(agent, "PostToolUse", bare, group) {
			t.Errorf("legacy cleanup missed matcher %q", matcher)
		}
		for _, want := range []bool{true, false} {
			changed, err := appendMomentumHooks(hooks, agent)
			groups := hooks["PostToolUse"].([]any)
			if err != nil || changed != want || len(groups) != 1 || groups[0].(map[string]any)["matcher"] != "^(TaskUpdate|TodoWrite)$" || !OwnsMomentumEntry(agent, "PostToolUse", bare, groups[0].(map[string]any)) {
				t.Errorf("matcher %q: %v %v", matcher, groups, err)
			}
		}
	}
}

func TestMomentumCustomHandlers(t *testing.T) {
	const agent = model.AgentClaudeCode
	personal := "'" + filepath.ToSlash(filepath.Join(t.TempDir(), "gentle-ai")) + "'" + momentumTail
	pinned := map[string]any{"command": personal, "type": "command", "timeout": 9}
	bare := map[string]any{"command": "gentle-ai" + momentumTail, "type": "command", "timeout": 8}
	other := map[string]any{"command": "echo keep", "type": "command"}
	stop := map[string]any{"hooks": []any{pinned}}
	pre := map[string]any{"hooks": []any{other, bare}}
	hooks := map[string]any{"Stop": []any{stop}, "PreToolUse": []any{pre}}
	next := installerCommand(agent, filepath.Join(t.TempDir(), "gentle-ai"))
	for _, changed := range []bool{true, false} {
		if got, err := reconcileMomentumHooks(hooks, agent, next); err != nil || got != changed {
			t.Fatalf("sync: %v %v", got, err)
		}
	}
	if len(hooks["Stop"].([]any)) != 1 || pinned["command"] != personal || pinned["timeout"] != 9 || OwnsMomentumEntry(agent, "Stop", pinned, stop) {
		t.Error("custom pin replaced, duplicated or marked for removal")
	}
	if bare["command"] != next || !OwnsMomentumEntry(agent, "PreToolUse", bare, pre) {
		t.Errorf("lost managed migration: %v", bare)
	}
	moved := installerCommand(agent, filepath.Join(t.TempDir(), "second install", "gentle-ai"))
	if changed, err := reconcileMomentumHooks(hooks, agent, moved); err != nil || !changed {
		t.Fatalf("relocation: %v %v", changed, err)
	}
	if pinned["command"] != personal || OwnsMomentumEntry(agent, "Stop", pinned, stop) {
		t.Fatal("personal pin adopted during relocation")
	}
	if len(hooks["PreToolUse"].([]any)) != 1 || bare["command"] != moved || bare["timeout"] != 8 || !OwnsMomentumEntry(agent, "PreToolUse", bare, pre) || other["command"] != "echo keep" {
		t.Error("shared hook duplicated or customized settings lost")
	}
}

func TestMomentumPersonalTaskCoverage(t *testing.T) {
	path := filepath.ToSlash(filepath.Join(t.TempDir(), "gentle-ai"))
	pin := "'" + path + "'" + momentumTail
	settings := filepath.Join(t.TempDir(), "settings.json")
	for _, matcher := range []string{"", "*", "absent"} {
		handler := map[string]any{"type": "command", "command": pin}
		group := map[string]any{"hooks": []any{handler}}
		if matcher != "absent" {
			group["matcher"] = matcher
		}
		hooks := map[string]any{"PostToolUse": []any{group}}
		if _, err := appendMomentumHooks(hooks, model.AgentClaudeCode); err != nil || len(hooks["PostToolUse"].([]any)) != 1 || OwnsMomentumEntry(model.AgentClaudeCode, "PostToolUse", handler, group) {
			t.Errorf("personal coverage %q: %v %v", matcher, hooks["PostToolUse"], err)
		}
	}
	data := `{"hooks":{"PostToolUse":[{"hooks":[{"type":"command","command":"` + pin + `"}]}]}}`
	if err := os.WriteFile(settings, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	if got := MissingClaudeMomentumPins(settings); len(got) != 1 || got[0] != path {
		t.Errorf("missing pin: %v", got)
	}
	if err := os.WriteFile(path, nil, 0700); err != nil {
		t.Fatal(err)
	}
	if got := MissingClaudeMomentumPins(settings); len(got) != 0 {
		t.Errorf("restored pin: %v", got)
	}
}

func TestMomentumRejectsSharedBinding(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "gentle-ai")
	if err := os.WriteFile(exe, nil, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, os.ModeSticky|0777); err != nil {
		t.Fatal(err)
	}
	if got := bindingCommand(model.AgentClaudeCode, exe); got != "gentle-ai"+momentumTail {
		t.Fatalf("shared path persisted: %q", got)
	}
	if !OwnsMomentumHook(model.AgentClaudeCode, "Stop", installerCommand(model.AgentClaudeCode, exe)) {
		t.Fatal("cleanup lost historical ownership")
	}
}

func TestMomentumRelocatesInstaller(t *testing.T) {
	const agent = model.AgentClaudeCode
	dir := filepath.Join(t.TempDir(), "user's tools")
	exe := filepath.Join(dir, "gentle-ai")
	expected := "GENTLE_AI_MOMENTUM_MANAGED=1 '" + strings.ReplaceAll(filepath.ToSlash(exe), "'", `'\''`) + "'" + momentumTail
	if !OwnsMomentumHook(agent, "Stop", expected) {
		t.Fatalf("unrecognized installed command %q", expected)
	}
	for _, foreign := range []string{"echo " + expected, expected + " extra", "'/another/tool'" + momentumTail} {
		if OwnsMomentumHook(agent, "Stop", foreign) {
			t.Fatalf("foreign: %s", foreign)
		}
	}
	home := t.TempDir()
	adapter, path := hookSettingsPath(t, home, agent)
	seed := `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"` + expected + `"}]}],"Interrupt":[{"hooks":[{"type":"command","command":"gentle-ai` + momentumTail + `"}]}]}}`
	if err := os.WriteFile(path, []byte(strings.ReplaceAll(seed, `\`, `\\`)), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := InstallRetainedClaudeHooks(home, adapter); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || strings.Count(string(data), momentumTail) != 8 || strings.Contains(string(data), "s tools/gentle-ai") {
		t.Fatalf("migration: %s %v", data, err)
	}
}
