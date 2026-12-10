package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
	"github.com/gentleman-programming/gentle-ai/v5/internal/reviewtransaction"
)

const reviewIntendedUntrackedSelectionSchema = "gentle-ai.review-intended-untracked-selection/v1"
const reviewIntendedUntrackedSelectionSchemaName = "intended-untracked-selection"
const reviewBoundSelectionContractEnv = "GENTLE_AI_BOUND_SELECTION_CONTRACT"
const reviewBoundSelectionContract = "gentle-ai.review-bound-selection/v1"

// reviewIntendedUntrackedInventoryCommand is the runnable form of the STATUS
// that publishes the canonical untracked inventory. `--next-transition` is
// refused without a negotiated contract and runtime identity, so a refusal
// that names the bare form sends the operator to a command that fails
// (issue #2895).
const reviewIntendedUntrackedInventoryCommand = "gentle-ai review status --cwd <repo> --contract " + ReviewIntegrationContractV2 + " --agent <runtime> --next-transition"

type reviewRepeatedPathFlag []string

func (paths *reviewRepeatedPathFlag) String() string { return strings.Join(*paths, "\n") }
func (paths *reviewRepeatedPathFlag) Set(value string) error {
	*paths = append(*paths, value)
	return nil
}

type reviewSingleValueFlag struct {
	value string
	set   bool
}

func (flag *reviewSingleValueFlag) String() string { return flag.value }
func (flag *reviewSingleValueFlag) Set(value string) error {
	if flag.set {
		return errors.New("untracked scope flags may only be specified once; rerun gentle-ai review start with one declaration")
	}
	flag.value, flag.set = value, true
	return nil
}

type reviewIntendedUntrackedScope struct {
	Inventory, Intended      []string
	Digest                   string
	NeedsSelection, Declared bool
}

func reviewIntendedUntrackedDeclared(mode reviewSingleValueFlag, selected reviewRepeatedPathFlag, digest reviewSingleValueFlag) bool {
	return mode.set || len(selected) != 0 || digest.set
}

type reviewIntendedUntrackedSelection struct {
	Schema            string   `json:"schema"`
	UntrackedScope    string   `json:"untracked_scope"`
	ExpectedInventory string   `json:"expected_untracked_inventory"`
	Intended          []string `json:"intended_untracked"`
}

var reviewIntendedUntrackedSelectionFields = []string{"schema", "untracked_scope", "expected_untracked_inventory", "intended_untracked"}

func decodeReviewIntendedUntrackedSelection(raw string) (reviewSingleValueFlag, reviewRepeatedPathFlag, reviewSingleValueFlag, error) {
	// Clients compose this answer from the collect arguments (issue #4370), so
	// a field that does not belong is named rather than folded into "exact".
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(raw), &fields) == nil {
		var unknown []string
		for name := range fields {
			if !slices.Contains(reviewIntendedUntrackedSelectionFields, name) {
				unknown = append(unknown, name)
			}
		}
		if len(unknown) > 0 {
			slices.Sort(unknown)
			return reviewSingleValueFlag{}, nil, reviewSingleValueFlag{}, fmt.Errorf("--intended-untracked-selection has unknown JSON fields: %s; it takes only %s; see 'gentle-ai review schema %s'", strings.Join(unknown, ", "), strings.Join(reviewIntendedUntrackedSelectionFields, ", "), reviewIntendedUntrackedSelectionSchemaName)
		}
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	var value reviewIntendedUntrackedSelection
	if err := decoder.Decode(&value); err != nil || decoder.Decode(&struct{}{}) != io.EOF || value.Schema != reviewIntendedUntrackedSelectionSchema || value.Intended == nil {
		// refusal:by-design operator-knowledge: only the caller can supply the exact provider-owned intended-untracked selection JSON.
		return reviewSingleValueFlag{}, nil, reviewSingleValueFlag{}, errors.New("--intended-untracked-selection must be exact gentle-ai.review-intended-untracked-selection/v1 JSON")
	}
	var emptyFields []string
	if value.UntrackedScope == "" {
		emptyFields = append(emptyFields, "untracked_scope")
	}
	if value.ExpectedInventory == "" {
		emptyFields = append(emptyFields, "expected_untracked_inventory")
	}
	if len(emptyFields) > 0 {
		return reviewSingleValueFlag{}, nil, reviewSingleValueFlag{}, fmt.Errorf("--intended-untracked-selection requires non-empty JSON fields: %s; see 'gentle-ai review schema %s'", strings.Join(emptyFields, ", "), reviewIntendedUntrackedSelectionSchemaName)
	}
	return reviewSingleValueFlag{value: value.UntrackedScope, set: true}, reviewRepeatedPathFlag(value.Intended), reviewSingleValueFlag{value: value.ExpectedInventory, set: true}, nil
}

