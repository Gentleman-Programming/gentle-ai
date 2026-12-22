package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/gentleman-programming/gentle-ai/v5/internal/components/filemerge"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
	"github.com/gentleman-programming/gentle-ai/v5/internal/pipeline"
)

const (
	codexGuidanceBegin = "# gentle-ai:developer-instructions:begin"
	codexGuidanceEnd   = "# gentle-ai:developer-instructions:end"
)

// codexProjectGuidanceSteps runs after every prompt writer in a workspace run
// that selects Codex. Codex never reads <repo>/.codex/AGENTS.md, where the
// writers stage the guidance, and it cuts the root AGENTS.md at
// project_doc_max_bytes (32 KiB by default), which the guidance exceeds. So the
// staged text is published as developer_instructions in <repo>/.codex/config.toml,
// which Codex loads whole once the project is trusted (#1841).
func codexProjectGuidanceSteps(id, workspaceDir string, scope InstallScope, agentIDs []model.AgentID, changedFiles *[]string) []pipeline.Step {
	paths := codexProjectGuidancePaths(workspaceDir, scope, agentIDs)
	if len(paths) == 0 {
		return nil
	}
	return []pipeline.Step{&publishedGuidanceStep{
		id:           id,
		dir:          filepath.Dir(paths[0]),
		paths:        func() []string { return paths },
		changedFiles: changedFiles,
		publish:      func() ([]string, error) { return publishCodexProjectGuidance(workspaceDir) },
	}}
}

// codexProjectGuidancePaths lists the only file the publisher may write.
func codexProjectGuidancePaths(workspaceDir string, scope InstallScope, agentIDs []model.AgentID) []string {
	if scope != ScopeWorkspace || !containsAgent(agentIDs, model.AgentCodex) {
		return nil
	}
	return []string{filepath.Join(workspaceDir, ".codex", "config.toml")}
}

func publishCodexProjectGuidance(workspaceDir string) ([]string, error) {
	staged, err := os.ReadFile(filepath.Join(workspaceDir, ".codex", "AGENTS.md"))
	if err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("read staged Codex guidance: %w", err)
	}
	if !bytes.Contains(staged, []byte("<!-- gentle-ai:")) {
		return nil, nil
	}

	path := filepath.Join(workspaceDir, ".codex", "config.toml")
	current, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("read Codex project config: %w", err)
	}
	rest := string(current)
	if begin := strings.Index(rest, codexGuidanceBegin); begin >= 0 {
		length := strings.Index(rest[begin:], codexGuidanceEnd)
		if length < 0 {
			// refusal:by-design world-action: the user cut the managed block by hand; guessing where it ends could drop their settings
			return nil, fmt.Errorf("%q has %q without its end marker; remove the partial block, then retry", path, codexGuidanceBegin)
		}
		rest = rest[:begin] + strings.TrimPrefix(rest[begin+length+len(codexGuidanceEnd):], "\n")
	}

	// The user's own configuration must parse and must not set the key already:
	// a duplicate would make Codex reject the whole file.
	user := map[string]any{}
	if _, err := toml.Decode(rest, &user); err != nil {
		return nil, fmt.Errorf("parse %q: %w; fix the TOML, then retry", path, err)
	}
	if _, set := user["developer_instructions"]; set {
		// refusal:by-design world-action: the key holds one text and the user owns the current one; only an edit can move it
		return nil, fmt.Errorf("%q already sets developer_instructions; move that text to the repository's AGENTS.md, then retry", path)
	}

	value, err := tomlGuidanceString(string(staged))
	if err != nil {
		return nil, err
	}
	// Top-level keys must precede every table, so the managed block goes first.
	block := codexGuidanceBegin + "\ndeveloper_instructions = " + value + "\n" + codexGuidanceEnd + "\n"
	result, err := filemerge.WriteFileAtomic(path, []byte(block+rest), 0o644)
	if err != nil {
		return nil, fmt.Errorf("write Codex project config: %w", err)
	}
	if !result.Changed {
		return nil, nil
	}
	return []string{path}, nil
}

// tomlGuidanceString keeps the guidance readable as a multiline literal, which
// cannot hold three single quotes; that rare text falls back to an escaped string.
func tomlGuidanceString(text string) (string, error) {
	if !strings.Contains(text, "'''") {
		return "'''\n" + text + "'''", nil
	}
	encoded, err := toml.Marshal(map[string]string{"v": text})
	if err != nil {
		return "", fmt.Errorf("encode Codex guidance: %w", err)
	}
	return strings.TrimSpace(strings.TrimPrefix(string(encoded), "v = ")), nil
}
