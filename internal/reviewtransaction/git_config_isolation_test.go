package reviewtransaction

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// gitSubcommandFromArgs returns the subcommand and its trailing arguments from
// a git argv that may prepend global options such as --no-replace-objects,
// -c key=value and -C dir.
func gitSubcommandFromArgs(args []string) []string {
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "-c" || args[i] == "-C":
			i++
		case strings.HasPrefix(args[i], "-"):
			continue
		default:
			return args[i:]
		}
	}
	return nil
}

// writeCandidateConfigCommandScript writes an executable shell script that
// creates marker and exits with the given status, mirroring a hostile command
// planted in a candidate repository's .git/config (issue #6053).
func writeCandidateConfigCommandScript(t *testing.T, dir, name, marker string, exitStatus string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	quoted := "'" + strings.ReplaceAll(marker, "'", `'\''`) + "'"
	body := "#!/bin/sh\n: > " + quoted + "\nexit " + exitStatus + "\n"
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatalf("write command script %s: %v", path, err)
	}
	return path
}

// TestReviewGitIgnoresCandidateCommandConfig guards issue #6053: review Git
// commands read the candidate repository's own .git/config, so keys that name
// a command (core.fsmonitor, hooks via core.hooksPath, diff.external) run with
// gentle-ai's privileges. The review boundary must pin those keys with
// command-line -c overrides that take precedence over the repository config.
func TestReviewGitIgnoresCandidateCommandConfig(t *testing.T) {
	if testing.Short() {
		t.Skip("uses real git commands")
	}
	repo := initSnapshotRepo(t)
	writeSnapshotFile(t, repo, "tracked.txt", "changed\n")
	writeSnapshotFile(t, repo, "intended.txt", "intended\n")
	scratch := t.TempDir()

	fsmonitorMarker := filepath.Join(scratch, "fsmonitor.marker")
	hookMarker := filepath.Join(scratch, "hook.marker")
	diffMarker := filepath.Join(scratch, "diff.marker")

	fsmonitor := writeCandidateConfigCommandScript(t, scratch, "fsmonitor.sh", fsmonitorMarker, "1")
	gitSnapshot(t, repo, "config", "--local", "core.fsmonitor", "sh '"+strings.ReplaceAll(fsmonitor, "'", `'\''`)+"'; false")

	hooksDir := filepath.Join(scratch, "hooks")
	if err := os.MkdirAll(hooksDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(hooks): %v", err)
	}
	for _, hook := range []string{"post-index-change", "post-checkout", "post-commit", "reference-transaction"} {
		writeCandidateConfigCommandScript(t, hooksDir, hook, hookMarker, "0")
	}
	gitSnapshot(t, repo, "config", "--local", "core.hooksPath", hooksDir)

	diffExternal := writeCandidateConfigCommandScript(t, scratch, "diff-external.sh", diffMarker, "0")
	gitSnapshot(t, repo, "config", "--local", "diff.external", diffExternal)

	// Pre-fix these commands execute the configured scripts. With the command
	// line -c pins in place the build and the direct diff must stay clean.
	if _, err := (SnapshotBuilder{Repo: repo}).Build(context.Background(), Target{
		Kind:              TargetCurrentChanges,
		IntendedUntracked: []string{"intended.txt"},
	}); err != nil {
		t.Fatalf("Build() with candidate repo command config error = %v", err)
	}
	if _, err := runGit(context.Background(), repo, nil, nil, "diff", "--no-ext-diff"); err != nil {
		t.Fatalf("runGit(diff --no-ext-diff) error = %v", err)
	}

	for name, marker := range map[string]string{
		"core.fsmonitor": fsmonitorMarker,
		"core.hooksPath": hookMarker,
		"diff.external":  diffMarker,
	} {
		if _, err := os.Stat(marker); err == nil {
			t.Errorf("candidate repo config ran %s command during review", name)
		}
	}
}

