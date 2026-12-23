package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/reviewtransaction"
)

// reviewCapabilitySHA256Pattern is the exact wire shape a digest must match
// per contracts/review-integration/v2/schemas/status-v5.schema.json's
// $defs/sha256, reused by status-v7. Kept local to the test package: the
// production schema is the sole shape authority (design decision 6), this is
// only the test's own independent proof that the emitted value conforms.
var reviewCapabilitySHA256Pattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

func intendedUntrackedStatus(t *testing.T, repo string, args ...string) ReviewTargetStatusResult {
	t.Helper()
	var output bytes.Buffer
	if err := RunReviewStatus(append([]string{"--contract", ReviewIntegrationContractV2, "--next-transition", "--cwd", repo}, args...), &output); err != nil {
		t.Fatalf("review status %v: %v\n%s", args, err, output.String())
	}
	var status ReviewTargetStatusResult
	decodeStrictReviewJSON(t, output.Bytes(), &status)
	return status
}

func intendedUntrackedSelection(t *testing.T, status ReviewTargetStatusResult) (string, []string) {
	t.Helper()
	if status.NextTransition == nil || status.NextTransition.Kind != reviewNextTransitionCollect || status.NextTransition.Collect == nil || len(status.NextTransition.Collect.Inputs) != 1 {
		t.Fatalf("selection transition = %#v", status.NextTransition)
	}
	input := status.NextTransition.Collect.Inputs[0]
	if input.Name != "intended_untracked_selection" || input.Schema != reviewIntendedUntrackedSelectionSchema || input.CaptureOperation != "external.select_intended_untracked" {
		t.Fatalf("selection input = %#v", input)
	}
	arguments, err := reviewTransitionArgumentMap(input.Arguments)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	if err := json.Unmarshal([]byte(arguments["eligible_paths_json"]), &paths); err != nil {
		t.Fatal(err)
	}
	return arguments["expected_untracked_inventory"], paths
}

func assertNoUntrackedSelectionAuthority(t *testing.T, repo string) {
	t.Helper()
	if stores, err := reviewtransaction.DiscoverCompactStores(context.Background(), repo); err != nil || len(stores) != 0 {
		t.Fatalf("incomplete untracked intent created authority: err=%v stores=%#v", err, stores)
	}
}

func intendedUntrackedSelectArgs(digest string, paths ...string) []string {
	args := []string{"--untracked-scope=select", "--expected-untracked-inventory=" + digest}
	for _, path := range paths {
		args = append(args, "--intended-untracked="+path)
	}
	return args
}

func executePrintedReview(t *testing.T, repo, command string) []byte {
	t.Helper()
	words, err := SplitPrintedCommandWords(command)
	if err != nil || len(words) < 3 || words[0] != "gentle-ai" || words[1] != "review" || words[2] != "start" {
		t.Fatalf("printed START = %q: %v", command, err)
	}
	t.Chdir(repo)
	var output bytes.Buffer
	if err := RunReview(words[2:], &output); err != nil {
		t.Fatalf("execute printed START: %v\n%s", err, output.String())
	}
	return output.Bytes()
}

func TestIntendedUntrackedPreflightRequiresExplicitIntentBeforeAuthority(t *testing.T) {
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	writeUndeclaredWorkspaceFile(t, repo, "candidate, with space.txt", "candidate\n", 0o644)
	writeUndeclaredWorkspaceFile(t, repo, unrelatedCredentialPath, unrelatedCredentialContents, 0o600)

	digest, inventory := intendedUntrackedSelection(t, intendedUntrackedStatus(t, repo))
	if !containsString(inventory, "candidate, with space.txt") || !containsString(inventory, unrelatedCredentialPath) || strings.Contains(strings.Join(inventory, "\n"), unrelatedCredentialMarker) {
		t.Fatalf("selection inventory = %q, want canonical paths but no candidate bytes", inventory)
	}
	if err := RunReviewFacadeStart([]string{"--cwd", repo, "--lineage", "missing-intent"}, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "--untracked-scope=exclude") || !strings.Contains(err.Error(), digest) {
		t.Fatalf("direct missing-intent refusal = %v, want exact continuation flags and digest", err)
	}
	assertNoUntrackedSelectionAuthority(t, repo)

	err := RunReviewFacadeStart([]string{
		"--cwd", repo, "--lineage", "exclude-untracked-only", "--untracked-scope=exclude", "--expected-untracked-inventory=" + digest,
	}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), reviewStartEmptyCandidateHint) {
		t.Fatalf("untracked-only exclusion = %v, want empty-candidate refusal", err)
	}
	assertNoUntrackedSelectionAuthority(t, repo)
}

