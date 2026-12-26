package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gentleman-programming/gentle-ai/v5/internal/reviewtransaction"
	"github.com/gentleman-programming/gentle-ai/v5/internal/state"
)

func TestReviewModeCloneEnableExplainsExplicitGlobalOff(t *testing.T) {
	reviewModeHome(t)
	repo := initReviewCLIRepo(t)
	var output bytes.Buffer
	if err := RunReviewMode([]string{"disable", "--cwd", repo}, &output); err != nil {
		t.Fatal(err)
	}
	output.Reset()
	if err := RunReviewMode([]string{"enable", "--scope", "clone", "--cwd", repo}, &output); !errors.Is(err, reviewtransaction.ErrRDDDisabled) {
		t.Fatalf("clone enable must preserve explicit global OFF, got %v", err)
	}
	for _, want := range []string{"receipt-driven development: off (decided by global)", "gentle-ai review mode enable --scope global"} {
		if !strings.Contains(output.String(), want) {
			t.Errorf("clone enable missing %q: %s", want, output.String())
		}
	}
}

func TestReviewModeHelpDescribesDefaultOnAndOptOut(t *testing.T) {
	var output bytes.Buffer
	if err := RunReviewMode([]string{"help"}, &output); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"on by default", "opt out", "gentle-ai review mode disable", "Any off wins", "status is read-only"} {
		if !strings.Contains(output.String(), want) {
			t.Errorf("help missing %q: %s", want, output.String())
		}
	}
}

