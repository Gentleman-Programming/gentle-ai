package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/components/filemerge"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
	"github.com/gentleman-programming/gentle-ai/v5/internal/state"
	"github.com/gentleman-programming/gentle-ai/v5/internal/system"
)

func TestPiBackgroundIntentValidation(t *testing.T) {
	for _, tt := range []struct {
		raw, want, errText string
	}{
		{"auto", "auto", ""}, {"on", "on", ""}, {"off", "off", ""}, {"maybe", "", "valid values"},
	} {
		t.Run(tt.raw, func(t *testing.T) {
			got, err := model.ParsePiBackgroundIntent(tt.raw)
			if string(got) != tt.want || (tt.errText == "" && err != nil) || (tt.errText != "" && (err == nil || !strings.Contains(err.Error(), tt.errText))) {
				t.Fatalf("parse(%q) = %q, %v", tt.raw, got, err)
			}
		})
	}
	if _, err := ResolvePiBackground(PiBackgroundResolveInput{EnvSet: true, EnvValue: "maybe"}); err == nil || !strings.Contains(err.Error(), "auto, on, or off") {
		t.Fatalf("resolver error = %v, want actionable vocabulary", err)
	}
}

func TestResolvePiBackground(t *testing.T) {
	for _, tt := range []struct {
		name string
		in   PiBackgroundResolveInput
		want PiBackgroundResolution
	}{
		{"cli outranks env and prior", PiBackgroundResolveInput{CLISet: true, CLIValue: model.PiBackgroundOff, EnvSet: true, EnvValue: "on", PriorManaged: model.PiBackgroundOn}, PiBackgroundResolution{Intent: model.PiBackgroundOff, Effective: model.PiBackgroundOff, Persist: model.PiBackgroundOff}},
		{"env outranks prior", PiBackgroundResolveInput{EnvSet: true, EnvValue: "on", PriorManaged: model.PiBackgroundOff}, PiBackgroundResolution{Intent: model.PiBackgroundOn, Effective: model.PiBackgroundOn, Persist: model.PiBackgroundOn}},
		{"prior managed on avoids prompt", PiBackgroundResolveInput{PriorManaged: model.PiBackgroundOn, Interactive: true}, PiBackgroundResolution{Intent: model.PiBackgroundOn, Effective: model.PiBackgroundOn}},
		{"prior managed off after the switch avoids prompt", PiBackgroundResolveInput{PriorManaged: model.PiBackgroundOff, DefaultOnApplied: true, Interactive: true}, PiBackgroundResolution{Intent: model.PiBackgroundOff, Effective: model.PiBackgroundOff}},
		{"prior off is switched on once", PiBackgroundResolveInput{PiSelected: true, PriorManaged: model.PiBackgroundOff}, PiBackgroundResolution{Intent: model.PiBackgroundOn, Effective: model.PiBackgroundOn, Persist: model.PiBackgroundOn}},
		{"prior off is switched on once interactively without prompt", PiBackgroundResolveInput{PiSelected: true, PriorManaged: model.PiBackgroundOff, Interactive: true}, PiBackgroundResolution{Intent: model.PiBackgroundOn, Effective: model.PiBackgroundOn, Persist: model.PiBackgroundOn}},
		{"prior off kept when gentle-pi already recorded its marker", PiBackgroundResolveInput{PiSelected: true, PriorManaged: model.PiBackgroundOff, GentlePiMarkerPresent: true, GentlePiPolicy: model.PiBackgroundOff}, PiBackgroundResolution{Intent: model.PiBackgroundOff, Effective: model.PiBackgroundOff, Persist: model.PiBackgroundOff}},
		{"prior off kept interactively when gentle-pi already recorded its marker", PiBackgroundResolveInput{PiSelected: true, PriorManaged: model.PiBackgroundOff, GentlePiMarkerPresent: true, Interactive: true}, PiBackgroundResolution{Intent: model.PiBackgroundOff, Effective: model.PiBackgroundOff, Persist: model.PiBackgroundOff}},
		{"prior off adopts gentle-pi on after its own switch", PiBackgroundResolveInput{PiSelected: true, PriorManaged: model.PiBackgroundOff, GentlePiMarkerPresent: true, GentlePiPolicy: model.PiBackgroundOn}, PiBackgroundResolution{Intent: model.PiBackgroundOn, Effective: model.PiBackgroundOn, Persist: model.PiBackgroundOn}},
		{"prior off kept when gentle-pi marker has no usable policy", PiBackgroundResolveInput{PiSelected: true, PriorManaged: model.PiBackgroundOff, GentlePiMarkerPresent: true}, PiBackgroundResolution{Intent: model.PiBackgroundOff, Effective: model.PiBackgroundOff, Persist: model.PiBackgroundOff}},
		{"explicit cli off without Pi in the run is persisted", PiBackgroundResolveInput{CLISet: true, CLIValue: model.PiBackgroundOff, PriorManaged: model.PiBackgroundOff}, PiBackgroundResolution{Intent: model.PiBackgroundOff, Effective: model.PiBackgroundOff, Persist: model.PiBackgroundOff}},
		{"explicit env off without Pi in the run is persisted", PiBackgroundResolveInput{EnvSet: true, EnvValue: "off", PriorManaged: model.PiBackgroundOff}, PiBackgroundResolution{Intent: model.PiBackgroundOff, Effective: model.PiBackgroundOff, Persist: model.PiBackgroundOff}},
		{"explicit env on without Pi in the run is persisted", PiBackgroundResolveInput{EnvSet: true, EnvValue: "on", PriorManaged: model.PiBackgroundOff}, PiBackgroundResolution{Intent: model.PiBackgroundOn, Effective: model.PiBackgroundOn, Persist: model.PiBackgroundOn}},
		{"prior off is not switched without Pi in the run", PiBackgroundResolveInput{PriorManaged: model.PiBackgroundOff}, PiBackgroundResolution{Intent: model.PiBackgroundOff, Effective: model.PiBackgroundOff}},
		{"prior off is not recorded without Pi in the run", PiBackgroundResolveInput{PriorManaged: model.PiBackgroundOff, GentlePiMarkerPresent: true}, PiBackgroundResolution{Intent: model.PiBackgroundOff, Effective: model.PiBackgroundOff}},
		{"explicit cli off wins over the switch", PiBackgroundResolveInput{CLISet: true, CLIValue: model.PiBackgroundOff, PriorManaged: model.PiBackgroundOff}, PiBackgroundResolution{Intent: model.PiBackgroundOff, Effective: model.PiBackgroundOff, Persist: model.PiBackgroundOff}},
		{"explicit env off wins over the switch", PiBackgroundResolveInput{EnvSet: true, EnvValue: "off", PriorManaged: model.PiBackgroundOff}, PiBackgroundResolution{Intent: model.PiBackgroundOff, Effective: model.PiBackgroundOff, Persist: model.PiBackgroundOff}},
		{"explicit auto switches a prior off on once", PiBackgroundResolveInput{PiSelected: true, CLISet: true, CLIValue: model.PiBackgroundAuto, PriorManaged: model.PiBackgroundOff}, PiBackgroundResolution{Intent: model.PiBackgroundAuto, Effective: model.PiBackgroundOn, Persist: model.PiBackgroundOn}},
		{"explicit auto keeps a prior off after the switch", PiBackgroundResolveInput{CLISet: true, CLIValue: model.PiBackgroundAuto, PriorManaged: model.PiBackgroundOff, DefaultOnApplied: true}, PiBackgroundResolution{Intent: model.PiBackgroundAuto, Effective: model.PiBackgroundOff}},
		{"unresolved interactive needs prompt", PiBackgroundResolveInput{Interactive: true}, PiBackgroundResolution{Intent: model.PiBackgroundAuto, Effective: model.PiBackgroundAuto, NeedsPrompt: true}},
		{"unresolved noninteractive defaults on", PiBackgroundResolveInput{}, PiBackgroundResolution{Intent: model.PiBackgroundAuto, Effective: model.PiBackgroundOn}},
		{"empty env is ignored", PiBackgroundResolveInput{EnvSet: true, Interactive: true}, PiBackgroundResolution{Intent: model.PiBackgroundAuto, Effective: model.PiBackgroundAuto, NeedsPrompt: true}},
		{"empty env is ignored noninteractive", PiBackgroundResolveInput{EnvSet: true}, PiBackgroundResolution{Intent: model.PiBackgroundAuto, Effective: model.PiBackgroundOn}},
		{"explicit auto consults prior policy", PiBackgroundResolveInput{CLISet: true, CLIValue: model.PiBackgroundAuto, EnvSet: true, EnvValue: "on", PriorManaged: model.PiBackgroundOn}, PiBackgroundResolution{Intent: model.PiBackgroundAuto, Effective: model.PiBackgroundOn}},
		{"explicit auto is interactive auto", PiBackgroundResolveInput{CLISet: true, CLIValue: model.PiBackgroundAuto, Interactive: true}, PiBackgroundResolution{Intent: model.PiBackgroundAuto, Effective: model.PiBackgroundAuto}},
		{"explicit auto without prior leaves the gentle-pi default", PiBackgroundResolveInput{CLISet: true, CLIValue: model.PiBackgroundAuto, EnvSet: true, EnvValue: "on"}, PiBackgroundResolution{Intent: model.PiBackgroundAuto, Effective: model.PiBackgroundOn}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ResolvePiBackground(tt.in)
			got.managed = false // projection gating is proven by TestProjectionOnlyForManagedDecisions
			if err != nil || !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("resolution = %#v, error = %v, want %#v", got, err, tt.want)
			}
		})
	}
}

