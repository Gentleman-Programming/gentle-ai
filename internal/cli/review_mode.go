package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/gentleman-programming/gentle-ai/v5/internal/pathquote"
	"github.com/gentleman-programming/gentle-ai/v5/internal/reviewtransaction"
	"github.com/gentleman-programming/gentle-ai/v5/internal/state"
)

// ReviewModeSchema identifies the user-facing kill-switch projection.
const ReviewModeSchema = "gentle-ai.review-mode/v1"

const (
	reviewModeScopeGlobal = "global"
	reviewModeScopeClone  = "clone"
	reviewModeScopeBoth   = "both"
)

// ReviewModeResult reports what the command did and the resulting effective
// mode with both of its sources. It carries no review outcome.
type ReviewModeResult struct {
	Schema    string                          `json:"schema"`
	Operation string                          `json:"operation"`
	Scope     string                          `json:"scope"`
	Status    reviewtransaction.RDDModeStatus `json:"status"`
}

// RunReviewMode is the user-controlled receipt-driven-development switch.
// Receipt-driven development is opt-out: with no source expressing an opinion it
// resolves to on without persisting a user decision. The global
// mode lives in uncommitted user state; the clone-local override lives under
// this clone's Git common directory and can only disable. Any off wins, status
// never mutates, and enabling applies to future candidates only.
func RunReviewMode(args []string, stdout io.Writer) error {
	if len(args) == 1 && args[0] == "session-hook" {
		// Retired with the consent question. Codex hooks already set up for it
		// must not fail: read the event they send and do nothing.
		_, _ = io.Copy(io.Discard, os.Stdin)
		return nil
	}
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		_, _ = fmt.Fprintln(stdout, "Usage: gentle-ai review mode <enable|disable|status> [--cwd <repo>] [--scope <global|clone>] [--expected-revision <revision>] [--global-only] [--json]")
		_, _ = fmt.Fprintln(stdout, "User-owned switch. Receipt-driven development is on by default. While it is on, due reviews run without asking and use models: run 'gentle-ai review mode disable' to opt out. Any off wins: a repository may disable it for this clone but can never require it, and no other clone inherits the override. status is read-only and reports both sources plus the effective mode. Enabling applies to future candidates only.")
		_, _ = fmt.Fprintln(stdout, "--global-only reads or writes only the global HOME source, without repository resolution; it requires global scope and no --expected-revision. This is a global-source view, not a project override: clone-local off still wins in ordinary status and later review operations.")
		return nil
	}
	operation := args[0]
	switch operation {
	case "enable", "disable", "status":
	default:
		return fmt.Errorf("unknown review mode command %q", operation)
	}

	flags := newReviewFlagSet("review mode "+operation, stdout, "Read or set the user-controlled receipt-driven-development kill switch.")
	cwd := flags.String("cwd", ".", "repository path")
	scope := flags.String("scope", reviewModeScopeGlobal, "mode source to write: global or clone")
	expectedRevision := flags.String("expected-revision", "", "exact clone-local revision this write replaces")
	globalOnly := flags.Bool("global-only", false, "read/write only the global HOME source; no repository resolution or project override (global scope only)")
	emitJSON := flags.Bool("json", false, "emit the machine-readable review mode result")
	if err := parseReviewFlags(flags, args[1:]); err != nil {
		return err
	}
	if reviewHelpRequested(args[1:]) {
		return nil
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected review mode argument %q", flags.Arg(0))
	}
	selectedScope := strings.TrimSpace(*scope)
	switch selectedScope {
	case reviewModeScopeGlobal, reviewModeScopeClone:
	default:
		return fmt.Errorf("unknown review mode scope %q", *scope)
	}
	revisionProvided := false
	flags.Visit(func(current *flag.Flag) {
		if current.Name == "expected-revision" {
			revisionProvided = true
		}
	})
	if *globalOnly && (selectedScope != reviewModeScopeGlobal || revisionProvided) {
		return errors.New("--global-only requires --scope global (the default) and cannot be combined with --expected-revision; run `gentle-ai review mode help` for supported combinations")
	}

	ctx := context.Background()
	result := ReviewModeResult{Schema: ReviewModeSchema, Operation: operation, Scope: selectedScope}
	var err error
	if *globalOnly {
		result.Status, err = runGlobalOnlyReviewMode(operation)
	} else if operation == "status" {
		result.Scope = reviewModeScopeBoth
		result.Status, err = ReviewModeStatus(ctx, *cwd)
	} else if selectedScope == reviewModeScopeGlobal {
		result.Status, err = SetGlobalReviewMode(ctx, *cwd, operation == "enable")
	} else {
		result.Status, err = applyReviewMode(ctx, *cwd, operation, selectedScope, *expectedRevision, revisionProvided)
	}
	// #4670: a status that could not be resolved carries the fail-closed
	// projection, not a decision, so the human surface must not render it as
	// one. #5533: a failed enable or disable carries the same projection.
	unavailable := err != nil && !reviewModeStatusResolved(result.Status)
	if emitErr := emitReviewMode(stdout, result, *emitJSON, unavailable); emitErr != nil && err == nil {
		return emitErr
	}
	return err
}