func TestReviewModeStatusReportsBothSourcesWithoutMutating(t *testing.T) {
	home := reviewModeHome(t)
	repo := initReviewCLIRepo(t)
	// This test pins that status leaves global user state alone, so it needs
	// state on disk to compare against. It writes its own rather than relying
	// on a shared fixture: nothing else in this flow creates one.
	if err := state.Write(home, state.InstallState{InstalledAgents: []string{"opencode"}}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(state.Path(home))
	if err != nil {
		t.Fatal(err)
	}

	var output bytes.Buffer
	if err := RunReviewMode([]string{"status", "--cwd", repo, "--json"}, &output); err != nil {
		t.Fatalf("RunReviewMode(status) error = %v", err)
	}
	result := decodeReviewModeResult(t, output.Bytes())
	if result.Schema != ReviewModeSchema || result.Operation != "status" {
		t.Fatalf("status result = %#v", result)
	}
	// Default ON must still name both unset sources without inventing a decision.
	if result.Status.Effective != reviewtransaction.RDDModeOn ||
		result.Status.Source != reviewtransaction.RDDModeSourceDefault ||
		result.Status.Global != reviewtransaction.RDDModeUnset ||
		result.Status.CloneLocal != reviewtransaction.RDDModeUnset {
		t.Fatalf("status did not report both sources and the effective mode: %#v", result.Status)
	}
	after, err := os.ReadFile(state.Path(home))
	if err != nil || !bytes.Equal(after, before) {
		t.Fatalf("status changed global user state: err=%v before=%q after=%q", err, before, after)
	}
	if _, err := os.Lstat(filepath.Join(repo, ".git", "gentle-ai")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("status created repository state: %v", err)
	}
}

func TestReviewModeDisableGlobalWinsOverEveryRepository(t *testing.T) {
	home := reviewModeHome(t)
	repo := initReviewCLIRepo(t)

	var output bytes.Buffer
	if err := RunReviewMode([]string{"disable", "--cwd", repo, "--json"}, &output); err != nil {
		t.Fatalf("RunReviewMode(disable) error = %v", err)
	}
	if result := decodeReviewModeResult(t, output.Bytes()); result.Status.Effective != reviewtransaction.RDDModeOff ||
		result.Status.Source != reviewtransaction.RDDModeSourceGlobal {
		t.Fatalf("global disable result = %#v", result.Status)
	}
	persisted, err := state.Read(home)
	if err != nil {
		t.Fatalf("state.Read error = %v", err)
	}
	if persisted.RDDMode != string(reviewtransaction.RDDModeOff) || persisted.RDDModeRecordedAt == nil {
		t.Fatalf("global disable was not persisted in user state: %#v", persisted)
	}

	output.Reset()
	if err := RunReviewMode([]string{"enable", "--cwd", repo, "--json"}, &output); err != nil {
		t.Fatalf("RunReviewMode(enable) error = %v", err)
	}
	if result := decodeReviewModeResult(t, output.Bytes()); result.Status.Effective != reviewtransaction.RDDModeOn {
		t.Fatalf("global enable result = %#v", result.Status)
	}
}

func TestReviewModeGlobalScopeWorksFromNonGitDirectory(t *testing.T) {
	home := reviewModeHome(t)
	nonGit := t.TempDir()

	var output bytes.Buffer
	if err := RunReviewMode([]string{"status", "--cwd", nonGit, "--json"}, &output); err != nil {
		t.Fatalf("unset global status from non-Git cwd error = %v\n%s", err, output.String())
	}
	if before := decodeReviewModeResult(t, output.Bytes()); before.Status.Effective != reviewtransaction.RDDModeOn ||
		before.Status.Source != reviewtransaction.RDDModeSourceDefault ||
		before.Status.Global != reviewtransaction.RDDModeUnset || before.Status.CloneLocal != reviewtransaction.RDDModeUnset {
		t.Fatalf("unset global status from non-Git cwd = %#v", before.Status)
	}

	output.Reset()
	if err := RunReviewMode([]string{"enable", "--cwd", nonGit, "--scope", "global", "--json"}, &output); err != nil {
		t.Fatalf("global enable from non-Git cwd error = %v\n%s", err, output.String())
	}
	result := decodeReviewModeResult(t, output.Bytes())
	if result.Operation != "enable" || result.Scope != reviewModeScopeGlobal ||
		result.Status.Effective != reviewtransaction.RDDModeOn ||
		result.Status.Source != reviewtransaction.RDDModeSourceGlobal ||
		result.Status.Global != reviewtransaction.RDDModeOn ||
		result.Status.CloneLocal != reviewtransaction.RDDModeUnset {
		t.Fatalf("global enable from non-Git cwd = %#v", result)
	}
	persisted, err := state.Read(home)
	if err != nil {
		t.Fatalf("state.Read error = %v", err)
	}
	if persisted.RDDMode != string(reviewtransaction.RDDModeOn) || persisted.RDDModeRecordedAt == nil {
		t.Fatalf("global enable did not persist an explicit on: %#v", persisted)
	}
	if entries, err := os.ReadDir(nonGit); err != nil || len(entries) != 0 {
		t.Fatalf("global enable touched non-Git cwd: entries=%v err=%v", entries, err)
	}

	output.Reset()
	if err := RunReviewMode([]string{"status", "--cwd", nonGit, "--json"}, &output); err != nil {
		t.Fatalf("global status from non-Git cwd error = %v\n%s", err, output.String())
	}
	status := decodeReviewModeResult(t, output.Bytes())
	if status.Operation != "status" || status.Scope != reviewModeScopeBoth ||
		status.Status.Effective != reviewtransaction.RDDModeOn ||
		status.Status.Source != reviewtransaction.RDDModeSourceGlobal ||
		status.Status.Global != reviewtransaction.RDDModeOn ||
		status.Status.CloneLocal != reviewtransaction.RDDModeUnset {
		t.Fatalf("global status from non-Git cwd = %#v", status)
	}
}

func TestReviewModeCloneScopeOutsideGitFailsBeforeWriting(t *testing.T) {
	home := reviewModeHome(t)
	nonGit := t.TempDir()

	var output bytes.Buffer
	err := RunReviewMode([]string{"disable", "--cwd", nonGit, "--scope", "clone", "--json"}, &output)
	if err == nil || !strings.Contains(err.Error(), "clone-local review mode requires a Git repository") ||
		!strings.Contains(err.Error(), "--cwd") || !strings.Contains(err.Error(), "--scope global") ||
		strings.Contains(err.Error(), "fatal:") || strings.Contains(err.Error(), "git rev-parse") || strings.Contains(err.Error(), "exit code 128") {
		t.Fatalf("clone disable outside Git error = %v", err)
	}
	if !reviewtransaction.ReviewRootResolutionReportsNoRepository(err) {
		t.Fatalf("clone disable outside Git lost its typed no-repository classification: %v", err)
	}
	if _, readErr := state.Read(home); !errors.Is(readErr, os.ErrNotExist) {
		t.Fatalf("clone disable outside Git mutated global state: %v", readErr)
	}
	if entries, readErr := os.ReadDir(nonGit); readErr != nil || len(entries) != 0 {
		t.Fatalf("clone disable outside Git touched cwd: entries=%v err=%v", entries, readErr)
	}
}

func TestReviewModeRepositoryRequiredRefusalDoesNotDependOnGitStderrLanguage(t *testing.T) {
	localized := &reviewtransaction.GitCommandError{Args: []string{"rev-parse", "--show-toplevel"}, ExitCode: 128, Output: "fatal: no es un repositorio Git"}
	refusal := reviewModeRepositoryRequiredRefusal(localized)
	if refusal == nil || !reviewtransaction.ReviewRootResolutionReportsNoRepository(refusal) {
		t.Fatalf("localized no-repository error was not classified: %v", refusal)
	}
	if strings.Contains(refusal.Error(), localized.Output) {
		t.Fatalf("localized Git stderr reached the operator refusal: %v", refusal)
	}
}

func TestWriteGlobalRDDModeSerializesWithInstallStateAndPreservesFreshFields(t *testing.T) {
	home := reviewModeHome(t)
	lock, err := reviewtransaction.AcquireAuthorityFileLock(mustInstallStateLockPath(t, home))
	if err != nil {
		t.Fatalf("acquire install state lock: %v", err)
	}
	released := false
	t.Cleanup(func() {
		if !released {
			_ = lock.Release()
		}
	})

	if err := state.Write(home, state.InstallState{InstalledAgents: []string{"opencode"}}); err != nil {
		t.Fatalf("write concurrent install state: %v", err)
	}
	if err := writeGlobalRDDMode("enable"); !errors.Is(err, reviewtransaction.ErrStoreLockContended) {
		t.Fatalf("writeGlobalRDDMode while install state lock was held error = %v, want lock contention", err)
	}
	persisted, err := state.Read(home)
	if err != nil {
		t.Fatalf("read state after contended global mode write: %v", err)
	}
	if persisted.RDDMode != "" || persisted.RDDModeRecordedAt != nil {
		t.Fatalf("contended global mode write mutated state: %#v", persisted)
	}

	if err := lock.Release(); err != nil {
		t.Fatalf("release install state lock: %v", err)
	}
	released = true
	if err := writeGlobalRDDMode("enable"); err != nil {
		t.Fatalf("writeGlobalRDDMode after lock release: %v", err)
	}

	persisted, err = state.Read(home)
	if err != nil {
		t.Fatalf("read state after global mode write: %v", err)
	}
	if len(persisted.InstalledAgents) != 1 || persisted.InstalledAgents[0] != "opencode" {
		t.Fatalf("global mode write lost fresh install state: %#v", persisted.InstalledAgents)
	}
	if persisted.RDDMode != string(reviewtransaction.RDDModeOn) || persisted.RDDModeRecordedAt == nil {
		t.Fatalf("global mode write did not persist enable: %#v", persisted)
	}
}

// Explicit global ON remains distinguishable from the unset ON default.
func TestReviewModeGlobalEnableSurvivesTheDefaultOn(t *testing.T) {
	home := reviewModeHome(t)
	repo := initReviewCLIRepo(t)

	var output bytes.Buffer
	if err := RunReviewMode([]string{"status", "--cwd", repo, "--json"}, &output); err != nil {
		t.Fatalf("RunReviewMode(status) error = %v", err)
	}
	if before := decodeReviewModeResult(t, output.Bytes()); before.Status.Effective != reviewtransaction.RDDModeOn ||
		before.Status.Source != reviewtransaction.RDDModeSourceDefault {
		t.Fatalf("an unconfigured clone was not on by default: %#v", before.Status)
	}

	output.Reset()
	if err := RunReviewMode([]string{"enable", "--cwd", repo, "--scope", "global", "--json"}, &output); err != nil {
		t.Fatalf("RunReviewMode(enable global) error = %v", err)
	}
	if result := decodeReviewModeResult(t, output.Bytes()); result.Status.Effective != reviewtransaction.RDDModeOn ||
		result.Status.Source != reviewtransaction.RDDModeSourceGlobal ||
		result.Status.Global != reviewtransaction.RDDModeOn {
		t.Fatalf("global enable result = %#v", result.Status)
	}

	persisted, err := state.Read(home)
	if err != nil {
		t.Fatalf("state.Read error = %v", err)
	}
	if persisted.RDDMode != string(reviewtransaction.RDDModeOn) || persisted.RDDModeRecordedAt == nil {
		t.Fatalf("global enable did not persist an explicit on: %#v", persisted)
	}

	// The persisted opinion, not the process that wrote it, is what survives an
	// upgrade: a later status in a different clone reads the same explicit on.
	other := initReviewCLIRepo(t)
	output.Reset()
	if err := RunReviewMode([]string{"status", "--cwd", other, "--json"}, &output); err != nil {
		t.Fatalf("RunReviewMode(status other clone) error = %v", err)
	}
	if after := decodeReviewModeResult(t, output.Bytes()); after.Status.Effective != reviewtransaction.RDDModeOn ||
		after.Status.Source != reviewtransaction.RDDModeSourceGlobal {
		t.Fatalf("an explicitly enabled user lost reviews: %#v", after.Status)
	}
}

// Explicit global ON isolates the property that a clone-local OFF does not
// travel to another clone, independently of the product default.
func TestReviewModeCloneScopeDisablesOnlyThisClone(t *testing.T) {
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)

	var output bytes.Buffer
	if err := RunReviewMode([]string{"disable", "--cwd", repo, "--scope", "clone", "--json"}, &output); err != nil {
		t.Fatalf("RunReviewMode(disable clone) error = %v", err)
	}
	result := decodeReviewModeResult(t, output.Bytes())
	if result.Status.Effective != reviewtransaction.RDDModeOff ||
		result.Status.Source != reviewtransaction.RDDModeSourceCloneLocal ||
		result.Status.Revision == "" {
		t.Fatalf("clone disable result = %#v", result.Status)
	}

	clone := filepath.Join(t.TempDir(), "clone")
	runReviewCLIGit(t, repo, "clone", "-q", repo, clone)
	output.Reset()
	if err := RunReviewMode([]string{"status", "--cwd", clone, "--json"}, &output); err != nil {
		t.Fatalf("RunReviewMode(status clone) error = %v", err)
	}
	if cloned := decodeReviewModeResult(t, output.Bytes()); cloned.Status.Effective != reviewtransaction.RDDModeOn {
		t.Fatalf("second clone inherited the override: %#v", cloned.Status)
	}
}

