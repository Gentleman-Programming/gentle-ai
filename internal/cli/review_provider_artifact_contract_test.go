package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/reviewtransaction"
)

func TestReviewProviderArtifactV1ContractsArePinned(t *testing.T) {
	root := filepath.Join("..", "..", "contracts", "review-integration", "v1")
	// issue #5255: v1 handle/repository_context patterns now admit both the
	// rctx2_ handle every current START/STATUS envelope emits and the historical
	// rctx1_ handle the Go transport still decodes. Deliberate, not drift.
	want := map[string]string{
		"fixtures/capabilities-v1.4.fixture.json": "84e0db457b76b97b35c2be772dfc647f9eab66810ea98f64fed85645c3c266ba",
		"fixtures/consent.fixture.json":           "b95d02fb3468cc7c017380f7193aff86691a47cbe3879eddb0092893d7b8bb5b",
		"fixtures/start.fixture.json":             "3b963b221cd1560eb8872cbabbb5407096f593ced2f13eb9cb06eb61e4cca4d1",
		// issue #2659: start-v2/status-v2 embed a freshly minted target_identity,
		// and the purified identity domain legitimately changed that hash for
		// every new snapshot. Deliberate, not drift.
		"fixtures/start-v2.fixture.json":         "2699660832c0d944184d5d314f08774ab9a02f5b8a7a4c2a07983440e0e346ad",
		"fixtures/status.fixture.json":           "a1f28b7d5351e000aca5238ed6348a0838fe2c0e64ce894ebcd8b43851063ff6",
		"fixtures/status-v2.fixture.json":        "ff3690a9e716c9fa48e3c26a67047f9b4ce4c3cce8391a240dbe9834bd4e13ee",
		"fixtures/status-ambiguous.fixture.json": "ee695fd58ba72adfb3b51dfd16432a177498173a45bfcb594d6bdc53bfa32e6e",
		"fixtures/status-corrupted.fixture.json": "4cfc0048c28a39cec8a32fecfaad66e56e5c1248263ceb4ce66b6717981880b2",
		"fixtures/status-recover.fixture.json":   "ad814f34f438583fdf699cd5ce95ab7cd0700de9b21a4d1ed79207de9c463dfc",
		"fixtures/status-unrelated.fixture.json": "deab36c877ced3c9b480ca33724c10d88f75c761d6426fa14be850345122891d",
		"schemas/admitted-result.schema.json":    "7796e8dbba331434594108c902dfab7ec46f691fa447a9259a78f2448111b0de",
		"schemas/artifact-subject.schema.json":   "f7dcd934e27e8f3735a37f3d0ec8048dd8ccc1811b9df61124a1dcbf8a03f40e",
		"schemas/capabilities-v1.4.schema.json":  "926b61c8ac0f870f09214f6bd8af1b035c5b72f14f0b83c0d4a7bdbb277f5447",
		"schemas/result-artifact.schema.json":    "91296bd2c261fd2fe03bffd63efe58badd4927e0d0d8480cd4213f651ecacdf6",
		"schemas/start.schema.json":              "736b5579b8943a686f141d9aeb81823739844b3f683e1ea59758bbbbb6e50660",
		// Frozen v1 START artifacts do not project the v3 replay or retired
		// stale-burn fields.
		//
		// rdd-risk-gated S15: the risk reason enums admit the dangerous_sink
		// code and signal the classifier already publishes. Deliberate, not drift.
		//
		// rdd-risk-gated S14: the risk reason enums admit the agent_escalation
		// code and signal START publishes for --escalate-item. Deliberate, not drift.
		"schemas/start-v2.schema.json":             "0e5667ff9d396f3ecaa20f90b8223174701c23741d80a07c5b713e4bb18df5bb",
		"schemas/status.schema.json":               "98274aa65b2dd57c4272c39e5307c4abd4f14360c12257db4a3b0f5dc81cfa13",
		"schemas/status-v2.schema.json":            "7c51627d133592839ba4afa860b358b68109afd5f70ee998cd421f563201b23e",
		"schemas/transition-execution.schema.json": "d7cd641db6a7d9396df128f207da2823e646d0e8ea9a648a2e3876845718ef27",
	}
	for name, expected := range want {
		payload, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256(payload)
		if actual := hex.EncodeToString(digest[:]); actual != expected {
			t.Fatalf("%s digest = %s, want %s", name, actual, expected)
		}
	}
}

