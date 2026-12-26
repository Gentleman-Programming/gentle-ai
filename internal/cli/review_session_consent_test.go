package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/reviewtransaction"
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
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	hook := func(event, source, prompt string) string {
		t.Helper()
		var out bytes.Buffer
		in, _ := json.Marshal(map[string]string{"hook_event_name": event, "session_id": session, "source": source, "prompt": prompt, "cwd": repo})
		check(runSessionHook(bytes.NewReader(in), &out))
		return out.String()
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
	ask(repo, "before", "codex")
	hook("SessionStart", "startup", "")
	hook("UserPromptSubmit", "", "Explain: Allow RDD reviews for this session")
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
	asked := filepath.Join(filepath.Dir(path), sessionScope(session, repo), ".asked")
	check(os.Rename(asked, asked+".offline"))
	for attempt := range 2 {
		if attempt == 1 {
			// Upgraded worktrees have a directory but no .known marker.
			check(os.Remove(filepath.Dir(asked) + ".known"))
			hook("SessionStart", "resume", "")
			if msg := hook("UserPromptSubmit", "", allow); !strings.Contains(msg, "history") {
				t.Errorf("missing recovery prerequisite: %s", msg)
			}
		}
		var failure bytes.Buffer
		if err := RunReview(relay(repo, "before", "codex"), &failure); err == nil || bytes.Contains(failure.Bytes(), []byte(reviewConsentActionRequired)) {
			t.Fatalf("unavailable question history must stop START: %v %s", err, failure.String())
		}
		if _, err := os.Lstat(asked); !os.IsNotExist(err) {
			t.Fatalf("missing ledger recreated on attempt %d: %v", attempt, err)
		}
	}
	trigger := readSessionValue(path + ".active")
	// An existing worktree-only grant must not silently become session-wide.
	lease, err := reviewtransaction.OpenRepositoryIdentityLease(t.Context(), repo)
	check(err)
	identity, err := sessionWorktree(repo, lease.Identity().RepositoryRef)
	check(err)
	check(os.WriteFile(path, []byte(sessionScope(trigger, identity)), 0600))
	second := initReviewCLIRepo(t)
	writeReviewStartCandidate(t, second, "scripts/next.sh", "echo next\n", 0o644)
	ask(second, "repo", "codex")
	check(os.Rename(asked+".offline", asked))
	ask(repo, "before", "codex")
	dir := filepath.Dir(asked)
	check(os.Rename(dir, dir+".offline"))
	var missing bytes.Buffer
	if err := RunReview(relay(repo, "before", "codex"), &missing); err == nil || bytes.Contains(missing.Bytes(), []byte(reviewConsentActionRequired)) {
		t.Fatal("lost worktree history must not be treated as first use")
	}
	check(os.Rename(dir+".offline", dir))
	check(os.Rename(repo, repo+".old"))
	check(os.Rename(second, repo))
	ask(repo, "replaced", "codex")
	check(os.Rename(repo, second))
	check(os.Rename(repo+".old", repo))
	writeReviewStartCandidate(t, repo, "scripts/control-identity.sh", "echo control\n", 0o644)
	control := filepath.Join(repo, ".git")
	saved := filepath.Join(t.TempDir(), "original")
	check(os.Rename(control, saved))
	check(os.CopyFS(control, os.DirFS(saved)))
	ask(repo, "control-replaced-identical", "codex")
	check(os.Rename(control, saved+".copy"))
	check(os.Rename(saved, control))
	writeReviewStartCandidate(t, repo, "scripts/child.sh", "echo child\n", 0o644)
	t.Setenv("CODEX_THREAD_ID", other)
	ask(repo, "child-pending", "codex")
	t.Setenv("CODEX_THREAD_ID", session)
	ask(repo, "child-pending", "codex")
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
	// Simulate a slow grant writer completing after revocation or shutdown.
	finishLate := func(event, source, prompt string) {
		t.Helper()
		stale, err := os.ReadFile(path)
		check(err)
		hook(event, source, prompt)
		writeReviewStartCandidate(t, repo, "scripts/"+event+".sh", "echo fresh\n", 0o644)
		check(os.WriteFile(path, stale, 0600))
	}
	finishLate("UserPromptSubmit", "", "Ask before RDD reviews")
	ask(repo, "revoked", "codex")
	hook("UserPromptSubmit", "", allow)
	finishLate("SessionStart", "resume", "")
	ask(repo, "resumed", "codex")
	hook("UserPromptSubmit", "", allow)
	// Hold the generation open exactly as a concurrent grant reader can.
	reader, err := os.Open(path + ".active")
	check(err)
	defer reader.Close()
	finishLate("SessionEnd", "", "")
	reader.Close()
	ask(repo, "ended", "codex")
	// Upgrade from the session-wide ledger with an unanswered question.
	check(os.Rename(asked, path+".asked"))
	check(os.Remove(filepath.Dir(asked)))
	hook("SessionStart", "resume", "")
	hook("UserPromptSubmit", "", allow)
	ask(repo, "ended", "codex")
	args := relay(repo, "off", "codex")
	var result bytes.Buffer
	check(RunReviewMode([]string{"disable", "--cwd", repo, "--json"}, &result))
	result.Reset()
	if err := RunReview(args, &result); err == nil || bytes.Contains(result.Bytes(), []byte(reviewConsentActionRequired)) {
		t.Fatalf("disabled RDD must refuse before consent: %v %s", err, result.String())
	}
}

