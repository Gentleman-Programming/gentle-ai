package reviewtransaction

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gentleman-programming/gentle-ai/v5/internal/pathidentity"
)

type TargetKind string

type Projection string

const (
	TargetCurrentChanges       TargetKind = "current-changes"
	TargetBaseDiff             TargetKind = "base-diff"
	TargetBaseWorkspaceOverlay TargetKind = "base-workspace-overlay"
	TargetExactRevision        TargetKind = "commit-range"
	TargetFixDiff              TargetKind = "fix-diff"

	ProjectionWorkspace Projection = "workspace"
	ProjectionStaged    Projection = "staged"

	// GeneratedPathInterpretationSummaryV1 identifies the current generated-path
	// policy. An empty value is the historical representation: the frozen
	// inspector must not summarize any path for an authority that predates this
	// field.
	GeneratedPathInterpretationSummaryV1 = "generated-summary/v1"
)

type Target struct {
	Kind              TargetKind `json:"kind"`
	Projection        Projection `json:"projection,omitempty"`
	BaseRef           string     `json:"base_ref,omitempty"`
	Revision          string     `json:"revision,omitempty"`
	IntendedUntracked []string   `json:"intended_untracked"`
	LedgerIDs         []string   `json:"ledger_ids,omitempty"`
}

// CanonicalTarget projects a requested selector onto the executable target
// vocabulary before any snapshot identity is derived. A base diff is always a
// committed-only comparison, so its staged spelling cannot name distinct
// authority.
func CanonicalTarget(target Target) Target {
	if target.Kind == TargetBaseDiff && target.Projection == ProjectionStaged {
		target.Projection = ProjectionWorkspace
	}
	return target
}

type Snapshot struct {
	Kind       TargetKind `json:"kind"`
	Projection Projection `json:"projection,omitempty"`
	UnbornHead bool       `json:"unborn_head,omitempty"`
	// GeneratedPathInterpretation is deliberately outside Snapshot.Identity:
	// the identity names candidate content, while this field freezes how a
	// reviewer may represent that content. Empty is the legacy no-summary
	// interpretation; fresh snapshots carry the current version explicitly.
	GeneratedPathInterpretation string   `json:"generated_path_interpretation,omitempty"`
	BaseTree                    string   `json:"base_tree"`
	CandidateTree               string   `json:"candidate_tree"`
	PathsDigest                 string   `json:"paths_digest"`
	IntendedUntracked           []string `json:"intended_untracked"`
	IntendedUntrackedProof      string   `json:"intended_untracked_proof"`
	LedgerIDs                   []string `json:"ledger_ids,omitempty"`
	Paths                       []string `json:"paths"`
	Identity                    string   `json:"identity"`
}

// UnmarshalJSON validates the closed interpretation discriminator at the
// authority boundary. Keeping this check on Snapshot makes a persisted unknown
// version fail closed even when a caller only loads authority and has not yet
// prepared reviewer context; the inner strict decoder also preserves the
// repository's usual unknown-field behavior.
func (snapshot *Snapshot) UnmarshalJSON(payload []byte) error {
	type snapshotJSON Snapshot
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	var decoded snapshotJSON
	if err := decoder.Decode(&decoded); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return errors.New("multiple JSON values in snapshot") // refusal:by-design world-action: a snapshot payload with trailing JSON values is corrupt stored authority no review command can make trustworthy
		}
		return err
	}
	if err := validateGeneratedPathInterpretation(decoded.GeneratedPathInterpretation); err != nil {
		return err
	}
	*snapshot = Snapshot(decoded)
	return nil
}

type SnapshotBuilder struct {
	Repo       string
	unbornHead bool
}

var (
	exactObjectPattern            = regexp.MustCompile(`^[0-9a-fA-F]{40}(?:[0-9a-fA-F]{24})?$`)
	errUnbornStagedCandidateEmpty = errors.New("unborn repository has no staged changes; stage the review candidate with git add")
)

func (builder SnapshotBuilder) Build(ctx context.Context, target Target) (Snapshot, error) {
	// Canonicalization makes a staged base diff committed-only. Validate the
	// incompatible staged-only untracked form before that projection is erased.
	if target.Kind == TargetBaseDiff && target.Projection == ProjectionStaged && len(target.IntendedUntracked) != 0 {
		return Snapshot{}, errors.New("staged projection does not accept intended-untracked paths")
	}
	return builder.build(ctx, CanonicalTarget(target), false)
}

// BuildStagedWorkspaceOverlayRecovery freezes the exact real index for the
// single recovery-only staged overlay transition. Ordinary START keeps using
// Build, so this representation cannot create fresh authority directly.
func (builder SnapshotBuilder) BuildStagedWorkspaceOverlayRecovery(ctx context.Context, target Target) (Snapshot, error) {
	if target.Kind != TargetBaseWorkspaceOverlay || target.Projection != ProjectionStaged ||
		target.IntendedUntracked == nil || len(target.IntendedUntracked) != 0 || len(target.LedgerIDs) != 0 {
		return Snapshot{}, errors.New("staged workspace-overlay recovery requires an explicit empty intended_untracked list and no ledger IDs")
	}
	return builder.build(ctx, target, true)
}

func (builder SnapshotBuilder) BuildStoredSnapshot(ctx context.Context, target Target) (Snapshot, error) {
	defer StartStatusPhase(ctx, StatusPhaseSnapshotConstruction)()
	if target.Kind == TargetBaseWorkspaceOverlay && target.Projection == ProjectionStaged {
		return builder.BuildStagedWorkspaceOverlayRecovery(ctx, target)
	}
	return builder.Build(ctx, target)
}

