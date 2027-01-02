package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
	"github.com/gentleman-programming/gentle-ai/v5/internal/reviewtransaction"
)

// lensContextArgv renders the closed lens-context command form from the flags
// the collect transition carries: the repository the context digest is verified
// against, the digest, the binding it commits to, and the lens.
func lensContextArgv(args []string, lens string) []string {
	argv := []string{}
	for _, name := range []string{"--cwd", "--repository-context", "--lineage", "--target", "--expected-revision"} {
		index := slices.Index(args, name)
		if index < 0 || index+1 >= len(args) {
			continue
		}
		argv = append(argv, name, args[index+1])
	}
	return append(argv, "--lens", lens)
}

// lensContextBlock runs `review lens-context` for one lens and returns the
// finished reviewer block exactly as a runtime would inject it.
func lensContextBlock(t *testing.T, args []string, lens string) string {
	t.Helper()
	var output bytes.Buffer
	if err := RunReview(append([]string{"lens-context"}, lensContextArgv(args, lens)...), &output); err != nil {
		t.Fatalf("lens-context %s: %v", lens, err)
	}
	return output.String()
}

// TestReviewLensContextEmitsFinishedReviewerBlockFromTwoTokens is the whole
// point of the surface: the caller supplies only the two opaque tokens the
// collect transition already carries, and receives the complete reviewer
// prompt prefix with nothing left to assemble.
func TestReviewLensContextEmitsFinishedReviewerBlockFromTwoTokens(t *testing.T) {
	reviewEnabledHome(t)
	repo, args, record, _ := newCandidateInspectionReview(t, "candidate\n", true)
	handle := args[slices.Index(args, "--repository-context")+1]
	lens := args[slices.Index(args, "--lens")+1]

	block := lensContextBlock(t, args, lens)

	lines := strings.SplitN(block, "\n", 3)
	if len(lines) < 3 {
		t.Fatalf("lens context is not a multi-line block:\n%s", block)
	}
	bindingJSON, found := strings.CutPrefix(lines[0], "GENTLE_AI_REVIEW_BINDING ")
	if !found {
		t.Fatalf("first line is not the binding: %q", lines[0])
	}
	var binding map[string]any
	decoder := json.NewDecoder(strings.NewReader(bindingJSON))
	decoder.UseNumber()
	if err := decoder.Decode(&binding); err != nil {
		t.Fatalf("binding is not one-line JSON: %v", err)
	}
	wantKeys := []string{"lens", "lineage", "order", "repository_context", "revision", "subject_hash", "target"}
	gotKeys := make([]string, 0, len(binding))
	for key := range binding {
		gotKeys = append(gotKeys, key)
	}
	slices.Sort(gotKeys)
	if !slices.Equal(gotKeys, wantKeys) {
		t.Fatalf("binding fields = %v, want %v", gotKeys, wantKeys)
	}
	// The defect this surface retires: a relayed prose instruction let an
	// orchestrator author "0" where the contract requires the number 0.
	if _, isNumber := binding["order"].(json.Number); !isNumber {
		t.Fatalf("binding order is %T, want a JSON number", binding["order"])
	}
	if binding["lens"] != lens || binding["repository_context"] != handle {
		t.Fatalf("binding does not echo the supplied tokens: %v", binding)
	}

	contextJSON, found := strings.CutPrefix(lines[1], "GENTLE_AI_REVIEW_CONTEXT ")
	if !found {
		t.Fatalf("second line is not the capture context: %q", lines[1])
	}
	var preflight map[string]any
	if err := json.Unmarshal([]byte(contextJSON), &preflight); err != nil {
		t.Fatalf("capture context is not one-line JSON: %v", err)
	}
	if preflight["schema"] != reviewCapturePreflightSchema {
		t.Fatalf("capture context schema = %v", preflight["schema"])
	}
	if _, leaked := preflight["repository_root"]; leaked {
		t.Fatal("capture context leaked a repository path into an opaque-bound block")
	}
	subject, _ := preflight["artifact_subject"].(map[string]any)
	if subject == nil || subject["subject_hash"] != binding["subject_hash"] {
		t.Fatalf("binding subject hash does not match the emitted subject: %v", preflight)
	}

	// Every materialized section is exactly what the provider's own bounded
	// inspection returns for the frozen candidate.
	inspection := []string{
		"--cwd", repo,
		"--repository-context", handle, "--expected-revision", subject["authority_revision"].(string),
		"--lineage", record.State.LineageID, "--target", record.State.InitialSnapshot.Identity,
		"--lens", lens, "--order", "0",
	}
	wantSections := map[string][]string{
		"GENTLE_AI_REVIEW_NAME_STATUS": {"--operation", "name-status"},
		"GENTLE_AI_REVIEW_NUMSTAT":     {"--operation", "numstat"},
	}
	for header, operation := range wantSections {
		var expected bytes.Buffer
		if err := RunReview(slices.Concat([]string{"inspect-candidate"}, inspection, operation), &expected); err != nil {
			t.Fatal(err)
		}
		want := header + "\n" + strings.TrimSpace(expected.String()) + "\n" + header + "_END\n"
		if !strings.Contains(block, want) {
			t.Fatalf("block omits %s section\nwant:\n%s\ngot:\n%s", header, want, block)
		}
	}
	manifest, _ := preflight["changed_path_manifest"].([]any)
	if len(manifest) == 0 {
		t.Fatal("capture context carries no changed path manifest")
	}
	for index, raw := range manifest {
		entry := raw.(map[string]any)
		var expected bytes.Buffer
		if err := RunReview(slices.Concat([]string{"inspect-candidate"}, inspection,
			[]string{"--operation", "patch", "--path-index", fmt.Sprint(index)}), &expected); err != nil {
			t.Fatal(err)
		}
		want := fmt.Sprintf("GENTLE_AI_REVIEW_PATCH %d %s\n%s\nGENTLE_AI_REVIEW_PATCH_END\n",
			index, entry["path"], strings.TrimSpace(expected.String()))
		if !strings.Contains(block, want) {
			t.Fatalf("block omits patch %d\nwant:\n%s\ngot:\n%s", index, want, block)
		}
	}
	if !strings.HasSuffix(block, "GENTLE_AI_REVIEW_CONTEXT_END\n") {
		t.Fatalf("block is not terminated:\n%s", block)
	}
}

// TestReviewLensContextRefusesUnboundInput proves every refusal fails closed
// with no bytes on stdout: a partial reviewer block is the fabricate-a-clean-
// review shape this surface exists to prevent.
func TestReviewLensContextRefusesUnboundInput(t *testing.T) {
	reviewEnabledHome(t)
	_, args, _, _ := newCandidateInspectionReview(t, "candidate\n", true)
	lens := args[slices.Index(args, "--lens")+1]
	tests := []struct {
		name string
		argv []string
		want string
	}{
		{name: "missing lens", argv: append([]string{"lens-context"}, lensContextArgv(args, "")[:len(lensContextArgv(args, ""))-2]...), want: "requires the exact provider-issued"},
		{name: "missing context", argv: []string{"lens-context", "--lens", lens}, want: "requires the exact provider-issued"},
		{name: "malformed context", argv: append([]string{"lens-context"}, lensContextArgv(replaceArgValue(args, "--repository-context", "not-a-handle"), lens)...), want: "rctx2_binding_unusable"},
		{name: "unknown context", argv: append([]string{"lens-context"}, lensContextArgv(replaceArgValue(args, "--repository-context", "rctx1_"+strings.Repeat("0", 64)), lens)...), want: "rctx2_binding_unusable"},
		{name: "unselected lens", argv: append([]string{"lens-context"}, lensContextArgv(args, "review-nonexistent")...), want: "lens_context_lens_not_selected"},
		{name: "positional", argv: append(append([]string{"lens-context"}, lensContextArgv(args, lens)...), "HEAD"), want: "requires the exact provider-issued"},
		{name: "unknown flag", argv: append(append([]string{"lens-context"}, lensContextArgv(args, lens)...), "--order", "0"), want: "flag provided but not defined"},
		{name: "unknown delivery", argv: append(append([]string{"lens-context"}, lensContextArgv(args, lens)...), "--delivery", "hand-wave"), want: "unknown reviewer context delivery"},
		{name: "caller provider contract", argv: append(append([]string{"lens-context"}, lensContextArgv(args, lens)...), "--delivery", string(reviewtransaction.ReviewerContextLevelProviderContract)), want: "reserved for Go-owned provider execution"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var output bytes.Buffer
			err := RunReview(test.argv, &output)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error = %v, want %q", err, test.want)
			}
			if strings.Contains(output.String(), "GENTLE_AI_REVIEW_") {
				t.Fatalf("refusal leaked partial reviewer context to stdout:\n%s", output.String())
			}
		})
	}
}

// writeOverByteBudgetLensContextCandidate writes two paths that each read well
// inside the per-command cap but together exceed the whole-context byte budget.
// That aggregate is what this surface owns, and no single native read catches
// it.
func writeOverByteBudgetLensContextCandidate(t *testing.T, repo string) {
	t.Helper()
	body := strings.Repeat("oversized evidence line\n", 100_000)
	for _, name := range []string{"bulk-one.txt", "bulk-two.txt"} {
		writeReviewStartCandidate(t, repo, name, body, 0o644)
	}
}