func TestReviewProviderArtifactV20ContractsArePinned(t *testing.T) {
	root := filepath.Join("..", "..", "contracts", "review-integration", "v2")
	want := map[string]string{
		"fixtures/capabilities.fixture.json": "8d5e1a8491db1a5a2f6329e8c1d5cd210dd175e0525ff4d51fa914351d2fcf08",
		"fixtures/consent.fixture.json":      "66a3a9d7d3fe1b8956739616f333f8e38c2515bf8e0030e65f5213b415d48ad2",
		// issue #3922 / #4199 / gentle-pi#543: the native-git reviewer_result
		// collect input no longer inlines changed_path_manifest -- it is
		// already committed to by artifact_subject.changed_path_manifest_sha256
		// -- so this fixture legitimately dropped that array. Deliberate, not
		// drift.
		"fixtures/status.fixture.json":     "3fc2539d5bcaa8dc3ed650ba7f5e8915856a3d9f8caf1cfcb1b0354ecacbe0f8",
		"schemas/capabilities.schema.json": "df1d1d36bfb8b7816d3eb1c44c1350b4a36e27ac321922963add9dd25ed5a1a2",
		"schemas/consent.schema.json":      "b2b4465338497f11927de91cb2e5da12b6cb4a1039afe05aebe1abbf53b21858",
		"schemas/status.schema.json":       "3b257b417270744061dc943a97537e253e36e34de4591b0400e3c38ea3efde80",
	}
	for name, expected := range want {
		payload, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256(payload)
		if actual := hex.EncodeToString(digest[:]); actual != expected {
			t.Fatalf("%s digest = %s, want %s", name, actual, expected)
		}
	}
}

func TestReviewProviderArtifactV21ContractsArePinned(t *testing.T) {
	root := filepath.Join("..", "..", "contracts", "review-integration", "v2")
	want := map[string]string{
		"fixtures/capabilities-v2.1.fixture.json": "96d157898c2bed6d028203999c081fcbb7992fb91a61f27b7eaab80c95245bd6",
		// issue #2659: consent-v3 embeds a freshly minted target_identity;
		// the purified identity domain legitimately changed that hash.
		// Deliberate, not drift.
		"fixtures/consent-v3.fixture.json":      "9b2f173bc35ac985ab07e3d97cba1d5a9f2cb6e25162addc03a78858b7deb081",
		"schemas/capabilities-v2.1.schema.json": "95d2b8b46e9be6e6fbc874fc763029cb7994951336c8974dc1694834d64bf06e",
		// Cross-lane battery conformance fix: the schema pinned the choice
		// invocations to `--agent claude-code`, but the live emitter omits the
		// agent token when the caller declared no runtime (the pinned fixture
		// itself carries no --agent), and #2676 binds the declared runtime
		// (claude-code, opencode, codex) when there is one. The schema now
		// follows the emitter. The agent enum also admits "pi": the Pi host
		// relay drives consent with its own declared runtime identity, which
		// the emitter legitimately publishes once the relay handshake is
		// declared. Deliberate, not drift.
		"schemas/consent-v3.schema.json": "f56b1809c1bff21713795ef37a095c6ecfdbbb3cf928bcf604b8d5f33be3dea5",
		"schemas/status.schema.json":     "3b257b417270744061dc943a97537e253e36e34de4591b0400e3c38ea3efde80",
	}
	for name, expected := range want {
		payload, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256(payload)
		if actual := hex.EncodeToString(digest[:]); actual != expected {
			t.Fatalf("%s digest = %s, want %s", name, actual, expected)
		}
	}
}

func TestReviewProviderArtifactV25StatusContractsArePinned(t *testing.T) {
	root := filepath.Join("..", "..", "contracts", "review-integration", "v2")
	want := map[string]string{
		"fixtures/status-v5.fixture.json": "da401836833192a400493787b256b5f19b3a5ec5fd325ad45d8dcaeadfeea81e",
		// Cross-lane battery conformance fix: live negotiated STATUS publishes
		// the top-level repository_context reference (review_status_contract.go's
		// ReviewTargetStatusResult, populated since the recovered-units merges),
		// which the schema did not admit; and targeted_validation_required also
		// arrives as the provider-task (external.run_provider_role) and pi
		// host-relay (review.capture-validation) shapes, which the schema
		// rejected as missing the generic submission; and the negotiated-route
		// disposition preview (ReviewRepairDispositionProviderInputs) is real
		// optional emitter output the strict schema must admit; and the pi
		// host-relay materialize path renders the reviewer_result collect
		// input with a capture-result submission descriptor, which the
		// submission oneOf and the no-submission allOf rule both rejected.
		// Deliberate, not drift.
		//
		// issue #3922 / #4199 / gentle-pi#543: the review.capture-result `then`
		// clause no longer requires changed_path_manifest -- it stays an
		// allowed property, but the native-git transport no longer needs to
		// inline it since artifact_subject.changed_path_manifest_sha256 already
		// commits to it. Deliberate, not drift.
		//
		// rdd-risk-gated S15: the risk reason enums admit the dangerous_sink
		// code and signal the classifier already publishes. Deliberate, not drift.
		//
		// rdd-risk-gated S14: the risk reason enums admit the agent_escalation
		// code and signal START publishes for --escalate-item. Deliberate, not drift.
		"schemas/start.schema.json":     "05271848b0619c73f4a9a66b5a1ad1d04d2bf975c9c91ffcd63749981a56c300",
		"schemas/status-v5.schema.json": "8f6d05bd4ed64abc765bd7ce9ae8bed0470448cd260fc0a94dc5929b88f42a18",
	}
	for name, expected := range want {
		payload, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256(payload)
		if actual := hex.EncodeToString(digest[:]); actual != expected {
			t.Fatalf("%s digest = %s, want %s", name, actual, expected)
		}
	}
}