func (builder SnapshotBuilder) build(ctx context.Context, target Target, allowStagedIntended bool) (Snapshot, error) {
	repo, err := builder.repositoryRoot(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	builder.Repo = repo

	projection, err := canonicalProjection(target.Projection)
	if err != nil {
		return Snapshot{}, err
	}
	if projection == ProjectionStaged && target.Kind != TargetCurrentChanges && target.Kind != TargetBaseDiff && target.Kind != TargetFixDiff &&
		(target.Kind != TargetBaseWorkspaceOverlay || !allowStagedIntended) {
		return Snapshot{}, errors.New("staged projection is only supported for current-changes, base-diff, and fix-diff targets")
	}

	var baseTree, candidateTree, untrackedProof string
	intended := []string{}
	ledgerIDs, err := canonicalStrings(target.LedgerIDs, "ledger id")
	if err != nil {
		return Snapshot{}, err
	}

	switch target.Kind {
	case TargetCurrentChanges:
		if target.IntendedUntracked == nil {
			return Snapshot{}, errors.New("current-changes requires an explicit intended_untracked list")
		}
		intended, err = canonicalPaths(target.IntendedUntracked)
		if err != nil {
			return Snapshot{}, err
		}
		if projection == ProjectionStaged && len(intended) != 0 {
			return Snapshot{}, errors.New("staged projection does not accept intended-untracked paths")
		}
		baseTree, candidateTree, untrackedProof, err = builder.buildCurrentChanges(ctx, intended, allowStagedIntended, projection)
	case TargetBaseDiff:
		if strings.TrimSpace(target.BaseRef) == "" {
			return Snapshot{}, errors.New("base-diff requires base_ref")
		}
		if strings.Contains(target.BaseRef, "..") {
			return Snapshot{}, errors.New("base-diff base_ref must be one revision, not a range")
		}
		intended, err = canonicalPaths(target.IntendedUntracked)
		if err != nil {
			return Snapshot{}, err
		}
		if projection == ProjectionStaged && len(intended) != 0 {
			return Snapshot{}, errors.New("staged projection does not accept intended-untracked paths")
		}
		baseTree, err = builder.resolveTree(ctx, target.BaseRef)
		if err == nil && projection == ProjectionStaged {
			candidateTree, err = builder.resolveTree(ctx, "HEAD")
			if err == nil {
				untrackedProof, err = builder.untrackedProof(ctx, candidateTree, intended)
			}
		} else if err == nil {
			candidateTree, untrackedProof, err = builder.buildHeadWithIntended(ctx, intended)
		}
	case TargetBaseWorkspaceOverlay:
		if strings.TrimSpace(target.BaseRef) == "" || strings.Contains(target.BaseRef, "..") {
			return Snapshot{}, errors.New("base-workspace-overlay requires one base_ref revision")
		}
		if projection == ProjectionStaged && !allowStagedIntended || target.IntendedUntracked == nil {
			return Snapshot{}, errors.New("base-workspace-overlay requires workspace projection and explicit intended_untracked")
		}
		intended, err = canonicalPaths(target.IntendedUntracked)
		if err == nil {
			baseTree, err = builder.resolveTree(ctx, target.BaseRef)
		}
		if err == nil {
			_, candidateTree, untrackedProof, err = builder.buildCurrentChanges(ctx, intended, allowStagedIntended, projection)
		}
	case TargetExactRevision:
		baseTree, candidateTree, err = builder.resolveExactRevision(ctx, target.Revision)
		untrackedProof = hashCanonical("gentle-ai.intended-untracked/v1")
	case TargetFixDiff:
		if strings.TrimSpace(target.BaseRef) == "" || len(ledgerIDs) == 0 {
			return Snapshot{}, errors.New("fix-diff requires base_ref and ledger_ids")
		}
		if target.IntendedUntracked == nil {
			return Snapshot{}, errors.New("fix-diff requires an explicit intended_untracked list")
		}
		intended, err = canonicalPaths(target.IntendedUntracked)
		if err != nil {
			return Snapshot{}, err
		}
		if projection == ProjectionStaged && len(intended) != 0 {
			return Snapshot{}, errors.New("staged projection does not accept intended-untracked paths")
		}
		_, candidateTree, untrackedProof, err = builder.buildCurrentChanges(ctx, intended, false, projection)
		if err == nil {
			baseTree, err = builder.resolveTree(ctx, target.BaseRef)
		}
	default:
		return Snapshot{}, fmt.Errorf("unsupported target kind %q", target.Kind)
	}
	if err != nil {
		return Snapshot{}, err
	}

	// Defensive guard: no snapshot may ever have empty base or candidate tree.
	// This protects against any future code path or target kind that might
	// leave trees unresolved without an error. Agents and downstream code
	// must never see "base_tree: None" or "candidate_tree: None" after a
	// successful Build(). (issue start-candidate-context-failure)
	if strings.TrimSpace(baseTree) == "" {
		return Snapshot{}, fmt.Errorf("base tree empty after resolving target %s; review the repository state and rerun with a valid base_ref", target.Kind) // refusal:by-design world-action: repository base or candidate tree should never be empty after Build(); if encountered, the working tree or index is corrupted
	}
	if strings.TrimSpace(candidateTree) == "" {
		return Snapshot{}, fmt.Errorf("candidate tree empty after building target %s; the working tree or staged index may be corrupted", target.Kind) // refusal:by-design world-action: repository base or candidate tree should never be empty after Build(); if encountered, the working tree or index is corrupted
	}

	paths, err := builder.changedPaths(ctx, baseTree, candidateTree)
	if err != nil {
		return Snapshot{}, err
	}
	pathsDigest := digestPaths(paths)
	identity := snapshotIdentityForProjection(target.Kind, projection, baseTree, candidateTree, pathsDigest, untrackedProof, intended, ledgerIDs)
	return Snapshot{
		Kind: target.Kind, Projection: projection, BaseTree: baseTree, CandidateTree: candidateTree,
		UnbornHead: builder.unbornHead, GeneratedPathInterpretation: GeneratedPathInterpretationSummaryV1,
		PathsDigest: pathsDigest, IntendedUntracked: intended,
		IntendedUntrackedProof: untrackedProof, LedgerIDs: ledgerIDs,
		Paths: paths, Identity: identity,
	}, nil
}

func (builder SnapshotBuilder) buildHeadWithIntended(ctx context.Context, intended []string) (string, string, error) {
	tracked := 0
	if len(intended) > 0 {
		entries, err := listTreeEntries(ctx, builder.Repo, "HEAD")
		if err != nil {
			return "", "", err
		}
		for _, logicalPath := range intended {
			if _, present := entries[logicalPath]; present {
				tracked++
			}
		}
	}
	if tracked != 0 && tracked != len(intended) {
		return "", "", errors.New("intended-untracked paths must transition into HEAD all-or-none")
	}
	if tracked == 0 {
		if err := builder.rejectIgnoredIntended(ctx, intended); err != nil {
			return "", "", err
		}
	}

	gitDir, err := resolveGitDirectory(ctx, builder.Repo, "--git-dir")
	if err != nil {
		return "", "", err
	}
	temp, cleanup, err := createSnapshotIndex(gitDir)
	if err != nil {
		return "", "", err
	}
	tempIndex := temp.Name()
	defer cleanup()
	if err := temp.Close(); err != nil {
		return "", "", err
	}
	env := []string{"GIT_INDEX_FILE=" + tempIndex}
	if _, err := runGit(ctx, builder.Repo, env, nil, "read-tree", "HEAD"); err != nil {
		return "", "", err
	}
	if len(intended) > 0 && tracked == 0 {
		if err := addIntendedPathspecs(ctx, builder.Repo, env, intended); err != nil {
			return "", "", err
		}
	}
	output, err := runGit(ctx, builder.Repo, env, nil, "write-tree")
	if err != nil {
		return "", "", err
	}
	candidateTree := strings.TrimSpace(string(output))
	proof, err := builder.untrackedProof(ctx, candidateTree, intended)
	return candidateTree, proof, err
}

// createSnapshotIndex keeps ordinary inspection scratch outside the caller's
// Git directory. A private directory also contains Git's sibling index lock.
// Restricted hosts without usable process temporaries retain the repository
// fallback required by #2044 and #2132.
func createSnapshotIndex(gitDir string) (*os.File, func(), error) {
	base, baseErr := filepath.Abs(os.TempDir())
	if baseErr == nil && snapshotTempBaseSafe(base) {
		directory, err := os.MkdirTemp(base, ".gentle-ai-review-index-*")
		if err == nil {
			err = validatePrivateRARDirectory(directory)
			if err == nil {
				var file *os.File
				file, err = createPrivateRARTempFile(directory)
				if err == nil {
					return file, func() { _ = os.RemoveAll(directory) }, nil
				}
			}
			if removeErr := os.Remove(directory); removeErr != nil {
				return nil, nil, errors.Join(err, removeErr)
			}
		}
	}
	file, err := os.CreateTemp(gitDir, ".gentle-ai-review-index-*")
	if err != nil {
		return nil, nil, err
	}
	return file, func() { _ = os.Remove(file.Name()) }, nil
}

// ValidateEvidence binds snapshot metadata to repository object evidence.
func (builder SnapshotBuilder) ValidateEvidence(ctx context.Context, snapshot Snapshot) error {
	if err := validateGeneratedPathInterpretation(snapshot.GeneratedPathInterpretation); err != nil {
		return err
	}
	repo, err := builder.repositoryRoot(ctx)
	if err != nil {
		return err
	}
	builder.Repo = repo
	paths, err := builder.changedPaths(ctx, snapshot.BaseTree, snapshot.CandidateTree)
	if err != nil {
		return err
	}
	proof, err := builder.untrackedProof(ctx, snapshot.CandidateTree, snapshot.IntendedUntracked)
	if err != nil {
		return err
	}
	digest := digestPaths(paths)
	projection, err := canonicalProjection(snapshot.Projection)
	if err != nil {
		return err
	}
	identity := snapshotIdentityForProjection(snapshot.Kind, projection, snapshot.BaseTree, snapshot.CandidateTree, digest, proof, snapshot.IntendedUntracked, snapshot.LedgerIDs)
	if !equalStrings(paths, snapshot.Paths) || digest != snapshot.PathsDigest || proof != snapshot.IntendedUntrackedProof || identity != snapshot.Identity {
		return errors.New("snapshot paths, digests, or identity do not match Git tree evidence")
	}
	return nil
}

// BuildCorrectedCandidate composes correction-local bytes onto the original
// reviewed scope without rereading mutable workspace content.
func (builder SnapshotBuilder) BuildCorrectedCandidate(ctx context.Context, initial, correction Snapshot) (Snapshot, error) {
	if correction.Kind != TargetFixDiff || correction.Projection != initial.Projection ||
		correction.BaseTree != initial.CandidateTree || correction.CandidateTree == correction.BaseTree ||
		!equalStrings(correction.IntendedUntracked, initial.IntendedUntracked) {
		return Snapshot{}, errors.New("corrected candidate requires an exact fix over the reviewed snapshot") // refusal:by-design world-action: provider code must rebuild both snapshots from one stable repository candidate
	}
	if err := builder.ValidateEvidence(ctx, initial); err != nil {
		return Snapshot{}, err
	}
	if err := builder.ValidateEvidence(ctx, correction); err != nil {
		return Snapshot{}, err
	}
	root, err := builder.repositoryRoot(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	builder.Repo = root
	paths, err := builder.changedPaths(ctx, initial.BaseTree, correction.CandidateTree)
	if err != nil {
		return Snapshot{}, err
	}
	complete := initial
	complete.UnbornHead = correction.UnbornHead
	complete.CandidateTree = correction.CandidateTree
	complete.Paths, complete.PathsDigest = paths, digestPaths(paths)
	complete.IntendedUntrackedProof = correction.IntendedUntrackedProof
	complete.Identity = snapshotIdentityForProjection(complete.Kind, complete.Projection, complete.BaseTree, complete.CandidateTree,
		complete.PathsDigest, complete.IntendedUntrackedProof, complete.IntendedUntracked, complete.LedgerIDs)
	if err := builder.ValidateEvidence(ctx, complete); err != nil {
		return Snapshot{}, err
	}
	return complete, nil
}

// ValidateLiveSnapshot proves that a frozen snapshot still describes its exact live target.
func (builder SnapshotBuilder) ValidateLiveSnapshot(ctx context.Context, expected Snapshot) error {
	live, changed, err := builder.compareLiveSnapshot(ctx, expected)
	if err != nil {
		return err
	}
	if changed {
		return fmt.Errorf("live repository snapshot no longer matches frozen target: expected %s, got %s", expected.Identity, live.Identity)
	}
	return nil
}

// A failed validation or rebuild is never evidence of drift.
func (builder SnapshotBuilder) compareLiveSnapshot(ctx context.Context, expected Snapshot) (Snapshot, bool, error) {
	if err := builder.ValidateEvidence(ctx, expected); err != nil {
		return Snapshot{}, false, fmt.Errorf("validate frozen snapshot Git evidence: %w", err)
	}
	target := Target{
		Kind: expected.Kind, Projection: expected.Projection,
		IntendedUntracked: append([]string{}, expected.IntendedUntracked...),
		LedgerIDs:         append([]string(nil), expected.LedgerIDs...),
	}
	switch expected.Kind {
	case TargetCurrentChanges:
	case TargetBaseDiff, TargetBaseWorkspaceOverlay, TargetFixDiff:
		target.BaseRef = expected.BaseTree
	default:
		return Snapshot{}, false, fmt.Errorf("unsupported live snapshot target kind %q", expected.Kind)
	}
	live, err := builder.BuildStoredSnapshot(ctx, target)
	if err != nil {
		return Snapshot{}, false, fmt.Errorf("rebuild live snapshot target: %w", err)
	}
	// The live tree is freshly rebuilt, but reviewer representation is part of
	// the frozen authority. Carry the validated expected interpretation across
	// this content comparison instead of rejecting a legacy authority whose
	// content still matches its live target exactly.
	live.GeneratedPathInterpretation = expected.GeneratedPathInterpretation
	return live, live.UnbornHead != expected.UnbornHead || !snapshotsEqual(live, expected), nil
}

// CandidateLocationSupportsCausality reports whether a finding's location is
// on a repository-derived changed line, and separately whether that answer's
// evidence derivation degraded -- the underlying diff could not resolve a
// dependable per-line signal for this path at all (binary content, or a
// manifest-changed path whose isolated diff produced no hunks, which
// --no-renames can leave behind for a rename it could not pair). A degraded
// derivation's `false` must never be read as "proven not caused by the
// candidate": the caller could not tell either way.
func (builder SnapshotBuilder) CandidateLocationSupportsCausality(ctx context.Context, snapshot Snapshot, location string, causality CausalDisposition) (supported bool, degraded bool, err error) {
	if err := builder.ValidateEvidence(ctx, snapshot); err != nil {
		return false, false, err
	}
	finding, err := parseFindingLocation(location)
	if err != nil {
		return false, false, err
	}
	return builder.candidateFindingSupportsCausality(ctx, snapshot, finding, causality)
}

// candidateFindingSupportsCausality answers causality for an already parsed
// finding location. The non-positive line refusal lives here, at the level the
// causality comparisons actually consume, so a start or end line below 1 can
// never be judged causal even when it reaches this point without having been
// filtered by the location parser.
func (builder SnapshotBuilder) candidateFindingSupportsCausality(ctx context.Context, snapshot Snapshot, finding findingLocation, causality CausalDisposition) (supported bool, degraded bool, err error) {
	if stringIndex(snapshot.Paths, finding.Path) < 0 {
		return false, false, nil
	}
	if !findingLocationHasPositiveLines(finding) {
		return false, false, nil
	}
	if causality == CausalBehaviorActivated {
		entry, err := runGit(ctx, builder.Repo, nil, nil, "ls-tree", "-z", snapshot.CandidateTree, "--", literalPathspec(finding.Path))
		if err != nil || len(entry) == 0 {
			return false, false, err
		}
		for _, tree := range []string{snapshot.CandidateTree} {
			blob, err := runGit(ctx, builder.Repo, nil, nil, "show", tree+":"+finding.Path)
			if err != nil {
				return false, false, err
			}
			lines := bytes.Count(blob, []byte{'\n'})
			if len(blob) > 0 && blob[len(blob)-1] != '\n' {
				lines++
			}
			if finding.EndLine <= lines {
				return true, false, nil
			}
		}
		return false, false, nil
	}
	if causality != CausalIntroduced && causality != CausalWorsened {
		return false, false, nil
	}
	output, err := runGit(ctx, builder.Repo, nil, nil, "diff", "--unified=0", "--no-renames", "--no-ext-diff", "--no-textconv", snapshot.BaseTree, snapshot.CandidateTree, "--", literalPathspec(finding.Path))
	if err != nil {
		return false, false, err
	}
	matches := regexp.MustCompile(`(?m)^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@`).FindAllSubmatch(output, -1)
	if len(matches) == 0 && diffReportsBinaryContent(output) {
		// Git prints its binary marker as its own line in place of hunks,
		// never inside one, so the probe is anchored to a whole line and
		// consulted only when no hunk was parsed: a text diff whose added or
		// removed content merely quotes the phrase still resolves by hunk.
		return false, true, nil
	}
	for _, match := range matches {
		offset := 3
		start, _ := strconv.Atoi(string(match[offset]))
		count := 1
		if len(match[offset+1]) > 0 {
			count, _ = strconv.Atoi(string(match[offset+1]))
		}
		if count > 0 && finding.StartLine >= start && finding.EndLine < start+count {
			return true, false, nil
		}
	}
	if len(matches) == 0 && len(bytes.TrimSpace(output)) == 0 {
		// snapshot.Paths already confirmed this path is part of the frozen
		// changed-path manifest, yet its isolated diff produced no output at
		// all -- not "no hunk covers this line" but no signal whatsoever. That
		// is an absence of evidence, not evidence of absence.
		return false, true, nil
	}
	return false, false, nil
}

// diffReportsBinaryContent reports whether git replaced the patch with its
// "Binary files … differ" marker line.
func diffReportsBinaryContent(output []byte) bool {
	for _, line := range bytes.Split(output, []byte{'\n'}) {
		if bytes.HasPrefix(line, []byte("Binary files ")) && bytes.HasSuffix(bytes.TrimRight(line, "\r"), []byte(" differ")) {
			return true
		}
	}
	return false
}

func rebuildCurrentSnapshotEvidence(ctx context.Context, repo string, snapshot Snapshot) error {
	if strings.TrimSpace(repo) == "" {
		return errors.New("repository evidence is required for invalidation")
	}
	target := Target{Kind: snapshot.Kind, Projection: snapshot.Projection, IntendedUntracked: append([]string(nil), snapshot.IntendedUntracked...)}
	if target.IntendedUntracked == nil {
		target.IntendedUntracked = []string{}
	}
	switch snapshot.Kind {
	case TargetCurrentChanges:
	case TargetBaseDiff, TargetBaseWorkspaceOverlay:
		target.BaseRef = snapshot.BaseTree
	default:
		return errors.New("invalidation supports only live current-changes or base-diff snapshots")
	}
	live, err := (SnapshotBuilder{Repo: repo}).BuildStoredSnapshot(ctx, target)
	if err != nil {
		return err
	}
	// Same carry-over as live snapshot validation: invalidation asks whether
	// the repository still matches the authority's content, and a legacy
	// authority must stay invalidatable rather than be stranded by a
	// representation discriminator no live rebuild can reproduce.
	live.GeneratedPathInterpretation = snapshot.GeneratedPathInterpretation
	if !snapshotsEqual(live, snapshot) {
		return fmt.Errorf("live repository snapshot no longer matches the reviewing authority: expected %s, got %s", snapshot.Identity, live.Identity)
	}
	return nil
}

// DiffStats returns the canonical base-to-candidate numstat for a validated
// snapshot boundary. It rejects any mismatch with the snapshot path set.
func (builder SnapshotBuilder) DiffStats(ctx context.Context, snapshot Snapshot) ([]DiffStat, error) {
	repo, err := builder.repositoryRoot(ctx)
	if err != nil {
		return nil, err
	}
	isolation, cleanup, err := isolatedImmutableTreeGit(ctx, repo)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	output, err := runGitIsolated(ctx, repo, isolation, nil, "diff", "--numstat", "-z", "--no-renames", "--no-ext-diff", "--no-textconv", "--ignore-submodules=none", snapshot.BaseTree, snapshot.CandidateTree, "--")
	if err != nil {
		return nil, err
	}
	statsByPath := make(map[string]DiffStat, len(snapshot.Paths))
	for _, record := range bytes.Split(output, []byte{0}) {
		if len(record) == 0 {
			continue
		}
		fields := bytes.SplitN(record, []byte{'\t'}, 3)
		if len(fields) != 3 {
			return nil, fmt.Errorf("unexpected immutable diff stat %q", record)
		}
		logicalPath, err := normalizeLogicalPath(string(fields[2]))
		if err != nil {
			return nil, err
		}
		if _, duplicate := statsByPath[logicalPath]; duplicate {
			return nil, fmt.Errorf("duplicate immutable diff stat path %q", logicalPath)
		}
		stat := DiffStat{Path: logicalPath, Generated: isGeneratedGoldenPath(logicalPath)}
		if bytes.Equal(fields[0], []byte{'-'}) && bytes.Equal(fields[1], []byte{'-'}) {
			stat.Binary = true
		} else {
			stat.Additions, err = strconv.Atoi(string(fields[0]))
			if err != nil {
				return nil, fmt.Errorf("parse additions for %q: %w", stat.Path, err)
			}
			stat.Deletions, err = strconv.Atoi(string(fields[1]))
			if err != nil {
				return nil, fmt.Errorf("parse deletions for %q: %w", stat.Path, err)
			}
		}
		statsByPath[stat.Path] = stat
	}
	rawOutput, err := runGitIsolated(ctx, repo, isolation, nil, "diff", "--raw", "-z", "--no-ext-diff", "--no-textconv", "--no-renames", "--ignore-submodules=none", snapshot.BaseTree, snapshot.CandidateTree, "--")
	if err != nil {
		return nil, err
	}
	modesByPath, err := parseRawDiffModes(rawOutput)
	if err != nil {
		return nil, err
	}
	stats := make([]DiffStat, 0, len(snapshot.Paths))
	for _, path := range snapshot.Paths {
		stat, ok := statsByPath[path]
		if !ok {
			return nil, fmt.Errorf("immutable snapshot path %q is missing from tree diff stats", path)
		}
		modes, ok := modesByPath[path]
		if !ok {
			return nil, fmt.Errorf("immutable snapshot path %q is missing from raw tree diff", path)
		}
		stat.OldMode, stat.NewMode = modes.oldMode, modes.newMode
		stat.ModeOnly = modes.oldObject == modes.newObject && modes.oldMode != modes.newMode
		stats = append(stats, stat)
	}
	if len(statsByPath) != len(snapshot.Paths) || len(modesByPath) != len(snapshot.Paths) {
		return nil, errors.New("immutable tree diff contains paths outside the review snapshot")
	}
	return stats, nil
}

type rawDiffModes struct {
	status               CandidatePathStatus
	oldMode, newMode     string
	oldObject, newObject string
}

func parseRawDiffModes(payload []byte) (map[string]rawDiffModes, error) {
	records := bytes.Split(payload, []byte{0})
	modes := make(map[string]rawDiffModes, len(records)/2)
	for index := 0; index < len(records); index++ {
		header := records[index]
		if len(header) == 0 {
			continue
		}
		fields := bytes.Fields(header)
		if len(fields) != 5 || len(fields[0]) != 7 || fields[0][0] != ':' || index+1 >= len(records) || len(records[index+1]) == 0 {
			return nil, fmt.Errorf("unexpected immutable raw diff record %q", header)
		}
		if len(fields[4]) != 1 || !bytes.ContainsAny(fields[4], "ADMT") {
			return nil, fmt.Errorf("unexpected immutable raw diff status %q", fields[4])
		}
		oldMode, newMode := string(fields[0][1:]), string(fields[1])
		if !validRawGitMode(oldMode) || !validRawGitMode(newMode) {
			return nil, fmt.Errorf("unexpected immutable raw diff modes %q and %q", oldMode, newMode)
		}
		index++
		logicalPath, err := normalizeLogicalPath(string(records[index]))
		if err != nil {
			return nil, err
		}
		if _, duplicate := modes[logicalPath]; duplicate {
			return nil, fmt.Errorf("duplicate immutable raw diff path %q", logicalPath)
		}
		modes[logicalPath] = rawDiffModes{
			status: CandidatePathStatus(fields[4]), oldMode: oldMode, newMode: newMode,
			oldObject: string(fields[2]), newObject: string(fields[3]),
		}
	}
	return modes, nil
}

func validRawGitMode(mode string) bool {
	if len(mode) != 6 {
		return false
	}
	for _, digit := range mode {
		if digit < '0' || digit > '7' {
			return false
		}
	}
	return true
}

func isGeneratedGoldenPath(logicalPath string) bool {
	normalized := "/" + strings.TrimPrefix(filepath.ToSlash(logicalPath), "./")
	return strings.Contains(normalized, "/testdata/golden/") && strings.HasSuffix(normalized, ".golden")
}

func (builder SnapshotBuilder) repositoryRoot(ctx context.Context) (string, error) {
	root, err := builder.ResolveRepositoryRoot(ctx)
	if err != nil {
		return "", err
	}
	abs, err := canonicalRepositoryPath(builder.Repo)
	if err != nil {
		return "", err
	}
	// Identity, not string equality. Git reports the toplevel in the spelling
	// the kernel gave it, which on a case-insensitive volume differs from the
	// spelling the caller typed even after filepath.EvalSymlinks resolved both.
	if !pathidentity.SameDirectory(root, abs) {
		return "", fmt.Errorf("snapshot repo %s is not the repository root %s", abs, root)
	}
	return root, nil
}

// ResolveRepositoryRoot resolves Repo through the hardened review Git boundary.
// Unlike Build, it accepts a path anywhere inside the requested repository.
func (builder SnapshotBuilder) ResolveRepositoryRoot(ctx context.Context) (string, error) {
	if strings.TrimSpace(builder.Repo) == "" {
		return "", errors.New("snapshot repository path is required")
	}
	abs, err := canonicalRepositoryPath(builder.Repo)
	if err != nil {
		return "", err
	}
	root, err := resolveGitDirectory(ctx, abs, "--show-toplevel")
	if err != nil {
		return "", err
	}
	// 1773 boundary 2: filepath.Rel decided containment by comparing strings,
	// so on a default case-insensitive APFS volume the requested path and the
	// toplevel Git reported for it -- same device, same inode, different
	// spelling -- were reported as different repositories. Containment is a
	// filesystem question and internal/pathidentity asks the filesystem.
	if !pathidentity.Contains(root, abs) {
		return "", errors.New("resolved repository root does not contain the requested path")
	}
	return root, nil
}

// DiscoverUnignoredUntracked returns the canonical unignored untracked paths
// of the requested repository while ignoring inherited Git repository
// selectors.
//
// Issue #2394: this is a live worktree inventory, NOT a declaration of review
// scope. It used to be handed straight to Target.IntendedUntracked, which made
// every unignored file the user happened to have on disk part of the frozen
// candidate and delivered its exact bytes to a reviewer. Review scope is now
// declared the way Git has always let a user declare it: `git add` puts a new
// file in the index, and the index is what the candidate is built from, so
// callers that mean "what did the user submit" must not call this. The
// remaining callers ask a different question: what is untracked right now.
func (builder SnapshotBuilder) DiscoverUnignoredUntracked(ctx context.Context) ([]string, error) {
	root, err := builder.ResolveRepositoryRoot(ctx)
	if err != nil {
		return nil, err
	}
	output, err := runGit(ctx, root, nil, nil, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}
	parts := bytes.Split(output, []byte{0})
	paths := make([]string, 0, len(parts))
	var nestedRepositories []string
	for _, item := range parts {
		if len(item) == 0 {
			continue
		}
		value := string(item)
		if strings.HasSuffix(value, "/") {
			// Without --directory, `git ls-files --others` recurses into every
			// ordinary untracked directory and lists its files one by one. The
			// only entries it reports as a bare directory with a trailing slash
			// are directories it refuses to look inside because they hold
			// another Git repository: a nested linked worktree's checkout or an
			// embedded foreign clone (issue #1881, reported as ".wt/test/").
			nestedRepositories = append(nestedRepositories, value)
			continue
		}
		paths = append(paths, value)
	}
	if len(nestedRepositories) != 0 {
		if err := excludeRegisteredNestedWorktrees(ctx, root, nestedRepositories); err != nil {
			return nil, err
		}
	}
	canonical, err := canonicalPaths(paths)
	if err != nil {
		return nil, &UntrackedScopeRefusalError{Cause: err}
	}
	return canonical, nil
}

// IntendedUntrackedInventory returns the canonical digest-bound eligible workspace inventory.
func (builder SnapshotBuilder) IntendedUntrackedInventory(ctx context.Context) ([]string, string, error) {
	defer StartStatusPhase(ctx, StatusPhaseSnapshotConstruction)()
	paths, err := builder.DiscoverUnignoredUntracked(ctx)
	if err != nil {
		return nil, "", err
	}
	return paths, intendedUntrackedInventoryDigest(paths), nil
}

// intendedUntrackedInventoryCommand is the runnable STATUS that publishes the
// canonical untracked inventory; the bare `--next-transition` form is refused
// without a negotiated contract and runtime identity (issue #2895).
const intendedUntrackedInventoryCommand = "gentle-ai review status --cwd <repo> --contract gentle-ai.review-integration/v2 --agent <runtime> --next-transition"

// StillUntracked keeps the entries of a frozen intended-untracked declaration
// that the index does not carry yet (issue #3759). A declared path committed
// after the declaration froze is no longer untracked: the current-changes
// target already covers it, so replaying it would only trip the
// "already tracked" refusal in buildCurrentChanges.
func (builder SnapshotBuilder) StillUntracked(ctx context.Context, declared []string) ([]string, error) {
	remaining := []string{}
	if len(declared) == 0 {
		return remaining, nil
	}
	root, err := builder.ResolveRepositoryRoot(ctx)
	if err != nil {
		return nil, err
	}
	trackedOutput, err := runGitInventory(ctx, root, "ls-files", "--cached", "-z", "--")
	if err != nil {
		return nil, err
	}
	tracked := nulSeparatedPathSet(trackedOutput)
	for _, path := range declared {
		if _, isTracked := tracked[path]; !isTracked {
			remaining = append(remaining, path)
		}
	}
	return remaining, nil
}

// ValidateIntendedUntrackedSelection proves paths remain eligible in STATUS's inventory.
func (builder SnapshotBuilder) ValidateIntendedUntrackedSelection(ctx context.Context, expectedDigest string, selected []string) ([]string, error) {
	paths, digest, err := builder.IntendedUntrackedInventory(ctx)
	if err != nil {
		return nil, err
	}
	if expectedDigest != digest {
		return nil, errors.New("untracked inventory changed; rerun `" + intendedUntrackedInventoryCommand + "` before selecting paths")
	}
	selected, err = canonicalPaths(selected)
	if err != nil {
		return nil, err
	}
	eligible := make(map[string]struct{}, len(paths))
	for _, path := range paths {
		eligible[path] = struct{}{}
	}
	for _, path := range selected {
		if _, ok := eligible[path]; !ok {
			return nil, fmt.Errorf("intended-untracked path %q is not in the current eligible inventory; rerun `"+intendedUntrackedInventoryCommand+"`", path)
		}
	}
	return selected, nil
}

func intendedUntrackedInventoryDigest(paths []string) string {
	hash := sha256.New()
	writeLengthPrefixed(hash, []byte("gentle-ai.intended-untracked-inventory/v1"))
	for _, path := range paths {
		writeLengthPrefixed(hash, []byte(path))
	}
	return "sha256:" + hex.EncodeToString(hash.Sum(nil))
}

// UntrackedScopeRefusalError marks a working-tree shape that untracked-scope
// discovery refuses as a NAMED, anticipated condition: an embedded foreign
// repository, or an untracked path Git reported that cannot be addressed as
// canonical review scope. Callers use the type to tell a policy refusal (the
// operator changes the repository layout) apart from an unanticipated internal
// fault (a product defect worth a defect report); the message is unchanged.
type UntrackedScopeRefusalError struct{ Cause error }

func (err *UntrackedScopeRefusalError) Error() string { return err.Cause.Error() }
func (err *UntrackedScopeRefusalError) Unwrap() error { return err.Cause }

// excludeRegisteredNestedWorktrees decides what happens to the opaque
// nested-repository directories `git ls-files --others` reported inside root.
//
// A directory that `git worktree list --porcelain` names as a linked worktree
// of this repository is excluded from the candidate the same way `.git` itself
// is: it is another checkout's working tree, not reviewable content of this
// one. The alternative — admitting it as ordinary untracked content — was
// considered and rejected: Git reports only the bare directory and refuses to
// enumerate the files inside it, so the snapshot could never hash or diff
// those bytes, and freezing a directory entry as if it were a reviewable file
// would produce a manifest the delivery gates can never re-verify. Exclusion
// is principled rather than pattern-based because the worktree list is Git's
// own authoritative registry of which directories are its linked checkouts.
//
// An opaque nested repository that is NOT a registered worktree (an embedded
// foreign clone) stays refused: silently dropping it would hide from the user
// that a directory they may believe is under review can never be, and Git
// itself warns rather than recurses when asked to add one. The refusal names
// the path and every honest way out.
func excludeRegisteredNestedWorktrees(ctx context.Context, root string, nestedRepositories []string) error {
	registered, err := linkedWorktreeDirectories(ctx, root)
	if err != nil {
		return err
	}
	for _, value := range nestedRepositories {
		logicalPath, err := normalizeLogicalPath(strings.TrimSuffix(value, "/"))
		if err != nil {
			return &UntrackedScopeRefusalError{Cause: fmt.Errorf("untracked nested repository directory %q is not addressable as review scope: %w; add it to .gitignore or move it outside this repository", value, err)}
		}
		absolute := filepath.Join(root, filepath.FromSlash(logicalPath))
		excluded := false
		for _, worktree := range registered {
			if pathidentity.SameDirectory(absolute, worktree) {
				excluded = true
				break
			}
		}
		// guard:population nested-worktree-scope too-tight: legitimate opaque nested repositories are Git-registered linked worktrees; unregistered embedded repositories remain excluded
		if !excluded {
			return &UntrackedScopeRefusalError{Cause: fmt.Errorf("untracked directory %q holds another Git repository that is not a linked worktree of this one, so it cannot enter the review candidate: add it to .gitignore, move it outside this repository, or register it as a linked worktree", logicalPath)} // refusal:by-design world-action: the exit is a repository-layout change (gitignore, move, or register the nested checkout), which no command of this product can decide or perform
		}
	}
	return nil
}

// linkedWorktreeDirectories returns the absolute working-tree directories Git
// registers for this repository, including the main one. Plain --porcelain
// (not -z) keeps the git floor low; a hypothetical registered path containing
// a newline would mis-parse into lines that match no opaque directory, which
// fails closed into the embedded-repository refusal instead of silently
// excluding content.
func linkedWorktreeDirectories(ctx context.Context, root string) ([]string, error) {
	output, err := runGit(ctx, root, nil, nil, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	var directories []string
	for _, line := range strings.Split(string(output), "\n") {
		if directory, ok := strings.CutPrefix(line, "worktree "); ok && directory != "" {
			directories = append(directories, directory)
		}
	}
	return directories, nil
}

func (builder SnapshotBuilder) HasDirtyTrackedChanges(ctx context.Context) (bool, error) {
	root, err := builder.ResolveRepositoryRoot(ctx)
	if err != nil {
		return false, err
	}
	output, err := runGit(ctx, root, nil, nil, "diff", "--name-only", "-z", "HEAD", "--")
	if err != nil {
		return false, err
	}
	return len(output) != 0, nil
}

func (builder SnapshotBuilder) WorktreeClean(ctx context.Context) (bool, error) {
	root, err := builder.ResolveRepositoryRoot(ctx)
	if err != nil {
		return false, err
	}
	output, err := runGit(ctx, root, nil, nil, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return false, err
	}
	return len(output) == 0, nil
}

// RebuildCommittedBaseDiffCorrectionCandidate derives a committed correction
// from the immutable initial boundary, never from the mutable original ref.
func RebuildCommittedBaseDiffCorrectionCandidate(ctx context.Context, repo string, state CompactState) (Snapshot, error) {
	if err := state.Validate(); err != nil {
		return Snapshot{}, fmt.Errorf("validate committed correction authority: %w", err)
	}
	initial := state.InitialSnapshot
	if state.State != StateCorrectionRequired || state.ProposedCorrectionLines == nil || state.CorrectionAttemptConsumed() || initial.Kind != TargetBaseDiff {
		return Snapshot{}, errors.New("committed correction reconstruction is not eligible") // refusal:by-design world-action: only an open committed correction can rebuild its frozen boundary
	}
	builder := SnapshotBuilder{Repo: repo}
	clean, err := builder.WorktreeClean(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	if !clean {
		return Snapshot{}, errors.New("committed correction reconstruction requires a clean worktree") // refusal:by-design world-action: commit or discard workspace changes before recovering a committed-only correction
	}
	projection, err := canonicalProjection(initial.Projection)
	if err != nil {
		return Snapshot{}, err
	}
	live, err := builder.BuildStoredSnapshot(ctx, Target{
		Kind: TargetBaseDiff, Projection: projection, BaseRef: initial.BaseTree,
		IntendedUntracked: append([]string(nil), initial.IntendedUntracked...),
	})
	if err != nil {
		return Snapshot{}, err
	}
	if err := builder.ValidateEvidence(ctx, live); err != nil {
		return Snapshot{}, fmt.Errorf("validate rebuilt committed correction: %w", err)
	}
	if live.UnbornHead != initial.UnbornHead || live.BaseTree != initial.BaseTree || live.Projection != projection ||
		!equalStrings(live.IntendedUntracked, initial.IntendedUntracked) || live.IntendedUntrackedProof != initial.IntendedUntrackedProof {
		return Snapshot{}, errors.New("committed correction reconstruction does not match frozen authority") // refusal:by-design world-action: repository history must match the immutable authority before correction routing can continue
	}
	if _, err := admitCorrectionScope(live.Paths, state.GenesisPaths); err != nil {
		return Snapshot{}, fmt.Errorf("committed correction exceeds frozen genesis paths: %w", err)
	}
	intended := append([]string(nil), initial.IntendedUntracked...)
	if intended == nil {
		intended = []string{}
	}
	fix, err := builder.Build(ctx, Target{
		Kind: TargetFixDiff, Projection: projection, BaseRef: state.CurrentSnapshot.CandidateTree,
		IntendedUntracked: intended, LedgerIDs: append([]string(nil), state.FixFindingIDs...),
	})
	if err != nil {
		return Snapshot{}, fmt.Errorf("rebuild committed correction delta: %w", err)
	}
	if fix.CandidateTree != live.CandidateTree {
		return Snapshot{}, fmt.Errorf("%w: rebuilt committed correction candidate changed while measuring", ErrConcurrentUpdate)
	}
	remaining, err := compactCorrectionRemainingBudget(state)
	if err != nil {
		return Snapshot{}, fmt.Errorf("derive rebuilt committed correction remaining budget: %w", err)
	}
	actual, err := builder.ChangedLines(ctx, fix)
	if err != nil {
		return Snapshot{}, fmt.Errorf("measure rebuilt committed correction: %w", err)
	}
	if actual > remaining {
		return Snapshot{}, fmt.Errorf("rebuild committed correction: %w", &CorrectionBudgetExceededError{Actual: actual, Remaining: remaining})
	}
	return live, nil
}

func canonicalRepositoryPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	return filepath.Clean(resolved), nil
}

func resolveGitDirectory(ctx context.Context, repo, selector string) (string, error) {
	switch selector {
	case "--show-toplevel", "--git-common-dir", "--git-dir":
	default:
		return "", fmt.Errorf("unsupported Git directory selector %q", selector)
	}
	output, err := runGit(ctx, repo, nil, nil, "rev-parse", selector)
	if err != nil {
		// Only --show-toplevel can fail for want of a working tree;
		// --git-dir and --git-common-dir answer normally in a bare repository.
		if selector == "--show-toplevel" {
			return "", bareRepositoryFailure(ctx, repo, err)
		}
		return "", err
	}
	return canonicalGitDirectory(repo, output)
}

// ErrBareRepositoryHasNoWorkingTree reports that the requested repository is
// bare. Refusing is correct: a review candidate is a working-tree diff, and a
// bare repository has no working tree for one to exist in.
var ErrBareRepositoryHasNoWorkingTree = errors.New("review needs a working tree")

// BareRepositoryError states that refusal in the product's own voice and names
// what the operator can run, which is normally what they wanted: they are in a
// bare clone or a server-side hook and the work they mean to review lives in a
// checkout somewhere else.
//
// It deliberately names no subcommand. This boundary serves every review verb,
// so naming one verb would hand a caller of a different verb a command that
// does not clear their block -- worse than naming nothing. The flag it names is
// the one every review verb accepts.
type BareRepositoryError struct {
	Path string
}

func (err *BareRepositoryError) Error() string {
	return fmt.Sprintf(
		"%v: %s is a bare repository, and a review candidate is a working-tree diff; "+
			"run the same command again from a checkout, or point it at one with `--cwd <path-to-a-checkout>`",
		ErrBareRepositoryHasNoWorkingTree, err.Path,
	)
}

func (err *BareRepositoryError) Unwrap() error { return ErrBareRepositoryHasNoWorkingTree }

// bareRepositoryFailure classifies a rev-parse failure by asking Git the single
// question that separates "this repository has no working tree" from every
// other cause. A probe that cannot answer, or that answers no, returns the
// original error untouched: an unexpected failure must keep the cause it came
// with, because destroying diagnostic information is its own defect.
func bareRepositoryFailure(ctx context.Context, repo string, err error) error {
	if err == nil {
		return nil
	}
	output, probeErr := runGit(ctx, repo, nil, nil, "rev-parse", "--is-bare-repository")
	if probeErr != nil || string(bytes.TrimSpace(output)) != "true" {
		return err
	}
	return &BareRepositoryError{Path: repo}
}

func canonicalGitDirectory(repo string, output []byte) (string, error) {
	if len(output) == 0 || bytes.IndexByte(output, 0) >= 0 {
		return "", errors.New("Git directory output is empty or contains NUL")
	}
	record := output
	if record[len(record)-1] == '\n' {
		record = record[:len(record)-1]
		if len(record) > 0 && record[len(record)-1] == '\r' {
			record = record[:len(record)-1]
		}
	}
	if len(record) == 0 || bytes.ContainsAny(record, "\r\n") || strings.TrimSpace(string(record)) == "" || bytes.HasPrefix(record, []byte("--")) {
		return "", errors.New("Git directory output is not exactly one valid path record")
	}
	root, err := canonicalRepositoryPath(repo)
	if err != nil {
		return "", err
	}
	directory := string(record)
	relative := !filepath.IsAbs(directory)
	if relative {
		directory = filepath.Join(root, directory)
		rel, relErr := filepath.Rel(root, directory)
		if relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			return "", errors.New("relative Git directory escapes the repository root")
		}
	}
	directory, err = canonicalRepositoryPath(directory)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(directory)
	if err != nil || !info.IsDir() {
		return "", errors.New("Git directory output is not a directory")
	}
	return filepath.Clean(directory), nil
}

func readSnapshotIndex(path string) ([]byte, time.Time, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer file.Close()
	before, err := file.Stat()
	if err != nil {
		return nil, time.Time{}, err
	}
	payload, err := io.ReadAll(file)
	if err != nil {
		return nil, time.Time{}, err
	}
	after, err := file.Stat()
	if err != nil {
		return nil, time.Time{}, err
	}
	if before.Size() != after.Size() || before.ModTime() != after.ModTime() || int64(len(payload)) != after.Size() {
		return nil, time.Time{}, errors.New("real index changed while being copied")
	}
	return payload, after.ModTime(), nil
}

func (builder *SnapshotBuilder) buildCurrentChanges(ctx context.Context, intended []string, allowStagedIntended bool, projection Projection) (string, string, string, error) {
	baseTree, unborn, err := builder.resolveCurrentChangesBase(ctx, projection)
	if err != nil {
		return "", "", "", err
	}
	builder.unbornHead = unborn
	indexPathOutput, err := runGit(ctx, builder.Repo, nil, nil, "rev-parse", "--git-path", "index")
	if err != nil {
		return "", "", "", fmt.Errorf("locate real index: %w", err)
	}
	indexPath := strings.TrimSpace(string(indexPathOutput))
	if !filepath.IsAbs(indexPath) {
		indexPath = filepath.Join(builder.Repo, indexPath)
	}
	indexContent, indexModTime, err := readSnapshotIndex(indexPath)
	missingIndex := errors.Is(err, os.ErrNotExist)
	if err != nil && !missingIndex {
		return "", "", "", fmt.Errorf("read real index: %w", err)
	}

	stagedIntended := 0
	if len(intended) > 0 {
		trackedOutput, err := runGitInventory(ctx, builder.Repo, "ls-files", "--cached", "-z", "--")
		if err != nil {
			return "", "", "", err
		}
		tracked := nulSeparatedPathSet(trackedOutput)
		for _, logicalPath := range intended {
			if _, isTracked := tracked[logicalPath]; isTracked {
				if !allowStagedIntended {
					return "", "", "", fmt.Errorf("intended-untracked path %q is already tracked", logicalPath)
				}
				stagedIntended++
			}
		}
	}
	if stagedIntended > 0 && stagedIntended != len(intended) {
		return "", "", "", errors.New("intended-untracked paths must be either all untracked or all staged")
	}
	if stagedIntended == 0 {
		if err := builder.rejectIgnoredIntended(ctx, intended); err != nil {
			return "", "", "", err
		}
	}
	for _, logicalPath := range intended {
		info, err := os.Lstat(filepath.Join(builder.Repo, filepath.FromSlash(logicalPath)))
		if err != nil {
			return "", "", "", fmt.Errorf("intended-untracked path %q: %w", logicalPath, err)
		}
		if info.IsDir() {
			return "", "", "", fmt.Errorf("intended-untracked path %q must name a file or symlink, not a directory", logicalPath)
		}
	}
	temp, cleanup, err := createSnapshotIndex(filepath.Dir(indexPath))
	if err != nil {
		return "", "", "", err
	}
	tempIndex := temp.Name()
	defer cleanup()
	if err := temp.Close(); err != nil {
		return "", "", "", err
	}
	env := []string{"GIT_INDEX_FILE=" + tempIndex}
	if missingIndex {
		if err := os.Remove(tempIndex); err != nil {
			return "", "", "", err
		}
		if _, err := runGit(ctx, builder.Repo, env, nil, "read-tree", "--empty"); err != nil {
			return "", "", "", err
		}
	} else {
		if err := os.WriteFile(tempIndex, indexContent, 0o600); err != nil {
			return "", "", "", err
		}
		// Git's racily-clean check compares cached entry timestamps with the
		// index timestamp. Preserve the real index timestamp: leaving the copied
		// index freshly dated can make a rapid same-stat rewrite look safely old
		// and let `git add -u` reuse stale cached content.
		if err := os.Chtimes(tempIndex, indexModTime, indexModTime); err != nil {
			return "", "", "", err
		}
	}
	cachedEntries, err := runGitInventoryWithEnv(ctx, builder.Repo, env, "ls-files", "--cached", "-z")
	if err != nil {
		return "", "", "", err
	}
	if projection != ProjectionStaged {
		if len(cachedEntries) > 0 {
			// #3993: this step's result is the exit code alone, so it discards
			// output instead of bounding it, and its timeout scales with the
			// tracked-path count `ls-files` just reported instead of the fixed
			// local budget.
			trackedPaths := bytes.Count(cachedEntries, []byte{0})
			if err := runGitDiscardOutput(ctx, builder.Repo, env, nil, stagingCommandTimeout(trackedPaths), "add", "-u", "--", "."); err != nil {
				return "", "", "", err
			}
		}
		if len(intended) > 0 {
			if err := addIntendedPathspecs(ctx, builder.Repo, env, intended); err != nil {
				return "", "", "", err
			}
		}
	}
	candidateOutput, err := runGit(ctx, builder.Repo, env, nil, "write-tree")
	if err != nil {
		return "", "", "", err
	}
	candidateTree := strings.TrimSpace(string(candidateOutput))
	if unborn && projection == ProjectionStaged && candidateTree == baseTree {
		return "", "", "", errUnbornStagedCandidateEmpty
	}
	if allowStagedIntended && projection != ProjectionStaged {
		if _, err := runGit(ctx, builder.Repo, nil, nil, "diff", "--cached", "--quiet", candidateTree, "--"); err != nil {
			return "", "", "", errors.New("staged tree does not exactly match the complete reviewed candidate")
		}
	}
	proof, err := builder.untrackedProof(ctx, candidateTree, intended)
	if err != nil {
		return "", "", "", err
	}
	return baseTree, candidateTree, proof, nil
}

func (builder SnapshotBuilder) resolveCurrentChangesBase(ctx context.Context, projection Projection) (string, bool, error) {
	baseTree, headErr := builder.resolveTree(ctx, "HEAD")
	if headErr == nil {
		return baseTree, false, headErr
	}

	refOutput, err := runGit(ctx, builder.Repo, nil, nil, "symbolic-ref", "--quiet", "HEAD")
	if err != nil {
		return "", false, headErr
	}
	ref := strings.TrimSpace(string(refOutput))
	if !strings.HasPrefix(ref, "refs/heads/") || strings.TrimPrefix(ref, "refs/heads/") == "" {
		return "", false, headErr
	}
	if _, err := runGit(ctx, builder.Repo, nil, nil, "show-ref", "--verify", "--quiet", "--", ref); err == nil {
		return "", false, headErr
	} else {
		var commandErr *GitCommandError
		if !errors.As(err, &commandErr) || commandErr.ExitCode != 1 {
			return "", false, err
		}
	}
	emptyTree, err := builder.emptyTree(ctx)
	if err != nil {
		return "", false, err
	}
	return emptyTree, true, nil
}

func (builder SnapshotBuilder) emptyTree(ctx context.Context) (string, error) {
	output, err := runGit(ctx, builder.Repo, nil, []byte{}, "mktree")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(output)), nil
}

func (builder SnapshotBuilder) resolveExactRevision(ctx context.Context, revision string) (string, string, error) {
	revision = strings.TrimSpace(revision)
	if revision == "" || strings.Contains(revision, "...") {
		return "", "", errors.New("commit-range requires one exact commit or A..B range")
	}
	if err := builder.rejectActiveLocalGraft(ctx); err != nil {
		return "", "", err
	}
	if strings.Contains(revision, "..") {
		parts := strings.Split(revision, "..")
		if len(parts) != 2 || !exactObjectPattern.MatchString(parts[0]) || !exactObjectPattern.MatchString(parts[1]) {
			return "", "", errors.New("commit-range endpoints must be full hexadecimal commit IDs")
		}
		base, err := builder.resolveTree(ctx, parts[0])
		if err != nil {
			return "", "", err
		}
		candidate, err := builder.resolveTree(ctx, parts[1])
		return base, candidate, err
	}
	if !exactObjectPattern.MatchString(revision) {
		return "", "", errors.New("commit-range revision must be a full hexadecimal commit ID")
	}
	commitOutput, err := runGit(ctx, builder.Repo, nil, nil, "rev-parse", "--verify", revision+"^{commit}")
	if err != nil {
		return "", "", err
	}
	commit := strings.TrimSpace(string(commitOutput))
	candidate, err := builder.resolveTree(ctx, commit)
	if err != nil {
		return "", "", err
	}
	parentsOutput, err := runGit(ctx, builder.Repo, nil, nil, "rev-list", "--parents", "-n", "1", commit)
	if err != nil {
		return "", "", err
	}
	parents := strings.Fields(string(parentsOutput))
	if len(parents) > 1 {
		base, err := builder.resolveTree(ctx, parents[1])
		return base, candidate, err
	}
	emptyTreeOutput, err := runGit(ctx, builder.Repo, nil, []byte{}, "mktree")
	if err != nil {
		return "", "", err
	}
	return strings.TrimSpace(string(emptyTreeOutput)), candidate, nil
}

// LocalGraftActiveError marks a repository-local Git graft as the
// ANTICIPATED condition that made exact-revision derivation refuse -- the
// same role UntrackedScopeRefusalError plays for an anticipated
// working-tree shape: an operator's own repository state, not a product
// defect worth a defect report.
type LocalGraftActiveError struct{ Cause error }

func (err *LocalGraftActiveError) Error() string { return err.Cause.Error() }
func (err *LocalGraftActiveError) Unwrap() error { return err.Cause }

// rejectActiveLocalGraft refuses exact-revision derivation while a
// repository-local Git graft is active (#1719). Git's graft file lets
// $GIT_COMMON_DIR/info/grafts substitute an arbitrary parent for a commit's
// true one. `--no-replace-objects` (issue #1093) disables the newer
// replace-ref mechanism, and stripping GIT_GRAFT_FILE from the child
// environment (sanitizedGitEnvironmentForRun, also #1093) only blocks an env
// override -- neither touches the repository's own info/grafts file. Left
// unchecked, resolveExactRevision's `rev-list --parents` silently returns the
// grafted parent, so the same full commit ID can freeze a different base
// tree and changed-path set while the candidate tree stays identical.
//
// The common Git directory -- not builder.Repo -- is resolved so a linked
// worktree is covered too: info/grafts is one of the files Git shares across
// every worktree of a repository, never one it keeps per-worktree.
func (builder SnapshotBuilder) rejectActiveLocalGraft(ctx context.Context) error {
	commonDir, err := resolveGitDirectory(ctx, builder.Repo, "--git-common-dir")
	if err != nil {
		return err
	}
	graftPath := filepath.Join(commonDir, "info", "grafts")
	content, err := os.ReadFile(graftPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("read repository-local Git graft file %s: %w", graftPath, err)
	}
	if !activeGraftFileContent(content) {
		return nil
	}
	return &LocalGraftActiveError{Cause: fmt.Errorf("repository-local Git graft file %s is active; it can substitute an arbitrary parent for a commit's true one, so an exact-revision snapshot cannot be trusted while it exists -- remove it (`rm %s`) or delete its offending lines before deriving one", graftPath, graftPath)} // refusal:by-design world-action: disabling a repository-local graft is a repository-layout edit outside any command this product runs
}

// activeGraftFileContent reports whether a graft file's bytes contain at
// least one effective entry. Git's graft format ignores blank lines and
// lines starting with '#' (a comment), so an empty or comment-only file --
// left over from a since-cleared graft, for instance -- has no ancestry
// effect and must not trip this refusal.
func activeGraftFileContent(content []byte) bool {
	for _, line := range strings.Split(string(content), "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		return true
	}
	return false
}

func (builder SnapshotBuilder) resolveTree(ctx context.Context, revision string) (string, error) {
	output, err := runGit(ctx, builder.Repo, nil, nil, "rev-parse", "--verify", strings.TrimSpace(revision)+"^{tree}")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(output)), nil
}