// TestNegotiatedStartRefusesOverBudgetCandidateWithoutPersistingAuthority
// proves the budget is enforced by outright refusal at the point of decision.
// Truncated candidate evidence could fabricate a false-clean lens result, so
// there is no partial outcome; and because START refuses before creating
// authority, there is no dead lineage to abandon afterwards either (#3367).
func TestNegotiatedStartRefusesOverBudgetCandidateWithoutPersistingAuthority(t *testing.T) {
	home := reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	writeOverByteBudgetLensContextCandidate(t, repo)
	authorityRoot := reviewCLIAuthorityRoot(t, repo)
	authorityBefore := snapshotAuthorityTree(t, authorityRoot)
	homeBefore := readLegacyAuthorityTree(t, home)

	var output bytes.Buffer
	err := RunReview(boundNegotiatedStartArgs(t, []string{
		"start", "--contract", ReviewIntegrationContractV2, "--cwd", repo, "--lineage", "lens-context-budget",
	}), &output)
	if err == nil || !strings.Contains(err.Error(), "lens_context_budget_exceeded") {
		t.Fatalf("over-budget START error = %v\n%s", err, output.String())
	}
	if !strings.Contains(err.Error(), "no review authority was created") {
		t.Fatalf("over-budget START does not say that nothing was persisted: %v", err)
	}
	var failure *ReviewIntegrationFailureError
	if !errors.As(err, &failure) {
		t.Fatalf("over-budget START did not emit a typed negotiated failure: %T", err)
	}
	if failure.Failure.MutationOutcome != ReviewMutationNotStarted || failure.Failure.Phase != "preflight" ||
		failure.Failure.NextAction != "stop" || failure.Failure.Code != "lens_context_budget_exceeded" {
		t.Fatalf("over-budget START envelope does not report a refusal that wrote nothing: %#v", failure.Failure)
	}
	if !strings.Contains(failure.Failure.Cause, "chained sequence of smaller reviewable commits") ||
		!strings.Contains(failure.Failure.Cause, "gentle-ai review status") {
		t.Fatalf("over-budget START cause does not name the runnable continuation: %q", failure.Failure.Cause)
	}
	if strings.Contains(output.String(), "GENTLE_AI_REVIEW_") {
		t.Fatalf("over-budget START refusal emitted reviewer evidence:\n%s", output.String())
	}
	if after := snapshotAuthorityTree(t, authorityRoot); authorityBefore != after {
		t.Fatalf("over-budget START changed authority storage before create:\nbefore:\n%s\nafter:\n%s", authorityBefore, after)
	}
	if after := readLegacyAuthorityTree(t, home); !reflect.DeepEqual(homeBefore, after) {
		t.Fatalf("over-budget START persisted an artifact: before=%#v after=%#v", homeBefore, after)
	}
}

const (
	moveDominatedOldDir = "packages/storefront/src/features/checkout/components/shipping-address-form-fields/legacy"
	moveDominatedNewDir = "packages/storefront/src/features/checkout/components/shipping-address-form-fields/modules"
)

// commitMoveDominatedCandidate commits the shape of issue #6331: 61 files of
// about 20 KB in long paths move together, a few of them with one edited line.
// It returns the base commit of the move.
func commitMoveDominatedCandidate(t *testing.T, repo string) string {
	t.Helper()
	const oldDir, newDir = moveDominatedOldDir, moveDominatedNewDir
	body := func(file int, edit string) string {
		var content strings.Builder
		for line := 0; line < 330; line++ {
			suffix := ""
			if line == 40 {
				suffix = edit
			}
			fmt.Fprintf(&content, "\tvalue := compute(%d, %d%s, \"argument\") // plain source line\n", file, line, suffix)
		}
		return content.String()
	}
	for file := 0; file < 61; file++ {
		writeUndeclaredWorkspaceFile(t, repo, fmt.Sprintf("%s/component-%03d.go", oldDir, file), body(file, ""), 0o644)
	}
	runReviewCLIGit(t, repo, "add", "-A")
	runReviewCLIGit(t, repo, "commit", "-qm", "add components")
	runReviewCLIGit(t, repo, "mv", oldDir, newDir)
	for file := 0; file < 40; file++ {
		writeUndeclaredWorkspaceFile(t, repo, fmt.Sprintf("%s/component-%03d.go", newDir, file), body(file, "00"), 0o644)
	}
	runReviewCLIGit(t, repo, "add", "-A")
	runReviewCLIGit(t, repo, "commit", "-qm", "move components")
	return strings.TrimSpace(runReviewCLIGit(t, repo, "rev-parse", "HEAD~1"))
}

// TestNegotiatedStartFitsAMoveDominatedCandidate is issue #6331: every rename
// was paired, but each rename patch was written in full under both its old and
// its new path, and that copy alone pushed the candidate over the budget. The
// patch now appears once, under the new path, and the old path names it.
func TestNegotiatedStartFitsAMoveDominatedCandidate(t *testing.T) {
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	base := commitMoveDominatedCandidate(t, repo)
	started := runNegotiatedReviewStartWith(t, repo, "move-dominated", "--base-ref", base)

	block, err := runReviewLensContext([]string{
		"--cwd", repo, "--repository-context", started.RepositoryContext.Handle, "--lineage", started.LineageID,
		"--target", started.RepositoryContext.TargetIdentity, "--expected-revision", started.RepositoryContext.Revision,
		"--lens", started.SelectedLenses[0],
	}, io.Discard, reviewLensContextDependencies())
	if err != nil {
		t.Fatal(err)
	}
	text := string(block)
	for _, want := range []struct {
		text  string
		count int
	}{
		{"\nrename from ", 61}, {"\n+\tvalue := compute(", 40}, {"\n-\tvalue := compute(", 40},
		{"\n" + reviewLensContextPatch + " ", 122}, {"\nMoved to ", 61}, {"\ndeleted file mode ", 0},
	} {
		if got := strings.Count(text, want.text); got != want.count {
			t.Errorf("lens block has %d of %q, want %d", got, want.text, want.count)
		}
	}
	evidence, err := reviewProviderMaterializeEvidence(t.Context(), repo, "", loadRequestContextRecord(t, repo, started.LineageID).State.InitialSnapshot)
	if err != nil {
		t.Fatal(err)
	}
	if len(evidence) != 122 {
		t.Errorf("role evidence = %d paths, want 122", len(evidence))
	}
	byPath := make(map[string]string, len(evidence))
	for _, entry := range evidence {
		byPath[entry.Path] = entry.Content
	}
	for file := 0; file < 61; file++ {
		oldPath := fmt.Sprintf("%s/component-%03d.go", moveDominatedOldDir, file)
		newPath := fmt.Sprintf("%s/component-%03d.go", moveDominatedNewDir, file)
		if !strings.Contains(byPath[newPath], "\nrename from "+oldPath+"\n") {
			t.Errorf("new path %q does not carry the patch of its move: %q", newPath, byPath[newPath])
		}
		if !strings.Contains(byPath[oldPath], "Moved to "+newPath+";") || strings.Contains(byPath[oldPath], "diff --git") {
			t.Errorf("old path %q does not only name its new path: %q", oldPath, byPath[oldPath])
		}
		if len(byPath[oldPath]) >= len(byPath[newPath]) {
			t.Errorf("old path %q costs %d bytes, want less than the %d of the patch it replaces", oldPath, len(byPath[oldPath]), len(byPath[newPath]))
		}
	}
}

