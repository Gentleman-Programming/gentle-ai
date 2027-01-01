package oddruntime

import (
	"encoding/json"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
)

// The adapter supplies a single normalized invocation, never a parallel batch.
func openCode(e object) object {
	tool := str(e, "tool")
	switch e["event"] {
	case "before":
		cwd, agent := str(e, "cwd"), str(e, "agent")
		prompt, ok := e["prompt"].(string)
		if len(e) != 5 || (tool != "task" && tool != "subagent") || !ok || !openCodeID(agent) || !filepath.IsAbs(cwd) || strings.ContainsRune(cwd, 0) {
			return object{}
		}
		// gentle-ai-worker also runs commands; only an explicit role makes it a writer.
		if agent == "gentle-ai-verify" {
			agent = "odd-verify"
		}
		call := classify(prompt, agent)
		if call.writer || call.verify {
			if reason := admission(cwd, []launch{call}); reason != "" {
				return object{"decision": "deny", "reason": reason}
			}
		}
	case "after":
		if msg := openCodePost(e, tool); msg != "" {
			return object{"additionalContext": msg}
		}
	}
	return object{}
}

func openCodeID(s string) bool {
	return len(s) <= 512 && strings.TrimSpace(s) != "" && strings.IndexFunc(s, unicode.IsControl) < 0
}

var openCodeLookups = map[string]string{
	"read": "Read", "grep": "Grep", "glob": "Glob", "webfetch": "WebFetch", "websearch": "WebSearch",
}

func openCodePost(e object, tool string) string {
	session, request, id := str(e, "sessionID"), str(e, "requestID"), str(e, "callID")
	n, _ := e["bytes"].(json.Number)
	size, err := n.Int64()
	if err != nil || size < 0 || size > math.MaxInt32 || !openCodeID(session) || !openCodeID(request) || !openCodeID(id) || !openCodeID(tool) {
		return ""
	}
	// Validate the whole snapshot before it can advance a request boundary.
	var snapshot progress
	if raw, present := e["todos"]; present {
		todos, ok := raw.([]any)
		if len(e) != 7 || tool != "todowrite" || !ok {
			return ""
		}
		for _, item := range todos {
			task, _ := item.(object)
			if len(task) != 1 {
				return ""
			}
		}
		snapshot.trackTasks("TodoWrite", object{"tool_input": e}, nil)
		if !snapshot.Updated {
			return ""
		}
	} else if len(e) != 6 {
		return ""
	}
	return withProgress(digest("opencode:"+session), true, func(p *progress) string {
		// A delayed call from a closed request must not reopen that turn.
		prompt := digest(request)
		if p.Prompt != "" && p.Prompt != prompt {
			if slices.Contains(p.ClosedRequests, prompt) {
				return ""
			}
			const history = 128
			p.ClosedRequests = append(p.ClosedRequests, p.Prompt)
			if len(p.ClosedRequests) > history {
				p.ClosedRequests = p.ClosedRequests[1:]
			}
		}
		msg := p.boundary(prompt, 0, true, "")
		if !p.accept(id) {
			return msg
		}
		if snapshot.Updated {
			p.ListOpen, p.Updated = snapshot.ListOpen, true
		}
		if notice := p.lookup(openCodeLookups[tool], true, nil, size); notice != "" {
			if msg != "" {
				return msg + "\n" + notice
			}
			return notice
		}
		return msg
	})
}