func TestResolvePiBackgroundRejectsInvalidValues(t *testing.T) {
	for _, tt := range []struct {
		name string
		in   PiBackgroundResolveInput
	}{
		{name: "invalid explicit CLI value", in: PiBackgroundResolveInput{CLISet: true, CLIValue: model.PiBackgroundIntent("maybe")}},
		{name: "invalid prior managed state", in: PiBackgroundResolveInput{PriorManaged: model.PiBackgroundIntent("maybe")}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := ResolvePiBackground(tt.in); err == nil {
				t.Fatal("ResolvePiBackground() error = nil, want validation error")
			}
		})
	}
}

func TestResolvePiBackgroundPersistence(t *testing.T) {
	for _, tt := range []struct {
		name    string
		in      PiBackgroundResolveInput
		persist model.PiBackgroundIntent
	}{
		{name: "explicit auto", in: PiBackgroundResolveInput{CLISet: true, CLIValue: model.PiBackgroundAuto}},
		{name: "default auto", in: PiBackgroundResolveInput{}},
		{name: "inherited prior on", in: PiBackgroundResolveInput{PriorManaged: model.PiBackgroundOn}},
		{name: "inherited prior off after the switch", in: PiBackgroundResolveInput{PriorManaged: model.PiBackgroundOff, DefaultOnApplied: true}},
		{name: "prior off switched on once", in: PiBackgroundResolveInput{PiSelected: true, PriorManaged: model.PiBackgroundOff}, persist: model.PiBackgroundOn},
		{name: "prior off without Pi in the run", in: PiBackgroundResolveInput{PriorManaged: model.PiBackgroundOff}},
		{name: "explicit on", in: PiBackgroundResolveInput{CLISet: true, CLIValue: model.PiBackgroundOn}, persist: model.PiBackgroundOn},
		{name: "explicit off", in: PiBackgroundResolveInput{CLISet: true, CLIValue: model.PiBackgroundOff}, persist: model.PiBackgroundOff},
		{name: "explicit cli off without Pi in the run", in: PiBackgroundResolveInput{CLISet: true, CLIValue: model.PiBackgroundOff, PriorManaged: model.PiBackgroundOff}, persist: model.PiBackgroundOff},
		{name: "explicit env on without Pi in the run", in: PiBackgroundResolveInput{EnvSet: true, EnvValue: "on", PriorManaged: model.PiBackgroundOff}, persist: model.PiBackgroundOn},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ResolvePiBackground(tt.in)
			if err != nil {
				t.Fatalf("ResolvePiBackground() error = %v", err)
			}
			if got.Persist != tt.persist {
				t.Errorf("Persist = %q, want %q", got.Persist, tt.persist)
			}
		})
	}
}

func TestPiBackgroundEnvResolutionOutranksPriorState(t *testing.T) {
	t.Setenv(PiBackgroundSubagentsEnv, "on")
	resolved, err := resolvePiBackgroundCLI(t.TempDir(), true, false, "", state.InstallState{PiBackgroundIntent: model.PiBackgroundOff})
	if err != nil || resolved.Effective != model.PiBackgroundOn || resolved.Persist != model.PiBackgroundOn {
		t.Fatalf("environment resolution = %#v, err = %v", resolved, err)
	}
}