func reviewIntendedUntrackedScopeForTarget(ctx context.Context, builder reviewtransaction.SnapshotBuilder, mode reviewSingleValueFlag, selected reviewRepeatedPathFlag, expectedDigest reviewSingleValueFlag) (reviewIntendedUntrackedScope, error) {
	return intendedUntrackedScopeForTarget(ctx, builder, mode, selected, expectedDigest, reviewIntendedUntrackedInventoryCommand, "gentle-ai review start")
}

// intendedUntrackedDeclarationShape validates the flag-shape of an untracked
// declaration (a mode is present, the mode is exclude or select, exclude
// takes no selected paths, select takes at least one) without reading the
// workspace. It is the sole shape authority shared by the pre-attempt scope
// builder and the finish/settle settlement path (design decision 7): the
// runtime ledger already performs the workspace-dependent pairing,
// canonicalization, freshness, and eligibility checks, and does so better
// than a duplicate CLI-side workspace read could.
func intendedUntrackedDeclarationShape(mode reviewSingleValueFlag, selected reviewRepeatedPathFlag, expectedDigest reviewSingleValueFlag, digest, inventoryCommand, selectionCommand string) error {
	if !mode.set || !expectedDigest.set {
		// refusal:by-design operator-knowledge: only the caller can choose whether to exclude or select the current untracked population.
		return fmt.Errorf("untracked selection requires --untracked-scope and --expected-untracked-inventory; run `%s` to obtain the canonical inventory, then rerun `%s`", inventoryCommand, selectionCommand)
	}
	switch mode.value {
	case "exclude":
		if len(selected) != 0 {
			// refusal:by-design operator-knowledge: only the caller can decide whether the named paths should be selected or the population excluded.
			return fmt.Errorf("--untracked-scope=exclude does not accept --intended-untracked; run `%s` to refresh the canonical inventory, then rerun `%s --untracked-scope=select`", inventoryCommand, selectionCommand)
		}
	case "select":
		if len(selected) == 0 {
			// refusal:by-design operator-knowledge: only the caller knows which eligible paths it intends to include.
			return fmt.Errorf("--untracked-scope=select requires at least one --intended-untracked; run `%s` to refresh the canonical inventory, then rerun `%s --untracked-scope=select --intended-untracked=<repo-relative-path> --expected-untracked-inventory=%s`", inventoryCommand, selectionCommand, digest)
		}
	default:
		// refusal:by-design operator-knowledge: only the caller can choose the intended selection mode for its workspace.
		return fmt.Errorf("--untracked-scope must be exclude or select, got %q; run `%s` to obtain the canonical inventory, then rerun `%s`", mode.value, inventoryCommand, selectionCommand)
	}
	return nil
}

func intendedUntrackedScopeForTarget(ctx context.Context, builder reviewtransaction.SnapshotBuilder, mode reviewSingleValueFlag, selected reviewRepeatedPathFlag, expectedDigest reviewSingleValueFlag, inventoryCommand, selectionCommand string) (reviewIntendedUntrackedScope, error) {
	inventory, digest, err := builder.IntendedUntrackedInventory(ctx)
	if err != nil {
		return reviewIntendedUntrackedScope{}, err
	}
	scope := reviewIntendedUntrackedScope{Inventory: inventory, Intended: []string{}, Digest: digest, Declared: reviewIntendedUntrackedDeclared(mode, selected, expectedDigest)}
	if len(inventory) == 0 && !scope.Declared {
		return scope, nil
	}
	if !scope.Declared {
		scope.NeedsSelection = true
		return scope, nil
	}
	if err := intendedUntrackedDeclarationShape(mode, selected, expectedDigest, digest, inventoryCommand, selectionCommand); err != nil {
		return reviewIntendedUntrackedScope{}, err
	}
	intended, err := builder.ValidateIntendedUntrackedSelection(ctx, expectedDigest.value, selected)
	if err != nil {
		return reviewIntendedUntrackedScope{}, err
	}
	scope.Digest, scope.Intended = expectedDigest.value, intended
	return scope, nil
}

func reviewIntendedUntrackedSelectionRequired(scope reviewIntendedUntrackedScope) error {
	return intendedUntrackedSelectionRequired(scope, reviewIntendedUntrackedInventoryCommand, "gentle-ai review start")
}

