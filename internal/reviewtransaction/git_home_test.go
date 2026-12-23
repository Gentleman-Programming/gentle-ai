package reviewtransaction

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestAssessSnapshotRiskWithHomeDependentGit(t *testing.T) {
	requireSnapshotGit(t)
	if runtime.GOOS == "windows" {
		t.Skip("PATH wrapper requires a POSIX shell")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")   // Exercise Git's default $HOME/.config/git paths.
	t.Setenv("GIT_CONFIG_GLOBAL", "") // Restore any inherited override after exercising the default .gitconfig.
	if err := os.Unsetenv("GIT_CONFIG_GLOBAL"); err != nil {
		t.Fatal(err)
	}
	repo := initSnapshotRepo(t)
	writeSnapshotFile(t, repo, "notes.txt", "some notes\n")
	writeSnapshotFile(t, repo, "message", "#!/bin/sh\n") // Tracked, non-executable, and recognized only by the shebang probe.
	gitSnapshot(t, repo, "add", "--", "notes.txt", "message")
	gitSnapshot(t, repo, "commit", "-m", "add text")
	builder := SnapshotBuilder{Repo: repo}
	snapshot, err := builder.Build(t.Context(), Target{Kind: TargetExactRevision, Revision: strings.TrimSpace(gitSnapshot(t, repo, "rev-parse", "HEAD"))})
	if err != nil {
		t.Fatal(err)
	}
	control, err := builder.AssessSnapshotRisk(t.Context(), snapshot)
	wantReason := RiskReason{Code: RiskReasonProcessBoundary, Signal: SignalShellProcess, Path: "message"}
	if err != nil || control.ChangedLines != 2 || control.Level != RiskHigh || !reflect.DeepEqual(control.Reasons, []RiskReason{wantReason}) {
		t.Fatalf("control assessment = %#v, error = %v; want two text lines and high risk from %#v", control, err, wantReason)
	}

	writeSnapshotFile(t, home, ".config/git/attributes", "notes.txt binary\n")
	if got := gitSnapshot(t, repo, "diff", "--numstat", snapshot.BaseTree, snapshot.CandidateTree, "--", "notes.txt"); got != "-\t-\tnotes.txt\n" {
		t.Fatalf("ordinary Git ignored the personal attributes: %q", got)
	}
	writeSnapshotFile(t, home, ".gitconfig", "[core]\n\tbigFileThreshold = 1\n")
	if got := gitSnapshot(t, repo, "diff", "--numstat", snapshot.BaseTree, snapshot.CandidateTree, "--", "message"); got != "-\t-\tmessage\n" {
		t.Fatalf("ordinary Git ignored the personal config: %q", got)
	}

	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	// The wrapper can be supported only if this Git actually redirects the
	// global config. Check the capability independently of the version gate.
	writeSnapshotFile(t, home, "empty-config", "")
	probe := exec.Command(realGit, "config", "--global", "--list")
	probe.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+filepath.Join(home, "empty-config"))
	if output, err := probe.Output(); err != nil {
		t.Fatal(err)
	} else if strings.Contains(string(output), "core.bigfilethreshold=1") {
		t.Skip("installed Git does not redirect global config")
	}
	if err := os.Symlink(realGit, filepath.Join(home, "fixture-git")); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	shim := `#!/bin/sh
: "${HOME:?fixture HOME missing}"
for arg do
  if [ "$arg" = --version ] && [ -f "$HOME/legacy-version" ]; then
    echo 'git version 2.31.0'; exit 0
  fi
done
exec "$HOME/fixture-git" "$@"
`
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(shim), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	got, err := builder.AssessSnapshotRisk(t.Context(), snapshot)
	if err != nil {
		t.Fatalf("assessment with HOME-dependent wrapper: %v", err)
	}
	if !reflect.DeepEqual(got, control) {
		t.Fatalf("wrapped assessment = %#v, want control %#v", got, control)
	}
	t.Run("Git before global config redirection keeps HOME absent", func(t *testing.T) {
		writeSnapshotFile(t, home, "legacy-version", "")
		if _, err := builder.AssessSnapshotRisk(t.Context(), snapshot); err == nil || !strings.Contains(err.Error(), "fixture HOME missing") {
			t.Fatalf("assessment with legacy Git = %v, want wrapper refusal without HOME", err)
		}
	})
}