func TestReviewModeCloneScopeEnableIsIdempotentWhenGlobalOn(t *testing.T) {
	home := reviewModeHome(t)
	repo := initReviewCLIRepo(t)
	if err := state.Write(home, state.InstallState{RDDMode: string(reviewtransaction.RDDModeOn)}); err != nil {
		t.Fatalf("state.Write error = %v", err)
	}

	var output bytes.Buffer
	err := RunReviewMode([]string{"enable", "--cwd", repo, "--scope", "clone", "--expected-revision", "", "--json"}, &output)
	if err != nil {
		t.Fatalf("clearing an absent clone override must succeed while global mode is on: %v", err)
	}
	if result := decodeReviewModeResult(t, output.Bytes()); result.Status.Effective != reviewtransaction.RDDModeOn ||
		result.Status.Source != reviewtransaction.RDDModeSourceGlobal || result.Status.Revision != "" {
		t.Fatalf("clone enable result = %#v", result.Status)
	}
	if _, err := os.Lstat(filepath.Join(repo, ".git", "gentle-ai")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("idempotent clone enable created repository state: %v", err)
	}
}

// TestReviewModeCloneScopeEnableMigratesLegacyRevision seeds the clone-local
// override against an explicit global "on": clearing it must return to that
// same global opinion rather than merely inherit the ON default.
func TestReviewModeCloneScopeEnableMigratesLegacyRevision(t *testing.T) {
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	ctx := context.Background()
	disabled, err := reviewtransaction.SetCloneLocalRDDMode(ctx, repo, reviewtransaction.RDDModeOff, "", reviewtransaction.RDDGlobalMode{Value: "on"})
	if err != nil {
		t.Fatalf("seed clone-local override: %v", err)
	}
	current, err := reviewtransaction.CloneLocalRDDModeRecordPath(ctx, repo)
	if err != nil {
		t.Fatalf("current record path: %v", err)
	}
	legacyBytes, err := os.ReadFile(current)
	if err != nil {
		t.Fatalf("read current record: %v", err)
	}
	legacyRoot := filepath.Join(repo, ".git", "gentle-ai", "review-transactions")
	// The seeding write publishes into both locations, because the switch is
	// machine state rather than build state (#3284). This fixture is the clone
	// that only ever had the pre-relocation one, so its mirror is dropped
	// before the relocated root takes that name.
	if err := os.RemoveAll(legacyRoot); err != nil {
		t.Fatalf("drop the mirrored fixture copy: %v", err)
	}
	if err := os.Rename(filepath.Join(repo, ".git", "gentle-ai", "review-mode"), legacyRoot); err != nil {
		t.Fatalf("relocate secure legacy fixture: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(repo, ".git", "gentle-ai", "review-mode")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("legacy fixture left a separately created private directory: %v", err)
	}
	legacy := filepath.Join(legacyRoot, "rar-authority", "v1", "rdd-mode", filepath.Base(current))

	var output bytes.Buffer
	if err := RunReviewMode([]string{"status", "--cwd", repo, "--json"}, &output); err != nil {
		t.Fatalf("legacy status: %v", err)
	}
	status := decodeReviewModeResult(t, output.Bytes()).Status
	if status.Revision != disabled.Revision || status.CloneLocal != reviewtransaction.RDDModeOff {
		t.Fatalf("legacy CLI status = %#v", status)
	}
	output.Reset()
	if err := RunReviewMode([]string{"enable", "--cwd", repo, "--scope", "clone", "--expected-revision", status.Revision, "--json"}, &output); err != nil {
		t.Fatalf("legacy CLI enable: %v", err)
	}
	migrated := decodeReviewModeResult(t, output.Bytes()).Status
	if !migrated.Enabled() || migrated.Revision == "" || migrated.Revision == status.Revision {
		t.Fatalf("migrated CLI status = %#v", migrated)
	}
	if after, err := os.ReadFile(legacy); err != nil || !bytes.Equal(after, legacyBytes) {
		t.Fatalf("legacy CLI bytes changed: err=%v", err)
	}
}

func TestReviewModeCloneScopeEnableRejectsGlobalOffWithoutLocalOverride(t *testing.T) {
	home := reviewModeHome(t)
	repo := initReviewCLIRepo(t)
	if err := state.Write(home, state.InstallState{RDDMode: string(reviewtransaction.RDDModeOff)}); err != nil {
		t.Fatalf("state.Write error = %v", err)
	}

	var output bytes.Buffer
	err := RunReviewMode([]string{"enable", "--cwd", repo, "--scope", "clone", "--json"}, &output)
	var disabled *reviewtransaction.RDDDisabledError
	if !errors.As(err, &disabled) || !errors.Is(err, reviewtransaction.ErrRDDDisabled) ||
		disabled.Source != reviewtransaction.RDDModeSourceGlobal {
		t.Fatalf("clone enable error = %v, want global typed disabled error", err)
	}
	if !strings.Contains(err.Error(), "gentle-ai review mode enable --scope=global") {
		t.Fatalf("clone enable error does not name the global continuation: %v", err)
	}
	if result := decodeReviewModeResult(t, output.Bytes()); result.Status.Effective != reviewtransaction.RDDModeOff ||
		result.Status.Source != reviewtransaction.RDDModeSourceGlobal || result.Status.Revision != "" {
		t.Fatalf("clone enable result = %#v", result.Status)
	}
	if _, err := os.Lstat(filepath.Join(repo, ".git", "gentle-ai")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rejected clone enable created repository state: %v", err)
	}
}

func TestReviewModeCloneScopeEnableRejectsLegacyInheritWhileGlobalOff(t *testing.T) {
	home := reviewModeHome(t)
	repo := initReviewCLIRepo(t)
	global := reviewtransaction.RDDGlobalMode{Value: string(reviewtransaction.RDDModeOn)}
	disabled, err := reviewtransaction.SetCloneLocalRDDMode(context.Background(), repo, reviewtransaction.RDDModeOff, "", global)
	if err != nil {
		t.Fatalf("SetCloneLocalRDDMode(off) error = %v", err)
	}
	inherited, err := reviewtransaction.SetCloneLocalRDDMode(context.Background(), repo, reviewtransaction.RDDModeUnset, disabled.Revision, global)
	if err != nil {
		t.Fatalf("SetCloneLocalRDDMode(inherit) error = %v", err)
	}
	if err := state.Write(home, state.InstallState{RDDMode: string(reviewtransaction.RDDModeOff)}); err != nil {
		t.Fatalf("state.Write error = %v", err)
	}
	record, err := reviewtransaction.CloneLocalRDDModeRecordPath(context.Background(), repo)
	if err != nil {
		t.Fatalf("CloneLocalRDDModeRecordPath error = %v", err)
	}
	before, err := os.ReadFile(record)
	if err != nil {
		t.Fatalf("read inherited record: %v", err)
	}

	var output bytes.Buffer
	err = RunReviewMode([]string{"enable", "--cwd", repo, "--scope", "clone", "--json"}, &output)
	var blocked *reviewtransaction.RDDDisabledError
	if !errors.As(err, &blocked) || blocked.Source != reviewtransaction.RDDModeSourceGlobal {
		t.Fatalf("legacy inherit clone enable error = %v, want global typed disabled error", err)
	}
	recordAfter, err := reviewtransaction.CloneLocalRDDModeRecordPath(context.Background(), repo)
	if err != nil {
		t.Fatalf("CloneLocalRDDModeRecordPath after retry error = %v", err)
	}
	after, err := os.ReadFile(recordAfter)
	if err != nil {
		t.Fatalf("read inherited record after retry: %v", err)
	}
	if recordAfter != record || !bytes.Equal(after, before) {
		t.Fatalf("legacy inherit retry published a new generation")
	}
	if result := decodeReviewModeResult(t, output.Bytes()); result.Status.Revision != inherited.Revision ||
		result.Status.Source != reviewtransaction.RDDModeSourceGlobal {
		t.Fatalf("legacy inherit clone enable result = %#v", result.Status)
	}
}

func TestReviewModeCloneScopeEnableRejectsExplicitOffWhileGlobalOff(t *testing.T) {
	home := reviewModeHome(t)
	repo := initReviewCLIRepo(t)
	disabled, err := reviewtransaction.SetCloneLocalRDDMode(
		context.Background(), repo, reviewtransaction.RDDModeOff, "", reviewtransaction.RDDGlobalMode{Value: string(reviewtransaction.RDDModeOn)})
	if err != nil {
		t.Fatalf("SetCloneLocalRDDMode(off) error = %v", err)
	}
	if err := state.Write(home, state.InstallState{RDDMode: string(reviewtransaction.RDDModeOff)}); err != nil {
		t.Fatalf("state.Write error = %v", err)
	}
	record, err := reviewtransaction.CloneLocalRDDModeRecordPath(context.Background(), repo)
	if err != nil {
		t.Fatalf("CloneLocalRDDModeRecordPath error = %v", err)
	}
	before, err := os.ReadFile(record)
	if err != nil {
		t.Fatalf("read explicit-off record: %v", err)
	}

	var output bytes.Buffer
	err = RunReviewMode([]string{"enable", "--cwd", repo, "--scope", "clone", "--json"}, &output)
	var blocked *reviewtransaction.RDDDisabledError
	if !errors.As(err, &blocked) || !errors.Is(err, reviewtransaction.ErrRDDDisabled) ||
		blocked.Source != reviewtransaction.RDDModeSourceGlobal {
		t.Fatalf("explicit-off clone enable error = %v, want global typed disabled error", err)
	}
	if !strings.Contains(err.Error(), "gentle-ai review mode enable --scope=global") {
		t.Fatalf("explicit-off clone enable error does not name the global continuation: %v", err)
	}
	result := decodeReviewModeResult(t, output.Bytes())
	if result.Status.Effective != reviewtransaction.RDDModeOff || result.Status.CloneLocal != reviewtransaction.RDDModeOff ||
		result.Status.Revision != disabled.Revision {
		t.Fatalf("explicit-off clone enable result = %#v", result.Status)
	}
	recordAfter, err := reviewtransaction.CloneLocalRDDModeRecordPath(context.Background(), repo)
	if err != nil {
		t.Fatalf("CloneLocalRDDModeRecordPath after rejected enable error = %v", err)
	}
	after, err := os.ReadFile(recordAfter)
	if err != nil {
		t.Fatalf("read explicit-off record after rejected enable: %v", err)
	}
	if recordAfter != record || !bytes.Equal(after, before) {
		t.Fatalf("explicit-off clone enable published a new generation")
	}
}

func TestReviewModeCloneScopeDisableIsIdempotent(t *testing.T) {
	home := reviewModeHome(t)
	repo := initReviewCLIRepo(t)
	if err := state.Write(home, state.InstallState{RDDMode: string(reviewtransaction.RDDModeOn)}); err != nil {
		t.Fatalf("state.Write error = %v", err)
	}

	var output bytes.Buffer
	if err := RunReviewMode([]string{"disable", "--cwd", repo, "--scope", "clone", "--json"}, &output); err != nil {
		t.Fatalf("first clone disable: %v", err)
	}
	first := decodeReviewModeResult(t, output.Bytes()).Status
	if first.Global != reviewtransaction.RDDModeOn || first.CloneLocal != reviewtransaction.RDDModeOff ||
		first.Source != reviewtransaction.RDDModeSourceCloneLocal {
		t.Fatalf("seeded clone disable status = %#v", first)
	}
	record, err := reviewtransaction.CloneLocalRDDModeRecordPath(context.Background(), repo)
	if err != nil {
		t.Fatalf("CloneLocalRDDModeRecordPath error = %v", err)
	}
	before, err := os.ReadFile(record)
	if err != nil {
		t.Fatalf("read disabled record: %v", err)
	}

	output.Reset()
	if err := RunReviewMode([]string{"disable", "--cwd", repo, "--scope", "clone", "--json"}, &output); err != nil {
		t.Fatalf("repeated clone disable: %v", err)
	}
	second := decodeReviewModeResult(t, output.Bytes()).Status
	recordAfter, err := reviewtransaction.CloneLocalRDDModeRecordPath(context.Background(), repo)
	if err != nil {
		t.Fatalf("CloneLocalRDDModeRecordPath after retry error = %v", err)
	}
	after, err := os.ReadFile(recordAfter)
	if err != nil {
		t.Fatalf("read disabled record after retry: %v", err)
	}
	if second.Revision != first.Revision || recordAfter != record || !bytes.Equal(after, before) {
		t.Fatalf("repeated clone disable published a new generation: first=%#v second=%#v", first, second)
	}
}

func TestReviewModeReportsUnknownPersistedModeAsDisabled(t *testing.T) {
	home := reviewModeHome(t)
	repo := initReviewCLIRepo(t)
	if err := state.Write(home, state.InstallState{RDDMode: "sometimes"}); err != nil {
		t.Fatalf("state.Write error = %v", err)
	}

	var output bytes.Buffer
	err := RunReviewMode([]string{"status", "--cwd", repo, "--json"}, &output)
	if !errors.Is(err, reviewtransaction.ErrRDDModeUnknown) {
		t.Fatalf("unknown persisted mode error = %v, want ErrRDDModeUnknown", err)
	}
	if !strings.Contains(output.String(), string(reviewtransaction.RDDModeOff)) {
		t.Fatalf("unknown persisted mode did not report a disabled projection:\n%s", output.String())
	}
}

func TestReviewModeRejectsUnknownSubcommandAndScope(t *testing.T) {
	reviewModeHome(t)
	repo := initReviewCLIRepo(t)
	var output bytes.Buffer
	if err := RunReviewMode([]string{"toggle", "--cwd", repo}, &output); err == nil ||
		!strings.Contains(err.Error(), "unknown review mode command") {
		t.Fatalf("unknown subcommand error = %v", err)
	}
	if err := RunReviewMode([]string{"disable", "--cwd", repo, "--scope", "team"}, &output); err == nil ||
		!strings.Contains(err.Error(), "unknown review mode scope") {
		t.Fatalf("unknown scope error = %v", err)
	}
}

// TestReviewStartIsRejectedWhileTheKillSwitchIsOff proves a disabled START
// reports its actual refusal without manufacturing persistent authority or a
// receipt merely to exercise the negative path.
func TestReviewStartIsRejectedWhileTheKillSwitchIsOff(t *testing.T) {
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	writeReviewStartCandidate(t, repo, "docs/guide.md", "ordinary documentation\n", 0o644)

	var modeOutput bytes.Buffer
	if err := RunReviewMode([]string{"disable", "--cwd", repo, "--scope", "clone", "--json"}, &modeOutput); err != nil {
		t.Fatalf("disable clone-local review mode: %v", err)
	}

	var startOutput bytes.Buffer
	err := RunReviewFacadeStart([]string{"--cwd", repo, "--lineage", "review-kill-switch"}, &startOutput)
	var disabled *reviewtransaction.RDDDisabledError
	if !errors.As(err, &disabled) {
		t.Fatalf("disabled review start error = %v, want *RDDDisabledError", err)
	}
	if disabled.Operation != reviewtransaction.RDDOperationStart ||
		disabled.Source != reviewtransaction.RDDModeSourceCloneLocal {
		t.Fatalf("disabled review start = %#v", disabled)
	}
	if !errors.Is(err, reviewtransaction.ErrRDDDisabled) {
		t.Fatalf("disabled review start does not unwrap to ErrRDDDisabled: %v", err)
	}
	stores, err := reviewtransaction.DiscoverCompactStores(context.Background(), repo)
	if err != nil {
		t.Fatalf("discover stores after disabled START: %v", err)
	}
	if len(stores) != 0 {
		t.Fatalf("disabled START created persistent review authority: %#v", stores)
	}
}

func TestTierZeroReviewStartSelectsNoLens(t *testing.T) {
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	writeReviewStartCandidate(t, repo, "docs/guide.md", "ordinary documentation\n", 0o644)

	var output bytes.Buffer
	if err := RunReviewFacadeStart([]string{"--cwd", repo, "--lineage", "review-tier-zero"}, &output); err != nil {
		t.Fatalf("tier 0 start: %v\n%s", err, output.String())
	}
	var started ReviewFacadeStartResult
	decodeStrictReviewJSON(t, output.Bytes(), &started)
	if started.RiskLevel != reviewtransaction.RiskLow || len(started.SelectedLenses) != 0 {
		t.Fatalf("tier 0 START = %#v", started)
	}
}

func TestTierZeroReviewStartNeverAsksForConsent(t *testing.T) {
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	console := stubReviewConsole(t, true, "1\n")
	writeReviewStartCandidate(t, repo, "docs/guide.md", "ordinary documentation\n", 0o644)

	var output bytes.Buffer
	if err := RunReviewFacadeStart([]string{"--cwd", repo, "--lineage", "review-tier-zero"}, &output); err != nil {
		t.Fatalf("tier 0 start: %v\n%s", err, output.String())
	}
	var started ReviewFacadeStartResult
	decodeStrictReviewJSON(t, output.Bytes(), &started)
	if started.RiskLevel != reviewtransaction.RiskLow || len(started.SelectedLenses) != 0 {
		t.Fatalf("tier 0 START = %#v", started)
	}
	if console.Len() != 0 {
		t.Fatalf("tier 0 emitted a consent prompt:\n%s", console.String())
	}
	if asked, err := reviewtransaction.RDDConsentAsked(context.Background(), repo); err != nil || asked {
		t.Fatalf("tier 0 consumed the one-time question: asked=%v err=%v", asked, err)
	}
}

// reviewConsentChoicePattern matches one numbered answer the question offers.
// The count is asserted, because turning reviews off for good must never be
// reachable by pressing a number in a hurried moment.
var reviewConsentChoicePattern = regexp.MustCompile(`(?m)^\s*\d+\)\s`)

// assertReviewConsentPrompt checks the shared shape of the question: the value
// framing, exactly the two offered answers, the deliberate off path named as a
// trailing line rather than a choice, and the tier-specific reason. It also
// rejects internal vocabulary, because the question is for a human.
func assertReviewConsentPrompt(t *testing.T, prompt, reason string) string {
	t.Helper()
	for _, want := range []string{
		reason,
		"takes a little longer",
		"result safer",
		"1) Review this change",
		"2) Skip this time",
		"gentle-ai review mode disable",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("consent prompt missing %q:\n%s", want, prompt)
		}
	}
	if choices := reviewConsentChoicePattern.FindAllString(prompt, -1); len(choices) != 2 {
		t.Fatalf("consent prompt offers %d numbered choices, want exactly 2:\n%s", len(choices), prompt)
	}
	for _, forbidden := range []string{"Never ask again", "never ask again", "3)"} {
		if strings.Contains(prompt, forbidden) {
			t.Fatalf("consent prompt still offers a permanent disable %q:\n%s", forbidden, prompt)
		}
	}
	for _, forbidden := range []string{"gentle-ai.", "sha256:", "lineage", "schema", "contract", "lens"} {
		if strings.Contains(prompt, forbidden) {
			t.Fatalf("consent prompt leaked internal vocabulary %q:\n%s", forbidden, prompt)
		}
	}
	return prompt
}