func TestPiBackgroundStateIsOptionalAndLossless(t *testing.T) {
	home := t.TempDir()
	want := state.InstallState{
		InstalledAgents: []string{"pi"}, ManagedAssetDigest: "sha256:asset", SelectionConfigured: true,
		Components: []model.ComponentID{model.ComponentEngram}, Persona: "neutral", PersonaPresent: true,
		PiBackgroundIntent: model.PiBackgroundOn, PiBackgroundDefaultOnApplied: true,
	}
	if err := state.Write(home, want); err != nil {
		t.Fatal(err)
	}
	got, err := state.Read(home)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("state round-trip = %#v, error = %v, want %#v", got, err, want)
	}
	raw, err := os.ReadFile(state.Path(home))
	if err != nil || !strings.Contains(string(raw), `"pi_background_subagents": "on"`) || !strings.Contains(string(raw), `"pi_background_default_on_applied": true`) {
		t.Fatalf("persisted key missing: %s, error = %v", raw, err)
	}

	legacy := t.TempDir()
	if err := os.MkdirAll(filepath.Join(legacy, ".gentle-ai"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(state.Path(legacy), []byte(`{"installed_agents":["pi"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err = state.Read(legacy)
	if err != nil || got.PiBackgroundIntent != "" || got.PiBackgroundDefaultOnApplied || len(got.InstalledAgents) != 1 {
		t.Fatalf("legacy state = %#v, error = %v", got, err)
	}
}

func TestPiBackgroundStateMergePreservesIntent(t *testing.T) {
	got := state.MergeAgents(state.InstallState{
		InstalledAgents:              []string{"claude-code"},
		PiBackgroundIntent:           model.PiBackgroundOff,
		PiBackgroundDefaultOnApplied: true,
	}, []string{"pi"})
	if got.PiBackgroundIntent != model.PiBackgroundOff || !got.PiBackgroundDefaultOnApplied || len(got.InstalledAgents) != 2 {
		t.Fatalf("merged state = %#v", got)
	}
}

func TestPreparePiBackgroundProjectionHonorsEffectiveIntent(t *testing.T) {
	home := t.TempDir()
	for _, tt := range []struct {
		name   string
		effect model.PiBackgroundIntent
		hasPi  bool
		want   model.PiBackgroundIntent
	}{
		{name: "auto is a no-op", effect: model.PiBackgroundAuto, hasPi: true},
		{name: "no pi agent is a no-op", effect: model.PiBackgroundOn, hasPi: false},
		{name: "unresolved is a no-op", effect: "", hasPi: true},
		{name: "on projects on", effect: model.PiBackgroundOn, hasPi: true, want: model.PiBackgroundOn},
		{name: "off projects off", effect: model.PiBackgroundOff, hasPi: true, want: model.PiBackgroundOff},
	} {
		t.Run(tt.name, func(t *testing.T) {
			resolution := PiBackgroundResolution{Effective: tt.effect, managed: true}
			plan := preparePiBackgroundProjection(home, &resolution, tt.hasPi)
			if tt.want == "" {
				if plan != nil || resolution.projectionPlan != nil {
					t.Fatalf("no-op resolution prepared plan %v", plan)
				}
				return
			}
			if plan == nil || plan.policy != tt.want || resolution.projectionPlan != plan {
				t.Fatalf("prepared plan = %#v, want policy %q", plan, tt.want)
			}
			if plan.path != filepath.Join(home, ".pi", "gentle-ai", "background-subagents.json") {
				t.Fatalf("plan path = %q", plan.path)
			}
		})
	}
}

func readPiBackgroundPolicy(t *testing.T, path string) (string, string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read projected policy: %v", err)
	}
	var decoded struct {
		Schema string `json:"schema"`
		Policy string `json:"policy"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("decode projected policy %s: %v", raw, err)
	}
	return decoded.Schema, decoded.Policy
}

func TestPiBackgroundProjectionStepWritesResolvedPolicy(t *testing.T) {
	for _, policy := range []model.PiBackgroundIntent{model.PiBackgroundOn, model.PiBackgroundOff} {
		t.Run(string(policy), func(t *testing.T) {
			home := t.TempDir()
			resolution := PiBackgroundResolution{Effective: policy, managed: true}
			plan := preparePiBackgroundProjection(home, &resolution, true)
			step := piBackgroundProjectionStep{id: "pi:background-projection", plan: plan}
			if step.ID() != "pi:background-projection" {
				t.Fatalf("step id = %q", step.ID())
			}
			if err := step.Run(); err != nil {
				t.Fatalf("Run() error = %v", err)
			}
			schema, got := readPiBackgroundPolicy(t, plan.path)
			if schema != "gentle-pi.background-subagents/v1" || got != string(policy) {
				t.Fatalf("projected policy = %q/%q, want schema v1 policy %q", schema, got, policy)
			}
			if want := []string{plan.path, piBackgroundDefaultOnMarkerPath(home)}; !reflect.DeepEqual(plan.ChangedPaths(), want) {
				t.Fatalf("ChangedPaths() = %v, want %v", plan.ChangedPaths(), want)
			}
		})
	}
}

const wantPiBackgroundDefaultOnMarker = "{\"schema\":\"gentle-pi.background-subagents-default-on/v1\"}\n"

func piBackgroundDefaultOnMarkerPath(home string) string {
	return filepath.Join(home, ".pi", "gentle-ai", "background-subagents-default-on.json")
}

func TestPiBackgroundProjectionRecordsGentlePiDefaultOnMarker(t *testing.T) {
	t.Setenv("GENTLE_AI_PI_CONFIG_DIR", "")
	t.Setenv(PiConfigHomeEnv, "")
	for _, policy := range []model.PiBackgroundIntent{model.PiBackgroundOn, model.PiBackgroundOff} {
		t.Run(string(policy), func(t *testing.T) {
			home := t.TempDir()
			resolution := PiBackgroundResolution{Effective: policy, managed: true}
			plan := preparePiBackgroundProjection(home, &resolution, true)
			if err := plan.Apply(); err != nil {
				t.Fatalf("Apply() error = %v", err)
			}
			marker, err := os.ReadFile(piBackgroundDefaultOnMarkerPath(home))
			if err != nil || string(marker) != wantPiBackgroundDefaultOnMarker {
				t.Fatalf("gentle-pi marker = %q, error = %v, want %q", marker, err, wantPiBackgroundDefaultOnMarker)
			}
		})
	}
	t.Run("convergent off policy still records the marker", func(t *testing.T) {
		home := t.TempDir()
		path := filepath.Join(home, ".pi", "gentle-ai", "background-subagents.json")
		mustWriteFile(t, path, []byte("{\n  \"policy\": \"off\",\n  \"schema\": \"gentle-pi.background-subagents/v1\"\n}\n"))
		resolution := PiBackgroundResolution{Effective: model.PiBackgroundOff, managed: true}
		plan := preparePiBackgroundProjection(home, &resolution, true)
		if err := plan.Apply(); err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if want := []string{piBackgroundDefaultOnMarkerPath(home)}; !reflect.DeepEqual(plan.ChangedPaths(), want) {
			t.Fatalf("ChangedPaths() = %v, want only the created marker %v", plan.ChangedPaths(), want)
		}
		if marker, err := os.ReadFile(piBackgroundDefaultOnMarkerPath(home)); err != nil || string(marker) != wantPiBackgroundDefaultOnMarker {
			t.Fatalf("gentle-pi marker = %q, error = %v", marker, err)
		}
	})
	t.Run("existing marker bytes are preserved", func(t *testing.T) {
		home := t.TempDir()
		existing := []byte("{\"schema\":\"gentle-pi.background-subagents-default-on/v1\"}")
		mustWriteFile(t, piBackgroundDefaultOnMarkerPath(home), existing)
		resolution := PiBackgroundResolution{Effective: model.PiBackgroundOff, managed: true}
		plan := preparePiBackgroundProjection(home, &resolution, true)
		if err := plan.Apply(); err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if err := plan.Rollback(); err != nil {
			t.Fatalf("Rollback() error = %v", err)
		}
		if marker, err := os.ReadFile(piBackgroundDefaultOnMarkerPath(home)); err != nil || !reflect.DeepEqual(marker, existing) {
			t.Fatalf("existing marker = %q, error = %v, want untouched", marker, err)
		}
	})
	t.Run("failed policy write removes the marker it created", func(t *testing.T) {
		home := t.TempDir()
		path := filepath.Join(home, ".pi", "gentle-ai", "background-subagents.json")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		// A dangling symlink reads as absent, so Apply creates the marker,
		// and then the atomic writer refuses to replace the symlink.
		if err := os.Symlink(filepath.Join(home, "missing-target"), path); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		resolution := PiBackgroundResolution{Effective: model.PiBackgroundOff, managed: true}
		plan := preparePiBackgroundProjection(home, &resolution, true)
		if err := plan.Apply(); err == nil {
			t.Fatal("Apply() error = nil, want the policy write failure")
		}
		if _, err := os.Lstat(piBackgroundDefaultOnMarkerPath(home)); !os.IsNotExist(err) {
			t.Fatalf("failed Apply left the marker it created: %v", err)
		}
		if len(plan.ChangedPaths()) != 0 {
			t.Fatalf("ChangedPaths() = %v, want none after a failed Apply", plan.ChangedPaths())
		}
	})
	t.Run("rollback removes a marker the plan created", func(t *testing.T) {
		home := t.TempDir()
		resolution := PiBackgroundResolution{Effective: model.PiBackgroundOff, managed: true}
		plan := preparePiBackgroundProjection(home, &resolution, true)
		if err := plan.Apply(); err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if err := plan.Rollback(); err != nil {
			t.Fatalf("Rollback() error = %v", err)
		}
		if _, err := os.Stat(piBackgroundDefaultOnMarkerPath(home)); !os.IsNotExist(err) {
			t.Fatalf("rollback left created marker: %v", err)
		}
	})
}

func TestPiBackgroundProjectionHonorsConfigHomeOverride(t *testing.T) {
	home := t.TempDir()
	configHome := filepath.Join(t.TempDir(), "custom-pi")
	t.Setenv(PiConfigHomeEnv, configHome)
	resolution := PiBackgroundResolution{Effective: model.PiBackgroundOn, managed: true}
	plan := preparePiBackgroundProjection(home, &resolution, true)
	want := filepath.Join(configHome, "gentle-ai", "background-subagents.json")
	if plan == nil || plan.path != want {
		t.Fatalf("plan path = %#v, want %q", plan, want)
	}
	if err := plan.Apply(); err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	if _, err := os.Stat(want); err != nil {
		t.Fatalf("policy under GENTLE_PI_CONFIG_HOME: %v", err)
	}
}

func TestPiBackgroundProjectionRollback(t *testing.T) {
	t.Run("created file is removed", func(t *testing.T) {
		home := t.TempDir()
		resolution := PiBackgroundResolution{Effective: model.PiBackgroundOn, managed: true}
		plan := preparePiBackgroundProjection(home, &resolution, true)
		step := piBackgroundProjectionStep{id: "pi:background-projection", plan: plan}
		if err := step.Run(); err != nil {
			t.Fatalf("Run() error = %v", err)
		}
		if err := step.Rollback(); err != nil {
			t.Fatalf("Rollback() error = %v", err)
		}
		if _, err := os.Stat(plan.path); !os.IsNotExist(err) {
			t.Fatalf("rollback left created file: %v", err)
		}
	})
	t.Run("prior managed file is restored", func(t *testing.T) {
		home := t.TempDir()
		path := filepath.Join(home, ".pi", "gentle-ai", "background-subagents.json")
		prior := []byte("{\n  \"schema\": \"gentle-pi.background-subagents/v1\",\n  \"policy\": \"on\"\n}\n")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, prior, 0o644); err != nil {
			t.Fatal(err)
		}
		resolution := PiBackgroundResolution{Effective: model.PiBackgroundOff, managed: true}
		plan := preparePiBackgroundProjection(home, &resolution, true)
		step := piBackgroundProjectionStep{id: "pi:background-projection", plan: plan}
		if err := step.Run(); err != nil {
			t.Fatalf("Run() error = %v", err)
		}
		if _, policy := readPiBackgroundPolicy(t, path); policy != "off" {
			t.Fatalf("projected policy = %q, want off", policy)
		}
		if err := step.Rollback(); err != nil {
			t.Fatalf("Rollback() error = %v", err)
		}
		restored, err := os.ReadFile(path)
		if err != nil || !reflect.DeepEqual(restored, prior) {
			t.Fatalf("restored = %s, error = %v, want prior bytes", restored, err)
		}
	})
	t.Run("unchanged managed file is untouched", func(t *testing.T) {
		home := t.TempDir()
		resolution := PiBackgroundResolution{Effective: model.PiBackgroundOn, managed: true}
		first := preparePiBackgroundProjection(home, &resolution, true)
		if err := first.Apply(); err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		before, err := os.ReadFile(first.path)
		if err != nil {
			t.Fatal(err)
		}
		second := preparePiBackgroundProjection(home, &resolution, true)
		if err := second.Apply(); err != nil {
			t.Fatalf("re-Apply() error = %v", err)
		}
		if len(second.ChangedPaths()) != 0 {
			t.Fatalf("ChangedPaths() = %v, want none for convergent write", second.ChangedPaths())
		}
		if err := second.Rollback(); err != nil {
			t.Fatalf("Rollback() error = %v", err)
		}
		after, err := os.ReadFile(first.path)
		if err != nil || !reflect.DeepEqual(after, before) {
			t.Fatalf("unchanged file mutated: %s, error = %v", after, err)
		}
	})
}

func TestPiBackgroundProjectionRefusesForeignFile(t *testing.T) {
	for _, tt := range []struct {
		name    string
		content string
	}{
		{name: "missing schema field", content: `{"policy":"on"}`},
		{name: "foreign schema", content: `{"schema":"someone-else/v9","policy":"on"}`},
		{name: "not json", content: "policy = on\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			home := t.TempDir()
			path := filepath.Join(home, ".pi", "gentle-ai", "background-subagents.json")
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(tt.content), 0o644); err != nil {
				t.Fatal(err)
			}
			resolution := PiBackgroundResolution{Effective: model.PiBackgroundOn, managed: true}
			plan := preparePiBackgroundProjection(home, &resolution, true)
			step := piBackgroundProjectionStep{id: "pi:background-projection", plan: plan}
			// Non-fatal skip: the surrounding apply stage must survive.
			if err := step.Run(); err != nil {
				t.Fatalf("Run() error = %v, want non-fatal skip", err)
			}
			if !strings.Contains(plan.skipReason, "refusing to overwrite") {
				t.Fatalf("skip reason = %q, want recorded refusal", plan.skipReason)
			}
			after, err := os.ReadFile(path)
			if err != nil || string(after) != tt.content {
				t.Fatalf("foreign file mutated: %s, error = %v", after, err)
			}
			if err := step.Rollback(); err != nil {
				t.Fatalf("Rollback() after refusal error = %v", err)
			}
			after, err = os.ReadFile(path)
			if err != nil || string(after) != tt.content {
				t.Fatalf("foreign file mutated by rollback: %s, error = %v", after, err)
			}
			if _, err := os.Stat(piBackgroundDefaultOnMarkerPath(home)); !os.IsNotExist(err) {
				t.Fatalf("refused projection wrote the gentle-pi marker: %v", err)
			}
		})
	}
}

