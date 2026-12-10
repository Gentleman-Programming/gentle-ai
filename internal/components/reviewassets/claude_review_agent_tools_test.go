package reviewassets_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/agents"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/reviewassets"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

// installedClaudeAgentTools returns the tool entries of one installed Claude
// Code agent, read from its shipped frontmatter rather than from the template.
func installedClaudeAgentTools(t *testing.T, dir, name string) ([]string, string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatalf("read installed %s: %v", name, err)
	}
	content := string(data)
	frontmatter, body, found := strings.Cut(content, "\n---\n")
	if !found || !strings.HasPrefix(frontmatter, "---\n") {
		t.Fatalf("installed %s has no frontmatter:\n%s", name, content)
	}
	for _, line := range strings.Split(frontmatter, "\n") {
		if !strings.HasPrefix(line, "tools:") {
			continue
		}
		value := strings.TrimSpace(strings.TrimPrefix(line, "tools:"))
		value = strings.Trim(value, "[]")
		tools := []string{}
		for _, tool := range strings.Split(value, ",") {
			if tool = strings.TrimSpace(tool); tool != "" {
				tools = append(tools, tool)
			}
		}
		return tools, body
	}
	t.Fatalf("installed %s declares no tools line:\n%s", name, content)
	return nil, body
}

// issue #6437: a generated agent's declared tool list must satisfy what its own
// shipped body instructs. The four lens agents ship the tool-free Claude lens
// transport, which forbids hitting an inspector, so they declare no tools. The
// refuter ships its asset body verbatim and is charged to attack each claim with
// concrete counter-evidence from the immutable target, so it needs read-only
// inspection and must stay read-only.
func TestInstalledClaudeReviewAgentToolListsMatchTheirBodies(t *testing.T) {
	adapter, err := agents.NewAdapter(model.AgentClaudeCode)
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	if _, err := reviewassets.InstallNativeAgents(home, adapter, reviewassets.InstallOptions{}); err != nil {
		t.Fatalf("install Claude agent definitions: %v", err)
	}
	dir := adapter.SubAgentsDir(home)

	for _, name := range []string{"review-risk.md", "review-readability.md", "review-reliability.md", "review-resilience.md"} {
		tools, body := installedClaudeAgentTools(t, dir, name)
		if len(tools) != 0 {
			t.Errorf("installed %s declares tools %v, but its shipped body is the tool-free Claude lens transport", name, tools)
		}
		if !strings.Contains(body, "You have no execution tools") {
			t.Errorf("installed %s no longer ships the tool-free Claude lens transport body", name)
		}
	}

	const refuter = "review-refuter.md"
	tools, body := installedClaudeAgentTools(t, dir, refuter)
	if !strings.Contains(body, "Attack each claim using concrete counter-evidence from the immutable target.") {
		t.Fatalf("installed %s no longer instructs inspection of the immutable target; its declared tools were derived from that instruction", refuter)
	}
	granted := map[string]bool{}
	for _, tool := range tools {
		granted[tool] = true
	}
	for _, want := range []string{"Read", "Glob", "Grep"} {
		if !granted[want] {
			t.Errorf("installed %s does not grant %q: tools %v", refuter, want, tools)
		}
	}
	for _, banned := range []string{"Write", "Edit", "Bash"} {
		if granted[banned] {
			t.Errorf("installed %s grants %q, but a detached refuter never writes or runs commands: tools %v", refuter, banned, tools)
		}
	}
}
