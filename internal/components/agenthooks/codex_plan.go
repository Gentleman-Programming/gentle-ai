package agenthooks

import (
	"fmt"
	"os"
	"reflect"
	"regexp"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/filemerge"
)

// IsCodexConfigSymlink keeps externally managed settings out of both
// Momentum's backup inventory and its preference updates.
func IsCodexConfigSymlink(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode()&os.ModeSymlink != 0
}

func readCodexFile(path, kind string) ([]byte, error) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("Codex %s %q is not a regular file", kind, path)
	}
	return os.ReadFile(path)
}

// prepareCodexPlan returns nil when the user has already chosen a value.
func prepareCodexPlan(path string, data []byte) ([]byte, error) {
	content := string(data)
	var want map[string]any
	if _, err := toml.Decode(content, &want); err != nil {
		return nil, fmt.Errorf("parse Codex config %q: %w", path, err)
	}
	plan := want
	for _, key := range []string{"tools", "update_plan"} {
		if _, exists := plan[key]; !exists {
			plan[key] = map[string]any{}
		}
		var ok bool
		plan, ok = plan[key].(map[string]any)
		if !ok {
			return nil, fmt.Errorf("Codex config %q: expected table for %s", path, key)
		}
	}
	if _, exists := plan["enabled"]; exists {
		return nil, nil
	}
	plan["enabled"] = true

	// Never reserialize user settings. Accept an insertion only if the decoded
	// document differs by exactly the missing preference (not a lookalike in
	// a comment, multiline string, or another table).
	valid := func(candidate string) bool {
		var got map[string]any
		_, err := toml.Decode(candidate, &got)
		return err == nil && reflect.DeepEqual(got, want)
	}
	nl := "\n"
	if strings.Contains(content, "\r\n") {
		nl = "\r\n"
	}
	for _, edit := range planInsertions {
		for _, match := range edit.location.FindAllStringIndex(content, -1) {
			pos := match[1]
			insert := edit.key + " = true"
			if strings.HasPrefix(strings.TrimSpace(content[match[0]:pos]), "[") {
				insert = nl + insert
			} else if content[pos-1] == '{' {
				insert = " " + insert
				if strings.HasPrefix(strings.TrimLeft(content[pos:], " \t"), "}") {
					insert += " "
				} else {
					insert += ","
				}
			} else {
				pos = match[0]
				insert += nl
			}
			candidate := content[:pos] + insert + content[pos:]
			if valid(candidate) {
				return []byte(candidate), nil
			}
		}
	}
	block := filemerge.UpsertTOMLTableKey("", "tools.update_plan", "enabled", "true")
	block = strings.ReplaceAll(block, "\n", nl)
	// Sync re-appends managed MCP tables. Keep them last from the first run.
	if loc := regexp.MustCompile(`(?m)^\[mcp_servers\.`).FindStringIndex(content); loc != nil {
		candidate := content[:loc[0]] + block + nl + content[loc[0]:]
		if valid(candidate) {
			return []byte(candidate), nil
		}
	}
	if content != "" {
		block = nl + block
		if !strings.HasSuffix(content, "\n") {
			block = nl + block
		}
	}
	candidate := content + block
	if valid(candidate) {
		return []byte(candidate), nil
	}
	return nil, fmt.Errorf("cannot safely enable tools.update_plan in Codex config %q", path)
}

// Dotted keys and inline tables cannot be reopened with a new table header.
const (
	toolsKey = `(?:tools|"tools"|'tools')`
	planKey  = `(?:update_plan|"update_plan"|'update_plan')`
	dot      = `[ \t]*\.[ \t]*`
)

var planInsertions = []struct {
	location *regexp.Regexp
	key      string
}{
	{regexp.MustCompile(planKey + `[ \t]*=[ \t]*\{`), "enabled"},
	{regexp.MustCompile(toolsKey + `[ \t]*=[ \t]*\{`), "update_plan.enabled"},
	{regexp.MustCompile(`(?m)^[ \t]*\[[ \t]*` + toolsKey + dot + planKey + `[ \t]*\][^\r\n]*`), "enabled"},
	{regexp.MustCompile(`(?m)^[ \t]*` + toolsKey + dot + planKey + dot), "tools.update_plan.enabled"},
	{regexp.MustCompile(`(?m)^[ \t]*` + planKey + dot), "update_plan.enabled"},
}
