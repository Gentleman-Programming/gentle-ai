package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/reviewtransaction"
)

func TestReviewMaintenanceAbandonHistory(t *testing.T) {
	for _, scenario := range []string{"unrelated approval", "overlapping approval", "active sibling", "empty residue"} {
		t.Run(scenario, func(t *testing.T) {
			reviewEnabledHome(t)
			repo := initReviewCLIRepo(t)
			priorPath, want := "guide.md", reviewtransaction.StateApproved
			if scenario == "active sibling" {
				priorPath, want = "internal/auth/session.go", reviewtransaction.StateReviewing
			}
			writeReviewStartCandidate(t, repo, priorPath, "first\n", 0644)
			prior := runNegotiatedReviewStartWith(t, repo, "prior", "--agent", "pi")
			store := atomicCompactStartStore(t, repo, prior.LineageID)
			if record, err := store.Load(); err != nil || record.State.State != want {
				t.Fatalf("expected prior %s: %v", want, err)
			}
			original := readReviewOperationFile(t, store.StatePath())
			runReviewCLIGit(t, repo, "commit", "-qm", "prior change")
			if scenario == "empty residue" {
				incompleteCompactResidueDir(t, repo, "current")
			} else {
				path := "auth.go"
				if scenario == "overlapping approval" {
					path = priorPath
				}
				writeReviewStartCandidate(t, repo, path, "before\n", 0644)
				runNegotiatedReviewStartWith(t, repo, "current", "--agent", "pi", "--escalate-item", "2", "--escalate-reason", "authority")
				mustWriteFile(t, filepath.Join(repo, path), []byte("after\n"))
			}
			run := func(extra ...string) reviewtransaction.CompactMaintenanceResult {
				var out bytes.Buffer
				if err := RunReview(append([]string{"maintenance", "--cwd", repo, "--lineage", "current"}, extra...), &out); err != nil {
					t.Fatalf("maintenance: %v %s", err, &out)
				}
				var result reviewtransaction.CompactMaintenanceResult
				decodeStrictReviewJSON(t, out.Bytes(), &result)
				return result
			}
			before := snapshotShippedReviewStore(t, repo)
			offer := run()
			assertShippedReviewStoreUnchanged(t, before, snapshotShippedReviewStore(t, repo))
			if scenario != "unrelated approval" {
				if offer.Operation != "none" || offer.Binding != "" || offer.Record != nil || offer.Replacement != nil {
					t.Fatalf("unexpected maintenance: %+v", offer)
				}
				return
			}
			if offer.Operation != "review.abandon" || offer.Binding == "" || offer.Replacement == nil {
				t.Fatalf("unrelated approval blocked maintenance: %+v", offer)
			}
			got := run("--binding", offer.Binding)
			if got.Record == nil || got.Record.Status != "committed" || !reflect.DeepEqual(got.Replacement, offer.Replacement) || !bytes.Equal(original, readReviewOperationFile(t, store.StatePath())) {
				t.Fatalf("expected one abandonment and unchanged history: %+v", got)
			}
		})
	}
}