func TestNegotiatedStatusUnbornUntrackedRequiresSelectionBeforeSnapshot(t *testing.T) {
	reviewModeHome(t)
	repo := initUnbornReviewCLIRepo(t)
	if err := RunReviewMode([]string{"enable", "--cwd", repo, "--scope", "global"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	const path = "scripts/unborn-candidate.sh"
	writeUndeclaredWorkspaceFile(t, repo, path, "#!/bin/sh\necho candidate\n", 0o755)

	var output bytes.Buffer
	if err := RunReview([]string{
		"status", "--cwd", repo, "--contract", ReviewIntegrationContractV2,
		"--agent", "opencode", "--next-transition",
	}, &output); err != nil {
		t.Fatalf("unborn negotiated STATUS: %v\n%s", err, output.String())
	}
	var status ReviewTargetStatusResult
	decodeStrictReviewJSON(t, output.Bytes(), &status)
	digest, inventory := intendedUntrackedSelection(t, status)
	if digest == "" || !reflect.DeepEqual(inventory, []string{path}) {
		t.Fatalf("selection inventory = digest %q paths %v, want only %q", digest, inventory, path)
	}
	if status.Authority != nil {
		t.Fatalf("selection STATUS created authority: %#v", status.Authority)
	}
	assertNoUntrackedSelectionAuthority(t, repo)
}

func TestIntendedUntrackedSelectionSubmissionNamesMissingFields(t *testing.T) {
	reviewEnabledHome(t)
	t.Setenv(reviewPiHostRelayContractEnvironment, reviewPiHostRelayContract)
	binary := buildReviewProbeBinary(t)
	repo := initReviewCLIRepo(t)
	const path = "docs/chosen, file.md"
	writeUndeclaredWorkspaceFile(t, repo, path, "# Chosen\n", 0o644)
	writeReviewStartCandidate(t, repo, "docs/tracked.md", "# Tracked\n", 0o644)

	t.Run("schema", func(t *testing.T) {
		stdout, stderr, exit := invokeReviewProbe(t, binary, repo, "schema", "intended-untracked-selection")
		if exit != 0 || stderr != "" {
			t.Fatalf("review schema intended-untracked-selection: exit=%d stderr=%q\n%s", exit, stderr, stdout)
		}
		var served map[string]any
		decodeStrictReviewJSON(t, stdout, &served)
		if want := readReviewV2SchemaDocument(t, reviewV2SchemaDirectory(t), "intended-untracked-selection.schema.json"); !reflect.DeepEqual(served, want) {
			t.Fatalf("review schema intended-untracked-selection did not return the published schema:\n%s", stdout)
		}
	})

	preflight := []string{"status", "--contract=" + ReviewIntegrationContractV2, "--next-transition=true", "--agent=pi"}
	before, stderr, exit := invokeReviewProbe(t, binary, repo, preflight...)
	if exit != 0 || stderr != "" {
		t.Fatalf("review %q: exit=%d stderr=%q\n%s", preflight, exit, stderr, before)
	}
	var offer ReviewTargetStatusResult
	decodeStrictReviewJSON(t, before, &offer)
	digest, eligible := intendedUntrackedSelection(t, offer)
	if offer.Action != reviewtransaction.TargetStatusActionStart || offer.NextTransition.ReasonCode != "intended_untracked_selection_required" ||
		offer.Authority != nil || !reflect.DeepEqual(eligible, []string{path}) {
		t.Fatalf("unexpected selection offer: %s", before)
	}
	submission := offer.NextTransition.Collect.Inputs[0].Submission
	if submission == nil || submission.Value == nil || submission.OperationToken != "status" {
		t.Fatalf("missing selected STATUS descriptor: %+v", submission)
	}
	replay := func(t *testing.T, answer []byte) []string {
		t.Helper()
		args := append([]string{submission.OperationToken}, submission.ArgumentTokens...)
		index := 1 + submission.Value.SubstitutionLocation
		if index >= len(args) || args[index] != "--intended-untracked-selection={{value}}" {
			t.Fatalf("invalid substitution: %q", args)
		}
		args[index] = strings.Replace(args[index], "{{value}}", string(answer), 1)
		return args
	}
	refused := func(t *testing.T, cause string, args ...string) {
		t.Helper()
		stdout, stderr, exit := invokeReviewProbe(t, binary, repo, args...)
		var failure ReviewIntegrationFailure
		decodeStrictReviewJSON(t, stdout, &failure)
		if exit != 1 || stderr != "Error: The negotiated review request is invalid. [invalid_request]\n" ||
			failure.Code != "invalid_request" || failure.Phase != "preflight" ||
			failure.MutationOutcome != ReviewMutationNotStarted || failure.Cause != cause {
			t.Errorf("review %q: exit=%d stderr=%q cause=%q\nwant cause=%q\n%s", args, exit, stderr, failure.Cause, cause, stdout)
		}
	}

	const requiredFields = "--intended-untracked-selection requires non-empty JSON fields: "
	const schemaHint = "; see 'gentle-ai review schema intended-untracked-selection'"
	for _, tc := range []struct {
		name, scope, inventory, field string
	}{
		{name: "empty-scope", inventory: digest, field: "untracked_scope"},
		{name: "empty-inventory", scope: "exclude", field: "expected_untracked_inventory"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			answer := reviewIntendedUntrackedSelection{Schema: submission.Value.Schema, UntrackedScope: tc.scope, ExpectedInventory: tc.inventory, Intended: []string{}}
			raw, err := json.Marshal(answer)
			if err != nil {
				t.Fatal(err)
			}
			refused(t, requiredFields+tc.field+schemaHint, replay(t, raw)...)
			if got, stderr, exit := invokeReviewProbe(t, binary, repo, preflight...); exit != 0 || stderr != "" || !bytes.Equal(got, before) {
				t.Errorf("empty field submission changed preflight: exit=%d stderr=%q\n%s", exit, stderr, got)
			}
		})
	}

	// Issue #4370: clients build the answer from the collect arguments. The
	// refusal must name the fields that do not belong instead of "exact".
	t.Run("copied-collect-arguments", func(t *testing.T) {
		arguments, err := reviewTransitionArgumentMap(offer.NextTransition.Collect.Inputs[0].Arguments)
		if err != nil {
			t.Fatal(err)
		}
		answer := map[string]any{"schema": submission.Value.Schema, "intended_untracked": []string{path}}
		for _, name := range []string{"target_identity", "projection", "base_tree", "candidate_tree", "expected_untracked_inventory"} {
			answer[name] = arguments[name]
		}
		raw, err := json.Marshal(answer)
		if err != nil {
			t.Fatal(err)
		}
		refused(t, "--intended-untracked-selection has unknown JSON fields: base_tree, candidate_tree, projection, target_identity; it takes only schema, untracked_scope, expected_untracked_inventory, intended_untracked"+schemaHint, replay(t, raw)...)
	})

	for _, paths := range [][]string{{}, {path}} {
		mode := "exclude"
		if len(paths) != 0 {
			mode = "select"
		}
		t.Run(mode, func(t *testing.T) {
			raw, err := json.Marshal(map[string]any{"schema": submission.Value.Schema, "intended_untracked": paths})
			if err != nil {
				t.Fatal(err)
			}
			pathsOnly := replay(t, raw)
			refused(t, requiredFields+"untracked_scope, expected_untracked_inventory"+schemaHint, pathsOnly...)
			refused(t, "--intended-untracked-selection is mutually exclusive with legacy untracked selection flags", append(pathsOnly, "--untracked-scope="+mode)...)

			answer := reviewIntendedUntrackedSelection{Schema: submission.Value.Schema, UntrackedScope: mode, ExpectedInventory: digest, Intended: paths}
			raw, err = json.Marshal(answer)
			if err != nil {
				t.Fatal(err)
			}
			full := replay(t, raw)
			stdout, stderr, exit := invokeReviewProbe(t, binary, repo, full...)
			if exit != 0 || stderr != "" {
				t.Fatalf("complete published envelope %q: exit=%d stderr=%q\n%s", full, exit, stderr, stdout)
			}
			var resolved ReviewTargetStatusResult
			decodeStrictReviewJSON(t, stdout, &resolved)
			if resolved.Authority != nil || !reflect.DeepEqual(resolved.Projection.IntendedUntracked, paths) ||
				resolved.NextTransition == nil || resolved.NextTransition.Kind != reviewNextTransitionExecute || resolved.NextTransition.ReasonCode != "fresh_target_ready" ||
				resolved.NextTransition.Execute == nil || resolved.NextTransition.Execute.Operation != "review.start" {
				t.Fatalf("unexpected status for complete published envelope: %s", stdout)
			}
			t.Logf("complete %s envelope: exit=0 next_transition=%s/%s", mode, resolved.NextTransition.Kind, resolved.NextTransition.ReasonCode)
			if mode == "select" {
				stale := bytes.Replace(raw, []byte(digest), []byte("sha256:"+strings.Repeat("0", 64)), 1)
				refused(t, "untracked inventory changed; rerun `"+reviewIntendedUntrackedInventoryCommand+"` before selecting paths", replay(t, stale)...)
			}
			if got, stderr, exit := invokeReviewProbe(t, binary, repo, preflight...); exit != 0 || stderr != "" || !bytes.Equal(got, before) {
				t.Errorf("selection submissions changed preflight: exit=%d stderr=%q\n%s", exit, stderr, got)
			}
		})
	}
}

func TestIntendedUntrackedSelectionSubmissionExecutesSelectedStatusThenPrintedStart(t *testing.T) {
	t.Setenv(reviewPiHostRelayContractEnvironment, reviewPiHostRelayContract)
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	writeUndeclaredWorkspaceFile(t, repo, "docs/chosen, file.md", "# Chosen\n", 0o644)
	writeUndeclaredWorkspaceFile(t, repo, "docs/second file,with comma.md", "# Second\n", 0o644)
	writeUndeclaredWorkspaceFile(t, repo, unrelatedCredentialPath, unrelatedCredentialContents, 0o600)
	writeUndeclaredWorkspaceFile(t, repo, "ignored.txt", "ignored\n", 0o644)
	writeUndeclaredWorkspaceFile(t, repo, ".gitignore", "ignored.txt\n", 0o644)
	writeReviewStartCandidate(t, repo, "docs/tracked.md", "# Tracked\n", 0o644)

	status := intendedUntrackedStatus(t, repo, "--agent", "pi")
	if status.NextTransition == nil || status.NextTransition.Kind != reviewNextTransitionCollect || status.NextTransition.Collect == nil || len(status.NextTransition.Collect.Inputs) != 1 {
		t.Fatalf("selection transition = %#v", status.NextTransition)
	}
	input := status.NextTransition.Collect.Inputs[0]
	if input.Name != "intended_untracked_selection" || input.Schema != reviewIntendedUntrackedSelectionSchema || input.CaptureOperation != "external.select_intended_untracked" {
		t.Fatalf("selection input = %#v", input)
	}
	if input.Submission == nil {
		t.Fatal("initial intended-untracked selection lacks its provider-owned selected-STATUS submission")
	}
	submission := input.Submission
	if submission.OperationToken != "status" || submission.Value == nil || submission.Value.Schema != reviewIntendedUntrackedSelectionSchema || submission.Value.SubstitutionLocation != 4 || submission.ArgumentTokens[2] != "--agent=pi" {
		t.Fatalf("selection submission = %#v", submission)
	}
	arguments, err := reviewTransitionArgumentMap(input.Arguments)
	if err != nil {
		t.Fatal(err)
	}
	answer, _ := json.Marshal(reviewIntendedUntrackedSelection{Schema: reviewIntendedUntrackedSelectionSchema, UntrackedScope: "select", ExpectedInventory: arguments["expected_untracked_inventory"], Intended: []string{"docs/chosen, file.md"}})
	tokens := append([]string{submission.OperationToken, "--cwd", repo}, submission.ArgumentTokens...)
	for index := range tokens {
		tokens[index] = strings.ReplaceAll(tokens[index], reviewSubmissionValuePlaceholder, string(answer))
	}
	var output bytes.Buffer
	if err := RunReview(tokens, &output); err != nil {
		t.Fatal(err)
	}
	var selected ReviewTargetStatusResult
	decodeStrictReviewJSON(t, output.Bytes(), &selected)
	if selected.Schema != ReviewIntegrationStatusSchemaV9 || selected.NextTransition == nil || selected.NextTransition.Execute == nil || selected.NextTransition.Execute.Operation != "review.start" {
		t.Fatalf("selected STATUS = %#v", selected)
	}
	started := decodeNegotiatedReviewStart(t, executePrintedReview(t, repo, selected.NextTransition.Execute.Command))
	if started.State != reviewtransaction.StateApproved || started.Action != "closed" {
		t.Fatalf("printed START = %#v", started)
	}
}

// A base-ref STATUS that asks for an untracked selection must hand back a
// submission that re-enters the same target: dropping the --base-ref selector
// resolves a current-changes target with a different base and path set.
func TestIntendedUntrackedSelectionSubmissionKeepsBaseRefTarget(t *testing.T) {
	for _, tt := range []struct {
		name, scope, token string
	}{
		{name: "committed-only base diff", scope: "--committed-only", token: "--committed-only=true"},
		{name: "workspace overlay", scope: "--workspace-overlay", token: "--workspace-overlay=true"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(reviewPiHostRelayContractEnvironment, reviewPiHostRelayContract)
			reviewEnabledHome(t)
			repo := initReviewCLIRepo(t)
			baseRef := strings.TrimSpace(runReviewCLIGit(t, repo, "rev-parse", "HEAD"))
			writeReviewStartCandidate(t, repo, "docs/committed.md", "# Committed\n", 0o644)
			runReviewCLIGit(t, repo, "commit", "-qm", "add committed doc")
			writeUndeclaredWorkspaceFile(t, repo, "docs/chosen.md", "# Chosen\n", 0o644)

			target := []string{"--agent", "pi", "--base-ref", baseRef, tt.scope}
			status := intendedUntrackedStatus(t, repo, target...)
			digest, inventory := intendedUntrackedSelection(t, status)
			if !reflect.DeepEqual(inventory, []string{"docs/chosen.md"}) {
				t.Fatalf("selection inventory = %v", inventory)
			}
			submission := status.NextTransition.Collect.Inputs[0].Submission
			if submission == nil {
				t.Fatal("base-ref selection lacks its selected-STATUS submission")
			}
			want := []string{"--base-ref=" + status.Projection.BaseTree, tt.token}
			if got := submission.ArgumentTokens[3 : len(submission.ArgumentTokens)-1]; !reflect.DeepEqual(got, want) {
				t.Fatalf("submission selector = %v, want %v", got, want)
			}
			if err := submission.Validate(); err != nil {
				t.Fatalf("base-ref submission %v: %v", submission.ArgumentTokens, err)
			}

			answer, _ := json.Marshal(reviewIntendedUntrackedSelection{Schema: reviewIntendedUntrackedSelectionSchema, UntrackedScope: "select", ExpectedInventory: digest, Intended: []string{"docs/chosen.md"}})
			tokens := append([]string{submission.OperationToken, "--cwd", repo}, submission.ArgumentTokens...)
			for index := range tokens {
				tokens[index] = strings.ReplaceAll(tokens[index], reviewSubmissionValuePlaceholder, string(answer))
			}
			var output bytes.Buffer
			if err := RunReview(tokens, &output); err != nil {
				t.Fatalf("submitted STATUS: %v\n%s", err, output.String())
			}
			var submitted ReviewTargetStatusResult
			decodeStrictReviewJSON(t, output.Bytes(), &submitted)

			direct := intendedUntrackedStatus(t, repo, append(target, intendedUntrackedSelectArgs(digest, "docs/chosen.md")...)...)
			if submitted.TargetIdentity != direct.TargetIdentity || submitted.Projection.PathsDigest != direct.Projection.PathsDigest || submitted.Projection.BaseTree != direct.Projection.BaseTree {
				t.Fatalf("submitted target = %s paths_digest %s base %s, want %s paths_digest %s base %s",
					submitted.TargetIdentity, submitted.Projection.PathsDigest, submitted.Projection.BaseTree,
					direct.TargetIdentity, direct.Projection.PathsDigest, direct.Projection.BaseTree)
			}
			if !reflect.DeepEqual(submitted.Projection.Paths, []string{"docs/chosen.md", "docs/committed.md"}) {
				t.Fatalf("submitted projection paths = %v", submitted.Projection.Paths)
			}
		})
	}
}

