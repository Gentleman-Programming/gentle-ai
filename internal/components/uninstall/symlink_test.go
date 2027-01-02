package uninstall

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/agents"
	"github.com/gentleman-programming/gentle-ai/v5/internal/backup"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/legacyassets"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
	"github.com/gentleman-programming/gentle-ai/v5/internal/state"
)

func linkedFile(t *testing.T, target, link, content string) {
	t.Helper()
	for _, dir := range []string{filepath.Dir(target), filepath.Dir(link)} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(target, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
}

// Issue #306: uninstall cleans the file behind a symlinked config and keeps the
// link usable even when nothing but managed content was in it.
func TestUninstallRewritesThroughSymlink(t *testing.T) {
	const section = "<!-- gentle-ai:persona -->\nmanaged\n<!-- /gentle-ai:persona -->\n"
	markdown := func(path string) operation {
		return rewriteMarkdownFile(path, func(content string) (string, bool) { return removeMarkdownSections(content, "persona") })
	}
	settings := func(path string) operation { return rewriteJSONFile(path, jsonPath{"outputStyle"}) }
	for _, tc := range []struct {
		name, content, want string
		op                  func(string) operation
	}{
		{"keeps.md", "# mine\n\n" + section, "# mine", markdown},
		{"empties.md", section, "", markdown},
		{"empties.json", `{"outputStyle":"Neutral"}`, "{}", settings},
		{"empties.json -> no extension", `{"outputStyle":"Neutral"}`, "{}", settings},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			name, _, bare := strings.Cut(tc.name, " -> ")
			target := filepath.Join(home, "dotfiles", name)
			if bare {
				target = filepath.Join(home, "dotfiles", "settings")
			}
			link := filepath.Join(home, ".claude", name)
			linkedFile(t, target, link, tc.content)
			svc := &Service{homeDir: home, workspaceDir: t.TempDir()}
			changed, removed, err := svc.applyOperation(tc.op(link))
			if err != nil || !changed || removed {
				t.Fatalf("apply = %v, %v, %v; want changed and not removed", changed, removed, err)
			}
			if got, err := os.Readlink(link); err != nil || got != target {
				t.Fatalf("link = %q, %v", got, err)
			}
			if got, err := os.ReadFile(target); err != nil || strings.TrimSpace(string(got)) != tc.want {
				t.Fatalf("target = %q, %v; want %q", got, err, tc.want)
			}
			if info, err := os.Stat(target); err != nil || filepath.Separator == '/' && info.Mode().Perm() != 0o600 {
				t.Fatalf("target mode = %v, %v; want 0600", info, err)
			}
		})
	}
}

// Running uninstall from inside an agent directory must not turn that directory
// into the boundary for the user's own links.
func TestUninstallFromAgentDirectoryFollowsHomeSymlink(t *testing.T) {
	home := t.TempDir()
	target := filepath.Join(home, "dotfiles", "CLAUDE.md")
	link := filepath.Join(home, ".claude", "CLAUDE.md")
	linkedFile(t, target, link, "# mine\n\n<!-- gentle-ai:persona -->\nmanaged\n<!-- /gentle-ai:persona -->\n")
	svc, err := NewService(home, filepath.Join(home, ".claude"), "dev")
	if err != nil {
		t.Fatal(err)
	}
	plan, err := svc.buildPlan([]model.AgentID{model.AgentClaudeCode}, allManagedComponents)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.executePlan(plan, nil); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(target); err != nil || strings.TrimSpace(string(got)) != "# mine" {
		t.Fatalf("target = %q, %v; want only user text", got, err)
	}
}