// reviewModeStatusResolved reports whether status is a resolution rather than
// the fail-closed projection. It is read from the state, never the error: a
// refusal such as clearing a clone override under a global off, or a write
// that applied only for this build, still returns what was resolved. A
// resolved status names a source that holds the value it reports; the
// fail-closed projection names a source while both sources stay unset, or no
// source at all.
func reviewModeStatusResolved(status reviewtransaction.RDDModeStatus) bool {
	switch status.Source {
	case reviewtransaction.RDDModeSourceDefault:
		return status.Global == reviewtransaction.RDDModeUnset &&
			status.CloneLocal == reviewtransaction.RDDModeUnset &&
			status.Effective == reviewtransaction.RDDModeOn
	case reviewtransaction.RDDModeSourceGlobal:
		return status.Global != reviewtransaction.RDDModeUnset
	case reviewtransaction.RDDModeSourceCloneLocal:
		return status.CloneLocal != reviewtransaction.RDDModeUnset
	default:
		return false
	}
}

// reviewModeStatus is strictly read-only: it never creates user state and never
// creates repository state.
// ReviewModeStatus resolves the persisted review-mode sources without mutating them.
func ReviewModeStatus(ctx context.Context, repo string) (reviewtransaction.RDDModeStatus, error) {
	return reviewModeStatus(ctx, repo)
}

// SetGlobalReviewMode changes only the global review-mode source and returns the
// resolved status for the requested repository.
func SetGlobalReviewMode(ctx context.Context, repo string, enabled bool) (reviewtransaction.RDDModeStatus, error) {
	operation := "disable"
	if enabled {
		operation = "enable"
	}
	return applyReviewMode(ctx, repo, operation, reviewModeScopeGlobal, "", false)
}

func reviewModeStatus(ctx context.Context, repo string) (reviewtransaction.RDDModeStatus, error) {
	global, err := readGlobalRDDMode()
	if err != nil {
		return reviewtransaction.RDDModeStatus{Schema: reviewtransaction.RDDModeStatusSchema, Effective: reviewtransaction.RDDModeOff}, err
	}
	status, err := reviewtransaction.ResolveRDDMode(ctx, repo, global)
	if err != nil && reviewtransaction.ReviewRootResolutionReportsNoRepository(err) {
		return globalOnlyReviewModeStatus(global), nil
	}
	return status, reviewModeUnreadable(ctx, repo, global, err)
}

// runGlobalOnlyReviewMode deliberately never resolves a repository, including
// when constructing a refusal. The ordinary two-source API remains unchanged.
func runGlobalOnlyReviewMode(operation string) (reviewtransaction.RDDModeStatus, error) {
	disabled := reviewtransaction.RDDModeStatus{Schema: reviewtransaction.RDDModeStatusSchema, Effective: reviewtransaction.RDDModeOff}
	if operation != "status" {
		if err := writeGlobalRDDMode(operation); err != nil {
			return disabled, err
		}
	}
	global, err := readGlobalRDDMode()
	if err != nil {
		return disabled, err
	}
	status := globalOnlyReviewModeStatus(global)
	if reviewtransaction.RDDModeValueUnintelligible(global.Value) {
		status.Source = reviewtransaction.RDDModeSourceGlobal
		cause := fmt.Errorf("%w: %q", reviewtransaction.ErrRDDModeUnknown, global.Value)
		home, homeErr := os.UserHomeDir()
		if homeErr != nil {
			return status, cause
		}
		return status, &ReviewModeUnreadableError{
			Scopes: []ReviewModeUnreadableScope{{Scope: reviewModeScopeGlobal, Path: state.Path(home), GlobalOnly: true}},
			Cause:  cause,
		}
	}
	return status, nil
}