func TestIntendedUntrackedSelectionSubmissionRejectsForeignSelector(t *testing.T) {
	// The descriptor names the pi runtime, which is eligible only through the
	// host relay contract; pin it so the test does not depend on the caller's env.
	t.Setenv(reviewPiHostRelayContractEnvironment, reviewPiHostRelayContract)
	schema := compileWholeNativeStatusSchema(t, "status-v9.schema.json#/$defs/intended_untracked_submission")
	tree := strings.Repeat("a", 40)
	for _, tt := range []struct {
		name     string
		selector []string
		valid    bool
	}{
		{name: "workspace", selector: []string{"--projection=workspace"}, valid: true},
		{name: "committed-only base diff", selector: []string{"--base-ref=" + tree, "--committed-only=true"}, valid: true},
		{name: "workspace overlay", selector: []string{"--base-ref=" + tree, "--workspace-overlay=true"}, valid: true},
		{name: "bound workspace", selector: []string{"--lineage=bound", "--projection=workspace"}, valid: true},
		{name: "bound committed range", selector: []string{"--lineage=bound", "--base-ref=" + tree, "--committed-only=true"}, valid: true},
		{name: "bound workspace overlay", selector: []string{"--lineage=bound", "--base-ref=" + tree, "--workspace-overlay=true"}, valid: true},
		{name: "empty lineage", selector: []string{"--lineage=", "--projection=workspace"}},
		{name: "invalid lineage", selector: []string{"--lineage=not--canonical", "--projection=workspace"}},
		{name: "lineage too long", selector: []string{"--lineage=" + strings.Repeat("a", 129), "--projection=workspace"}},
		{name: "duplicate lineage", selector: []string{"--lineage=bound", "--lineage=foreign", "--projection=workspace"}},
		{name: "misplaced lineage", selector: []string{"--projection=workspace", "--lineage=bound"}},
		{name: "foreign cwd", selector: []string{"--lineage=bound", "--cwd=/foreign", "--projection=workspace"}},
		{name: "extra token", selector: []string{"--lineage=bound", "--base-ref=" + tree, "--committed-only=true", "--recovery-successor=foreign"}},
		{name: "staged projection", selector: []string{"--projection=staged"}},
		{name: "symbolic base ref", selector: []string{"--base-ref=HEAD", "--committed-only=true"}},
		{name: "base ref without scope", selector: []string{"--base-ref=" + tree, "--projection=workspace"}},
		{name: "scope without base ref", selector: []string{"--projection=workspace", "--committed-only=true"}},
		{name: "no selector"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tokens := append([]string{"--contract=" + ReviewIntegrationContractV2, "--next-transition=true", "--agent=pi"}, tt.selector...)
			tokens = append(tokens, "--intended-untracked-selection="+reviewSubmissionValuePlaceholder)
			submission := ReviewTransitionSubmission{OperationToken: "status", ArgumentTokens: tokens, Value: &ReviewTransitionSubmissionValue{Slot: "intended_untracked_selection", Domain: "schema_bound_json", Schema: reviewIntendedUntrackedSelectionSchema, SubstitutionLocation: len(tokens) - 1}}
			if err := submission.Validate(); (err == nil) != tt.valid {
				t.Errorf("Validate(%v) = %v, want valid=%v", tokens, err, tt.valid)
			}
			raw, err := json.Marshal(submission)
			if err != nil {
				t.Fatal(err)
			}
			var document any
			decodeStrictReviewJSON(t, raw, &document)
			if err := schema.Validate(document); (err == nil) != tt.valid {
				t.Errorf("published schema for %v = %v, want valid=%v", tokens, err, tt.valid)
			}
		})
	}
}

