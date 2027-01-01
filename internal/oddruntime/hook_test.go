package oddruntime

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func check(t *testing.T, agent, event, want string) {
	t.Helper()
	var out strings.Builder
	if err := Run([]string{"hook", "--agent", agent}, strings.NewReader(event), &out); err != nil || out.String() != want+"\n" {
		t.Fatalf("Run: %v, output %q, want %q", err, out.String(), want)
	}
}

func TestAdmission(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	tasks := filepath.Join(root, "odd", "tasks")
	if err := os.MkdirAll(tasks, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tasks, "feature.md"), []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	const spec = "Spec: odd/tasks/feature.md, T2, S1-S3\n"
	const heading = "## Allowed edit surfaces\n"
	const scoped = heading + "- `src/**/*.go`\n## Checks\nrun tests"
	const worker = "ODD role: odd-worker\n"
	const verify = "ODD role: odd-verify\n"
	const scopeDeny = `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"List narrow repository-relative paths or globs under ## Allowed edit surfaces, one per line."}}`
	const specDeny = `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"Work inline or name an existing task: Spec: odd/tasks/feature.md, T1."}}`
	const riskDeny = `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"Verify inline unless the task names an existing Spec or declares Risk: item 1-6."}}`
	const neutral = `{}`
	claude := func(prompt string) string {
		return fmt.Sprintf(`{"hook_event_name":"PreToolUse","cwd":%q,"tool_name":"Agent","tool_input":{"subagent_type":"general-purpose","prompt":%q}}`, root, prompt)
	}
	for _, tt := range []struct{ name, event, want string }{
		{"worker", claude(worker + spec + scoped), neutral},
		{"task alias", strings.Replace(claude(worker+spec), `"Agent"`, `"Task"`, 1), scopeDeny},
		{"explicit class", strings.Replace(claude(scoped), "general-purpose", "odd-worker", 1), specDeny},
		{"missing file", claude(worker + strings.Replace(spec, "feature", "missing", 1) + scoped), specDeny},
		{"missing task", claude(worker + "Spec: odd/tasks/feature.md\n" + scoped), specDeny},
		{"empty scope", claude(worker + spec + heading + "## Other\nsrc/x"), scopeDeny},
		{"conflicting scopes", claude(worker + spec + heading + "a\n" + heading + "b"), scopeDeny},
		{"verify spec", claude(verify + "- Spec: `odd/tasks/feature.md` T1"), neutral},
		{"verify risk", claude(verify + "Check this. Risk: item 6"), neutral},
		{"unsupported risk", claude(verify + "Risk: item 10"), riskDeny},
		{"mentioned risk", claude(verify + "Do not write Risk: item 3"), riskDeny},
		{"user agent", claude("study odd-worker\nODD role: odd-verify"), neutral},
		{"child", strings.Replace(claude(worker), `{`, `{"agent_id":"child",`, 1), neutral},
		{"other event", strings.Replace(claude(worker), "PreToolUse", "PostToolUse", 1), neutral},
		{"other tool", strings.Replace(claude(worker), `"Agent"`, `"Read"`, 1), neutral},
		{"duplicate", strings.Replace(claude(worker), `{`, `{"cwd":"x",`, 1), neutral},
		{"oversize", claude(worker + strings.Repeat("x", 1<<20)), neutral},
	} {
		t.Run(tt.name, func(t *testing.T) { check(t, "claude-code", tt.event, tt.want) })
	}
	for _, p := range []string{".", "./**", "../outside", "src/../file", "/tmp/file", "C:/outside", "~/outside", "src/x plus prose"} {
		t.Run(p, func(t *testing.T) { check(t, "claude-code", claude(worker+spec+heading+"src/x\n"+p), scopeDeny) })
	}
	t.Run("symlink", func(t *testing.T) {
		if err := os.Symlink(t.TempDir(), filepath.Join(root, "escape")); err != nil {
			t.Skip(err)
		}
		check(t, "claude-code", claude(worker+spec+heading+"escape/*.go"), scopeDeny)
		if err := os.Symlink(filepath.Join(root, "odd", "tasks", "feature.md"), filepath.Join(tasks, "alias.md")); err != nil {
			t.Fatal(err)
		}
		check(t, "claude-code", claude(worker+strings.Replace(spec, "feature", "alias", 1)+scoped), specDeny)
	})
	for _, tt := range []struct{ name, second, first, want string }{
		{"parallel", `{"Role":"odd-worker","Prompt":"## Allowed edit surfaces\nlib/a"}`, heading + "src/b", neutral},
		{"same file with specs", `{"Role":"odd-worker","Prompt":"Spec: odd/tasks/feature.md, T1\n## Allowed edit surfaces\nsrc/b"}`, spec + heading + "src/b", `{"decision":"deny","reason":"Give parallel ODD workers disjoint edit surfaces."}`},
		{"overlap", `{"Role":"odd-worker","Prompt":"## Allowed edit surfaces\nsrc/b"}`, scoped, `{"decision":"deny","reason":"Give parallel ODD workers disjoint edit surfaces."}`},
		{"mixed", `{"TypeName":"user"}`, scoped, `{"decision":"deny","reason":"Work inline or name an existing task: Spec: odd/tasks/feature.md, T1."}`},
		{"later verify", `{"Prompt":"ODD role: odd-verify"}`, spec + scoped, `{"decision":"deny","reason":"Verify inline unless the task names an existing Spec or declares Risk: item 1-6."}`},
		{"host cwd", `{"Role":"odd-verify","Prompt":"Risk: item 1"}`, spec + scoped, neutral},
	} {
		t.Run(tt.name, func(t *testing.T) {
			event := fmt.Sprintf(`{"hookEventName":"PreToolUse","cwd":%q,"toolCall":{"name":"invoke_subagent","args":{"Subagents":[{"TypeName":"odd-worker","Prompt":%q},%s]}}}`, root, tt.first, tt.second)
			check(t, "antigravity", event, tt.want)
		})
	}
	if b, err := os.ReadFile(filepath.Join(tasks, "feature.md")); err != nil || string(b) != "original" {
		t.Fatal("spec changed")
	}
}

func TestVerifierInputs(t *testing.T) {
	if testing.Short() {
		t.Skip("uses local Git")
	}
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	if err := exec.Command("git", "init", "--quiet", root).Run(); err != nil {
		t.Fatal(err)
	}
	for _, label := range []string{"Baseline", "Candidate"} {
		t.Run(label, func(t *testing.T) {
			prompt, _ := json.Marshal("Risk: item 1\n" + label + ": abc1234\nProbe: `touch marker`")
			check(t, "antigravity", fmt.Sprintf(`{"hookEventName":"PreToolUse","cwd":%q,"toolCall":{"name":"invoke_subagent","args":{"Subagents":[{"Role":"odd-verify","Prompt":%s}]}}}`, root, prompt), `{"decision":"deny","reason":"Missing input: check the baseline or candidate commit in the project repository."}`)
			if entries, err := os.ReadDir(root); err != nil || len(entries) != 1 || entries[0].Name() != ".git" {
				t.Fatal("unexpected project mutation", entries, err)
			}
		})
	}
}
