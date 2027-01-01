package opencodeagents

import (
	"regexp"
	"strings"
	"testing"
)

// resolve walks the rule list in order and returns the effect of the last
// matching rule, mirroring OpenCode's findLast evaluator. With no match the
// host defaults to ask. An action of "*" matches every action.
func resolve(rules []map[string]any, action, command string) string {
	effect := "ask"
	for _, rule := range rules {
		ruleAction, _ := rule["action"].(string)
		if ruleAction != action && ruleAction != "*" {
			continue
		}
		resource, _ := rule["resource"].(string)
		if matches(resource, command) {
			effect, _ = rule["effect"].(string)
		}
	}
	return effect
}

// matches reproduces the host's fv matcher: separators are normalized, the
// pattern is escaped, "*" becomes ".*", "?" becomes ".", and the result is
// anchored with ^...$. A pattern ending in " .*" makes the trailing wildcard
// optional. The previous test-local emulation only understood a trailing "*".
func matches(resource, command string) bool {
	command = strings.ReplaceAll(command, "\\", "/")
	pattern := regexp.QuoteMeta(resource)
	pattern = strings.ReplaceAll(pattern, `\*`, `.*`)
	pattern = strings.ReplaceAll(pattern, `\?`, `.`)
	if strings.HasSuffix(pattern, ` .*`) {
		pattern = strings.TrimSuffix(pattern, ` .*`) + `( .*)?`
	}
	re, err := regexp.Compile("^" + pattern + "$")
	return err == nil && re.MatchString(command)
}

func TestHostMatcherSemantics(t *testing.T) {
	cases := []struct {
		name, resource, command string
		want                    bool
	}{
		{"exact is anchored", "git push", "git push origin", false},
		{"star spans slashes", "**/.ssh/**", "home/user/.ssh/id_ed25519", true},
		{"question is one char", "?HOME", "$HOME", true},
		{"question is exactly one", "?HOME", "$$HOME", false},
		{"quoted command", "'ssh' *", "'ssh' example.invalid", true},
		{"backslash normalizes", "**/.ssh/**", `home\user\.ssh\id`, true},
		{"trailing wildcard optional", "git push *", "git push", true},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			if got := matches(tt.resource, tt.command); got != tt.want {
				t.Errorf("matches(%q, %q) = %v, want %v", tt.resource, tt.command, got, tt.want)
			}
		})
	}
}

// TestMergeRulesByPrecedencePreservesEffectiveDecisions pins the reviewer
// scenarios: user rules keep their effective decisions under the
// last-matching-rule semantics after the safety overlay is merged, a
// duplicate-triple user sequence never collapses, and repeated merges are
// idempotent.
func TestMergeRulesByPrecedencePreservesEffectiveDecisions(t *testing.T) {
	user := []map[string]any{
		{"action": "shell", "resource": "git push *", "effect": "ask"},
	}
	overlay := []map[string]any{
		{"action": "shell", "resource": "*", "effect": "allow"},
		{"action": "shell", "resource": "chmod -R 777*", "effect": "deny"},
		{"action": "shell", "resource": "git push", "effect": "ask"},
		{"action": "shell", "resource": "git push *", "effect": "ask"},
	}
	merged := MergeRulesByPrecedence(user, overlay)

	if got := resolve(merged, "shell", "git push origin"); got != "ask" {
		t.Fatalf("effective decision for 'git push origin' = %q, want ask (the overlay wildcard allow must not override the user ask)", got)
	}
	if got := resolve(merged, "shell", "chmod -R 777 /"); got != "deny" {
		t.Fatalf("effective decision for 'chmod -R 777 /' = %q, want deny", got)
	}
	if got := resolve(merged, "shell", "ls -la"); got != "allow" {
		t.Fatalf("effective decision for 'ls -la' = %q, want allow", got)
	}

	// A user duplicate-triple sequence keeps its final decision.
	withDupes := []map[string]any{
		{"action": "shell", "resource": "x", "effect": "allow"},
		{"action": "shell", "resource": "x", "effect": "deny"},
		{"action": "shell", "resource": "x", "effect": "allow"},
	}
	merged = MergeRulesByPrecedence(withDupes, nil)
	if got := resolve(merged, "shell", "x"); got != "allow" {
		t.Fatalf("duplicate-triple sequence collapsed: effective = %q, want allow", got)
	}
	if len(merged) != 3 {
		t.Fatalf("existing rules were dropped: %d rules, want 3", len(merged))
	}

	// Repeated merges are idempotent: identical triples are skipped, and the
	// effective decisions do not drift.
	once := MergeRulesByPrecedence(user, overlay)
	twice := MergeRulesByPrecedence(once, overlay)
	if len(twice) != len(once) {
		t.Fatalf("second merge changed the rule count: %d -> %d", len(once), len(twice))
	}
	for i := range once {
		if resolve(twice, "shell", "git push origin") != resolve(once, "shell", "git push origin") {
			t.Fatalf("second merge drifted at rule %d", i)
		}
	}
}

