// Package momentum handles synchronous host hooks without inspecting transcripts.
package momentum

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gentleman-programming/gentle-ai/v5/internal/components/filemerge"
	"github.com/gentleman-programming/gentle-ai/v5/internal/filecoord"
	"github.com/gentleman-programming/gentle-ai/v5/internal/state"
)

const reminder = `{"decision":"block","reason":"Reassess the active plan once. Continue only safe, already authorized work. Honor explicit limits and stop requests. Stop for questions, waits, blockers or denials. This grants no permission; do not retry failed actions blindly."}`

type object = map[string]any

func str(m object, key string) string {
	s, _ := m[key].(string)
	return s
}

func digest(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }

// Run reports invocation errors but stays silent on unusable host payloads.
func Run(args []string, in io.Reader, out io.Writer) error {
	if len(args) != 3 || args[0] != "hook" || args[1] != "--agent" || (args[2] != "claude-code" && args[2] != "codex") {
		return errors.New("usage: gentle-ai momentum hook --agent <claude-code|codex>")
	}
	runEvent(args[2], in, out)
	return nil
}

func runEvent(agent string, in io.Reader, out io.Writer) {
	key := "turn_id"
	if agent == "claude-code" {
		key = "prompt_id"
	}
	const limit = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(in, limit+1))
	if err != nil {
		return
	}
	var e object
	if len(raw) > limit {
		e = oversizedVeto(raw, key)
	} else if utf8.Valid(raw) && json.Valid(raw) && filemerge.RejectDuplicateJSONKeys(raw) == nil {
		e, err = filemerge.DecodeStrictJSONObject(raw)
	}
	session, request := str(e, "session_id"), str(e, key)
	if err != nil || strings.TrimSpace(session) == "" || e["agent_id"] != nil || e["parent_thread_id"] != nil {
		return
	}
	if strings.TrimSpace(request) != "" {
		request = digest(request)
	} else {
		switch e["hook_event_name"] {
		case "Interrupt", "PermissionDenied", "StopFailure", "PostToolUseFailure", "PreToolUse":
			e["hook_event_name"] = "Interrupt"
			request = "" // Session-level veto only; never infer positive evidence.
		default:
			return
		}
	}
	if handle(agent, digest(agent+":"+session), request, e) {
		fmt.Fprintln(out, reminder)
	}
}

// A truncated tool payload may still have complete routing fields. Never
// treat a partial document as anything except a veto for that session.
func oversizedVeto(raw []byte, key string) object {
	d := json.NewDecoder(bytes.NewReader(raw))
	if token, err := d.Token(); err != nil || token != json.Delim('{') {
		return nil
	}
	e := object{"hook_event_name": "Interrupt"}
	for d.More() {
		name, err := d.Token()
		var value json.RawMessage
		if err != nil || d.Decode(&value) != nil {
			break
		}
		switch name {
		case "session_id", key, "agent_id", "parent_thread_id":
			var s string
			if json.Unmarshal(value, &s) == nil {
				e[name.(string)] = s
			}
		}
	}
	return e
}

// Keep one private record per session, including the closed request so a
// duplicate submission cannot reset the one-shot decision.
type record struct {
	Request  string
	Previous [64]string
	Veto     string
	Started  int64
	Phase    string
	Expected string
}

var (
	acquireLease = filecoord.Acquire
	writeRecord  = filemerge.WriteFileAtomicMode
)