func TestProjectionOnlyForManagedDecisions(t *testing.T) {
	writeManagedOn := func(t *testing.T, home string) string {
		t.Helper()
		managedOn := PiBackgroundResolution{Effective: model.PiBackgroundOn, managed: true}
		if err := preparePiBackgroundProjection(home, &managedOn, true).Apply(); err != nil {
			t.Fatal(err)
		}
		return managedOn.projectionPlan.path
	}
	t.Run("implicit auto leaves existing on policy byte-identical", func(t *testing.T) {
		home := t.TempDir()
		path := writeManagedOn(t, home)
		before, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		implicit, err := ResolvePiBackground(PiBackgroundResolveInput{})
		if err != nil || implicit.Effective != model.PiBackgroundOn {
			t.Fatalf("implicit resolution = %#v, error = %v", implicit, err)
		}
		if plan := preparePiBackgroundProjection(home, &implicit, true); plan != nil {
			t.Fatalf("implicit auto prepared plan %#v, want none", plan)
		}
		after, err := os.ReadFile(path)
		if err != nil || !reflect.DeepEqual(after, before) {
			t.Fatalf("existing on policy mutated: %s, error = %v", after, err)
		}
	})
	t.Run("explicit off still rewrites the managed file", func(t *testing.T) {
		home := t.TempDir()
		writeManagedOn(t, home)
		off, err := ResolvePiBackground(PiBackgroundResolveInput{CLISet: true, CLIValue: model.PiBackgroundOff})
		if err != nil {
			t.Fatal(err)
		}
		plan := preparePiBackgroundProjection(home, &off, true)
		if plan == nil {
			t.Fatal("explicit off prepared no plan")
		}
		if err := plan.Apply(); err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if _, policy := readPiBackgroundPolicy(t, plan.path); policy != "off" {
			t.Fatalf("policy = %q, want off", policy)
		}
	})
}