func TestIntendedUntrackedSelectionUsesCanonicalPathsAndPrintedStart(t *testing.T) {
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	writeUndeclaredWorkspaceFile(t, repo, "docs/chosen, file.md", "# Chosen\n", 0o644)
	writeUndeclaredWorkspaceFile(t, repo, "docs/second file,with comma.md", "# Second\n", 0o644)
	writeUndeclaredWorkspaceFile(t, repo, unrelatedCredentialPath, unrelatedCredentialContents, 0o600)
	writeUndeclaredWorkspaceFile(t, repo, "ignored.txt", "ignored\n", 0o644)
	writeUndeclaredWorkspaceFile(t, repo, ".gitignore", "ignored.txt\n", 0o644)
	writeReviewStartCandidate(t, repo, "docs/tracked.md", "# Tracked\n", 0o644)

	digest, inventory := intendedUntrackedSelection(t, intendedUntrackedStatus(t, repo))
	if containsString(inventory, "ignored.txt") || !containsString(inventory, unrelatedCredentialPath) {
		t.Fatalf("selection inventory = %v, want ignored excluded and sensitive path eligible", inventory)
	}
	sensitive := intendedUntrackedStatus(t, repo, intendedUntrackedSelectArgs(digest, unrelatedCredentialPath)...)
	if !containsString(sensitive.Projection.Paths, unrelatedCredentialPath) || !containsString(sensitive.Projection.IntendedUntracked, unrelatedCredentialPath) {
		t.Fatalf("explicit sensitive selection = %#v", sensitive.Projection)
	}

	selectedPaths := []string{"docs/chosen, file.md", "docs/second file,with comma.md"}
	selected := intendedUntrackedStatus(t, repo, intendedUntrackedSelectArgs(digest, selectedPaths...)...)
	if !reflect.DeepEqual(selected.Projection.Paths, []string{"docs/chosen, file.md", "docs/second file,with comma.md", "docs/tracked.md"}) {
		t.Fatalf("selected projection paths = %v", selected.Projection.Paths)
	}
	if selected.NextTransition == nil || selected.NextTransition.Kind != reviewNextTransitionExecute || selected.NextTransition.Execute == nil || selected.NextTransition.Execute.Operation != "review.start" || strings.Count(selected.NextTransition.Execute.Command, "--intended-untracked=") != len(selectedPaths) {
		t.Fatalf("selected transition = %#v, want executable START", selected.NextTransition)
	}
	started := decodeNegotiatedReviewStart(t, executePrintedReview(t, repo, selected.NextTransition.Execute.Command))
	if started.State != reviewtransaction.StateApproved || started.Action != "closed" {
		t.Fatalf("printed zero-lens START = %#v", started)
	}
}