// TestMovedPathKeepsItsPatchWhenTheNewPathOmitsContent: a generated golden
// file is delivered without its patch, so the old path of a file moved there is
// the only place where the reviewer can see the change.
func TestMovedPathKeepsItsPatchWhenTheNewPathOmitsContent(t *testing.T) {
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	content := strings.Repeat("moved line\n", 20)
	writeReviewStartCandidate(t, repo, "authored.txt", content, 0o644)
	runReviewCLIGit(t, repo, "commit", "-qm", "add file")
	if err := os.MkdirAll(filepath.Join(repo, "testdata", "golden"), 0o755); err != nil {
		t.Fatal(err)
	}
	runReviewCLIGit(t, repo, "mv", "authored.txt", "testdata/golden/authored.golden")
	writeReviewStartCandidate(t, repo, "testdata/golden/authored.golden", content+"added line\n", 0o644)
	snapshot, err := (reviewtransaction.SnapshotBuilder{Repo: repo}).Build(t.Context(), reviewtransaction.Target{
		Kind: reviewtransaction.TargetCurrentChanges, Projection: reviewtransaction.ProjectionWorkspace, IntendedUntracked: []string{},
	})
	if err != nil {
		t.Fatal(err)
	}
	evidence, err := reviewProviderMaterializeEvidence(t.Context(), repo, "", snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if len(evidence) != 2 ||
		evidence[0].Path != "authored.txt" || !strings.Contains(evidence[0].Content, "\nrename from authored.txt\n") || !strings.Contains(evidence[0].Content, "+added line") ||
		evidence[1].Path != "testdata/golden/authored.golden" || !strings.Contains(evidence[1].Content, `"content_omitted":true`) {
		t.Fatalf("evidence = %#v, want the patch under the old path and a summary under the generated one", evidence)
	}
}

// TestNegotiatedStartNamesAFailedRenamePairing: when Git cannot pair renames, a
// candidate over the budget is told so and asked for one retry before the
// split, because pairing may keep failing or explain nothing. A candidate that
// fits alone keeps the request remedy untouched.
func TestNegotiatedStartNamesAFailedRenamePairing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("PATH shim requires a POSIX shell")
	}
	for _, test := range []struct {
		name     string
		prepare  func(t *testing.T, repo string) []string
		reason   reviewPreflightReason
		remedy   string
		unpaired bool
	}{
		{"moved files", func(t *testing.T, repo string) []string {
			return []string{"--base-ref", commitMoveDominatedCandidate(t, repo)}
		}, reviewLensContextStartUnpairedReason, "split it into a chained sequence", true},
		{"no renames", func(t *testing.T, repo string) []string {
			writeReviewStartCandidate(t, repo, "tracked.txt", strings.Repeat("authored line\n", reviewLensContextByteBudget/14+1), 0o644)
			return nil
		}, reviewLensContextStartUnpairedReason, "split it into a chained sequence", true},
		{"oversized request", func(t *testing.T, repo string) []string {
			writeReviewStartCandidate(t, repo, "tracked.txt", "candidate\n", 0o644)
			return []string{"--request-context", writeRequestContextFile(t, strings.Repeat("S1 requirement line\n", reviewLensContextByteBudget/20+1))}
		}, reviewLensContextStartRequestBudgetReason, "shorten the request file or omit --request-context", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			reviewEnabledHome(t)
			repo := initReviewCLIRepo(t)
			args := boundNegotiatedStartArgs(t, append([]string{
				"start", "--contract", ReviewIntegrationContractV2, "--cwd", repo, "--lineage", "pairing-failed",
			}, test.prepare(t, repo)...))
			realGit, err := exec.LookPath("git")
			if err != nil {
				t.Fatal(err)
			}
			shimDir := t.TempDir()
			shim := "#!/bin/sh\ncase \" $* \" in *\" --numstat -M \"*) echo 'pairing broke' >&2; exit 128;; esac\nexec \"" + realGit + "\" \"$@\"\n"
			if err := os.WriteFile(filepath.Join(shimDir, "git"), []byte(shim), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", shimDir+string(os.PathListSeparator)+os.Getenv("PATH"))

			var output bytes.Buffer
			err = RunReview(args, &output)
			var failure *ReviewIntegrationFailureError
			if !errors.As(err, &failure) || failure.Failure.Code != "lens_context_budget_exceeded" ||
				failure.Failure.MutationOutcome != ReviewMutationNotStarted {
				t.Fatalf("START with failed rename pairing = %v\n%s", err, output.String())
			}
			if failure.Failure.Message != test.reason.Message {
				t.Errorf("refusal message = %q, want %q", failure.Failure.Message, test.reason.Message)
			}
			if !strings.Contains(failure.Failure.Cause, test.remedy) {
				t.Errorf("refusal cause omits %q: %q", test.remedy, failure.Failure.Cause)
			}
			if test.unpaired {
				if strings.Contains(failure.Failure.Cause, "cannot succeed") || !strings.Contains(failure.Failure.Cause, "`"+reviewLensContextStartBudgetRefreshCommand+"`") {
					t.Errorf("refusal cause rules out the retry it asks for or omits the refresh command: %q", failure.Failure.Cause)
				}
			}
			for _, note := range []string{"could not pair renamed files", "once more", "if this candidate is refused again, split it"} {
				if strings.Contains(failure.Failure.Cause, note) != test.unpaired {
					t.Errorf("refusal cause contains %q = %t, want %t: %q", note, !test.unpaired, test.unpaired, failure.Failure.Cause)
				}
			}
		})
	}
}

func TestNegotiatedStartRefusesOverBudgetDependencyLocks(t *testing.T) {
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	body := strings.Repeat("oversized dependency evidence\n", 80_000)
	for _, path := range []string{"package-lock.json", "nested/package-lock.json"} {
		writeReviewStartCandidate(t, repo, path, body, 0o644)
	}
	before := runReviewCLIGit(t, repo, "status", "--porcelain=v2", "--untracked-files=all")
	var output bytes.Buffer
	err := RunReview(boundNegotiatedStartArgs(t, []string{
		"start", "--contract", ReviewIntegrationContractV2, "--cwd", repo, "--lineage", "lock-budget",
	}), &output)
	var failure *ReviewIntegrationFailureError
	if !errors.As(err, &failure) || failure.Failure.Code != "lens_context_budget_exceeded" ||
		failure.Failure.MutationOutcome != ReviewMutationNotStarted {
		t.Fatalf("oversized dependency locks must refuse before authority creation: %v", err)
	}
	if strings.Contains(output.String(), "GENTLE_AI_REVIEW_") {
		t.Fatal("budget refusal emitted partial reviewer evidence")
	}
	if after := runReviewCLIGit(t, repo, "status", "--porcelain=v2", "--untracked-files=all"); before != after {
		t.Fatal("budget refusal changed the candidate")
	}
}

// TestReviewLensContextRefusesEmptyPatchForContentChangingPath proves the one
// guard that cannot be provoked from a real repository: if a native read
// silently returns nothing for a path that changed content, the reviewer must
// not launch. A reviewer handed a path header with no diff would report it
// clean.
func TestReviewLensContextRefusesEmptyPatchForContentChangingPath(t *testing.T) {
	reviewEnabledHome(t)
	_, args, _, _ := newCandidateInspectionReview(t, "candidate\n", true)
	lens := args[slices.Index(args, "--lens")+1]
	deps := reviewLensContextDependencies()
	deps.inspect = func(ctx context.Context, inspector reviewLensCandidateInspector, operation string, pathIndex int, side string) ([]byte, error) {
		if operation == "patch" {
			return nil, nil
		}
		return inspector.Inspect(ctx, operation, pathIndex, side)
	}
	block, err := runReviewLensContext(lensContextArgv(args, lens), io.Discard, deps)
	if err == nil || !strings.Contains(err.Error(), "lens_context_empty_patch") {
		t.Fatalf("empty patch error = %v", err)
	}
	if len(block) != 0 {
		t.Fatalf("empty-patch refusal emitted %d bytes of reviewer context", len(block))
	}
}

// TestReviewLensContextCarriesAggregateDeadline proves the assembly-wide
// deadline reaches every phase, so a repository that stops answering partway
// through never yields a partial block.
func TestReviewLensContextCarriesAggregateDeadline(t *testing.T) {
	reviewEnabledHome(t)
	_, args, _, _ := newCandidateInspectionReview(t, "candidate\n", true)
	lens := args[slices.Index(args, "--lens")+1]
	deps := reviewLensContextDependencies()
	deps.timeout = 0
	block, err := runReviewLensContext(lensContextArgv(args, lens), io.Discard, deps)
	if err == nil || !strings.Contains(err.Error(), "lens_context_deadline_exceeded") {
		t.Fatalf("deadline error = %v", err)
	}
	if len(block) != 0 {
		t.Fatalf("deadline refusal emitted %d bytes of reviewer context", len(block))
	}
	want := "lens_context_deadline_exceeded: provider-owned reviewer lens context was not produced; " + reviewLensContextDeadlineAction
	if err.Error() != want {
		t.Fatalf("deadline guidance = %q, want %q", err, want)
	}
	expired, cancel := context.WithTimeout(t.Context(), 0)
	defer cancel()
	record := reviewtransaction.CompactRecord{State: reviewtransaction.CompactState{ReviewerDispatch: reviewtransaction.ReviewerUnissued}}
	if err := recordReviewDispatch(expired, reviewtransaction.CompactStore{}, record, nil); err == nil || err.Error() != want {
		t.Fatalf("dispatch deadline = %v, want %q", err, want)
	}
	if err := reviewDispatchRefusal(expired, context.DeadlineExceeded, context.DeadlineExceeded); err == nil || err.Error() != want {
		t.Fatalf("authorization deadline = %v, want %q", err, want)
	}
	if err := reviewDispatchRefusal(expired, reviewtransaction.ErrRDDDisabled, reviewtransaction.ErrRDDDisabled); err != reviewtransaction.ErrRDDDisabled {
		t.Fatalf("authorization refusal = %v, want the original", err)
	}
	if !strings.Contains(err.Error(), "execute the returned transition once") || !strings.Contains(err.Error(), "if the same lens slot reaches the same deadline again") ||
		!strings.Contains(err.Error(), "split the candidate into a chained sequence of smaller reviewable commits") || !strings.Contains(err.Error(), reviewNextTransitionRefreshCommandV21) {
		t.Fatalf("deadline guidance is not a single transition execution followed by a runnable reduced-scope exit: %q", err)
	}
}

