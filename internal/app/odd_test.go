package app

import (
	"os"
	"strings"
	"testing"
)

func TestOddHook(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GENTLE_AI_HOME", t.TempDir())
	const usage = "odd hook --agent claude-code|antigravity|opencode"
	var out strings.Builder
	if err := RunArgs([]string{"--help"}, &out); err != nil || !strings.Contains(out.String(), "\n  "+usage+"\n") {
		t.Errorf("ODD help missing: %v", err)
	}
	if !strings.Contains(out.String(), "--gpui (Antigravity only): track update_steps instead of task.md") {
		t.Error("missing contained task source in ODD help")
	}
	out.Reset()
	stdin, setup := os.Stdin, ensureCurrentOSSupported
	defer func() { os.Stdin, ensureCurrentOSSupported = stdin, setup }()
	ensureCurrentOSSupported = func() error { t.Fatal("hook reached platform setup"); return nil }
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	os.Stdin = r
	if _, err = w.WriteString(`{"hook_event_name":"PreToolUse","tool_name":"Task","tool_input":{"subagent_type":"odd-worker"}}`); err != nil {
		t.Fatal(err)
	}
	w.Close()
	if err := RunArgs([]string{"odd", "hook", "--agent", "codex"}, &out); err == nil || err.Error() != "usage: gentle-ai "+usage || out.Len() != 0 {
		t.Errorf("usage: %v, %q", err, out.String())
	}
	if err := RunArgs([]string{"odd", "hook", "--agent", "claude-code"}, &out); err != nil || out.String() != `{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"List narrow repository-relative paths or globs under ## Allowed edit surfaces, one per line."}}`+"\n" {
		t.Errorf("hook: %v, %q", err, out.String())
	}
}
