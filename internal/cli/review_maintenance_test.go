package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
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
		"review-state.json", ".atomic-state", "REVIEW-RECEIPT.JSON", "FINALIZE-ATTEMPT-JOURNAL.JSON", ".ATOMIC-tmp", "lock",
		"--binding", "empty binding"} {
		t.Run(scenario, func(t *testing.T) {
			reviewEnabledHome(t)
			repo := initReviewCLIRepo(t)
			dir := incompleteCompactResidueDir(t, repo, "interrupted")
			quarantine := filepath.Join(filepath.Dir(filepath.Dir(dir)), "quarantine")
			args := []string{"maintenance", "--cwd", repo, "--lineage", "interrupted"}
			run := func(extra ...string) (got reviewtransaction.CompactMaintenanceResult) {
				before := snapshotShippedReviewStore(t, repo)
				var out bytes.Buffer
				err := RunReview(append(args, extra...), &out)
				if len(extra) == 0 || scenario != "empty" {
					assertShippedReviewStoreUnchanged(t, before, snapshotShippedReviewStore(t, repo))
				}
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
			if offer.Operation != "review.reclaim" || offer.Binding == "" || offer.Record != nil {
				t.Fatalf("offer: %+v", offer)
			}
			switch scenario {
			case "empty":
				if run() != offer {
					t.Fatal("unstable eligibility")
				}
				before, statErr := os.Stat(dir)
				got := run("--binding", offer.Binding)
				r := got.Record
				if got.Operation != offer.Operation || got.Binding != offer.Binding || r == nil || r.Status != "committed" || r.Actor != "gentle-ai" || r.Reason != "incomplete compact store maintenance" || r.LineageID != got.LineageID {
					t.Fatalf("execution: %+v, record: %+v", got, r)
				}
				data := readReviewOperationFile(t, filepath.Join(r.QuarantinePath, "logical-committed.json"))
				var audit reviewtransaction.CompactReclaimRecord
				decodeStrictReviewJSON(t, data, &audit)
				items, err := os.ReadDir(dir)
				if err != nil || len(items) != 0 || !reflect.DeepEqual(audit, *r) || r.Schema != reviewtransaction.CompactReclaimRecordSchema || r.SourcePath != dir || r.QuarantinePath != filepath.Join(quarantine, "interrupted-logical-"+offer.Binding) || r.Residue == nil || len(r.Residue) != 0 {
					t.Fatalf("audit: %+v", audit)
				}
				after, err := os.Stat(dir)
				if statErr != nil || err != nil || !os.SameFile(before, after) || run().Operation != "none" || run("--binding", offer.Binding).Operation != "none" {
					t.Fatal("marker moved source or replayed")
				}
				empty, err := reviewtransaction.InventoryAuthority(t.Context(), repo)
				if err != nil || len(empty.Entries) != 1 || empty.Entries[0].Status != reviewtransaction.AuthorityStatusIncomplete {
					t.Fatalf("marker hid occupancy: %+v %v", empty, err)
				}
				late := filepath.Join(dir, "late")
				mustWriteFile(t, late, []byte("visible"))
				report, err := reviewtransaction.InventoryAuthority(t.Context(), repo)
				if err != nil || len(report.Entries) != 1 || report.Entries[0].Status != reviewtransaction.AuthorityStatusIncomplete || run().Operation != "none" {
					t.Fatalf("hidden incomplete entry: %+v %v", report, err)
				}
				startReviewOperationFixture(t, repo, "interrupted")
				report, err = reviewtransaction.InventoryAuthority(t.Context(), repo)
				if err != nil || len(report.Entries) != 1 || report.Entries[0].Status != reviewtransaction.AuthorityStatusActive || run().Operation != "none" || string(readReviewOperationFile(t, late)) != "visible" {
					t.Fatalf("hidden authority: %+v %v", report, err)
				}
				return
			case "replacement":
				if err := os.Rename(dir, filepath.Join(filepath.Dir(filepath.Dir(dir)), "previous")); err != nil {
					t.Fatal(err)
				}
				incompleteCompactResidueDir(t, repo, "interrupted")
			case "--binding", "empty binding":
				if scenario == "--binding" {
					args = append(args, "--binding", offer.Binding, "--binding", "--help")
				} else {
					args = append(args, "--binding", "")
				}
				before := snapshotShippedReviewStore(t, repo)
				var out bytes.Buffer
				const want = "supply each flag once with a non-empty value: gentle-ai review maintenance --cwd ROOT --lineage ID [--binding EXACT]"
				if err := RunReview(args, &out); err == nil || err.Error() != want || out.Len() != 0 {
					t.Fatalf("invalid %s: %v, %s", scenario, err, out.String())
				}
				assertShippedReviewStoreUnchanged(t, before, snapshotShippedReviewStore(t, repo))
				return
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
			if got := run("--binding", offer.Binding); got.Operation != "none" || got.Binding != "" || got.Record != nil {
				t.Fatalf("stale execution: %+v", got)
			}
			if _, err := os.Stat(quarantine); !os.IsNotExist(err) {
				t.Fatalf("unexpected quarantine: %v", err)
			}
		})
	}
}