// TestNegotiatedStatusStopsDeterministicLensContextBudgetWithoutMutation keeps
// STATUS's deterministic budget classification honest for a lineage that
// already exists over budget. Its candidate changed with issue #3367: the
// 33-path fixture it used to carry is now reviewable, because path count no
// longer decides anything, so the over-budget candidate has to be one whose
// evidence genuinely exceeds the byte budget.
//
// Its authority is created through StartCompactAuthority rather than the
// facade, which is exactly the shape a build without START's representability
// check leaves behind. That upgrade path is the only way this stop is still
// reachable, and it is why the classification is kept rather than deleted
// along with the count. Every no-mutation assertion below is unchanged.
func TestNegotiatedStatusStopsDeterministicLensContextBudgetWithoutMutation(t *testing.T) {
	home := reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	writeOverByteBudgetLensContextCandidate(t, repo)
	record := startCompactAuthorityWithoutFacadeChecks(t, repo, "lens-context-status-budget")
	handle := deriveLensContextHandle(t, repo, record)
	before := readLegacyAuthorityTree(t, reviewCLIAuthorityRoot(t, repo))
	homeBefore := readLegacyAuthorityTree(t, home)
	worktreeBefore := runReviewCLIGit(t, repo, "status", "--porcelain=v2", "--untracked-files=all")

	var context bytes.Buffer
	err := RunReview([]string{
		"lens-context", "--cwd", repo, "--repository-context", handle,
		"--lineage", record.State.LineageID, "--target", record.State.InitialSnapshot.Identity,
		"--expected-revision", record.State.CapturePhaseRevision, "--lens", record.State.SelectedLenses[0],
	}, &context)
	if err == nil || !strings.Contains(err.Error(), "lens_context_budget_exceeded") {
		t.Fatalf("lens-context refusal = %v, want deterministic budget exhaustion", err)
	}
	if context.Len() != 0 {
		t.Fatalf("lens-context emitted %d bytes after budget refusal", context.Len())
	}
	if after := readLegacyAuthorityTree(t, reviewCLIAuthorityRoot(t, repo)); !reflect.DeepEqual(before, after) {
		t.Fatalf("lens-context budget refusal mutated authority: before=%#v after=%#v", before, after)
	}
	if after := readLegacyAuthorityTree(t, home); !reflect.DeepEqual(homeBefore, after) {
		t.Fatalf("lens-context budget refusal persisted an artifact: before=%#v after=%#v", homeBefore, after)
	}

	status := explicitFrozenReviewingStatus(t, repo, record.State.LineageID)
	if status.Action != reviewtransaction.TargetStatusActionStop ||
		status.NextTransition == nil || status.NextTransition.Kind != reviewNextTransitionStop ||
		status.NextTransition.ReasonCode != "lens_context_budget_exceeded" ||
		status.NextTransition.Execute != nil || status.NextTransition.Collect != nil ||
		status.Forecast == nil || status.Forecast.Horizon != ForecastHorizonTerminal {
		t.Fatalf("STATUS reoffered a deterministically impossible reviewer slot: %#v", status)
	}
	if status.Authority == nil || status.Authority.Revision != record.Revision ||
		status.Authority.State != reviewtransaction.StateReviewing ||
		status.Frozen == nil || status.Frozen.CorrectionBudget != record.State.CorrectionBudget {
		t.Fatalf("terminal STATUS changed frozen review truth: %#v", status)
	}
	if after := readLegacyAuthorityTree(t, reviewCLIAuthorityRoot(t, repo)); !reflect.DeepEqual(before, after) {
		t.Fatalf("STATUS budget classification mutated authority: before=%#v after=%#v", before, after)
	}
	if after := readLegacyAuthorityTree(t, home); !reflect.DeepEqual(homeBefore, after) {
		t.Fatalf("STATUS budget classification persisted an artifact: before=%#v after=%#v", homeBefore, after)
	}
	if worktreeAfter := runReviewCLIGit(t, repo, "status", "--porcelain=v2", "--untracked-files=all"); worktreeAfter != worktreeBefore {
		t.Fatalf("STATUS budget classification changed the worktree: before=%q after=%q", worktreeBefore, worktreeAfter)
	}
}

func TestNegotiatedStatusReoffersEmptyReviewerResultWithoutBudgetTerminal(t *testing.T) {
	reviewModeHome(t)
	repo, started, _, record := newArtifactReview(t, false)
	input := filepath.Join(t.TempDir(), "empty-reviewer-result.json")
	if err := os.WriteFile(input, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	err := RunReviewCaptureResult([]string{
		"--cwd", repo, "--lineage", started.LineageID, "--target", record.State.InitialSnapshot.Identity,
		"--lens", record.State.SelectedLenses[0], "--order", "0", "--input", input,
	}, io.Discard)
	if err == nil {
		t.Fatal("empty reviewer result was accepted")
	}

	status := explicitFrozenReviewingStatus(t, repo, started.LineageID)
	if status.NextTransition == nil || status.NextTransition.Kind != reviewNextTransitionCollect ||
		status.NextTransition.ReasonCode != "reviewer_results_required" || status.NextTransition.Collect == nil ||
		len(status.NextTransition.Collect.Inputs) != 1 || status.NextTransition.Collect.Inputs[0].Name != "reviewer_result" {
		t.Fatalf("empty reviewer result STATUS = %#v, want fresh collect continuity", status)
	}
}

func TestReviewLensContextRecoveryGuidanceRefreshesThenExecutesNextTransition(t *testing.T) {
	tests := []struct {
		name    string
		action  string
		command string
	}{
		{name: "evidence capacity", action: reviewLensContextBudgetAction, command: reviewNextTransitionRefreshCommandV21},
		{name: "start capacity", action: reviewLensContextStartBudgetAction, command: reviewLensContextStartBudgetRefreshCommand},
		{name: "deadline", action: reviewLensContextDeadlineAction, command: reviewNextTransitionRefreshCommandV21},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if !strings.Contains(test.action, test.command) ||
				!strings.Contains(test.action, "refresh the exact native next transition") ||
				!strings.Contains(test.action, "execute the returned transition") {
				t.Fatalf("recovery guidance = %q, want STATUS to refresh the exact transition and the caller to execute it", test.action)
			}
			if strings.Contains(test.action, "start a review") {
				t.Fatalf("recovery guidance = %q, must not claim STATUS itself starts a review", test.action)
			}
		})
	}
}

// writeGeneratedSummaryCandidateFixture builds a candidate that mixes
// recognized generated paths (a modified dependency lockfile, an added
// lockfile, and a testdata golden) with one ordinary authored path, so the
// generated-summary behavior and the kept-patch behavior are observable in one
// reviewer block.
func writeGeneratedSummaryCandidateFixture(t *testing.T, repo string) {
	t.Helper()
	base := strings.Repeat("base dependency line\n", 100)
	writeReviewStartCandidate(t, repo, "go.sum", base, 0o644)
	runReviewCLIGit(t, repo, "commit", "-qm", "base generated lockfile")
	writeReviewStartCandidate(t, repo, "go.sum", base+"new dependency line\n", 0o644)
	writeReviewStartCandidate(t, repo, "web/package-lock.json", strings.Repeat("package-lock line\n", 200), 0o644)
	writeReviewStartCandidate(t, repo, "internal/render/testdata/golden/rendered.golden", "generated golden bytes\n", 0o644)
	writeReviewStartCandidate(t, repo, "internal/auth/token.go", "package auth\n\nfunc Token() string { return \"candidate\" }\n", 0o644)
}

// runGeneratedSummaryLensContext starts one negotiated review over the
// generated-summary fixture and emits the finished reviewer block.
func runGeneratedSummaryLensContext(t *testing.T, repo, lineage string) string {
	t.Helper()
	started := runNegotiatedReviewStart(t, repo, lineage)
	if len(started.SelectedLenses) == 0 {
		t.Fatal("generated-summary fixture selected no lenses")
	}
	argv := []string{
		"--cwd", repo,
		"--repository-context", started.RepositoryContext.Handle,
		"--lineage", started.LineageID,
		"--target", started.RepositoryContext.TargetIdentity,
		"--expected-revision", started.RepositoryContext.Revision,
	}
	return lensContextBlock(t, argv, started.SelectedLenses[0])
}

// Dependency locks retain semantic evidence even when classified as generated.
func TestReviewLensContextDependencyLocksKeepFrozenPatches(t *testing.T) {
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	paths := []string{"package-lock.json", "nested/npm-shrinkwrap.json", "pnpm-lock.yaml", "yarn.lock", "go.sum", "Cargo.lock"}
	for _, path := range paths {
		writeReviewStartCandidate(t, repo, path, "base dependency marker\n", 0o644)
	}
	runReviewCLIGit(t, repo, "commit", "-qm", "base dependency locks")
	for _, path := range paths {
		writeReviewStartCandidate(t, repo, path, "candidate dependency marker\n", 0o644)
	}
	started := runNegotiatedReviewStart(t, repo, "dependency-lock-evidence")
	// Live bytes must never replace the frozen candidate's evidence.
	for _, path := range paths {
		writeReviewStartCandidate(t, repo, path, "live dependency marker\n", 0o644)
	}
	argv := []string{"--cwd", repo, "--repository-context", started.RepositoryContext.Handle,
		"--lineage", started.LineageID, "--target", started.RepositoryContext.TargetIdentity,
		"--expected-revision", started.RepositoryContext.Revision}
	block := lensContextBlock(t, argv, started.SelectedLenses[0])
	for _, path := range paths {
		header := fmt.Sprintf("GENTLE_AI_REVIEW_PATCH %d %s", lensContextManifestIndex(t, block, path), path)
		_, after, found := strings.Cut(block, header+"\n")
		if !found {
			t.Fatalf("dependency lock %q lost its full frozen patch", path)
		}
		patch, _, ended := strings.Cut(after, "\nGENTLE_AI_REVIEW_PATCH_END\n")
		if !ended || !strings.Contains(patch, "-base dependency marker") || !strings.Contains(patch, "+candidate dependency marker") || strings.Contains(patch, "live dependency marker") {
			t.Fatalf("dependency lock %q does not carry complete frozen evidence: %s", path, patch)
		}
		if _, summarized := lensContextGeneratedSection(block, path); summarized {
			t.Fatalf("dependency lock %q still has an omitted-content summary", path)
		}
	}
	for _, raw := range lensContextPreflight(t, block)["changed_path_manifest"].([]any) {
		entry := raw.(map[string]any)
		if entry["generated"] != true {
			t.Fatalf("lockfile lost generated classification: %v", entry)
		}
	}
}

