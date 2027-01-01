package cli

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
	"github.com/gentleman-programming/gentle-ai/v5/internal/reviewtransaction"
)

func TestLegacyExportWithUnreadableCompactState(t *testing.T) {
	reviewEnabledHome(t)
	repo := initReviewCLIRepo(t)
	writeReviewStartCandidate(t, repo, "tracked.txt", "candidate\n", 0o644)
	addPristineLegacyAuthority(t, repo, "legacy")
	compact := atomicCompactStartStore(t, repo, "legacy")
	if err := os.MkdirAll(compact.StatePath(), 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "bundle.json")
	if err := RunReviewBundleExport([]string{"--cwd", repo, "--lineage", "legacy", "--out", path}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if bundle, err := reviewtransaction.ParseChainBundle(readReviewOperationFile(t, path)); err != nil || bundle.LineageID != "legacy" {
		t.Fatalf("legacy bundle: %q %v", bundle.LineageID, err)
	}
}

func TestFirstDispatch(t *testing.T) {
	for _, route := range []string{"materialize", "lens-context", "export", "opencode", "input", "disabled"} {
		t.Run(route, func(t *testing.T) {
			reviewEnabledHome(t)
			t.Setenv(reviewPiHostRelayContractEnvironment, reviewPiHostRelayContract)
			repo := initReviewCLIRepo(t)
			writeReviewStartCandidate(t, repo, "internal/auth/session.go", "package auth\n", 0o644)
			started := runNegotiatedReviewStartWith(t, repo, "first-dispatch", "--agent", "pi")
			store, before := loadOpenCodeRelayAuthority(t, repo, started.LineageID)
			if len(started.SelectedLenses) < 2 || before.State.ReviewerDispatch != "unissued" {
				t.Fatal("expected a fresh multi-lens Pi review")
			}
			binding := piHostRelayCaptureBinding(t, repo, []string{"--repository-context", started.RepositoryContext.Handle}, before)
			materialize := append(slices.Clone(binding), "--agent", "pi", "--materialize=true")
			lens := lensContextArgv(binding, started.SelectedLenses[0])
			path := filepath.Join(t.TempDir(), "bundle.json")
			export := []string{"--cwd", repo, "--lineage", started.LineageID, "--out", path}
			if err := RunReviewCaptureResult(append(slices.Clone(binding), "--preflight"), io.Discard); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			if route == "disabled" {
				disableReviewForClone(t, repo)
				if RunReviewCaptureResult(materialize, &out) == nil || RunReviewLensContext(lens, &out) == nil || RunReviewBundleExport(export, &out) == nil || out.Len() != 0 {
					t.Fatal("frozen store released a task or bundle")
				}
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Fatalf("frozen export: %v", err)
				}
			}
			if got, err := store.Load(); err != nil || got.Revision != before.Revision {
				t.Fatalf("probe or refusal changed authority: %s %v", got.Revision, err)
			}
			if route == "disabled" {
				return
			}
			var err error
			switch route {
			case "materialize":
				err = RunReviewCaptureResult(materialize, &out)
			case "lens-context":
				err = RunReviewLensContext(lens, &out)
			case "export":
				err = RunReviewBundleExport(export, &out)
			case "input":
				raw := admittedReviewerPayloadForTest(t, repo, before, started.SelectedLenses[0], 0)
				err = RunReviewCaptureResult(append(binding, "--agent", "pi", "--input", writeReviewCLIRawInput(t, raw)), &out)
			case "opencode":
				_, status := openCodeSealedStatus(t, repo, started.LineageID, model.AgentOpenCode)
				input := openCodeSealedCollectInput(t, status)
				relay := startOpenCodeTransportRelay(t, repo, openCodeTransportEnvelope{Schema: openCodeReviewTransportSchema, Operation: "start", Prompt: input.ProviderTask.Prompt})
				defer relay.complete(openCodeTransportEnvelope{Schema: openCodeReviewTransportSchema, Operation: "complete", Nonce: relay.prompt.Nonce, Error: "failed"})
			}
			if err != nil {
				t.Fatal(err)
			}
			after, err := store.Load()
			if err != nil || after.State.ReviewerDispatch != "issued" || after.Revision == before.Revision || after.State.CapturePhaseRevision != before.State.CapturePhaseRevision {
				t.Fatalf("missing dispatch or changed phase: %s %v", after.Revision, err)
			}
			var again bytes.Buffer
			if err := RunReviewCaptureResult(materialize, &again); err != nil || again.Len() == 0 {
				t.Fatalf("reuse binding: %v", err)
			}
			if (route == "materialize" || route == "lens-context") && !bytes.Equal(out.Bytes(), again.Bytes()) {
				t.Fatal("task bytes changed")
			}
			for _, sibling := range started.SelectedLenses[1:] {
				lensContextBlock(t, binding, sibling)
			}
			if got, err := store.Load(); err != nil || got.Revision != after.Revision {
				t.Fatalf("reissued: %s %v", got.Revision, err)
			}
		})
	}
}