// TestReviewProviderArtifactV23StartContractsArePinned pins the artifacts the
// start/v4 continuation work first published (issue #3894): the start-v4
// envelope with its provider-issued reviewing STATUS re-entry, and the v2.3
// capabilities advertisement that names it.
func TestReviewProviderArtifactV23StartContractsArePinned(t *testing.T) {
	root := filepath.Join("..", "..", "contracts", "review-integration", "v2")
	want := map[string]string{
		"fixtures/capabilities-v2.3.fixture.json": "ed5fb324791eec28287c621f19dffd69323120f61ce537e7b329fc018a29fe42",
		"fixtures/start-v4.fixture.json":          "639a6e78b40cb5e000ec15265fd444c243e28594035c7d376c378142162bfb02",
		// rdd-risk-gated S14 (A3): the feature_name enum admits
		// start_agent_escalation and start_request_context, which capabilities
		// v2.6 advertises for review start --escalate-item/--escalate-reason and
		// --request-context; the v2.3 optional count stays exactly 15, so v2.3
		// through v2.5 advertisements are unchanged. Deliberate, not drift.
		// rdd-risk-gated S17: the same enum admits start_options_preflight,
		// which capabilities v2.6 advertises for the STATUS preflight of those
		// two START inputs; the v2.3 optional count still stays exactly 15.
		// Deliberate, not drift.
		// verify-always-rdd-high S8: the same enum admits start_lens_selection,
		// which capabilities v2.6 advertises for START and STATUS --lenses;
		// the v2.3 optional count still stays exactly 15. Deliberate, not drift.
		"schemas/capabilities-v2.3.schema.json": "c1bc328459af44233943dd7f9414cd3d9bc95079d14f4a732a8719a17cb849e4",
		// rdd-risk-gated S15: the risk reason enums admit the dangerous_sink
		// code and signal the classifier already publishes. Deliberate, not drift.
		//
		// rdd-risk-gated S14: the risk reason enums admit the agent_escalation
		// code and signal START publishes for --escalate-item. Deliberate, not drift.
		//
		// issues #5136/#4516: the handle also admits the sealed rctx3 shape
		// OpenCode hosts receive; rctx1/rctx2 are unchanged. Deliberate, not
		// drift.
		"schemas/start-v4.schema.json": "28efd5a6545cc72de2f978565af3bfe74098bcded3999f1738fe14308fcd121d",
	}
	for name, expected := range want {
		payload, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256(payload)
		if actual := hex.EncodeToString(digest[:]); actual != expected {
			t.Fatalf("%s digest = %s, want %s", name, actual, expected)
		}
	}
}

func TestReviewProviderArtifactV24IntendedUntrackedContractsArePinned(t *testing.T) {
	root := filepath.Join("..", "..", "contracts", "review-integration", "v2")
	want := map[string]string{
		"schemas/capabilities-v2.4.schema.json": "fc4d55dbad6b19cc4c289e8ed94bd1839800ca2892e449640459b668e0c7b0b5",
		// Issue #4821: an absolute document ID restores sibling $ref resolution;
		// the wire envelope identity remains unchanged. Deliberate, not drift.
		//
		// Issue #4311: intended_untracked publishes the string representation the
		// sole implementation authority decodes (`[]string`, one repo-relative
		// path per entry), not the changed-path objects the schema used to
		// advertise. Deliberate, not drift.
		"schemas/intended-untracked-selection.schema.json": "ba58b45bd641ee9ae662832cc054273b38b32cb253c2940a596bd26a3b2dc2ed",
		"schemas/status-v6.schema.json":                    "0aa731e4d3961d678b4e51a6be0af93f2de82a4a326c3366e2fbe6a3e687236c",
	}
	for name, expected := range want {
		payload, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256(payload)
		if actual := hex.EncodeToString(digest[:]); actual != expected {
			t.Fatalf("%s digest = %s, want %s", name, actual, expected)
		}
	}
}