// lensContextPreflight decodes the capture-context line of a reviewer block.
func lensContextPreflight(t *testing.T, block string) map[string]any {
	t.Helper()
	lines := strings.SplitN(block, "\n", 3)
	if len(lines) < 2 || !strings.HasPrefix(lines[1], "GENTLE_AI_REVIEW_CONTEXT ") {
		t.Fatalf("block is missing the capture context line:\n%s", block)
	}
	var preflight map[string]any
	if err := json.Unmarshal([]byte(strings.TrimPrefix(lines[1], "GENTLE_AI_REVIEW_CONTEXT ")), &preflight); err != nil {
		t.Fatalf("capture context is not one-line JSON: %v", err)
	}
	return preflight
}

// lensContextManifestIndex recovers a path's canonical manifest index from the
// block's own capture context, so assertions never hardcode an order.
func lensContextManifestIndex(t *testing.T, block, path string) int {
	t.Helper()
	manifest, _ := lensContextPreflight(t, block)["changed_path_manifest"].([]any)
	for index, raw := range manifest {
		if entry, _ := raw.(map[string]any); entry["path"] == path {
			return index
		}
	}
	t.Fatalf("changed-path manifest is missing %q:\n%s", path, block)
	return -1
}

// lensContextGeneratedSection extracts one generated-summary section by path.
func lensContextGeneratedSection(block, path string) (string, bool) {
	for _, line := range strings.Split(block, "\n") {
		if !strings.HasPrefix(line, "GENTLE_AI_REVIEW_GENERATED ") || !strings.HasSuffix(line, " "+path) {
			continue
		}
		_, after, found := strings.Cut(block, "\n"+line+"\n")
		if !found {
			return "", false
		}
		body, _, found := strings.Cut(after, "\nGENTLE_AI_REVIEW_GENERATED_END\n")
		return body, found
	}
	return "", false
}

type generatedSummaryMetadata struct {
	Path           string `json:"path"`
	Status         string `json:"status"`
	Additions      int    `json:"additions"`
	Deletions      int    `json:"deletions"`
	OldObjectID    string `json:"old_object_id"`
	NewObjectID    string `json:"new_object_id"`
	ContentOmitted bool   `json:"content_omitted"`
}

type generatedSummaryExpectation struct {
	path               string
	status             string
	additions          int
	deletions          int
	requireNewObjectID bool
}

// assertGeneratedSummary keeps the shared generated-path metadata and omission
// checks together; callers still choose whether an added/modified path needs a
// new object identifier.
func assertGeneratedSummary(t *testing.T, block string, want generatedSummaryExpectation) {
	t.Helper()
	section, ok := lensContextGeneratedSection(block, want.path)
	if !ok {
		t.Fatalf("block carries no generated summary for %q:\n%s", want.path, block)
	}
	summaryLine, _, _ := strings.Cut(section, "\n")
	var summary generatedSummaryMetadata
	if err := json.Unmarshal([]byte(summaryLine), &summary); err != nil {
		t.Fatalf("generated summary for %q is not one-line JSON: %v\n%s", want.path, err, section)
	}
	if summary.Path != want.path || summary.Status != want.status || summary.Additions != want.additions || summary.Deletions != want.deletions {
		t.Fatalf("generated summary metadata = %+v, want %q %q +%d/-%d", summary, want.path, want.status, want.additions, want.deletions)
	}
	if len(summary.OldObjectID) != 40 && len(summary.OldObjectID) != 64 {
		t.Fatalf("generated summary carries no full old object identifier: %q", summary.OldObjectID)
	}
	if want.requireNewObjectID && len(summary.NewObjectID) != 40 && len(summary.NewObjectID) != 64 {
		t.Fatalf("generated summary carries no full new object identifier: %q", summary.NewObjectID)
	}
	if !summary.ContentOmitted {
		t.Fatalf("generated summary does not disclose omitted content: %+v", summary)
	}
	if !strings.Contains(section, "did not receive and did not examine") {
		t.Fatalf("generated summary omits the disclosure that hunks were not examined:\n%s", section)
	}
	if strings.Contains(block, fmt.Sprintf("GENTLE_AI_REVIEW_PATCH %d %s\n", lensContextManifestIndex(t, block, want.path), want.path)) {
		t.Fatalf("block still carries the full patch for generated path %q", want.path)
	}
}

// Nonsemantic generated outputs retain metadata-only evidence; dependency
// locks and ordinary authored paths retain complete frozen patches.
func TestReviewLensContextSummarizesGeneratedPathsAndOmitsTheirPatches(t *testing.T) {
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	writeGeneratedSummaryCandidateFixture(t, repo)
	block := runGeneratedSummaryLensContext(t, repo, "generated-summary")

	for _, test := range []struct {
		path      string
		status    string
		additions int
		deletions int
	}{
		{path: "internal/render/testdata/golden/rendered.golden", status: "A", additions: 1, deletions: 0},
	} {
		t.Run(test.path, func(t *testing.T) {
			assertGeneratedSummary(t, block, generatedSummaryExpectation{
				path: test.path, status: test.status, additions: test.additions, deletions: test.deletions,
				requireNewObjectID: true,
			})
		})
	}

	for _, lock := range []struct{ path, added string }{
		{"go.sum", "+new dependency line"},
		{"web/package-lock.json", "+package-lock line"},
	} {
		if !strings.Contains(block, fmt.Sprintf("GENTLE_AI_REVIEW_PATCH %d %s\n", lensContextManifestIndex(t, block, lock.path), lock.path)) ||
			!strings.Contains(block, lock.added) {
			t.Fatalf("dependency lock %q lost its complete patch", lock.path)
		}
	}

	// The ordinary authored path keeps its complete patch.
	if !strings.Contains(block, fmt.Sprintf("GENTLE_AI_REVIEW_PATCH %d internal/auth/token.go\n", lensContextManifestIndex(t, block, "internal/auth/token.go"))) ||
		!strings.Contains(block, "+func Token() string") {
		t.Fatalf("ordinary authored path lost its full patch:\n%s", block)
	}

	// The changed-path manifest itself carries the immutable classification.
	for _, raw := range lensContextPreflight(t, block)["changed_path_manifest"].([]any) {
		entry, _ := raw.(map[string]any)
		path, _ := entry["path"].(string)
		wantGenerated := path != "internal/auth/token.go"
		generated, _ := entry["generated"].(bool)
		if generated != wantGenerated {
			t.Fatalf("manifest entry %q generated flag = %v, want %t", path, entry["generated"], wantGenerated)
		}
	}

	// The reviewer instruction must disclose the omission instead of claiming
	// full patch coverage over the whole candidate.
	instruction, found := lensContextSection(block, "GENTLE_AI_REVIEW_INSTRUCTION")
	if !found {
		t.Fatalf("block carries no reviewer instruction:\n%s", block)
	}
	if !strings.Contains(instruction, "generated") || !strings.Contains(instruction, "content hunks") {
		t.Fatalf("instruction does not disclose generated-summary evidence:\n%s", instruction)
	}
	if strings.Contains(instruction, "changed paths are present in full") {
		t.Fatalf("instruction still claims full patch coverage over summarized generated paths:\n%s", instruction)
	}
}

// TestReviewLensContextGeneratedSummaryKeepsDeletionEvidenceAndNearMissPatches
// preserves the safety property: a deleted lockfile keeps its full patch,
// while files whose
// basename merely resembles a recognized one (go.mod, yarn.lock.example) stay
// authored evidence with their complete patches.
func TestReviewLensContextGeneratedSummaryKeepsDeletionEvidenceAndNearMissPatches(t *testing.T) {
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	base := strings.Repeat("yarn dependency line\n", 80)
	writeReviewStartCandidate(t, repo, "yarn.lock", base, 0o644)
	runReviewCLIGit(t, repo, "commit", "-qm", "base yarn lockfile")
	runReviewCLIGit(t, repo, "rm", "-q", "--", "yarn.lock")
	writeReviewStartCandidate(t, repo, "tools/go.mod", "module example.com/tools\n\ngo 1.22\n", 0o644)
	writeReviewStartCandidate(t, repo, "docs/yarn.lock.example", "# authored example, not a lockfile\n", 0o644)
	block := runGeneratedSummaryLensContext(t, repo, "generated-summary-deletion")

	if !strings.Contains(block, fmt.Sprintf("GENTLE_AI_REVIEW_PATCH %d yarn.lock\n", lensContextManifestIndex(t, block, "yarn.lock"))) ||
		!strings.Contains(block, "deleted file mode") || strings.Count(block, "-yarn dependency line\n") != 80 {
		t.Fatal("deleted dependency lock lost its complete deletion patch")
	}
	for _, path := range []string{"tools/go.mod", "docs/yarn.lock.example"} {
		if _, summarized := lensContextGeneratedSection(block, path); summarized {
			t.Fatalf("near-miss %q was summarized as generated", path)
		}
		if !strings.Contains(block, fmt.Sprintf("GENTLE_AI_REVIEW_PATCH %d %s\n", lensContextManifestIndex(t, block, path), path)) {
			t.Fatalf("near-miss %q lost its full patch:\n%s", path, block)
		}
	}
}

