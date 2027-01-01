package cli

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"

	"github.com/gentleman-programming/gentle-ai/v5/internal/reviewtransaction"
)

func runReviewMaintenance(ctx context.Context, args []string, stdout io.Writer) error {
	flags := newReviewFlagSet("review maintenance", stdout, "Report review.reclaim or none for one isolated empty incomplete compact directory. Supply the binding to record a logical marker only. The directory remains visible and occupied. No reuse or approval. Supply each flag once.")
	var cwd, lineage, binding reviewRepeatedPathFlag
	flags.Var(&cwd, "cwd", "repository path (default .)")
	flags.Var(&lineage, "lineage", "explicit compact lineage")
	flags.Var(&binding, "binding", "exact opaque maintenance binding to execute")
	// Only the parser knows whether --help was consumed as a selector value.
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return reviewPreflightError(err)
	}
	// guard:population maintenance-selectors fail-closed: require one nonempty lineage, at most one nonempty value each for cwd and binding, and no positional arguments.
	if flags.NArg() != 0 || len(lineage) != 1 || lineage[0] == "" || len(cwd) > 1 || len(binding) > 1 || slices.Contains(cwd, "") || slices.Contains(binding, "") {
		usage := "supply each flag once with a non-empty value: gentle-ai review maintenance --cwd ROOT --lineage ID"
		if len(binding) > 0 {
			usage += " [--binding EXACT]"
		}
		return errors.New(usage)
	}
	result, err := reviewtransaction.CompactMaintenance(ctx, cmp.Or(cwd.String(), "."), lineage[0], binding.String(), authorizeReviewAuthorityMutation)
	if err != nil && result.Record == nil {
		return err
	}
	encodeErr := encodeReviewJSON(stdout, result)
	if encodeErr != nil && result.Record != nil && result.Record.Status == reviewtransaction.CompactReclaimCommitted {
		return fmt.Errorf("maintenance publication uncertain: %w", encodeErr)
	}
	return errors.Join(err, encodeErr)
}
