package oddruntime

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/gentleman-programming/gentle-ai/v5/internal/components/filemerge"
	"github.com/gentleman-programming/gentle-ai/v5/internal/filecoord"
	"github.com/gentleman-programming/gentle-ai/v5/internal/state"
)

const exploration = "Exploration budget exceeded. Use one configured explorer for ongoing discovery. This is context for the original task, not a new request or permission to bypass guards."
const stale = "The todo plan has not been reviewed during several tool-use turns. Check whether it still matches the work performed and update tasks where needed. Do not mark work done without verification."

type progress struct {
	Session, Prompt string
	ClosedRequests  []string `json:",omitempty"`
	Invocation      int64
	Seen            map[string]bool
	Lookups         int
	Bytes           int64
	Notified        bool
	Used, Updated   bool
	Tasks           map[string]bool
	ListOpen        bool
	Artifact        string
	Turns           int
}

func digest(s string) string          { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }
func str(o object, key string) string { s, _ := o[key].(string); return s }

func reminders(e object, claude, gpui bool) object {
	event, session := str(e, "hookEventName"), str(e, "conversationId")
	call, _ := e["toolCall"].(object)
	id, name := str(call, "id"), str(call, "name")
	var invocation int64
	if claude {
		event, session = str(e, "hook_event_name"), str(e, "session_id")
		if e["agent_id"] != nil || e["parent_thread_id"] != nil || !optionalStrings(e, "prompt_id") || (event != "UserPromptSubmit" && event != "PostToolUse") {
			return object{}
		}
		id, name = str(e, "tool_use_id"), str(e, "tool_name")
	} else if event == "PreInvocation" {
		n, _ := e["invocationNum"].(json.Number)
		var err error
		invocation, err = n.Int64()
		if err != nil || invocation < 0 {
			return object{}
		}
	} else if event != "PostToolUse" {
		return object{}
	}
	response, _ := e["tool_response"].(object)
	// agy sends an empty error string on successful calls.
	if strings.TrimSpace(session) == "" || (e["error"] != nil && (claude || e["error"] != "")) || response["is_error"] == true || response["error"] != nil || response["success"] == false {
		return object{}
	}
	post := event == "PostToolUse"
	if post && (strings.TrimSpace(id) == "" || strings.TrimSpace(name) == "") {
		return object{}
	}
	key := digest(fmt.Sprintf("%t:%s", claude, session))
	if gpui {
		key = digest("gpui:" + session)
	}
	msg := withProgress(key, !post && invocation == 0, func(p *progress) string {
		prompt := ""
		if s := str(e, "prompt_id"); s != "" {
			prompt = digest(s)
		}
		if post {
			if prompt != "" && p.Prompt != "" && prompt != p.Prompt {
				return ""
			}
			if !p.accept(id) {
				return ""
			}
			if claude {
				p.trackTasks(name, e, response)
			} else if gpui && name == "update_steps" {
				args, _ := call["args"].(object)
				steps, _ := args["steps"].([]any)
				p.ListOpen, p.Updated = false, true
				for _, item := range steps {
					step, _ := item.(object)
					// GPUI only considers the literal status "done" complete.
					if str(step, "status") != "done" {
						p.ListOpen = true
						break
					}
				}
			}
			return p.lookup(name, claude, e["tool_response"], 0)
		}
		return p.boundary(prompt, invocation, claude || gpui, str(e, "artifactDirectoryPath"))
	})
	if msg == "" {
		return object{}
	}
	if claude {
		return object{"hookSpecificOutput": object{"hookEventName": event, "additionalContext": msg}}
	}
	return object{"injectSteps": []object{{"systemMessage": object{"systemMessage": msg}}}}
}

func (p *progress) boundary(prompt string, invocation int64, nativeTodo bool, dir string) string {
	if (prompt != "" && prompt == p.Prompt) || (invocation > 0 && invocation <= p.Invocation) {
		return ""
	}
	p.Invocation = invocation
	var notices []string
	if invocation == 0 {
		p.Prompt, p.Seen = prompt, map[string]bool{}
		p.Lookups, p.Bytes, p.Notified = 0, 0, false
	} else if msg := p.budget(); msg != "" {
		notices = append(notices, msg)
	}
	if !nativeTodo {
		p.observeArtifact(dir)
	}
	// Only a boundary proves no later call in this turn reconciled the plan.
	if p.Updated || (!p.ListOpen && len(p.Tasks) == 0) {
		p.Turns = 0
	} else if p.Used && p.Turns < 4 {
		p.Turns++
		if p.Turns == 4 {
			notices = append(notices, stale)
		}
	}
	p.Used, p.Updated = false, false
	return strings.Join(notices, "\n")
}

func (p *progress) accept(id string) bool {
	key := digest(id)
	if p.Seen[key] || len(p.Seen) >= 256 {
		return false
	}
	p.Seen[key], p.Used = true, true
	return true
}

func (p *progress) lookup(name string, immediate bool, response any, size int64) string {
	if p.Notified || !discovery(name, immediate) {
		return ""
	}
	p.Lookups++
	if !immediate {
		return ""
	}
	p.Bytes += size + int64(textBytes(response))
	return p.budget()
}