// stubReviewConsole replaces the console seam so the one-time question can be
// driven without a terminal. It returns the buffer the question is written to.
func stubReviewConsole(t *testing.T, interactive bool, answer string) *bytes.Buffer {
	t.Helper()
	previous := reviewConsole
	buffer := &bytes.Buffer{}
	reviewConsole = func() reviewConsentSession {
		return reviewConsentSession{Interactive: interactive, Input: strings.NewReader(answer), Output: buffer}
	}
	t.Cleanup(func() { reviewConsole = previous })
	return buffer
}

func reviewModeHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return home
}

// reviewEnabledHome supplies an explicit global ON for lifecycle tests so
// their preconditions remain independent of the ON default. It writes the same
// global opinion that `gentle-ai review mode enable` persists.
//
// The opinion lives in the user's home directory, which is process-wide state
// reached through t.Setenv. Go forbids t.Setenv in a test that also calls
// t.Parallel, so a test that opts in cannot be parallel: there is no
// repository-scoped way to assert "on" (a clone may only ever assert "off").
func reviewEnabledHome(t *testing.T) string {
	t.Helper()
	home := reviewModeHome(t)
	recordedAt := time.Now().UTC()
	if err := state.Write(home, state.InstallState{
		RDDMode:           string(reviewtransaction.RDDModeOn),
		RDDModeRecordedAt: &recordedAt,
	}); err != nil {
		t.Fatalf("enable review mode for this test: %v", err)
	}
	return home
}

