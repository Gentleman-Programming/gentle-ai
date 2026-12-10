package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// TestReviewCaptureUnachievableWithdrawBindingAnchorsResolvedExecutable is the
// behavior-first regression for issue #5698. Reproduction: a relay running an
// install that is not on PATH reads the withdraw binding from an
// `unachievable_lens_slot` stop and pastes it verbatim, but that binding was
// assembled from the bare `gentle-ai` constant while every other stop anchors
// its continuation to the executable the caller actually runs
// (managedAssetsContinuationExecutable, exactly as the correction-release
// `review abandon` continuation does). The printed retraction therefore did
// not resolve on that install. The test pins the resolved executable onto the
// rendered withdraw command, and keeps the rest of the command byte-identical.
func TestReviewCaptureUnachievableWithdrawBindingAnchorsResolvedExecutable(t *testing.T) {
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	started := startHighRiskCLIReview(t, repo)

	// A resolved executable that is deliberately not the bare `gentle-ai`
	// constant: the same absolute install path the other stops anchor to.
	const resolved = "/opt/gentle-ai/bin/gentle-ai"
	previousPath := reviewManagedAssetsExecutablePath
	reviewManagedAssetsExecutablePath = func() (string, error) { return resolved, nil }
	t.Cleanup(func() { reviewManagedAssetsExecutablePath = previousPath })

	var pendingOutput bytes.Buffer
	if err := RunReview([]string{
		"status", "--cwd", repo, "--lineage", started.LineageID,
		"--contract", ReviewIntegrationContractV2, "--next-transition",
	}, &pendingOutput); err != nil {
		t.Fatalf("STATUS --next-transition before capture: %v\n%s", err, pendingOutput.String())
	}
	var before ReviewTargetStatusResult
	decodeStrictReviewJSON(t, pendingOutput.Bytes(), &before)
	if before.NextTransition == nil || before.NextTransition.Collect == nil || len(before.NextTransition.Collect.Inputs) == 0 {
		t.Fatalf("STATUS before capture = %#v, want a collect offer", before.NextTransition)
	}
	pending := before.NextTransition.Collect.Inputs[0]
	if pending.ArtifactSubject == nil || pending.ArtifactSubject.SubjectHash == "" {
		t.Fatalf("pending collect input carries no artifact subject: %#v", pending)
	}

	// The host declares the offered slot unachievable, the way the existing
	// fixture does, so STATUS stops with the recoverable withdraw binding.
	var captureOutput bytes.Buffer
	if err := RunReview([]string{
		"capture-unachievable", "--cwd", repo,
		"--lineage", reviewTransitionArgumentValue(t, pending, "lineage"),
		"--target", reviewTransitionArgumentValue(t, pending, "target"),
		"--expected-revision", reviewTransitionArgumentValue(t, pending, "expected-revision"),
		"--request-hash", pending.ArtifactSubject.SubjectHash,
		"--reason", "relay_transport_bound_exceeded",
	}, &captureOutput); err != nil {
		t.Fatalf("review capture-unachievable: %v\n%s", err, captureOutput.String())
	}

	var stoppedOutput bytes.Buffer
	if err := RunReview([]string{
		"status", "--cwd", repo, "--lineage", started.LineageID,
		"--contract", ReviewIntegrationContractV2, "--next-transition",
	}, &stoppedOutput); err != nil {
		t.Fatalf("STATUS --next-transition after capture: %v\n%s", err, stoppedOutput.String())
	}
	var stopped ReviewTargetStatusResult
	decodeStrictReviewJSON(t, stoppedOutput.Bytes(), &stopped)
	if stopped.NextTransition == nil || stopped.NextTransition.ReasonCode != "unachievable_lens_slot" ||
		stopped.NextTransition.UnachievableLensSlots == nil || len(*stopped.NextTransition.UnachievableLensSlots) != 1 {
		t.Fatalf("STATUS after capture-unachievable = %#v, want the unachievable_lens_slot stop carrying one declared slot", stopped.NextTransition)
	}
	withdraw := (*stopped.NextTransition.UnachievableLensSlots)[0].Withdraw

	// The behavior the issue names: the retraction runs the executable the
	// caller actually runs, exactly like every other stop's continuation.
	if !strings.HasPrefix(withdraw.Command, resolved+" review capture-unachievable ") {
		t.Fatalf("withdraw command = %q, want it anchored to the resolved executable %q like every other stop", withdraw.Command, resolved)
	}
	// And nothing else about the command moved: same verb, same arguments in
	// the same order, all of them still literal argv tokens.
	wantCommand := resolved + " review capture-unachievable"
	for _, argument := range withdraw.Arguments {
		wantCommand += " " + argument.Token
	}
	if withdraw.Command != wantCommand {
		t.Fatalf("withdraw command = %q, want %q (arguments unchanged in order and content)", withdraw.Command, wantCommand)
	}
	if len(withdraw.Arguments) == 0 || withdraw.Arguments[len(withdraw.Arguments)-1].Token != "--withdraw=true" {
		t.Fatalf("withdraw arguments = %#v, want the trailing --withdraw=true", withdraw.Arguments)
	}

	// The version bump behind that change stays compatible in both directions:
	// the exact break this stop now declares validates against the version it
	// declares, while the same stop as status/v9 rendered it -- bare tool name
	// -- still validates against status/v9, and is what status/v10 rejects.
	v10Schema := compileWholeNativeStatusSchema(t, "status-v10.schema.json")
	validatePublishedReviewSchema(t, v10Schema, stoppedOutput.Bytes())
	var stoppedDocument map[string]any
	if err := json.Unmarshal(stoppedOutput.Bytes(), &stoppedDocument); err != nil {
		t.Fatal(err)
	}
	withdrawRow := stoppedDocument["next_transition"].(map[string]any)["unachievable_lens_slots"].([]any)[0].(map[string]any)["withdraw"].(map[string]any)
	withdrawRow["command"] = "gentle-ai" + strings.TrimPrefix(withdraw.Command, resolved)
	stoppedDocument["schema"] = ReviewIntegrationStatusSchemaV9
	olderPayload, err := json.Marshal(stoppedDocument)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(withdrawRow["command"].(string), "gentle-ai review capture-unachievable ") {
		t.Fatalf("older payload command = %q, want the bare tool name with the identical arguments", withdrawRow["command"])
	}
	validatePublishedReviewSchema(t, compileWholeNativeStatusSchema(t, "status-v9.schema.json"), olderPayload)
	var olderDocument any
	if err := json.Unmarshal(olderPayload, &olderDocument); err != nil {
		t.Fatal(err)
	}
	if err := v10Schema.Validate(olderDocument); err == nil {
		t.Fatal("status/v10 accepted the pre-fix bare-tool withdraw command")
	}
}
