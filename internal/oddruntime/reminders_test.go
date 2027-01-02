package oddruntime

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const budgetMsg = "Exploration budget exceeded. Use one configured explorer for ongoing discovery. This is context for the original task, not a new request or permission to bypass guards."
const todoMsg = "The todo plan has not been reviewed during several tool-use turns. Check whether it still matches the work performed and update tasks where needed. Do not mark work done without verification."

func isolated(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("GENTLE_AI_HOME", dir)
	t.Cleanup(func() {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			data, err := os.ReadFile(path)
			if strings.Contains(filepath.Base(path)+string(data), "private-") {
				t.Error("raw data persisted", path)
			}
			return err
		})
		if err != nil {
			t.Error(err)
		}
	})
}

func claudeEvent(t *testing.T, fields, want string) {
	t.Helper()
	check(t, "claude-code", `{"session_id":"private-session",`+fields+`}`, want)
}

const prompt = `"hook_event_name":"UserPromptSubmit","prompt":"private-prompt"`
const post = `"hook_event_name":"PostToolUse","tool_use_id":"private-%d","tool_name":"%s",`

func TestClaudeBudget(t *testing.T) {
	isolated(t)
	read := func(i int, extra, want string) { claudeEvent(t, fmt.Sprintf(post, i, "Read")+extra, want) }
	const notice = `{"hookSpecificOutput":{"additionalContext":"` + budgetMsg + `","hookEventName":"PostToolUse"}}`
	const ok = `"tool_response":""`
	read(0, ok, `{}`)
	claudeEvent(t, prompt, `{}`)
	read(1, `"agent_id":"child",`+ok, `{}`)
	read(2, `"tool_response":{"is_error":true}`, `{}`)
	for _, i := range []int{3, 4, 3, 5} {
		read(i, ok, `{}`)
	}
	read(6, ok, notice)
	read(7, ok, `{}`)
	claudeEvent(t, prompt, `{}`)
	read(8, fmt.Sprintf(`"tool_response":{"file":{"content":%q,"filePath":"private-path"}}`, strings.Repeat("é", 20000)), `{}`)
	read(9, `"tool_response":"x"`, notice)
	read(9, `"tool_response":"x"`, `{}`)
}

func TestParallelDiscoveries(t *testing.T) {
	isolated(t)
	claudeEvent(t, prompt, "{}")
	start := make(chan struct{})
	results := make(chan string, 4)
	for i := range 4 {
		go func() {
			event := `{"session_id":"private-session",` + fmt.Sprintf(post, i, "Read") + `"tool_response":"ok"}`
			var out strings.Builder
			<-start
			if err := Run([]string{"hook", "--agent", "claude-code"}, strings.NewReader(event), &out); err != nil {
				t.Error(err)
			}
			results <- out.String()
		}()
	}
	close(start)
	notices := 0
	for range 4 {
		switch got := <-results; got {
		case "{}\n":
		case `{"hookSpecificOutput":{"additionalContext":"` + budgetMsg + `","hookEventName":"PostToolUse"}}` + "\n":
			notices++
		default:
			t.Errorf("unexpected response: %q", got)
		}
	}
	if notices != 1 {
		t.Errorf("four concurrent reads produced %d notices, want one", notices)
	}
}

