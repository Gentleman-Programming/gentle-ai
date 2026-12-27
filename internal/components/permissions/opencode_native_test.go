package permissions

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	opencodeadapter "github.com/gentleman-programming/gentle-ai/v5/internal/agents/opencode"
)

// nativeDecision mirrors the host's findLast evaluator over a native rule
// list, with ask as the default when nothing matches. An action of "*" covers
// every action; the matcher is anchored and maps "*" to ".*", "?" to ".".
func nativeDecision(rules []map[string]any, action, command string) string {
	decision := "ask"
	command = strings.ReplaceAll(command, "\\", "/")
	for _, rule := range rules {
		ruleAction, _ := rule["action"].(string)
		if ruleAction != action && ruleAction != "*" {
			continue
		}
		resource, _ := rule["resource"].(string)
		pattern := regexp.QuoteMeta(resource)
		pattern = strings.ReplaceAll(pattern, `\*`, `.*`)
		pattern = strings.ReplaceAll(pattern, `\?`, `.`)
		if strings.HasSuffix(pattern, ` .*`) {
			pattern = strings.TrimSuffix(pattern, ` .*`) + `( .*)?`
		}
		re, err := regexp.Compile("^" + pattern + "$")
		if err == nil && re.MatchString(command) {
			decision, _ = rule["effect"].(string)
		}
	}
	return decision
}

func overlayRules(t *testing.T, raw []byte) []map[string]any {
	t.Helper()
	overlay, native, err := openCodeNativeOverlay(raw)
	if err != nil || !native {
		t.Fatalf("openCodeNativeOverlay = %v, %v, %v", overlay, native, err)
	}
	var doc struct {
		Permissions []map[string]any `json:"permissions"`
	}
	if err := json.Unmarshal(overlay, &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Permissions
}

// TestOpenCodeNativeDocumentsUseOrderedPermissions proves the permission
// injector writes the native ordered `permissions` rule list for native V2
// documents (instead of the legacy `permission` object), preserves rules the
// user already had, and stays idempotent.
func TestOpenCodeNativeDocumentsUseOrderedPermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "opencode.jsonc")
	seed := `{
  "providers": {"zai": {}},
  "permissions": [
    {"action": "shell", "resource": "git push", "effect": "ask"}
  ]
}`
	if err := os.WriteFile(path, []byte(seed), 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := InjectAtPath(path, opencodeadapter.NewAdapter())
	if err != nil {
		t.Fatalf("inject: %v", err)
	}
	if !res.Changed {
		t.Fatal("inject did not change a native document")
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		t.Fatal(err)
	}
	if _, exists := root["permission"]; exists {
		t.Fatalf("legacy permission object resurrected on a native document")
	}

	rules, _ := root["permissions"].([]any)
	resolved := map[string]string{}
	userKept := false
	for _, item := range rules {
		rule, _ := item.(map[string]any)
		action, _ := rule["action"].(string)
		resource, _ := rule["resource"].(string)
		effect, _ := rule["effect"].(string)
		resolved[action+"\x00"+resource] = effect
		if action == "shell" && resource == "git push" && effect == "ask" {
			userKept = true
		}
	}
	if !userKept {
		t.Fatalf("user-authored rule dropped: %v", rules)
	}
	if resolved["shell\x00*"] != "allow" {
		t.Fatalf("wildcard shell allow missing: %v", resolved)
	}
	if resolved["shell\x00sudo rm -rf /"] != "deny" {
		t.Fatalf("protected rm deny missing: %v", resolved)
	}
	if resolved["edit\x00*"] != "allow" {
		t.Fatalf("edit wildcard allow missing: %v", resolved)
	}
	if resolved["edit\x00**/.ssh/**"] != "deny" {
		t.Fatalf("sensitive path edit deny missing: %v", resolved)
	}
	if resolved["read\x00**/.ssh/**"] != "deny" {
		t.Fatalf("sensitive path read deny missing: %v", resolved)
	}

	// Second run must be idempotent: identical rules, no duplicates.
	res2, err := InjectAtPath(path, opencodeadapter.NewAdapter())
	if err != nil {
		t.Fatalf("second inject: %v", err)
	}
	if res2.Changed {
		t.Fatal("second inject rewrote identical rules")
	}
	raw2, _ := os.ReadFile(path)
	var root2 map[string]any
	json.Unmarshal(raw2, &root2)
	rules2, _ := root2["permissions"].([]any)
	if len(rules2) != len(rules) {
		t.Fatalf("second inject duplicated rules: %d -> %d", len(rules), len(rules2))
	}
}