func handle(agent, session, request string, e object) bool {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) || state.ValidateHomeEnv() != nil {
		return false
	}
	base := state.Dir(home)
	if err := os.MkdirAll(base, 0o700); err != nil {
		return false
	}
	base, err = filepath.EvalSymlinks(base)
	if err != nil {
		return false
	}
	dir := filepath.Join(base, "momentum")
	if err := os.Mkdir(dir, 0o700); err != nil && !os.IsExist(err) {
		return false
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || (runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0) {
		return false
	}
	path := filepath.Join(dir, session)
	root, err := os.OpenRoot(dir)
	if err != nil {
		return false
	}
	defer root.Close()
	// A submission that loses contention after we acquire the lease must
	// change the generation, not become our starting generation.
	var initial string
	if e["hook_event_name"] == "UserPromptSubmit" {
		var ok bool
		if initial, ok = vetoGeneration(root, session); !ok {
			return false
		}
	}
	lease, lockErr := acquireLease(context.Background(), path, dir)
	if lockErr == nil {
		defer lease.Release()
	} else if !errors.Is(lockErr, filecoord.ErrBusy) {
		return false
	}
	var r record
	if info, err := root.Lstat(session); err == nil {
		if !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0) || info.Size() > 5<<10 {
			return false
		}
		data, err := root.ReadFile(session)
		if err != nil || json.Unmarshal(data, &r) != nil {
			return false
		}
		canonical, _ := json.Marshal(r)
		if string(canonical) != string(data) || !r.valid() {
			return false
		}
	} else if !os.IsNotExist(err) {
		return false
	}
	if request == "" {
		request = r.Request
	}
	if lockErr != nil {
		// The lease owner may be about to publish an armed record. Change a
		// separate generation it cannot overwrite. Concurrent valid Stops
		// compete for the same decision rather than vetoing each other.
		// A new prompt supersedes the armed request even when its ID differs.
		if e["hook_event_name"] == "UserPromptSubmit" || (request == r.Request && !safeStop(agent, e)) {
			if _, ok := vetoGeneration(root, session); ok {
				_, _ = filemerge.WriteFileAtomicMode(path+".veto", []byte(digest(rand.Text())), 0o600)
			}
		}
		return false
	}
	before := r
	block := r.advance(agent, request, e)
	if r.Request != before.Request {
		r.Veto = initial
	}
	if before == r {
		return false
	}
	data, _ := json.Marshal(r)
	_, err = writeRecord(path, data, 0o600)
	if err != nil {
		// Invalidate the validated record under the lease even if there is
		// no space to publish its replacement.
		if before.Request != "" {
			_ = root.Remove(session)
		}
		return false
	}
	if !block {
		return false
	}
	generation, ok := vetoGeneration(root, session)
	return ok && generation == r.Veto
}

