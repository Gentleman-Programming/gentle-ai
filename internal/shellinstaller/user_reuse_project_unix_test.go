//go:build linux || darwin

package shellinstaller

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// A component-scoped update that reuses the SDK (e.g. supervisor-only, the
// scope offered right after a gentle-ai upgrade) must carry every SDK-owned
// path the post-native readback re-reads into the stage: the readback verifies
// the reused global tree against runtime/project and the recorded graph seal,
// and a Main preview tree additionally against the retained Main composition.
// A stage without them failed every SDK-reusing update with
// "ENOENT: lstat .../installed/runtime/project" and, on Main preview, with the
// Main composition verification refusing the missing members.
func TestUserReuseComponentsCarriesSDKProject(t *testing.T) {
	ctx := context.Background()
	parent := userUnixTempRoot(t)
	destination := filepath.Join(parent, "install")
	files := map[string]string{
		"prefix/lib/node_modules/gentle-pi/package.json": `{"name":"gentle-pi"}`,
		"agent/settings.json":                            `{}`,
		"runtime/node/bin/node":                          "node",
		"runtime/project/package.json":                   `{"name":"gentle-shell-owned-seed"}`,
		"runtime/project/package-lock.json":              `{"lockfileVersion":3}`,
		"state/global-graph.json":                        `[{"directory":"lib/gentle-pi"}]`,
	}
	userReuseSDKFixture(t, destination, files, nil)
	scope := userReuseSDKScope(t)
	root := userReuseSDKStage(t, parent)
	req := UserInstallRequest{Destination: destination, Mode: "separate", Scope: UserComponentSupervisor}
	if err := userReuseComponents(ctx, root, req, userReuseSDKManifest(destination), scope); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"runtime/project/package.json",
		"runtime/project/package-lock.json",
		"state/global-graph.json",
	} {
		got, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatalf("reused SDK stage lacks %s: %v", name, err)
		}
		if !bytes.Equal(got, []byte(files[name])) {
			t.Fatalf("%s differs after reuse: %q", name, got)
		}
	}
	userReuseSDKAssertModes(t, root, files)
}

// A prior-cohort installation (pi-coding-agent 0.99.2) keeps its acquisition
// under runtime/prior and its graph seal in state/prior-global-graph.json;
// both are read by the verify action whenever the recorded tree is prior.
func TestUserReuseComponentsCarriesSDKPriorCohort(t *testing.T) {
	ctx := context.Background()
	parent := userUnixTempRoot(t)
	destination := filepath.Join(parent, "install")
	files := map[string]string{
		"prefix/lib/node_modules/@earendil-works/pi-coding-agent/package.json": `{"name":"@earendil-works/pi-coding-agent","version":"0.99.2"}`,
		"agent/settings.json":             `{}`,
		"runtime/node/bin/node":           "node",
		"runtime/prior/package.json":      `{"name":"gentle-shell-prior-seed"}`,
		"runtime/prior/package-lock.json": `{"lockfileVersion":3}`,
		"state/prior-global-graph.json":   `[{"directory":"lib/@earendil-works/pi-coding-agent"}]`,
	}
	userReuseSDKFixture(t, destination, files, nil)
	scope := userReuseSDKScope(t)
	root := userReuseSDKStage(t, parent)
	req := UserInstallRequest{Destination: destination, Mode: "agent", Scope: UserComponentSupervisor}
	if err := userReuseComponents(ctx, root, req, userReuseSDKManifest(destination), scope); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"runtime/prior/package.json",
		"runtime/prior/package-lock.json",
		"state/prior-global-graph.json",
	} {
		got, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatalf("reused SDK stage lacks %s: %v", name, err)
		}
		if !bytes.Equal(got, []byte(files[name])) {
			t.Fatalf("%s differs after reuse: %q", name, got)
		}
	}
	userReuseSDKAssertModes(t, root, files)
}

