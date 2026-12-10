package reviewtransaction

import (
	"context"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// citationShapeFiles names one frozen file per citation shape reported in
// #4369, plus the two unreported shapes of the same defect (S2).
var citationShapeFiles = []string{
	"Two Words.rdl", "src/modules/Variables Globales.bas", // space in the file name
	"Schema/Stored Procedures/x.sql", "Name Windows/widgets/f.js", "Name - Front/src/app.ts", // space in a directory
	"1 - Name/sub/CLAUDE.md", "TICKET - Name/001 - slug-prd.md", "13. HELPERS/util.py", "3. Name.py", "03- FILE.sql", // numbered and dashed prefixes
	"notes/2026-09-08 some words, more words here.md", "data/word — word word.json", // comma and em dash
	"docs/Changelog/release note (08-09-2026).md", "docs/[wip] plan.md", // delimiters mid-path
	"(draft) notes.md", "John's notes.md", // leading delimiter and apostrophe (S2)
	"plain.go",
	"(draft) plan.md", "plan.md", // a spaced path and its own frozen suffix
}

func citationShapesRepository(t *testing.T) *frozenRepositoryPathLookup {
	t.Helper()
	requireSnapshotGit(t)
	repo := initSnapshotRepo(t)
	writeSnapshotFile(t, repo, "base.txt", "base\n")
	gitSnapshot(t, repo, "add", "-A", "--")
	gitSnapshot(t, repo, "commit", "-m", "base")
	base := strings.TrimSpace(gitSnapshot(t, repo, "rev-parse", "HEAD^{tree}"))
	for _, name := range citationShapeFiles {
		writeSnapshotFile(t, repo, name, "candidate\n")
	}
	gitSnapshot(t, repo, "add", "-A", "--")
	gitSnapshot(t, repo, "commit", "-m", "candidate")
	candidate := strings.TrimSpace(gitSnapshot(t, repo, "rev-parse", "HEAD^{tree}"))
	writeSnapshotFile(t, repo, "live only.md", "not frozen\n")
	repository, cleanup, err := newFrozenRepositoryPathLookup(t.Context(), FrozenCandidateContext{repositoryRoot: repo, BaseTree: base, CandidateTree: candidate})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cleanup)
	return repository
}

func citationShapeRefusal(t *testing.T, repository *frozenRepositoryPathLookup, proof string) (string, string) {
	t.Helper()
	repository.cache = map[string]bool{}
	noBasename := func(string) (string, bool, error) { return "", false, nil }
	// The line counter is nil here: these cases pin the citation shapes, and
	// the frozen line check is proven through AdmitArtifact.
	reason, offender, err := referenceRefusal(proof, repository.contains, noBasename, repository.containsSpaced, nil)
	if err != nil {
		t.Fatalf("%q: %v", proof, err)
	}
	return reason, offender
}

func TestCitationShapesAdmitOnlyTheWholeFrozenPath(t *testing.T) {
	repository := citationShapesRepository(t)
	type admitted struct {
		proof string
		paths []string
	}
	var cases []admitted
	for _, name := range citationShapeFiles {
		for _, form := range []string{"see %s:6", "%s:6", "(%s:6)", "reviewed %s:6, then stopped."} {
			cases = append(cases, admitted{strings.Replace(form, "%s", name, 1), []string{name}})
		}
	}
	cases = append(cases, admitted{"see Schema/Stored Procedures/x.sql:154 and Name - Front/src/app.ts:884",
		[]string{"Schema/Stored Procedures/x.sql", "Name - Front/src/app.ts"}})
	for _, quoted := range []string{"see 'Two Words.rdl:6'", "see `Two Words.rdl:6`", `see "Two Words.rdl:6"`, "('Two Words.rdl:6')"} {
		cases = append(cases, admitted{quoted, []string{"Two Words.rdl"}})
	}
	for _, tt := range cases {
		reason, offender := citationShapeRefusal(t, repository, tt.proof)
		if reason != "" || offender != "" {
			t.Errorf("%q refused: reason=%q offender=%q", tt.proof, reason, offender)
			continue
		}
		for _, path := range tt.paths {
			if !repository.cache[path] {
				t.Errorf("%q admitted without looking up the whole frozen path %q", tt.proof, path)
			}
		}
	}
}

