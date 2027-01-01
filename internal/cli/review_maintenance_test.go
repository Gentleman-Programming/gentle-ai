package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/reviewtransaction"
)

func TestReviewMaintenanceHelpValues(t *testing.T) {
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	incompleteCompactResidueDir(t, repo, "interrupted")
	const usage = "supply each flag once with a non-empty value: gentle-ai review maintenance --cwd ROOT --lineage ID"
	const invalid = "lineage_id must be a canonical lowercase kebab-case identifier of at most 128 bytes"
	for _, tt := range []struct {
		name, want string
		args       []string
	}{
		{"duplicate lineage", usage, []string{"--lineage", "interrupted", "--lineage", "--help"}},
		{"duplicate cwd", usage, []string{"--lineage", "interrupted", "--cwd", "-h"}},
		{"--lineage", usage, []string{"--lineage", "interrupted", "--lineage", "different"}},
		{"--cwd", usage, []string{"--lineage", "interrupted", "--cwd", "different"}},
		{"empty lineage", usage, []string{"--lineage", ""}},
		{"invalid lineage", invalid, []string{"--lineage", "--help"}},
		{"after terminator", usage, []string{"--lineage", "interrupted", "--", "--help"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			before := snapshotShippedReviewStore(t, repo)
			var out bytes.Buffer
			args := append([]string{"maintenance", "--cwd", repo}, tt.args...)
			err := RunReview(args, &out)
			assertShippedReviewStoreUnchanged(t, before, snapshotShippedReviewStore(t, repo))
			if err == nil || err.Error() != tt.want || out.Len() != 0 {
				t.Fatalf("got err=%v stdout=%q; want %q and no output", err, out.String(), tt.want)
			}
		})
	}
	var help bytes.Buffer
	if err := RunReview([]string{"maintenance", "--help"}, &help); err != nil || !bytes.Contains(help.Bytes(), []byte("review maintenance")) {
		t.Fatalf("help: %v %q", err, help.String())
	}
}

func TestReviewMaintenance(t *testing.T) {
	for _, scenario := range []string{"empty", "stray", "replacement", "second", "disabled", "link", "ambiguous lock", "other worktree", "unsearchable",
		"review-state.json", ".atomic-state", "REVIEW-RECEIPT.JSON", "FINALIZE-ATTEMPT-JOURNAL.JSON", ".ATOMIC-tmp", "lock"} {
		t.Run(scenario, func(t *testing.T) {
			reviewEnabledHome(t)
			repo := initReviewCLIRepo(t)
			dir := incompleteCompactResidueDir(t, repo, "interrupted")
			args := []string{"maintenance", "--cwd", repo, "--lineage", "interrupted"}
			run := func() (got reviewtransaction.CompactMaintenanceResult) {
				before := snapshotShippedReviewStore(t, repo)
				var out bytes.Buffer
				err := RunReview(args, &out)
				assertShippedReviewStoreUnchanged(t, before, snapshotShippedReviewStore(t, repo))
				if err != nil {
					t.Fatal(err)
				}
				decodeStrictReviewJSON(t, out.Bytes(), &got)
				if got.Schema != "gentle-ai.review-maintenance/v1" || got.LineageID != "interrupted" {
					t.Fatalf("unexpected result %s", out.String())
				}
				return got
			}
			offer := run()
			if offer.Operation != "review.reclaim" || offer.Binding == "" {
				t.Fatalf("offer: %+v", offer)
			}
			switch scenario {
			case "empty":
				if run() != offer {
					t.Fatal("unstable eligibility")
				}
				return
			case "replacement":
				if err := os.Rename(dir, filepath.Join(filepath.Dir(filepath.Dir(dir)), "previous")); err != nil {
					t.Fatal(err)
				}
				incompleteCompactResidueDir(t, repo, "interrupted")
			case "second":
				incompleteCompactResidueDir(t, repo, "second")
			case "unsearchable":
				if err := os.Chmod(dir, 0o400); err != nil {
					t.Fatal(err)
				}
				defer os.Chmod(dir, 0o700)
				if _, err := os.Lstat(filepath.Join(dir, "review-state.json")); os.IsNotExist(err) {
					t.Skip("directory search permission is not enforced")
				} else if !os.IsPermission(err) {
					t.Fatalf("expected permission denial: %v", err)
				}
			case "disabled":
				disableReviewForClone(t, repo)
			case "link":
				mustWriteFile(t, filepath.Join(dir, "stray"), []byte("partial"))
				if err := os.Link(filepath.Join(dir, "stray"), filepath.Join(dir, "alias")); err != nil {
					t.Fatal(err)
				}
			case "ambiguous lock":
				mustWriteFile(t, filepath.Join(dir, "../LOCK"), []byte("ambiguous"))
			case "other worktree":
				other := filepath.Join(t.TempDir(), "other")
				runReviewCLIGit(t, repo, "worktree", "add", "--detach", other)
				repo = other
				args[2] = other
			default:
				mustWriteFile(t, filepath.Join(dir, scenario), []byte("partial"))
			}
			got := run()
			if scenario == "replacement" || scenario == "other worktree" {
				if got.Operation != "review.reclaim" || got.Binding == "" || got.Binding == offer.Binding {
					t.Fatalf("expected new binding: %+v", got)
				}
			} else if got.Operation != "none" || got.Binding != "" {
				t.Fatalf("offered unsafe maintenance: %+v", got)
			}
		})
	}
}
