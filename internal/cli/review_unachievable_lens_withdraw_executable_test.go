package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	jsonschema "github.com/santhosh-tekuri/jsonschema/v6"
)

// renderAnchoredWithdrawStop drives the real lifecycle up to the
// unachievable_lens_slot stop with a resolved executable that is deliberately
// not the bare `gentle-ai` constant, and returns the exact STATUS payload plus
// the typed withdraw binding it carries.
func renderAnchoredWithdrawStop(t *testing.T, resolved string) ([]byte, ReviewUnachievableLensWithdraw) {
	t.Helper()
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	started := startHighRiskCLIReview(t, repo)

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
	return stoppedOutput.Bytes(), (*stopped.NextTransition.UnachievableLensSlots)[0].Withdraw
}

// withdrawStopDocument decodes the emitted STATUS payload into the generic
// document the published schemas validate, so one field can be rewritten
// without disturbing anything else.
func withdrawStopDocument(t *testing.T, payload []byte) map[string]any {
	t.Helper()
	var document map[string]any
	if err := json.Unmarshal(payload, &document); err != nil {
		t.Fatal(err)
	}
	return document
}

func withdrawRow(t *testing.T, document map[string]any) map[string]any {
	t.Helper()
	transition, ok := document["next_transition"].(map[string]any)
	if !ok {
		t.Fatalf("document carries no next_transition: %#v", document["next_transition"])
	}
	slots, ok := transition["unachievable_lens_slots"].([]any)
	if !ok || len(slots) != 1 {
		t.Fatalf("document carries no single declared slot: %#v", transition["unachievable_lens_slots"])
	}
	slot, ok := slots[0].(map[string]any)
	if !ok {
		t.Fatalf("declared slot is not an object: %#v", slots[0])
	}
	withdraw, ok := slot["withdraw"].(map[string]any)
	if !ok {
		t.Fatalf("declared slot carries no withdraw binding: %#v", slot)
	}
	return withdraw
}

func marshalWithdrawDocument(t *testing.T, document map[string]any) []byte {
	t.Helper()
	payload, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	return payload
}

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
	// The same absolute install path the other stops anchor to.
	const resolved = "/opt/gentle-ai/bin/gentle-ai"
	payload, withdraw := renderAnchoredWithdrawStop(t, resolved)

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
	validatePublishedReviewSchema(t, compileWholeNativeStatusSchema(t, "status-v10.schema.json"), payload)
}

// TestReviewStatusV10IsStrictSupersetOfV9ForUnachievableStops pins the three
// relations the version split rests on. status/v10 adds the executable-anchored
// withdraw command; it must not also remove any shape status/v9 admitted, and
// status/v9 must keep rejecting the anchored form on that command alone.
func TestReviewStatusV10IsStrictSupersetOfV9ForUnachievableStops(t *testing.T) {
	const resolved = "/opt/gentle-ai/bin/gentle-ai"
	v9Schema := compileWholeNativeStatusSchema(t, "status-v9.schema.json")
	v10Schema := compileWholeNativeStatusSchema(t, "status-v10.schema.json")
	v9Stop := compileWholeNativeStatusSchema(t, "status-v9.schema.json#/$defs/next_transition")
	v10Stop := compileWholeNativeStatusSchema(t, "status-v10.schema.json#/$defs/next_transition")
	payload, withdraw := renderAnchoredWithdrawStop(t, resolved)

	// status/v9 rejects the anchored envelope on the withdraw command pattern
	// alone: the only field rewritten here is `schema`, so a schema-identity
	// exclusion cannot be what refuses it.
	anchored := withdrawStopDocument(t, payload)
	anchored["schema"] = ReviewIntegrationStatusSchemaV9
	rejected := v9Schema.Validate(anchored)
	if rejected == nil {
		t.Fatalf("status/v9 accepted the anchored withdraw command %q", withdraw.Command)
	}
	message := rejected.Error()
	if !strings.Contains(message, "/next_transition/unachievable_lens_slots/0/withdraw/command") {
		t.Fatalf("status/v9 rejected the anchored envelope outside the withdraw command: %s", message)
	}
	if !strings.Contains(message, "^gentle-ai review capture-unachievable ") {
		t.Fatalf("status/v9 rejected the anchored envelope for a reason other than the withdraw command pattern: %s", message)
	}
	if strings.Contains(message, "at '/schema'") {
		t.Fatalf("status/v9 rejected the anchored envelope on its schema identity instead of the withdraw pattern: %s", message)
	}

	// The shape status/v9 admits through its generic chain -- an unachievable
	// stop that declares no slot at all -- stays admitted by both versions, so
	// status/v10 is a superset rather than a replacement.
	bare := map[string]any{"kind": "stop", "reason_code": "unachievable_lens_slot"}
	if err := v9Stop.Validate(bare); err != nil {
		t.Fatalf("status/v9 rejected the slotless unachievable stop: %v", err)
	}
	if err := v10Stop.Validate(bare); err != nil {
		t.Fatalf("status/v10 rejected the slotless unachievable stop that status/v9 admits: %v", err)
	}
	// Control: an unrelated slotless stop still routes through the chained v9
	// branch of status/v10, so the new branch did not capture the whole kind.
	if err := v10Stop.Validate(map[string]any{"kind": "stop", "reason_code": "native_stop_required"}); err != nil {
		t.Fatalf("status/v10 rejected an unrelated slotless stop: %v", err)
	}
	// Control: the v9 rule for a declared slot survives. A command that names
	// neither the bare tool nor an executable token is refused by both, so
	// status/v10 did not widen the command to anything that carries the text.
	for _, schema := range []struct {
		name string
		stop *jsonschema.Schema
	}{{name: "status/v9", stop: v9Stop}, {name: "status/v10", stop: v10Stop}} {
		slots := withdrawStopDocument(t, payload)
		withdrawRow(t, slots)["command"] = "gentle-ai capture-unachievable --withdraw=true"
		if err := schema.stop.Validate(slots["next_transition"]); err == nil {
			t.Fatalf("%s admitted a withdraw command that is neither the bare tool name nor an executable token", schema.name)
		}
	}

	// Premise of the disjointness: a declared slot cannot travel through the
	// status/v5 chain at all, so a slot payload reaches status/v9 only through
	// the status/v7 branch, the one that requires the bare `gentle-ai` command.
	withSlots := withdrawStopDocument(t, payload)
	if err := compileWholeNativeStatusSchema(t, "status-v5.schema.json#/$defs/next_transition").Validate(withSlots["next_transition"]); err == nil {
		t.Fatal("the status/v5 chain admitted a stop that declares unachievable_lens_slots, so the status/v7 branch is not their only route")
	}

	// The producer's own bare-tool fallback -- managedAssetsContinuationExecutable
	// returns `gentle-ai` when it cannot resolve an identity -- keeps validating,
	// now through the chained v9 branch of status/v10.
	bareTool := withdrawStopDocument(t, payload)
	withdrawRow(t, bareTool)["command"] = "gentle-ai" + strings.TrimPrefix(withdraw.Command, resolved)
	if command := withdrawRow(t, bareTool)["command"].(string); !strings.HasPrefix(command, "gentle-ai review capture-unachievable ") {
		t.Fatalf("bare-tool withdraw command = %q, want the pre-fix tool name with the identical arguments", command)
	}
	validatePublishedReviewSchema(t, v10Schema, marshalWithdrawDocument(t, bareTool))
	bareTool["schema"] = ReviewIntegrationStatusSchemaV9
	validatePublishedReviewSchema(t, v9Schema, marshalWithdrawDocument(t, bareTool))
}