func globalOnlyReviewModeStatus(global reviewtransaction.RDDGlobalMode) reviewtransaction.RDDModeStatus {
	status := reviewtransaction.RDDModeStatus{
		Schema:     reviewtransaction.RDDModeStatusSchema,
		Global:     reviewtransaction.RDDModeUnset,
		CloneLocal: reviewtransaction.RDDModeUnset,
		Effective:  reviewtransaction.RDDModeOff,
		Source:     reviewtransaction.RDDModeSourceDefault,
	}
	switch strings.TrimSpace(global.Value) {
	case "":
		status.Effective = reviewtransaction.RDDModeOn
	case string(reviewtransaction.RDDModeOn):
		status.Global = reviewtransaction.RDDModeOn
		status.Effective = reviewtransaction.RDDModeOn
		status.Source = reviewtransaction.RDDModeSourceGlobal
	case string(reviewtransaction.RDDModeOff):
		status.Global = reviewtransaction.RDDModeOff
		status.Effective = reviewtransaction.RDDModeOff
		status.Source = reviewtransaction.RDDModeSourceGlobal
	}
	return status
}

// ReviewModeUnreadableScope names one kill-switch source whose persisted value
// cannot be read as a mode, the file that holds it, and the repository that
// file belongs to.
type ReviewModeUnreadableScope struct {
	Scope      string
	Path       string
	Repo       string
	GlobalOnly bool
}

func (scope ReviewModeUnreadableScope) label() string {
	if scope.Scope == reviewModeScopeClone {
		return "clone-local"
	}
	return "global"
}

// commands names the two invocations that overwrite this scope. Both are
// complete as printed: the clone-local scope carries the repository it belongs
// to, because a clone-local record is only reachable through its own clone.
func (scope ReviewModeUnreadableScope) commands() []string {
	suffix := " --scope=" + scope.Scope
	if scope.GlobalOnly {
		suffix += " --global-only"
	}
	if scope.Scope == reviewModeScopeClone {
		suffix += " --cwd " + scope.Repo
	}
	return []string{
		"`gentle-ai review mode enable" + suffix + "`",
		"`gentle-ai review mode disable" + suffix + "`",
	}
}

// ReviewModeUnreadableError reports a kill-switch record that exists but cannot
// be read as a mode. Failing closed is deliberate and stays exactly as it was:
// an unintelligible switch is not a disabled switch, so it resolves to managed
// and every start and mutation still refuses. What the refusal has to carry is
// the file holding the value and the command that overwrites it, both of which
// the product already knows and neither of which it used to say.
type ReviewModeUnreadableError struct {
	Scopes []ReviewModeUnreadableScope
	Cause  error
}

func (err *ReviewModeUnreadableError) Unwrap() error { return err.Cause }

func (err *ReviewModeUnreadableError) Error() string {
	places := make([]string, 0, len(err.Scopes))
	commands := make([]string, 0, 2*len(err.Scopes))
	for _, scope := range err.Scopes {
		places = append(places, fmt.Sprintf("the %s value in %s", scope.label(), scope.Path))
		commands = append(commands, scope.commands()...)
	}
	subject := strings.Join(places, " and ")
	if len(places) > 1 {
		subject = "both review mode sources hold a value this product cannot read as a mode: " + subject
	} else {
		subject += " is not a mode this product can read"
	}
	return fmt.Sprintf(
		"%s; an unreadable switch is not a disabled switch, so receipt-driven development stays managed until the value is overwritten: run %s to turn reviews on, or %s to turn them off",
		subject,
		strings.Join(reviewModeCommandsByVerb(commands, "enable"), " and "),
		strings.Join(reviewModeCommandsByVerb(commands, "disable"), " and "),
	)
}

type reviewModeUnsafePathError struct {
	Path      string
	Directory bool
	Cause     error
}

func (err *reviewModeUnsafePathError) Unwrap() error { return err.Cause }

