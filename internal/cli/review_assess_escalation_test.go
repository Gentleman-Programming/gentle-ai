package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/reviewtransaction"
)

// gentle-shell#1494: the agent that made a change may raise its assess risk to
// high by citing one item of the shared high-risk list. It can never lower a
// tier; lowering stays deterministic.

func runEscalatedAssess(t *testing.T, repo string, extra ...string) (ReviewAssessmentResult, string, error) {
	t.Helper()
	var output bytes.Buffer
	args := append([]string{"assess", "--cwd", repo, "--json"}, extra...)
	err := RunReview(args, &output)
	var result ReviewAssessmentResult
	if decodeErr := json.Unmarshal(output.Bytes(), &result); decodeErr != nil && err == nil {
		t.Fatalf("decode review assess envelope: %v\n%s", decodeErr, output.String())
	}
	return result, output.String(), err
}

// #6401: replay the provider's STATUS and START, never reconstruct the
// escalation at either hop. A successful low-risk approval is a failure here.
func TestReviewAssessEscalationSurvivesPreflight(t *testing.T) {
	const reason = "Changes deployment and migration instructions"
	for _, tc := range []struct {
		name       string
		withLenses bool
		committed  bool
	}{
		{name: "README"},
		{name: "README with lenses", withLenses: true},
		{name: "medium committed range", committed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reviewEnabledHome(t)
			repo := initReviewCLIRepo(t)
			var base string
			args := []string{"--agent", "codex"}
			if tc.committed {
				base = strings.TrimSpace(runReviewCLIGit(t, repo, "rev-parse", "HEAD"))
				writeReviewStartCandidate(t, repo, "tracked.txt", "candidate\n", 0o644)
				runReviewCLIGit(t, repo, "commit", "-qam", "change tracked text")
				args = append(args, "--base-ref", base, "--committed-only")
			} else {
				writeReviewStartCandidate(t, repo, "README.md", "# Setup\n", 0o644)
				runReviewCLIGit(t, repo, "commit", "-qm", "setup")
				writeReviewStartCandidate(t, repo, "README.md", "# Setup\nBefore deployment, back up the database and run the migration.\n", 0o644)
			}
			plain, raw, err := runEscalatedAssess(t, repo, args...)
			want := "passive"
			if tc.committed {
				want = "medium"
			}
			if err != nil || plain.Risk != want || plain.ReviewDue || plain.NextTransition != nil {
				t.Fatalf("plain ASSESS, want %s without review: %v\n%s", want, err, raw)
			}
			assessed, raw, err := runEscalatedAssess(t, repo, append(args, "--escalate-item", "5", "--escalate-reason", reason)...)
			if err != nil || assessed.Risk != "high" || !assessed.ReviewDue || assessed.NextTransition == nil {
				t.Fatalf("escalated ASSESS: %v\n%s", err, raw)
			}
			statusArgs := []string{"status"}
			for _, arg := range assessed.NextTransition.Arguments {
				statusArgs = append(statusArgs, arg.Token)
			}
			if tc.withLenses {
				statusArgs = append(statusArgs, "--lenses", "risk,readability", "--lenses-reason", "Migration steps and operator instructions")
			}
			var output bytes.Buffer
			if err := RunReview(statusArgs, &output); err != nil {
				t.Fatalf("STATUS: %v\n%s", err, output.String())
			}
			var status ReviewTargetStatusResult
			decodeStrictReviewJSON(t, output.Bytes(), &status)
			startPreflightTransitionNames(t, status)
			response := runConsentRelayStart(t, startPreflightTokens(status))
			var question ReviewIntegrationConsentResult
			if err := json.Unmarshal(response.Bytes(), &question); err != nil || question.Action != "consent_required" || question.RiskLevel != "high" {
				t.Fatalf("START, want high consent_required: %v\n%s", err, response.String())
			}
			assertReviewAssessNextTransition(t, assessed.NextTransition, repo, "codex", base,
				ReviewTransitionArgument{Name: "escalate-item", Value: "5"},
				ReviewTransitionArgument{Name: "escalate-reason", Value: reason})
			if tc.committed {
				if len(question.Choices) == 0 || question.Choices[0].Answer != "granted" {
					t.Fatalf("missing test grant: %s", response.String())
				}
				granted := runConsentRelayStart(t, invocationArgs(t, question.Choices[0].Invocation))
				started := decodeNegotiatedReviewStart(t, granted.Bytes())
				state := loadRequestContextRecord(t, repo, started.LineageID).State
				want := reviewtransaction.CompactAgentEscalation{Item: 5, Reason: reason}
				if started.RiskLevel != "high" || state.AgentEscalation == nil || *state.AgentEscalation != want {
					t.Fatalf("granted START risk = %s, frozen escalation = %#v", started.RiskLevel, state.AgentEscalation)
				}
			}
		})
	}
}

