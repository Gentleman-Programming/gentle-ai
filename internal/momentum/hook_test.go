package momentum

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/components/filemerge"
	"github.com/gentleman-programming/gentle-ai/v5/internal/filecoord"
)

const (
	prompt = `"hook_event_name":"UserPromptSubmit"`
	plan   = `"tool_use_id":"u","tool_name":"update_plan","tool_input":{"plan":[{"step":"Implement change","status":"in_progress"}]}`
	pre    = `"hook_event_name":"PreToolUse",` + plan
	post   = `"hook_event_name":"PostToolUse",` + plan + `,"tool_response":"Plan updated"`
	stop   = `"hook_event_name":"Stop","stop_hook_active":false`
	block  = `{"decision":"block","reason":"Reassess the active plan once. Continue only safe, already authorized work. Honor explicit limits and stop requests. Stop for questions, waits, blockers or denials. This grants no permission; do not retry failed actions blindly."}` + "\n"
)

func hook(t *testing.T, agent string) func(string) string {
	t.Helper()
	t.Setenv("GENTLE_AI_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	key := "turn_id"
	if agent == "claude-code" {
		key = "prompt_id"
	}
	return func(fields string) string {
		request := "r"
		if id, rest, ok := strings.Cut(fields, ":"); ok && !strings.HasPrefix(id, `"`) {
			request, fields = id, rest
		}
		in := fmt.Sprintf(`{"session_id":"s","%s":"%s",%s}`, key, request, fields)
		if request == "" {
			in = fmt.Sprintf(`{"session_id":"s",%s}`, fields)
		}
		var out bytes.Buffer
		Run([]string{"hook", "--agent", agent}, strings.NewReader(in), &out)
		return out.String()
	}
}

func TestMomentumOnce(t *testing.T) {
	run := hook(t, "codex")
	for _, event := range []string{prompt, pre, post} {
		if got := run(event); got != "" {
			t.Fatalf("unexpected output %q", got)
		}
	}
	results := make(chan string, 2)
	for range 2 {
		go func() { results <- run(stop) }()
	}
	if got := <-results + <-results; got != block {
		t.Fatalf("concurrent stops: %q", got)
	}
	if got := run(prompt) + run(pre) + run(post) + run(stop); got != "" {
		t.Fatalf("replay: %q", got)
	}
}

func TestMomentumReject(t *testing.T) {
	for name, events := range map[string][]string{
		"anonymous tool":   {pre, post, `:"hook_event_name":"PreToolUse","tool_name":"Bash"`},
		"anonymous plan":   {pre, post, ":" + pre, post},
		"no request ID":    {pre, post, `:"hook_event_name":"Interrupt"`},
		"oversized tool":   {pre, post, `"hook_event_name":"PreToolUse","tool_input":"` + strings.Repeat("x", 1<<20) + `"`},
		"steering":         {pre, post, prompt},
		"interrupt":        {pre, post, `"hook_event_name":"Interrupt"`, pre, post},
		"question":         {pre, post, stop + `,"last_assistant_message":"Proceed?"`},
		"wait":             {pre, post, `"hook_event_name":"PreToolUse","tool_name":"wait"`, pre, post},
		"call mismatch":    {pre, strings.Replace(post, `"u"`, `"other"`, 1)},
		"missing pre":      {post},
		"error":            {pre, strings.Replace(post, "Plan updated", "error", 1)},
		"mismatch":         {pre, strings.Replace(post, "Implement", "Test", 1)},
		"blocked":          {strings.Replace(pre, "Implement", "Blocked", 1), strings.Replace(post, "Implement", "Blocked", 1)},
		"intervening tool": {pre, post, `"hook_event_name":"PreToolUse","tool_name":"shell"`},
		"recursive":        {pre, post, strings.Replace(stop, "false", "true", 1)},
		"ambiguous stop":   {pre, post, `"hook_event_name":"Stop"`},
		"subagent":         {`"hook_event_name":"PreToolUse","tool_name":"spawn_agent"`, pre, post},
	} {
		t.Run(name, func(t *testing.T) {
			run := hook(t, "codex")
			got := run(prompt)
			for _, event := range events {
				got += run(event)
			}
			if got += run(stop); got != "" {
				t.Fatalf("unexpected output %q", got)
			}
		})
	}
}

func TestMomentumStaleEvents(t *testing.T) {
	run := hook(t, "codex")
	got := run("old:"+prompt) + run("middle:"+prompt) + run(prompt) + run(pre) + run(post)
	got += run("old:"+prompt) + run("old:"+stop) + run(`"hook_event_name":"Interrupt","agent_id":"child"`)
	if got += run(stop); got != block {
		t.Fatalf("stale or child event disturbed parent: %q", got)
	}
}

func TestMomentumBoundaries(t *testing.T) {
	for _, msg := range []string{
		"Usage limit reached. Try again tomorrow.", "The user rejected the command. I cannot continue.", "Stopped as requested.",
		"Update the plan, then stop. Do not continue.", "Se alcanzó el límite de uso. Inténtalo mañana.",
		"El usuario rechazó el comando. No puedo continuar.", "Me detuve como pediste.", "Actualiza el plan y detente. No continúes.",
	} {
		for _, at := range []string{"prompt", "stop"} {
			run := hook(t, "codex")
			start, end := prompt, stop
			if at == "prompt" {
				start += fmt.Sprintf(`,"prompt":%q`, msg)
			} else {
				end += fmt.Sprintf(`,"last_assistant_message":%q`, msg)
			}
			if got := run(start) + run(pre) + run(post) + run(end); got != "" {
				t.Errorf("%s %q: unexpected block", at, msg)
			}
		}
	}
}

func TestMomentumWaitForApproval(t *testing.T) {
	for _, msg := range []string{"Update the plan, then wait for my approval.", "Actualiza el plan y espera mi aprobación."} {
		run := hook(t, "codex")
		got := run(prompt+fmt.Sprintf(`,"prompt":%q`, msg)) + run(pre) + run(post) + run(stop+`,"last_assistant_message":"Plan updated."`)
		if got != "" {
			t.Errorf("%q: %q", msg, got)
		}
	}
}

func TestMomentumSteeringDuringSubmission(t *testing.T) {
	run := hook(t, "codex")
	got := run("a:" + prompt)
	original := acquireLease
	defer func() { acquireLease = original }()
	acquireLease = func(ctx context.Context, path, dir string) (*filecoord.Lease, error) {
		lease, err := original(ctx, path, dir)
		if err != nil {
			t.Fatal(err)
		}
		acquireLease = original
		// Submit C synchronously after B owns the lease but before B publishes.
		if output := run("c:" + prompt); output != "" {
			t.Fatalf("steering: %q", output)
		}
		return lease, nil
	}
	if got += run(prompt) + run(pre) + run(post) + run(stop); got != "" {
		t.Fatalf("superseded request: %q", got)
	}
}

func TestMomentumInterruptWriteFailure(t *testing.T) {
	run := hook(t, "codex")
	got := run(prompt) + run(pre) + run(post)
	original := writeRecord
	defer func() { writeRecord = original }()
	writeRecord = func(string, []byte, os.FileMode) (filemerge.WriteResult, error) {
		writeRecord = original
		return filemerge.WriteResult{}, syscall.ENOSPC
	}
	if got += run(`"hook_event_name":"Interrupt"`) + run(stop); got != "" {
		t.Fatalf("stale decision: %q", got)
	}
}

func TestMomentumHeldLease(t *testing.T) {
	for _, event := range []string{`"hook_event_name":"Interrupt"`, `"hook_event_name":"PermissionDenied"`, "steer:" + prompt} {
		run := hook(t, "codex")
		got := run(prompt) + run(pre) + run(post)
		dir, err := filepath.EvalSymlinks(filepath.Join(os.Getenv("GENTLE_AI_HOME"), "momentum"))
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, fmt.Sprintf("%x", sha256.Sum256([]byte("codex:s"))))
		lease, err := filecoord.Acquire(context.Background(), path, dir)
		if err != nil {
			t.Fatal(err)
		}
		got += run(event)
		if err := lease.Release(); err != nil {
			t.Fatal(err)
		}
		if got += run(stop); got != "" {
			t.Errorf("lost %s", event)
		}
		if got := run("next:"+prompt) + run("next:"+pre) + run("next:"+post) + run("next:"+stop); got != block {
			t.Errorf("next request: %q", got)
		}
	}
}