func TestClaudeTodo(t *testing.T) {
	for _, tt := range []struct{ name, create, update, done string }{
		{"list", `"tool_name":"TodoWrite","tool_input":{"todos":[{"status":"pending"}]}`, `"tool_name":"TodoWrite","tool_input":{"todos":[{"status":"in_progress"}]}`, `"tool_name":"TodoWrite","tool_input":{"todos":[]}`},
		{"tasks", `"tool_name":"TaskCreate","tool_response":{"task":{"id":"private-task"}}`, `"tool_name":"TaskUpdate","tool_input":{"taskId":"private-task","status":"in_progress"}`, `"tool_name":"TaskUpdate","tool_input":{"taskId":"private-task","status":"completed"}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			isolated(t)
			claudeEvent(t, prompt, `{}`)
			for turn := 0; turn < 17; turn++ {
				calls := 1
				if turn == 1 {
					calls = 5
				}
				for i := range calls {
					claudeEvent(t, fmt.Sprintf(post, 10*turn+i, "Edit")+`"tool_response":"ok"`, `{}`)
				}
				if change := map[int]string{0: tt.create, 4: tt.update, 11: tt.done}[turn]; change != "" {
					claudeEvent(t, fmt.Sprintf(`"hook_event_name":"PostToolUse","tool_use_id":"write%d",`, turn)+change, `{}`)
				}
				want := `{}`
				if turn == 8 {
					want = `{"hookSpecificOutput":{"additionalContext":"` + todoMsg + `","hookEventName":"UserPromptSubmit"}}`
				}
				claudeEvent(t, prompt, want)
			}
		})
	}
}

func TestAntigravityGPUIPlan(t *testing.T) {
	isolated(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "task.md"), []byte("- [ ] private-stale"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, gpui := range []bool{true, false} {
		args := []string{"hook", "--agent", "antigravity"}
		if gpui {
			args = append(args, "--gpui")
		}
		event := func(fields, want string) {
			t.Helper()
			in := fmt.Sprintf(`{"conversationId":"private-session","artifactDirectoryPath":%q,%s}`, dir, fields)
			var out strings.Builder
			if err := Run(args, strings.NewReader(in), &out); err != nil || out.String() != want+"\n" {
				t.Fatalf("gpui=%t, %s: %v, got %q; want %s", gpui, fields, err, out.String(), want)
			}
		}
		for i := range 15 {
			want := `{}`
			if gpui && i == 5 || !gpui && i == 4 {
				want = `{"injectSteps":[{"systemMessage":{"systemMessage":"` + todoMsg + `"}}]}`
			}
			event(fmt.Sprintf(`"hookEventName":"PreInvocation","invocationNum":%d`, i), want)
			event(fmt.Sprintf(`"hookEventName":"PostToolUse","toolCall":{"id":"private-%d","name":"run_command"}`, i), `{}`)
			if status := map[int]string{0: "pending", 5: "in_progress", 9: "done"}[i]; status != "" {
				event(fmt.Sprintf(`"hookEventName":"PostToolUse","toolCall":{"id":"step-%d","name":"update_steps","args":{"steps":[{"title":"private-task","status":%q}]}}`, i, status), `{}`)
			}
		}
	}
}

func TestAntigravityReminders(t *testing.T) {
	isolated(t)
	dir := t.TempDir()
	task := filepath.Join(dir, "task.md")
	event := func(fields, msg string) {
		t.Helper()
		want := `{}`
		if msg != "" {
			want = `{"injectSteps":[{"systemMessage":{"systemMessage":"` + msg + `"}}]}`
		}
		check(t, "antigravity", fmt.Sprintf(`{"conversationId":"private-session","artifactDirectoryPath":%q,%s}`, dir, fields), want)
	}
	pre := func(i int, msg string) {
		event(fmt.Sprintf(`"hookEventName":"PreInvocation","invocationNum":%d`, i), msg)
	}
	tool := func(i int, extra string) {
		event(fmt.Sprintf(`"hookEventName":"PostToolUse",%s"toolCall":{"id":"private-%d","name":"view_file","args":{}}`, extra, i), "")
	}
	for i := range 14 {
		if mark := map[int]string{0: " ", 4: "/", 9: "x"}[i]; mark != "" {
			if err := os.WriteFile(task, []byte("- ["+mark+"] private-task"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		pre(i, map[int]string{2: budgetMsg, 8: todoMsg}[i])
		if i == 0 {
			tool(99, `"error":"failed",`)
			tool(0, "")
			tool(1, "")
			tool(2, "")
		}
		tool(i*10, "")
	}
	linkDir := t.TempDir()
	if err := os.WriteFile(task, []byte("- [ ] private-open"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(task, filepath.Join(linkDir, "task.md")); err != nil {
		t.Skip(err)
	}
	dir = linkDir
	pre(0, "")
	for i := range 4 {
		tool(i+200, "")
		pre(i+1, map[int]string{4: budgetMsg}[i+1])
	}
}

// agy sends an empty error string on successful calls.
func TestAntigravityEmptyErrorCounts(t *testing.T) {
	const notice = `{"injectSteps":[{"systemMessage":{"systemMessage":"` + budgetMsg + `"}}]}`
	for _, tt := range []struct{ name, error, want string }{
		{"empty string", `""`, notice},
		{"message", `"failed"`, `{}`},
		{"blank string", `" "`, `{}`},
		{"other value", `false`, `{}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			isolated(t)
			event := func(fields, want string) {
				t.Helper()
				check(t, "antigravity", `{"conversationId":"private-session",`+fields+`}`, want)
			}
			event(`"hookEventName":"PreInvocation","invocationNum":0`, `{}`)
			for i := range 4 {
				event(fmt.Sprintf(`"hookEventName":"PostToolUse","error":%s,"toolCall":{"id":"private-%d","name":"view_file"}`, tt.error, i), `{}`)
			}
			event(`"hookEventName":"PreInvocation","invocationNum":1`, tt.want)
		})
	}
}

func TestClaudeEmptyErrorStillDropped(t *testing.T) {
	isolated(t)
	claudeEvent(t, prompt, `{}`)
	for i := range 5 {
		claudeEvent(t, fmt.Sprintf(post, i, "Read")+`"error":"","tool_response":"ok"`, `{}`)
	}
}
