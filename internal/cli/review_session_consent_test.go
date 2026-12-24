package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestCodexSessionReviewConsent(t *testing.T) {
	home := reviewEnabledHome(t)
	t.Setenv("GENTLE_AI_HOME", filepath.Join(home, ".gentle-ai"))
	repo := initReviewCLIRepo(t)
	stubReviewConsole(t, false, "")
	const session = "01946670-04b7-7c6b-a14f-123456789abc"
	const other = "01946670-04b7-7c6b-a14f-123456789abd"
	t.Setenv("CODEX_SESSION_ID", session)
	t.Setenv("CODEX_THREAD_ID", session)
	hook := func(event, source, prompt string) {
		t.Helper()
		f, err := os.CreateTemp(t.TempDir(), "event")
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err = json.NewEncoder(f).Encode(map[string]string{"hook_event_name": event, "session_id": session, "source": source, "prompt": prompt, "cwd": repo}); err != nil {
			t.Fatal(err)
		}
		if _, err = f.Seek(0, 0); err != nil {
			t.Fatal(err)
		}
		old := os.Stdin
		os.Stdin = f
		defer func() { os.Stdin = old }()
		var buf bytes.Buffer
		if err = RunReviewMode([]string{"session-hook"}, &buf); err != nil {
			t.Fatal(err)
		}
	}
	start := func(dir, name, agent string) []byte {
		t.Helper()
		return runConsentRelayStart(t, boundNegotiatedStartArgs(t, []string{"start", "--contract", ReviewIntegrationContractV2, "--agent", agent, "--cwd", dir, "--lineage", "review-session-" + name, "--consent", "relay"})).Bytes()
	}
	ask := func(dir, name, agent string) {
		t.Helper()
		q := decodeConsentQuestion(t, start(dir, name, agent))
		if q.Action != reviewConsentActionRequired || len(q.Choices) != 2 {
			t.Fatalf("wanted a candidate question: %#v", q)
		}
	}
	writeReviewStartCandidate(t, repo, "scripts/first.sh", "echo first\n", 0o644)
	hook("SessionStart", "startup", "")
	hook("UserPromptSubmit", "", "Explain: Allow RDD reviews for this session")
	ask(repo, "before", "codex")
	const allow = "Allow RDD reviews for this session"
	hook("UserPromptSubmit", "", allow)
	// A session grant cannot retroactively answer an outstanding question.
	ask(repo, "before", "codex")
	decline := boundNegotiatedStartArgs(t, []string{"start", "--contract", ReviewIntegrationContractV2, "--agent", "codex", "--cwd", repo, "--lineage", "review-session-decline", "--consent", "declined"})
	var declined ReviewFacadeStartResult
	decodeStrictReviewJSON(t, runConsentRelayStart(t, decline).Bytes(), &declined)
	if declined.Action != "declined" || declined.LineageID != "" {
		t.Fatalf("explicit decline lost: %+v", declined)
	}
	for _, name := range []string{"one", "two"} {
		writeReviewStartCandidate(t, repo, "scripts/"+name+".sh", "echo "+name+"\n", 0o644)
		s := decodeNegotiatedReviewStart(t, start(repo, name, "codex"))
		if s.Action != "created" || s.LineageID != "review-session-"+name || len(s.SelectedLenses) != 4 {
			t.Fatalf("missing independent review: %#v", s)
		}
		hook("SessionStart", "compact", "")
	}
	writeReviewStartCandidate(t, repo, "scripts/next.sh", "echo next\n", 0o644)
	t.Setenv("CODEX_THREAD_ID", other)
	ask(repo, "child", "codex")
	t.Setenv("CODEX_SESSION_ID", other)
	ask(repo, "other", "codex")
	t.Setenv("CODEX_SESSION_ID", "")
	ask(repo, "unknown", "codex")
	t.Setenv("CODEX_THREAD_ID", session)
	t.Setenv("CODEX_SESSION_ID", session)
	ask(repo, "runtime", "claude-code")
	second := initReviewCLIRepo(t)
	writeReviewStartCandidate(t, second, "scripts/next.sh", "echo next\n", 0o644)
	ask(second, "repo", "codex")
	path, err := sessionConsentPath(session)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a slow grant writer completing after revocation or shutdown.
	stale, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	finishLate := func() {
		t.Helper()
		if err := os.WriteFile(path, stale, 0600); err != nil {
			t.Fatal(err)
		}
	}
	hook("UserPromptSubmit", "", "Ask before RDD reviews")
	finishLate()
	ask(repo, "revoked", "codex")
	hook("UserPromptSubmit", "", allow)
	stale, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	hook("SessionStart", "resume", "")
	finishLate()
	ask(repo, "resumed", "codex")
	hook("UserPromptSubmit", "", allow)
	stale, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Hold the generation open exactly as a concurrent grant reader can.
	reader, err := os.Open(path + ".active")
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	hook("SessionEnd", "", "")
	reader.Close()
	finishLate()
	ask(repo, "ended", "codex")
	hook("SessionStart", "startup", "")
	hook("UserPromptSubmit", "", allow)
	args := boundNegotiatedStartArgs(t, []string{"start", "--contract", ReviewIntegrationContractV2, "--agent", "codex", "--cwd", repo, "--lineage", "review-session-off", "--consent", "relay"})
	var result bytes.Buffer
	if err := RunReviewMode([]string{"disable", "--cwd", repo, "--json"}, &result); err != nil {
		t.Fatal(err)
	}
	result.Reset()
	if err := RunReview(args, &result); err == nil || bytes.Contains(result.Bytes(), []byte(reviewConsentActionRequired)) {
		t.Fatalf("disabled RDD must refuse before consent: %v %s", err, result.String())
	}
}
