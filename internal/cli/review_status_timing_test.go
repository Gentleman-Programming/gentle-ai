package cli

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/gentleman-programming/gentle-ai/v5/internal/reviewtransaction"
)

func TestReviewStatusPhaseTimingsEnabledDetection(t *testing.T) {
	for _, tc := range []struct {
		args []string
		env  string
		want bool
	}{
		{nil, "", false},
		{[]string{"--phase-timings"}, "", true},
		{[]string{"--phase-timings=true"}, "", true},
		{[]string{"--phase-timings=false"}, "", false},
		{nil, "1", true},
		{nil, "true", true},
		{nil, "0", false},
		{[]string{"--phase-timings=false", "--phase-timings"}, "", true},
		{[]string{"--phase-timings", "--phase-timings=false"}, "", false},
		{[]string{"--phase-timings=false"}, "true", false},
		{[]string{"--phase-timings", "--", "--phase-timings=false"}, "", true},
		{[]string{"--phase-timings=false", "--", "--phase-timings"}, "", false},
	} {
		t.Setenv(reviewStatusPhaseTimingsEnvVar, tc.env)
		if got := reviewStatusPhaseTimingsEnabled(tc.args); got != tc.want {
			t.Errorf("args=%v env=%q got %v, want %v", tc.args, tc.env, got, tc.want)
		}
	}
}

func TestRunReviewStatusPhaseTimingsOptInAndSilence(t *testing.T) {
	repo := initReviewCLIRepo(t)
	var stderrBuffer, stdout bytes.Buffer
	originalWriter := reviewStatusPhaseTimingsWriter
	reviewStatusPhaseTimingsWriter = &stderrBuffer
	t.Cleanup(func() { reviewStatusPhaseTimingsWriter = originalWriter })

	for _, tc := range []struct {
		args    []string
		wantOut bool
	}{
		{[]string{"status", "--contract", ReviewIntegrationContractV1, "--cwd", repo}, false},
		{[]string{"status", "--contract", ReviewIntegrationContractV1, "--cwd", repo, "--phase-timings", "--phase-timings=false"}, false},
		{[]string{"status", "--contract", ReviewIntegrationContractV1, "--cwd", repo, "--phase-timings=false", "--phase-timings"}, true},
		{[]string{"status", "--contract", ReviewIntegrationContractV1, "--cwd", repo, "--phase-timings"}, true},
	} {
		stderrBuffer.Reset()
		stdout.Reset()
		if err := RunReview(tc.args, &stdout); err != nil {
			t.Fatalf("RunReview status: %v", err)
		}
		if !tc.wantOut && stderrBuffer.Len() != 0 {
			t.Fatalf("expected silent stderr for %v, got %q", tc.args, stderrBuffer.String())
		}
		if tc.wantOut {
			for _, phase := range []string{"repository_identity_resolution=", "snapshot_construction=", "implicit_base_range_derivation=", "predecessor_consumption_ancestry="} {
				if !strings.Contains(stderrBuffer.String(), phase) {
					t.Errorf("missing phase %q in %s", phase, stderrBuffer.String())
				}
			}
		}
	}
}

// The facade must not reserve a larger budget for one operation while every
// other negotiated operation is cut at a smaller one. A bound STATUS performs
// the same repository work as START (identity resolution, snapshot
// construction, base-range derivation, predecessor ancestry), so a smaller
// STATUS budget aborts legitimate candidates on slow hosts while START
// proceeds: that is the reported class in #4655, #5464, #5595, #6304, #6336,
// #6355 and #6391.
func TestReviewFacadeBudgetIsNotReservedForStart(t *testing.T) {
	if reviewFacadeOperationTimeout < 120*time.Second {
		t.Fatalf("shared facade budget = %s, want at least the 120s already granted to review.start alone", reviewFacadeOperationTimeout)
	}
}

