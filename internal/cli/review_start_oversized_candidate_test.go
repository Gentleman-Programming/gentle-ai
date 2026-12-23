package cli

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeReviewStartLargeCandidate(t *testing.T, repo string, lines int) []byte {
	t.Helper()
	var builder strings.Builder
	for index := 0; index < lines; index++ {
		fmt.Fprintf(&builder, "line %08d payload aaaaaaaaaaaaaaaaaaaa\n", index)
	}
	if err := os.WriteFile(filepath.Join(repo, "big.txt"), []byte(builder.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	runReviewCLIGit(t, repo, "add", "big.txt")
	return []byte(runReviewCLIGit(t, repo, "diff", "--cached", "--binary", "--full-index",
		"--no-color", "--no-renames", "--no-ext-diff", "--no-textconv"))
}

// A candidate whose single patch is over the 4 MiB Git read limit cannot be
// delivered to a reviewer, so START refuses it as over budget before any
// authority exists (#3389) and never inlines the diff while doing so.
func TestLargeCandidateSTARTRefusesAsOverBudgetWithoutEagerDiff(t *testing.T) {
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	fullDiff := writeReviewStartLargeCandidate(t, repo, 110000)
	if len(fullDiff) <= 4<<20 {
		t.Fatalf("fixture diff = %d bytes, want larger than the 4 MiB read limit", len(fullDiff))
	}

	var started bytes.Buffer
	err := RunReview(boundNegotiatedStartArgs(t, []string{
		"start", "--contract", ReviewIntegrationContractV2, "--cwd", repo, "--lineage", "review-start-large-native-git",
	}), &started)
	assertNoEagerCandidateDiff(t, "START", started.Bytes(), fullDiff)
	requireStartLensBudgetRefusal(t, err, started.Bytes())
}

func assertNoEagerCandidateDiff(t *testing.T, surface string, payload, fullDiff []byte) {
	t.Helper()
	if bytes.Contains(payload, []byte(`"candidate_diff"`)) || bytes.Contains(payload, fullDiff) ||
		bytes.Contains(payload, []byte(base64.StdEncoding.EncodeToString(fullDiff))) {
		t.Fatalf("%s eagerly contains the full candidate diff or its Base64 encoding", surface)
	}
}