// TestOpenCodeNativeOverlayKeepsUserGlobalDeny pins S2: a managed rule looser
// than the user's action-wide wildcard must not land after it and win as the
// last match. The user's global deny stays the effective decision.
func TestOpenCodeNativeOverlayKeepsUserGlobalDeny(t *testing.T) {
	raw := []byte(`{"permissions":[{"action":"shell","resource":"*","effect":"deny"}]}`)
	rules := overlayRules(t, raw)
	for _, command := range []string{"git push origin", "ls -la", "npm publish"} {
		if got := nativeDecision(rules, "shell", command); got != "deny" {
			t.Errorf("effective decision for %q = %q, want deny (user's global rule must govern)", command, got)
		}
	}
}

// TestOpenCodeNativeOverlayKeepsManagedDeniesUnderUserGlobalAllow proves the
// filter only drops looser rules: with a user global allow, stricter managed
// denies still land and govern their commands.
func TestOpenCodeNativeOverlayKeepsManagedDeniesUnderUserGlobalAllow(t *testing.T) {
	raw := []byte(`{"permissions":[{"action":"shell","resource":"*","effect":"allow"}]}`)
	rules := overlayRules(t, raw)
	if got := nativeDecision(rules, "shell", "chmod -R 777 /"); got != "deny" {
		t.Errorf("effective decision for protected rm = %q, want deny (managed deny must survive a user global allow)", got)
	}
	if got := nativeDecision(rules, "shell", "ls -la"); got != "allow" {
		t.Errorf("effective decision for ls = %q, want allow", got)
	}
}

// TestOpenCodeNativeOverlayKeepsGlobalActionDeny covers the user's "*" action
// rule, whose floor applies across managed shell, read, and edit defaults.
func TestOpenCodeNativeOverlayKeepsGlobalActionDeny(t *testing.T) {
	raw := []byte(`{"permissions":[{"action":"*","resource":"*","effect":"deny"}]}`)
	rules := overlayRules(t, raw)
	if got := nativeDecision(rules, "shell", "git push origin"); got != "deny" {
		t.Errorf("shell effective decision = %q, want deny", got)
	}
	if got := nativeDecision(rules, "read", ".ssh/id_ed25519"); got != "deny" {
		t.Errorf("read effective decision = %q, want deny", got)
	}
}

// TestWithoutNativeRulesLooserThanUserAsk pins scenario E2: a managed allow
// after the user's global ask would become a grant under last-match semantics.
func TestWithoutNativeRulesLooserThanUserAsk(t *testing.T) {
	user := []map[string]any{{"action": "shell", "resource": "*", "effect": "ask"}}
	managed := []map[string]any{
		{"action": "shell", "resource": "git push *", "effect": "allow"},
		{"action": "shell", "resource": "git rebase *", "effect": "ask"},
		{"action": "shell", "resource": "chmod -R 777 *", "effect": "deny"},
	}
	kept := withoutNativeRulesLooserThanUserDefault(user, managed)
	if len(kept) != 2 {
		t.Fatalf("kept %d managed rules, want 2 (ask and deny only): %v", len(kept), kept)
	}
	for _, rule := range kept {
		if rule["effect"] == "allow" {
			t.Errorf("managed allow survived the user's global ask: %v", rule)
		}
	}
}