func (builder SnapshotBuilder) changedPaths(ctx context.Context, baseTree, candidateTree string) ([]string, error) {
	output, err := runGit(ctx, builder.Repo, nil, nil, "diff-tree", "--no-commit-id", "--name-only", "-r", "-z", "--no-renames", "--ignore-submodules=none", baseTree, candidateTree)
	if err != nil {
		return nil, err
	}
	parts := bytes.Split(output, []byte{0})
	paths := make([]string, 0, len(parts))
	for _, part := range parts {
		if len(part) == 0 {
			continue
		}
		logicalPath, err := normalizeLogicalPath(string(part))
		if err != nil {
			return nil, err
		}
		paths = append(paths, logicalPath)
	}
	sort.Strings(paths)
	return paths, nil
}

func (builder SnapshotBuilder) rejectIgnoredIntended(ctx context.Context, intended []string) error {
	if len(intended) == 0 {
		return nil
	}
	stdin := make([]byte, 0, len(intended)*32)
	for _, logicalPath := range intended {
		stdin = append(stdin, logicalPath...)
		stdin = append(stdin, 0)
	}
	output, err := runGit(ctx, builder.Repo, nil, stdin, "check-ignore", "-z", "--stdin", "--no-index")
	if err != nil {
		var commandErr *GitCommandError
		if errors.As(err, &commandErr) && commandErr.ExitCode == 1 {
			return nil
		}
		return err
	}
	ignored := nulSeparatedPathSet(output)
	for _, logicalPath := range intended {
		if _, isIgnored := ignored[logicalPath]; isIgnored {
			return fmt.Errorf("intended-untracked path %q is ignored", logicalPath)
		}
	}
	return nil
}