// TestReviewProviderArtifactConformanceSchemasArePinned pins the schemas the
// cross-lane battery conformance work first published: the delivery gate
// result (gentle-ai.review-gate-result/v1) and the OpenCode provider-role
// capture acknowledgement (gentle-ai.opencode-review-provider-role/v1). Both
// envelopes already shipped on the wire; only their published schemas are new.
func TestReviewProviderArtifactConformanceSchemasArePinned(t *testing.T) {
	root := filepath.Join("..", "..", "contracts", "review-integration", "v2")
	want := map[string]string{
		"schemas/gate-result.schema.json": "afe5e2a030fae9949305811bcac0a6dbc8b4f28802fa61d1e31e58e895f9fcae",
		// issues #4223/#4226/#4453: last-event-closure publishes rejected
		// targeted-validator evidence, terminal escalation, and complete admitted
		// reviewer results before acknowledgement. Deliberate, not drift.
		"schemas/last-event-closure.schema.json": "d0fa6e52fbe0cf22862ac0ab31f76996885dd9454b5dbe70eca17e7416af5d56",
		// issue #3894: start/v4 publishes the reviewing status continuation, so
		// transition-execution gains the start_status_execution definition it
		// references. Deliberate, not drift.
		// issue #3932: start_status_execution carries the opaque
		// repository-context row, so a foreign process cwd fails closed.
		// issues #5136/#4516: the repository-context row also admits the
		// sealed rctx3 shape OpenCode hosts receive.
		"schemas/transition-execution.schema.json":   "fcddf353a243d0e6d6553742e8c180c71a110465d9676f74b149f26b9e3cffd8",
		"schemas/opencode-provider-role.schema.json": "c6b9f216f89c044f8e844b55e7200114850cfbc16642bca0677f30a399d8aa9b",
	}
	for name, expected := range want {
		payload, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256(payload)
		if actual := hex.EncodeToString(digest[:]); actual != expected {
			t.Fatalf("%s digest = %s, want %s", name, actual, expected)
		}
	}
}

// TestReviewProviderArtifactStatusV7ContractsArePinned pins the schemas issue
// #4040's fix first published: status/v7, which publishes
// eligible_untracked_inventory unconditionally at the top level, and
// capabilities-v2.5, which advertises status/v7 (design decision 5).
func TestReviewProviderArtifactStatusV7ContractsArePinned(t *testing.T) {
	root := filepath.Join("..", "..", "contracts", "review-integration", "v2")
	want := map[string]string{
		// issue #3928: the root action enum gained "collect" and "execute", the
		// v7 envelope's projection of a live transaction whose next_transition
		// is mandatory. Deliberate, not drift.
		//
		// issues #3299, #4170: a stale managed-asset digest now fails STATUS's
		// own preflight, before a START is ever offered, as a typed
		// managed_assets_outdated "stop" that carries the exact
		// candidate-preserving `gentle-ai sync` continuation (see
		// failure.schema.json#/$defs/managed_assets_continuation). Deliberate,
		// not drift.
		// issue #3442: next_transition gained a third oneOf branch for the
		// unachievable_lens_slot stop, carrying one unachievable_lens_slots
		// entry per declared slot (lens, subject_hash, reason, and the exact
		// review.capture-unachievable --withdraw=true command), so a
		// restarted orchestrator that lost the pre-stop collect offer can
		// still recover the binding its withdraw needs. Deliberate, not drift.
		//
		// issue #4226: status/v7 documents the CompactEscalationEvidence contract
		// on terminal escalation. Deliberate, not drift.
		"schemas/status-v7.schema.json":         "277abd6aed05ff7358fc32374bf524c9c3d10d3760d42c68c4e8a235e2f86968",
		"schemas/capabilities-v2.5.schema.json": "9fcdb1717a54bcd4f73d4dee1283d9ec2f27cccbb5d54804ee8b40a6ed2db553",
	}
	for name, expected := range want {
		payload, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256(payload)
		if actual := hex.EncodeToString(digest[:]); actual != expected {
			t.Fatalf("%s digest = %s, want %s", name, actual, expected)
		}
	}
}

// TestReviewProviderArtifactStatusV10ContractsArePinned pins the status schema
// issue #5698 first published: status/v10 keeps every status/v9 rule and
// re-declares only the unachievable_lens_slot stop, whose withdraw command is
// now anchored to the executable the caller runs -- the same identity every
// other stop's continuation carries -- instead of the canonical `gentle-ai`
// tool name alone. It is a strict superset of status/v9: the chained branch is
// unrestricted, so a slotless unachievable stop and the producer's bare-tool
// fallback keep validating, and the new branch excludes the bare form so the
// two branches never both match. status/v7, /v8 and /v9 are unchanged, so their
// digests stay exactly as pinned above. Deliberate, not drift.
func TestReviewProviderArtifactStatusV10ContractsArePinned(t *testing.T) {
	root := filepath.Join("..", "..", "contracts", "review-integration", "v2")
	want := map[string]string{
		"schemas/status-v10.schema.json": "7170aa4c28519e28951abd8f33f1781e55c909bad166960cca4df93062e98061",
	}
	for name, expected := range want {
		payload, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256(payload)
		if actual := hex.EncodeToString(digest[:]); actual != expected {
			t.Fatalf("%s digest = %s, want %s", name, actual, expected)
		}
	}
}