func (err *reviewModeUnsafePathError) Error() string {
	if runtime.GOOS == "windows" {
		return fmt.Sprintf(
			"the clone-local review mode path %s is unsafe; run `%s` in a NON-ELEVATED Windows PowerShell 5.1 shell because an elevated TokenOwner can differ from the current user, then rerun the original command",
			pathquote.Quote(err.Path), err.repairCommand(),
		)
	}
	return fmt.Sprintf(
		"the clone-local review mode path %s is unsafe; run `%s`, then rerun the original command",
		pathquote.Quote(err.Path), err.repairCommand(),
	)
}

func (err *reviewModeUnsafePathError) repairCommand() string {
	if runtime.GOOS != "windows" {
		mode := "600"
		if err.Directory {
			mode = "700"
		}
		return "chmod " + mode + " " + quotePOSIXShellToken(err.Path)
	}
	securityType := "FileSecurity"
	inheritance := "'None'"
	setAccessControl := "[System.IO.File]::SetAccessControl($p, $acl)"
	if err.Directory {
		securityType = "DirectorySecurity"
		inheritance = "'ContainerInherit, ObjectInherit'"
		setAccessControl = "[System.IO.Directory]::SetAccessControl($p, $acl)"
	}
	return strings.Join([]string{
		"$p = " + quotePowerShellLiteral(err.Path),
		"$sid = [System.Security.Principal.WindowsIdentity]::GetCurrent().User",
		"$acl = New-Object System.Security.AccessControl." + securityType,
		"$acl.SetOwner($sid)",
		"$acl.SetAccessRuleProtection($true, $false)",
		"$rule = New-Object -TypeName System.Security.AccessControl.FileSystemAccessRule -ArgumentList @($sid, 'FullControl', " + inheritance + ", 'None', 'Allow')",
		"$acl.SetAccessRule($rule)",
		setAccessControl,
	}, "; ")
}

func quotePowerShellLiteral(path string) string {
	return "'" + strings.ReplaceAll(path, "'", "''") + "'"
}

func quotePOSIXShellToken(path string) string {
	return "'" + strings.ReplaceAll(path, "'", `'"'"'`) + "'"
}

// reviewModePrivateModeIneffectiveError rewrites the unsafe-path refusal for
// the #5112 mount class: a filesystem that cannot represent private POSIX
// modes makes the printed chmod repair a loop the operator can never exit,
// so the refusal names the capability and the two continuations that actually
// change the outcome instead. It is only ever constructed on mounts where the
// probe proved the capability missing, and it wraps the same generic
// unsafe-path refusal, so nothing about the fail-closed decision changes.
type reviewModePrivateModeIneffectiveError struct {
	Path  string
	Cause error
}

func (err *reviewModePrivateModeIneffectiveError) Unwrap() error { return err.Cause }

func (err *reviewModePrivateModeIneffectiveError) Error() string {
	return fmt.Sprintf(
		"the clone-local review mode path %s cannot be made private: the filesystem hosting it does not "+
			"persist POSIX permission modes (WSL DrvFS without the metadata option, exFAT, and SMB without "+
			"POSIX extensions all behave this way), so chmod cannot repair it; remount the drive with POSIX "+
			"metadata enabled or move the repository to a filesystem that does, then rerun the original command",
		pathquote.Quote(err.Path),
	)
}

// reviewModeUnsupportedFilesystemError is the #4670 refusal for a Git common
// directory on a filesystem that cannot keep review authority private, an
// SMB/UNC share being the reported instance. Like the #5112 refusal above, it
// replaces a repair the operator cannot perform -- the path is already
// correct, the volume is not -- with the continuations that change the
// outcome. It wraps the typed cause, so the fail-closed decision is untouched.
type reviewModeUnsupportedFilesystemError struct {
	Refusal *reviewtransaction.UnsupportedAuthorityFilesystemError
	Cause   error
}

func (err *reviewModeUnsupportedFilesystemError) Unwrap() error { return err.Cause }

func (err *reviewModeUnsupportedFilesystemError) Error() string {
	return "the clone-local review mode is unavailable: " + err.Refusal.Error()
}

func reviewModeUnsupportedFilesystemRefusal(err error) error {
	var unsupported *reviewtransaction.UnsupportedAuthorityFilesystemError
	if !errors.As(err, &unsupported) {
		return nil
	}
	return &reviewModeUnsupportedFilesystemError{Refusal: unsupported, Cause: err}
}

