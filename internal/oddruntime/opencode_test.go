package oddruntime

import (
	"fmt"
	"strings"
	"testing"
)

const openPost = `{"event":"after","sessionID":"private-session","requestID":"private-%d","callID":"private-%d","tool":"%s","bytes":%s}`
const openNotice = `{"additionalContext":"` + budgetMsg + `"}`

func TestOpenCodeHookBudget(t *testing.T) {
	isolated(t)
	claudeEvent(t, prompt, `{}`)
	check(t, "antigravity", `{"conversationId":"private-session","hookEventName":"PreInvocation","invocationNum":0}`, `{}`)
	antiRead := func(i int) {
		check(t, "antigravity", fmt.Sprintf(`{"conversationId":"private-session","hookEventName":"PostToolUse","toolCall":{"id":"private-%d","name":"view_file"}}`, i), `{}`)
	}
	for i := range 3 {
		claudeEvent(t, fmt.Sprintf(post, i, "Read")+`"tool_response":"ok"`, `{}`)
		antiRead(i)
	}
	for i, tool := range []string{"Read", "view_file", "read", "grep", "glob", "websearch", "webfetch"} {
		want := `{}`
		if i == 5 {
			want = openNotice
		}
		event := fmt.Sprintf(openPost, 1, i, tool, "0")
		check(t, "opencode", event, want)
		check(t, "opencode", event, `{}`)
	}
	check(t, "opencode", fmt.Sprintf(openPost, 2, 1, "webfetch", "40000"), `{}`)
	check(t, "opencode", fmt.Sprintf(openPost, 2, 2, "read", "1"), openNotice)
	claudeEvent(t, fmt.Sprintf(post, 3, "Read")+`"tool_response":"ok"`, `{"hookSpecificOutput":{"additionalContext":"`+budgetMsg+`","hookEventName":"PostToolUse"}}`)
	antiRead(3)
	check(t, "antigravity", `{"conversationId":"private-session","hookEventName":"PreInvocation","invocationNum":1}`, `{"injectSteps":[{"systemMessage":{"systemMessage":"`+budgetMsg+`"}}]}`)
}

func TestOpenCodeDelayedDiscovery(t *testing.T) {
	isolated(t)
	first := fmt.Sprintf(openPost, 1, 1, "read", "40001")
	check(t, "opencode", first, openNotice)
	for i := 1; i <= 3; i++ {
		check(t, "opencode", fmt.Sprintf(openPost, 2, i, "read", "0"), `{}`)
	}
	check(t, "opencode", first, `{}`)
	check(t, "opencode", fmt.Sprintf(openPost, 1, 2, "read", "40001"), `{}`)
	check(t, "opencode", fmt.Sprintf(openPost, 2, 4, "read", "0"), openNotice)
}

func TestOpenCodeDelayedTodoTurns(t *testing.T) {
	isolated(t)
	check(t, "opencode", fmt.Sprintf(openPost, 0, 0, "todowrite", `0,"todos":[{"status":"pending"}]`), `{}`)
	for call, request := range []int{1, 2, 1, 2, 1, 3, 4} {
		check(t, "opencode", fmt.Sprintf(openPost, request, call, "bash", "0"), `{}`)
	}
	check(t, "opencode", fmt.Sprintf(openPost, 5, 7, "bash", "0"), `{"additionalContext":"`+todoMsg+`"}`)
}

func TestOpenCodeHookMalformed(t *testing.T) {
	isolated(t)
	read := fmt.Sprintf(openPost, 1, 1, "read", "40001")
	check(t, "opencode", fmt.Sprintf(openPost, 1, 0, "read", "40000"), `{}`)
	for _, n := range []string{"-1", "1.5", "1e5", `"1"`, "null", "2147483648", "9223372036854775808"} {
		check(t, "opencode", fmt.Sprintf(openPost, 1, 1, "read", n), `{}`)
	}
	for _, bad := range []string{
		strings.Replace(read, `"requestID":"private-1"`, `"requestID":" "`, 1),
		strings.Replace(read, `"callID":"private-1"`, `"callID":false`, 1),
		strings.Replace(read, `"private-session"`, `"`+strings.Repeat("x", 513)+`"`, 1),
		strings.Replace(read, `{`, `{"error":"failed",`, 1),
		strings.Replace(read, `{`, `{"todos":[],`, 1),
		fmt.Sprintf(openPost, 2, 1, "todowrite", `0,"todos":[{"status":"unknown"}]`),
		`{"event":"before","tool":"task","agent":"gentle-ai-verify","cwd":"relative","prompt":"inspect"}`,
	} {
		check(t, "opencode", bad, `{}`)
	}
	check(t, "opencode", fmt.Sprintf(openPost, 1, 1, "read", "1"), openNotice)
}

func TestOpenCodeHookTodos(t *testing.T) {
	isolated(t)
	check(t, "opencode", fmt.Sprintf(openPost, 0, 0, "todowrite", `0,"todos":[{"status":"pending"}]`), `{}`)
	for turn := 1; turn <= 10; turn++ {
		for call := range 5 {
			tool, size, want := "bash", "0", `{}`
			if turn == 5 && call == 0 {
				tool, size = "read", "40001"
				want = `{"additionalContext":"` + todoMsg + `\n` + budgetMsg + `"}`
			}
			check(t, "opencode", fmt.Sprintf(openPost, turn, call, tool, size), want)
		}
		if turn == 5 {
			check(t, "opencode", fmt.Sprintf(openPost, turn, 5, "todowrite", `0,"todos":[]`), `{}`)
		}
	}
}
