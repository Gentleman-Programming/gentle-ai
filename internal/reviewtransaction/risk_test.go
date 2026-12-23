package reviewtransaction

import (
	"context"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"sort"
	"strings"
	"testing"
)

func TestClassifyRiskUsesDeterministicFirstMatch(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		input RiskInput
		want  RiskLevel
	}{
		{name: "auth path is high", input: RiskInput{Stats: []DiffStat{{Path: "internal/auth/token.go", Additions: 1}}}, want: RiskHigh},
		{name: "update signal is high", input: RiskInput{Signals: []RiskSignal{SignalUpdate}}, want: RiskHigh},
		{name: "security signal is high", input: RiskInput{Signals: []RiskSignal{SignalSecurity}}, want: RiskHigh},
		{name: "payments signal is high", input: RiskInput{Signals: []RiskSignal{SignalPayments}}, want: RiskHigh},
		{name: "data exposure signal is high", input: RiskInput{Signals: []RiskSignal{SignalDataExposure}}, want: RiskHigh},
		{name: "data loss signal is high", input: RiskInput{Signals: []RiskSignal{SignalDataLoss}}, want: RiskHigh},
		{name: "permissions signal is high", input: RiskInput{Signals: []RiskSignal{SignalPermissions}}, want: RiskHigh},
		{name: "shell process signal is high", input: RiskInput{Signals: []RiskSignal{SignalShellProcess}}, want: RiskHigh},
		{
			name: "generated golden does not raise authored risk",
			input: RiskInput{
				OnlyPassiveContentChanges: true,
				Stats:                     []DiffStat{{Path: "testdata/golden/rendered.golden", Additions: 401, Generated: true}},
			},
			want: RiskLow,
		},
		{
			name:  "passive documentation is low at any size",
			input: RiskInput{OnlyPassiveContentChanges: true, Stats: []DiffStat{{Path: "docs/guide.md", Additions: 4_000}}},
			want:  RiskLow,
		},
		{
			name: "operational markdown is a consolidated review, not 4R",
			input: RiskInput{
				Stats: []DiffStat{{Path: "prompts/system.md", Additions: 401}},
			},
			want: RiskMedium,
		},
		{
			name: "passive documentation with a semantic signal remains high",
			input: RiskInput{
				OnlyPassiveContentChanges: true,
				Stats:                     []DiffStat{{Path: "docs/security/guide.md", Additions: 401}},
			},
			want: RiskHigh,
		},
		{name: "large code is still one consolidated review", input: RiskInput{Stats: []DiffStat{{Path: "internal/app.go", Additions: 401}}}, want: RiskMedium},
		{name: "configuration cannot be low", input: RiskInput{OnlyPassiveContentChanges: true, TouchesConfiguration: true}, want: RiskMedium},
		{name: "remaining executable change is medium", input: RiskInput{Stats: []DiffStat{{Path: "internal/ui/view.go", Additions: 1}}}, want: RiskMedium},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := ClassifyRisk(tt.input)
			if err != nil {
				t.Fatalf("ClassifyRisk() error = %v", err)
			}
			if got != tt.want {
				t.Fatalf("ClassifyRisk() = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestNativeReviewAuthorityPathsAreRecognizedButNotHotPaths pins the exact
// authority file set while proving a small touch is no longer 4R by name.
func TestNativeReviewAuthorityPathsAreRecognizedButNotHotPaths(t *testing.T) {
	tests := []struct {
		path      string
		authority bool
	}{
		{path: "internal/reviewtransaction/compact.go", authority: true},
		{path: "internal/reviewtransaction/transaction.go", authority: true},
		{path: "internal/reviewtransaction/compact_store.go", authority: true},
		{path: "internal/reviewtransaction/store.go", authority: true},
		{path: "internal/reviewtransaction/compact_gate.go", authority: true},
		{path: "internal/reviewtransaction/gate.go", authority: true},
		{path: "internal/reviewtransaction/compact_test.go"},
		{path: "docs/internal/reviewtransaction/compact.go"},
		{path: "internal/reviewtransaction/compact_chain.go"},
		{path: "internal/reviewtransaction/snapshot.go"},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			if got := isNativeReviewAuthorityPath(tt.path); got != tt.authority {
				t.Fatalf("isNativeReviewAuthorityPath(%q) = %t, want %t", tt.path, got, tt.authority)
			}
			if signals := hotPathRiskSignals(tt.path); len(signals) != 0 {
				t.Fatalf("hotPathRiskSignals(%q) = %v, want none", tt.path, signals)
			}
			got, err := ClassifyRisk(RiskInput{Stats: []DiffStat{{Path: tt.path, Additions: 1}}})
			if err != nil || got != RiskMedium {
				t.Fatalf("ClassifyRisk(%q) = %q, %v; want %q", tt.path, got, err, RiskMedium)
			}
		})
	}
}

// TestWebhookPathsEmitSecurityHotPath proves a webhook path is security
// evidence: webhook handlers own signature verification, credential handling,
// and authorization boundaries, so they must reach focused 4R.
func TestWebhookPathsEmitSecurityHotPath(t *testing.T) {
	t.Parallel()
	tests := []struct {
		path     string
		security bool
	}{
		{path: "backend/app/api/routes/meta_webhook.py", security: true},
		{path: "internal/webhook/handler.go", security: true},
		{path: "src/webhook-dispatcher.ts", security: true},
		{path: "internal/ui/view.go"},
		{path: "docs/guide.md"},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			t.Parallel()
			signals := hotPathRiskSignals(tt.path)
			if got := slices.Contains(signals, SignalSecurity); got != tt.security {
				t.Fatalf("hotPathRiskSignals(%q) = %v, security = %t", tt.path, signals, tt.security)
			}
			if !tt.security {
				return
			}
			want := []RiskReason{{Code: RiskReasonHotPath, Signal: SignalSecurity, Path: tt.path}}
			if got := deriveSnapshotRiskReasons([]DiffStat{{Path: tt.path, Additions: 1}}, nil); !reflect.DeepEqual(got, want) {
				t.Fatalf("deriveSnapshotRiskReasons(%q) = %#v, want %#v", tt.path, got, want)
			}
			level, err := ClassifyRisk(RiskInput{Stats: []DiffStat{{Path: tt.path, Additions: 1}}})
			if err != nil || level != RiskHigh {
				t.Fatalf("ClassifyRisk(%q) = %q, %v; want %q", tt.path, level, err, RiskHigh)
			}
			lenses, err := SelectReviewLenses(RiskAssessment{Level: level}, "risk")
			if err != nil || !reflect.DeepEqual(lenses, supportedLenses) {
				t.Fatalf("SelectReviewLenses(%q) = %v, %v; want canonical 4R %v", tt.path, lenses, err, supportedLenses)
			}
		})
	}
}

func TestPureDocumentationReviewPathExcludesOperationalMarkdown(t *testing.T) {
	tests := []struct {
		path string
		want bool
	}{
		{path: "docs/guide.md", want: true},
		{path: "README.md", want: true},
		{path: "book/chapter.mdx", want: true},
		{path: "docs/agents.md", want: false},
		{path: "prompts/system.md", want: false},
		{path: "docs/system-prompt.md", want: false},
		{path: "docs/agent-rules.md", want: false},
		{path: "docs/workflow.md", want: false},
		{path: "docs/runtime.md", want: false},
		{path: "internal/assets/claude/agents/review-risk.md", want: false},
		{path: "AGENTS.md", want: false},
		{path: "claude.md", want: false},
		{path: "Gemini.md", want: false},
		{path: "tools.md", want: false},
		{path: ".github/workflows/release.md", want: false},
		{path: "runtime/README.md", want: false},
		{path: "docs/diagram.svg", want: false},
		{path: "config/settings.yaml", want: false},
		{path: "internal/app.go", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			if got := isPassiveContentCandidatePath(tt.path); got != tt.want {
				t.Fatalf("isPassiveContentCandidatePath(%q) = %t, want %t", tt.path, got, tt.want)
			}
		})
	}
}