func reviewModeUnsafePathRefusal(err error) error {
	var unsafePath *reviewtransaction.UnsafeRARPathError
	if errors.As(err, &unsafePath) {
		var ineffective *reviewtransaction.PrivateModeIneffectiveError
		if errors.As(err, &ineffective) {
			return &reviewModePrivateModeIneffectiveError{Path: unsafePath.Path, Cause: err}
		}
		return &reviewModeUnsafePathError{Path: unsafePath.Path, Directory: unsafePath.Directory, Cause: err}
	}
	return nil
}

type reviewModeRepositoryRequiredError struct{ Cause error }

func (err *reviewModeRepositoryRequiredError) Unwrap() error { return err.Cause }

func (err *reviewModeRepositoryRequiredError) Error() string {
	return "clone-local review mode requires a Git repository; rerun the original command with --cwd pointing at the intended repository, or use `gentle-ai review mode enable --scope global` or `gentle-ai review mode disable --scope global` for machine-wide state"
}

func reviewModeRepositoryRequiredRefusal(err error) error {
	if !reviewtransaction.ReviewRootResolutionReportsNoRepository(err) {
		return nil
	}
	return &reviewModeRepositoryRequiredError{Cause: err}
}

func reviewModeCommandsByVerb(commands []string, verb string) []string {
	selected := make([]string, 0, len(commands))
	for _, command := range commands {
		if strings.HasPrefix(command, "`gentle-ai review mode "+verb+" ") {
			selected = append(selected, command)
		}
	}
	return selected
}

// reviewModeUnreadable turns a kill-switch resolution failure into a refusal
// that names the file holding the value and the command that overwrites it.
//
// Both sources are probed rather than only the one that failed, because
// ResolveRDDMode stops at the first source it cannot read. Naming that one
// alone would send the operator round the loop: they overwrite what the message
// named, rerun, and hit the same wall from the other source.
func reviewModeUnreadable(
	ctx context.Context,
	repo string,
	global reviewtransaction.RDDGlobalMode,
	err error,
) error {
	if err == nil {
		return nil
	}
	if unsupported := reviewModeUnsupportedFilesystemRefusal(err); unsupported != nil {
		return unsupported
	}
	if unsafePath := reviewModeUnsafePathRefusal(err); unsafePath != nil {
		return unsafePath
	}
	if repoRequired := reviewModeRepositoryRequiredRefusal(err); repoRequired != nil {
		return repoRequired
	}
	scopes := make([]ReviewModeUnreadableScope, 0, 2)
	if reviewtransaction.RDDModeValueUnintelligible(global.Value) {
		if home, homeErr := os.UserHomeDir(); homeErr == nil {
			scopes = append(scopes, ReviewModeUnreadableScope{Scope: reviewModeScopeGlobal, Path: state.Path(home), Repo: repo})
		}
	}
	// An unset global can never fail, so this isolates the clone-local source
	// even when the global one already failed ahead of it.
	if _, cloneErr := reviewtransaction.ResolveRDDMode(ctx, repo, reviewtransaction.RDDGlobalMode{}); cloneErr != nil {
		if path, pathErr := reviewtransaction.CloneLocalRDDModeRecordPath(ctx, repo); pathErr == nil && path != "" {
			scopes = append(scopes, ReviewModeUnreadableScope{Scope: reviewModeScopeClone, Path: path, Repo: repo})
		}
	}
	if len(scopes) == 0 {
		return err
	}
	return &ReviewModeUnreadableError{Scopes: scopes, Cause: err}
}

// reviewDrivenDevelopmentDisabled reports whether the user's kill switch is off
// for this clone. It is the reach the switch needs outside the review gate:
// every enforcement point that can refuse work on review grounds must be able
// to ask this cheaply, because a switched-off system has no implications.
//
// An unreadable switch is not a disabled switch. It fails closed to "enabled"
// for the same reason reviewDeliveryDisposition does: a broken or tampered mode
// record must never be able to relax an enforcement point.
func reviewDrivenDevelopmentDisabled(ctx context.Context, repo string) (bool, error) {
	status, err := reviewModeStatus(ctx, repo)
	if err != nil {
		return false, reviewModeUnsafePathRefusal(err)
	}
	return !status.Enabled(), nil
}