func decodeReviewModeResult(t *testing.T, payload []byte) ReviewModeResult {
	t.Helper()
	var result ReviewModeResult
	if err := json.Unmarshal(payload, &result); err != nil {
		t.Fatalf("decode review mode result: %v\n%s", err, payload)
	}
	return result
}

// A no-op clone enable inherits default ON without persisting either opinion
// or extending the status schema consumed by gentle-pi.
func TestReviewModeCloneScopeEnableInheritsDefaultOnWhileGlobalUnset(t *testing.T) {
	reviewModeHome(t)
	repo := initReviewCLIRepo(t)

	var output bytes.Buffer
	if err := RunReviewMode([]string{"enable", "--cwd", repo, "--scope", "clone"}, &output); err != nil {
		t.Fatalf("clearing an absent clone override must succeed while global mode is unset: %v", err)
	}
	human := output.String()
	if !strings.Contains(human, "receipt-driven development: on (decided by default)") {
		t.Fatalf("clone enable did not inherit default ON:\n%s", human)
	}
	if strings.Contains(human, "--scope global") {
		t.Fatalf("default ON must not ask for a redundant global enable:\n%s", human)
	}

	output.Reset()
	if err := RunReviewMode([]string{"enable", "--cwd", repo, "--scope", "clone", "--json"}, &output); err != nil {
		t.Fatalf("RunReviewMode(enable clone --json) error = %v", err)
	}
	result := decodeReviewModeResult(t, output.Bytes())
	if result.Status.Effective != reviewtransaction.RDDModeOn ||
		result.Status.Source != reviewtransaction.RDDModeSourceDefault ||
		result.Status.Global != reviewtransaction.RDDModeUnset ||
		result.Status.CloneLocal != reviewtransaction.RDDModeUnset {
		t.Fatalf("clone enable result = %#v, want on decided by default with both sources unset", result.Status)
	}
	var envelope struct {
		Status map[string]json.RawMessage `json:"status"`
	}
	if err := json.Unmarshal(output.Bytes(), &envelope); err != nil {
		t.Fatalf("decode envelope: %v", err)
	}
	for key := range envelope.Status {
		switch key {
		case "schema", "global", "clone_local", "effective", "source", "revision", "reach":
		default:
			t.Fatalf("status envelope grew a field %q; gentle-pi decodes gentle-ai.rdd-mode-status/v1 as an exact object", key)
		}
	}
	if strings.Contains(output.String(), "--scope global") {
		t.Fatalf("the JSON envelope must stay unchanged; the exit is derived from source=default:\n%s", output.String())
	}
	if _, err := os.Lstat(filepath.Join(repo, ".git", "gentle-ai")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("no-op clone enable created repository state: %v", err)
	}

	// Once the global switch is on, the same command lands on "on" and the
	// note has nothing to say.
	if err := RunReviewMode([]string{"enable", "--scope", "global", "--cwd", repo, "--json"}, &output); err != nil {
		t.Fatalf("RunReviewMode(enable global) error = %v", err)
	}
	output.Reset()
	if err := RunReviewMode([]string{"enable", "--cwd", repo, "--scope", "clone"}, &output); err != nil {
		t.Fatalf("RunReviewMode(enable clone) error = %v", err)
	}
	if got := output.String(); !strings.Contains(got, "receipt-driven development: on (decided by global)") || strings.Contains(got, "note:") {
		t.Fatalf("clone enable while global is on must report on without a note:\n%s", got)
	}
}