func (builder SnapshotBuilder) untrackedProof(ctx context.Context, candidateTree string, intended []string) (string, error) {
	hash := sha256.New()
	hash.Write([]byte("gentle-ai.intended-untracked/v1\x00"))
	if len(intended) == 0 {
		return "sha256:" + hex.EncodeToString(hash.Sum(nil)), nil
	}
	entries, err := listTreeEntries(ctx, builder.Repo, candidateTree)
	if err != nil {
		return "", err
	}
	for _, logicalPath := range intended {
		entry, present := entries[logicalPath]
		if !present {
			return "", fmt.Errorf("intended-untracked path %q is absent from candidate tree", logicalPath)
		}
		writeLengthPrefixed(hash, []byte(logicalPath))
		writeLengthPrefixed(hash, entry)
	}
	return "sha256:" + hex.EncodeToString(hash.Sum(nil)), nil
}

func listTreeEntries(ctx context.Context, repo, tree string) (map[string][]byte, error) {
	output, err := runGitInventory(ctx, repo, "ls-tree", "-r", "-t", "-z", tree)
	if err != nil {
		return nil, err
	}
	return parseTreeEntries(output)
}

// parseTreeEntries preserves each complete ls-tree record, including its NUL,
// so untracked proof bytes remain identical to the former per-path command.
func parseTreeEntries(output []byte) (map[string][]byte, error) {
	if len(output) > 0 && output[len(output)-1] != 0 {
		return nil, errors.New("unexpected unterminated tree entry") // refusal:by-design world-action: truncated Git protocol output cannot be made trustworthy by a review command
	}
	entries := make(map[string][]byte)
	for _, record := range bytes.Split(output, []byte{0}) {
		if len(record) == 0 {
			continue
		}
		tab := bytes.IndexByte(record, '\t')
		if tab < 0 {
			return nil, fmt.Errorf("unexpected tree entry %q", record) // refusal:by-design world-action: malformed Git protocol output cannot be made trustworthy by a review command
		}
		entry := append(append([]byte(nil), record...), 0)
		entries[string(record[tab+1:])] = entry
	}
	return entries, nil
}