// TestReviewLensContextAfterCollectionClosesNamesTheFindingsSurface is issue
// #4019: once the last lens capture closes collection to correction_required,
// the CURRENT repository-context handle is genuinely bound to the live
// authority, yet no next_transition ever re-offers lens-context tokens for it
// again -- so the generic "refresh the transition, then run this operation
// again" hint can never be followed. lens-context must instead name the
// provider-owned surface that actually carries the admitted findings a
// correction must target: review status's own
// next_transition.correction_request.findings (added by issue #4087).
func TestReviewLensContextAfterCollectionClosesNamesTheFindingsSurface(t *testing.T) {
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	started := startHighRiskCLIReview(t, repo)
	for order := 0; order < len(started.SelectedLenses)-1; order++ {
		captureCleanCLIReviewerResult(t, repo, started, order, &bytes.Buffer{})
	}
	captureCLIReviewerResultWithFindings(t, repo, started, len(started.SelectedLenses)-1, []facadeFinding{{
		ID: "R3-001", Location: "internal/auth/session.go:4", Severity: "CRITICAL",
		Claim:         "the candidate introduces an observable authentication failure",
		ProofRefs:     []string{"the changed line deterministically causes the reproduced failure"},
		EvidenceClass: reviewtransaction.EvidenceDeterministic, CausalDisposition: reviewtransaction.CausalIntroduced,
	}}, &bytes.Buffer{})
	corroborateRefuterClaimsForTest(t, repo, started.LineageID)

	store, err := reviewtransaction.CompactAuthoritativeStore(context.Background(), repo, started.LineageID)
	if err != nil {
		t.Fatal(err)
	}
	record, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if record.State.State != reviewtransaction.StateCorrectionRequired {
		t.Fatalf("fixture state = %q, want correction_required", record.State.State)
	}

	// The current bound handle: exactly the tokens a fresh next_transition
	// would carry for this live authority, not a stale one from before
	// collection closed.
	handle, err := reviewtransaction.DeriveReviewRepositoryContextHandle(context.Background(), repo, reviewtransaction.ReviewRepositoryContextBinding{
		LineageID: started.LineageID, TargetIdentity: started.TargetIdentity, Revision: record.State.CapturePhaseRevision,
	})
	if err != nil {
		t.Fatal(err)
	}

	var output bytes.Buffer
	err = RunReview([]string{
		"lens-context", "--cwd", repo, "--repository-context", handle,
		"--lineage", started.LineageID, "--target", started.TargetIdentity,
		"--expected-revision", record.State.CapturePhaseRevision, "--lens", started.SelectedLenses[0],
	}, &output)
	if err == nil {
		t.Fatal("lens-context with the current bound handle after collection closed succeeded, want a followable refusal")
	}
	var refusal *reviewLensContextError
	if !errors.As(err, &refusal) || refusal.Code != "lens_context_unavailable_after_collection" {
		t.Fatalf("lens-context after collection closed error = %v, want lens_context_unavailable_after_collection", err)
	}
	if !strings.Contains(refusal.Action, "next_transition.correction_request.findings") ||
		!strings.Contains(refusal.Action, reviewNextTransitionRefreshCommandV21) {
		t.Fatalf("lens-context after collection closed action = %q, want it to name the findings surface", refusal.Action)
	}
}

func TestReviewLensContextCleanupClassifiesCleanupFailureIndependentlyOfOperationContext(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, cancelExpired := context.WithTimeout(context.Background(), 0)
	defer cancelExpired()

	for _, test := range []struct {
		name     string
		ctx      context.Context
		closeErr error
	}{
		{name: "canceled", ctx: canceled, closeErr: errors.New("close canceled inspector")},
		{name: "deadline exceeded", ctx: expired, closeErr: errors.New("close expired inspector")},
	} {
		t.Run(test.name, func(t *testing.T) {
			result, err := reviewLensContextCleanup(test.ctx, "reviewer context", nil, func() error {
				return test.closeErr
			})
			if result != "" {
				t.Fatalf("cleanup-only result = %q, want zero result", result)
			}
			var refusal *reviewLensContextError
			if !errors.As(err, &refusal) || refusal.Code != "lens_context_inspection_failed" {
				t.Fatalf("cleanup-only error = %v, want ordinary inspection-failed refusal", err)
			}
			if !errors.Is(err, test.closeErr) {
				t.Fatalf("cleanup-only error = %v, want close error %v", err, test.closeErr)
			}
		})
	}
}

func TestReviewLensContextCallersFailClosedOnInspectorCleanupFailure(t *testing.T) {
	reviewEnabledHome(t)
	cleanupErr := errors.New("close inspector")
	for _, caller := range []struct {
		name string
		call func(reviewLensContextDeps, string, []string, string, string, reviewtransaction.ReviewRepositoryContextBinding) (error, bool)
	}{
		{"lens context", func(deps reviewLensContextDeps, repo string, args []string, handle, lens string, _ reviewtransaction.ReviewRepositoryContextBinding) (error, bool) {
			payload, err := runReviewLensContext(append([]string{"--cwd", repo}, args...), io.Discard, deps)
			return err, payload == nil
		}},
		{"provider materialization", func(deps reviewLensContextDeps, repo string, _ []string, handle, lens string, binding reviewtransaction.ReviewRepositoryContextBinding) (error, bool) {
			request, err := reviewProviderMaterialize(context.Background(), deps, repo, handle, lens, binding)
			return err, request.Store.Dir == "" && request.Binding == (reviewLensContextBinding{}) && request.Subject == (reviewtransaction.ArtifactSubject{}) && len(request.Invocation.Prompt()) == 0
		}},
	} {
		for _, operation := range []bool{false, true} {
			t.Run(caller.name, func(t *testing.T) {
				repo, args, _, _ := newCandidateInspectionReview(t, "candidate\n", true)
				handle, lens := args[slices.Index(args, "--repository-context")+1], args[slices.Index(args, "--lens")+1]
				binding := reviewtransaction.ReviewRepositoryContextBinding{
					LineageID:      args[slices.Index(args, "--lineage")+1],
					TargetIdentity: args[slices.Index(args, "--target")+1],
					Revision:       args[slices.Index(args, "--expected-revision")+1],
				}
				lensArgs := []string{
					"--cwd", repo,
					"--repository-context", handle, "--lens", lens,
					"--lineage", binding.LineageID, "--target", binding.TargetIdentity,
					"--expected-revision", binding.Revision,
				}
				deps := reviewLensContextDependencies()
				deps.close = func(inspector reviewLensCandidateInspector) error {
					if err := inspector.Close(); err != nil {
						return err
					}
					return cleanupErr
				}
				if operation {
					inspect := deps.inspect
					deps.inspect = func(ctx context.Context, inspector reviewLensCandidateInspector, kind string, index int, side string) ([]byte, error) {
						if kind == "patch" {
							return nil, nil
						}
						return inspect(ctx, inspector, kind, index, side)
					}
				}
				err, zero := caller.call(deps, repo, lensArgs, handle, lens, binding)
				if !zero {
					t.Fatal("cleanup did not zero the result")
				}
				if !operation {
					if !errors.Is(err, cleanupErr) {
						t.Fatalf("cleanup-only error = %v, want cleanup cause %v", err, cleanupErr)
					}
					return
				}
				var refusal *reviewLensContextError
				if !errors.As(err, &refusal) || refusal.Code != "lens_context_empty_patch" || !errors.Is(err, cleanupErr) {
					t.Fatalf("operation and cleanup error = %v, want empty-patch refusal and cleanup cause", err)
				}
			})
		}
	}
}

// TestReviewLensContextLeavesRepositoryUntouched proves the surface is a pure
// read of the frozen trees.
func TestReviewLensContextLeavesRepositoryUntouched(t *testing.T) {
	reviewEnabledHome(t)
	repo, args, _, _ := newCandidateInspectionReview(t, "candidate\n", true)
	lens := args[slices.Index(args, "--lens")+1]
	before := [2]string{
		runReviewCLIGit(t, repo, "status", "--porcelain=v2", "--untracked-files=all"),
		runReviewCLIGit(t, repo, "rev-parse", "HEAD"),
	}
	if _, err := io.WriteString(io.Discard, lensContextBlock(t, args, lens)); err != nil {
		t.Fatal(err)
	}
	after := [2]string{
		runReviewCLIGit(t, repo, "status", "--porcelain=v2", "--untracked-files=all"),
		runReviewCLIGit(t, repo, "rev-parse", "HEAD"),
	}
	if before != after {
		t.Fatalf("lens-context mutated the repository: before=%q after=%q", before, after)
	}
}

// TestReviewLensContextRecordsProviderEmissionForTheReceipt proves the level a
// receipt will carry is observed from what the provider actually produced, not
// declared by whoever closes the review. Absence stays absence when nothing produced a
// context.
func TestReviewLensContextIsEphemeralAndDoesNotPersistDeliveryState(t *testing.T) {
	reviewEnabledHome(t)
	repo, args, record, _ := newCandidateInspectionReview(t, "candidate\n", true)
	lens := args[slices.Index(args, "--lens")+1]
	store, err := reviewtransaction.CompactAuthoritativeStore(t.Context(), repo, record.State.LineageID)
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(store.StatePath())
	if err != nil {
		t.Fatal(err)
	}
	for _, delivery := range []string{"provider_command", "runtime_interception"} {
		var output bytes.Buffer
		if err := RunReview(append(append([]string{"lens-context"}, lensContextArgv(args, lens)...), "--delivery", delivery), &output); err != nil {
			t.Fatalf("ephemeral lens context for %s: %v", delivery, err)
		}
		if output.Len() == 0 {
			t.Fatalf("ephemeral lens context for %s was empty", delivery)
		}
	}
	after, err := os.ReadFile(store.StatePath())
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("lens context changed authority bytes: %v", err)
	}
	if _, err := os.Stat(filepath.Join(store.Dir, "lens-contexts")); !os.IsNotExist(err) {
		t.Fatalf("lens context persisted retired delivery state: %v", err)
	}
}