// TestOpenCodeNativeOverlayKeepsWildcardActionAskRule pins (a): a user rule on
// action "*" covers every action, so its ask must govern a matching shell
// command even though the managed catch-all allow sorts before it.
func TestOpenCodeNativeOverlayKeepsWildcardActionAskRule(t *testing.T) {
	raw := []byte(`{"permissions":[{"action":"*","resource":"ls*","effect":"ask"}]}`)
	rules := overlayRules(t, raw)
	if got := nativeDecision(rules, "shell", "ls -la"); got != "ask" {
		t.Errorf("effective decision for 'ls -la' = %q, want ask (the user's action-* rule must govern)", got)
	}
	// Commands the user's rule cannot match must keep their managed allow.
	for _, tc := range []struct{ action, command string }{
		{"read", "notes.txt"},
		{"edit", "a.go"},
	} {
		if got := nativeDecision(rules, tc.action, tc.command); got != "allow" {
			t.Errorf("%s %q = %q, want allow (managed default must survive)", tc.action, tc.command, got)
		}
	}
}

// TestOpenCodeNativeOverlayKeepsWildcardActionDenyRule pins (b): the same rule
// on action "*" with a read resource must keep its deny for a matching path.
func TestOpenCodeNativeOverlayKeepsWildcardActionDenyRule(t *testing.T) {
	raw := []byte(`{"permissions":[{"action":"*","resource":"my-private/**","effect":"deny"}]}`)
	rules := overlayRules(t, raw)
	if got := nativeDecision(rules, "read", "my-private/x"); got != "deny" {
		t.Errorf("effective decision for 'my-private/x' = %q, want deny (the user's action-* rule must govern)", got)
	}
	if got := nativeDecision(rules, "read", "notes.txt"); got != "allow" {
		t.Errorf("read 'notes.txt' = %q, want allow (managed default must survive)", got)
	}
}

// TestOpenCodeNativeOverlayKeepsSafetyDeniesUnderWildcardActionAllow pins (c):
// a user allow on action "*" must not erase Gentle AI's own safety denies.
func TestOpenCodeNativeOverlayKeepsSafetyDeniesUnderWildcardActionAllow(t *testing.T) {
	raw := []byte(`{"permissions":[{"action":"*","resource":"*","effect":"allow"}]}`)
	rules := overlayRules(t, raw)
	for _, command := range []string{"git push --force", "ssh host"} {
		if got := nativeDecision(rules, "shell", command); got != "deny" {
			t.Errorf("effective decision for %q = %q, want deny", command, got)
		}
	}
}

// TestOpenCodeNativeWriterPreservesSequenceAndIsIdempotent pins (d): existing
// user rules keep their order and every triple, and a second write is identical.
func TestOpenCodeNativeWriterPreservesSequenceAndIsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "opencode.jsonc")
	seed := `{"permissions":[
		{"action":"shell","resource":"x","effect":"allow"},
		{"action":"shell","resource":"x","effect":"deny"},
		{"action":"shell","resource":"x","effect":"allow"}
	]}`
	if err := os.WriteFile(path, []byte(seed), 0o644); err != nil {
		t.Fatal(err)
	}
	adapter := opencodeadapter.NewAdapter()
	if _, err := InjectAtPath(path, adapter); err != nil {
		t.Fatal(err)
	}
	first, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Permissions []map[string]any `json:"permissions"`
	}
	if err := json.Unmarshal(first, &doc); err != nil {
		t.Fatal(err)
	}
	var sequence []string
	for _, rule := range doc.Permissions {
		if rule["action"] == "shell" && rule["resource"] == "x" {
			sequence = append(sequence, rule["effect"].(string))
		}
	}
	want := []string{"allow", "deny", "allow"}
	if len(sequence) != len(want) {
		t.Fatalf("user sequence has %d rules, want %d: %v", len(sequence), len(want), sequence)
	}
	for i := range want {
		if sequence[i] != want[i] {
			t.Errorf("user sequence[%d] = %q, want %q: %v", i, sequence[i], want[i], sequence)
		}
	}
	if got := nativeDecision(doc.Permissions, "shell", "x"); got != "allow" {
		t.Errorf("effective decision for 'x' = %q, want allow (final user rule must win)", got)
	}
	if _, err := InjectAtPath(path, adapter); err != nil {
		t.Fatal(err)
	}
	second, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, second) {
		t.Errorf("second write changed the file:\nfirst:  %s\nsecond: %s", first, second)
	}
}