// TestManagedAssetsContinuationSchemaRuleIsExercised is the RED-first proof
// for the corroborated review finding on #3299/#4170: failure.schema.json's
// if/then rule tying `continuation` to `code: managed_assets_outdated` (and
// forbidding it on every other code), and status-v9.schema.json's dedicated
// oneOf branch for the same reason code, were published without ever
// validating a real produced envelope against either rule in either
// direction. It exercises both published schemas against three shapes each:
// the real envelope a stale managed-asset digest produces (must pass), the
// same envelope with `continuation` stripped (must fail the rule), and the
// same envelope with `continuation` attached to an unrelated code/reason
// (must fail the rule).
func TestManagedAssetsContinuationSchemaRuleIsExercised(t *testing.T) {
	home, repo := reviewEnabledHome(t), initReviewCLIRepo(t)
	writeReviewStartCandidate(t, repo, "docs/schema-rule.md", "# Candidate\n", 0o644)
	staleManagedReviewerAssets(t, home)

	// --- failure.schema.json, exercised against the real START preflight failure ---
	var startOutput bytes.Buffer
	if err := RunReview(boundNegotiatedStartArgs(t, []string{
		"start", "--contract", ReviewIntegrationContractV2, "--cwd", repo, "--agent", "opencode", "--consent", "granted",
	}), &startOutput); err == nil {
		t.Fatalf("stale managed assets START succeeded: %s", startOutput.String())
	}
	failureSchema := compileWholePublishedReviewSchema(t, "v2", "failure.schema.json")

	var failureDoc map[string]any
	if err := json.Unmarshal(startOutput.Bytes(), &failureDoc); err != nil {
		t.Fatal(err)
	}
	if failureDoc["code"] != "managed_assets_outdated" || failureDoc["continuation"] == nil {
		t.Fatalf("baseline stale managed assets failure = %#v", failureDoc)
	}

	// (a) the real envelope validates.
	validatePublishedReviewSchema(t, failureSchema, startOutput.Bytes())

	// (b) the same envelope with continuation removed must fail: the code
	// still claims managed_assets_outdated, and the rule requires it.
	withoutContinuation := decodeJSONObjectCopy(t, startOutput.Bytes())
	delete(withoutContinuation, "continuation")
	if err := failureSchema.Validate(withoutContinuation); err == nil {
		t.Fatal("failure.schema.json accepted a managed_assets_outdated code with no continuation")
	}

	// (c) the same continuation attached to an unrelated code must fail: the
	// rule's "else" branch forbids continuation on every other code.
	unrelatedCode := decodeJSONObjectCopy(t, startOutput.Bytes())
	unrelatedCode["code"] = "invalid_request"
	if err := failureSchema.Validate(unrelatedCode); err == nil {
		t.Fatal("failure.schema.json accepted a continuation on an unrelated failure code")
	}
	for _, command := range []string{
		"'/tmp/gentle\nai' sync --agent opencode",
		"\"C:\\\\gentle\r-ai.exe\" sync --agent opencode",
	} {
		multilineCommand := decodeJSONObjectCopy(t, startOutput.Bytes())
		multilineContinuation := multilineCommand["continuation"].(map[string]any)
		multilineContinuation["command"] = command
		if err := failureSchema.Validate(multilineCommand); err == nil {
			t.Fatalf("failure.schema.json accepted multiline continuation command %q", command)
		}
	}

	// --- status-v10.schema.json, exercised against the real STATUS stop transition ---
	var stopOutput bytes.Buffer
	if err := RunReview([]string{
		"status", "--cwd", repo, "--contract", ReviewIntegrationContractV2, "--agent", "opencode", "--next-transition",
	}, &stopOutput); err != nil {
		t.Fatalf("stale managed assets STATUS: %v\n%s", err, stopOutput.String())
	}
	statusV10Schema := compileWholeNativeStatusSchema(t, "status-v10.schema.json")

	statusDoc := decodeJSONObjectCopy(t, stopOutput.Bytes())
	nextTransition, ok := statusDoc["next_transition"].(map[string]any)
	if !ok || nextTransition["kind"] != "stop" || nextTransition["reason_code"] != "managed_assets_outdated" || nextTransition["continuation"] == nil {
		t.Fatalf("baseline stale managed assets STATUS next_transition = %#v", statusDoc["next_transition"])
	}

	// (a) the real envelope validates.
	validatePublishedReviewSchema(t, statusV10Schema, stopOutput.Bytes())

	// (b) the same stop with continuation removed must fail: nothing else in
	// the oneOf admits a managed_assets_outdated stop without it.
	withoutStopContinuation := decodeJSONObjectCopy(t, stopOutput.Bytes())
	withoutTransition := decodeJSONObjectCopy(t, stopOutput.Bytes())["next_transition"].(map[string]any)
	delete(withoutTransition, "continuation")
	withoutStopContinuation["next_transition"] = withoutTransition
	if err := statusV10Schema.Validate(withoutStopContinuation); err == nil {
		t.Fatal("status-v10.schema.json accepted a managed_assets_outdated stop with no continuation")
	}

	// (c) the same continuation attached to an unrelated reason code (still a
	// stop, e.g. rdd_disabled) must fail both oneOf branches: the generic one
	// forbids the extra continuation property, and the dedicated one requires
	// reason_code const managed_assets_outdated.
	unrelatedReason := decodeJSONObjectCopy(t, stopOutput.Bytes())
	unrelatedTransition := decodeJSONObjectCopy(t, stopOutput.Bytes())["next_transition"].(map[string]any)
	unrelatedTransition["reason_code"] = "rdd_disabled"
	unrelatedReason["next_transition"] = unrelatedTransition
	if err := statusV10Schema.Validate(unrelatedReason); err == nil {
		t.Fatal("status-v10.schema.json accepted a continuation attached to an unrelated stop reason code")
	}
	for _, command := range []string{
		"'/tmp/gentle\nai' sync --agent opencode",
		"\"C:\\\\gentle\r-ai.exe\" sync --agent opencode",
	} {
		multilineCommand := decodeJSONObjectCopy(t, stopOutput.Bytes())
		multilineTransition := multilineCommand["next_transition"].(map[string]any)
		multilineContinuation := multilineTransition["continuation"].(map[string]any)
		multilineContinuation["command"] = command
		if err := statusV10Schema.Validate(multilineCommand); err == nil {
			t.Fatalf("status-v10.schema.json accepted multiline continuation command %q", command)
		}
	}
}

