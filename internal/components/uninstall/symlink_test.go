package uninstall

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/backup"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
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