func (p *progress) budget() string {
	if !p.Notified && (p.Lookups > 3 || p.Bytes > 40000) {
		p.Notified = true
		return exploration
	}
	return ""
}

func discovery(name string, claude bool) bool {
	switch name {
	case "Read", "Grep", "Glob", "WebSearch", "WebFetch", "mcp__codegraph__codegraph_query", "mcp__codegraph__codegraph_explore", "mcp__engram__mem_search", "mcp__engram__mem_get_observation", "mcp__engram__mem_context":
		return claude
	case "view_file", "view_file_outline", "view_code_item", "list_directory", "grep_search", "find", "code_search", "search_web":
		return !claude
	}
	return false
}

func textBytes(result any) int {
	switch r := result.(type) {
	case string:
		return len(r)
	case []any:
		total := 0
		for _, part := range r {
			if block, ok := part.(object); ok && block["type"] == "text" {
				total += len(str(block, "text"))
			}
		}
		return total
	case object:
		if r["type"] == "image" || r["type"] == "document" {
			return 0
		}
		if file, ok := r["file"].(object); ok {
			return len(str(file, "content"))
		}
		if r["content"] != nil {
			return textBytes(r["content"])
		}
		if r["type"] == "text" {
			return len(str(r, "text"))
		}
		return len(str(r, "result"))
	}
	return 0
}

func (p *progress) trackTasks(name string, e, response object) {
	input, _ := e["tool_input"].(object)
	switch name {
	case "TodoWrite":
		todos, ok := input["todos"].([]any)
		if !ok {
			return
		}
		open := false
		for _, item := range todos {
			task, _ := item.(object)
			switch task["status"] {
			case "pending", "in_progress":
				open = true
			case "completed":
			default:
				return
			}
		}
		p.ListOpen, p.Updated = open, true
	case "TaskCreate", "TaskUpdate":
		id, status := str(input, "taskId"), str(input, "status")
		if name == "TaskCreate" {
			task, _ := response["task"].(object)
			id, status = str(task, "id"), str(task, "status")
			if status == "" {
				status = "pending"
			}
		}
		if strings.TrimSpace(id) == "" {
			return
		}
		key := digest(id)
		switch status {
		case "pending", "in_progress":
			if len(p.Tasks) >= 128 && !p.Tasks[key] {
				return
			}
			p.Tasks[key] = true
		case "completed", "deleted":
			delete(p.Tasks, key)
		default:
			return
		}
		p.Updated = true
	}
}

var actionable = regexp.MustCompile(`(?m)^[\t ]*[-*+]\s+\[[ /]\]`)

func (p *progress) observeArtifact(dir string) {
	data, err := regular(dir, "task.md")
	if err != nil {
		p.ListOpen, p.Artifact = false, ""
		return
	}
	fingerprint := digest(string(data))
	p.ListOpen, p.Updated, p.Artifact = actionable.Match(data), p.Artifact != fingerprint, fingerprint
}

func regular(dir, name string) ([]byte, error) {
	const limit = 64 << 10
	if !filepath.IsAbs(dir) {
		return nil, os.ErrInvalid
	}
	dir = filepath.Clean(dir)
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return nil, os.ErrInvalid
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if opened, err := root.Stat("."); err != nil || !os.SameFile(info, opened) {
		return nil, os.ErrInvalid
	}
	before, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() || before.Size() > limit {
		return nil, os.ErrInvalid
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if after, err := f.Stat(); err != nil || !os.SameFile(before, after) {
		return nil, os.ErrInvalid
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if len(data) > limit {
		return nil, os.ErrInvalid
	}
	return data, err
}

// Fixed slots bound both records and locks. A collision can evict a session
// only on a fresh request, never import another session's observations.
func withProgress(key string, start bool, advance func(*progress) string) string {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) || state.ValidateHomeEnv() != nil {
		return ""
	}
	base := state.Dir(home)
	if os.MkdirAll(base, 0700) != nil {
		return ""
	}
	base, err = filepath.EvalSymlinks(base)
	if err != nil {
		return ""
	}
	dir := filepath.Join(base, "odd-runtime")
	if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
		return ""
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
		return ""
	}
	slot := key[:3]
	path := filepath.Join(dir, slot)
	// A single assistant turn can launch several discovery calls together.
	// Serialize their short updates without holding the host on a stuck writer.
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	lease, err := filecoord.Acquire(ctx, path, dir)
	for errors.Is(err, filecoord.ErrBusy) && ctx.Err() == nil {
		time.Sleep(5 * time.Millisecond)
		lease, err = filecoord.Acquire(ctx, path, dir)
	}
	if err != nil {
		return ""
	}
	defer lease.Release()
	var p progress
	data, err := regular(dir, slot)
	if err == nil {
		if json.Unmarshal(data, &p) != nil || p.Seen == nil || p.Tasks == nil {
			return ""
		}
	} else if !os.IsNotExist(err) {
		return ""
	}
	if p.Session != key {
		if !start {
			return ""
		}
		p = progress{Session: key, Tasks: map[string]bool{}}
	}
	msg := advance(&p)
	next, _ := json.Marshal(p)
	if _, err := filemerge.WriteFileAtomicMode(path, next, 0600); err != nil {
		return ""
	}
	return msg
}