func TestIntendedUntrackedInventoryChangesFailClosedBeforeAuthority(t *testing.T) {
	reviewEnabledHome(t)
	for _, test := range []struct {
		name   string
		remove bool
	}{{"addition", false}, {"removal", true}} {
		t.Run(test.name, func(t *testing.T) {
			repo := initReviewCLIRepo(t)
			writeUndeclaredWorkspaceFile(t, repo, "candidate.txt", "candidate\n", 0o644)
			digest, _ := intendedUntrackedSelection(t, intendedUntrackedStatus(t, repo))
			if test.remove {
				if err := os.Remove(filepath.Join(repo, "candidate.txt")); err != nil {
					t.Fatal(err)
				}
			} else {
				writeUndeclaredWorkspaceFile(t, repo, "added-after-status.txt", "added\n", 0o644)
			}
			err := RunReviewFacadeStart(append([]string{"--cwd", repo, "--lineage", "stale-inventory-" + test.name}, intendedUntrackedSelectArgs(digest, "candidate.txt")...), &bytes.Buffer{})
			if err == nil || !strings.Contains(err.Error(), "untracked inventory changed") {
				t.Fatalf("stale inventory START = %v", err)
			}
			assertNoUntrackedSelectionAuthority(t, repo)
		})
	}
}