func applyReviewMode(
	ctx context.Context,
	repo string,
	operation string,
	scope string,
	expectedRevision string,
	revisionProvided bool,
) (reviewtransaction.RDDModeStatus, error) {
	disabled := reviewtransaction.RDDModeStatus{Schema: reviewtransaction.RDDModeStatusSchema, Effective: reviewtransaction.RDDModeOff}
	if scope == reviewModeScopeGlobal {
		if err := writeGlobalRDDMode(operation); err != nil {
			return disabled, err
		}
		return reviewModeStatus(ctx, repo)
	}
	global, err := readGlobalRDDMode()
	if err != nil {
		return disabled, err
	}
	mode := reviewtransaction.RDDModeOff
	if operation == "enable" {
		// The override is off-only, so enabling clears this clone's opinion
		// instead of asserting on: a repository may never force review on.
		mode = reviewtransaction.RDDModeUnset
	}
	if !revisionProvided {
		// The compare-and-set token belongs to the clone-local source alone, so
		// it is read with an unset global. Repairing this clone must not depend
		// on the other source being readable, or a switch whose two records are
		// both unreadable would have no repair command at all.
		current, resolveErr := reviewtransaction.ResolveRDDMode(ctx, repo, reviewtransaction.RDDGlobalMode{})
		switch {
		case resolveErr == nil:
			expectedRevision = current.Revision
		case errors.Is(resolveErr, reviewtransaction.ErrRDDModeCorrupt):
			// An unreadable head carries no revision to compare against, and
			// replacing it is the whole point of this command.
			expectedRevision = ""
		default:
			return disabled, reviewModeUnreadable(ctx, repo, global, resolveErr)
		}
	}
	status, err := reviewtransaction.SetCloneLocalRDDMode(ctx, repo, mode, expectedRevision, global)
	return status, reviewModeUnreadable(ctx, repo, global, err)
}

func readGlobalRDDMode() (reviewtransaction.RDDGlobalMode, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return reviewtransaction.RDDGlobalMode{}, fmt.Errorf("resolve user home directory: %w", err)
	}
	persisted, err := state.Read(home)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return reviewtransaction.RDDGlobalMode{}, nil
		}
		return reviewtransaction.RDDGlobalMode{}, fmt.Errorf("read global review mode: %w", err)
	}
	global := reviewtransaction.RDDGlobalMode{Value: persisted.RDDMode}
	if persisted.RDDModeRecordedAt != nil {
		global.RecordedAt = persisted.RDDModeRecordedAt.UTC()
	}
	return global, nil
}

func writeGlobalRDDMode(operation string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("resolve user home directory: %w", err)
	}
	return withInstallStateLock(home, func() error {
		persisted, err := state.Read(home)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("read global review mode: %w", err)
		}
		mode := reviewtransaction.RDDModeOff
		if operation == "enable" {
			mode = reviewtransaction.RDDModeOn
		}
		recorded := time.Now().UTC()
		persisted.RDDMode = string(mode)
		persisted.RDDModeRecordedAt = &recorded
		if err := state.Write(home, persisted); err != nil {
			return fmt.Errorf("persist global review mode: %w", err)
		}
		return nil
	})
}

