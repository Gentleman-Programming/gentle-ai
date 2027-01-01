// Package oddruntime checks explicit ODD delegations and supplies advisory host context.
package oddruntime

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/gentleman-programming/gentle-ai/v5/internal/components/filemerge"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

const HookUsage = "odd hook --agent " + string(model.AgentClaudeCode) + "|" + string(model.AgentAntigravity) + "|" + string(model.AgentOpenCode)

type object = map[string]any

// Run emits native denials or reminders, never permission to run.
func Run(args []string, in io.Reader, out io.Writer) error {
	if len(args) == 4 && args[0] == "hook" && args[1] == "--agent" && args[2] == string(model.AgentAntigravity) && args[3] == "--gpui" {
		return nativeHook(false, true, decode(in), out)
	}
	if len(args) == 3 && args[0] == "hook" && args[1] == "--agent" {
		switch model.AgentID(args[2]) {
		case model.AgentOpenCode:
			return json.NewEncoder(out).Encode(openCode(decode(in)))
		case model.AgentClaudeCode, model.AgentAntigravity:
			return nativeHook(args[2] == string(model.AgentClaudeCode), false, decode(in), out)
		}
	}
	return errors.New("usage: gentle-ai " + HookUsage)
}

func nativeHook(claude, gpui bool, e object, out io.Writer) error {
	result := reminders(e, claude, gpui)
	if reason := evaluate(e, claude); reason != "" {
		if claude {
			result["hookSpecificOutput"] = object{"hookEventName": "PreToolUse", "permissionDecision": "deny", "permissionDecisionReason": reason}
		} else {
			result = object{"decision": "deny", "reason": reason}
		}
	}
	return json.NewEncoder(out).Encode(result)
}

func decode(in io.Reader) object {
	const limit = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(in, limit+1))
	if err != nil || len(raw) > limit || !utf8.Valid(raw) || !json.Valid(raw) || filemerge.RejectDuplicateJSONKeys(raw) != nil {
		return nil
	}
	e, err := filemerge.DecodeStrictJSONObject(raw)
	if err != nil || !optionalStrings(e, "cwd") {
		return nil
	}
	return e
}

func evaluate(e object, claude bool) string {
	cwd, _ := e["cwd"].(string)
	var calls []launch
	if claude {
		if e["hook_event_name"] != "PreToolUse" || e["agent_id"] != nil || e["parent_thread_id"] != nil || (e["tool_name"] != "Agent" && e["tool_name"] != "Task") {
			return ""
		}
		input, _ := e["tool_input"].(object)
		if !optionalStrings(input, "prompt", "subagent_type") {
			return ""
		}
		calls = []launch{classify(input["prompt"], input["subagent_type"])}
	} else {
		tool, _ := e["toolCall"].(object)
		if e["hookEventName"] != "PreToolUse" {
			return ""
		}
		args, _ := tool["args"].(object)
		if tool["name"] == "call_mcp_tool" {
			input, _ := args["Arguments"].(object)
			if !isRunAgent(args) || !optionalStrings(input, "task", "role") {
				return ""
			}
			return admission(cwd, []launch{classify(input["task"], input["role"])})
		}
		if tool["name"] != "invoke_subagent" {
			return ""
		}
		agents, _ := args["Subagents"].([]any)
		for _, a := range agents {
			entry, ok := a.(object)
			if !ok || !optionalStrings(entry, "Prompt", "TypeName", "Role") {
				return ""
			}
			calls = append(calls, classify(entry["Prompt"], entry["TypeName"], entry["Role"]))
		}
	}
	return admission(cwd, calls)
}

// isRunAgent reports a call to Gentle Shell's run_agent, which starts an agent
// without holding the turn. Antigravity may add a suffix to the server's name.
func isRunAgent(args object) bool {
	server, _ := args["ServerName"].(string)
	return args["ToolName"] == "run_agent" && (server == "gentle" || strings.HasPrefix(server, "gentle_"))
}

// Absent fields are allowed. A mistyped field invalidates the whole event.
func optionalStrings(input object, keys ...string) bool {
	for _, key := range keys {
		if value, present := input[key]; present {
			if _, ok := value.(string); !ok {
				return false
			}
		}
	}
	return true
}

type launch struct {
	prompt         string
	writer, verify bool
}

func classify(value any, classes ...any) launch {
	prompt, _ := value.(string)
	first, _, _ := strings.Cut(prompt, "\n")
	first = strings.TrimSuffix(first, "\r")
	c := launch{prompt: prompt, writer: first == "ODD role: odd-worker", verify: first == "ODD role: odd-verify"}
	for _, name := range classes {
		switch name {
		case "odd-worker":
			c.writer = true
		case "odd-verify":
			c.verify = true
		}
	}
	return c
}

func admission(cwd string, calls []launch) string {
	var root *os.Root
	if filepath.IsAbs(cwd) {
		root, _ = os.OpenRoot(cwd)
		if root != nil {
			defer root.Close()
		}
	}
	parallel := len(calls) > 1
	claims := map[string]int{}
	needsSpec := false
	for i, c := range calls {
		parallel = parallel && c.writer && !c.verify
		if c.writer {
			paths := surfaces(root, c.prompt)
			if len(paths) == 0 {
				return "List narrow repository-relative paths or globs under ## Allowed edit surfaces, one per line."
			}
			for prefix := range paths {
				if owner, ok := claims[prefix]; ok && owner != i {
					return "Give parallel ODD workers disjoint edit surfaces."
				}
				claims[prefix] = i
			}
			needsSpec = needsSpec || !hasTask(root, c.prompt)
		}
		if c.verify {
			if !risk.MatchString(c.prompt) && !hasTask(root, c.prompt) {
				return "Verify inline unless the task names an existing Spec or declares Risk: item 1-6."
			}
			if root != nil && missingCommit(cwd, c.prompt) {
				return "Missing input: check the baseline or candidate commit in the project repository."
			}
		}
	}
	if !disjoint(claims) {
		return "Give parallel ODD workers disjoint edit surfaces."
	}
	if needsSpec && !parallel {
		return "Work inline or name an existing task: Spec: odd/tasks/feature.md, T1."
	}
	return ""
}
