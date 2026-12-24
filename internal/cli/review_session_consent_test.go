package cli

import (
	"bytes"
	"encoding/json"
	"io"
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
		in, _ := json.Marshal(map[string]string{"hook_event_name": event, "session_id": session, "source": source, "prompt": prompt, "cwd": repo})
		if err := runSessionHook(bytes.NewReader(in), io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	relay := func(dir, name, agent string) []string {
		return boundNegotiatedStartArgs(t, []string{"start", "--contract", ReviewIntegrationContractV2, "--agent", agent, "--cwd", dir, "--lineage", "review-session-" + name, "--consent", "relay"})
	}
	ask := func(dir, name, agent string) {
		t.Helper()
		q := decodeConsentQuestion(t, runConsentRelayStart(t, relay(dir, name, agent)).Bytes())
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
	hook("SessionEnd", "", "")
	hook("SessionStart", "resume", "")
	hook("UserPromptSubmit", "", allow)
	ask(repo, "before", "codex")
	path, _ := sessionConsentPath(session)
	// Losing access must neither authorize START nor issue an untracked question.
	asked := path + ".asked"
	if err := os.Rename(asked, asked+".offline"); err != nil {
		t.Fatal(err)
	}
	for attempt := range 2 {
		if attempt == 1 {
			hook("SessionStart", "resume", "")
			hook("UserPromptSubmit", "", allow)
		}
		var failure bytes.Buffer
		if err := RunReview(relay(repo, "before", "codex"), &failure); err == nil || bytes.Contains(failure.Bytes(), []byte(reviewConsentActionRequired)) {
			t.Fatalf("unavailable question history must stop START: %v %s", err, failure.String())
		}
	}
	if err := os.Rename(asked+".offline", asked); err != nil {
		t.Fatal(err)
	}
	ask(repo, "before", "codex")
	decline := boundNegotiatedStartArgs(t, []string{"start", "--contract", ReviewIntegrationContractV2, "--agent", "codex", "--cwd", repo, "--lineage", "review-session-decline", "--consent", "declined"})
	var declined ReviewFacadeStartResult
	decodeStrictReviewJSON(t, runConsentRelayStart(t, decline).Bytes(), &declined)
	if declined.Action != "declined" || declined.LineageID != "" {
		t.Fatalf("explicit decline lost: %+v", declined)
	}
	for _, name := range []string{"one", "two"} {
		writeReviewStartCandidate(t, repo, "scripts/"+name+".sh", "echo "+name+"\n", 0o644)
		s := decodeNegotiatedReviewStart(t, runConsentRelayStart(t, relay(repo, name, "codex")).Bytes())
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
	// Simulate a slow grant writer completing after revocation or shutdown.
	finishLate := func(event, source, prompt string) {
		t.Helper()
		stale, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		hook(event, source, prompt)
		if err := os.WriteFile(path, stale, 0600); err != nil {
			t.Fatal(err)
		}
	}
	finishLate("UserPromptSubmit", "", "Ask before RDD reviews")
	ask(repo, "revoked", "codex")
	hook("UserPromptSubmit", "", allow)
	finishLate("SessionStart", "resume", "")
	ask(repo, "resumed", "codex")
	hook("UserPromptSubmit", "", allow)
	// Hold the generation open exactly as a concurrent grant reader can.
	reader, err := os.Open(path + ".active")
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	finishLate("SessionEnd", "", "")
	reader.Close()
	ask(repo, "ended", "codex")
	hook("SessionStart", "startup", "")
	hook("UserPromptSubmit", "", allow)
	args := relay(repo, "off", "codex")
	var result bytes.Buffer
	if err := RunReviewMode([]string{"disable", "--cwd", repo, "--json"}, &result); err != nil {
		t.Fatal(err)
	}
	result.Reset()
	if err := RunReview(args, &result); err == nil || bytes.Contains(result.Bytes(), []byte(reviewConsentActionRequired)) {
		t.Fatalf("disabled RDD must refuse before consent: %v %s", err, result.String())
	}
}