func TestPureDocumentationReviewStatRequiresRegularNonExecutableFiles(t *testing.T) {
	for _, stat := range []DiffStat{
		{Path: "docs/guide.md", OldMode: "100644", NewMode: "120000"},
		{Path: "docs/guide.md", OldMode: "100755", NewMode: "100755"},
		{Path: "docs/guide.md", OldMode: "160000", NewMode: "160000"},
	} {
		if isPassiveContentCandidateStat(stat) {
			t.Fatalf("isPassiveContentCandidateStat(%#v) accepted an active file mode", stat)
		}
	}
	if !isPassiveContentCandidateStat(DiffStat{Path: "docs/guide.md", OldMode: "100644", NewMode: "100644"}) {
		t.Fatal("isPassiveContentCandidateStat() rejected a regular static document")
	}
}

func TestStaticMDXDocumentRejectsRuntimeSyntaxOutsideCodeExamples(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    bool
	}{
		{name: "plain prose", content: "# Chapter\n\nStatic prose.\n", want: true},
		{name: "fenced example", content: "```tsx\nexport const Example = <Widget />\n```\n", want: true},
		{name: "inline code example", content: "Use `<Widget value={1} />` here.\n", want: true},
		{name: "double-backtick inline code", content: "Use ``<Widget value={1} />`` here.\n", want: true},
		{name: "mismatched code span", content: "Use `<Widget />`` here.\n", want: false},
		{name: "escaped opening backtick", content: "Use \\`<Widget />` here.\n", want: false},
		{name: "escaped closing backtick", content: "Use `<Widget />\\` here.\n", want: false},
		{name: "ESM import", content: "import Widget from './widget'\n", want: false},
		{name: "comment-separated ESM import", content: "import/* runtime */Widget from './widget'\n", want: false},
		{name: "comment-prefixed ESM import", content: "/* runtime */ import Widget from './widget'\n", want: false},
		{name: "BOM-prefixed ESM import", content: "\uFEFFimport Widget from './widget'\n", want: false},
		{name: "multiline ESM import", content: "import\nWidget from './widget'\n", want: false},
		{name: "ESM export", content: "export const value = 1\n", want: false},
		{name: "JSX component", content: "Read <Widget /> next.\n", want: false},
		{name: "expression", content: "Current value: {value}\n", want: false},
		{name: "comment delimiter prose", content: "C comments begin with /* and end with */.\n", want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isStaticMDXDocument([]byte(tt.content)); got != tt.want {
				t.Fatalf("isStaticMDXDocument() = %t, want %t", got, tt.want)
			}
		})
	}
}

func TestLowRiskReviewPathPolicyUsesCanonicalPOSIXOperationalBoundaries(t *testing.T) {
	tests := []struct {
		name string
		stat DiffStat
		want bool
	}{
		{name: "ordinary Markdown", stat: DiffStat{Path: "docs/guide.md", Additions: 1, NewMode: "100644"}, want: true},
		{name: "active SVG", stat: DiffStat{Path: "docs/diagram.svg", Additions: 1, NewMode: "100644"}},
		{name: "AGENTS instructions", stat: DiffStat{Path: "AGENTS.md", Additions: 1, NewMode: "100644"}},
		{name: "nested CLAUDE instructions", stat: DiffStat{Path: "docs/CLAUDE.md", Additions: 1, NewMode: "100644"}},
		{name: "GEMINI instructions", stat: DiffStat{Path: "GEMINI.md", Additions: 1, NewMode: "100644"}},
		{name: "KIMI instructions", stat: DiffStat{Path: "KIMI.md", Additions: 1, NewMode: "100644"}},
		{name: "SKILL instructions", stat: DiffStat{Path: "skills/go/SKILL.md", Additions: 1, NewMode: "100644"}},
		{name: "copilot instructions", stat: DiffStat{Path: ".github/copilot-instructions.md", Additions: 1, NewMode: "100644"}},
		{name: "agent name", stat: DiffStat{Path: "docs/review-agent.md", Additions: 1, NewMode: "100644"}},
		{name: "skill path", stat: DiffStat{Path: "skills/review/guide.md", Additions: 1, NewMode: "100644"}},
		{name: "prompt path", stat: DiffStat{Path: "prompts/review.md", Additions: 1, NewMode: "100644"}},
		{name: "instruction name", stat: DiffStat{Path: "docs/review-instructions.md", Additions: 1, NewMode: "100644"}},
		{name: "orchestrator name", stat: DiffStat{Path: "docs/review-orchestrator.md", Additions: 1, NewMode: "100644"}},
		{name: "workflow path", stat: DiffStat{Path: "workflows/release.md", Additions: 1, NewMode: "100644"}},
		{name: "dot agent", stat: DiffStat{Path: ".agent/rules.md", Additions: 1, NewMode: "100644"}},
		{name: "dot agents", stat: DiffStat{Path: ".agents/reviewer.md", Additions: 1, NewMode: "100644"}},
		{name: "dot codex", stat: DiffStat{Path: ".codex/instructions.md", Additions: 1, NewMode: "100644"}},
		{name: "dot cursor", stat: DiffStat{Path: ".cursor/rules.md", Additions: 1, NewMode: "100644"}},
		{name: "Claude command", stat: DiffStat{Path: ".claude/commands/deploy.md", Additions: 1, NewMode: "100644"}},
		{name: "dot opencode", stat: DiffStat{Path: ".opencode/agents.md", Additions: 1, NewMode: "100644"}},
		{name: "GitHub agents", stat: DiffStat{Path: ".github/agents/reviewer.md", Additions: 1, NewMode: "100644"}},
		{name: "Windsurf workflows", stat: DiffStat{Path: ".windsurf/workflows/release.md", Additions: 1, NewMode: "100644"}},
		{name: "internal runtime", stat: DiffStat{Path: "internal/runtime/prompt.md", Additions: 1, NewMode: "100644"}},
		{name: "internal assets", stat: DiffStat{Path: "internal/assets/agent.md", Additions: 1, NewMode: "100644"}},
		{name: "internal templates", stat: DiffStat{Path: "internal/templates/review.md", Additions: 1, NewMode: "100644"}},
		{name: "runtime policy", stat: DiffStat{Path: "runtime/policy.md", Additions: 1, NewMode: "100644"}},
		{name: "OpenSpec", stat: DiffStat{Path: "openspec/changes/example/proposal.md", Additions: 1, NewMode: "100644"}},
		{name: "MDX", stat: DiffStat{Path: "docs/guide.mdx", Additions: 1, NewMode: "100644"}, want: true},
		{name: "source comment", stat: DiffStat{Path: "internal/view.go", Additions: 1, NewMode: "100644"}},
		{name: "binary Markdown", stat: DiffStat{Path: "docs/guide.md", Binary: true, NewMode: "100644"}},
		{name: "binary image asset", stat: DiffStat{Path: "assets/logo.png", Binary: true, NewMode: "100644"}, want: true},
		{name: "binary image under agents", stat: DiffStat{Path: ".claude/agents/logo.png", Binary: true, NewMode: "100644"}},
		{name: "executable image", stat: DiffStat{Path: "assets/logo.png", Binary: true, NewMode: "100755"}},
		{name: "symlink Markdown", stat: DiffStat{Path: "docs/guide.md", Additions: 1, NewMode: "120000"}},
		{name: "gitlink Markdown", stat: DiffStat{Path: "docs/guide.md", Additions: 1, NewMode: "160000"}},
		{name: "executable Markdown", stat: DiffStat{Path: "docs/guide.md", Additions: 1, NewMode: "100755"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isPassiveContentCandidateStat(tt.stat); got != tt.want {
				t.Fatalf("isPassiveContentCandidateStat(%#v) = %t, want %t", tt.stat, got, tt.want)
			}
		})
	}
}

// TestClassifyRiskIgnoresTheFormerFourHundredLineBoundary is the regression
// guard for the removed size rule: the old escalation boundary must no longer
// change anything on either side of it.
func TestClassifyRiskIgnoresTheFormerFourHundredLineBoundary(t *testing.T) {
	t.Parallel()
	for _, lines := range []int{LargeChangeLines, LargeChangeLines + 1} {
		got, err := ClassifyRisk(RiskInput{
			Stats:                     []DiffStat{{Path: "docs/ordinary-guide.md", Additions: lines}},
			OnlyPassiveContentChanges: true,
		})
		if err != nil || got != RiskLow {
			t.Fatalf("ClassifyRisk(%d Markdown lines) = %q, %v; want %q", lines, got, err, RiskLow)
		}
	}
}

