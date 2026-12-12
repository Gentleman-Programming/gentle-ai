//go:build linux && amd64

package shellinstaller

import (
	"reflect"
	"strings"
	"testing"
)

// The Shell role must carry the Gentle Shell program identity; the pi role reaches the same
// launcher and must not claim it, or pi would publish a desktop feed as if it were Shell.
func TestUserPNPMLaunchEnvIdentity(t *testing.T) {
	for _, role := range []string{"pi", "gentle-shell"} {
		env := userPNPMLaunchEnv(role, []string{"HOME=/h"}, "/prefix", "/root")
		joined := strings.Join(env, "\n")
		if !strings.Contains(joined, "HOME=/h") || !strings.Contains(joined, "PNPM_HOME=/prefix") {
			t.Fatalf("%s: base environment lost: %q", role, env)
		}
		hasIdentity := strings.Contains(joined, "PI_PROGRAM_STATUS_APP=gentle-shell")
		if want := role == "gentle-shell"; hasIdentity != want {
			t.Fatalf("%s: identity present = %v, want %v", role, hasIdentity, want)
		}
	}
}

// The PNPM launcher replaces the whole environment of the launched process. The
// Shell role carries the caller's interactive-host marker verbatim (#6472); the
// pi role, and an unset marker, keep the environment exactly as before.
func TestUserPNPMLaunchEnvForwardsInteractiveHost(t *testing.T) {
	pnpm := []string{"HOME=/h", "PNPM_HOME=/prefix", "XDG_DATA_HOME=/root/data", "XDG_CACHE_HOME=/root/data/cache", "GIT_OPTIONAL_LOCKS=0", "GOMAXPROCS=1", "UV_THREADPOOL_SIZE=1", "NODE_OPTIONS=--v8-pool-size=1"}
	shell := append(append([]string{}, pnpm...), "PI_PROGRAM_STATUS_APP=gentle-shell")
	check := func(role string, want []string) {
		t.Helper()
		if got := userPNPMLaunchEnv(role, []string{"HOME=/h"}, "/prefix", "/root"); !reflect.DeepEqual(got, want) {
			t.Fatalf("%s launch env:\n got %q\nwant %q", role, got, want)
		}
	}

	unsetInteractiveHost(t)
	check("gentle-shell", shell)
	check("pi", pnpm)

	t.Setenv(interactiveHostMarker, "1 verbatim=value")
	check("gentle-shell", append(append([]string{}, shell...), interactiveHostMarker+"=1 verbatim=value"))
	check("pi", pnpm)
}
