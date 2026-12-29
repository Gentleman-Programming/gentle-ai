package engram

import (
	"strings"
	"testing"
)

// The save cadence in the full protocol must agree with the gentle-engram Pi
// plugin protocol (engram #2348): a request with several fixes is saved once,
// when the request is done, instead of an immediate save after every trigger.
func TestProtocolFullUsesPerRequestSaveCadence(t *testing.T) {
	got := protocolFull()

	for _, want := range []string{
		"Call `mem_save` without being asked when one of these leaves verified, durable knowledge costly to reconstruct; group related conclusions, not every event:",
		"A request with several fixes is saved once, when the request is done, unless one fix has a non-obvious root cause worth its own entry. The save may share a turn with other tool calls; it does not need a turn of its own.",
		`If yes, call mem_save before your final answer."`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("protocolFull() missing cadence text %q", want)
		}
	}

	for _, stale := range []string{
		"Call `mem_save` IMMEDIATELY",
		"Call `mem_save` WITHOUT BEING ASKED after any of these:",
		"call mem_save NOW",
	} {
		if strings.Contains(got, stale) {
			t.Errorf("protocolFull() still carries per-trigger immediate-save text %q", stale)
		}
	}
}

// Both protocol variants must ask for what the Engram server itself asks for:
// durable knowledge instead of every event, and a session summary at an
// explicit closure instead of at every completed task (#6437).
func TestProtocolAgreesWithTheEngramServerPolicy(t *testing.T) {
	for name, got := range map[string]string{"full": protocolFull(), "slim": protocolSlim()} {
		flat := strings.Join(strings.Fields(got), " ")
		for _, want := range []string{
			"verified, durable knowledge",
			"costly to reconstruct",
			"group related conclusions, not every event",
			"significant explicit closure or handoff",
			"does not require it",
			"capture_prompt: false",
		} {
			if !strings.Contains(flat, want) {
				t.Errorf("%s protocol is missing %q", name, want)
			}
		}
		for _, stale := range []string{
			"PROACTIVELY after any decision", `Before saying "done"`, "Before ending a session or saying", "This is NOT optional",
		} {
			if strings.Contains(flat, stale) {
				t.Errorf("%s protocol still says %q", name, stale)
			}
		}
	}
}

// The cadence change must not drop the rules around it.
func TestProtocolFullKeepsRulesAroundSaveCadence(t *testing.T) {
	got := protocolFull()

	for _, want := range []string{
		"### PROACTIVE SAVE TRIGGERS (mandatory — do NOT wait for user to ask)",
		"- Bug fix completed (include root cause)",
		"Self-check after EVERY task",
		"### DELIVERY GUARANTEE — saving is not replying",
		"- **title**:",
		"- **type**:",
		"- **scope**:",
		"- **topic_key**",
		"- **content**",
		"### SESSION CLOSE PROTOCOL (mandatory)",
		"### AFTER COMPACTION",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("protocolFull() lost kept rule %q", want)
		}
	}
}