func emitReviewMode(stdout io.Writer, result ReviewModeResult, emitJSON bool, unavailable bool) error {
	if emitJSON {
		payload, err := json.MarshalIndent(result, "", "  ")
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(stdout, "%s\n", payload)
		return err
	}
	if unavailable {
		// The failed-closed projection names a source only because the type
		// requires one; printing it read as "off (decided by clone_local)"
		// beside "clone-local: unset", a decision no stored record made.
		_, err := fmt.Fprint(stdout, "receipt-driven development: unavailable (the review mode could not be resolved)\n")
		return err
	}
	_, err := fmt.Fprintf(
		stdout,
		"receipt-driven development: %s (decided by %s)\n  global:      %s\n  clone-local: %s\n",
		reviewModeLabel(result.Status.Effective),
		result.Status.Source,
		reviewModeLabel(result.Status.Global),
		reviewModeLabel(result.Status.CloneLocal),
	)
	if err != nil {
		return err
	}
	if result.Operation == "enable" && result.Scope == reviewModeScopeClone &&
		result.Status.Effective == reviewtransaction.RDDModeOff && result.Status.Source == reviewtransaction.RDDModeSourceGlobal {
		// Clearing a clone override cannot override an explicit global OFF.
		// Keep the next action on the human surface without extending the schema.
		if _, err = fmt.Fprint(
			stdout,
			"  note:        a clone-local override can only disable, so this cleared the clone's off opinion and the global switch still decides; run `gentle-ai review mode enable --scope global` to turn receipt-driven development on\n",
		); err != nil {
			return err
		}
	}
	if result.Status.Reach != reviewtransaction.RDDModeReachThisBuild {
		return nil
	}
	// The switch is machine state. A write that reached only this build has to
	// say so on the surface the operator actually reads, or it reports a
	// working kill switch to someone half of whose gentle-ai installations are
	// still enforcing review.
	_, err = fmt.Fprint(
		stdout,
		"  note:        applied for this gentle-ai only; a gentle-ai installed before the switch moved reads a location this command could not open, and keeps enforcing the value it holds there\n",
	)
	return err
}

func reviewModeLabel(mode reviewtransaction.RDDMode) string {
	if mode == reviewtransaction.RDDModeUnset {
		return "unset"
	}
	return string(mode)
}

// errReviewDeclinedForCandidate signals internally that an explicit
// `--consent declined` left this candidate without review. Nothing is
// persisted. It never surfaces as a command error: START reports the decline as
// a typed outcome, because a deliberate user choice is not a failure.
var errReviewDeclinedForCandidate = errors.New("review declined for this candidate")

// reviewStartConsentMode is the --consent value existing hosts send on a
// negotiated START. START never asks: an enabled review mode already decides
// that a review runs, so only declined changes the outcome.
type reviewStartConsentMode string

const (
	reviewConsentModeNone     reviewStartConsentMode = ""
	reviewConsentModeRelay    reviewStartConsentMode = "relay"
	reviewConsentModeGranted  reviewStartConsentMode = "granted"
	reviewConsentModeDeclined reviewStartConsentMode = "declined"
)

// errReviewDeclineWithoutReview refuses a decline for a low-risk candidate:
// it runs no reviewer, so there is no review to leave out.
var errReviewDeclineWithoutReview = errors.New("this low-risk candidate runs no reviewer, so there is nothing to decline; rerun gentle-ai review start without --consent")

// validateReviewConsentLocale keeps accepting the locales hosts already send.
// They localized the retired consent question and change nothing now.
func validateReviewConsentLocale(value string) error {
	switch strings.TrimSpace(value) {
	case "", "en", "es":
		return nil
	default:
		// refusal:by-design operator-knowledge: only the caller knows which supported locale matches the active conversation
		return errors.New("review consent locale must be en or es")
	}
}

// authorizeReviewStart runs the read-only gates before preparing the candidate.
// It never asks: with review mode on, START runs. The prepared request is
// returned unchanged for the atomic START.
func authorizeReviewStart(
	ctx context.Context, repo string, assessment reviewtransaction.RiskAssessment, consent reviewStartConsentMode,
	runtimeAgent string, prepare func() (reviewtransaction.CompactAtomicStartRequest, error),
) (reviewtransaction.CompactAtomicStartRequest, error) {
	global, err := readGlobalRDDMode()
	if err != nil {
		return reviewtransaction.CompactAtomicStartRequest{}, err
	}
	if _, err := reviewtransaction.AuthorizeRDDOperation(
		ctx, repo, global, reviewtransaction.RDDOperationStart); err != nil {
		return reviewtransaction.CompactAtomicStartRequest{}, reviewModeUnreadable(ctx, repo, global, err)
	}
	// #3299, #4170: STATUS classifies this same skew before ever offering
	// START, but a caller that reaches START directly (or replays a stale
	// offer) still needs the exact sync continuation, not just a refusal.
	if provenance := checkManagedReviewerAssets(); provenance.stale() {
		continuation := managedAssetsContinuation(runtimeAgent, provenance.staleAssetIdentities())
		return reviewtransaction.CompactAtomicStartRequest{}, reviewPreflightRefusalWithContinuation(reviewPreflightManagedAssetsReason, provenance.refusal(), continuation)
	}
	if consent == reviewConsentModeDeclined {
		if assessment.Level == reviewtransaction.RiskLow {
			return reviewtransaction.CompactAtomicStartRequest{}, errReviewDeclineWithoutReview
		}
		// An explicit "no" needs no preparation or persisted state.
		return reviewtransaction.CompactAtomicStartRequest{}, errReviewDeclinedForCandidate
	}
	return prepare()
}