// unvalidatableReviewModeSwitchRoot leaves an override directory where this
// clone's switch reads it, reached through a symlinked gentle-ai ancestor
// that RAR path validation refuses. It is the portable stand-in for a #4670
// common directory the authority checks cannot accept.
func unvalidatableReviewModeSwitchRoot(t *testing.T, repo string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation needs a privilege Windows runners do not grant; the UNC refusal is covered in reviewtransaction")
	}
	target := filepath.Join(t.TempDir(), "gentle-ai")
	if err := os.MkdirAll(filepath.Join(target, "review-mode", "rar-authority", "v1", "rdd-mode"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(repo, ".git", "gentle-ai")); err != nil {
		t.Fatal(err)
	}
}

// #4670: with the global mode off nothing has to be read from the clone, so an
// unvalidatable clone-local location must not make status fail.
func TestReviewModeStatusGlobalOffSucceedsWhenTheCloneOverrideCannotBeValidated(t *testing.T) {
	reviewModeHome(t)
	repo := initReviewCLIRepo(t)
	if err := RunReviewMode([]string{"disable", "--cwd", repo}, io.Discard); err != nil {
		t.Fatal(err)
	}
	unvalidatableReviewModeSwitchRoot(t, repo)

	var output bytes.Buffer
	if err := RunReviewMode([]string{"status", "--cwd", repo}, &output); err != nil {
		t.Fatalf("status with global off failed: %v\n%s", err, output.String())
	}
	if !strings.Contains(output.String(), "receipt-driven development: off (decided by global)") {
		t.Fatalf("status output = %q, want off decided by global", output.String())
	}
}

