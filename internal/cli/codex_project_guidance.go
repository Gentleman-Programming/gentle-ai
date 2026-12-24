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

// publishCodexProjectGuidance writes the staged guidance as the managed block,
// or retires that block when nothing managed is staged any more.
func publishCodexProjectGuidance(workspaceDir string) ([]string, error) {
	dir := filepath.Join(workspaceDir, ".codex")
	path := filepath.Join(dir, "config.toml")
	staged, err := os.ReadFile(filepath.Join(dir, "AGENTS.md"))
	if err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("read staged Codex guidance: %w", err)
	}
	current, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("read Codex project config: %w", err)
	}
	rest, managed, err := cutCodexGuidance(path, string(current))
	if err != nil {
		return nil, err
	}
	publish := bytes.Contains(staged, []byte("<!-- gentle-ai:"))
	if !publish && !managed {
		return nil, nil
	}
	// A linked .codex can lead out of the repository, even to the global config.
	if info, err := os.Lstat(dir); err == nil && info.Mode()&os.ModeSymlink != 0 {
		// refusal:by-design world-action: a workspace run must not write outside the workspace; only the user can replace the link
		return nil, fmt.Errorf("%q is a symbolic link, so %q may be outside the workspace; replace it with a directory, then retry", dir, path)
	}

	// The user's own configuration must parse and must not set the key already:
	// a duplicate would make Codex reject the whole file.
	user := map[string]any{}
	if _, err := toml.Decode(rest, &user); err != nil {
		return nil, fmt.Errorf("parse %q: %w; fix the TOML, then retry", path, err)
	}
	next := rest
	if publish {
		if _, set := user["developer_instructions"]; set {
			// refusal:by-design world-action: the key holds one text and the user owns the current one; only an edit can move it
			return nil, fmt.Errorf("%q already sets developer_instructions; move that text to the repository's AGENTS.md, then retry", path)
		}
		value, err := tomlGuidanceString(strings.ToValidUTF8(string(staged), "\uFFFD"))
		if err != nil {
			return nil, err
		}
		// Top-level keys must precede every table, so the managed block goes first.
		next = codexGuidanceBegin + "\ndeveloper_instructions = " + value + "\n" + codexGuidanceEnd + "\n" + rest
	}
	result, err := filemerge.WriteFileAtomic(path, []byte(next), 0o644)
	if err != nil {
		return nil, fmt.Errorf("write Codex project config: %w", err)
	}
	if !result.Changed {
		return nil, nil
	}
	return []string{path}, nil
}

// cutCodexGuidance returns config without the managed block. A marker counts
// only where the TOML before it parses: inside a user's string it does not.
func cutCodexGuidance(path, config string) (rest string, found bool, err error) {
	for from := 0; ; {
		at := strings.Index(config[from:], codexGuidanceBegin)
		if at < 0 {
			return config, false, nil
		}
		begin := from + at
		from = begin + len(codexGuidanceBegin)
		if _, err := toml.Decode(config[:begin], &map[string]any{}); err != nil {
			continue
		}
		_, after, closed := strings.Cut(config[from:], "\n"+codexGuidanceEnd)
		if !closed {
			// refusal:by-design world-action: the user cut the managed block by hand; guessing where it ends could drop their settings
			return "", false, fmt.Errorf("%q has %q without its end marker; remove the partial block, then retry", path, codexGuidanceBegin)
		}
		return config[:begin] + strings.TrimPrefix(after, "\n"), true, nil
	}
}

// tomlGuidanceString prefers a readable multiline literal and escapes the text
// when a literal cannot hold it or it contains the end marker.
func tomlGuidanceString(text string) (string, error) {
	literal := "'''\n" + text + "'''"
	if _, err := toml.Decode("v = "+literal, &map[string]any{}); err == nil && !strings.Contains(text, codexGuidanceEnd) {
		return literal, nil
	}
	encoded, err := toml.Marshal(map[string]string{"v": text})
	if err != nil {
		return "", fmt.Errorf("encode Codex guidance: %w", err)
	}
	return strings.TrimSpace(strings.TrimPrefix(string(encoded), "v = ")), nil
}