func TestReviewAssessAgentEscalationRaisesMediumToHigh(t *testing.T) {
	repo := initReviewCLIRepo(t)
	writeReviewStartCandidate(t, repo, "notes/scratch.txt", "some plain scratch content\n", 0o644)

	result, raw, err := runEscalatedAssess(t, repo, "--escalate-item", "2", "--escalate-reason", "weakens the permission check in utils.ts")
	if err != nil {
		t.Fatalf("review assess --escalate-item: %v\n%s", err, raw)
	}
	if result.Risk != "high" || !result.ReviewDue || result.ReviewDueReason != "high_risk" || result.NextTransition == nil {
		t.Fatalf("escalated medium candidate = %#v, want high, review due, with a next_transition", result)
	}
	last := result.Reasons[len(result.Reasons)-1]
	if last.Code != "agent_escalation" || !strings.Contains(last.Detail, "item 2 (security)") || !strings.Contains(last.Detail, "weakens the permission check in utils.ts") {
		t.Fatalf("escalation reason = %#v, want agent_escalation naming item 2 (security) and the reason", last)
	}
}

func TestReviewAssessAgentEscalationRaisesPassiveToHigh(t *testing.T) {
	repo := initReviewCLIRepo(t)
	writeReviewStartCandidate(t, repo, "docs/guide.md", "ordinary documentation prose.\n", 0o644)

	result, raw, err := runEscalatedAssess(t, repo, "--escalate-item", "3", "--escalate-reason", "documents a published flag")
	if err != nil {
		t.Fatalf("review assess: %v\n%s", err, raw)
	}
	if result.Risk != "high" {
		t.Fatalf("escalated passive candidate risk = %q, want high", result.Risk)
	}
}

func TestReviewAssessWithoutEscalationKeepsNativeTier(t *testing.T) {
	repo := initReviewCLIRepo(t)
	writeReviewStartCandidate(t, repo, "notes/scratch.txt", "some plain scratch content\n", 0o644)

	result, raw, err := runEscalatedAssess(t, repo)
	if err != nil {
		t.Fatalf("review assess: %v\n%s", err, raw)
	}
	if result.Risk != "medium" {
		t.Fatalf("unescalated candidate risk = %q, want medium", result.Risk)
	}
	for _, reason := range result.Reasons {
		if reason.Code == "agent_escalation" {
			t.Fatalf("unescalated candidate carries an escalation reason: %#v", result.Reasons)
		}
	}
}

func TestReviewAssessRejectsMalformedEscalation(t *testing.T) {
	repo := initReviewCLIRepo(t)
	writeReviewStartCandidate(t, repo, "notes/scratch.txt", "some plain scratch content\n", 0o644)

	for name, extra := range map[string][]string{
		"item without reason": {"--escalate-item", "2"},
		"reason without item": {"--escalate-reason", "x"},
		"item zero":           {"--escalate-item", "0", "--escalate-reason", "x"},
		"item seven":          {"--escalate-item", "7", "--escalate-reason", "x"},
		"item not a number":   {"--escalate-item", "two", "--escalate-reason", "x"},
		"blank reason":        {"--escalate-item", "2", "--escalate-reason", "   "},
		"oversized reason":    {"--escalate-item", "2", "--escalate-reason", strings.Repeat("x", 501)},
	} {
		t.Run(name, func(t *testing.T) {
			_, raw, err := runEscalatedAssess(t, repo, extra...)
			if err == nil || !strings.Contains(err.Error(), "escalate") {
				t.Fatalf("malformed escalation %v error = %v, want an escalate error\n%s", extra, err, raw)
			}
		})
	}
}
