package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestReviewMaintenance(t *testing.T) {
	for _, scenario := range []string{"empty", "stray", "replacement", "second", "disabled", "link", "ambiguous lock", "other worktree",
		"review-state.json", ".atomic-state", "REVIEW-RECEIPT.JSON", "FINALIZE-ATTEMPT-JOURNAL.JSON", ".ATOMIC-tmp", "lock",
		"--lineage", "--cwd", "empty lineage"} {
		t.Run(scenario, func(t *testing.T) {
			reviewEnabledHome(t)
			repo := initReviewCLIRepo(t)
			dir := incompleteCompactResidueDir(t, repo, "interrupted")
			type result struct {
				Schema, Operation, Binding string
				LineageID                  string `json:"lineage_id"`
			}
			args := []string{"maintenance", "--cwd", repo, "--lineage", "interrupted"}
			run := func() result {
				before := snapshotShippedReviewStore(t, repo)
				var out bytes.Buffer
				err := RunReview(args, &out)
				assertShippedReviewStoreUnchanged(t, before, snapshotShippedReviewStore(t, repo))
				if err != nil {
					t.Fatal(err)
				}
				var got result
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
			case "--lineage", "--cwd", "empty lineage":
				if scenario == "empty lineage" {
					args[4] = ""
				} else {
					args = append(args, scenario, "different")
				}
				before := snapshotShippedReviewStore(t, repo)
				var out bytes.Buffer
				if err := RunReview(args, &out); err == nil || err.Error() != "supply each flag once with a non-empty value: gentle-ai review maintenance --cwd ROOT --lineage ID" || out.Len() != 0 {
					t.Fatalf("invalid %s: %v, %s", scenario, err, out.String())
				}
				assertShippedReviewStoreUnchanged(t, before, snapshotShippedReviewStore(t, repo))
				return
			case "second":
				incompleteCompactResidueDir(t, repo, "second")
			case "disabled":
				if err := RunReviewMode([]string{"disable", "--cwd", repo, "--scope", "clone", "--json"}, &bytes.Buffer{}); err != nil {
					t.Fatal(err)
				}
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