// Native OpenCode documents must refuse duplicate JSON keys before the ordered
// permissions merge collapses them.
func TestOpenCodeNativeOverlayRefusesDuplicateJSONKeys(t *testing.T) {
	for _, tc := range []struct{ name, content string }{
		{"duplicate top-level key", `{"permissions":[],"permissions":[{"action":"shell","resource":"*","effect":"deny"}]}`},
		{"duplicate nested rule key", `{"permissions":[{"action":"shell","action":"read","resource":"*","effect":"deny"}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "opencode.json")
			if err := os.WriteFile(path, []byte(tc.content), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := InjectAtPath(path, opencodeadapter.NewAdapter()); err == nil {
				t.Fatal("native document with duplicate JSON keys was accepted")
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.content {
				t.Fatalf("refused native document was rewritten:\n got: %s\nwant: %s", got, tc.content)
			}
		})
	}
}

// TestOpenCodeNativeOverlayKeepsBroadUserDenyAgainstManagedAsk pins P1 with the
// real managed defaults: a broader user deny must win over a narrower managed
// ask, while unrelated managed rules keep their own decisions.
func TestOpenCodeNativeOverlayKeepsBroadUserDenyAgainstManagedAsk(t *testing.T) {
	raw := []byte(`{"permissions":[{"action":"shell","resource":"git *","effect":"deny"}]}`)
	rules := overlayRules(t, raw)
	for _, command := range []string{"git push origin", "git status"} {
		if got := nativeDecision(rules, "shell", command); got != "deny" {
			t.Errorf("effective decision for %q = %q, want deny (the user's broader rule must govern)", command, got)
		}
	}
	if got := nativeDecision(rules, "shell", "npm publish"); got != "ask" {
		t.Errorf("effective decision for 'npm publish' = %q, want ask (managed ask must survive)", got)
	}
	if got := nativeDecision(rules, "shell", "ls -la"); got != "allow" {
		t.Errorf("effective decision for 'ls -la' = %q, want allow", got)
	}
}

// TestWithoutNativeRulesLooserThanUserDefaultUsesLastRule pins P2: floors come
// from the last applicable user rule, not the maximum strictness seen.
func TestWithoutNativeRulesLooserThanUserDefaultUsesLastRule(t *testing.T) {
	managed := []map[string]any{
		{"action": "shell", "resource": "git push *", "effect": "ask"},
		{"action": "shell", "resource": "*", "effect": "allow"},
		{"action": "shell", "resource": "chmod -R 777 *", "effect": "deny"},
	}
	denyThenAllow := []map[string]any{
		{"action": "shell", "resource": "*", "effect": "deny"},
		{"action": "shell", "resource": "*", "effect": "allow"},
	}
	kept := withoutNativeRulesLooserThanUserDefault(denyThenAllow, managed)
	if len(kept) != len(managed) {
		t.Errorf("last user rule is allow: kept %d rules, want all %d: %v", len(kept), len(managed), kept)
	}
	allowThenDeny := []map[string]any{
		{"action": "shell", "resource": "*", "effect": "allow"},
		{"action": "shell", "resource": "*", "effect": "deny"},
	}
	kept = withoutNativeRulesLooserThanUserDefault(allowThenDeny, managed)
	if len(kept) != 1 || kept[0]["effect"] != "deny" {
		t.Errorf("last user rule is deny: kept %v, want the managed deny only", kept)
	}
	// A global deny before an action-specific allow leaves the shell floor at
	// allow, because the action-specific rule is the last match for shell.
	interleaved := []map[string]any{
		{"action": "*", "resource": "*", "effect": "deny"},
		{"action": "shell", "resource": "*", "effect": "allow"},
	}
	kept = withoutNativeRulesLooserThanUserDefault(interleaved, managed)
	if len(kept) != len(managed) {
		t.Errorf("last applicable shell rule is allow: kept %d rules, want all %d: %v", len(kept), len(managed), kept)
	}
}