func TestIntendedUntrackedInvalidIntentNeverCreatesAuthority(t *testing.T) {
	reviewEnabledHome(t)
	cases := [][]string{
		{"missing mode", "--expected-untracked-inventory=<digest>"},
		{"missing digest", "--untracked-scope=exclude"},
		{"exclude with selection", "--untracked-scope=exclude", "--expected-untracked-inventory=<digest>", "--intended-untracked=candidate.txt"},
		{"select without selection", "--untracked-scope=select", "--expected-untracked-inventory=<digest>"},
		{"duplicate selected path", "--untracked-scope=select", "--expected-untracked-inventory=<digest>", "--intended-untracked=candidate.txt", "--intended-untracked=candidate.txt"},
		{"nonmember path", "--untracked-scope=select", "--expected-untracked-inventory=<digest>", "--intended-untracked=missing.txt"},
		{"duplicate mode", "--untracked-scope=exclude", "--untracked-scope=exclude", "--expected-untracked-inventory=<digest>"},
	}
	for _, test := range cases {
		t.Run(test[0], func(t *testing.T) {
			repo := initReviewCLIRepo(t)
			writeUndeclaredWorkspaceFile(t, repo, "candidate.txt", "candidate\n", 0o644)
			digest, _ := intendedUntrackedSelection(t, intendedUntrackedStatus(t, repo))
			args := append([]string(nil), test[1:]...)
			for index := range args {
				args[index] = strings.ReplaceAll(args[index], "<digest>", digest)
			}
			if err := RunReviewFacadeStart(append([]string{"--cwd", repo, "--lineage", "invalid-intent"}, args...), &bytes.Buffer{}); err == nil {
				t.Fatal("invalid intent started review")
			}
			assertNoUntrackedSelectionAuthority(t, repo)
		})
	}
}

func TestIntendedUntrackedSelectWithoutPathsNamesSelectedPathContinuation(t *testing.T) {
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	writeUndeclaredWorkspaceFile(t, repo, "candidate.txt", "candidate\n", 0o644)
	digest, _ := intendedUntrackedSelection(t, intendedUntrackedStatus(t, repo))
	err := RunReviewFacadeStart([]string{
		"--cwd", repo, "--lineage", "select-without-path", "--untracked-scope=select", "--expected-untracked-inventory=" + digest,
	}, &bytes.Buffer{})
	if err == nil {
		t.Fatal("selection without paths started review")
	}
	for _, want := range []string{
		"--untracked-scope=select",
		"--intended-untracked=<repo-relative-path>",
		"--expected-untracked-inventory=" + digest,
	} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("select-without-path guidance = %q, missing %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "--untracked-scope=exclude") {
		t.Fatalf("select-without-path guidance changed the selected mode: %q", err)
	}
	assertNoUntrackedSelectionAuthority(t, repo)
}

func TestIntendedUntrackedConsentFollowUpPreservesSelectedScope(t *testing.T) {
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	path := "scripts/deploy candidate.sh"
	writeUndeclaredWorkspaceFile(t, repo, path, "#!/bin/sh\necho deploy\n", 0o755)
	digest, _ := intendedUntrackedSelection(t, intendedUntrackedStatus(t, repo))
	status := intendedUntrackedStatus(t, repo, intendedUntrackedSelectArgs(digest, path)...)

	var question ReviewIntegrationConsentResult
	decodeStrictReviewJSON(t, executePrintedReview(t, repo, status.NextTransition.Execute.Command), &question)
	invocation := ""
	for _, choice := range question.Choices {
		if strings.Contains(choice.Invocation, "--consent granted") {
			invocation = choice.Invocation
			break
		}
	}
	if invocation == "" || !strings.Contains(invocation, "--intended-untracked") || !strings.Contains(invocation, "deploy candidate.sh") {
		t.Fatalf("consent follow-up omitted selected scope: %#v", question.Choices)
	}
	started := decodeNegotiatedReviewStart(t, executePrintedReview(t, repo, invocation))
	if negotiatedStartTarget(started) != status.TargetIdentity {
		t.Fatalf("consent START target = %s, selected status target = %s", negotiatedStartTarget(started), status.TargetIdentity)
	}
}

func TestConsentFollowUpPrintedPathFlagsRoundTripWindowsNativePaths(t *testing.T) {
	for _, test := range []struct {
		name, cwd, policy, trace string
	}{
		{name: "cwd", cwd: `C:\Users\reviewer\gentle ai`},
		{name: "policy", cwd: "/repo", policy: `C:\Users\reviewer\policy files\review policy.json`},
		{name: "trace", cwd: "/repo", trace: `C:\Users\reviewer\traces\operation trace.json`},
	} {
		t.Run(test.name, func(t *testing.T) {
			command := reviewConsentFollowUpBase(
				test.cwd, "sha256:target", "", reviewtransaction.ProjectionWorkspace,
				"windows-path-roundtrip", "", test.policy, "reliability", test.trace, false, false,
				ReviewIntegrationContractV2, "", "", reviewIntendedUntrackedScope{},
			)

			words, err := SplitPrintedCommandWords(command)
			if err != nil {
				t.Fatalf("split printed consent follow-up: %v", err)
			}
			want := []string{
				"gentle-ai", "review", "start",
				"--contract", ReviewIntegrationContractV2,
				"--cwd", test.cwd,
				"--target", "sha256:target",
				"--projection", string(reviewtransaction.ProjectionWorkspace),
				"--lineage", "windows-path-roundtrip",
			}
			if test.policy != "" {
				want = append(want, "--policy", test.policy)
			}
			if test.trace != "" {
				want = append(want, "--trace", test.trace)
			}
			if !reflect.DeepEqual(words, want) {
				t.Fatalf("printed consent follow-up words = %#v, want %#v\ncommand: %q", words, want, command)
			}
		})
	}
}