func nulSeparatedPathSet(output []byte) map[string]struct{} {
	paths := make(map[string]struct{})
	for _, record := range bytes.Split(output, []byte{0}) {
		if len(record) > 0 {
			paths[string(record)] = struct{}{}
		}
	}
	return paths
}

func literalPathspec(logicalPath string) string {
	return ":(literal)" + logicalPath
}

func literalPathspecs(logicalPaths []string) []string {
	result := make([]string, len(logicalPaths))
	for index, logicalPath := range logicalPaths {
		result[index] = literalPathspec(logicalPath)
	}
	return result
}

// addIntendedPathspecs stages the intended-untracked paths by literal
// pathspec, feeding them to Git over stdin instead of argv. Expanding one
// ":(literal)<path>" pathspec per file into argv scales with the size of the
// intended-untracked set; Windows caps a process command line at 32767
// characters, so a large set (~1000+ paths) can exceed that limit and fail
// to launch the process at all (issue 1778). --pathspec-from-file=- with
// --pathspec-file-nul avoids argv entirely and needs no quoting, since
// entries are NUL-delimited; pathspec magic such as ":(literal)" is still
// honored per-entry.
func addIntendedPathspecs(ctx context.Context, repo string, env []string, intended []string) error {
	if len(intended) == 0 {
		return nil
	}
	stdin := nulJoinedPathspecs(intended)
	_, err := runGit(ctx, repo, env, stdin, "add", "--pathspec-from-file=-", "--pathspec-file-nul")
	return err
}

