package agenthooks

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/agents"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

func TestInstallCodexTelemetryPlan(t *testing.T) {
	adapter, err := agents.NewAdapter(model.AgentCodex)
	if err != nil {
		t.Fatal(err)
	}
	const trust = "# native trust\n[hooks.state.'user-hook']\ntrusted_hash = 'keep' # untouched\n"
	for _, tc := range []struct{ name, before, after string }{
		{"trust", trust, trust + "\n[tools.update_plan]\nenabled = true\n"},
		{"table", "[tools.update_plan] # mine\nother = 1\n" + trust, "[tools.update_plan] # mine\nenabled = true\nother = 1\n" + trust},
		{"header comment ending in brace", "[tools.update_plan] # {\n", "[tools.update_plan] # {\nenabled = true\n"},
		{"dotted", "tools.update_plan.other = 1\n", "tools.update_plan.enabled = true\ntools.update_plan.other = 1\n"},
		{"inline", "tools = { update_plan = { other = 1 } } # mine\n", "tools = { update_plan = { enabled = true, other = 1 } } # mine\n"},
		{"inline tools", "tools = {}\n", "tools = { update_plan.enabled = true }\n"},
		{"false", "[tools.update_plan]\nenabled = false # mine\n" + trust, ""},
		{"dotted false", "tools.update_plan.enabled = false\n", ""},
		{"inline true", "tools = { update_plan = { enabled = true } }\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, dir := t.TempDir(), t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			t.Setenv("CODEX_HOME", dir)
			dir, err := filepath.EvalSymlinks(dir)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "config.toml")
			if _, err := InstallCodexTelemetry(home, adapter); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(tc.before), 0600); err != nil {
				t.Fatal(err)
			}
			result, err := InstallCodexTelemetry(home, adapter)
			want := tc.after
			if err != nil || result.Changed != (want != "") || (result.Changed && !slices.Equal(result.Files, []string{path})) {
				t.Fatalf("sync = %+v, %v", result, err)
			}
			if want == "" {
				want = tc.before
			}
			if again, err := InstallCodexTelemetry(home, adapter); err != nil || again.Changed {
				t.Fatalf("repeat = %+v, %v", again, err)
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != want {
				t.Fatalf("config = %q, want %q, %v", got, want, err)
			}
			if _, err := os.Stat(filepath.Join(home, ".codex")); !os.IsNotExist(err) {
				t.Fatalf("default home touched: %v", err)
			}
		})
	}
}

func TestInstallCodexTelemetryLeavesLinkedConfigAlone(t *testing.T) {
	adapter, err := agents.NewAdapter(model.AgentCodex)
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	dir := adapter.GlobalConfigDir(home)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(home, "target")
	const content = "[tools.update_plan]\nenabled=false\n"
	if err := os.WriteFile(target, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.toml")
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	for _, changed := range []bool{true, false} {
		if result, err := InstallCodexTelemetry(home, adapter); err != nil || result.Changed != changed || slices.Contains(result.Files, path) {
			t.Fatalf("install: %+v, %v", result, err)
		}
		if got, err := os.Readlink(path); err != nil || got != target {
			t.Fatalf("link changed: %q, %v", got, err)
		}
		if got, err := os.ReadFile(target); err != nil || string(got) != content {
			t.Fatalf("config changed: %q, %v", got, err)
		}
		if got, err := os.ReadFile(filepath.Join(dir, "hooks.json")); err != nil || strings.Count(string(got), " momentum hook --agent codex") != 5 {
			t.Fatalf("hooks: %s, %v", got, err)
		}
	}
}

func TestInstallCodexTelemetryRejectsUnsafeConfig(t *testing.T) {
	adapter, err := agents.NewAdapter(model.AgentCodex)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, content string }{
		{"malformed", "[broken"}, {"wrong shape", "tools.update_plan = false"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			dir := adapter.GlobalConfigDir(home)
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "config.toml")
			if err := os.WriteFile(path, []byte(tc.content), 0600); err != nil {
				t.Fatal(err)
			}
			if result, err := InstallCodexTelemetry(home, adapter); err == nil || result.Changed {
				t.Fatalf("result = %+v, %v", result, err)
			}
			if _, err := os.Lstat(filepath.Join(dir, "hooks.json")); !os.IsNotExist(err) {
				t.Fatalf("hooks changed: %v", err)
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != tc.content {
				t.Fatalf("config changed: %q, %v", got, err)
			}
		})
	}
}