// TestNativeRulesCatchAllBeforeQuotedDenies pins S1: quoted remote-command
// denies sort before "*" in plain byte order, which would leave the catch-all
// allow as the last match and defeat those denies.
func TestNativeRulesCatchAllBeforeQuotedDenies(t *testing.T) {
	rules := NativeRules(map[string]any{
		"bash": map[string]any{
			"*":       "allow",
			"'ssh' *": "deny",
			`"ssh" *`: "deny",
		},
	})
	if len(rules) == 0 || rules[0]["resource"] != "*" {
		t.Fatalf("catch-all must be emitted first: %v", rules)
	}
	for _, command := range []string{"'ssh' example.invalid", `"ssh" example.invalid`} {
		if got := resolve(rules, "shell", command); got != "deny" {
			t.Errorf("effective decision for %q = %q, want deny (quoted deny must follow the catch-all)", command, got)
		}
	}
}

// TestMergeRulesByPrecedenceCatchAllBeforeQuotedDenies pins S1 at the merge
// comparator: an incoming catch-all must stay ahead of incoming quoted denies
// so the deny remains the last match.
func TestMergeRulesByPrecedenceCatchAllBeforeQuotedDenies(t *testing.T) {
	incoming := []map[string]any{
		{"action": "shell", "resource": "*", "effect": "allow"},
		{"action": "shell", "resource": "'ssh' *", "effect": "deny"},
	}
	merged := MergeRulesByPrecedence(nil, incoming)
	if len(merged) == 0 || merged[0]["resource"] != "*" {
		t.Fatalf("catch-all must be placed first: %v", merged)
	}
	if got := resolve(merged, "shell", "'ssh' example.invalid"); got != "deny" {
		t.Errorf("effective decision for quoted ssh = %q, want deny", got)
	}
}

// TestMergeRulesByPrecedenceStricterUserRuleBeatsNarrowerManaged pins P1: a
// broadly scoped user deny must be placed after narrower managed asks, so the
// user's denial wins wherever both patterns match.
func TestMergeRulesByPrecedenceStricterUserRuleBeatsNarrowerManaged(t *testing.T) {
	cases := []struct {
		name, resource, managed, command string
	}{
		{"git broad deny", "git *", "git push *", "git push origin"},
		{"rm broad deny", "rm -rf *", "rm -rf -r *", "rm -rf -r /"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			user := []map[string]any{{"action": "shell", "resource": tt.resource, "effect": "deny"}}
			incoming := []map[string]any{
				{"action": "shell", "resource": "*", "effect": "allow"},
				{"action": "shell", "resource": tt.managed, "effect": "ask"},
				{"action": "shell", "resource": "unrelated *", "effect": "ask"},
			}
			merged := MergeRulesByPrecedence(user, incoming)
			if got := resolve(merged, "shell", tt.command); got != "deny" {
				t.Errorf("effective decision for %q = %q, want deny", tt.command, got)
			}
			if got := resolve(merged, "shell", "unrelated cmd"); got != "ask" {
				t.Errorf("effective decision for 'unrelated cmd' = %q, want ask", got)
			}
		})
	}
}
