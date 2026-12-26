package cli

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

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