func TestPiBackgroundInstallFlagAndHelp(t *testing.T) {
	flags, err := ParseInstallFlags([]string{"--pi-background-subagents=off"})
	if err != nil || !flags.PiBackgroundSubagentsSet || flags.PiBackgroundSubagents != "off" {
		t.Fatalf("explicit pi background flag = %#v, err = %v", flags, err)
	}
	unset, err := ParseInstallFlags(nil)
	if err != nil || unset.PiBackgroundSubagentsSet {
		t.Fatalf("unset pi background flag = %#v, err = %v", unset, err)
	}
	var help strings.Builder
	PrintInstallHelp(&help)
	if !strings.Contains(help.String(), "--pi-background-subagents=auto|on|off") || !strings.Contains(help.String(), PiBackgroundSubagentsEnv) || !strings.Contains(help.String(), piBackgroundDefaultHelp) {
		t.Fatalf("install help omits pi background contract: %s", help.String())
	}
}

func TestPiBackgroundSyncFlagAndHelp(t *testing.T) {
	flags, err := ParseSyncFlags([]string{"--pi-background-subagents=on"})
	if err != nil || !flags.PiBackgroundSubagentsSet || flags.PiBackgroundSubagents != "on" {
		t.Fatalf("sync pi background flag = %#v, error = %v", flags, err)
	}
	var help strings.Builder
	PrintSyncHelp(&help)
	if !strings.Contains(help.String(), "--pi-background-subagents=auto|on|off") || !strings.Contains(help.String(), PiBackgroundSubagentsEnv) || !strings.Contains(help.String(), piBackgroundDefaultHelp) {
		t.Fatalf("sync help omits pi background contract: %s", help.String())
	}
}

func TestSyncPiBackgroundPrecedenceAndDryRunReporting(t *testing.T) {
	for _, tt := range []struct {
		name        string
		args        []string
		env         string
		prior       model.PiBackgroundIntent
		recorded    bool
		wantIntent  model.PiBackgroundIntent
		wantEffect  model.PiBackgroundIntent
		wantPersist model.PiBackgroundIntent
	}{
		{name: "cli outranks environment and prior", args: []string{"--pi-background-subagents=on"}, env: "off", prior: model.PiBackgroundOff, wantIntent: model.PiBackgroundOn, wantEffect: model.PiBackgroundOn, wantPersist: model.PiBackgroundOn},
		{name: "environment outranks prior", env: "on", prior: model.PiBackgroundOff, wantIntent: model.PiBackgroundOn, wantEffect: model.PiBackgroundOn, wantPersist: model.PiBackgroundOn},
		{name: "prior state is inherited", prior: model.PiBackgroundOff, recorded: true, wantIntent: model.PiBackgroundOff, wantEffect: model.PiBackgroundOff},
		{name: "prior off is switched on once", prior: model.PiBackgroundOff, wantIntent: model.PiBackgroundOn, wantEffect: model.PiBackgroundOn, wantPersist: model.PiBackgroundOn},
		{name: "environment off wins over the switch", env: "off", prior: model.PiBackgroundOff, wantIntent: model.PiBackgroundOff, wantEffect: model.PiBackgroundOff, wantPersist: model.PiBackgroundOff},
		{name: "unresolved auto defaults on", wantIntent: model.PiBackgroundAuto, wantEffect: model.PiBackgroundOn},
	} {
		t.Run(tt.name, func(t *testing.T) {
			home := syncBackgroundTestHome(t)
			var before []byte
			if tt.prior != "" {
				if err := state.Write(home, state.InstallState{InstalledAgents: []string{"pi"}, PiBackgroundIntent: tt.prior, PiBackgroundDefaultOnApplied: tt.recorded}); err != nil {
					t.Fatal(err)
				}
				before, _ = os.ReadFile(state.Path(home))
			}
			t.Setenv(PiBackgroundSubagentsEnv, tt.env)
			args := []string{"--agents", "pi", "--dry-run"}
			args = append(args, tt.args...)
			result, err := RunSync(args)
			if err != nil {
				t.Fatalf("RunSync() error = %v", err)
			}
			if result.PiBackground.Intent != tt.wantIntent || result.PiBackground.Effective != tt.wantEffect || result.PiBackground.Persist != tt.wantPersist {
				t.Fatalf("pi background resolution = %#v, want intent=%q effective=%q persist=%q", result.PiBackground, tt.wantIntent, tt.wantEffect, tt.wantPersist)
			}
			if _, statErr := os.Stat(filepath.Join(home, ".pi", "gentle-ai", "background-subagents.json")); !os.IsNotExist(statErr) {
				t.Fatalf("dry-run projected policy: %v", statErr)
			}
			after, readErr := os.ReadFile(state.Path(home))
			if tt.prior == "" {
				if !os.IsNotExist(readErr) {
					t.Fatalf("dry-run state error = %v, want no state file", readErr)
				}
			} else if readErr != nil {
				t.Fatalf("dry-run state read error = %v", readErr)
			} else if !reflect.DeepEqual(after, before) {
				t.Fatal("dry-run changed prior state")
			}
		})
	}
}

const piBackgroundDefaultHelp = "gentle-pi's default (on)"