func TestCitationShapesRefuseUnfrozenOrMalformedPaths(t *testing.T) {
	repository := citationShapesRepository(t)
	const unknown = "unknown_or_malformed_repository_path"
	for _, tt := range []struct{ proof, reason, offender string }{
		{"see (draft) other.md:6", unknown, "other.md:6"},
		{"see Jane's notes.md:6", unknown, "notes.md:6"},
		{"see missing dir/nope file.md:6", unknown, "file.md:6"},
		{"see docs/Changelog/other note (08-09-2026).md:6", unknown, "(08-09-2026).md:6"},
		{"see live only.md:6", unknown, "only.md:6"},
		{`see Name Windows\widgets\f.js:6`, unknown, `Windows\widgets\f.js:6`},
		{"see C:/repo/Two Words.rdl:6", unknown, "Words.rdl:6"},
		{"see ../Two Words.rdl:6", unknown, "Words.rdl:6"},
		{"see a/b Two Words.rdl:6", artifactAmbiguousCitationReason, "Words.rdl:6"},
	} {
		reason, offender := citationShapeRefusal(t, repository, tt.proof)
		if reason != tt.reason || offender != tt.offender {
			t.Errorf("%q: reason=%q offender=%q, want %q %q", tt.proof, reason, offender, tt.reason, tt.offender)
		}
	}
}

func TestReferenceOutsideRepositoryCitationShapesSpawnBoundedLookups(t *testing.T) {
	repository := citationShapesRepository(t)
	original := gitCommandContext
	t.Cleanup(func() { gitCommandContext = original })
	spawns := 0
	gitCommandContext = func(ctx context.Context, name string, args ...string) *exec.Cmd {
		if slices.Contains(args, "ls-tree") {
			if slices.Contains(args, "-r") {
				t.Errorf("citation requested a recursive tree inventory: %q", args)
			}
			spawns++
		}
		return original(ctx, name, args...)
	}
	// The candidate "13. HELPERS" is a frozen directory and a prefix of a
	// longer candidate; batching both would list the directory's entries.
	if reason, offender := citationShapeRefusal(t, repository, "see 13. HELPERS/util.py 13. HELPERS:6"); reason != "" || offender != "" {
		t.Errorf("directory-prefix candidates: reason=%q offender=%q", reason, offender)
	}
	prose := strings.Repeat("word ", artifactSpacedReferenceMaxStarts+4)
	// One literal lookup per tree for the candidate starts, and one per tree
	// for the exact citation when no start matches.
	for _, path := range []string{"plain.go", "Two Words.rdl"} {
		spawns = 0
		reason, offender := citationShapeRefusal(t, repository, prose+path+":6")
		if reason != "" || offender != "" || !repository.cache[path] || spawns > 2*len(repository.trees) {
			t.Errorf("%q after prose: reason=%q offender=%q resolved=%v spawns=%d", path, reason, offender, repository.cache[path], spawns)
		}
	}
}