// nulJoinedPathspecs renders each intended-untracked path as a NUL-delimited
// literal pathspec suitable for `git add --pathspec-from-file=- --pathspec-file-nul`.
func nulJoinedPathspecs(logicalPaths []string) []byte {
	pathspecs := literalPathspecs(logicalPaths)
	var buffer bytes.Buffer
	for index, pathspec := range pathspecs {
		if index > 0 {
			buffer.WriteByte(0)
		}
		buffer.WriteString(pathspec)
	}
	return buffer.Bytes()
}

func canonicalPaths(values []string) ([]string, error) {
	normalized := make([]string, len(values))
	for index, value := range values {
		logicalPath, err := normalizeLogicalPath(value)
		if err != nil {
			return nil, err
		}
		normalized[index] = logicalPath
	}
	sort.Strings(normalized)
	for index := 1; index < len(normalized); index++ {
		if normalized[index] == normalized[index-1] {
			return nil, fmt.Errorf("duplicate intended-untracked path %q", normalized[index])
		}
	}
	return normalized, nil
}

// pathsAreSubset verifies that a correction can only touch paths that were
// present in the immutable genesis snapshot.
func pathsAreSubset(paths, genesis []string) error {
	canonicalCandidate, err := canonicalPaths(paths)
	if err != nil || !equalStrings(canonicalCandidate, paths) {
		return errors.New("snapshot paths must be canonical")
	}
	canonicalGenesis, err := canonicalPaths(genesis)
	if err != nil || !equalStrings(canonicalGenesis, genesis) {
		return errors.New("genesis snapshot paths must be canonical")
	}
	allowed := make(map[string]struct{}, len(genesis))
	for _, path := range genesis {
		allowed[path] = struct{}{}
	}
	for _, path := range paths {
		if _, ok := allowed[path]; !ok {
			return fmt.Errorf("correction path %q is outside immutable genesis scope", path)
		}
	}
	return nil
}

func canonicalStrings(values []string, label string) ([]string, error) {
	result := make([]string, len(values))
	for index, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || strings.ContainsRune(value, '\x00') {
			return nil, fmt.Errorf("%s must be non-empty", label)
		}
		result[index] = value
	}
	sort.Strings(result)
	for index := 1; index < len(result); index++ {
		if result[index] == result[index-1] {
			return nil, fmt.Errorf("duplicate %s %q", label, result[index])
		}
	}
	return result, nil
}

func digestPaths(paths []string) string {
	hash := sha256.New()
	hash.Write([]byte("gentle-ai.paths/v1\x00"))
	for _, logicalPath := range paths {
		writeLengthPrefixed(hash, []byte(logicalPath))
	}
	return "sha256:" + hex.EncodeToString(hash.Sum(nil))
}

func canonicalProjection(projection Projection) (Projection, error) {
	switch projection {
	case "", ProjectionWorkspace:
		return "", nil
	case ProjectionStaged:
		return ProjectionStaged, nil
	default:
		return "", fmt.Errorf("unsupported projection %q", projection)
	}
}

func validateGeneratedPathInterpretation(interpretation string) error {
	switch interpretation {
	case "", GeneratedPathInterpretationSummaryV1:
		return nil
	default:
		return fmt.Errorf("unsupported generated path interpretation %q", interpretation) // refusal:by-design world-action: an unrecognized persisted discriminator means the authority was written outside this build's vocabulary; no command can reinterpret immutable stored bytes
	}
}

func snapshotIdentity(kind TargetKind, baseTree, candidateTree, pathsDigest, proof string, intended, ledgerIDs []string) string {
	return snapshotIdentityForProjection(kind, "", baseTree, candidateTree, pathsDigest, proof, intended, ledgerIDs)
}

// IdentityForComponents recomputes the content-addressed snapshot identity
// from its published components alone (issue #4494): kind, projection,
// base_tree, candidate_tree, and paths_digest. The untracked-replay proof,
// the intended untracked list, and ledger IDs are deliberately absent: they
// never enter the identity hash (maintainer decision D1 on #2471), so a
// negotiated continuation that carries these five components can prove that
// its token and its --target identity belong to the same negotiation without
// any persisted negotiation state.
func IdentityForComponents(kind TargetKind, projection Projection, baseTree, candidateTree, pathsDigest string) string {
	return snapshotIdentityForProjection(kind, projection, baseTree, candidateTree, pathsDigest, "", nil, nil)
}

// snapshotIdentityForProjection mints the purified, content-addressed
// identity domain (issue #2659, root 21 of #2471): a domain-separation tag
// for kind/projection, then baseTree, candidateTree, pathsDigest, and
// ledgerIDs. proof and intended are deliberately NOT part of this hash: they
// describe HOW the candidate bytes were declared (a staged path vs. a
// declared intended-untracked path), not WHAT those bytes are, so folding
// them into identity let two byte-identical candidates carry different
// identities. Maintainer decision D1 (recorded in #2471) keeps the
// untracked-replay proof alive as SIDE-BAND evidence only -- still consumed
// by BuildStagedWorkspaceOverlayRecovery and BuildCorrectedCandidate for
// replay validation -- so the parameters stay for call-site compatibility
// but are intentionally unused here.
//
// kind and projection stay in the hash domain on purpose: they are the
// load-bearing separation that keeps a current-changes receipt from being
// recognized as a base-workspace-overlay review of identical bytes.
func snapshotIdentityForProjection(kind TargetKind, projection Projection, baseTree, candidateTree, pathsDigest, proof string, intended, ledgerIDs []string) string {
	hash := sha256.New()
	if kind == TargetBaseWorkspaceOverlay {
		hash.Write([]byte("gentle-ai.review-snapshot/base-workspace-overlay/v2\x00"))
	} else if projection == ProjectionStaged {
		hash.Write([]byte("gentle-ai.review-snapshot/v4\x00"))
	} else {
		hash.Write([]byte("gentle-ai.review-snapshot/v3\x00"))
	}
	values := []string{string(kind), baseTree, candidateTree, pathsDigest}
	if projection == ProjectionStaged {
		values = []string{string(kind), string(projection), baseTree, candidateTree, pathsDigest}
	}
	for _, value := range values {
		writeLengthPrefixed(hash, []byte(value))
	}
	for _, value := range ledgerIDs {
		writeLengthPrefixed(hash, []byte(value))
	}
	return "sha256:" + hex.EncodeToString(hash.Sum(nil))
}

func hashCanonical(domain string) string {
	sum := sha256.Sum256([]byte(domain + "\x00"))
	return "sha256:" + hex.EncodeToString(sum[:])
}

type byteWriter interface {
	Write([]byte) (int, error)
}

func writeLengthPrefixed(writer byteWriter, value []byte) {
	_, _ = writer.Write([]byte(strconv.Itoa(len(value))))
	_, _ = writer.Write([]byte{0})
	_, _ = writer.Write(value)
	_, _ = writer.Write([]byte{0})
}

var ErrGitCommandTimeout = errors.New("git command timed out")