func TestReviewLensContextStandsAloneAsTheReviewerInstruction(t *testing.T) {
	reviewEnabledHome(t)
	_, args, record, _ := newCandidateInspectionReview(t, "candidate\n", true)
	for _, lens := range record.State.SelectedLenses {
		t.Run(lens, func(t *testing.T) {
			block := lensContextBlock(t, args, lens)
			instruction, found := lensContextSection(block, "GENTLE_AI_REVIEW_INSTRUCTION")
			if !found {
				t.Fatalf("block carries no reviewer instruction:\n%s", block)
			}
			title, focus, ok := reviewtransaction.LensMandate(lens)
			if !ok {
				t.Fatalf("lens %q has no canonical mandate", lens)
			}
			for _, required := range []string{title, focus} {
				if !strings.Contains(instruction, required) {
					t.Fatalf("instruction omits the lens mandate %q:\n%s", required, instruction)
				}
			}
			// The reviewer must know the evidence in the block is the whole
			// candidate, and that reading anything else is not permitted.
			// The citation discipline must warn that free-text evidence and
			// proof_refs tokens shaped like path:line are validated against
			// the frozen repository, since one unknown path rejects the
			// entire result, and that a candidate-causal finding must anchor
			// its span entirely within candidate-changed lines, since one
			// unchanged context line in the span rejects the result too.
			for _, required := range []string{
				"complete and only", "working tree", "complete unique unordered set", "path:line or path:start-end",
				"exactly as it appears in the changed-path manifest", "host:port", "validated against the frozen repository",
				"entirely within lines this candidate changed", "one unchanged context line in the span",
				"never reproduce that token", "describe it in words and cite the manifest file and line",
			} {
				if !strings.Contains(instruction, required) {
					t.Fatalf("instruction omits %q:\n%s", required, instruction)
				}
			}
			if strings.Contains(instruction, "subject_hash") {
				t.Fatalf("instruction still asks the reviewer to handle the subject hash:\n%s", instruction)
			}
			schema, found := lensContextSection(block, "GENTLE_AI_REVIEW_RESULT_SCHEMA")
			if !found {
				t.Fatalf("block carries no reviewer result schema:\n%s", block)
			}
			if strings.TrimSpace(schema) != strings.TrimSpace(reviewtransaction.ReviewerResultSchema) {
				t.Fatalf("result schema is not the product's published one:\n%s", schema)
			}
			// The instruction precedes the evidence, and the block still ends
			// where every existing consumer expects it to.
			if strings.Index(block, "GENTLE_AI_REVIEW_INSTRUCTION") > strings.Index(block, "GENTLE_AI_REVIEW_NAME_STATUS") {
				t.Fatal("instruction appears after the evidence")
			}
			if !strings.HasSuffix(block, "GENTLE_AI_REVIEW_CONTEXT_END\n") {
				t.Fatal("block terminator moved")
			}
		})
	}
}

// TestReviewLensContextInstructionAppliesSeverityRules pins S12: a lens with no
// installed agent body learns the same severity discipline from the block.
func TestReviewLensContextInstructionAppliesSeverityRules(t *testing.T) {
	reviewEnabledHome(t)
	_, args, _, _ := newCandidateInspectionReview(t, "candidate\n", true)
	block := lensContextBlock(t, args, args[slices.Index(args, "--lens")+1])
	instruction, found := lensContextSection(block, "GENTLE_AI_REVIEW_INSTRUCTION")
	if !found {
		t.Fatalf("block carries no reviewer instruction:\n%s", block)
	}
	for _, required := range []string{
		"must be caused by this change", "does not already happen at the baseline", "reachable with realistic input",
		"was not asked to change", "out-of-domain values", "at most WARNING",
		"ignoring an explicit option or argument while reporting success",
		"unrequested changes to existing command output or messages",
		"must also name its observable harm", "a concrete violation of the requested behavior",
		"a regression on input or state that was valid at the baseline", "is not harm by itself and is at most WARNING",
		"at most WARNING unless the finding also shows a concrete violation of the requested behavior or a regression on input or state that was valid at the baseline.",
		"is a regression even when nothing prohibited it",
		"is not a regression merely because its results differ from the baseline",
	} {
		if !strings.Contains(instruction, required) {
			t.Fatalf("instruction omits severity rule %q:\n%s", required, instruction)
		}
	}
}

// TestReviewProviderRefuterRolePromptRequiresObservableHarm pins S19 on the
// rendered refuter role prompt of every runtime: the shared harm rules and the
// refuter decision rule reach the model, not only the source constant.
func TestReviewProviderRefuterRolePromptRequiresObservableHarm(t *testing.T) {
	refuter, err := reviewProviderRoleContractFor(reviewProviderRoleRefuter)
	if err != nil {
		t.Fatal(err)
	}
	for _, runtime := range []model.AgentID{model.AgentCodex, model.AgentClaudeCode, model.AgentPi, model.AgentOpenCode} {
		prompt, err := reviewProviderRolePrompt(refuter, runtimeBudgetRolePromptRequest(""), string(runtime))
		if err != nil {
			t.Fatal(err)
		}
		for _, required := range []string{
			"must also name its observable harm", "is not harm by itself and is at most WARNING",
			"at most WARNING unless the finding also shows a concrete violation of the requested behavior or a regression on input or state that was valid at the baseline.",
			"is a regression even when nothing prohibited it",
			"ignoring an explicit option or argument while reporting success",
			"it demonstrates no observable harm",
			"Inconclusive is not a severity downgrade: it still opens a correction",
			"only when the supplied evidence cannot decide",
		} {
			if !strings.Contains(string(prompt), required) {
				t.Fatalf("%s refuter role prompt omits %q:\n%s", runtime, required, prompt)
			}
		}
	}
}

func lensContextSection(block, header string) (string, bool) {
	_, after, found := strings.Cut(block, "\n"+header+"\n")
	if !found {
		return "", false
	}
	body, _, found := strings.Cut(after, "\n"+header+"_END\n")
	return body, found
}

// writeLensContextPathFixture writes `paths` small, distinct source files so a
// candidate's path count and its evidence byte size can be varied
// independently. Every file is a few dozen bytes, which is what makes the
// difference between counting entries and measuring bytes observable.
func writeLensContextPathFixture(t *testing.T, repo string, paths int) {
	t.Helper()
	for index := range paths {
		writeReviewStartCandidate(t, repo,
			fmt.Sprintf("internal/candidate/path%02d/source.go", index),
			"package path"+strconv.Itoa(index)+"\n\nfunc Exported"+strconv.Itoa(index)+"() bool { return true }\n", 0o644)
	}
}

// TestNegotiatedStartLeavesNoAuthorityStatusCanOnlyRefuse pins the documented
// START invariant from review_facade.go: "a candidate that starts here is a
// candidate STATUS can answer". A candidate whose only excess is its path count
// costs a few kilobytes of evidence, so START must not persist durable
// authority whose STATUS is a permanent stop (issue #3367 property 1).
func TestNegotiatedStartLeavesNoAuthorityStatusCanOnlyRefuse(t *testing.T) {
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	writeLensContextPathFixture(t, repo, 60)
	started := runNegotiatedReviewStart(t, repo, "large-candidate-reviewable")
	if len(started.SelectedLenses) == 0 {
		t.Fatal("60-path candidate selected no lenses; the fixture no longer exercises reviewer evidence")
	}
	status := explicitFrozenReviewingStatus(t, repo, started.LineageID)
	if status.NextTransition == nil {
		t.Fatal("STATUS published no next transition for a durable authority START created")
	}
	if status.NextTransition.Kind == reviewNextTransitionStop {
		t.Fatalf("START persisted authority STATUS can only refuse: stop(%s) for a %d-path candidate",
			status.NextTransition.ReasonCode, len(started.SelectedLenses))
	}
}

// TestReviewLensContextAdmitsManyPathsFarUnderByteBudget pins that the limit
// tracks the thing that actually costs reviewer context. Thirty-three one-line
// files are a rounding error against a 4 MiB budget, so refusing them while
// admitting a much larger 32-path candidate is a count masquerading as a
// budget (issue #3367 property 3).
func TestReviewLensContextAdmitsManyPathsFarUnderByteBudget(t *testing.T) {
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	writeLensContextPathFixture(t, repo, 33)
	started := runNegotiatedReviewStart(t, repo, "lens-context-small-paths")
	var output bytes.Buffer
	if err := RunReview([]string{
		"lens-context", "--cwd", repo, "--repository-context", started.RepositoryContext.Handle,
		"--lineage", started.LineageID, "--target", started.RepositoryContext.TargetIdentity,
		"--expected-revision", started.RepositoryContext.Revision, "--lens", started.SelectedLenses[0],
	}, &output); err != nil {
		t.Fatalf("33 one-line paths were refused: %v", err)
	}
	if output.Len() > reviewLensContextByteBudget/8 {
		t.Fatalf("fixture is not far under budget: block = %d bytes of %d", output.Len(), reviewLensContextByteBudget)
	}
	t.Logf("33-path reviewer block = %d bytes of the %d byte budget", output.Len(), reviewLensContextByteBudget)
}