// A deadline failure must name the phase it died in even when the operator did
// not opt into the diagnostic, because the reports that reach the tracker carry
// only `cause: context deadline exceeded` and are therefore unactionable.
func TestRunReviewStatusTimeoutCauseCarriesPhaseTimingsWithoutOptIn(t *testing.T) {
	t.Setenv(reviewStatusPhaseTimingsEnvVar, "")
	originalRunner, originalTimeout, originalWriter := reviewFacadeCommandRunner, reviewFacadeOperationTimeout, reviewStatusPhaseTimingsWriter
	var stderrBuffer bytes.Buffer
	reviewStatusPhaseTimingsWriter = &stderrBuffer
	t.Cleanup(func() {
		reviewFacadeCommandRunner, reviewFacadeOperationTimeout, reviewStatusPhaseTimingsWriter = originalRunner, originalTimeout, originalWriter
	})

	reviewFacadeOperationTimeout = 25 * time.Millisecond
	reviewFacadeCommandRunner = func(ctx context.Context, _ []string, _ io.Writer) error {
		defer reviewtransaction.StartStatusPhase(ctx, reviewtransaction.StatusPhaseSnapshotConstruction)()
		<-ctx.Done()
		return ctx.Err()
	}

	var stdout bytes.Buffer
	if err := RunReview([]string{"status", "--contract", ReviewIntegrationContractV1}, &stdout); err == nil {
		t.Fatal("expected timeout error")
	}
	failure := decodeReviewIntegrationFailure(t, stdout.Bytes())
	if failure.Code != "operation_timeout" || failure.Phase != "pre_native" {
		t.Fatalf("unexpected failure: %+v", failure)
	}
	if !strings.Contains(failure.Cause, "status_phase_timings:") || !strings.Contains(failure.Cause, "snapshot_construction=") {
		t.Fatalf("timeout cause must name the measured phase without --phase-timings: %q", failure.Cause)
	}
	if stderrBuffer.Len() != 0 {
		t.Fatalf("stderr must stay silent without --phase-timings, got %q", stderrBuffer.String())
	}
}

func TestRunReviewStatusTimeoutIncludesPhaseTimingsInCause(t *testing.T) {
	originalRunner, originalTimeout, originalWriter := reviewFacadeCommandRunner, reviewFacadeOperationTimeout, reviewStatusPhaseTimingsWriter
	var stderrBuffer bytes.Buffer
	reviewStatusPhaseTimingsWriter = &stderrBuffer
	t.Cleanup(func() {
		reviewFacadeCommandRunner, reviewFacadeOperationTimeout, reviewStatusPhaseTimingsWriter = originalRunner, originalTimeout, originalWriter
	})

	reviewFacadeOperationTimeout = 25 * time.Millisecond
	reviewFacadeCommandRunner = func(ctx context.Context, _ []string, _ io.Writer) error {
		defer reviewtransaction.StartStatusPhase(ctx, reviewtransaction.StatusPhasePredecessorConsumptionAncestry)()
		<-ctx.Done()
		return ctx.Err()
	}

	var stdout bytes.Buffer
	if err := RunReview([]string{"status", "--contract", ReviewIntegrationContractV1, "--phase-timings"}, &stdout); err == nil {
		t.Fatal("expected timeout error")
	}
	f := decodeReviewIntegrationFailure(t, stdout.Bytes())
	if f.Code != "operation_timeout" || f.Phase != "pre_native" || !strings.Contains(f.Cause, "predecessor_consumption_ancestry=") || !strings.Contains(stderrBuffer.String(), "status_phase_timings:") {
		t.Fatalf("unexpected failure: %+v", f)
	}
	for _, unmeasured := range []string{"repository_identity_resolution=[not measured]", "snapshot_construction=[not measured]", "implicit_base_range_derivation=[not measured]"} {
		if !strings.Contains(f.Cause, unmeasured) || !strings.Contains(stderrBuffer.String(), unmeasured) {
			t.Fatalf("expected unmeasured marker %q in cause/stderr", unmeasured)
		}
	}
}
