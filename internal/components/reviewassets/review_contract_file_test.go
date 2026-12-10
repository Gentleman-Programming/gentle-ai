package reviewassets_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/agents"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/reviewassets"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

func claudeAdapter(t *testing.T) agents.Adapter {
	t.Helper()
	adapter, err := agents.NewAdapter(model.AgentClaudeCode)
	if err != nil {
		t.Fatal(err)
	}
	return adapter
}

func TestInstallReviewExecutionContractWritesClaudeContractFile(t *testing.T) {
	home := t.TempDir()
	adapter := claudeAdapter(t)

	result, err := reviewassets.InstallReviewExecutionContract(home, adapter)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, ".claude", "skills", "_shared", "review-execution-contract.md")
	if got := reviewassets.ReviewExecutionContractPath(home, adapter); got != path {
		t.Fatalf("ReviewExecutionContractPath = %q, want %q", got, path)
	}
	want, err := reviewassets.ReviewExecutionContractFor(model.AgentClaudeCode)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("contract file not installed: %v", err)
	}
	if string(got) != want {
		t.Error("installed contract differs from ReviewExecutionContractFor(claude-code)")
	}
	if !result.Changed || len(result.Files) != 1 || result.Files[0] != path {
		t.Errorf("result = %+v, want one changed file %s", result, path)
	}
}

func TestInstallReviewExecutionContractRefreshesStaleFileAndIsIdempotent(t *testing.T) {
	home := t.TempDir()
	adapter := claudeAdapter(t)
	path := reviewassets.ReviewExecutionContractPath(home, adapter)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("stale contract from an older release"), 0o644); err != nil {
		t.Fatal(err)
	}

	result, err := reviewassets.InstallReviewExecutionContract(home, adapter)
	if err != nil || !result.Changed {
		t.Fatalf("stale refresh = %+v, %v; want changed", result, err)
	}
	want, _ := reviewassets.ReviewExecutionContractFor(model.AgentClaudeCode)
	if got, _ := os.ReadFile(path); string(got) != want {
		t.Error("stale contract file was not refreshed")
	}

	result, err = reviewassets.InstallReviewExecutionContract(home, adapter)
	if err != nil || result.Changed || len(result.Files) != 0 {
		t.Errorf("second install = %+v, %v; want unchanged", result, err)
	}
}

func TestInstallReviewExecutionContractRefusesNonRegularTarget(t *testing.T) {
	home := t.TempDir()
	adapter := claudeAdapter(t)
	path := reviewassets.ReviewExecutionContractPath(home, adapter)
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := reviewassets.InstallReviewExecutionContract(home, adapter); err == nil {
		t.Fatal("installing over a directory succeeded")
	}
}

func TestRemoveReviewExecutionContractDeletesOnlyTheManagedFile(t *testing.T) {
	home := t.TempDir()
	adapter := claudeAdapter(t)
	if _, err := reviewassets.InstallReviewExecutionContract(home, adapter); err != nil {
		t.Fatal(err)
	}
	note := filepath.Join(filepath.Dir(reviewassets.ReviewExecutionContractPath(home, adapter)), "user-note.md")
	if err := os.WriteFile(note, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}

	removed, err := reviewassets.RemoveReviewExecutionContract(home, adapter)
	if err != nil || !removed {
		t.Fatalf("RemoveReviewExecutionContract = %v, %v; want removed", removed, err)
	}
	if _, err := os.Stat(reviewassets.ReviewExecutionContractPath(home, adapter)); !os.IsNotExist(err) {
		t.Errorf("contract file still present: %v", err)
	}
	if _, err := os.Stat(note); err != nil {
		t.Errorf("user note was removed: %v", err)
	}
	if removed, err := reviewassets.RemoveReviewExecutionContract(home, adapter); err != nil || removed {
		t.Errorf("second remove = %v, %v; want a quiet no-op", removed, err)
	}
}

func TestReviewExecutionContractFileIsClaudeOnly(t *testing.T) {
	home := t.TempDir()
	for _, agent := range []model.AgentID{model.AgentOpenCode, model.AgentCodex, model.AgentKilocode} {
		adapter, err := agents.NewAdapter(agent)
		if err != nil {
			t.Fatal(err)
		}
		if path := reviewassets.ReviewExecutionContractPath(home, adapter); path != "" {
			t.Errorf("%s has a contract file path %q, want none", agent, path)
		}
		result, err := reviewassets.InstallReviewExecutionContract(home, adapter)
		if err != nil || result.Changed || len(result.Files) != 0 {
			t.Errorf("%s install = %+v, %v; want a no-op", agent, result, err)
		}
	}
	entries, err := os.ReadDir(home)
	if err != nil || len(entries) != 0 {
		t.Errorf("non-Claude runtimes wrote into home: %v, %v", entries, err)
	}
}

func TestInstallReviewExecutionContractRefusesWhenSharedIsAFile(t *testing.T) {
	home := t.TempDir()
	adapter := claudeAdapter(t)
	path := reviewassets.ReviewExecutionContractPath(home, adapter)
	shared := filepath.Dir(path)
	if err := os.MkdirAll(filepath.Dir(shared), 0o755); err != nil {
		t.Fatal(err)
	}
	blocker := []byte("not a directory")
	if err := os.WriteFile(shared, blocker, 0o644); err != nil {
		t.Fatal(err)
	}

	result, err := reviewassets.InstallReviewExecutionContract(home, adapter)
	if err == nil {
		t.Fatal("install succeeded although _shared is a regular file")
	}
	if result.Changed || len(result.Files) != 0 {
		t.Errorf("result = %+v, want nothing changed", result)
	}
	if _, statErr := os.Lstat(path); statErr == nil {
		t.Error("a contract file exists beneath a regular file")
	}
	if got, readErr := os.ReadFile(shared); readErr != nil || string(got) != string(blocker) {
		t.Errorf("blocking file changed: %q, %v", got, readErr)
	}
}
