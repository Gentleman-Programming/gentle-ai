package cli

import (
	"bytes"
	"strings"
	"testing"
)

// TestReviewStartLocaleKeepsItsAcceptedValues pins the published --locale
// domain: hosts may still send en or es, and any other value is refused.
func TestReviewStartLocaleKeepsItsAcceptedValues(t *testing.T) {
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	writeReviewStartCandidate(t, repo, "scripts/deploy.sh", "echo deploy\n", 0o644)
	args := boundNegotiatedStartArgs(t, []string{
		"start", "--contract", ReviewIntegrationContractV2, "--cwd", repo, "--lineage", "review-locale", "--consent", "relay",
	})

	var refused bytes.Buffer
	if err := RunReview(append(append([]string{}, args...), "--locale", "fr"), &refused); err == nil ||
		!strings.Contains(refused.String(), "review consent locale must be en or es") {
		t.Fatalf("unsupported locale: %v\n%s", err, refused.String())
	}
	requireNoReviewAuthority(t, repo, "review-locale")
	started := decodeNegotiatedReviewStart(t, runConsentRelayStart(t, append(append([]string{}, args...), "--locale", "en")).Bytes())
	if started.Action != "created" {
		t.Fatalf("START with --locale en = %#v", started)
	}
}