func TestFallbackRiskReasonUsesTheSameLowRiskStatPolicy(t *testing.T) {
	for _, tt := range []struct {
		name string
		stat DiffStat
		want RiskReasonCode
	}{
		{name: "ordinary Markdown", stat: DiffStat{Path: "docs/guide.md", Additions: 1, NewMode: "100644"}, want: RiskReasonNonExecutableOnly},
		{name: "active SVG", stat: DiffStat{Path: "docs/diagram.svg", Additions: 1, NewMode: "100644"}, want: RiskReasonExecutableChange},
		{name: "binary Markdown", stat: DiffStat{Path: "docs/guide.md", Binary: true, NewMode: "100644"}, want: RiskReasonExecutableChange},
		{name: "mode-only Markdown", stat: DiffStat{Path: "docs/guide.md", ModeOnly: true, OldMode: "100644", NewMode: "100644"}, want: RiskReasonExecutableChange},
		{name: "operational Markdown", stat: DiffStat{Path: "AGENTS.md", Additions: 1, NewMode: "100644"}, want: RiskReasonExecutableChange},
		{name: "Claude command", stat: DiffStat{Path: ".claude/commands/deploy.md", Additions: 1, NewMode: "100644"}, want: RiskReasonExecutableChange},
		{name: "runtime policy", stat: DiffStat{Path: "runtime/policy.md", Additions: 1, NewMode: "100644"}, want: RiskReasonExecutableChange},
	} {
		t.Run(tt.name, func(t *testing.T) {
			reasons := deriveSnapshotRiskReasons([]DiffStat{tt.stat}, nil)
			if len(reasons) != 1 || reasons[0].Code != tt.want {
				t.Fatalf("risk reasons = %#v, want %q", reasons, tt.want)
			}
		})
	}
}

func TestCountChangedLinesHasOneCrossAdapterRule(t *testing.T) {
	stats := []DiffStat{
		{Path: "generated/client.go", Additions: 250, Deletions: 50, Generated: true},
		{Path: "internal/x.go", Additions: 100, Deletions: 1},
		{Path: "image.bin", Additions: 999, Deletions: 999, Binary: true},
		{Path: "script.sh", ModeOnly: true},
		{Path: "renamed.txt"},
	}

	got, err := CountChangedLines(stats)
	if err != nil {
		t.Fatalf("CountChangedLines() error = %v", err)
	}
	if got != 401 {
		t.Fatalf("CountChangedLines() = %d, want 401", got)
	}
	if _, err := CountChangedLines([]DiffStat{{Path: "same.go", Additions: 1}, {Path: "same.go", Deletions: 1}}); err == nil {
		t.Fatal("CountChangedLines() accepted duplicate logical paths")
	}
}