// decodeJSONObjectCopy decodes payload into a fresh map[string]any, so a
// caller can mutate one field without aliasing any other test's copy of the
// same bytes.
func decodeJSONObjectCopy(t *testing.T, payload []byte) map[string]any {
	t.Helper()
	var document map[string]any
	if err := json.Unmarshal(payload, &document); err != nil {
		t.Fatal(err)
	}
	return document
}

func TestReviewProviderArtifactSchemasAreStrictAndBound(t *testing.T) {
	root := filepath.Join("..", "..", "contracts", "review-integration", "v1", "schemas")
	tests := []struct {
		name string
		id   string
	}{
		{name: "artifact-subject.schema.json", id: "https://gentle-ai.dev/contracts/review-integration/v1/schemas/artifact-subject.schema.json"},
		{name: "admitted-result.schema.json", id: "https://gentle-ai.dev/contracts/review-integration/v1/schemas/admitted-result.schema.json"},
		{name: "correction-plan-request.schema.json", id: reviewtransaction.CorrectionPlanRequestSchemaID},
		{name: "result-artifact-v2.schema.json", id: "https://gentle-ai.dev/contracts/review-integration/v1/schemas/result-artifact-v2.schema.json"},
		{name: "start-v2.schema.json", id: ReviewIntegrationStartSchemaIDV2},
		{name: "status-v2.schema.json", id: ReviewIntegrationStatusSchemaIDV2},
		{name: "transition-execution.schema.json", id: "https://gentle-ai.dev/contracts/review-integration/v1/schemas/transition-execution.schema.json"},
		{name: "authority-repair-assessment.schema.json", id: reviewtransaction.AuthorityRepairAssessmentSchemaID},
		{name: "repair.schema.json", id: ReviewIntegrationRepairSchemaID},
	}
	documents := make(map[string]map[string]any, len(tests))
	for _, tt := range tests {
		payload, err := os.ReadFile(filepath.Join(root, tt.name))
		if err != nil {
			t.Fatal(err)
		}
		var schema map[string]any
		if err := json.Unmarshal(payload, &schema); err != nil {
			t.Fatal(err)
		}
		if schema["$schema"] != "https://json-schema.org/draft/2020-12/schema" || schema["$id"] != tt.id || schema["additionalProperties"] != false {
			t.Fatalf("%s header = %#v", tt.name, schema)
		}
		documents[tt.name] = schema
	}

	artifact := documents["result-artifact-v2.schema.json"]
	artifactRequired := schemaStringArray(t, artifact["required"])
	for _, field := range []string{"subject_hash", "admission_decision"} {
		if !slices.Contains(artifactRequired, field) {
			t.Fatalf("result artifact v2 omits required %q: %v", field, artifactRequired)
		}
	}
	if artifact["oneOf"] == nil {
		t.Fatal("result artifact v2 does not require exactly one provider-owned locator")
	}

	start := documents["start-v2.schema.json"]
	if !slices.Contains(schemaStringArray(t, start["required"]), "artifact_subjects") {
		t.Fatal("START v2 does not require provider-owned artifact subjects")
	}
	riskCodes := start["$defs"].(map[string]any)["risk_reason"].(map[string]any)["properties"].(map[string]any)["code"].(map[string]any)["enum"]
	codes := schemaStringArray(t, riskCodes)
	for _, code := range []string{string(reviewtransaction.RiskReasonProcessBoundary), string(reviewtransaction.RiskReasonProcessScanLimit)} {
		if !slices.Contains(codes, code) {
			t.Fatalf("START v2 rejects runtime risk reason %q: %v", code, codes)
		}
	}
	startStates := schemaStringArray(t, start["properties"].(map[string]any)["state"].(map[string]any)["enum"])
	for _, state := range []string{string(reviewtransaction.StateCorrectionRequired), string(reviewtransaction.StateValidating)} {
		if !slices.Contains(startStates, state) {
			t.Fatalf("START v2 rejects valid compact state %q: %v", state, startStates)
		}
	}

	status := documents["status-v2.schema.json"]
	transitionExecution := documents["transition-execution.schema.json"]
	transitionArtifact := transitionExecution["$defs"].(map[string]any)["transition_artifact"].(map[string]any)
	transitionRequired := schemaStringArray(t, transitionArtifact["required"])
	for _, field := range []string{"subject_hash", "admission_decision"} {
		if !slices.Contains(transitionRequired, field) {
			t.Fatalf("status v2 transition artifact omits %q: %v", field, transitionRequired)
		}
	}
	properties := transitionArtifact["properties"].(map[string]any)
	if properties["schema"].(map[string]any)["const"] != reviewResultArtifactSchema ||
		properties["admission_decision"].(map[string]any)["const"] != string(reviewtransaction.ArtifactAdmissionCompleted) {
		t.Fatalf("status v2 artifact identity = %#v", properties)
	}
	transitionInput := status["$defs"].(map[string]any)["transition_input"].(map[string]any)
	inputRules := transitionInput["allOf"].([]any)
	captureRule := inputRules[1].(map[string]any)
	captureThen := captureRule["then"].(map[string]any)
	for _, field := range []string{"artifact_subject", "candidate_diff", "changed_path_manifest"} {
		if !slices.Contains(schemaStringArray(t, captureThen["required"]), field) {
			t.Fatalf("legacy status v2 capture input omits required frozen context %q: %#v", field, captureThen)
		}
	}
	inputProperties := transitionInput["properties"].(map[string]any)
	if inputProperties["artifact_subject"].(map[string]any)["$ref"] != "artifact-subject.schema.json" ||
		inputProperties["candidate_diff"] == nil || inputProperties["base_tree"] != nil || inputProperties["candidate_tree"] != nil ||
		inputProperties["changed_path_manifest"].(map[string]any)["type"] != "array" {
		t.Fatalf("legacy status v2 capture input frozen context = %#v", inputProperties)
	}

	v2Root := filepath.Join("..", "..", "contracts", "review-integration", "v2", "schemas")
	v2Schemas := []struct {
		name string
		id   string
	}{
		{name: "artifact-subject.schema.json", id: "https://gentle-ai.dev/contracts/review-integration/v2/schemas/artifact-subject.schema.json"},
		{name: "admitted-result.schema.json", id: "https://gentle-ai.dev/contracts/review-integration/v2/schemas/admitted-result.schema.json"},
		{name: "start.schema.json", id: ReviewIntegrationStartSchemaIDV3},
		{name: "start-v4.schema.json", id: ReviewIntegrationStartSchemaIDV4},
		{name: "status.schema.json", id: ReviewIntegrationStatusSchemaIDV3},
		{name: "status-v4.schema.json", id: ReviewIntegrationStatusSchemaIDV4},
		{name: "status-v5.schema.json", id: ReviewIntegrationStatusSchemaIDV5},
		{name: "status-v6.schema.json", id: ReviewIntegrationStatusSchemaIDV6},
		{name: "status-v7.schema.json", id: ReviewIntegrationStatusSchemaIDV7},
		{name: "status-v8.schema.json", id: ReviewIntegrationStatusSchemaIDV8},
		{name: "status-v9.schema.json", id: ReviewIntegrationStatusSchemaIDV9},
		{name: "status-v10.schema.json", id: ReviewIntegrationStatusSchemaIDV10},
		{name: "capabilities.schema.json", id: ReviewIntegrationCapabilitiesSchemaIDV2},
		{name: "capabilities-v2.1.schema.json", id: ReviewIntegrationCapabilitiesSchemaIDV21},
		{name: "capabilities-v2.2.schema.json", id: ReviewIntegrationCapabilitiesSchemaIDV22},
		{name: "capabilities-v2.3.schema.json", id: ReviewIntegrationCapabilitiesSchemaIDV23},
		{name: "capabilities-v2.4.schema.json", id: ReviewIntegrationCapabilitiesSchemaIDV24},
		{name: "capabilities-v2.5.schema.json", id: ReviewIntegrationCapabilitiesSchemaIDV25},
		{name: "capabilities-v2.6.schema.json", id: ReviewIntegrationCapabilitiesSchemaIDV26},
		{name: "intended-untracked-selection.schema.json", id: "https://gentle-ai.dev/contracts/review-integration/v2/schemas/intended-untracked-selection.schema.json"},
		{name: "consent.schema.json", id: ReviewIntegrationConsentSchemaIDV2},
		{name: "consent-v3.schema.json", id: ReviewIntegrationConsentSchemaIDV3},
		{name: "failure.schema.json", id: ReviewIntegrationFailureSchemaIDV2},
		{name: "operation.schema.json", id: ReviewIntegrationOperationSchemaIDV2},
		{name: "repair.schema.json", id: ReviewIntegrationRepairSchemaIDV2},
		{name: "gate-result.schema.json", id: "https://gentle-ai.dev/contracts/review-integration/v2/schemas/gate-result.schema.json"},
		{name: "last-event-closure.schema.json", id: "https://gentle-ai.dev/contracts/review-integration/v2/schemas/last-event-closure.schema.json"},
		{name: "opencode-provider-role.schema.json", id: "https://gentle-ai.dev/contracts/review-integration/v2/schemas/opencode-provider-role.schema.json"},
	}
	v2Documents := make(map[string]map[string]any, len(v2Schemas))
	for _, tt := range v2Schemas {
		payload, err := os.ReadFile(filepath.Join(v2Root, tt.name))
		if err != nil {
			t.Fatal(err)
		}
		var schema map[string]any
		if err := json.Unmarshal(payload, &schema); err != nil {
			t.Fatal(err)
		}
		if schema["$schema"] != "https://json-schema.org/draft/2020-12/schema" || schema["$id"] != tt.id || schema["additionalProperties"] != false {
			t.Fatalf("v2 %s header = %#v", tt.name, schema)
		}
		v2Documents[tt.name] = schema
	}
	v2Input := v2Documents["status.schema.json"]["$defs"].(map[string]any)["transition_input"].(map[string]any)
	v2CaptureThen := v2Input["allOf"].([]any)[1].(map[string]any)["then"].(map[string]any)
	for _, field := range []string{"artifact_subject", "base_tree", "candidate_tree", "changed_path_manifest"} {
		if !slices.Contains(schemaStringArray(t, v2CaptureThen["required"]), field) {
			t.Fatalf("native Git status capture input omits %q: %#v", field, v2CaptureThen)
		}
	}
	v2Properties := v2Input["properties"].(map[string]any)
	if v2Properties["candidate_diff"] != nil || v2Properties["base_tree"] == nil || v2Properties["candidate_tree"] == nil {
		t.Fatalf("native Git status capture input = %#v", v2Properties)
	}
}