// Issue #2895: intended-untracked refusals named `gentle-ai review status
// --next-transition`, which the parser refuses without a negotiated contract
// and runtime identity. The named continuation is extracted and executed.
func TestIntendedUntrackedRefusalsNameARunnableStatusInvocation(t *testing.T) {
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	writeUndeclaredWorkspaceFile(t, repo, "candidate.txt", "candidate\n", 0o644)
	digest, _ := intendedUntrackedSelection(t, intendedUntrackedStatus(t, repo))
	undeclared := RunReviewFacadeStart([]string{"--cwd", repo, "--lineage", "runnable-inventory-undeclared"}, &bytes.Buffer{})
	writeUndeclaredWorkspaceFile(t, repo, "added-after-status.txt", "added\n", 0o644)
	stale := RunReviewFacadeStart(append([]string{"--cwd", repo, "--lineage", "runnable-inventory-stale"}, intendedUntrackedSelectArgs(digest, "candidate.txt")...), &bytes.Buffer{})
	recoveredDigests := map[string]string{}
	for name, err := range map[string]error{"undeclared selection": undeclared, "stale inventory": stale} {
		if err == nil || !strings.Contains(err.Error(), "--contract "+ReviewIntegrationContractV2) {
			t.Fatalf("%s START = %v, want a refusal naming the negotiated STATUS form", name, err)
		}
		start := strings.Index(err.Error(), "`gentle-ai review status")
		rest := err.Error()[start+1:]
		tokens := strings.Fields(rest[:strings.IndexByte(rest, '`')])[2:]
		for index, token := range tokens {
			tokens[index] = strings.NewReplacer("<repo>", repo, "<runtime>", "claude-code").Replace(token)
		}
		var output bytes.Buffer
		if runErr := RunReview(tokens, &output); runErr != nil {
			t.Fatalf("%s refusal named `gentle-ai review %s`, which the parser refuses: %v\n%s", name, strings.Join(tokens, " "), runErr, output.String())
		}
		// Issue #4040: naming a command that only PARSES is not enough — the
		// recovery route must publish a digest the same refusal's required
		// flag actually accepts, closing the loop on retry.
		var recovered ReviewTargetStatusResult
		decodeStrictReviewJSON(t, output.Bytes(), &recovered)
		if !reviewCapabilitySHA256Pattern.MatchString(recovered.EligibleUntrackedInventory) {
			t.Fatalf("%s named recovery STATUS eligible_untracked_inventory = %q, want a sha256 digest usable on retry", name, recovered.EligibleUntrackedInventory)
		}
		recoveredDigests[name] = recovered.EligibleUntrackedInventory
	}
	assertNoUntrackedSelectionAuthority(t, repo)
	for name, digest := range recoveredDigests {
		retryLineage := "runnable-inventory-" + strings.ReplaceAll(name, " ", "-") + "-retry"
		retryErr := RunReviewFacadeStart([]string{
			"--cwd", repo, "--lineage", retryLineage,
			"--untracked-scope=select", "--intended-untracked=candidate.txt",
			"--expected-untracked-inventory=" + digest,
		}, &bytes.Buffer{})
		if retryErr != nil {
			t.Fatalf("%s retry with the recovered digest = %v, want the named recovery route to close the loop", name, retryErr)
		}
	}
}