// startCompactAuthorityWithoutFacadeChecks persists reviewing authority the way
// a build predating START's representability check did: the same native state
// and the same store write, with none of the facade's pre-create refusals. It
// is the only remaining way to reach a lineage whose reviewer evidence cannot
// be assembled, which is exactly the upgrade path STATUS still has to classify.
func startCompactAuthorityWithoutFacadeChecks(t *testing.T, repo, lineage string) reviewtransaction.CompactRecord {
	t.Helper()
	builder := reviewtransaction.SnapshotBuilder{Repo: repo}
	snapshot, err := builder.Build(t.Context(), reviewtransaction.Target{
		Kind: reviewtransaction.TargetCurrentChanges, Projection: reviewtransaction.ProjectionWorkspace, IntendedUntracked: []string{},
	})
	if err != nil {
		t.Fatal(err)
	}
	assessment, err := builder.AssessSnapshotRisk(t.Context(), snapshot)
	if err != nil {
		t.Fatal(err)
	}
	lenses, err := facadeSelectedLenses(assessment, "reliability")
	if err != nil {
		t.Fatal(err)
	}
	if len(lenses) == 0 {
		t.Fatal("fixture selected no lenses; it no longer exercises reviewer evidence")
	}
	request, err := prepareReviewFacadeCompactAtomicStart(t.Context(), repo, lineage, "", reviewtransaction.Target{
		Kind: reviewtransaction.TargetCurrentChanges, Projection: reviewtransaction.ProjectionWorkspace, IntendedUntracked: []string{},
	}, snapshot, assessment, assessment.ChangedLines, lenses, "")
	if err != nil {
		t.Fatal(err)
	}
	started, err := runReviewFacadeCompactAtomicStart(t.Context(), repo, request)
	if err != nil {
		t.Fatal(err)
	}
	return started.Record
}

// deriveLensContextHandle recovers the opaque repository context a collect
// transition would have carried for an already-persisted record.
func deriveLensContextHandle(t *testing.T, repo string, record reviewtransaction.CompactRecord) string {
	t.Helper()
	handle, err := reviewtransaction.DeriveReviewRepositoryContextHandle(t.Context(), repo, reviewtransaction.ReviewRepositoryContextBinding{
		LineageID: record.State.LineageID, TargetIdentity: record.State.InitialSnapshot.Identity, Revision: record.State.CapturePhaseRevision,
	})
	if err != nil {
		t.Fatal(err)
	}
	return handle
}

// TestReviewLensContextBudgetProbeReportsFailureInsteadOfUnderBudget pins the
// third outcome. A probe that never reached the budget used to return the same
// false a comfortably-small candidate returns, so no caller could tell "fits"
// apart from "never measured" (issue #3367 property 2).
func TestReviewLensContextBudgetProbeReportsFailureInsteadOfUnderBudget(t *testing.T) {
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	writeLensContextPathFixture(t, repo, 4)
	started := runNegotiatedReviewStart(t, repo, "budget-probe-failure")
	store, err := reviewtransaction.CompactAuthoritativeStore(t.Context(), repo, started.LineageID)
	if err != nil {
		t.Fatal(err)
	}
	record, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}

	if reviewLensContextStatusBudgetExhausted(t.Context(), repo, record.State, record.Revision, "") {
		t.Fatal("reachable small candidate was classified as over budget")
	}

	for _, test := range []struct {
		name string
		deps func(reviewLensContextDeps) reviewLensContextDeps
	}{
		{
			name: "candidate preparation fails",
			deps: func(deps reviewLensContextDeps) reviewLensContextDeps {
				deps.prepare = func(reviewtransaction.SnapshotBuilder, context.Context, reviewtransaction.Snapshot) (reviewLensCandidateInspector, error) {
					return nil, errors.New("frozen trees are unreachable")
				}
				return deps
			},
		},
		{
			name: "repository context is unreachable",
			deps: func(deps reviewLensContextDeps) reviewLensContextDeps {
				deps.timeout = time.Nanosecond
				return deps
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			outcome, err := reviewLensContextBudgetProbe(t.Context(), test.deps(reviewLensContextDependencies()), repo, record.State, record.Revision, "")
			if err == nil {
				t.Fatalf("probe answered outcome=%v with no cause after it never evaluated the budget", outcome)
			}
			if outcome != reviewLensContextUnproven {
				t.Fatalf("probe that failed to evaluate the budget answered %v, inventing a verdict about the candidate: %v", outcome, err)
			}
		})
	}
}

// TestReviewLensContextBudgetProbeReadsEachPatchOnce pins the STATUS cost of
// the over-budget probe (issue #4655, #5595). The probe measures the lens
// blocks and then the refuter/validator envelope floor over the same frozen
// candidate; the floor used to prepare a second inspector, so every changed
// path's patch was read from Git twice. The count is of Git patch spawns, so
// the assertion does not depend on timing.
func TestReviewLensContextBudgetProbeReadsEachPatchOnce(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the Git spawn counter is a POSIX shell shim")
	}
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	const paths = 4
	writeLensContextPathFixture(t, repo, paths)
	started := runNegotiatedReviewStart(t, repo, "budget-probe-patch-reads")
	store, err := reviewtransaction.CompactAuthoritativeStore(t.Context(), repo, started.LineageID)
	if err != nil {
		t.Fatal(err)
	}
	record, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	shimDir := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "patch-reads.log")
	shim := "#!/bin/sh\ncase \" $* \" in *\" --patch \"*) echo patch >> \"" + logPath + "\";; esac\nexec \"" + realGit + "\" \"$@\"\n"
	if err := os.WriteFile(filepath.Join(shimDir, "git"), []byte(shim), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", shimDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	outcome, err := reviewLensContextBudgetProbe(t.Context(), reviewLensContextDependencies(), repo, record.State, record.Revision, "")
	if err != nil || outcome != reviewLensContextRepresentable {
		t.Fatalf("probe outcome=%v err=%v, want representable", outcome, err)
	}
	log, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(log), "patch"); got != paths {
		t.Fatalf("probe spawned %d Git patch reads for %d changed paths, want exactly one per path", got, paths)
	}
}

// replaceArgValue returns args with one flag's value replaced, so a refusal case
// can corrupt exactly one token of the otherwise-exact closed command form.
func replaceArgValue(args []string, name, value string) []string {
	replaced := append([]string{}, args...)
	if index := slices.Index(replaced, name); index >= 0 && index+1 < len(replaced) {
		replaced[index+1] = value
	}
	return replaced
}

// lensContextBudgetInspector is the smallest inspector that lets
// reviewLensContextBlock be exercised against an exact byte boundary: the
// frozen trees are irrelevant to the accounting, only the sizes are.
type lensContextBudgetInspector struct {
	frozen reviewtransaction.FrozenCandidateContext
}

func (inspector lensContextBudgetInspector) FrozenCandidateContext() reviewtransaction.FrozenCandidateContext {
	return inspector.frozen
}

func (inspector lensContextBudgetInspector) Inspect(context.Context, string, int, string) ([]byte, error) {
	return nil, nil
}

func (inspector lensContextBudgetInspector) Close() error { return nil }

// TestLensContextBlockOnTheCapStaysWithinTheCap pins the accounting claim the
// function's own comment makes: the budget bounds the WHOLE delivered block.
// The terminator is written after the last section is consumed, so unless its
// bytes are reserved up front the largest admitted block overshoots the
// approved runtime budget by exactly the terminator's length. The overshoot is
// derived from reviewLensContextTerminator, never spelled as a number.
func TestLensContextBlockOnTheCapStaysWithinTheCap(t *testing.T) {
	runtime := string(model.AgentClaudeCode)
	budget := reviewLensContextRuntimeBudget(runtime)
	frozen := reviewtransaction.FrozenCandidateContext{
		BaseTree:      "sha256:base",
		CandidateTree: "sha256:candidate",
		ChangedPathManifest: []reviewtransaction.ChangedPathManifestEntry{
			{Path: "alpha.go"},
		},
	}
	deps := reviewLensContextDeps{
		inspect: func(_ context.Context, _ reviewLensCandidateInspector, operation string, _ int, _ string) ([]byte, error) {
			switch operation {
			case "name-status":
				return []byte("M\talpha.go\n"), nil
			case "numstat":
				return []byte("1\t0\talpha.go\n"), nil
			default:
				return nil, fmt.Errorf("unexpected inspection %q", operation)
			}
		},
	}
	binding := reviewLensContextBinding{
		Lineage: "lineage", Target: "sha256:target", Lens: "review-reliability", Order: 0,
		Revision: "sha256:revision", RepositoryContext: "rctx2_handle", SubjectHash: "sha256:subject",
	}
	build := func(patchBytes int) ([]byte, error) {
		patch := []byte("+" + strings.Repeat("a", patchBytes-1))
		scoped := deps
		scoped.inspect = func(ctx context.Context, inspector reviewLensCandidateInspector, operation string, index int, side string) ([]byte, error) {
			if operation == "patch" {
				return patch, nil
			}
			return deps.inspect(ctx, inspector, operation, index, side)
		}
		return reviewLensContextBlock(t.Context(), scoped, lensContextBudgetInspector{frozen: frozen},
			binding, reviewtransaction.ArtifactSubject{SubjectHash: "sha256:subject"}, frozen, runtime)
	}

	// The largest patch this block still admits puts the block exactly on the
	// cap the budget arithmetic believes it enforces.
	low, high := 1, budget
	for low < high {
		probe := (low + high + 1) / 2
		if _, err := build(probe); err != nil {
			high = probe - 1
			continue
		}
		low = probe
	}
	block, err := build(low)
	if err != nil {
		t.Fatalf("the largest admitted candidate was refused at %d patch bytes: %v", low, err)
	}
	if !bytes.HasSuffix(block, []byte(reviewLensContextTerminator+"\n")) {
		t.Fatalf("delivered block does not end with the terminator the budget has to account for")
	}
	if len(block) > budget {
		t.Fatalf("a block landing exactly on the cap was delivered at %d bytes, %d over the %d byte runtime budget: the terminator (%d bytes with its newline) is written after the accounting and is never charged",
			len(block), len(block)-budget, budget, len(reviewLensContextTerminator)+1)
	}
}