func TestReviewProviderArtifactV2FixturesValidate(t *testing.T) {
	root := filepath.Join("..", "..", "contracts", "review-integration", "v2", "fixtures")
	startPayload, err := os.ReadFile(filepath.Join(root, "start.fixture.json"))
	if err != nil {
		t.Fatal(err)
	}
	var start ReviewIntegrationStartResult
	if err := json.Unmarshal(startPayload, &start); err != nil {
		t.Fatal(err)
	}
	if err := start.Validate(); err != nil {
		t.Fatalf("v2 START fixture: %v", err)
	}
	startV4Payload, err := os.ReadFile(filepath.Join(root, "start-v4.fixture.json"))
	if err != nil {
		t.Fatal(err)
	}
	var startV4 ReviewIntegrationStartResult
	if err := json.Unmarshal(startV4Payload, &startV4); err != nil {
		t.Fatal(err)
	}
	if err := startV4.Validate(); err != nil {
		t.Fatalf("v4 START fixture: %v", err)
	}
	if startV4.NextTransition == nil || startV4.NextTransition.Execute == nil ||
		startV4.NextTransition.Execute.Operation != "review.status" {
		t.Fatalf("v4 START fixture continuation = %#v", startV4.NextTransition)
	}
	statusPayload, err := os.ReadFile(filepath.Join(root, "status.fixture.json"))
	if err != nil {
		t.Fatal(err)
	}
	var status ReviewTargetStatusResult
	if err := json.Unmarshal(statusPayload, &status); err != nil {
		t.Fatal(err)
	}
	if err := status.Validate(); err != nil {
		t.Fatalf("v2 STATUS fixture: %v", err)
	}
	v5StatusPayload, err := os.ReadFile(filepath.Join(root, "status-v5.fixture.json"))
	if err != nil {
		t.Fatal(err)
	}
	var v5Status ReviewTargetStatusResult
	if err := json.Unmarshal(v5StatusPayload, &v5Status); err != nil {
		t.Fatal(err)
	}
	if err := v5Status.Validate(); err != nil {
		t.Fatalf("v5 STATUS fixture: %v", err)
	}
	consentPayload, err := os.ReadFile(filepath.Join(root, "consent.fixture.json"))
	if err != nil {
		t.Fatal(err)
	}
	var consent ReviewIntegrationConsentResult
	if err := json.Unmarshal(consentPayload, &consent); err != nil {
		t.Fatal(err)
	}
	if err := consent.Validate(); err != nil {
		t.Fatalf("v2 consent fixture: %v", err)
	}
	consentV3Payload, err := os.ReadFile(filepath.Join(root, "consent-v3.fixture.json"))
	if err != nil {
		t.Fatal(err)
	}
	var consentV3 ReviewIntegrationConsentResult
	if err := json.Unmarshal(consentV3Payload, &consentV3); err != nil {
		t.Fatal(err)
	}
	if err := consentV3.Validate(); err != nil || consentV3.Agent != "claude-code" {
		t.Fatalf("v2.1 consent fixture: %#v, %v", consentV3, err)
	}
}

func schemaStringArray(t *testing.T, value any) []string {
	t.Helper()
	values, ok := value.([]any)
	if !ok {
		t.Fatalf("schema value is not an array: %#v", value)
	}
	result := make([]string, len(values))
	for index, value := range values {
		text, ok := value.(string)
		if !ok {
			t.Fatalf("schema array value is not a string: %#v", value)
		}
		result[index] = text
	}
	return result
}