// A Main preview installation retains the snapshot under runtime/main, its
// extracted source and composed package under runtime/main-source and
// runtime/main-sdk, and the runtime/node_modules dependency link. The reused
// SDK keeps the Main declaration, so the committed verification re-runs
// verify-main-sdk-selected against all four; the dependency link must stay a
// symlink with the identical target and never be followed into a copy.
func TestUserReuseComponentsCarriesSDKMainPreview(t *testing.T) {
	ctx := context.Background()
	parent := userUnixTempRoot(t)
	destination := filepath.Join(parent, "install")
	files := map[string]string{
		"prefix/lib/node_modules/gentle-pi/package.json": `{"name":"gentle-pi"}`,
		"agent/settings.json":                            `{}`,
		"runtime/node/bin/node":                          "node",
		"runtime/main/main.json":                         `{"sha":"abc"}`,
		"runtime/main/main.zip":                          "archive-bytes",
		"runtime/main-source/src/index.mjs":              `export {}`,
		"runtime/main-sdk/package.json":                  `{"name":"gentle-shell-main-sdk"}`,
	}
	links := map[string]string{
		"runtime/node_modules": "../prefix/lib/node_modules",
	}
	userReuseSDKFixture(t, destination, files, links)
	scope := userReuseSDKScope(t)
	root := userReuseSDKStage(t, parent)
	req := UserInstallRequest{Destination: destination, Mode: "separate", Scope: UserComponentSupervisor}
	if err := userReuseComponents(ctx, root, req, userReuseSDKManifest(destination), scope); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"runtime/main/main.json",
		"runtime/main/main.zip",
		"runtime/main-source/src/index.mjs",
		"runtime/main-sdk/package.json",
	} {
		got, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatalf("reused SDK stage lacks %s: %v", name, err)
		}
		if !bytes.Equal(got, []byte(files[name])) {
			t.Fatalf("%s differs after reuse: %q", name, got)
		}
	}
	info, err := os.Lstat(filepath.Join(root, "runtime/node_modules"))
	if err != nil {
		t.Fatalf("reused SDK stage lacks runtime/node_modules: %v", err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("runtime/node_modules must stay a symlink, got mode %#x", info.Mode())
	}
	link, err := os.Readlink(filepath.Join(root, "runtime/node_modules"))
	if err != nil || link != links["runtime/node_modules"] {
		t.Fatalf("runtime/node_modules target differs after reuse: %q %v", link, err)
	}
	userReuseSDKAssertModes(t, root, files)
}

// Installations recorded before a path existed have nothing to carry: absent
// optional paths are skipped without creating empty stand-ins in the stage.
func TestUserReuseComponentsSkipsAbsentSDKPaths(t *testing.T) {
	ctx := context.Background()
	parent := userUnixTempRoot(t)
	destination := filepath.Join(parent, "install")
	files := map[string]string{
		"prefix/lib/node_modules/gentle-pi/package.json": `{"name":"gentle-pi"}`,
		"agent/settings.json":                            `{}`,
		"runtime/node/bin/node":                          "node",
	}
	userReuseSDKFixture(t, destination, files, nil)
	scope := userReuseSDKScope(t)
	root := userReuseSDKStage(t, parent)
	req := UserInstallRequest{Destination: destination, Mode: "separate", Scope: UserComponentSupervisor}
	if err := userReuseComponents(ctx, root, req, userReuseSDKManifest(destination), scope); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"runtime/project",
		"runtime/prior",
		"state/global-graph.json",
		"state/prior-global-graph.json",
		"runtime/main",
		"runtime/main-source",
		"runtime/main-sdk",
		"runtime/node_modules",
	} {
		if _, err := os.Lstat(filepath.Join(root, name)); !os.IsNotExist(err) {
			t.Fatalf("absent %s must not be staged, got %v", name, err)
		}
	}
}