// #4670 S4: a resolution failure is not a clone-local decision. Status still
// fails closed while the global mode is unset, but it says the mode is
// unavailable instead of printing an "off (decided by clone_local)" that no
// stored record made.
func TestReviewModeStatusReportsAFailedResolutionAsUnavailable(t *testing.T) {
	reviewModeHome(t)
	repo := initReviewCLIRepo(t)
	unvalidatableReviewModeSwitchRoot(t, repo)

	var output bytes.Buffer
	if err := RunReviewMode([]string{"status", "--cwd", repo}, &output); err == nil {
		t.Fatalf("status resolved an unvalidatable override without an error:\n%s", output.String())
	}
	if strings.Contains(output.String(), "decided by") {
		t.Fatalf("failed resolution reported a deciding source: %q", output.String())
	}
	if !strings.Contains(output.String(), "receipt-driven development: unavailable") {
		t.Fatalf("status output = %q, want the mode marked unavailable", output.String())
	}
}

// #5533: a mutation that cannot resolve the clone's mode carries the same
// fail-closed projection status does, so it must be reported the same way
// rather than as an "off (decided by clone_local)" beside "clone-local: unset".
// The JSON result keeps the projection unchanged.
func TestReviewModeFailedMutationReportsTheModeAsUnavailable(t *testing.T) {
	for _, operation := range []string{"enable", "disable"} {
		t.Run(operation, func(t *testing.T) {
			reviewModeHome(t)
			repo := initReviewCLIRepo(t)
			unvalidatableReviewModeSwitchRoot(t, repo)

			var output bytes.Buffer
			if err := RunReviewMode([]string{operation, "--scope", "clone", "--cwd", repo}, &output); err == nil {
				t.Fatalf("%s resolved an unvalidatable override without an error:\n%s", operation, output.String())
			}
			if got := output.String(); got != "receipt-driven development: unavailable (the review mode could not be resolved)\n" {
				t.Fatalf("failed %s output = %q, want only the unavailable line", operation, got)
			}

			output.Reset()
			if err := RunReviewMode([]string{operation, "--scope", "clone", "--cwd", repo, "--json"}, &output); err == nil {
				t.Fatalf("%s --json resolved an unvalidatable override without an error", operation)
			}
			var result ReviewModeResult
			if err := json.Unmarshal(output.Bytes(), &result); err != nil {
				t.Fatalf("failed %s --json output is not a result: %v\n%s", operation, err, output.String())
			}
			if result.Status.Effective != reviewtransaction.RDDModeOff {
				t.Fatalf("failed %s --json status = %#v, want the unchanged fail-closed off projection", operation, result.Status)
			}
		})
	}
}