func TestSyncPiBackgroundSwitchesPriorOffOnceAndKeepsLaterOff(t *testing.T) {
	home := setupPiSyncHost(t)
	t.Setenv(state.HomeEnv, "")
	t.Setenv(PiConfigHomeEnv, "")
	t.Setenv("GENTLE_AI_PI_CONFIG_DIR", "")
	t.Setenv(PiBackgroundSubagentsEnv, "")
	policyPath := filepath.Join(home, ".pi", "gentle-ai", "background-subagents.json")
	// The old opt-in era saved and projected off without any marker.
	if err := state.Write(home, state.InstallState{InstalledAgents: []string{"pi"}, PiBackgroundIntent: model.PiBackgroundOff}); err != nil {
		t.Fatal(err)
	}
	mustWriteFile(t, policyPath, []byte("{\n  \"policy\": \"off\",\n  \"schema\": \"gentle-pi.background-subagents/v1\"\n}\n"))

	assertSynced := func(t *testing.T, args []string, want model.PiBackgroundIntent) {
		t.Helper()
		result, err := RunSync(append([]string{"--agent", "pi", "--scope", "global"}, args...))
		if err != nil {
			t.Fatalf("RunSync(%v) error = %v", args, err)
		}
		if result.PiBackground.Effective != want {
			t.Fatalf("effective = %q, want %q", result.PiBackground.Effective, want)
		}
		persisted, err := state.Read(home)
		if err != nil || persisted.PiBackgroundIntent != want || !persisted.PiBackgroundDefaultOnApplied {
			t.Fatalf("persisted = %q/%v, error = %v, want %q with the applied flag", persisted.PiBackgroundIntent, persisted.PiBackgroundDefaultOnApplied, err, want)
		}
		if _, policy := readPiBackgroundPolicy(t, policyPath); policy != string(want) {
			t.Fatalf("projected policy = %q, want %q", policy, want)
		}
		if marker, err := os.ReadFile(piBackgroundDefaultOnMarkerPath(home)); err != nil || string(marker) != wantPiBackgroundDefaultOnMarker {
			t.Fatalf("gentle-pi marker = %q, error = %v", marker, err)
		}
	}

	t.Run("first sync switches the saved off on", func(t *testing.T) { assertSynced(t, nil, model.PiBackgroundOn) })
	t.Run("explicit off after the switch is saved", func(t *testing.T) {
		assertSynced(t, []string{"--pi-background-subagents=off"}, model.PiBackgroundOff)
	})
	t.Run("later sync keeps the explicit off", func(t *testing.T) { assertSynced(t, nil, model.PiBackgroundOff) })
}

func TestInstallStateMergesRecordPiBackgroundDefaultOnApplied(t *testing.T) {
	existing := state.InstallState{InstalledAgents: []string{"pi"}, PiBackgroundIntent: model.PiBackgroundOff}
	fresh := state.InstallState{InstalledAgents: []string{"pi"}, PiBackgroundIntent: model.PiBackgroundOff}
	if got := mergeFullInstallState(existing, fresh); got.PiBackgroundIntent != model.PiBackgroundOff || !got.PiBackgroundDefaultOnApplied {
		t.Fatalf("full install merge = %q/%v, want off with the applied flag", got.PiBackgroundIntent, got.PiBackgroundDefaultOnApplied)
	}
	home := t.TempDir()
	if err := state.Write(home, existing); err != nil {
		t.Fatal(err)
	}
	got, err := mergeExplicitAgentInstallState(home, fresh, []string{"pi"}, InstallFlags{})
	if err != nil || got.PiBackgroundIntent != model.PiBackgroundOff || !got.PiBackgroundDefaultOnApplied {
		t.Fatalf("explicit agent merge = %q/%v, error = %v, want off with the applied flag", got.PiBackgroundIntent, got.PiBackgroundDefaultOnApplied, err)
	}
	if got := mergeFullInstallState(existing, state.InstallState{}); got.PiBackgroundIntent != model.PiBackgroundOff || got.PiBackgroundDefaultOnApplied {
		t.Fatalf("merge without a new choice = %q/%v, want the prior off without the applied flag", got.PiBackgroundIntent, got.PiBackgroundDefaultOnApplied)
	}
}

func TestSyncPiBackgroundKeepsGentlePiOffChosenAfterItsMarker(t *testing.T) {
	home := setupPiSyncHost(t)
	t.Setenv(state.HomeEnv, "")
	t.Setenv(PiConfigHomeEnv, "")
	t.Setenv("GENTLE_AI_PI_CONFIG_DIR", "")
	t.Setenv(PiBackgroundSubagentsEnv, "")
	policyPath := filepath.Join(home, ".pi", "gentle-ai", "background-subagents.json")
	if err := state.Write(home, state.InstallState{InstalledAgents: []string{"pi"}, PiBackgroundIntent: model.PiBackgroundOff}); err != nil {
		t.Fatal(err)
	}
	// gentle-pi switched once, then the user chose off with gentle-pi itself.
	mustWriteFile(t, policyPath, []byte("{\n  \"schema\": \"gentle-pi.background-subagents/v1\",\n  \"policy\": \"off\"\n}\n"))
	mustWriteFile(t, piBackgroundDefaultOnMarkerPath(home), []byte(wantPiBackgroundDefaultOnMarker))

	result, err := RunSync([]string{"--agent", "pi", "--scope", "global"})
	if err != nil {
		t.Fatalf("RunSync() error = %v", err)
	}
	if result.PiBackground.Effective != model.PiBackgroundOff {
		t.Fatalf("effective = %q, want off", result.PiBackground.Effective)
	}
	if _, policy := readPiBackgroundPolicy(t, policyPath); policy != "off" {
		t.Fatalf("projected policy = %q, want off", policy)
	}
	persisted, err := state.Read(home)
	if err != nil || persisted.PiBackgroundIntent != model.PiBackgroundOff || !persisted.PiBackgroundDefaultOnApplied {
		t.Fatalf("persisted = %q/%v, error = %v, want off with the applied flag", persisted.PiBackgroundIntent, persisted.PiBackgroundDefaultOnApplied, err)
	}
}

func TestResolvePiBackgroundCLIReadsGentlePiMarker(t *testing.T) {
	t.Setenv(PiBackgroundSubagentsEnv, "")
	t.Setenv(PiConfigHomeEnv, "")
	t.Setenv("GENTLE_AI_PI_CONFIG_DIR", "")
	home := t.TempDir()
	prior := state.InstallState{PiBackgroundIntent: model.PiBackgroundOff}
	if got, err := resolvePiBackgroundCLI(home, true, false, "", prior); err != nil || got.Effective != model.PiBackgroundOn {
		t.Fatalf("without gentle-pi marker = %#v, error = %v, want on", got, err)
	}
	mustWriteFile(t, piBackgroundDefaultOnMarkerPath(home), []byte(wantPiBackgroundDefaultOnMarker))
	if got, err := resolvePiBackgroundCLI(home, true, false, "", prior); err != nil || got.Effective != model.PiBackgroundOff || got.Persist != model.PiBackgroundOff {
		t.Fatalf("with gentle-pi marker = %#v, error = %v, want off persisted", got, err)
	}
	policyPath := filepath.Join(home, ".pi", "gentle-ai", "background-subagents.json")
	for _, tt := range []struct {
		name, body string
		want       model.PiBackgroundIntent
	}{
		{name: "marker with gentle-pi on", body: "{\"schema\":\"gentle-pi.background-subagents/v1\",\"policy\":\"on\"}\n", want: model.PiBackgroundOn},
		{name: "marker with gentle-pi off", body: "{\"schema\":\"gentle-pi.background-subagents/v1\",\"policy\":\"off\"}\n", want: model.PiBackgroundOff},
		{name: "marker with malformed policy", body: "{\"schema\":\"gentle-pi.background-subagents/v1\",\"policy\":\"on\",\"extra\":1}\n", want: model.PiBackgroundOff},
		{name: "marker with foreign policy", body: "{\"policy\":\"on\"}\n", want: model.PiBackgroundOff},
	} {
		mustWriteFile(t, policyPath, []byte(tt.body))
		if got, err := resolvePiBackgroundCLI(home, true, false, "", prior); err != nil || got.Effective != tt.want || got.Persist != tt.want {
			t.Fatalf("%s = %#v, error = %v, want %q persisted", tt.name, got, err, tt.want)
		}
	}
	if err := os.Remove(policyPath); err != nil {
		t.Fatal(err)
	}
	override := t.TempDir()
	t.Setenv("GENTLE_AI_PI_CONFIG_DIR", override)
	if got, err := resolvePiBackgroundCLI(home, true, false, "", prior); err != nil || got.Effective != model.PiBackgroundOn {
		t.Fatalf("marker outside the overridden config dir = %#v, error = %v, want on", got, err)
	}
	mustWriteFile(t, filepath.Join(override, "background-subagents-default-on.json"), []byte(wantPiBackgroundDefaultOnMarker))
	if got, err := resolvePiBackgroundCLI(home, true, false, "", prior); err != nil || got.Effective != model.PiBackgroundOff {
		t.Fatalf("marker in the overridden config dir = %#v, error = %v, want off", got, err)
	}
}