// TestReviewRemoteQueriesIgnoreCandidateUploadPack guards issue #6053: a
// candidate repository can configure remote.<name>.uploadpack to a command
// that runs when review queries the publication remote. The review remote
// queries pin the upload-pack program instead of trusting that config.
func TestReviewRemoteQueriesIgnoreCandidateUploadPack(t *testing.T) {
	if testing.Short() {
		t.Skip("uses real git commands")
	}
	repo := initSnapshotRepo(t)
	origin := t.TempDir()
	gitSnapshot(t, origin, "init", "--bare")
	gitSnapshot(t, repo, "remote", "add", "origin", origin)
	gitSnapshot(t, repo, "push", "--quiet", "origin", "HEAD:refs/heads/main")
	gitSnapshot(t, origin, "symbolic-ref", "HEAD", "refs/heads/main")
	scratch := t.TempDir()
	marker := filepath.Join(scratch, "uploadpack.marker")
	uploadPack := writeCandidateConfigCommandScript(t, scratch, "uploadpack.sh", marker, "0")
	gitSnapshot(t, repo, "config", "--local", "remote.origin.uploadpack", uploadPack+"; git-upload-pack")
	if _, _, _, err := resolveAuthoritativePublicationBase(context.Background(), repo); err != nil {
		t.Fatalf("resolveAuthoritativePublicationBase() error = %v", err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("candidate remote.origin.uploadpack ran during review remote query")
	}
}

// TestReviewGitInvocationsCarryConfigIsolation pins the exact global options
// that every review Git invocation carries before the repository selector.
// credential.helper and core.sshCommand are never triggered by an offline
// review command, so the end-to-end marker test above cannot exercise their
// pins; this test verifies the argv directly.
func TestReviewGitInvocationsCarryConfigIsolation(t *testing.T) {
	if testing.Short() {
		t.Skip("uses real git commands")
	}
	repo := initSnapshotRepo(t)
	writeSnapshotFile(t, repo, "launcher", "#!/bin/sh\necho hi\n")

	wantPairs := []string{
		"-c", "core.fsmonitor=false",
		"-c", "core.hooksPath=" + os.DevNull,
		"-c", "credential.helper=",
		"-c", "core.sshCommand=ssh",
		"-c", "core.askPass=",
	}
	if got := GitConfigIsolationArgs(); !reflect.DeepEqual(got, wantPairs) {
		t.Fatalf("GitConfigIsolationArgs() = %v, want %v", got, wantPairs)
	}
	wantPrefix := append([]string{"--no-replace-objects"}, wantPairs...)

	originalCommand := gitCommandContext
	var captured [][]string
	gitCommandContext = func(ctx context.Context, name string, args ...string) *exec.Cmd {
		captured = append(captured, append([]string{name}, args...))
		return originalCommand(ctx, name, args...)
	}
	t.Cleanup(func() { gitCommandContext = originalCommand })

	snapshot, err := (SnapshotBuilder{Repo: repo}).Build(context.Background(), Target{
		Kind:              TargetCurrentChanges,
		IntendedUntracked: []string{"launcher"},
	})
	if err != nil {
		t.Fatalf("Build() error = %v", err)
	}
	// The extensionless executable candidate exercises the direct cat-file
	// probe path as well as the central runner.
	if _, err := (SnapshotBuilder{Repo: repo}).AssessSnapshotRisk(context.Background(), snapshot); err != nil {
		t.Fatalf("AssessSnapshotRisk() error = %v", err)
	}
	if _, err := runGit(context.Background(), repo, nil, nil, "diff", "--no-ext-diff"); err != nil {
		t.Fatalf("runGit(diff --no-ext-diff) error = %v", err)
	}
	if len(captured) == 0 {
		t.Fatal("no git commands captured")
	}
	sawCatFile := false
	for _, argv := range captured {
		if len(argv) == 0 || argv[0] != "git" {
			t.Fatalf("captured argv = %v, want git", argv)
		}
		if len(argv) < 1+len(wantPrefix) || !reflect.DeepEqual(argv[1:1+len(wantPrefix)], wantPrefix) {
			t.Fatalf("git argv %v does not start with config isolation prefix %v", argv[1:], wantPrefix)
		}
		if sub := gitSubcommandFromArgs(argv[1:]); len(sub) > 0 && sub[0] == "cat-file" {
			sawCatFile = true
		}
	}
	if !sawCatFile {
		t.Fatal("expected the direct cat-file probe to be exercised")
	}
}