// #5533: a refusal returned beside a resolved status is not a failed
// resolution. A clone write that applied here but could not be published for
// pre-relocation installs keeps its resolved state and the this-build note.
func TestReviewModePartiallyAppliedMutationKeepsItsResolvedState(t *testing.T) {
	reviewModeHome(t)
	repo := initReviewCLIRepo(t)
	if err := RunReviewMode([]string{"disable", "--scope", "clone", "--cwd", repo}, io.Discard); err != nil {
		t.Fatal(err)
	}
	// A directory in the pre-relocation location's next slot makes its
	// immutable publish refuse after this build's own root has advanced.
	blocked := filepath.Join(repo, ".git", "gentle-ai", "review-transactions", "rar-authority", "v1", "rdd-mode", "gen-0000000002.json")
	if err := os.Mkdir(blocked, 0o700); err != nil {
		t.Fatal(err)
	}

	var output bytes.Buffer
	err := RunReviewMode([]string{"enable", "--scope", "clone", "--cwd", repo}, &output)
	if !errors.Is(err, reviewtransaction.ErrRDDModePartiallyApplied) {
		t.Fatalf("enable error = %v, want ErrRDDModePartiallyApplied", err)
	}
	want := "receipt-driven development: on (decided by default)\n" +
		"  global:      unset\n" +
		"  clone-local: unset\n" +
		"  note:        applied for this gentle-ai only; a gentle-ai installed before the switch moved reads a location this command could not open, and keeps enforcing the value it holds there\n"
	if got := output.String(); got != want {
		t.Fatalf("partially applied enable output = %q, want %q", got, want)
	}
}

// #4670 S3: an authority filesystem that cannot keep review state private is
// a typed refusal whose continuation the operator can actually run.
func TestReviewModeUnsupportedAuthorityFilesystemNamesItsContinuation(t *testing.T) {
	path := `\\server\share\repo\.git`
	cause := fmt.Errorf("resolve review mode: %w",
		&reviewtransaction.UnsupportedAuthorityFilesystemError{Path: path, Remote: true})

	err := reviewModeUnreadable(context.Background(), t.TempDir(), reviewtransaction.RDDGlobalMode{}, cause)

	var unsupported *reviewtransaction.UnsupportedAuthorityFilesystemError
	if !errors.As(err, &unsupported) {
		t.Fatalf("refusal lost its typed cause: %#v", err)
	}
	for _, want := range []string{path, "`gentle-ai review mode disable --scope global`", "local NTFS or ReFS volume"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("refusal %q does not contain %q", err.Error(), want)
		}
	}
	if strings.Contains(err.Error(), "check the path and rerun") {
		t.Fatalf("refusal %q still names an unrunnable repair", err.Error())
	}
}
