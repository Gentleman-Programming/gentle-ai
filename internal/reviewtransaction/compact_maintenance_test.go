package reviewtransaction

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMaintenancePreparedAudit(t *testing.T) {
	for _, phase := range []string{compactReclaimPhasePrepared, compactReclaimPhaseCommitted} {
		t.Run(phase+"/replacement", func(t *testing.T) { checkInterruptedMarker(t, phase, "replacement") })
		t.Run(phase+"/audit", func(t *testing.T) { checkInterruptedMarker(t, phase, "audit") })
	}
	t.Run("collision", func(t *testing.T) { checkInterruptedMarker(t, compactReclaimPhaseCommitted, "collision") })
	t.Run("published", func(t *testing.T) { checkInterruptedMarker(t, "published", "audit") })
	t.Run("cancel", func(t *testing.T) { checkInterruptedMarker(t, compactReclaimPhasePrepared, "cancel") })
}

func checkInterruptedMarker(t *testing.T, boundary, change string) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	repo := initSnapshotRepo(t)
	dir := compactAtomicStartStore(t, repo, "interrupted").Dir
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	authorize := func(context.Context, string) error { return nil }
	offer, err := CompactMaintenance(ctx, repo, "interrupted", "", authorize)
	if err != nil || offer.Binding == "" {
		t.Fatalf("offer: %+v %v", offer, err)
	}
	hook := compactReclaimPhaseHook
	defer func() { compactReclaimPhaseHook = hook }()
	var marker string
	want := ErrConcurrentUpdate
	expected, err := os.Stat(dir)
	compactReclaimPhaseHook = func(_ context.Context, phase string, r CompactReclaimRecord) error {
		if phase != boundary {
			return nil
		}
		marker = r.QuarantinePath
		switch change {
		case "collision":
			return os.WriteFile(filepath.Join(marker, "logical-committed.json"), []byte("existing"), 0600)
		case "cancel":
			want = context.Canceled
			cancel()
		case "audit":
			name := "logical-prepared.json"
			if phase == "published" {
				name = "logical-committed.json"
			}
			return os.WriteFile(filepath.Join(marker, name), []byte(`{"status":"prepared"}`), 0600)
		case "replacement":
			if err := os.Rename(dir, filepath.Join(filepath.Dir(filepath.Dir(dir)), "old")); err != nil {
				return err
			}
			if err := os.Mkdir(dir, 0755); err != nil {
				return err
			}
			expected, err = os.Stat(dir)
		}
		return err
	}
	probe := probeExistingStoreLock
	probeExistingStoreLock = func(file *os.File) (bool, error) {
		t.Errorf("unexpected probe of owned lock %s", file.Name())
		return false, ErrConcurrentUpdate
	}
	got, err := CompactMaintenance(ctx, repo, "interrupted", offer.Binding, authorize)
	probeExistingStoreLock = probe
	final := filepath.Join(marker, "logical-committed.json")
	if change == "collision" || boundary == "published" {
		if err == nil || !strings.Contains(err.Error(), "publication uncertain") || got.Record != nil {
			t.Fatalf("expected uncertainty: %+v %v", got, err)
		}
		content, err := os.ReadFile(final)
		expected := "existing"
		if boundary == "published" {
			expected = `{"status":"prepared"}`
		}
		if err != nil || string(content) != expected {
			t.Fatalf("unexpected final: %s %v", content, err)
		}
	} else if !errors.Is(err, want) || got.Record == nil || got.Record.Status != CompactReclaimPrepared {
		t.Fatalf("expected prepared refusal: %+v %v", got, err)
	} else if _, err := os.Lstat(final); !os.IsNotExist(err) {
		t.Fatalf("published committed evidence on prepared refusal: %v", err)
	}
	if live, err := os.Stat(dir); err != nil || !os.SameFile(expected, live) {
		t.Fatal("source lost")
	}
	if replay, err := CompactMaintenance(t.Context(), repo, "interrupted", offer.Binding, authorize); err != nil || replay.Operation != "none" {
		t.Fatalf("retried interrupted marker: %+v %v", replay, err)
	}
	data, err := os.ReadFile(filepath.Join(marker, "logical-prepared.json"))
	var audit CompactReclaimRecord
	if err != nil || json.Unmarshal(data, &audit) != nil || audit.Status != CompactReclaimPrepared {
		t.Fatalf("audit: %s %v", data, err)
	}
}
