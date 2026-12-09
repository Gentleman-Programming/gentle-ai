//go:build linux || darwin

package shellinstaller

import (
	"context"
	"path/filepath"
	"testing"
)

// The launched command must carry the program identity exactly once and add nothing
// else beyond the launch baseline, or gentle-pi never publishes its desktop feed and
// Gentle Shell Desktop shows no session (Gentleman-Programming/gentle-shell#3419).
func TestUserLaunchCommandProgramIdentity(t *testing.T) {
	root := filepath.Join(t.TempDir(), "stage")
	manifest := userManifest{Mode: "separate"}
	cmd := userLaunchCommand(context.Background(), root, manifest, "/not-executed/cli.js", nil)
	identity := userProgramIdentityEnv()
	if len(identity) != 1 {
		t.Fatalf("userProgramIdentityEnv() = %q, want one entry", identity)
	}
	count := 0
	for _, entry := range cmd.Env {
		if entry == identity[0] {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("identity %q appears %d times in %q, want once", identity[0], count, cmd.Env)
	}
	want := map[string]bool{identity[0]: true, "GIT_OPTIONAL_LOCKS=0": true}
	for _, entry := range userEnvironment(root, manifest.Prefix, manifest.Agent) {
		want[entry] = true
	}
	for _, entry := range userEngramSeparateLaunch(manifest.Mode, userEngramContextEnv(context.Background())) {
		want[entry] = true
	}
	for _, entry := range cmd.Env {
		if !want[entry] {
			t.Fatalf("unexpected launch env entry %q in %q", entry, cmd.Env)
		}
	}
}