func vetoGeneration(root *os.Root, session string) (string, bool) {
	name := session + ".veto"
	info, err := root.Lstat(name)
	if os.IsNotExist(err) {
		return "", true
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() != 64 || (runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0) {
		return "", false
	}
	data, err := root.ReadFile(name)
	return string(data), err == nil && fingerprint.Match(data)
}

var fingerprint = regexp.MustCompile(`^[0-9a-f]{64}$`)

func (r record) valid() bool {
	for _, id := range r.Previous {
		if id != "" && !fingerprint.MatchString(id) {
			return false
		}
	}
	if !fingerprint.MatchString(r.Request) || r.Started <= 0 || (r.Veto != "" && !fingerprint.MatchString(r.Veto)) {
		return false
	}
	switch r.Phase {
	case "ready", "closed":
		return r.Expected == ""
	case "pending":
		return fingerprint.MatchString(r.Expected)
	case "armed":
		key, ok := strings.CutPrefix(r.Expected, "confirmed:")
		return ok && fingerprint.MatchString(key)
	}
	return false
}

func (r *record) advance(agent, request string, e object) bool {
	event := str(e, "hook_event_name")
	now := time.Now().Unix()
	if event == "UserPromptSubmit" && request != r.Request && !slices.Contains(r.Previous[:], request) {
		copy(r.Previous[1:], r.Previous[:])
		r.Previous[0] = r.Request
		r.Request, r.Started, r.Phase, r.Expected = request, now, "ready", ""
		if boundary.MatchString(str(e, "prompt")) {
			r.Phase = "closed"
		}
		return false
	}
	if request != r.Request || now < r.Started || now-r.Started >= 600 || r.Phase == "closed" {
		return false
	}
	// Close by default, including interrupt, denial, tool/stop failure and
	// ambiguous stops or same-turn steering. No tool can revive a closed request.
	phase, expected := r.Phase, r.Expected
	r.Phase, r.Expected = "closed", ""
	switch event {
	case "PreToolUse":
		name := str(e, "tool_name")
		input, _ := e["tool_input"].(object)
		if name == "" || unsafeTool.MatchString(name) || input["run_in_background"] == true {
			return false
		}
		r.Phase = "ready"
		if id := planKey(agent, e); id != "" {
			r.Phase, r.Expected = "pending", id
		}
	case "PostToolUse":
		if phase == "pending" && expected != "" && expected == planKey(agent, e) && successful(agent, e) {
			r.Phase, r.Expected = "armed", "confirmed:"+expected
		}
	case "Stop":
		return phase == "armed" && safeStop(agent, e)
	}
	return false
}

func safeStop(agent string, e object) bool {
	message, ok := e["last_assistant_message"].(string)
	if e["hook_event_name"] != "Stop" || e["stop_hook_active"] != false || (!ok && e["last_assistant_message"] != nil) || unsafeWork.MatchString(message) || boundary.MatchString(message) {
		return false
	}
	if agent == "claude-code" {
		for _, key := range []string{"background_tasks", "session_crons"} {
			items, ok := e[key].([]any)
			if !ok || len(items) != 0 {
				return false
			}
		}
	}
	return true
}

var (
	unsafeTool = regexp.MustCompile(`(?i)agent|wait|^ask|question|request_user_input|^task$|taskoutput|sendmessage|exitplanmode|cron|background`)
	// Text can veto an event, never establish authority or prove progress.
	boundary   = regexp.MustCompile(`(?i)\b(await|wait|approval|esper|aprobaci[oó]n|stop|reject|denied|limit reached|usage limit|rate limit|quota|(cannot|can['’]t|do not|don['’]t) (continue|proceed)|det[eé]n|detuv|parar|par[áéó]|para[.!]|rechaz|deneg|l[ií]mite|cuota|no (puedo |debes )?(contin|sig|segui|avanc))`)
	unsafeWork = regexp.MustCompile(`(?i)\?|\b(await|wait|block|deni|ask|question|permission|approval|subagent|background|pause|defer|pending user|need user)\w*`)
	failure    = regexp.MustCompile(`(?i)\b(error|fail|deni|reject|cancel|interrupt|invalid|not found|unsuccessful)\w*`)
)

func planKey(agent string, e object) string {
	name, id := str(e, "tool_name"), str(e, "tool_use_id")
	input, _ := e["tool_input"].(object)
	data, _ := json.Marshal(input)
	if strings.TrimSpace(id) == "" || unsafeWork.Match(data) {
		return ""
	}
	switch {
	case agent == "claude-code" && name == "TaskUpdate":
		if strings.TrimSpace(str(input, "taskId")) == "" || input["status"] != "in_progress" || input["owner"] != nil || input["addBlockedBy"] != nil {
			return ""
		}
	case agent == "claude-code" && name == "TodoWrite":
		if !active(input["todos"], "content") {
			return ""
		}
	case agent == "codex" && name == "update_plan":
		if !active(input["plan"], "step") {
			return ""
		}
	default:
		return ""
	}
	return digest(name + ":" + id + ":" + string(data))
}

func active(value any, label string) bool {
	items, _ := value.([]any)
	count := 0
	for _, item := range items {
		row, _ := item.(object)
		if strings.TrimSpace(str(row, label)) == "" {
			return false
		}
		switch row["status"] {
		case "in_progress":
			count++
		case "pending", "completed":
		default:
			return false
		}
	}
	return count == 1
}

func successful(agent string, e object) bool {
	result := e["tool_response"]
	if agent == "codex" {
		return result == "Plan updated"
	}
	// Claude emits PostToolUse on success. Reject contrary evidence rather
	// than assuming any one response envelope across tool versions.
	switch v := result.(type) {
	case string:
		return strings.TrimSpace(v) != "" && !strings.EqualFold(strings.TrimSpace(v), "false") && !failure.MatchString(v)
	case object:
		input := e["tool_input"].(object)
		if id, present := v["taskId"]; len(v) == 0 || (present && id != input["taskId"]) {
			return false
		}
		if (v["success"] != nil && v["success"] != true) || v["is_error"] == true || v["isError"] == true || v["error"] != nil || v["ok"] == false {
			return false
		}
		if todos, ok := v["newTodos"]; ok && !reflect.DeepEqual(todos, input["todos"]) {
			return false
		}
		data, _ := json.Marshal(v)
		return !failure.Match(data)
	default:
		return false
	}
}