// A link committed to a project must not reach the user's home files.
func TestUninstallRefusesWorkspaceSymlinkIntoHome(t *testing.T) {
	home := t.TempDir()
	workspace := filepath.Join(home, "work", "repo")
	target := filepath.Join(home, ".private.json")
	link := filepath.Join(workspace, ".mcp.json")
	const content = `{"mcpServers":{"context7":{"type":"http","url":"https://mcp.context7.com/mcp"}}}`
	linkedFile(t, target, link, content)
	svc, err := NewService(home, workspace, "dev")
	if err != nil {
		t.Fatal(err)
	}
	plan, err := svc.buildPlan([]model.AgentID{model.AgentClaudeCode}, allManagedComponents)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.executePlan(plan, nil); err == nil || !strings.Contains(err.Error(), "is outside") {
		t.Fatalf("error = %v; want containment refusal", err)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != content {
		t.Fatalf("target changed: %q, %v", got, err)
	}
}

// Legacy Antigravity cleanup excludes links from its backup, so it must not
// edit their targets either.
func TestUninstallKeepsExcludedAntigravityLegacyLink(t *testing.T) {
	// Resolved, so the link itself is what keeps the file out of reach.
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(home, ".gemini", "antigravity-cli")
	target := filepath.Join(root, "private-settings.json")
	link := filepath.Join(root, "mcp_config.json")
	const content = `{"mcpServers":{"context7":{"serverUrl":"https://mcp.context7.com/mcp"}}}`
	linkedFile(t, target, link, content)
	ops, targets, err := guardAntigravityLegacyOperations(root, []operation{rewriteJSONFile(link, jsonPath{"mcpServers", "context7"})}, []string{link})
	if err != nil || len(targets) != 0 {
		t.Fatalf("targets = %v, %v; want the link excluded", targets, err)
	}
	if changed, _, err := (&Service{homeDir: home}).applyOperation(ops[0]); err != nil || changed {
		t.Fatalf("changed = %v, %v; want a no-op", changed, err)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != content {
		t.Fatalf("target changed: %q, %v", got, err)
	}
}

// OpenCode and Kilocode settings must be regular files for every command.
func TestUninstallRefusesLinkedOpenCodeSettings(t *testing.T) {
	for _, name := range []string{"opencode.json", "opencode.jsonc"} {
		home := t.TempDir()
		target := filepath.Join(home, "dotfiles", "settings.json")
		link := filepath.Join(home, ".config", "opencode", name)
		const content = `{"permission":{"bash":"ask"}}`
		linkedFile(t, target, link, content)
		_, _, err := (&Service{homeDir: home}).applyOperation(rewriteJSONFile(link, jsonPath{"permission"}))
		if err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("%s: error = %v; want refusal", name, err)
		}
		if got, err := os.ReadFile(target); err != nil || string(got) != content {
			t.Fatalf("%s: target changed: %q, %v", name, got, err)
		}
	}
}

// changingSnapshotter runs change right after the backup is taken.
type changingSnapshotter struct {
	Snapshotter
	change func()
}

func (s changingSnapshotter) Create(dir string, paths []string) (backup.Manifest, error) {
	manifest, err := s.Snapshotter.Create(dir, paths)
	s.change()
	return manifest, err
}

// Uninstall edits only files its backup holds, so a path that leads to another
// file after the backup is refused.
func TestUninstallRefusesPathChangedAfterBackup(t *testing.T) {
	const content = "# mine\n\n<!-- gentle-ai:persona -->\nmanaged\n<!-- /gentle-ai:persona -->\n"
	for _, tc := range []struct {
		name            string
		wasLink, isLink bool
	}{
		{"link retargeted", true, true},
		{"link replaced by a file", true, false},
		{"file replaced by a link", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			prompt := filepath.Join(home, ".claude", "CLAUDE.md")
			other := filepath.Join(home, "other.md")
			linkedFile(t, filepath.Join(home, "dotfiles", "CLAUDE.md"), prompt, content)
			write := func(path string) {
				t.Helper()
				if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			remove := func() {
				t.Helper()
				if err := os.Remove(prompt); err != nil {
					t.Fatal(err)
				}
			}
			write(other)
			if !tc.wasLink {
				remove()
				write(prompt)
			}
			svc, err := NewService(home, t.TempDir(), "dev")
			if err != nil {
				t.Fatal(err)
			}
			svc.snapshotter = changingSnapshotter{svc.snapshotter, func() {
				remove()
				if !tc.isLink {
					write(prompt)
				} else if err := os.Symlink(other, prompt); err != nil {
					t.Fatal(err)
				}
			}}
			plan, err := svc.buildPlan([]model.AgentID{model.AgentClaudeCode}, allManagedComponents)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := svc.executePlan(plan, nil); err == nil || !strings.Contains(err.Error(), "changed after the backup") {
				t.Fatalf("error = %v; want refusal", err)
			}
			if got, err := os.ReadFile(prompt); err != nil || string(got) != content {
				t.Fatalf("unrecorded file changed: %q, %v", got, err)
			}
		})
	}
}

// Cleanups that write outside the queued operations follow the same rule: a
// prompt the backup did not record is refused, and stays as it is on disk.
func TestUninstallDirectCleanupsRefuseUnrecordedPrompt(t *testing.T) {
	const piBlock = "# mine\n\n<!-- gentle-ai:persona -->\nmanaged\n<!-- /gentle-ai:persona -->\n"
	for _, tc := range []struct {
		name   string
		agent  model.AgentID
		before string // the prompt at backup time: "link", "file", "directory" (a link to one), "dangling" or "sdd" (a link, and a retired SDD block)
		change string // after the backup: "retarget", "file", "delete" or "" for none
	}{
		{"claude link retargeted", model.AgentClaudeCode, "link", "retarget"},
		{"claude link replaced by a file", model.AgentClaudeCode, "link", "file"},
		{"claude unchanged", model.AgentClaudeCode, "link", ""},
		{"codex link retargeted", model.AgentCodex, "link", "retarget"},
		{"codex link replaced by a file", model.AgentCodex, "link", "file"},
		{"codex unchanged", model.AgentCodex, "link", ""},
		{"claude link deleted", model.AgentClaudeCode, "link", "delete"},
		{"codex link deleted", model.AgentCodex, "link", "delete"},
		{"pi directory link replaced by a file", model.AgentPi, "directory", "file"},
		{"pi link replaced by a file", model.AgentPi, "link", "file"},
		{"pi dangling link replaced by a file", model.AgentPi, "dangling", "file"},
		{"pi unchanged", model.AgentPi, "file", ""},
		{"claude retired SDD block in a file that replaced the link", model.AgentClaudeCode, "sdd", "file"},
		{"claude rewrite of a dangling link replaced by a file", model.AgentClaudeCode, "dangling", "file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var home, prompt, ledger, content string
			switch {
			case tc.agent == model.AgentClaudeCode && tc.before == "link":
				var svc *Service
				svc, _, home = claudeModuleUninstallFixture(t, true)
				paths := pilotPaths(t, svc.homeDir)
				prompt, ledger = paths[0], paths[len(paths)-1]
				content = readTestFile(t, prompt)
			case tc.agent == model.AgentCodex:
				var paths []string
				_, _, home, paths = codexModuleUninstallFixture(t)
				prompt, ledger = paths[0], paths[len(paths)-1]
				content = readTestFile(t, prompt)
			default:
				home = t.TempDir()
				t.Setenv("HOME", home)
				adapter, err := agents.NewAdapter(tc.agent)
				if err != nil {
					t.Fatal(err)
				}
				prompt, content = adapter.SystemPromptFile(home), piBlock
				if tc.before == "sdd" {
					content += "\n<!-- gentle-ai:sdd-orchestrator -->\nretired\n<!-- /gentle-ai:sdd-orchestrator -->\n"
				}
				if err := state.Write(home, state.InstallState{InstalledAgents: []string{string(tc.agent)}}); err != nil {
					t.Fatal(err)
				}
			}
			write := func(path string) {
				t.Helper()
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			remove := func(path string) {
				t.Helper()
				if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
					t.Fatal(err)
				}
			}
			link := func(target string) {
				t.Helper()
				remove(prompt)
				if err := os.MkdirAll(filepath.Dir(prompt), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, prompt); err != nil {
					t.Skipf("symlinks unavailable: %v", err)
				}
			}
			target, other := filepath.Join(home, "dotfiles", "prompt.md"), filepath.Join(home, "other.md")
			write(other)
			switch tc.before {
			case "link", "sdd":
				write(target)
				link(target)
			case "dangling":
				link(target)
			case "directory":
				link(filepath.Dir(other))
			case "file":
				write(prompt)
			}
			var ledgerBefore string
			if ledger != "" {
				ledgerBefore = readTestFile(t, ledger)
			}
			svc, err := NewService(home, t.TempDir(), "dev")
			if err != nil {
				t.Fatal(err)
			}
			svc.snapshotter = changingSnapshotter{svc.snapshotter, func() {
				switch tc.change {
				case "retarget":
					link(other)
				case "file":
					remove(prompt)
					write(prompt)
				case "delete":
					remove(prompt)
				}
			}}

			result, err := svc.PartialUninstall([]model.AgentID{tc.agent}, nil)
			recorded, stateErr := state.Read(home)
			if stateErr != nil {
				t.Fatal(stateErr)
			}
			if tc.change == "delete" {
				if _, err := os.Lstat(prompt); !os.IsNotExist(err) {
					t.Fatalf("a file was created where the link was: %v", err)
				}
				write(prompt) // for the comparison below
			}
			got := readTestFile(t, prompt)
			if tc.change == "" {
				if err != nil || slices.Contains(recorded.InstalledAgents, string(tc.agent)) {
					t.Fatalf("uninstall = %v, state %v; want success", err, recorded.InstalledAgents)
				}
				if got == content || !strings.Contains(got, "# ") {
					t.Fatalf("prompt not cleaned: %q", got)
				}
				if ledger != "" {
					if _, err := os.Lstat(ledger); !os.IsNotExist(err) {
						t.Fatalf("module ledger kept: %v", err)
					}
					if dest, err := os.Readlink(prompt); err != nil || dest != target {
						t.Fatalf("link = %q, %v", dest, err)
					}
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "changed after the backup") {
				t.Fatalf("error = %v; want refusal", err)
			}
			if !slices.Equal(result.FailedAgents, []model.AgentID{tc.agent}) || !slices.Contains(recorded.InstalledAgents, string(tc.agent)) {
				t.Fatalf("failed = %v, state %v; want %s still installed", result.FailedAgents, recorded.InstalledAgents, tc.agent)
			}
			if got != content {
				t.Fatalf("unrecorded prompt changed: %q", got)
			}
			if ledger != "" && readTestFile(t, ledger) != ledgerBefore {
				t.Fatal("module ledger changed although retirement was refused")
			}
		})
	}
}

// A prompt that was a link when the backup was planned may have no entry in it.
// Once a file replaced the link, the SDD cleanup refuses it.
func TestUninstallRefusesSDDPromptWithoutBackup(t *testing.T) {
	const block = "# mine\n\n<!-- gentle-ai:sdd-orchestrator -->\nretired\n<!-- /gentle-ai:sdd-orchestrator -->\n"
	for _, change := range []bool{true, false} {
		home := t.TempDir()
		t.Setenv("HOME", home)
		prompt, target := filepath.Join(home, "app", "PROMPT.md"), filepath.Join(home, "dotfiles", "prompt.md")
		linkedFile(t, target, prompt, block)
		if change {
			if err := os.Remove(prompt); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(prompt, []byte(block), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		op := operation{typeID: opRetireSDD, linked: []legacyassets.SDDPromptFile{{Root: filepath.Dir(prompt), Path: prompt}}}
		err := op.checkLinked(map[string]*backup.ManifestEntry{})
		if refused := err != nil && strings.Contains(err.Error(), "changed after the backup"); refused != change {
			t.Errorf("changed %v: error = %v", change, err)
		}
	}
}

func TestSDDCleanupChecksKimiHub(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	hub := filepath.Join(home, ".kimi", "KIMI.md")
	linkedFile(t, filepath.Join(home, "dotfiles", "KIMI.md"), hub, "# mine\n")
	if err := os.MkdirAll(filepath.Join(home, ".kimi-code"), 0o755); err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(home, t.TempDir(), "dev")
	if err != nil {
		t.Fatal(err)
	}
	adapter, err := agents.NewAdapter(model.AgentKimi)
	if err != nil {
		t.Fatal(err)
	}
	op, targets, _ := svc.retiredSDDOperation(adapter)
	checked := slices.ContainsFunc(op.linked, func(p legacyassets.SDDPromptFile) bool { return p.Path == hub })
	if slices.Contains(targets, hub) || !slices.Contains(op.direct, hub) || !checked {
		t.Fatalf("hub: targets %v, direct %v, linked %v", targets, op.direct, op.linked)
	}
}