func TestPiBackgroundSwitchWaitsForARunWithPi(t *testing.T) {
	home := setupPiSyncHost(t)
	t.Setenv(state.HomeEnv, "")
	t.Setenv(PiConfigHomeEnv, "")
	t.Setenv("GENTLE_AI_PI_CONFIG_DIR", "")
	t.Setenv(PiBackgroundSubagentsEnv, "")
	policyPath := filepath.Join(home, ".pi", "gentle-ai", "background-subagents.json")
	if err := state.Write(home, state.InstallState{InstalledAgents: []string{"pi", "claude-code"}, PiBackgroundIntent: model.PiBackgroundOff}); err != nil {
		t.Fatal(err)
	}
	mustWriteFile(t, policyPath, []byte("{\n  \"policy\": \"off\",\n  \"schema\": \"gentle-pi.background-subagents/v1\"\n}\n"))

	t.Run("install dry-run without pi does not switch", func(t *testing.T) {
		result, err := RunInstall([]string{"--dry-run", "--agent", "claude-code"}, system.DetectionResult{})
		if err != nil {
			t.Fatalf("RunInstall() error = %v", err)
		}
		if result.PiBackground.Effective != model.PiBackgroundOff || result.PiBackground.Persist != "" {
			t.Fatalf("non-pi install resolution = %#v, want off and nothing to persist", result.PiBackground)
		}
	})
	t.Run("sync without pi leaves the saved off and no applied flag", func(t *testing.T) {
		if _, err := RunSync([]string{"--agent", "claude-code", "--scope", "global"}); err != nil {
			t.Fatalf("RunSync() error = %v", err)
		}
		persisted, err := state.Read(home)
		if err != nil || persisted.PiBackgroundIntent != model.PiBackgroundOff || persisted.PiBackgroundDefaultOnApplied {
			t.Fatalf("persisted = %q/%v, error = %v, want off without the applied flag", persisted.PiBackgroundIntent, persisted.PiBackgroundDefaultOnApplied, err)
		}
		if _, policy := readPiBackgroundPolicy(t, policyPath); policy != "off" {
			t.Fatalf("projected policy = %q, want untouched off", policy)
		}
		if _, err := os.Stat(piBackgroundDefaultOnMarkerPath(home)); !os.IsNotExist(err) {
			t.Fatalf("non-pi sync wrote the gentle-pi marker: %v", err)
		}
	})
	t.Run("next sync with pi switches", func(t *testing.T) {
		result, err := RunSync([]string{"--agent", "pi", "--scope", "global"})
		if err != nil {
			t.Fatalf("RunSync() error = %v", err)
		}
		persisted, err := state.Read(home)
		if err != nil || result.PiBackground.Effective != model.PiBackgroundOn || persisted.PiBackgroundIntent != model.PiBackgroundOn || !persisted.PiBackgroundDefaultOnApplied {
			t.Fatalf("pi sync = %q, persisted = %q/%v, error = %v, want on with the applied flag", result.PiBackground.Effective, persisted.PiBackgroundIntent, persisted.PiBackgroundDefaultOnApplied, err)
		}
		if _, policy := readPiBackgroundPolicy(t, policyPath); policy != "on" {
			t.Fatalf("projected policy = %q, want on", policy)
		}
	})
}

// gentlePiWouldMigrate mirrors gentle-pi's migrateBackgroundSubagentsDefaultOn
// precondition: no marker file and a valid global policy that says off.
func gentlePiWouldMigrate(t *testing.T, home string) bool {
	t.Helper()
	if _, err := os.Lstat(piBackgroundDefaultOnMarkerPath(home)); err == nil {
		return false
	}
	_, policy := readPiBackgroundPolicy(t, filepath.Join(home, ".pi", "gentle-ai", "background-subagents.json"))
	return policy == "off"
}

func TestPiBackgroundStartupOrders(t *testing.T) {
	legacyOff := []byte("{\n  \"policy\": \"off\",\n  \"schema\": \"gentle-pi.background-subagents/v1\"\n}\n")
	gentlePiOn := []byte("{\n  \"schema\": \"gentle-pi.background-subagents/v1\",\n  \"policy\": \"on\"\n}\n")
	gentlePiOff := []byte("{\n  \"schema\": \"gentle-pi.background-subagents/v1\",\n  \"policy\": \"off\"\n}\n")
	for _, tt := range []struct {
		name   string
		policy []byte
		marker bool
		want   model.PiBackgroundIntent
	}{
		{name: "gentle-pi switched first", policy: gentlePiOn, marker: true, want: model.PiBackgroundOn},
		{name: "gentle-ai syncs first", policy: legacyOff, want: model.PiBackgroundOn},
		{name: "off chosen in gentle-pi after its switch", policy: gentlePiOff, marker: true, want: model.PiBackgroundOff},
	} {
		t.Run(tt.name, func(t *testing.T) {
			home := setupPiSyncHost(t)
			t.Setenv(state.HomeEnv, "")
			t.Setenv(PiConfigHomeEnv, "")
			t.Setenv("GENTLE_AI_PI_CONFIG_DIR", "")
			t.Setenv(PiBackgroundSubagentsEnv, "")
			policyPath := filepath.Join(home, ".pi", "gentle-ai", "background-subagents.json")
			if err := state.Write(home, state.InstallState{InstalledAgents: []string{"pi"}, PiBackgroundIntent: model.PiBackgroundOff}); err != nil {
				t.Fatal(err)
			}
			mustWriteFile(t, policyPath, tt.policy)
			if tt.marker {
				mustWriteFile(t, piBackgroundDefaultOnMarkerPath(home), []byte(wantPiBackgroundDefaultOnMarker))
			}
			result, err := RunSync([]string{"--agent", "pi", "--scope", "global"})
			if err != nil {
				t.Fatalf("RunSync() error = %v", err)
			}
			persisted, err := state.Read(home)
			if err != nil || result.PiBackground.Effective != tt.want || persisted.PiBackgroundIntent != tt.want || !persisted.PiBackgroundDefaultOnApplied {
				t.Fatalf("effective = %q, persisted = %q/%v, error = %v, want %q with the applied flag", result.PiBackground.Effective, persisted.PiBackgroundIntent, persisted.PiBackgroundDefaultOnApplied, err, tt.want)
			}
			if _, policy := readPiBackgroundPolicy(t, policyPath); policy != string(tt.want) {
				t.Fatalf("projected policy = %q, want %q", policy, tt.want)
			}
			if gentlePiWouldMigrate(t, home) {
				t.Fatal("gentle-pi would still switch the policy at its next start")
			}
		})
	}
}