type GitCommandTimeoutError struct {
	Args      []string
	Timeout   time.Duration
	Remote    bool
	Aggregate bool
	// Elapsed is the observed wall-clock lifetime of the cut child. It is what
	// makes a hang-guard timeout explainable on a loaded runner: a reader can
	// tell a child that genuinely hung from one that was starved of CPU and
	// cut just past the budget. Zero means unmeasured, never instantaneous.
	Elapsed time.Duration
	Cause   error
}

func (err *GitCommandTimeoutError) Error() string {
	scope := "local"
	if err.Remote {
		scope = "remote"
	}
	if err.Aggregate {
		scope = "aggregate"
	}
	message := fmt.Sprintf("%v within %s %s budget", ErrGitCommandTimeout, err.Timeout, scope)
	if len(err.Args) > 0 {
		message = fmt.Sprintf("%s: git %s", message, strings.Join(err.Args, " "))
	}
	if err.Elapsed > 0 {
		message = fmt.Sprintf("%s ran %s before cancellation", message, err.Elapsed.Round(time.Millisecond))
	}
	return message
}

func (err *GitCommandTimeoutError) Unwrap() []error {
	causes := []error{ErrGitCommandTimeout}
	if err.Cause != nil {
		causes = append(causes, err.Cause)
	}
	return causes
}

type GitCommandError struct {
	Args     []string
	ExitCode int
	Remote   bool
	Cause    error
	Output   string
}

func (err *GitCommandError) Error() string {
	message := fmt.Sprintf("git %s failed with exit code %d", strings.Join(err.Args, " "), err.ExitCode)
	if err.Output != "" {
		message += ": " + err.Output
	}
	return message
}

func (err *GitCommandError) Unwrap() error { return err.Cause }

var ErrGitOutputLimit = errors.New("git output exceeded deterministic byte limit")

// refusal:by-design world-action: unexpected Git diagnostics require repairing the repository or its environment; no Gentle AI command can safely infer that repair.
var ErrGitInventoryDiagnostics = errors.New("git inventory produced diagnostics")

// GitInventoryDiagnosticsError reports unexpected diagnostics from a Git
// inventory command that otherwise completed successfully.
type GitInventoryDiagnosticsError struct {
	Diagnostics string
}

func (err *GitInventoryDiagnosticsError) Error() string {
	return fmt.Sprintf("%s: %s", ErrGitInventoryDiagnostics, err.Diagnostics)
}

func (err *GitInventoryDiagnosticsError) Unwrap() error { return ErrGitInventoryDiagnostics }

// GitOutputLimitError reports that a bounded Git capture produced more bytes
// than the caller permits. The capture retains at most Limit bytes while the
// child is drained, so oversized output cannot grow process memory without
// bound.
//
// Actual is the total number of bytes the capture observed while draining,
// which is what makes an overflow explainable rather than merely detectable: a
// caller told only "you exceeded four mebibytes" cannot tell whether it is over
// by a kilobyte or by a factor of three, and so cannot judge how much smaller a
// candidate has to become. It is zero only where the total is genuinely
// unknown, so a renderer must treat zero as "unmeasured", never as "empty".
type GitOutputLimitError struct {
	Args   []string
	Limit  int
	Actual int
	// Entries counts the NUL-terminated records the child produced, including
	// those past the limit, so an inventory overflow names its path count.
	Entries int
}

func (err *GitOutputLimitError) Error() string {
	message := fmt.Sprintf("git %s output exceeds deterministic %d-byte limit", strings.Join(err.Args, " "), err.Limit)
	if err.Entries > 0 {
		message += fmt.Sprintf(" (%d NUL-terminated entries)", err.Entries)
	}
	return message
}

func (err *GitOutputLimitError) Unwrap() error { return ErrGitOutputLimit }

// GitProcessControlError reports that a git subprocess could not be started or
// its process tree could not be brought under control before it produced any
// result, e.g. Windows job-object or NtResumeProcess failures. It carries the
// underlying cause so failure envelopes stay diagnosable.
type GitProcessControlError struct {
	Args  []string
	Cause error
}

func (err *GitProcessControlError) Error() string {
	return fmt.Sprintf("git %s subprocess start or process-tree control failed: %v", strings.Join(err.Args, " "), err.Cause)
}

func (err *GitProcessControlError) Unwrap() error { return err.Cause }

// LocalGitCommandTimeout and RemoteGitCommandTimeout bound the wall-clock
// lifetime of every Git child a runner spawns. They are hang guards, not
// latency assertions: a genuinely hung child (credential prompt, filesystem
// deadlock) must still fail, but a healthy child that is merely starved of CPU
// on a loaded runner must never be cut. Issue #2483 observed a healthy git
// exceed a 15-second budget on a loaded CI shard, so the ceilings sit roughly
// an order of magnitude above that worst observed dilation. Inside a
// negotiated operation the 25-second aggregate operation budget still fires
// first; these per-command ceilings govern direct paths such as snapshot
// builders and delivery gates. Exported as a test seam so callers in other
// packages that need deterministic timeout ordering can shrink them.
var LocalGitCommandTimeout = 120 * time.Second
var RemoteGitCommandTimeout = 180 * time.Second
var gitCommandWaitDelay = time.Second
var gitCommandContext = exec.CommandContext
var gitProcessTreeStarter = startGitProcessTree

// StagingCommandTimeoutFloor and StagingCommandTimeoutPerTrackedPath bound
// the runtime candidate's staging step (`git add -u -- .`, #3993). A fixed
// LocalGitCommandTimeout starves that step on a repository whose tracked-path
// count is large enough to make the walk I/O-bound rather than CPU-bound on a
// slow filesystem (a WSL translation layer, network storage): every path is
// individually fast, but the full walk is not. The floor keeps every existing
// repository's effective budget unchanged; the per-path rate only ever adds
// time, and StagingCommandTimeoutCeiling caps the product so a wedged walk on
// a very large repository still releases the index lock within a bounded
// window instead of holding the capture for hours. Exported, like the
// timeouts above, as test seams.
var StagingCommandTimeoutFloor = LocalGitCommandTimeout
var StagingCommandTimeoutPerTrackedPath = 25 * time.Millisecond
var StagingCommandTimeoutCeiling = 10 * time.Minute

// stagingCommandTimeout returns the staging step's budget for a repository
// with the given tracked-path count: the floor, or the proportional budget
// when that is larger, clamped to the ceiling.
func stagingCommandTimeout(trackedPaths int) time.Duration {
	budget := StagingCommandTimeoutFloor
	if proportional := time.Duration(trackedPaths) * StagingCommandTimeoutPerTrackedPath; proportional > budget {
		budget = proportional
	}
	if StagingCommandTimeoutCeiling > 0 && budget > StagingCommandTimeoutCeiling {
		budget = StagingCommandTimeoutCeiling
	}
	return budget
}

const (
	defaultGitOutputLimit = 8 << 20
	// defaultGitInventoryLimit bounds `git ls-files` inventories, whose size
	// follows the tracked path count rather than a candidate's content: at
	// roughly 190 bytes per path, 8 MiB refused ordinary repositories near
	// 50k tracked paths (#3498). Consumers materialize the path set anyway.
	defaultGitInventoryLimit = 64 << 20
	defaultGitStderrLimit    = 64 << 10
)

func runGit(ctx context.Context, repo string, extraEnv []string, stdin []byte, args ...string) ([]byte, error) {
	return runGitCaptured(ctx, repo, extraEnv, stdin, defaultGitOutputLimit, false, false, args...)
}

func runGitInventory(ctx context.Context, repo string, args ...string) ([]byte, error) {
	return runGitInventoryWithEnv(ctx, repo, nil, args...)
}

func runGitInventoryWithEnv(ctx context.Context, repo string, extraEnv []string, args ...string) ([]byte, error) {
	return runGitCaptured(ctx, repo, extraEnv, nil, defaultGitInventoryLimit, false, true, args...)
}

func runGitIsolated(ctx context.Context, repo string, extraEnv []string, stdin []byte, args ...string) ([]byte, error) {
	return runGitCaptured(ctx, repo, extraEnv, stdin, defaultGitOutputLimit, true, false, args...)
}

func runGitLimited(ctx context.Context, repo string, extraEnv []string, stdin []byte, outputLimit int, args ...string) ([]byte, error) {
	if outputLimit <= 0 {
		return nil, &GitOutputLimitError{Args: append([]string{}, args...), Limit: outputLimit}
	}
	return runGitCaptured(ctx, repo, extraEnv, stdin, outputLimit, true, false, args...)
}

func runGitCaptured(ctx context.Context, repo string, extraEnv []string, stdin []byte, outputLimit int, isolateConfig, rejectStderr bool, args ...string) ([]byte, error) {
	output, _, err := runGitCapturedRange(ctx, repo, extraEnv, stdin, 0, outputLimit, isolateConfig, rejectStderr, true, args...)
	return output, err
}

// runGitDiscardOutput runs a Git command whose stdout/stderr the caller does
// not read at all: it never rejects on overflow, so a command that
// incidentally emits more than the shared capture buffers hold (thousands of
// tracked paths each triggering a CRLF or embedded-repository warning on
// `git add -u -- .`, #3993) fails only on its actual exit code, never on
// buffered-output size nobody downstream inspects. timeout overrides the
// standard local/remote selection when positive.
func runGitDiscardOutput(ctx context.Context, repo string, extraEnv []string, stdin []byte, timeout time.Duration, args ...string) error {
	_, _, err := runGitCapturedRangeWithTimeout(ctx, repo, extraEnv, stdin, 0, defaultGitOutputLimit, false, false, false, timeout, args...)
	return err
}

func runGitCapturedRange(ctx context.Context, repo string, extraEnv []string, stdin []byte, outputOffset, outputLimit int, isolateConfig, rejectStderr, rejectOverflow bool, args ...string) ([]byte, int, error) {
	return runGitCapturedRangeWithTimeout(ctx, repo, extraEnv, stdin, outputOffset, outputLimit, isolateConfig, rejectStderr, rejectOverflow, 0, args...)
}

// GitConfigIsolationArgs returns Git global options that pin configuration
// keys able to name a command (fsmonitor, hooks, credential helpers, the SSH
// command, and the askpass program) and disable transports that run one
// (ext:: helpers and git://, whose core.gitProxy names a command). The
// protocol allowlist denies every transport name not explicitly listed, so a
// candidate's remote.<name>.vcs or a url.<helper>::... insteadOf rewrite
// cannot reach an arbitrary git-remote-<name> helper. Command-line -c entries
// take precedence over a candidate repository's local .git/config, so those
// keys cannot run code during review Git invocations (issue #6053).
// Callers that invoke Git directly against a candidate repository prepend
// these options before the subcommand. Patch-producing diff calls already pass
// --no-ext-diff, so a repo-local diff.external driver cannot run there either.
//
// This variant serves local review commands. Review commands that talk to a
// remote (ls-remote) use remoteGitConfigIsolationArgs instead so the user's
// own credential helper and SSH command keep working for private remotes.
func GitConfigIsolationArgs() []string {
	return gitConfigIsolationArgs(
		"-c", "credential.helper=",
		"-c", "core.sshCommand=ssh",
		"-c", "core.askPass=",
	)
}

// GitConfigIsolationPrefixArgs returns the global Git options every review
// invocation against a candidate repository starts with: --no-replace-objects
// followed by the config isolation pins. Callers append -C <repo> and the
// subcommand instead of assembling the prefix by hand.
func GitConfigIsolationPrefixArgs() []string {
	return append([]string{"--no-replace-objects"}, GitConfigIsolationArgs()...)
}

// gitConfigIsolationArgs merges the shared config isolation pins (fsmonitor,
// hooks and protocol allowlist) with the identity options for the keys that
// name credential and SSH commands. Command-line -c entries are applied after
// every config file, so the identity options win over repository config.
func gitConfigIsolationArgs(identity ...string) []string {
	args := []string{
		"-c", "core.fsmonitor=false",
		"-c", "core.hooksPath=" + os.DevNull,
	}
	args = append(args, identity...)
	args = append(args,
		"-c", "protocol.ext.allow=never",
		"-c", "protocol.git.allow=never",
		"-c", "protocol.allow=never",
		"-c", "protocol.http.allow=always",
		"-c", "protocol.https.allow=always",
		"-c", "protocol.ssh.allow=always",
		"-c", "protocol.file.allow=always",
	)
	return args
}