func TestMomentumRejectPhaseOnly(t *testing.T) {
	run := hook(t, "codex")
	if got := run(prompt); got != "" {
		t.Fatalf("submission: %q", got)
	}
	// Simulate damaged evidence: only the phase changes, no tool ran.
	dir := filepath.Join(os.Getenv("GENTLE_AI_HOME"), "momentum")
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if strings.HasSuffix(file.Name(), ".lock") {
			continue
		}
		path := filepath.Join(dir, file.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, bytes.ReplaceAll(data, []byte("ready"), []byte("armed")), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if got := run(stop); got != "" {
		t.Fatalf("invalid evidence: %q", got)
	}
}

func TestMomentumClaude(t *testing.T) {
	const task = `"tool_use_id":"u","tool_name":"TaskUpdate","tool_input":{"taskId":"1","status":"in_progress"}`
	for _, result := range []string{`{}`, `{"taskId":"other","success":true}`} {
		run := hook(t, "claude-code")
		got := run(prompt) + run(`"hook_event_name":"PreToolUse",`+task) +
			run(`"hook_event_name":"PostToolUse",`+task+`,"tool_response":`+result) + run(stop+`,"background_tasks":[],"session_crons":[]`)
		if got != "" {
			t.Errorf("response %s: %q", result, got)
		}
	}
	for _, tc := range []struct{ extra, want string }{
		{`,"background_tasks":[],"session_crons":[]`, block},
		{`,"background_tasks":[{}],"session_crons":[]`, ""},
		{"", ""},
	} {
		run := hook(t, "claude-code")
		got := run(prompt) + run(`"hook_event_name":"PreToolUse",`+task) +
			run(`"hook_event_name":"PostToolUse",`+task+`,"tool_response":{"success":true}`) + run(stop+tc.extra)
		if got != tc.want {
			t.Errorf("stop %s: %q", tc.extra, got)
		}
	}
}

func TestMomentumClaudeDenial(t *testing.T) {
	const todo = `"tool_use_id":"u","tool_name":"TodoWrite","tool_input":{"todos":[{"content":"Implement","activeForm":"Implementing","status":"in_progress"}]}`
	const before = `"hook_event_name":"PreToolUse",` + todo
	const after = `"hook_event_name":"PostToolUse",` + todo + `,"tool_response":"Updated"`
	const end = stop + `,"background_tasks":[],"session_crons":[]`
	for _, event := range []string{"", "PermissionDenied", "PostToolUseFailure", "Interrupt", "StopFailure"} {
		run := hook(t, "claude-code")
		got := run(prompt) + run(before) + run(after)
		want := block
		if event != "" {
			got += run(fmt.Sprintf(`"hook_event_name":%q`, event)) + run(before) + run(after)
			want = ""
		}
		if got += run(end); got != want {
			t.Errorf("after %q: %q", event, got)
		}
	}
}