func TestCodexSessionConsentAcrossRepositories(t *testing.T) {
	home := reviewEnabledHome(t)
	t.Setenv("GENTLE_AI_HOME", filepath.Join(home, ".gentle-ai"))
	stubReviewConsole(t, false, "")
	const id = "01946670-04b7-7c6b-a14f-123456789abc"
	t.Setenv("CODEX_SESSION_ID", id)
	t.Setenv("CODEX_THREAD_ID", id)
	outside := t.TempDir()
	hook := func(event, prompt string) string {
		t.Helper()
		var out bytes.Buffer
		in, err := json.Marshal(map[string]string{"hook_event_name": event, "session_id": id, "source": "startup", "cwd": outside, "prompt": prompt})
		if err != nil {
			t.Fatal(err)
		}
		if err := runSessionHook(bytes.NewReader(in), &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	hook("SessionStart", "")
	if msg := hook("UserPromptSubmit", "Allow RDD reviews for this session"); !strings.Contains(msg, "all repositories") {
		t.Fatalf("scope not disclosed: %s", msg)
	}
	for _, name := range []string{"first", "second"} {
		repo := initReviewCLIRepo(t)
		writeReviewStartCandidate(t, repo, "scripts/test.sh", "echo test\n", 0o644)
		args := boundNegotiatedStartArgs(t, []string{"start", "--contract", ReviewIntegrationContractV2, "--agent", "codex", "--cwd", repo, "--lineage", "review-session-" + name, "--consent", "relay"})
		got := decodeNegotiatedReviewStart(t, runConsentRelayStart(t, args).Bytes())
		if got.Action != "created" || got.LineageID != "review-session-"+name || len(got.SelectedLenses) != 4 {
			t.Fatalf("missing independent review for %s: %#v", name, got)
		}
	}
}

func TestCodexSessionGrantRespectsReviewPolicy(t *testing.T) {
	home := reviewEnabledHome(t)
	t.Setenv("GENTLE_AI_HOME", filepath.Join(home, ".gentle-ai"))
	stubReviewConsole(t, false, "")
	const id = "policy-root-session"
	t.Setenv("CODEX_SESSION_ID", id)
	t.Setenv("CODEX_THREAD_ID", id)
	hook := func(event, prompt string) {
		t.Helper()
		payload, err := json.Marshal(map[string]string{"hook_event_name": event, "session_id": id, "source": "startup", "prompt": prompt})
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := runSessionHook(bytes.NewReader(payload), &out); err != nil {
			t.Fatal(err)
		}
	}
	hook("SessionStart", "")
	hook("UserPromptSubmit", allowSessionPrompt)
	path, err := sessionConsentPath(id)
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"declined", "clone-off", "global-off"} {
		t.Run(mode, func(t *testing.T) {
			repo := initReviewCLIRepo(t)
			writeReviewStartCandidate(t, repo, "scripts/probe.sh", "echo probe\n", 0o644)
			consent := "relay"
			if mode == "declined" {
				consent = "declined"
			}
			args := boundNegotiatedStartArgs(t, []string{"start", "--contract", ReviewIntegrationContractV2, "--agent", "codex", "--cwd", repo, "--lineage", "review-policy-" + mode, "--consent", consent})
			var out bytes.Buffer
			if mode != "declined" {
				scope := "clone"
				if mode == "global-off" {
					scope = "global"
				}
				if err := RunReviewMode([]string{"disable", "--scope", scope, "--cwd", repo, "--json"}, &out); err != nil {
					t.Fatal(err)
				}
				out.Reset()
				if err := RunReview(args, &out); err == nil || bytes.Contains(out.Bytes(), []byte(reviewConsentActionRequired)) {
					t.Fatalf("OFF did not refuse before consent: %v %s", err, out.String())
				}
			} else {
				if err := RunReview(args, &out); err != nil {
					t.Fatal(err)
				}
				var got ReviewFacadeStartResult
				decodeStrictReviewJSON(t, out.Bytes(), &got)
				if got.Action != "declined" || got.LineageID != "" || len(got.SelectedLenses) != 0 {
					t.Fatalf("explicit decline ignored under wide grant: %+v", got)
				}
			}
			after, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(before, after) {
				t.Fatal("decline or mode refusal mutated session grant")
			}
		})
	}
}