func TestPiBackgroundMarkerPublishFailureRemovesIt(t *testing.T) {
	t.Setenv("GENTLE_AI_PI_CONFIG_DIR", "")
	t.Setenv(PiConfigHomeEnv, "")
	home := t.TempDir()
	original := syncPiBackgroundMarkerDir
	t.Cleanup(func() { syncPiBackgroundMarkerDir = original })
	syncPiBackgroundMarkerDir = func(string) error { return os.ErrInvalid }
	resolution := PiBackgroundResolution{Effective: model.PiBackgroundOff, managed: true}
	plan := preparePiBackgroundProjection(home, &resolution, true)
	if err := plan.Apply(); err == nil {
		t.Fatal("Apply() error = nil, want the marker publish failure")
	}
	if _, err := os.Lstat(piBackgroundDefaultOnMarkerPath(home)); !os.IsNotExist(err) {
		t.Fatalf("failed marker publish left the marker: %v", err)
	}
	if _, err := os.Lstat(plan.path); !os.IsNotExist(err) {
		t.Fatalf("policy written after a failed marker publish: %v", err)
	}
	if len(plan.ChangedPaths()) != 0 {
		t.Fatalf("ChangedPaths() = %v, want none", plan.ChangedPaths())
	}
}

func TestPiBackgroundExistingMarkerIsNotOwned(t *testing.T) {
	t.Setenv("GENTLE_AI_PI_CONFIG_DIR", "")
	t.Setenv(PiConfigHomeEnv, "")
	home := t.TempDir()
	mustWriteFile(t, piBackgroundDefaultOnMarkerPath(home), []byte(wantPiBackgroundDefaultOnMarker))
	resolution := PiBackgroundResolution{Effective: model.PiBackgroundOff, managed: true}
	plan := preparePiBackgroundProjection(home, &resolution, true)
	if err := plan.Apply(); err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	if want := []string{plan.path}; !reflect.DeepEqual(plan.ChangedPaths(), want) {
		t.Fatalf("ChangedPaths() = %v, want only the policy %v", plan.ChangedPaths(), want)
	}
	if err := plan.Rollback(); err != nil {
		t.Fatalf("Rollback() error = %v", err)
	}
	if marker, err := os.ReadFile(piBackgroundDefaultOnMarkerPath(home)); err != nil || string(marker) != wantPiBackgroundDefaultOnMarker {
		t.Fatalf("unowned marker = %q, error = %v, want untouched", marker, err)
	}
}

func TestPiBackgroundPolicyPublishedThenFailedIsUndone(t *testing.T) {
	t.Setenv("GENTLE_AI_PI_CONFIG_DIR", "")
	t.Setenv(PiConfigHomeEnv, "")
	prior := []byte("{\n  \"policy\": \"on\",\n  \"schema\": \"gentle-pi.background-subagents/v1\"\n}\n")
	for _, tt := range []struct {
		name  string
		prior []byte
	}{
		{name: "prior managed policy is restored", prior: prior},
		{name: "created policy is removed"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			home := t.TempDir()
			path := filepath.Join(home, ".pi", "gentle-ai", "background-subagents.json")
			if tt.prior != nil {
				mustWriteFile(t, path, tt.prior)
			}
			original := writePiBackgroundPolicy
			t.Cleanup(func() { writePiBackgroundPolicy = original })
			// Publish the bytes, then fail like a parent-directory sync error.
			writePiBackgroundPolicy = func(path string, content []byte, perm os.FileMode) (filemerge.WriteResult, error) {
				result, err := original(path, content, perm)
				if err != nil {
					return result, err
				}
				return result, os.ErrInvalid
			}
			resolution := PiBackgroundResolution{Effective: model.PiBackgroundOff, managed: true}
			plan := preparePiBackgroundProjection(home, &resolution, true)
			if err := plan.Apply(); err == nil {
				t.Fatal("Apply() error = nil, want the publish failure")
			}
			got, err := os.ReadFile(path)
			if tt.prior != nil {
				if err != nil || !reflect.DeepEqual(got, tt.prior) {
					t.Fatalf("policy = %q, error = %v, want prior bytes restored", got, err)
				}
			} else if !os.IsNotExist(err) {
				t.Fatalf("created policy left behind: %q, error = %v", got, err)
			}
			if _, err := os.Lstat(piBackgroundDefaultOnMarkerPath(home)); !os.IsNotExist(err) {
				t.Fatalf("failed publish left the created marker: %v", err)
			}
		})
	}
}

func TestPiBackgroundExplicitChoiceWithoutPiIsPersisted(t *testing.T) {
	for _, tt := range []struct {
		name string
		env  string
		args []string
		want model.PiBackgroundIntent
	}{
		{name: "env off", env: "off", want: model.PiBackgroundOff},
		{name: "cli off", args: []string{"--pi-background-subagents=off"}, want: model.PiBackgroundOff},
		{name: "cli on", args: []string{"--pi-background-subagents=on"}, want: model.PiBackgroundOn},
	} {
		t.Run(tt.name, func(t *testing.T) {
			home := setupPiSyncHost(t)
			t.Setenv(state.HomeEnv, "")
			t.Setenv(PiConfigHomeEnv, "")
			t.Setenv("GENTLE_AI_PI_CONFIG_DIR", "")
			t.Setenv(PiBackgroundSubagentsEnv, tt.env)
			if err := state.Write(home, state.InstallState{InstalledAgents: []string{"pi", "claude-code"}, PiBackgroundIntent: model.PiBackgroundOff}); err != nil {
				t.Fatal(err)
			}
			if _, err := RunSync(append([]string{"--agent", "claude-code", "--scope", "global"}, tt.args...)); err != nil {
				t.Fatalf("RunSync() error = %v", err)
			}
			persisted, err := state.Read(home)
			if err != nil || persisted.PiBackgroundIntent != tt.want || !persisted.PiBackgroundDefaultOnApplied {
				t.Fatalf("persisted = %q/%v, error = %v, want %q with the applied flag", persisted.PiBackgroundIntent, persisted.PiBackgroundDefaultOnApplied, err, tt.want)
			}
		})
	}
}

func TestReadGentlePiBackgroundRequiresExactPolicyKeys(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GENTLE_AI_PI_CONFIG_DIR", "")
	t.Setenv(PiConfigHomeEnv, "")
	policyPath := piBackgroundPolicyPath(home)
	if err := os.MkdirAll(filepath.Dir(policyPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(gentlePiMarkerPath(policyPath), piBackgroundDefaultOnMarkerBody, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		body string
		want model.PiBackgroundIntent
	}{
		{"exact keys", `{"schema":"gentle-pi.background-subagents/v1","policy":"on"}`, model.PiBackgroundOn},
		{"uppercase policy key", `{"schema":"gentle-pi.background-subagents/v1","POLICY":"on"}`, ""},
		{"capitalized schema key", `{"Schema":"gentle-pi.background-subagents/v1","policy":"on"}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(policyPath, []byte(tc.body), 0o644); err != nil {
				t.Fatal(err)
			}
			got := readGentlePiBackground(home)
			if !got.markerPresent || got.policy != tc.want {
				t.Fatalf("readGentlePiBackground = %+v, want marker present and policy %q", got, tc.want)
			}
		})
	}
}