// TestChangedLinesIsRenameAwareForAPureFileMove is issue #4107: a pure
// relocation of a 100-line file used to be charged as a full 100-line
// deletion at the old path plus a full 100-line insertion at the new path
// (200 changed lines), even though nothing inside the file changed.
func TestChangedLinesIsRenameAwareForAPureFileMove(t *testing.T) {
	requireSnapshotGit(t)
	repo := initSnapshotRepo(t)
	var lines strings.Builder
	for i := 0; i < 100; i++ {
		fmt.Fprintf(&lines, "line %d\n", i)
	}
	writeSnapshotFile(t, repo, "big.txt", lines.String())
	gitSnapshot(t, repo, "add", "--", "big.txt")
	gitSnapshot(t, repo, "commit", "-m", "add big file")

	gitSnapshot(t, repo, "mv", "big.txt", "moved-big.txt")
	gitSnapshot(t, repo, "add", "-A", "--")

	snapshot, err := (SnapshotBuilder{Repo: repo}).Build(context.Background(), Target{Kind: TargetCurrentChanges, Projection: ProjectionStaged, IntendedUntracked: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := (SnapshotBuilder{Repo: repo}).ChangedLines(context.Background(), snapshot)
	if err != nil {
		t.Fatalf("ChangedLines() error = %v", err)
	}
	if got != 0 {
		t.Fatalf("ChangedLines() = %d, want 0 for a pure file move", got)
	}
}

// TestChangedLinesRenameAwareStillCountsAuthoredEditsInsideTheMovedFile
// proves the rename-aware accounting only removes the accounting artifact of
// the move; a genuine edit made alongside the move is still charged.
func TestChangedLinesRenameAwareStillCountsAuthoredEditsInsideTheMovedFile(t *testing.T) {
	requireSnapshotGit(t)
	repo := initSnapshotRepo(t)
	var lines strings.Builder
	for i := 0; i < 100; i++ {
		fmt.Fprintf(&lines, "line %d\n", i)
	}
	writeSnapshotFile(t, repo, "big.txt", lines.String())
	gitSnapshot(t, repo, "add", "--", "big.txt")
	gitSnapshot(t, repo, "commit", "-m", "add big file")

	gitSnapshot(t, repo, "mv", "big.txt", "moved-big.txt")
	writeSnapshotFile(t, repo, "moved-big.txt", lines.String()+"one more authored line\n")
	gitSnapshot(t, repo, "add", "-A", "--")

	snapshot, err := (SnapshotBuilder{Repo: repo}).Build(context.Background(), Target{Kind: TargetCurrentChanges, Projection: ProjectionStaged, IntendedUntracked: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := (SnapshotBuilder{Repo: repo}).ChangedLines(context.Background(), snapshot)
	if err != nil {
		t.Fatalf("ChangedLines() error = %v", err)
	}
	if got != 1 {
		t.Fatalf("ChangedLines() = %d, want 1 for one authored line inside a moved file", got)
	}
}

// TestChangedLinesFallsBackToConservativeTotalWhenRenameSizingFails proves
// rename-aware sizing is advisory, never load-bearing: when the independent
// diff invocation renameAwareSavings depends on fails, ChangedLines must
// still charge the ordinary no-rename total instead of refusing the charge.
func TestChangedLinesFallsBackToConservativeTotalWhenRenameSizingFails(t *testing.T) {
	requireSnapshotGit(t)
	repo := initSnapshotRepo(t)
	var lines strings.Builder
	for i := 0; i < 100; i++ {
		fmt.Fprintf(&lines, "line %d\n", i)
	}
	writeSnapshotFile(t, repo, "big.txt", lines.String())
	gitSnapshot(t, repo, "add", "--", "big.txt")
	gitSnapshot(t, repo, "commit", "-m", "add big file")
	gitSnapshot(t, repo, "mv", "big.txt", "moved-big.txt")
	gitSnapshot(t, repo, "add", "-A", "--")

	snapshot, err := (SnapshotBuilder{Repo: repo}).Build(context.Background(), Target{Kind: TargetCurrentChanges, Projection: ProjectionStaged, IntendedUntracked: []string{}})
	if err != nil {
		t.Fatal(err)
	}

	original := gitCommandContext
	t.Cleanup(func() { gitCommandContext = original })
	gitCommandContext = func(ctx context.Context, name string, args ...string) *exec.Cmd {
		if slices.Contains(args, "-M") {
			// Fail only the rename-aware sizing invocation; every other Git
			// call (DiffStats, etc.) runs normally.
			return exec.CommandContext(ctx, "git", "not-a-real-git-subcommand-for-testing")
		}
		return original(ctx, name, args...)
	}

	got, err := (SnapshotBuilder{Repo: repo}).ChangedLines(context.Background(), snapshot)
	if err != nil {
		t.Fatalf("ChangedLines() error = %v, want a fallback to the conservative no-rename total instead of a hard failure", err)
	}
	if got != 200 {
		t.Fatalf("ChangedLines() = %d, want 200 (the conservative no-rename total: 100 deletions + 100 insertions)", got)
	}
}

// pureMoveSnapshotForAgreement builds a staged pure file move and returns its
// snapshot, shared by the two agreement tests below.
func pureMoveSnapshotForAgreement(t *testing.T) (string, Snapshot) {
	t.Helper()
	requireSnapshotGit(t)
	repo := initSnapshotRepo(t)
	var lines strings.Builder
	for i := 0; i < 100; i++ {
		fmt.Fprintf(&lines, "line %d\n", i)
	}
	writeSnapshotFile(t, repo, "big.txt", lines.String())
	gitSnapshot(t, repo, "add", "--", "big.txt")
	gitSnapshot(t, repo, "commit", "-m", "add big file")
	gitSnapshot(t, repo, "mv", "big.txt", "moved-big.txt")
	gitSnapshot(t, repo, "add", "-A", "--")
	snapshot, err := (SnapshotBuilder{Repo: repo}).Build(context.Background(), Target{Kind: TargetCurrentChanges, Projection: ProjectionStaged, IntendedUntracked: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	return repo, snapshot
}

// TestChangedLinesAndInspectorAgreeOnTheSameRenamePairForAPureMove is the R4
// correction's core proof: ChangedLines' rename-aware sizing and
// PrepareCandidateInspector both derive their pairing via the same
// frozenRenamePairs derivation (each still its own git invocation), so for
// the identical frozen boundary they see the identical pair on the ordinary
// (non-failing) path.
func TestChangedLinesAndInspectorAgreeOnTheSameRenamePairForAPureMove(t *testing.T) {
	repo, snapshot := pureMoveSnapshotForAgreement(t)

	lines, err := (SnapshotBuilder{Repo: repo}).ChangedLines(context.Background(), snapshot)
	if err != nil {
		t.Fatalf("ChangedLines() error = %v", err)
	}
	if lines != 0 {
		t.Fatalf("ChangedLines() = %d, want 0 for a pure move", lines)
	}

	inspector, err := (SnapshotBuilder{Repo: repo}).PrepareCandidateInspector(context.Background(), snapshot)
	if err != nil {
		t.Fatalf("PrepareCandidateInspector() error = %v", err)
	}
	defer inspector.Close()
	frozen := inspector.FrozenCandidateContext()
	if frozen.RenamePairingDegraded {
		t.Fatal("FrozenCandidateContext.RenamePairingDegraded = true, want false")
	}
	pair, ok := frozen.RenamePairs["big.txt"]
	if !ok || pair.partner != "moved-big.txt" {
		t.Fatalf("FrozenCandidateContext.RenamePairs[big.txt] = %#v, ok=%v; want partner moved-big.txt", pair, ok)
	}
	// The same pairing sizing used: additions+deletions inside the moved
	// file account for the whole 0-line ChangedLines() result above.
	if pair.additions+pair.deletions != 0 {
		t.Fatalf("recorded pair additions+deletions = %d, want 0 to agree with ChangedLines()", pair.additions+pair.deletions)
	}
}

// TestChangedLinesAndInspectorDegradeConsistentlyWhenRenamePairingFails is
// the R4 correction's degradation proof: when both invocations of the shared
// frozenRenamePairs derivation fail (injected here for both), ChangedLines'
// sizing (no rename credit) and PrepareCandidateInspector's patch reads
// (--no-renames) fall back the same way, each recording its own failure the
// identical way -- RenamePairingDegraded observable on the inspector side.
func TestChangedLinesAndInspectorDegradeConsistentlyWhenRenamePairingFails(t *testing.T) {
	repo, snapshot := pureMoveSnapshotForAgreement(t)

	original := gitCommandContext
	t.Cleanup(func() { gitCommandContext = original })
	gitCommandContext = func(ctx context.Context, name string, args ...string) *exec.Cmd {
		if slices.Contains(args, "-M") {
			return exec.CommandContext(ctx, "git", "not-a-real-git-subcommand-for-testing")
		}
		return original(ctx, name, args...)
	}

	lines, err := (SnapshotBuilder{Repo: repo}).ChangedLines(context.Background(), snapshot)
	if err != nil {
		t.Fatalf("ChangedLines() error = %v, want a fallback instead of a hard failure", err)
	}
	if lines != 200 {
		t.Fatalf("ChangedLines() = %d, want 200 (no rename credit once pairing degrades)", lines)
	}

	inspector, err := (SnapshotBuilder{Repo: repo}).PrepareCandidateInspector(context.Background(), snapshot)
	if err != nil {
		t.Fatalf("PrepareCandidateInspector() error = %v, want it to degrade instead of aborting", err)
	}
	defer inspector.Close()
	frozen := inspector.FrozenCandidateContext()
	if !frozen.RenamePairingDegraded {
		t.Fatal("FrozenCandidateContext.RenamePairingDegraded = false, want true once pairing failed")
	}
	if len(frozen.RenamePairs) != 0 {
		t.Fatalf("FrozenCandidateContext.RenamePairs = %#v, want empty once pairing failed", frozen.RenamePairs)
	}
	var oldIndex int
	for index, entry := range frozen.ChangedPathManifest {
		if entry.Path == "big.txt" {
			oldIndex = index
		}
	}
	payload, err := inspector.Inspect(context.Background(), "patch", oldIndex, "")
	if err != nil {
		t.Fatalf("Inspect(patch, old) error = %v", err)
	}
	if !strings.Contains(string(payload), "deleted file mode") {
		t.Fatalf("Inspect(patch, old) = %q, want the ordinary --no-renames deleted-file patch once pairing degraded", payload)
	}
}

// moveDominatedSnapshot builds a staged candidate that mostly relocates
// notes of 100 lines each and authors exactly one new line inside one of the
// moved files. It is the fixture for issue #6331's assess/START sizing.
func moveDominatedSnapshot(t *testing.T, movedFiles int) (string, Snapshot) {
	t.Helper()
	requireSnapshotGit(t)
	repo := initSnapshotRepo(t)
	var content strings.Builder
	for i := 0; i < 100; i++ {
		fmt.Fprintf(&content, "line %d\n", i)
	}
	for i := 0; i < movedFiles; i++ {
		writeSnapshotFile(t, repo, fmt.Sprintf("notes/move-%02d.md", i), content.String())
	}
	gitSnapshot(t, repo, "add", "--", "notes")
	gitSnapshot(t, repo, "commit", "-m", "add moving notes")
	if err := os.MkdirAll(filepath.Join(repo, "moved"), 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < movedFiles; i++ {
		gitSnapshot(t, repo, "mv", fmt.Sprintf("notes/move-%02d.md", i), fmt.Sprintf("moved/move-%02d.md", i))
	}
	writeSnapshotFile(t, repo, "moved/move-00.md", content.String()+"one authored line\n")
	gitSnapshot(t, repo, "add", "-A", "--")
	snapshot, err := (SnapshotBuilder{Repo: repo}).Build(context.Background(), Target{Kind: TargetCurrentChanges, Projection: ProjectionStaged, IntendedUntracked: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	return repo, snapshot
}

// TestAssessSnapshotRiskIsRenameAwareForAMoveDominatedCandidate is issue
// #6331. AssessSnapshotRisk is the sizing assess and START share, but it
// charged DiffStats' --no-renames numstat directly: every relocated file was
// billed as a full delete plus a full insert, so a candidate that authored
// one line inside 24 moved files was billed 4801 lines (24x) and refused
// against the review budget. It must size the frozen boundary the same
// rename-aware way ChangedLines already does.
func TestAssessSnapshotRiskIsRenameAwareForAMoveDominatedCandidate(t *testing.T) {
	repo, snapshot := moveDominatedSnapshot(t, 24)
	builder := SnapshotBuilder{Repo: repo}

	assessment, err := builder.AssessSnapshotRisk(context.Background(), snapshot)
	if err != nil {
		t.Fatalf("AssessSnapshotRisk() error = %v", err)
	}
	if assessment.ChangedLines != 1 {
		t.Fatalf("AssessSnapshotRisk() changed lines = %d, want 1: only the one authored line may be charged, not 24 moved files of 100 lines as delete-plus-insert (4801)", assessment.ChangedLines)
	}
	lines, err := builder.ChangedLines(context.Background(), snapshot)
	if err != nil {
		t.Fatalf("ChangedLines() error = %v", err)
	}
	if lines != assessment.ChangedLines {
		t.Fatalf("ChangedLines() = %d but AssessSnapshotRisk() changed lines = %d for the same frozen boundary", lines, assessment.ChangedLines)
	}
}

// TestAssessSnapshotRiskRefusesToGuessWhenRenameSizingFails: START freezes the
// assessed size for the whole review, so a failed rename-aware diff is
// reported like any other failed read of the frozen trees instead of freezing
// a fallback total a later assessment of the same trees would contradict.
func TestAssessSnapshotRiskRefusesToGuessWhenRenameSizingFails(t *testing.T) {
	repo, snapshot := pureMoveSnapshotForAgreement(t)
	failRenameLookup(t)

	assessment, err := (SnapshotBuilder{Repo: repo}).AssessSnapshotRisk(context.Background(), snapshot)
	if err == nil || !strings.Contains(err.Error(), "not-a-real-git-subcommand-for-testing") {
		t.Fatalf("AssessSnapshotRisk() = %#v, %v; want the failed git lookup", assessment, err)
	}
}

// TestAssessSnapshotRiskStillChargesAuthoredNonRenameChanges preserves the
// sizing every candidate without a rename already got on this path.
func TestAssessSnapshotRiskStillChargesAuthoredNonRenameChanges(t *testing.T) {
	requireSnapshotGit(t)
	repo := initSnapshotRepo(t)
	writeSnapshotFile(t, repo, "notes/edited.md", "line 0\nline 1\nline 2\n")
	gitSnapshot(t, repo, "add", "--", "notes/edited.md")
	gitSnapshot(t, repo, "commit", "-m", "add notes")
	writeSnapshotFile(t, repo, "notes/edited.md", "line 1\nline 2\nline 3\nline 4\n")
	gitSnapshot(t, repo, "add", "-A", "--")

	snapshot, err := (SnapshotBuilder{Repo: repo}).Build(context.Background(), Target{Kind: TargetCurrentChanges, Projection: ProjectionStaged, IntendedUntracked: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	assessment, err := (SnapshotBuilder{Repo: repo}).AssessSnapshotRisk(context.Background(), snapshot)
	if err != nil {
		t.Fatalf("AssessSnapshotRisk() error = %v", err)
	}
	if assessment.ChangedLines != 3 {
		t.Fatalf("AssessSnapshotRisk() changed lines = %d, want 3 (one deleted line plus two added lines)", assessment.ChangedLines)
	}
}

// persistedRenameGenesis freezes a review/start transaction for a pure file
// move whose recorded original changed lines are originalLines, and returns
// the repository, its snapshot, and the tier the classifier derives for it.
func persistedRenameGenesis(t *testing.T, lineage string, originalLines int) (string, Snapshot, RiskLevel, *Transaction) {
	t.Helper()
	repo, snapshot := pureMoveSnapshotForAgreement(t)
	risk, renameAware, err := (SnapshotBuilder{Repo: repo}).ClassifySnapshotRisk(context.Background(), snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if renameAware != 0 {
		t.Fatalf("precondition: rename-aware total = %d, want 0 for a pure move", renameAware)
	}
	tx, err := NewTransaction(Start{
		LineageID: lineage, Mode: ModeOrdinaryBounded, Generation: 1, Snapshot: snapshot,
		PolicyHash: hash("d"), RiskLevel: risk, SelectedLenses: []string{LensReliability}, OriginalChangedLines: &originalLines,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.StartReview(); err != nil {
		t.Fatal(err)
	}
	return repo, snapshot, risk, tx
}

// TestStoreKeepsLoadingGenesisSizedByTheLegacyRawTotal is the persisted-data
// side of #6331. Before #6331 a review/start froze the raw CountChangedLines
// total (200 for a 100-line pure move); the rename-aware total for the same
// tree boundary is 0. A chain persisted by that code must keep loading, the
// rename-aware total must load too, and any other count is still forged.
func TestStoreKeepsLoadingGenesisSizedByTheLegacyRawTotal(t *testing.T) {
	for _, tt := range []struct {
		name     string
		lines    int
		wantLoad bool
	}{
		{name: "legacy raw total", lines: 200, wantLoad: true},
		{name: "rename-aware total", lines: 0, wantLoad: true},
		{name: "forged total", lines: 100, wantLoad: false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repo, _, _, tx := persistedRenameGenesis(t, "legacy-rename-genesis", tt.lines)
			store, err := AuthoritativeStore(context.Background(), repo, tx.LineageID)
			if err != nil {
				t.Fatal(err)
			}
			writeStoreEvent(t, store, Record{Operation: "review/start", Transaction: *tx})
			_, err = store.LoadChain()
			if tt.wantLoad && err != nil {
				t.Fatalf("LoadChain() error = %v, want the persisted genesis (original changed lines %d) to load", err, tt.lines)
			}
			if !tt.wantLoad && (err == nil || !strings.Contains(err.Error(), "original risk inputs do not match repository tree evidence")) {
				t.Fatalf("LoadChain() error = %v, want original risk inputs mismatch", err)
			}
		})
	}
}

// failRenameLookup makes only the rename-aware (-M) diff fail. The returned
// function restores the lookup.
func failRenameLookup(t *testing.T) func() {
	t.Helper()
	original := gitCommandContext
	restore := func() { gitCommandContext = original }
	t.Cleanup(restore)
	gitCommandContext = func(ctx context.Context, name string, args ...string) *exec.Cmd {
		if slices.Contains(args, "-M") {
			return exec.CommandContext(ctx, "git", "not-a-real-git-subcommand-for-testing")
		}
		return original(ctx, name, args...)
	}
	return restore
}

// TestStoreReportsAFailedRenameLookupInsteadOfForgedEvidence: a lookup that
// fails while loading proves nothing about the recorded count, so the chain is
// neither accepted unverified nor called a mismatch, and it loads again as
// soon as the lookup works.
func TestStoreReportsAFailedRenameLookupInsteadOfForgedEvidence(t *testing.T) {
	repo, _, _, tx := persistedRenameGenesis(t, "rename-lookup-failure", 0)
	store, err := AuthoritativeStore(context.Background(), repo, tx.LineageID)
	if err != nil {
		t.Fatal(err)
	}
	writeStoreEvent(t, store, Record{Operation: "review/start", Transaction: *tx})

	restore := failRenameLookup(t)
	_, err = store.LoadChain()
	if err == nil || strings.Contains(err.Error(), "do not match") || !strings.Contains(err.Error(), "not-a-real-git-subcommand-for-testing") {
		t.Fatalf("LoadChain() error = %v, want the failed git lookup instead of a mismatch", err)
	}
	restore()
	if _, err := store.LoadChain(); err != nil {
		t.Fatalf("LoadChain() after the lookup recovered: %v", err)
	}
}

// TestCompactStartEvidenceAcceptsTheLegacyRawTotal pins the compact-store
// equality site to the same two accepted derivations.
func TestCompactStartEvidenceAcceptsTheLegacyRawTotal(t *testing.T) {
	repo, snapshot, risk, _ := persistedRenameGenesis(t, "compact-rename-genesis", 0)
	for _, tt := range []struct {
		name    string
		lines   int
		wantErr bool
	}{
		{name: "legacy raw total", lines: 200},
		{name: "rename-aware total", lines: 0},
		{name: "forged total", lines: 100, wantErr: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			state := CompactState{InitialSnapshot: snapshot, RiskLevel: risk, OriginalChangedLines: tt.lines}
			err := validateCompactRepositoryEvidence(context.Background(), repo, nil, state, "review/start")
			if tt.wantErr != (err != nil) {
				t.Fatalf("validateCompactRepositoryEvidence(original changed lines %d) error = %v, want error %v", tt.lines, err, tt.wantErr)
			}
		})
	}
}

// TestAssessSnapshotRiskSkipsRenamePairingWithoutADeletedAndAddedPair proves
// the rename-pairing git invocation only runs when a rename is possible: a
// candidate without one pure deletion and one pure addition never pays for it.
func TestAssessSnapshotRiskSkipsRenamePairingWithoutADeletedAndAddedPair(t *testing.T) {
	requireSnapshotGit(t)
	repo := initSnapshotRepo(t)
	writeSnapshotFile(t, repo, "notes/edited.md", "line 0\nline 1\n")
	gitSnapshot(t, repo, "add", "--", "notes/edited.md")
	gitSnapshot(t, repo, "commit", "-m", "add notes")
	writeSnapshotFile(t, repo, "notes/edited.md", "line 1\nline 2\n")
	writeSnapshotFile(t, repo, "notes/added.md", "new\n")
	gitSnapshot(t, repo, "add", "-A", "--")
	snapshot, err := (SnapshotBuilder{Repo: repo}).Build(context.Background(), Target{Kind: TargetCurrentChanges, Projection: ProjectionStaged, IntendedUntracked: []string{}})
	if err != nil {
		t.Fatal(err)
	}

	original := gitCommandContext
	t.Cleanup(func() { gitCommandContext = original })
	pairings := 0
	gitCommandContext = func(ctx context.Context, name string, args ...string) *exec.Cmd {
		if slices.Contains(args, "-M") {
			pairings++
		}
		return original(ctx, name, args...)
	}

	assessment, err := (SnapshotBuilder{Repo: repo}).AssessSnapshotRisk(context.Background(), snapshot)
	if err != nil {
		t.Fatalf("AssessSnapshotRisk() error = %v", err)
	}
	if assessment.ChangedLines != 3 {
		t.Fatalf("AssessSnapshotRisk() changed lines = %d, want 3", assessment.ChangedLines)
	}
	if pairings != 0 {
		t.Fatalf("rename-pairing git invocations = %d, want 0 without a deleted+added pair", pairings)
	}
}

func TestConfigurationReviewPathRecognizesDotEnvVariants(t *testing.T) {
	tests := []struct {
		path string
		want bool
	}{
		{path: ".env", want: true},
		{path: "config/.env.production", want: true},
		{path: "config/env.example", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			if got := isConfigurationReviewPath(tt.path); got != tt.want {
				t.Fatalf("isConfigurationReviewPath(%q) = %t, want %t", tt.path, got, tt.want)
			}
		})
	}
}

func TestDeriveSemanticRiskSignalsRecognizesEligibleServiceTokenPaths(t *testing.T) {
	tests := []struct {
		name  string
		stats []DiffStat
		want  []RiskSignal
	}{
		{name: "underscore Go source", stats: []DiffStat{{Path: "internal/identity/service_token.go", Additions: 1}}, want: []RiskSignal{SignalAuth}},
		{name: "hyphen TypeScript source", stats: []DiffStat{{Path: "internal/identity/service-token.ts", Additions: 1}}, want: []RiskSignal{SignalAuth}},
		{name: "configuration path", stats: []DiffStat{{Path: "config/service-token.yaml", Additions: 1}}, want: []RiskSignal{SignalAuth}},
		{name: "deletion-only source", stats: []DiffStat{{Path: "internal/identity/service-token.ts", Deletions: 1}}, want: []RiskSignal{SignalAuth}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := deriveSemanticRiskSignals(tt.stats); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("deriveSemanticRiskSignals() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestDeriveSemanticRiskSignalsRejectsIneligibleAndAmbiguousPaths(t *testing.T) {
	tests := []struct {
		name string
		stat DiffStat
	}{
		{name: "joined token", stat: DiffStat{Path: "internal/identity/servicetoken.go", Additions: 1}},
		{name: "cross segment token", stat: DiffStat{Path: "internal/service/token.go", Additions: 1}},
		{name: "zero change", stat: DiffStat{Path: "internal/identity/service-token.ts"}},
		{name: "binary", stat: DiffStat{Path: "internal/identity/service-token.ts", Additions: 1, Binary: true}},
		{name: "mode only", stat: DiffStat{Path: "internal/identity/service-token.ts", Additions: 1, ModeOnly: true}},
		{name: "generated golden", stat: DiffStat{Path: "testdata/golden/service-token.golden", Additions: 1, Generated: true}},
		{name: "fixture", stat: DiffStat{Path: "fixtures/service-token.ts", Additions: 1}},
		{name: "testdata", stat: DiffStat{Path: "testdata/service-token.ts", Additions: 1}},
		{name: "requirements prose", stat: DiffStat{Path: "service-token-requirements.txt", Additions: 1}},
		{name: "CMake prose", stat: DiffStat{Path: "service-token-CMakeLists.txt", Additions: 1}},
		{name: "executable MDX", stat: DiffStat{Path: "service-token.mdx", Additions: 1}},
		{name: "README shell", stat: DiffStat{Path: "README-service-token.sh", Additions: 1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := deriveSemanticRiskSignals([]DiffStat{tt.stat}); len(got) != 0 {
				t.Fatalf("deriveSemanticRiskSignals() = %v, want no signals", got)
			}
		})
	}
}

func TestClassifySnapshotRiskDerivesAuthAfterCountingCanonicalStats(t *testing.T) {
	repo := initSnapshotRepo(t)
	writeSnapshotFile(t, repo, "neutral/service-token.ts", "export const token = 'candidate'\n")
	snapshot, err := (SnapshotBuilder{Repo: repo}).Build(context.Background(), Target{Kind: TargetCurrentChanges, IntendedUntracked: []string{"neutral/service-token.ts"}})
	if err != nil {
		t.Fatal(err)
	}
	risk, lines, err := (SnapshotBuilder{Repo: repo}).ClassifySnapshotRisk(context.Background(), snapshot)
	if err != nil || risk != RiskHigh || lines >= LargeChangeLines {
		t.Fatalf("ClassifySnapshotRisk() = %q, %d, %v; want high below %d lines", risk, lines, err, LargeChangeLines)
	}
}

func TestAssessSnapshotRiskDerivesProvableShellAndExecutableModeReasons(t *testing.T) {
	tests := []struct {
		name  string
		setup func(t *testing.T, repo string) Target
		want  RiskReason
		lines int
	}{
		{
			name: "eligible shell source",
			setup: func(t *testing.T, repo string) Target {
				writeSnapshotFile(t, repo, "tools/run.sh", "printf '%s\\n' safe\n")
				return Target{Kind: TargetCurrentChanges, IntendedUntracked: []string{"tools/run.sh"}}
			},
			want:  RiskReason{Code: RiskReasonShellSource, Signal: SignalShellProcess, Path: "tools/run.sh"},
			lines: 1,
		},
		{
			name: "GitHub workflow YAML",
			setup: func(t *testing.T, repo string) Target {
				writeSnapshotFile(t, repo, ".github/workflows/ci.yml", "jobs: {}\n")
				return Target{Kind: TargetCurrentChanges, IntendedUntracked: []string{".github/workflows/ci.yml"}}
			},
			want:  RiskReason{Code: RiskReasonShellSource, Signal: SignalShellProcess, Path: ".github/workflows/ci.yml"},
			lines: 1,
		},
		{
			name: "GitHub workflow YAML long extension",
			setup: func(t *testing.T, repo string) Target {
				writeSnapshotFile(t, repo, ".github/workflows/ci.yaml", "jobs: {}\n")
				return Target{Kind: TargetCurrentChanges, IntendedUntracked: []string{".github/workflows/ci.yaml"}}
			},
			want:  RiskReason{Code: RiskReasonShellSource, Signal: SignalShellProcess, Path: ".github/workflows/ci.yaml"},
			lines: 1,
		},
		{
			name: "executable mode change",
			setup: func(t *testing.T, repo string) Target {
				gitSnapshot(t, repo, "config", "core.filemode", "true")
				if err := os.Chmod(filepath.Join(repo, "tracked.txt"), 0o755); err != nil {
					t.Fatal(err)
				}
				return Target{Kind: TargetCurrentChanges, IntendedUntracked: []string{}}
			},
			want: RiskReason{
				Code: RiskReasonExecutableMode, Signal: SignalPermissions, Path: "tracked.txt",
				OldMode: "100644", NewMode: "100755",
			},
			lines: 0,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if runtime.GOOS == "windows" && tt.name == "executable mode change" {
				t.Skip("Git worktree executable-bit transitions are POSIX-only")
			}
			repo := initSnapshotRepo(t)
			snapshot, err := (SnapshotBuilder{Repo: repo}).Build(context.Background(), tt.setup(t, repo))
			if err != nil {
				t.Fatal(err)
			}
			assessment, err := (SnapshotBuilder{Repo: repo}).AssessSnapshotRisk(context.Background(), snapshot)
			if err != nil {
				t.Fatal(err)
			}
			if assessment.Level != RiskHigh || assessment.ChangedLines != tt.lines || !reflect.DeepEqual(assessment.Reasons, []RiskReason{tt.want}) {
				t.Fatalf("AssessSnapshotRisk() = %#v, want high/%d/%#v", assessment, tt.lines, []RiskReason{tt.want})
			}
		})
	}
}

func TestProvableRiskReasonsRejectNearMissesAndFilenameGuesses(t *testing.T) {
	nearMisses := []DiffStat{
		{Path: "docs/run.sh", Additions: 1, OldMode: "000000", NewMode: "100644"},
		{Path: "docs/workflow.yml", Additions: 1, OldMode: "000000", NewMode: "100644"},
		{Path: "config/app.yaml", Additions: 1, OldMode: "000000", NewMode: "100644"},
		{Path: "README-run.sh", Additions: 1, OldMode: "000000", NewMode: "100644"},
		{Path: "fixtures/run.sh", Additions: 1, OldMode: "000000", NewMode: "100644"},
		{Path: "tools/run.sh.txt", Additions: 1, OldMode: "000000", NewMode: "100644"},
		{Path: "tools/already-executable.txt", Additions: 1, OldMode: "100755", NewMode: "100755"},
		{Path: "internal/data-exposure.go", Additions: 1, OldMode: "000000", NewMode: "100644"},
		{Path: "internal/data-loss.go", Additions: 1, OldMode: "000000", NewMode: "100644"},
	}
	for _, stat := range nearMisses {
		t.Run(stat.Path, func(t *testing.T) {
			for _, reason := range deriveSnapshotRiskReasons([]DiffStat{stat}, nil) {
				if reason.Signal == SignalShellProcess || reason.Signal == SignalPermissions || reason.Signal == SignalDataExposure || reason.Signal == SignalDataLoss {
					t.Fatalf("deriveSnapshotRiskReasons(%#v) guessed unsafe reason %#v", stat, reason)
				}
			}
		})
	}
}

func TestClassifySnapshotRiskRejectsMalformedStatsBeforeSemanticDerivation(t *testing.T) {
	if _, err := CountChangedLines([]DiffStat{{Path: "neutral/../service-token.ts", Additions: 1}}); err == nil {
		t.Fatal("CountChangedLines() accepted noncanonical path")
	}
}

// candidateFile is one authored path in an evidence-driven tier fixture.
type candidateFile struct {
	path    string
	content string
}

// assessUntrackedCandidate freezes the given authored files as one immutable
// untracked candidate and returns the tier decision derived from it.
func assessUntrackedCandidate(t *testing.T, files ...candidateFile) RiskAssessment {
	t.Helper()
	requireSnapshotGit(t)
	repo := initSnapshotRepo(t)
	untracked := make([]string, 0, len(files))
	for _, file := range files {
		writeSnapshotFile(t, repo, file.path, file.content)
		untracked = append(untracked, file.path)
	}
	sort.Strings(untracked)
	snapshot, err := (SnapshotBuilder{Repo: repo}).Build(context.Background(), Target{Kind: TargetCurrentChanges, IntendedUntracked: untracked})
	if err != nil {
		t.Fatal(err)
	}
	assessment, err := (SnapshotBuilder{Repo: repo}).AssessSnapshotRisk(context.Background(), snapshot)
	if err != nil {
		t.Fatal(err)
	}
	return assessment
}

// TestVolumeAloneNeverSelectsATier proves the removed size rule: an ordinary
// mechanical change stays a single consolidated review at every magnitude,
// including far past the former 400-line escalation boundary.
func TestVolumeAloneNeverSelectsATier(t *testing.T) {
	t.Parallel()
	for _, lines := range []int{1, 399, 400, 401, 1_000, 5_000, 50_000} {
		t.Run(fmt.Sprintf("%d changed lines", lines), func(t *testing.T) {
			t.Parallel()
			input := RiskInput{Stats: []DiffStat{
				{Path: "internal/ui/view.go", Additions: lines / 2, Deletions: lines - lines/2},
				{Path: "internal/ui/render.go", Additions: lines},
			}}
			got, err := ClassifyRisk(input)
			if err != nil || got != RiskMedium {
				t.Fatalf("ClassifyRisk(%d lines) = %q, %v; want %q", lines, got, err, RiskMedium)
			}
			lenses, err := SelectReviewLenses(RiskAssessment{Level: got}, "risk")
			if err != nil || len(lenses) != 1 {
				t.Fatalf("SelectReviewLenses(%d lines) = %v, %v; want exactly one consolidated review", lines, lenses, err)
			}
		})
	}
}

// TestVolumeAloneNeverEscalatesPassiveDocumentation proves a docs-only candidate
// stays tier 0 with zero reviewers no matter how many lines it carries.
func TestVolumeAloneNeverEscalatesPassiveDocumentation(t *testing.T) {
	t.Parallel()
	for _, lines := range []int{1, 400, 401, 9_000} {
		t.Run(fmt.Sprintf("%d documentation lines", lines), func(t *testing.T) {
			t.Parallel()
			input := RiskInput{
				OnlyPassiveContentChanges: true,
				Stats:                     []DiffStat{{Path: "docs/guide.md", Additions: lines, NewMode: "100644"}},
			}
			got, err := ClassifyRisk(input)
			if err != nil || got != RiskLow {
				t.Fatalf("ClassifyRisk(%d documentation lines) = %q, %v; want %q", lines, got, err, RiskLow)
			}
			lenses, err := SelectReviewLenses(RiskAssessment{Level: got}, "risk")
			if err != nil || len(lenses) != 0 {
				t.Fatalf("SelectReviewLenses(low) = %v, %v; want zero reviewers", lenses, err)
			}
		})
	}
}

// TestTierTwoRequiresGenuineEvidence proves focused 4R is only reachable through
// named evidence, never through breadth.
func TestTierTwoRequiresGenuineEvidence(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		input RiskInput
	}{
		{name: "one authorization line", input: RiskInput{Stats: []DiffStat{{Path: "internal/auth/token.go", Additions: 1}}}},
		{name: "large review authority change", input: RiskInput{Stats: []DiffStat{{Path: "internal/reviewtransaction/gate.go", Additions: LargeChangeLines}}}},
		{name: "auth signal", input: RiskInput{Signals: []RiskSignal{SignalAuth}}},
		{name: "security signal", input: RiskInput{Signals: []RiskSignal{SignalSecurity}}},
		{name: "payments signal", input: RiskInput{Signals: []RiskSignal{SignalPayments}}},
		{name: "data exposure signal", input: RiskInput{Signals: []RiskSignal{SignalDataExposure}}},
		{name: "data loss signal", input: RiskInput{Signals: []RiskSignal{SignalDataLoss}}},
		{name: "permissions signal", input: RiskInput{Signals: []RiskSignal{SignalPermissions}}},
		{name: "shell process signal", input: RiskInput{Signals: []RiskSignal{SignalShellProcess}}},
		{name: "update signal", input: RiskInput{Signals: []RiskSignal{SignalUpdate}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := ClassifyRisk(tt.input)
			if err != nil || got != RiskHigh {
				t.Fatalf("ClassifyRisk() = %q, %v; want %q", got, err, RiskHigh)
			}
			lenses, err := SelectReviewLenses(RiskAssessment{Level: got}, "risk")
			if err != nil || len(lenses) != 4 {
				t.Fatalf("SelectReviewLenses(high) = %v, %v; want focused 4R", lenses, err)
			}
		})
	}
}

// TestTierIsClassifiedByContentNotExtension proves the frozen bytes decide:
// inert build and dependency text stays passive, while an interpreter directive
// or a spawn construct inside the same extension escalates.
func TestTierIsClassifiedByContentNotExtension(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		files []candidateFile
		want  RiskLevel
	}{
		{
			name:  "passive documentation",
			files: []candidateFile{{path: "docs/guide.md", content: strings.Repeat("Ordinary prose line.\n", 900)}},
			want:  RiskLow,
		},
		{
			name:  "static MDX chapter",
			files: []candidateFile{{path: "book/chapter.mdx", content: strings.Repeat("Static prose line.\n", 900)}},
			want:  RiskLow,
		},
		{
			name:  "executable MDX chapter",
			files: []candidateFile{{path: "book/chapter.mdx", content: "import Widget from './widget'\n\nProse.\n"}},
			want:  RiskMedium,
		},
		{
			name:  "executable Markdown",
			files: []candidateFile{{path: "docs/guide.md", content: "#!/usr/bin/env bash\necho hello\n"}},
			want:  RiskMedium,
		},
		{
			name:  "inert dependency manifest",
			files: []candidateFile{{path: "requirements.txt", content: "requests==2.31.0\nrich==13.7.0\n"}},
			want:  RiskMedium,
		},
		{
			name:  "inert CMake list",
			files: []candidateFile{{path: "CMakeLists.txt", content: "project(demo)\nadd_library(demo demo.c)\n"}},
			want:  RiskMedium,
		},
		{
			name:  "dependency manifest mentioning a spawn only in a comment",
			files: []candidateFile{{path: "requirements.txt", content: "# installed via subprocess.run(pip)\nrequests==2.31.0\n"}},
			want:  RiskMedium,
		},
		{
			name:  "CMake list proving a spawn construct",
			files: []candidateFile{{path: "CMakeLists.txt", content: "project(demo)\nexecute_process(COMMAND git rev-parse HEAD)\n"}},
			want:  RiskHigh,
		},
		{
			name:  "README shell script proving a spawn construct",
			files: []candidateFile{{path: "README-install.sh", content: "#!/bin/sh\nexec \"$@\"\n"}},
			want:  RiskHigh,
		},
		{
			name:  "database Exec method is not a spawn construct",
			files: []candidateFile{{path: "internal/storage/repository.go", content: "package storage\n\nimport \"database/sql\"\n\nfunc insert(db *sql.DB, text string) error {\n\t_, err := db.Exec(\"INSERT INTO verses(text) VALUES (?)\", text)\n\treturn err\n}\n"}},
			want:  RiskMedium,
		},
		{
			name:  "RegExp exec method is not a spawn construct",
			files: []candidateFile{{path: "src/parse.js", content: "const match = /^(\\d+)/.exec(input);\n"}},
			want:  RiskMedium,
		},
		{
			name:  "Go source proving a spawn construct",
			files: []candidateFile{{path: "internal/tools/run.go", content: "package tools\n\nimport \"os/exec\"\n\nfunc run() error { return exec.Command(\"git\", \"status\").Run() }\n"}},
			want:  RiskHigh,
		},
		{
			name:  "Node source proving a spawn construct",
			files: []candidateFile{{path: "src/run.js", content: "const { execFile } = require(\"child_process\");\n"}},
			want:  RiskHigh,
		},
		{
			name:  "Java source proving a spawn construct",
			files: []candidateFile{{path: "src/Run.java", content: "class Run { void go() throws Exception { Runtime.getRuntime().exec(\"ls\"); } }\n"}},
			want:  RiskHigh,
		},
		{
			name:  "Python source proving a spawn construct",
			files: []candidateFile{{path: "tools/run.py", content: "import os\nos.system(\"ls\")\n"}},
			want:  RiskHigh,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assessment := assessUntrackedCandidate(t, tt.files...)
			if assessment.Level != tt.want {
				t.Fatalf("AssessSnapshotRisk() = %q with reasons %#v, want %q", assessment.Level, assessment.Reasons, tt.want)
			}
		})
	}
}

// TestPassiveDocumentContentFailsClosedUpward proves undecodable or ambiguous
// bytes never buy a lower tier.
func TestPassiveDocumentContentFailsClosedUpward(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		path    string
		content string
		want    bool
	}{
		{name: "ordinary prose", path: "docs/guide.md", content: "# Title\n\nProse.\n", want: true},
		{name: "static MDX", path: "book/chapter.mdx", content: "# Title\n\nProse.\n", want: true},
		{name: "executable MDX", path: "book/chapter.mdx", content: "export const value = 1\n"},
		{name: "interpreter directive", path: "docs/guide.md", content: "#!/bin/sh\necho hi\n"},
		{name: "embedded NUL byte", path: "docs/guide.md", content: "prose\x00more\n"},
		{name: "invalid UTF-8", path: "docs/guide.md", content: "prose \xff\xfe\n"},
		{name: "binary image bytes", path: "assets/logo.png", content: "\x89PNG\r\n\x1a\n\x00\x00", want: true},
		{name: "image wearing a shebang", path: "assets/logo.png", content: "#!/bin/sh\necho hi\n"},
		{name: "text wearing an image extension", path: "assets/logo.png", content: "prose\n"},
		{name: "archive wearing an image extension", path: "assets/logo.jpg", content: "PK\x03\x04payload"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := isPassiveDocumentContent(tt.path, []byte(tt.content)); got != tt.want {
				t.Fatalf("isPassiveDocumentContent(%q) = %t, want %t", tt.path, got, tt.want)
			}
		})
	}
}

// TestPassiveContentReadbackStaysBounded proves tier-0 classification cannot be
// turned into an unbounded repository read: an oversized passive candidate fails
// closed into the consolidated review instead of being proven passive.
func TestPassiveContentReadbackStaysBounded(t *testing.T) {
	requireSnapshotGit(t)
	original := processBoundaryScanByteLimit
	processBoundaryScanByteLimit = 16
	t.Cleanup(func() { processBoundaryScanByteLimit = original })
	assessment := assessUntrackedCandidate(t, candidateFile{path: "docs/guide.md", content: strings.Repeat("Ordinary prose line.\n", 100)})
	if assessment.Level == RiskLow {
		t.Fatalf("oversized passive candidate = %#v, want an escalated tier", assessment)
	}
}

func TestPassiveContentReadbackReservesCatFileBatchFraming(t *testing.T) {
	requireSnapshotGit(t)
	content := "Ordinary prose.\n"
	original := processBoundaryScanByteLimit
	processBoundaryScanByteLimit = int64(len(content) + 1)
	t.Cleanup(func() { processBoundaryScanByteLimit = original })

	assessment := assessUntrackedCandidate(t, candidateFile{path: "docs/guide.md", content: content})
	if assessment.Level == RiskLow {
		t.Fatalf("candidate with %d content bytes under a %d-byte cap = %#v, want an escalated tier because cat-file framing exceeds the cap", len(content), processBoundaryScanByteLimit, assessment)
	}
}

// TestTierTwoAlwaysNamesItsEvidence proves every escalation carries a reason a
// human can read, because the consent prompt has to explain the cost.
func TestTierTwoAlwaysNamesItsEvidence(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		files []candidateFile
	}{
		{name: "authorization source", files: []candidateFile{{path: "internal/auth/token.go", content: "package auth\n"}}},
		{name: "shell source", files: []candidateFile{{path: "tools/run.sh", content: "printf 'safe\\n'\n"}}},
		{name: "process boundary", files: []candidateFile{{path: "tools/runner.py", content: "import subprocess\nsubprocess.run(argv)\n"}}},
		{name: "service token source", files: []candidateFile{{path: "internal/identity/service_token.go", content: "package identity\n"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assessment := assessUntrackedCandidate(t, tt.files...)
			if assessment.Level != RiskHigh {
				t.Fatalf("AssessSnapshotRisk() = %q, want %q", assessment.Level, RiskHigh)
			}
			named := false
			for _, reason := range assessment.Reasons {
				named = named || (reason.Signal != "" && reason.Path != "" && reason.Code != "")
			}
			if !named {
				t.Fatalf("Reasons = %#v, want at least one reason naming the triggering evidence", assessment.Reasons)
			}
		})
	}
}

func TestCorrectionBudgetBoundaries(t *testing.T) {
	tests := []struct {
		original int
		want     int
	}{
		{original: 0, want: 0}, {original: 1, want: 1}, {original: 2, want: 1},
		{original: 196, want: 98}, {original: 399, want: 200}, {original: 400, want: 200},
		{original: 401, want: 200}, {original: 867, want: 200}, {original: math.MaxInt, want: 200},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("%d original lines", tt.original), func(t *testing.T) {
			got, err := CorrectionBudget(tt.original)
			if err != nil || got != tt.want {
				t.Fatalf("CorrectionBudget(%d) = %d, %v; want %d", tt.original, got, err, tt.want)
			}
		})
	}
	if _, err := CorrectionBudget(-1); err == nil {
		t.Fatal("CorrectionBudget() accepted negative original lines")
	}
}
