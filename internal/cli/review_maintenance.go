package cli

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"io"
	"slices"

	"github.com/gentleman-programming/gentle-ai/v5/internal/reviewtransaction"
)

func runReviewMaintenance(ctx context.Context, args []string, stdout io.Writer) error {
	flags := newReviewFlagSet("review maintenance", stdout, "Inspect eligibility only: review.reclaim or none for one isolated empty incomplete compact directory. The binding identifies the inspection target, not permission to execute. Supply each flag once.")
	var cwd, lineage reviewRepeatedPathFlag
	flags.Var(&cwd, "cwd", "repository path (default .)")
	flags.Var(&lineage, "lineage", "explicit compact lineage")
	// Only the parser knows whether --help was consumed as a selector value.
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return reviewPreflightError(err)
	}
	// guard:population maintenance-selectors fail-closed: require one nonempty lineage, at most one nonempty cwd and no positional arguments.
	if flags.NArg() != 0 || len(lineage) != 1 || lineage[0] == "" || len(cwd) > 1 || slices.Contains(cwd, "") {
		return errors.New("supply each flag once with a non-empty value: gentle-ai review maintenance --cwd ROOT --lineage ID")
	}
	result, err := reviewtransaction.CompactMaintenance(ctx, cmp.Or(cwd.String(), "."), lineage[0], authorizeReviewAuthorityMutation)
	if err != nil {
		return err
	}
	return encodeReviewJSON(stdout, result)
}