// The delimiter loop, apostrophe gap and batched lookup weaken no refusal.
func TestCitationShapesKeepEveryRefusal(t *testing.T) {
	repository := citationShapesRepository(t)
	const unknown = "unknown_or_malformed_repository_path"
	for _, tt := range []struct{ proof, reason, offender string }{
		{"see (draft) missing.md:6", unknown, "missing.md:6"},
		{"see John's missing.md:6", unknown, "missing.md:6"},
		{"see other/(draft) notes.md:6", unknown, "notes.md:6"},
		{"see x(draft) notes.md:6", unknown, "notes.md:6"},
		{"see a/John's notes.md:6", unknown, "notes.md:6"},
		{"see ../(draft) notes.md:6", unknown, "notes.md:6"},
		{"see C:/(draft) notes.md:6", unknown, "notes.md:6"},
		{`see (draft)\notes.md:6`, unknown, `(draft)\notes.md:6`},
		{"see Two Word?.rdl:6", unknown, "Word?.rdl:6"},
		{"see Two Words.rd*:6", unknown, "Words.rd*:6"},
		{"see (draft) notes.md:6 and missing.go:1", unknown, "missing.go:1"},
		{"see John's notes.md:6 then (draft) missing.md:2", unknown, "missing.md:2"},
		{"see a/b (draft) notes.md:6", artifactAmbiguousCitationReason, "notes.md:6"},
		{"see a/b John's notes.md:6", artifactAmbiguousCitationReason, "notes.md:6"},
		// Both the spaced path and its suffix are frozen: slash-bearing prose
		// before them leaves the start undecidable, so quotes are required.
		{"for input/output see (draft) plan.md:6", artifactAmbiguousCitationReason, "plan.md:6"},
	} {
		reason, offender := citationShapeRefusal(t, repository, tt.proof)
		if reason != tt.reason || offender != tt.offender {
			t.Errorf("%q: reason=%q offender=%q, want %q %q", tt.proof, reason, offender, tt.reason, tt.offender)
		}
	}
	if reason, offender := citationShapeRefusal(t, repository, "for input/output see `(draft) plan.md:6`"); reason != "" {
		t.Errorf("quoted citation after slash-bearing prose refused: %q %q", reason, offender)
	}
}

// Contradictory or oversized ls-tree output fails closed, never admits.
func TestCitationLookupFailsClosedOnBadGitOutput(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("needs a POSIX sh to stand in for git")
	}
	repository := citationShapesRepository(t)
	original := gitCommandContext
	t.Cleanup(func() { gitCommandContext = original })
	hex := strings.Repeat("0123456789", 4)
	for name, script := range map[string]string{
		"over limit": "i=0; while [ $i -lt 50 ]; do printf '100644 blob " + hex + "\\tTwo Words.rdl\\000'; i=$((i+1)); done",
		"non-exact":  "printf '100644 blob " + hex + "\\tother.md\\000'",
		"bad mode":   "printf '100644 tree " + hex + "\\tTwo Words.rdl\\000'",
		"git failed": "exit 1",
	} {
		gitCommandContext = func(ctx context.Context, cmd string, args ...string) *exec.Cmd {
			if slices.Contains(args, "ls-tree") {
				return exec.CommandContext(ctx, "sh", "-c", script)
			}
			return original(ctx, cmd, args...)
		}
		repository.cache = map[string]bool{}
		noBasename := func(string) (string, bool, error) { return "", false, nil }
		if _, _, err := referenceRefusal("see Two Words.rdl:6", repository.contains, noBasename, repository.containsSpaced, nil); err == nil {
			t.Errorf("%s: lookup admitted or refused without failing closed", name)
		}
		if repository.cache["Two Words.rdl"] {
			t.Errorf("%s: cached a file from contradictory output", name)
		}
	}
}

// On Windows Git aborts on a drive pathspec, turning a refusal into an error.
func TestCitationLookupNeverAsksGitForDrivePaths(t *testing.T) {
	repository := citationShapesRepository(t)
	original := gitCommandContext
	t.Cleanup(func() { gitCommandContext = original })
	gitCommandContext = func(ctx context.Context, name string, args ...string) *exec.Cmd {
		for _, argument := range args {
			if strings.HasPrefix(argument, ":(literal)C:") || strings.HasPrefix(argument, ":(literal)d:") {
				t.Errorf("git was asked for a drive-prefixed path: %q", args)
			}
		}
		return original(ctx, name, args...)
	}
	for _, proof := range []string{"see C:/repo/Two Words.rdl:6", "see C:/(draft) notes.md:6", "see C:/repo/plain.go:6", "see C:Two Words.rdl:6", "see d:plain.go:6"} {
		if reason, _ := citationShapeRefusal(t, repository, proof); reason != "unknown_or_malformed_repository_path" {
			t.Errorf("%q: reason=%q, want an unknown-path refusal", proof, reason)
		}
	}
}