// remoteIdentityConfigKey reports whether a Git config key names a credential
// helper or another command a remote query could run: credential.helper, the
// URL-scoped credential.<url>.helper form, core.sshCommand and core.askPass.
func remoteIdentityConfigKey(key string) bool {
	lower := strings.ToLower(key)
	if lower == "core.sshcommand" || lower == "core.askpass" || lower == "credential.helper" {
		return true
	}
	return strings.HasPrefix(lower, "credential.") && strings.HasSuffix(lower, ".helper")
}

type gitConfigEntry struct {
	scope string
	key   string
	value string
}

// gitConfigEntries lists every Git config entry with its scope so review
// remote queries can tell the user's own system/global configuration from a
// candidate repository's local configuration. `config --show-scope --list -z`
// emits the scope and the key/value record as alternating NUL-terminated
// fields, with the key and value separated by a newline. It runs as a direct
// Git child with its own local timeout bound so the remote command it
// precedes keeps its remote command setup and timeout budget intact.
func gitConfigEntries(ctx context.Context, repo string, extraEnv []string, isolateConfig bool) ([]gitConfigEntry, error) {
	commandContext, cancel := context.WithTimeout(ctx, LocalGitCommandTimeout)
	defer cancel()
	command := exec.CommandContext(commandContext, "git", "--no-replace-objects", "-C", repo, "config", "--show-scope", "--list", "-z")
	command.WaitDelay = gitCommandWaitDelay
	command.Env = sanitizedGitEnvironmentForRun(os.Environ(), extraEnv, isolateConfig)
	output, err := command.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return nil, fmt.Errorf("read Git config scopes: %w: %s", err, strings.TrimSpace(string(exitErr.Stderr)))
		}
		return nil, fmt.Errorf("read Git config scopes: %w", err)
	}
	fields := bytes.Split(output, []byte{0})
	entries := make([]gitConfigEntry, 0, len(fields)/2)
	for i := 0; i+1 < len(fields); i += 2 {
		scope := string(fields[i])
		key, value, _ := strings.Cut(string(fields[i+1]), "\n")
		entries = append(entries, gitConfigEntry{scope: scope, key: key, value: value})
	}
	return entries, nil
}

// remoteGitConfigIsolationArgs returns the config isolation options for a
// review Git command that talks to a remote (ls-remote). Remote queries must
// keep the user's own system/global credential helper, SSH command and askpass
// setting working so private remotes still authenticate. Those keys are left
// out of the command-line options so Git reads the user's own config in its
// normal order: copying them would expose their values in the process list and
// a -c entry cannot carry a URL-scoped key whose URL contains '='. A repository
// whose local (or worktree) config sets one of those keys stops the query
// instead of running a repository-selected command or helper.
func remoteGitConfigIsolationArgs(ctx context.Context, repo string, extraEnv []string, isolateConfig bool) ([]string, error) {
	entries, err := gitConfigEntries(ctx, repo, extraEnv, isolateConfig)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if (entry.scope == "local" || entry.scope == "worktree") && remoteIdentityConfigKey(entry.key) {
			return nil, fmt.Errorf("repository local Git config sets %s, which review remote queries refuse", entry.key) // refusal:by-design world-action: the repository must remove its local credential or SSH command override; no review command can edit the candidate repository's local Git config
		}
	}
	return gitConfigIsolationArgs(), nil
}

// runGitCapturedRangeWithTimeout is runGitCapturedRange with an optional
// override for the standard local/remote timeout selection (#3993): a
// positive timeout replaces it, zero keeps the existing selection unchanged
// for every other caller.
func runGitCapturedRangeWithTimeout(ctx context.Context, repo string, extraEnv []string, stdin []byte, outputOffset, outputLimit int, isolateConfig, rejectStderr, rejectOverflow bool, timeoutOverride time.Duration, args ...string) ([]byte, int, error) {
	remote := len(args) > 0 && args[0] == "ls-remote"
	timeout := LocalGitCommandTimeout
	if timeoutOverride > 0 {
		timeout = timeoutOverride
	} else if remote {
		timeout = RemoteGitCommandTimeout
	}
	prefix := GitConfigIsolationPrefixArgs()
	if remote {
		remoteArgs, prefixErr := remoteGitConfigIsolationArgs(ctx, repo, extraEnv, isolateConfig)
		if prefixErr != nil {
			return nil, 0, prefixErr
		}
		prefix = append([]string{"--no-replace-objects"}, remoteArgs...)
	}
	commandContext, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	prefix = append(prefix, "-C", repo)
	command := gitCommandContext(commandContext, "git", append(prefix, args...)...)
	command.Cancel = nil
	command.WaitDelay = gitCommandWaitDelay
	command.Env = sanitizedGitEnvironmentForRun(os.Environ(), extraEnv, isolateConfig)
	if stdin != nil {
		command.Stdin = bytes.NewReader(stdin)
	}
	if outputLimit <= 0 {
		outputLimit = defaultGitOutputLimit
	}
	stdout := &boundedGitOutput{offset: outputOffset, limit: outputLimit}
	stderr := &boundedGitOutput{limit: defaultGitStderrLimit}
	command.Stdout, command.Stderr = stdout, stderr
	started := time.Now()
	release, startErr := gitProcessTreeStarter(command)
	err := startErr
	if err == nil {
		released := make(chan struct{})
		stopRelease := context.AfterFunc(commandContext, func() { _ = release(); close(released) })
		err = command.Wait()
		if stopRelease() {
			_ = release()
		} else {
			<-released
		}
	}
	if err != nil && release != nil && command.ProcessState == nil {
		_ = release()
	}
	if err != nil && command.Process != nil && command.ProcessState == nil {
		_ = command.Process.Kill()
		_ = command.Wait()
	}
	output, diagnostic := stdout.Bytes(), stderr.Bytes()
	if errors.Is(err, exec.ErrWaitDelay) && commandContext.Err() == nil {
		err = nil
	}
	overflow := gitOutputOverflow(args, outputLimit, stdout, stderr, rejectOverflow)
	if err != nil {
		if commandContext.Err() != nil {
			cause := commandContext.Err()
			aggregate := ctx.Err() != nil
			if aggregate {
				cause = ctx.Err()
			}
			return nil, 0, joinGitOutputOverflow(&GitCommandTimeoutError{
				Args: append([]string{}, args...), Timeout: timeout, Remote: remote, Aggregate: aggregate,
				Elapsed: time.Since(started), Cause: cause,
			}, overflow)
		}
		if startErr != nil {
			return nil, 0, joinGitOutputOverflow(&GitProcessControlError{Args: append([]string{}, args...), Cause: startErr}, overflow)
		}
		exitCode := -1
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		}
		return nil, 0, joinGitOutputOverflow(&GitCommandError{
			Args: append([]string{}, args...), ExitCode: exitCode, Remote: remote, Cause: err,
			Output: strings.TrimSpace(string(diagnostic)),
		}, overflow)
	}
	if overflow != nil {
		return nil, 0, overflow
	}
	if rejectStderr && len(diagnostic) != 0 {
		return nil, 0, &GitInventoryDiagnosticsError{Diagnostics: strings.TrimSpace(string(diagnostic))}
	}
	return output, stdout.total, nil
}

func gitOutputOverflow(args []string, outputLimit int, stdout, stderr *boundedGitOutput, rejectOverflow bool) error {
	if !rejectOverflow {
		return nil
	}
	var overflows []error
	// Preserve stream order so errors.As deterministically finds stdout first.
	if stdout.exceeded {
		overflows = append(overflows, &GitOutputLimitError{Args: append([]string{}, args...), Limit: outputLimit, Actual: stdout.total, Entries: stdout.entries})
	}
	if stderr.exceeded {
		overflows = append(overflows, &GitOutputLimitError{Args: append([]string{}, args...), Limit: stderr.limit, Actual: stderr.total})
	}
	if len(overflows) == 1 {
		return overflows[0]
	}
	return errors.Join(overflows...)
}

func joinGitOutputOverflow(err, overflow error) error {
	if overflow == nil {
		return err
	}
	return errors.Join(err, overflow)
}

type boundedGitOutput struct {
	buffer   bytes.Buffer
	offset   int
	limit    int
	exceeded bool
	// total counts every byte the child produced, including the bytes past
	// the limit that are deliberately discarded. Counting is free -- the
	// child is drained regardless -- and it is the only place the true size
	// is ever visible, because nothing downstream retains the discarded tail.
	total int
	// entries counts NUL terminators the same way, so an overflowing
	// inventory can still name how many paths it held.
	entries int
}

func (output *boundedGitOutput) Write(payload []byte) (int, error) {
	written := len(payload)
	start := output.total
	output.total += written
	output.entries += bytes.Count(payload, []byte{0})
	if output.total <= output.offset {
		return written, nil
	}
	payloadOffset := 0
	if start < output.offset {
		payloadOffset = output.offset - start
	}
	payload = payload[payloadOffset:]
	remaining := output.limit - output.buffer.Len()
	if remaining > 0 {
		if remaining > len(payload) {
			remaining = len(payload)
		}
		_, _ = output.buffer.Write(payload[:remaining])
	}
	if len(payload) > remaining {
		output.exceeded = true
	}
	return written, nil
}

func (output *boundedGitOutput) Bytes() []byte { return output.buffer.Bytes() }

func sanitizedGitEnvironment(environment, extra []string) []string {
	return sanitizedGitEnvironmentForRun(environment, extra, false)
}

func sanitizedGitEnvironmentForRun(environment, extra []string, isolateConfig bool) []string {
	unsafe := map[string]struct{}{
		"GIT_ALLOW_PROTOCOL":               {},
		"GIT_ALTERNATE_OBJECT_DIRECTORIES": {},
		"GIT_CEILING_DIRECTORIES":          {},
		"GIT_COMMON_DIR":                   {},
		"GIT_DIR":                          {},
		"GIT_DISCOVERY_ACROSS_FILESYSTEM":  {},
		"GIT_GRAFT_FILE":                   {},
		"GIT_IMPLICIT_WORK_TREE":           {},
		"GIT_INDEX_FILE":                   {},
		"GIT_INTERNAL_SUPER_PREFIX":        {},
		"GIT_ICASE_PATHSPECS":              {},
		"GIT_NAMESPACE":                    {},
		"GIT_LITERAL_PATHSPECS":            {},
		"GIT_GLOB_PATHSPECS":               {},
		"GIT_NOGLOB_PATHSPECS":             {},
		"GIT_NO_REPLACE_OBJECTS":           {},
		"GIT_OBJECT_DIRECTORY":             {},
		"GIT_PREFIX":                       {},
		"GIT_QUARANTINE_PATH":              {},
		"GIT_REPLACE_REF_BASE":             {},
		"GIT_SHALLOW_FILE":                 {},
		"GIT_WORK_TREE":                    {},
	}
	processEssential := map[string]struct{}{
		"COMSPEC": {}, "PATH": {}, "PATHEXT": {}, "SYSTEMDRIVE": {},
		"SYSTEMROOT": {}, "TEMP": {}, "TMP": {}, "TMPDIR": {}, "WINDIR": {},
	}
	result := make([]string, 0, len(environment)+len(extra)+1)
	for _, entry := range environment {
		name, _, _ := strings.Cut(entry, "=")
		canonicalName := strings.ToUpper(name)
		_, remove := unsafe[canonicalName]
		trace := strings.HasPrefix(canonicalName, "GIT_TRACE")
		_, essential := processEssential[canonicalName]
		if isolateConfig {
			if essential && !strings.HasPrefix(canonicalName, "GIT_") {
				result = append(result, entry)
			}
			continue
		}
		if !remove && !trace && canonicalName != "LC_ALL" {
			result = append(result, entry)
		}
	}
	result = append(result, "LC_ALL=C")
	// GIT_ALLOW_PROTOCOL overrides any protocol.<name>.allow in the candidate's
	// .git/config, so a remote.<name>.vcs helper cannot allow itself back in
	// past the protocol.allow=never default in GitConfigIsolationArgs.
	result = append(result, "GIT_ALLOW_PROTOCOL=https:http:ssh:file")
	result = append(result, extra...)
	return result
}