// reviewConsentMediumReason is the first medium-tier risk_evidence item.
const reviewConsentMediumReason = "this change is not purely passive documentation, so it gets one consolidated review."

// reviewConsentRiskEvidence projects an already-classified assessment into
// the detailed risk_evidence phrases a START result carries. Tier 2 names the
// triggering evidence, tier 1 carries its consolidated-review sentence and
// appends the path that made the candidate non-passive (issue #1827), and tier
// 0 stays nil so the omitempty field is absent rather than empty-string noise.
func reviewConsentRiskEvidence(assessment reviewtransaction.RiskAssessment) []string {
	switch assessment.Level {
	case reviewtransaction.RiskHigh:
		return reviewConsentEvidencePhrases(assessment.Reasons)
	case reviewtransaction.RiskMedium:
		return append([]string{reviewConsentMediumReason}, reviewConsentEvidencePhrases(assessment.Reasons)...)
	default:
		return nil
	}
}

// reviewConsentEvidencePhrases is the single phrasing source for risk evidence.
// It returns nil when no reason carries speakable evidence, which keeps the
// omitempty START field absent instead of empty-string noise.
func reviewConsentEvidencePhrases(reasons []reviewtransaction.RiskReason) []string {
	var phrases []string
	for _, reason := range reasons {
		if phrase := reviewConsentEvidencePhrase(reason); phrase != "" {
			phrases = append(phrases, phrase)
		}
	}
	return phrases
}

func reviewConsentEvidencePhrase(reason reviewtransaction.RiskReason) string {
	// An empty file is named first and described second. Every other subject
	// reads "<what changed> in <path>", which for a file with no bytes would
	// assert something about content that is not there.
	if reason.Code == reviewtransaction.RiskReasonEmptyContent {
		if strings.TrimSpace(reason.Path) == "" {
			return ""
		}
		return fmt.Sprintf("%s, an empty file whose type cannot be determined from its content", reason.Path)
	}
	subject := reviewConsentEvidenceSubject(reason)
	if subject == "" || strings.TrimSpace(reason.Path) == "" {
		return subject
	}
	return fmt.Sprintf("%s in %s", subject, reason.Path)
}

func reviewConsentEvidenceSubject(reason reviewtransaction.RiskReason) string {
	switch reason.Code {
	case reviewtransaction.RiskReasonServiceToken:
		return "service credentials"
	case reviewtransaction.RiskReasonShellSource:
		return "shell scripting"
	case reviewtransaction.RiskReasonProcessBoundary, reviewtransaction.RiskReasonProcessScanLimit:
		return "code that starts other processes"
	case reviewtransaction.RiskReasonDangerousSink:
		return "a dangerous code pattern"
	case reviewtransaction.RiskReasonAgentEscalation:
		return "the agent that made this change flagged it as high risk"
	case reviewtransaction.RiskReasonExecutableMode:
		return "an executable permission change"
	case reviewtransaction.RiskReasonExecutableChange:
		return "an executable change"
	case reviewtransaction.RiskReasonConfigurationChange:
		return "a configuration change"
	case reviewtransaction.RiskReasonHotPath:
		return reviewConsentSignalSubject(reason.Signal)
	default:
		return ""
	}
}

func reviewConsentSignalSubject(signal reviewtransaction.RiskSignal) string {
	switch signal {
	case reviewtransaction.SignalAuth:
		return "authentication"
	case reviewtransaction.SignalSecurity:
		return "security"
	case reviewtransaction.SignalPayments:
		return "payments"
	case reviewtransaction.SignalDataExposure:
		return "data exposure"
	case reviewtransaction.SignalDataLoss:
		return "data loss"
	case reviewtransaction.SignalPermissions:
		return "permissions"
	case reviewtransaction.SignalUpdate:
		return "the update path"
	case reviewtransaction.SignalShellProcess:
		return "shell or process execution"
	default:
		return "a sensitive area"
	}
}