// An unexpected entry type at a carried path is refused exactly like an
// unexpected entry inside userReuseTree: a partial reuse never publishes.
func TestUserReuseComponentsRefusesForeignSDKState(t *testing.T) {
	ctx := context.Background()
	parent := userUnixTempRoot(t)
	destination := filepath.Join(parent, "install")
	userReuseSDKFixture(t, destination, map[string]string{
		"prefix/lib/node_modules/gentle-pi/package.json": `{"name":"gentle-pi"}`,
		"agent/settings.json":                            `{}`,
		"runtime/node/bin/node":                          "node",
	}, nil)
	if err := os.MkdirAll(filepath.Join(destination, "state"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(destination, "state", "global-graph.json"), 0600); err != nil {
		t.Skipf("mkfifo unavailable: %v", err)
	}
	scope := userReuseSDKScope(t)
	root := userReuseSDKStage(t, parent)
	req := UserInstallRequest{Destination: destination, Mode: "separate", Scope: UserComponentSupervisor}
	if err := userReuseComponents(ctx, root, req, userReuseSDKManifest(destination), scope); err == nil {
		t.Fatal("a foreign entry at a carried SDK path must be refused")
	}
}

func userReuseSDKFixture(t *testing.T, destination string, files map[string]string, links map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(destination, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for name, target := range links {
		path := filepath.Join(destination, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
	}
}

func userReuseSDKScope(t *testing.T) userInstallScope {
	t.Helper()
	scope, err := userInstallScopeOf(UserInstallRequest{Scope: UserComponentSupervisor})
	if err != nil || !scope.reused[UserComponentSDK] {
		t.Fatalf("supervisor-only scope must reuse the SDK: %+v %v", scope, err)
	}
	return scope
}

func userReuseSDKStage(t *testing.T, parent string) string {
	t.Helper()
	root := filepath.Join(parent, "stage", "installed")
	if err := os.MkdirAll(filepath.Join(root, "state"), 0700); err != nil {
		t.Fatal(err)
	}
	return root
}

func userReuseSDKManifest(destination string) *userManifest {
	return &userManifest{Prefix: filepath.Join(destination, "prefix"), Agent: filepath.Join(destination, "agent")}
}

func userReuseSDKAssertModes(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for _, name := range []string{"state/global-graph.json", "state/prior-global-graph.json", "runtime/main/main.zip"} {
		if _, ok := files[name]; !ok {
			continue
		}
		info, err := os.Lstat(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
			t.Fatalf("%s must stay a private 0600 regular file, got %#x", name, info.Mode())
		}
	}
}

// A Main preview update that reuses the SDK (e.g. Manage's CodeGraph OFF->ON)
// carries an agent that already selects runtime/main-sdk, so the post-native
// readback must verify that selection rather than the stock package; the stock
// verify refused it with "selected settings bindings changed".
func TestUserPostNativeReadbackVerifiesReusedMainSelection(t *testing.T) {
	previous := userMainSDKAction
	t.Cleanup(func() { userMainSDKAction = previous })
	var calls []string
	userMainSDKAction = func(_ context.Context, root, finalRoot, prefix, agent string, artifact userSnapshotArtifact, action string) error {
		calls = append(calls, action+"|"+root+"|"+finalRoot+"|"+prefix+"|"+agent+"|"+artifact.SHA)
		return nil
	}
	scope, err := userInstallScopeOf(UserInstallRequest{Scope: UserComponentCodeGraph})
	if err != nil {
		t.Fatal(err)
	}
	existing := &userManifest{MainSDK: &userSnapshotArtifact{SHA: "main-sha"}}
	if err := userPostNativeReadback(context.Background(), "/stage", "/stage/prefix", "/stage/agent", "/final/prefix", "/final", "separate", scope, existing); err != nil {
		t.Fatal(err)
	}
	want := userMainSDKSelectedAction + "|/stage|/final|/stage/prefix|/stage/agent|main-sha"
	if len(calls) != 1 || calls[0] != want {
		t.Fatalf("reused Main SDK readback = %q, want [%q]", calls, want)
	}
}

// A reused-SDK update verifies the recorded settings against the current
// two-element npmCommand. Installations recorded before #6528 still carry the
// four-element command with the managed prefix; just before the readback the
// flow migrates exactly that value: the staged agent for Separate and the
// selected live Shared agent for Agent and Shared, after the fresh selection
// confirmation and any agent preimage and rollback image were recorded. Every
// other value stays untouched so the provisioner verify keeps refusing it.
func TestUserMigrateReusedSDKNpmCommand(t *testing.T) {
	settingsJSON := func(finalPrefix string, command []string) string {
		encoded, err := json.MarshalIndent(map[string]any{
			"packages":   []string{filepath.Join(finalPrefix, "lib/node_modules/gentle-pi")},
			"npmCommand": command,
		}, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		return string(append(encoded, '\n'))
	}
	assertMigrated := func(name, path, finalPrefix string, current []string) {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("%s: settings missing after migration: %v", name, err)
		}
		var got struct {
			Packages   []string `json:"packages"`
			NpmCommand []string `json:"npmCommand"`
		}
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatalf("%s: settings are not valid JSON: %v", name, err)
		}
		if len(got.NpmCommand) != 2 || got.NpmCommand[0] != current[0] || got.NpmCommand[1] != current[1] {
			t.Fatalf("%s: legacy npmCommand was not migrated: %v", name, got.NpmCommand)
		}
		if len(got.Packages) != 1 || got.Packages[0] != filepath.Join(finalPrefix, "lib/node_modules/gentle-pi") {
			t.Fatalf("%s: migration changed packages: %v", name, got.Packages)
		}
	}
	scope := userReuseSDKScope(t)
	parent := userUnixTempRoot(t)
	destination := filepath.Join(parent, "install")
	sharedAgent, sharedPrefix := filepath.Join(parent, "shared", "agent"), filepath.Join(parent, "shared", "prefix")
	separatePrefix := filepath.Join(destination, "prefix")
	// Separate: the staged agent is the file the readback verifies; the
	// published destination keeps its recorded bytes until publication.
	current, legacy := userUnixNpmCommands(destination, separatePrefix)
	recorded := settingsJSON(separatePrefix, legacy)
	staged := filepath.Join(parent, "stage", "installed", "agent", "settings.json")
	if err := os.MkdirAll(filepath.Dir(staged), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(staged, []byte(recorded), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := userMigrateReusedSDKNpmCommand(filepath.Dir(staged), separatePrefix, destination, scope); err != nil {
		t.Fatalf("separate: migration failed: %v", err)
	}
	assertMigrated("separate", staged, separatePrefix, current)
	if _, err := os.Lstat(filepath.Join(destination, "agent", "settings.json")); !os.IsNotExist(err) {
		t.Fatalf("separate: migration must only rewrite the staged agent, destination changed: %v", err)
	}
	// Agent: the selected live Shared agent is the verified file.
	if err := os.MkdirAll(sharedAgent, 0700); err != nil {
		t.Fatal(err)
	}
	currentAgent, legacyAgent := userUnixNpmCommands(destination, separatePrefix)
	if err := os.WriteFile(filepath.Join(sharedAgent, "settings.json"), []byte(settingsJSON(separatePrefix, legacyAgent)), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := userMigrateReusedSDKNpmCommand(sharedAgent, separatePrefix, destination, scope); err != nil {
		t.Fatalf("agent: migration failed: %v", err)
	}
	assertMigrated("agent", filepath.Join(sharedAgent, "settings.json"), separatePrefix, currentAgent)
	// Shared: the live Shared agent uses the Shared prefix.
	currentShared, legacyShared := userUnixNpmCommands(destination, sharedPrefix)
	if err := os.WriteFile(filepath.Join(sharedAgent, "settings.json"), []byte(settingsJSON(sharedPrefix, legacyShared)), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := userMigrateReusedSDKNpmCommand(sharedAgent, sharedPrefix, destination, scope); err != nil {
		t.Fatalf("shared: migration failed: %v", err)
	}
	assertMigrated("shared", filepath.Join(sharedAgent, "settings.json"), sharedPrefix, currentShared)

	// Shared records the restore closure; a failed Shared update restores the
	// original bytes before publication commits.
	legacyBytes := settingsJSON(sharedPrefix, legacyShared)
	if err := os.WriteFile(filepath.Join(sharedAgent, "settings.json"), []byte(legacyBytes), 0600); err != nil {
		t.Fatal(err)
	}
	restore, err := userMigrateReusedSDKNpmCommand(sharedAgent, sharedPrefix, destination, scope)
	if err != nil || restore == nil {
		t.Fatalf("shared: migration must return a restore closure: restorePresent=%v err=%v", restore != nil, err)
	}
	if data, err := os.ReadFile(filepath.Join(sharedAgent, "settings.json")); err != nil || string(data) == legacyBytes {
		t.Fatalf("shared: settings were not migrated before restore: %v", err)
	}
	if err := restore(); err != nil {
		t.Fatalf("shared: restore failed: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(sharedAgent, "settings.json")); err != nil || string(data) != legacyBytes {
		t.Fatalf("shared: restore did not return the recorded bytes: %v", err)
	}
	// A foreign prefix and a scope that rebuilds the SDK stay untouched.
	foreign := []string{legacyShared[0], legacyShared[1], "--prefix", filepath.Join(parent, "foreign")}
	foreignBytes := settingsJSON(sharedPrefix, foreign)
	if err := os.WriteFile(filepath.Join(sharedAgent, "settings.json"), []byte(foreignBytes), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := userMigrateReusedSDKNpmCommand(sharedAgent, sharedPrefix, destination, scope); err != nil {
		t.Fatalf("foreign prefix: migration failed: %v", err)
	}
	if kept, err := os.ReadFile(filepath.Join(sharedAgent, "settings.json")); err != nil || string(kept) != foreignBytes {
		t.Fatalf("foreign prefix settings must stay untouched: %v", err)
	}
	rebuild, err := userInstallScopeOf(UserInstallRequest{Scope: UserComponentSDK})
	if err != nil || rebuild.reused[UserComponentSDK] {
		t.Fatalf("requested SDK must not be reused: %+v %v", rebuild, err)
	}
	if _, err := userMigrateReusedSDKNpmCommand(sharedAgent, sharedPrefix, destination, rebuild); err != nil {
		t.Fatalf("rebuild scope: migration failed: %v", err)
	}
	if kept, err := os.ReadFile(filepath.Join(sharedAgent, "settings.json")); err != nil || string(kept) != foreignBytes {
		t.Fatalf("non-reused SDK settings must stay untouched: %v", err)
	}
}

// An interrupted migration that left its own sibling is recovered: the
// sibling is recognized as this migration's output and replaced, while an
// unrecognized entry is refused with its path and left untouched.
func TestUserMigrateLegacyNpmCommandRecoversInterruptedSibling(t *testing.T) {
	root := filepath.Join(t.TempDir(), "install")
	current, legacy := userUnixNpmCommands(root, filepath.Join(root, "prefix"))
	settings := filepath.Join(t.TempDir(), "settings.json")
	original, err := json.Marshal(map[string]any{
		"packages":   []string{"npm:gentle-pi"},
		"npmCommand": legacy,
	})
	if err != nil {
		t.Fatal(err)
	}
	original = append(original, '\n')
	if err := os.WriteFile(settings, original, 0600); err != nil {
		t.Fatal(err)
	}
	migrated, ok := userMigratedSettings(original, current, legacy)
	if !ok {
		t.Fatal("fixture did not migrate")
	}
	sibling := settings + ".gentle-npm-command"
	if err := os.WriteFile(sibling, migrated, 0600); err != nil {
		t.Fatal(err)
	}
	restore, err := userMigrateLegacyNpmCommand(settings, current, legacy)
	if err != nil || restore == nil {
		t.Fatalf("recognized interrupted sibling must be recovered: restorePresent=%v err=%v", restore != nil, err)
	}
	if _, err := os.Lstat(sibling); !os.IsNotExist(err) {
		t.Fatalf("recovered sibling was left behind: %v", err)
	}
	if data, err := os.ReadFile(settings); err != nil || !bytes.Equal(data, migrated) {
		t.Fatalf("settings were not migrated after recovery: %v", err)
	}
}

func TestUserMigrateLegacyNpmCommandRefusesUnrecognizedSibling(t *testing.T) {
	root := filepath.Join(t.TempDir(), "install")
	current, legacy := userUnixNpmCommands(root, filepath.Join(root, "prefix"))
	settings := filepath.Join(t.TempDir(), "settings.json")
	original, err := json.Marshal(map[string]any{
		"packages":   []string{"npm:gentle-pi"},
		"npmCommand": legacy,
	})
	if err != nil {
		t.Fatal(err)
	}
	original = append(original, '\n')
	if err := os.WriteFile(settings, original, 0600); err != nil {
		t.Fatal(err)
	}
	sibling := settings + ".gentle-npm-command"
	foreign := []byte("another writer\n")
	if err := os.WriteFile(sibling, foreign, 0600); err != nil {
		t.Fatal(err)
	}
	restore, err := userMigrateLegacyNpmCommand(settings, current, legacy)
	if err == nil || restore != nil || !strings.Contains(err.Error(), sibling) {
		t.Fatalf("unrecognized sibling must be refused with its path: restorePresent=%v err=%v", restore != nil, err)
	}
	if data, err := os.ReadFile(settings); err != nil || !bytes.Equal(data, original) {
		t.Fatalf("settings changed despite refusal: %v", err)
	}
	if data, err := os.ReadFile(sibling); err != nil || !bytes.Equal(data, foreign) {
		t.Fatalf("unrecognized sibling was modified: %v", err)
	}
}

// A committed replacement whose directory sync fails still hands its restore
// closure to the caller so a Shared update can undo it before publication.
func TestUserMigrateLegacyNpmCommandKeepsRestoreAfterCommittedSyncFailure(t *testing.T) {
	root := filepath.Join(t.TempDir(), "install")
	current, legacy := userUnixNpmCommands(root, filepath.Join(root, "prefix"))
	settings := filepath.Join(t.TempDir(), "settings.json")
	original, err := json.Marshal(map[string]any{
		"packages":   []string{"npm:gentle-pi"},
		"npmCommand": legacy,
	})
	if err != nil {
		t.Fatal(err)
	}
	original = append(original, '\n')
	if err := os.WriteFile(settings, original, 0600); err != nil {
		t.Fatal(err)
	}
	previous := userMigrateDirectorySync
	t.Cleanup(func() { userMigrateDirectorySync = previous })
	failures := 1
	userMigrateDirectorySync = func(path string) error {
		if failures > 0 {
			failures--
			return errors.New("injected directory sync failure")
		}
		return previous(path)
	}
	restore, err := userMigrateLegacyNpmCommand(settings, current, legacy)
	if err == nil || restore == nil {
		t.Fatalf("committed replacement with sync failure must keep restoration: restorePresent=%v err=%v", restore != nil, err)
	}
	if err := restore(); err != nil {
		t.Fatalf("restore after committed sync failure: %v", err)
	}
	if data, err := os.ReadFile(settings); err != nil || !bytes.Equal(data, original) {
		t.Fatalf("restore did not return the recorded bytes: %v", err)
	}
}