// TestEligibleUntrackedInventoryPublishedUnconditionally is design.md's R2:
// the top-level eligible_untracked_inventory digest is present regardless of
// declaration state or RDD mode, and equals an independently computed
// SnapshotBuilder{Repo}.IntendedUntrackedInventory digest. R2's fifth
// scenario, compact_reviewing, is covered by extending
// TestExplicitFrozenReviewingStatusUsesFrozenUntrackedScope in
// review_frozen_status_test.go rather than duplicating a frozen-authority
// fixture here (design.md's compact_reviewer_capture_test.go:152 citation is
// stale; the frozen status test already writes both a frozen and a live
// untracked file).
func TestEligibleUntrackedInventoryPublishedUnconditionally(t *testing.T) {
	for _, scenario := range []string{"undeclared", "declared_select", "declared_exclude", "rdd_disabled"} {
		t.Run(scenario, func(t *testing.T) {
			var repo string
			var status ReviewTargetStatusResult
			switch scenario {
			case "undeclared":
				reviewEnabledHome(t)
				repo = initReviewCLIRepo(t)
				writeUndeclaredWorkspaceFile(t, repo, "candidate.txt", "candidate\n", 0o644)
				status = intendedUntrackedStatus(t, repo)
			case "declared_select":
				reviewEnabledHome(t)
				repo = initReviewCLIRepo(t)
				writeUndeclaredWorkspaceFile(t, repo, "candidate.txt", "candidate\n", 0o644)
				digest, _ := intendedUntrackedSelection(t, intendedUntrackedStatus(t, repo))
				status = intendedUntrackedStatus(t, repo, intendedUntrackedSelectArgs(digest, "candidate.txt")...)
			case "declared_exclude":
				reviewEnabledHome(t)
				repo = initReviewCLIRepo(t)
				writeUndeclaredWorkspaceFile(t, repo, "candidate.txt", "candidate\n", 0o644)
				digest, _ := intendedUntrackedSelection(t, intendedUntrackedStatus(t, repo))
				status = intendedUntrackedStatus(t, repo, "--untracked-scope=exclude", "--expected-untracked-inventory="+digest)
			case "rdd_disabled":
				reviewModeHome(t)
				repo = initReviewCLIRepo(t)
				if err := RunReviewMode([]string{"disable", "--cwd", repo}, io.Discard); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(repo, "tracked.txt"), []byte("changed\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				writeUndeclaredWorkspaceFile(t, repo, "candidate.txt", "candidate\n", 0o644)
				status = intendedUntrackedStatus(t, repo)
				if status.NextTransition == nil || status.NextTransition.Kind != reviewNextTransitionStop || status.NextTransition.ReasonCode != "rdd_disabled" {
					t.Fatalf("rdd_disabled fixture transition = %#v, want stop rdd_disabled", status.NextTransition)
				}
			}
			builder := reviewtransaction.SnapshotBuilder{Repo: repo}
			_, wantDigest, err := builder.IntendedUntrackedInventory(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if wantDigest == "" || status.EligibleUntrackedInventory != wantDigest {
				t.Fatalf("%s eligible_untracked_inventory = %q, want independently computed %q", scenario, status.EligibleUntrackedInventory, wantDigest)
			}
		})
	}
}

// TestStagedProjectionOmitsEligibleUntrackedInventoryKey is design.md's R3:
// staged does not inspect untracked files by design, so the key must be
// structurally absent from the serialized envelope, not present with an
// empty value — a struct field check cannot distinguish the two and would
// pass on the exact defect this change fixes.
func TestStagedProjectionOmitsEligibleUntrackedInventoryKey(t *testing.T) {
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	writeReviewStartCandidate(t, repo, "candidate.go", "package candidate\n\nfunc staged() {}\n", 0o644)
	runReviewCLIGit(t, repo, "add", "candidate.go")

	var output bytes.Buffer
	if err := RunReview([]string{
		"status", "--cwd", repo, "--contract", ReviewIntegrationContractV2, "--next-transition", "--projection", "staged",
	}, &output); err != nil {
		t.Fatalf("staged STATUS: %v\n%s", err, output.String())
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(output.Bytes(), &fields); err != nil {
		t.Fatal(err)
	}
	if _, ok := fields["eligible_untracked_inventory"]; ok {
		t.Fatalf("staged STATUS carries eligible_untracked_inventory, want the key structurally absent: %s", output.String())
	}
}

// Issue #4311: the published v1 schema asked a host for changed-path OBJECTS
// (start.schema.json#/$defs/changed_path) while the sole implementation
// authority decodes intended_untracked as []string and every
// --intended-untracked flag carries one repo-relative path. A host that
// followed the published representation therefore got the preflight refusal
// `--intended-untracked-selection must be exact ...` for the exact envelope
// the schema told it to send. The schema now publishes the string
// representation, and the object representation stays refused.
func TestIntendedUntrackedSelectionPublishedSchemaMatchesDecoderRepresentation(t *testing.T) {
	const inventory = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	envelope := func(entries string) []byte {
		return []byte(`{"schema":"` + reviewIntendedUntrackedSelectionSchema + `","untracked_scope":"select","expected_untracked_inventory":"` + inventory + `","intended_untracked":` + entries + `}`)
	}
	objectEnvelope := envelope(`[{"path":"docs/chosen.md","status":"A","old_mode":"000000","new_mode":"100644","deleted":false,"type_changed":false,"mode_only":false,"intended_untracked":true}]`)
	schema := compileWholeNativeStatusSchema(t, "intended-untracked-selection.schema.json")

	t.Run("published schema accepts the decoder's string entries", func(t *testing.T) {
		validatePublishedReviewSchema(t, schema, envelope(`["docs/chosen.md"]`))
	})
	t.Run("published schema rejects the retired object entries", func(t *testing.T) {
		var document any
		if err := json.Unmarshal(objectEnvelope, &document); err != nil {
			t.Fatal(err)
		}
		if err := schema.Validate(document); err == nil {
			t.Fatal("published intended-untracked-selection schema accepted a changed-path object entry; the decoder accepts []string entries only")
		}
	})
	t.Run("published schema rejects empty path entries", func(t *testing.T) {
		var document any
		if err := json.Unmarshal(envelope(`[""]`), &document); err != nil {
			t.Fatal(err)
		}
		if err := schema.Validate(document); err == nil {
			t.Fatal("published intended-untracked-selection schema accepted an empty path entry; every --intended-untracked flag carries one repo-relative path")
		}
	})
	t.Run("object representation is refused at preflight", func(t *testing.T) {
		t.Setenv(reviewPiHostRelayContractEnvironment, reviewPiHostRelayContract)
		reviewEnabledHome(t)
		repo := initReviewCLIRepo(t)
		writeUndeclaredWorkspaceFile(t, repo, "docs/chosen.md", "# Chosen\n", 0o644)
		writeReviewStartCandidate(t, repo, "docs/tracked.md", "# Tracked\n", 0o644)

		status := intendedUntrackedStatus(t, repo, "--agent", "opencode")
		submission := status.NextTransition.Collect.Inputs[0].Submission
		if submission == nil || submission.Value == nil || submission.Value.Schema != reviewIntendedUntrackedSelectionSchema {
			t.Fatalf("selection submission = %#v", submission)
		}
		tokens := append([]string{submission.OperationToken, "--cwd", repo}, submission.ArgumentTokens...)
		for index := range tokens {
			tokens[index] = strings.ReplaceAll(tokens[index], reviewSubmissionValuePlaceholder, string(objectEnvelope))
		}
		var output bytes.Buffer
		err := RunReview(tokens, &output)
		if err == nil {
			t.Fatalf("object representation was accepted; output=%s", output.String())
		}
		var typed *ReviewIntegrationFailureError
		if !errors.As(err, &typed) {
			t.Fatalf("object representation refusal = %v, want a negotiated failure", err)
		}
		var emitted ReviewIntegrationFailure
		decodeStrictReviewJSON(t, output.Bytes(), &emitted)
		for name, failure := range map[string]ReviewIntegrationFailure{"stdout": emitted, "typed": typed.Failure} {
			if failure.Schema != ReviewIntegrationFailureSchemaV2 || failure.Contract != ReviewIntegrationContractV2 ||
				failure.Phase != "preflight" || failure.Code != "invalid_request" || failure.MutationOutcome != ReviewMutationNotStarted {
				t.Fatalf("%s refusal envelope = %#v", name, failure)
			}
		}
		assertNoUntrackedSelectionAuthority(t, repo)
	})
}