func TestReviewMaintenanceAbandon(t *testing.T) {
	for _, scenario := range []string{"execute", "issued", "drift", "occupied", "untracked", "extra", "conflict", "scope", "medium"} {
		t.Run(scenario, func(t *testing.T) {
			reviewEnabledHome(t)
			repo := initReviewCLIRepo(t)
			path := filepath.Join(repo, "tracked.txt")
			writeReviewStartCandidate(t, repo, "tracked.txt", "before\n", 0644)
			options := []string{"--agent", "pi", "--lenses", "risk", "--lenses-reason", "scope", "--escalate-item", "2", "--escalate-reason", "authority"}
			if scenario == "medium" {
				options = options[:2]
			}
			start := runNegotiatedReviewStartWith(t, repo, "before", options...)
			store := atomicCompactStartStore(t, repo, start.LineageID)
			old, err := store.Load()
			if err != nil || old.State.ReviewerDispatch != reviewtransaction.ReviewerUnissued {
				t.Fatalf("start: %v %q", err, old.State.ReviewerDispatch)
			}
			type response struct {
				reviewtransaction.CompactMaintenanceResult
				Replacement json.RawMessage `json:"replacement"`
			}
			run := func(binding string) response {
				args := []string{"maintenance", "--cwd", repo, "--lineage", start.LineageID}
				if binding != "" {
					args = append(args, "--binding", binding)
				}
				before := snapshotShippedReviewStore(t, repo)
				var out bytes.Buffer
				if err := RunReview(args, &out); err != nil {
					t.Fatalf("maintenance: %v %s", err, &out)
				}
				var result response
				decodeStrictReviewJSON(t, out.Bytes(), &result)
				if binding == "" || result.Operation == "none" {
					assertShippedReviewStoreUnchanged(t, before, snapshotShippedReviewStore(t, repo))
				}
				return result
			}
			none := func(binding string) {
				if got := run(binding); got.Operation != "none" || got.Binding != "" || got.Record != nil || got.Replacement != nil {
					t.Fatalf("unexpected decision: %+v", got)
				}
			}
			none("")
			mustWriteFile(t, path, []byte("after\n"))
			if scenario == "medium" {
				none("")
				return
			}
			offer := run("")
			if offer.Schema != "gentle-ai.review-maintenance/v1" || offer.Operation != "review.abandon" || !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(offer.Binding) || offer.Record != nil || offer.LineageID != start.LineageID {
				t.Fatalf("offer: %+v", offer)
			}
			live, err := (reviewtransaction.SnapshotBuilder{Repo: repo}).Build(t.Context(), reviewtransaction.Target{Kind: reviewtransaction.TargetCurrentChanges, Projection: reviewtransaction.ProjectionWorkspace, IntendedUntracked: []string{}})
			if err != nil {
				t.Fatal(err)
			}
			name, err := reviewAtomicStartLineage(t.Context(), repo, live.Identity)
			if err != nil {
				t.Fatal(err)
			}
			var intent map[string]any
			decodeStrictReviewJSON(t, offer.Replacement, &intent)
			if !reflect.DeepEqual(intent, map[string]any{"predecessor_revision": old.Revision, "predecessor_target_identity": start.RepositoryContext.TargetIdentity,
				"lineage_id": name, "target_identity": live.Identity, "lenses": []any{"review-risk"}, "lenses_reason": "scope",
				"escalate": map[string]any{"item": float64(2), "reason": "authority"}}) {
				t.Fatalf("intent: %s", offer.Replacement)
			}
			switch scenario {
			case "issued":
				if err := store.RecordReviewerDispatch(t.Context(), old, nil, authorizeReviewAuthorityMutation); err != nil {
					t.Fatal(err)
				}
			case "drift":
				mustWriteFile(t, path, []byte("again\n"))
				none(offer.Binding)
				return
			case "occupied":
				incompleteCompactResidueDir(t, repo, name)
			case "untracked":
				mustWriteFile(t, filepath.Join(repo, "new.go"), []byte("package new\n"))
			case "extra":
				mustWriteFile(t, filepath.Join(store.Dir, "extra"), []byte("keep"))
			case "conflict":
				raw := readReviewOperationFile(t, store.StatePath())
				mustWriteFile(t, store.StatePath(), bytes.Replace(raw, []byte(`"reviewer_dispatch": "unissued"`), []byte(`"reviewer_dispatch": "issued", "reviewer_dispatch": "unissued"`), 1))
			case "scope":
				writeReviewStartCandidate(t, repo, "other.go", "package other\n", 0644)
			case "execute":
				none("wrong")
				got := run(offer.Binding)
				r := got.Record
				if got.Operation != offer.Operation || got.Binding != offer.Binding || !bytes.Equal(got.Replacement, offer.Replacement) || r == nil || r.Status != "committed" || r.Abandonment == nil || r.Abandonment.Schema != "gentle-ai.review-pristine-maintenance/v1" || r.Abandonment.Revision != old.Revision {
					t.Fatalf("execution: %+v %+v", got, r)
				}
				var audit reviewtransaction.CompactReclaimRecord
				decodeStrictReviewJSON(t, readReviewOperationFile(t, filepath.Join(r.QuarantinePath, "reclaim-record.json")), &audit)
				if !reflect.DeepEqual(*r, audit) || string(readReviewOperationFile(t, path)) != "after\n" {
					t.Fatal("audit or worktree mismatch")
				}
				if _, err := os.Stat(filepath.Join(filepath.Dir(store.Dir), name)); !os.IsNotExist(err) {
					t.Fatal("started replacement")
				}
				status, _, err := runStartPreflightStatus(t, ReviewIntegrationContractV2, repo, append(options, "--lineage", name)...)
				if err != nil {
					t.Fatal(err)
				}
				startPreflightTransitionNames(t, status)
				tokens := startPreflightTokens(status)
				for _, token := range []string{"--lenses=review-risk", "--lenses-reason=scope", "--escalate-item=2", "--escalate-reason=authority"} {
					if !slices.Contains(tokens, token) {
						t.Fatalf("fresh START missing %s", token)
					}
				}
				binding := status.NextTransition.Execute.Binding
				if binding != (ReviewTransitionBinding{LineageID: name, TargetIdentity: live.Identity}) {
					t.Fatalf("fresh START: %+v", binding)
				}
			}
			none("")
			none(offer.Binding)
		})
	}
}