func intendedUntrackedSelectionRequired(scope reviewIntendedUntrackedScope, inventoryCommand, selectionCommand string) error {
	// refusal:by-design operator-knowledge: only the caller can choose whether to exclude or select the eligible untracked paths.
	return fmt.Errorf("untracked files require an explicit declaration; run `%s` to obtain the canonical inventory, then rerun `%s` with --untracked-scope=exclude --expected-untracked-inventory=%s or --untracked-scope=select --intended-untracked=<repo-relative-path> --expected-untracked-inventory=%s", inventoryCommand, selectionCommand, scope.Digest, scope.Digest)
}

func reviewIntendedUntrackedCollection(status ReviewTargetStatusResult, scope reviewIntendedUntrackedScope, agent model.AgentID, requestedLineage string) ReviewNextTransition {
	paths, _ := json.Marshal(scope.Inventory)
	input := ReviewTransitionInput{Name: "intended_untracked_selection", Schema: reviewIntendedUntrackedSelectionSchema, CaptureOperation: "external.select_intended_untracked", Arguments: append(reviewTargetArguments(status), ReviewTransitionArgument{Name: "eligible_paths_json", Value: string(paths)}, ReviewTransitionArgument{Name: "expected_untracked_inventory", Value: scope.Digest})}
	// Keep the legacy descriptor for named runtimes; older Pi needs it to
	// decode STATUS, but it cannot replay a bound selection with that tuple.
	if agent != "" {
		tokens := []string{"--contract=" + ReviewIntegrationContractV2, "--next-transition=true", "--agent=" + string(agent)}
		bound := (status.Schema == ReviewIntegrationStatusSchemaV9 || status.Schema == ReviewIntegrationStatusSchemaV10) && requestedLineage != "" && status.Authority != nil && requestedLineage == status.Authority.LineageID
		if bound && os.Getenv(reviewBoundSelectionContractEnv) == reviewBoundSelectionContract {
			tokens = append(tokens, "--lineage="+requestedLineage)
		}
		tokens = append(tokens, reviewIntendedUntrackedSelectorTokens(status.Projection.Kind, status.Projection.BaseTree)...)
		tokens = append(tokens, "--intended-untracked-selection="+reviewSubmissionValuePlaceholder)
		input.Submission = &ReviewTransitionSubmission{OperationToken: "status", ArgumentTokens: tokens, Value: &ReviewTransitionSubmissionValue{Slot: "intended_untracked_selection", Domain: "schema_bound_json", Schema: reviewIntendedUntrackedSelectionSchema, SubstitutionLocation: len(tokens) - 1}}
	}
	return reviewCollectTransition("intended_untracked_selection_required", input)
}

// reviewIntendedUntrackedSelectorTokens names the target selector the
// selected-STATUS submission replays. A base-diff or workspace-overlay STATUS
// also inspects untracked files, so its submission must re-enter that same
// target instead of a current-changes workspace one.
func reviewIntendedUntrackedSelectorTokens(kind reviewtransaction.TargetKind, baseTree string) []string {
	switch kind {
	case reviewtransaction.TargetBaseDiff:
		return []string{"--base-ref=" + baseTree, "--committed-only=true"}
	case reviewtransaction.TargetBaseWorkspaceOverlay:
		return []string{"--base-ref=" + baseTree, "--workspace-overlay=true"}
	}
	return []string{"--projection=workspace"}
}

// reviewUntrackedInventoryContainsSelection reports whether every frozen
// selected path remains eligible in the live untracked inventory. Additional
// unselected paths stay outside the immutable review target and therefore do
// not invalidate a correction lineage that never had authority to add them.
func reviewUntrackedInventoryContainsSelection(inventory, selected []string) bool {
	if len(selected) == 0 || len(inventory) < len(selected) {
		return false
	}
	available := make(map[string]struct{}, len(inventory))
	for _, path := range inventory {
		available[path] = struct{}{}
	}
	for _, path := range selected {
		if _, ok := available[path]; !ok {
			return false
		}
	}
	return true
}

func reviewStartIntendedUntrackedArguments(scope reviewIntendedUntrackedScope) []ReviewTransitionArgument {
	if !scope.Declared {
		return nil
	}
	arguments := []ReviewTransitionArgument{
		{Name: "untracked-scope", Value: map[bool]string{true: "select", false: "exclude"}[len(scope.Intended) != 0]},
		{Name: "expected-untracked-inventory", Value: scope.Digest},
	}
	for _, path := range scope.Intended {
		arguments = append(arguments, ReviewTransitionArgument{Name: "intended-untracked", Value: path})
	}
	return arguments
}
