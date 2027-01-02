package app

import (
	"fmt"
	"io"

	"github.com/gentleman-programming/gentle-ai/v5/internal/momentum"
	"github.com/gentleman-programming/gentle-ai/v5/internal/oddruntime"
)

func printHelp(w io.Writer, version string) {
	fmt.Fprintf(w, `gentle-ai — Gentle-AI: Ecosystem, Frameworks, Workflows (%s)

USAGE
  gentle-ai                     Launch interactive TUI
  gentle-ai <command> [flags]

COMMANDS
  install      Configure AI coding agents on this machine
  uninstall    Remove Gentle AI managed files from this machine
  sync         Sync agent configs and skills to current version
               GGA preserves existing literal providers; initializes only from mapped agents.
               Missing mappings or unsafe shell config leave config unchanged with guidance.
  %s
               Read one host hook event from stdin; reassess active work at most once
  %s
               Check ODD delegation or return a reminder for one native hook event from stdin
               --gpui (Antigravity only): track update_steps instead of task.md
  codegraph init --cwd <project-root>
               Initialize a project's CodeGraph index; codegraph [init] --help shows local help
  skill-registry refresh [--force] [--quiet] [--no-gitignore] [--cwd <project>]
               Rescan disk skills and update the shared index only when bytes change
  skill-registry list [--json] [--cwd <project>]
               List the same disk skill winners without writing
  skill-registry load <path> [--cwd <project>]
               Install a curated registry verbatim; normal refresh preserves it (--force regenerates)
  review start [--cwd <repo>] [--base-ref <ref>] [--focus <risk|resilience|readability|reliability>] [--locale <en|es>]
  review capture-result --lineage <id> --target <id> --lens <lens> --order <n> --input <review.json>
               Admit one reviewer result; the final capture closes and burns its review
  review capture-correction-plan --lineage <id> --target <id> --expected-revision <rev> --request-hash <hash> --correction-lines <n>
               Capture the positive bounded correction forecast before editing
  review capture-refuter --lineage <id> --target <id> --expected-revision <rev> --input <refuter.json>
               Admit the provider-bound refuter result when STATUS requests it
  review capture-validation --lineage <id> --target <id> --expected-revision <rev> --request-hash <hash> --input <validator.json>
               Admit targeted validator evidence; a passing capture closes and burns its review
  review inspect-candidate --repository-context <handle> --expected-revision <rev> --lineage <id> --target <id> --lens <lens> --order <n> --operation <operation>
               Read one bounded immutable candidate view through provider authority
  review validate --gate <gate> [--cwd <repo>]
               Validate delivery-gate syntax; ordinary repository policy decides delivery
  review status [--cwd <repo>]
               Read-only inventory of compact-v2 authority
  review repair --preflight [--cwd <repo>]
               Classify the complete authority inventory before provider-owned repair
  review mode <enable|disable|status> [--cwd <repo>] [--scope <global|clone>]
               User-owned kill switch; off wins, no clone inherits an override,
               status never mutates, and re-enabling applies to future candidates only
               'review start' asks per candidate before a review that would do work;
               accepting covers that candidate only and nothing is granted for later candidates,
               'not now' applies to that candidate only and persists nothing, turning reviews
               off for good needs a deliberate 'gentle-ai review mode disable', and a session
               without a terminal reviews the change and says so instead of asking

COMPATIBILITY COMMANDS
  review-resume --cwd <repo> --lineage <id>
               Read shipped v1 authority without mutation
  review-bundle-export --cwd <repo> --lineage <id> --out <path>
               Export a read-only legacy v1 chain transport
  review-bundle-import --cwd <repo> --bundle <path> [--receipt <path> --request <path>]
               Import a read-only legacy v1 transport
  review-validate --cwd <repo> --receipt <path> (--request <path> | --lineage <id> --gate <gate>)
               Validate read-only legacy v1 authority; ordinary repository policy decides delivery
               Bundle, policy, ledger, fix-delta, evidence, CI, and release flags are compatibility inputs
  update       Check for available updates
  upgrade      Apply updates to managed tools
  telemetry <status|enable|disable|preview|trigger> [--json]
               Anonymous, opt-out usage telemetry; preview shows the exact payload without sending it;
               trigger runs the opportunistic check for hosts that never call install/update/sync
  restore      Restore a config backup
  doctor       Run ecosystem health diagnostics (bounded tool version probes)
  version      Print version

FLAGS
  --help, -h    Show global help; every review subcommand also supports help

Run 'gentle-ai help' for this message.
Documentation: https://github.com/Gentleman-Programming/gentle-ai
`, version, momentum.HookUsage, oddruntime.HookUsage)
}
