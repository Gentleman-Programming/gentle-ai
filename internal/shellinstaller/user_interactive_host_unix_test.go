//go:build linux || darwin

package shellinstaller

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// interactiveHostMarker is the variable the Gentle Shell server sets when it
// starts a supervised runtime; gentle-pi answers gentle:desktop only when it
// is in its own environment (Gentleman-Programming/gentle-ai#6472).
const interactiveHostMarker = "GENTLE_SHELL_INTERACTIVE_HOST"

// unsetInteractiveHost removes the marker for the rest of the test and
// restores the caller's value afterwards.
func unsetInteractiveHost(test *testing.T) {
	test.Helper()
	test.Setenv(interactiveHostMarker, "")
	if err := os.Unsetenv(interactiveHostMarker); err != nil {
		test.Fatal(err)
	}
}

// userLaunchCommand replaces the whole environment of the launched node
// process, inside the delegated unit on Linux and directly on macOS. The
// marker the caller set must reach that process verbatim; an unset marker
// must leave the launch environment exactly as it was before #6472.
func TestUserLaunchCommandForwardsInteractiveHost(test *testing.T) {
	root := filepath.Join(test.TempDir(), "stage")
	manifest := userManifest{Mode: "separate"}
	launch := append(append(userEnvironment(root, manifest.Prefix, manifest.Agent), "GIT_OPTIONAL_LOCKS=0"), userProgramIdentityEnv()...)
	memory := userEngramSeparateLaunch(manifest.Mode, nil)
	baseline := append(append([]string{}, launch...), memory...)

	unsetInteractiveHost(test)
	if got := userLaunchCommand(context.Background(), root, manifest, "/not-executed/cli.js", nil).Env; !reflect.DeepEqual(got, baseline) {
		test.Fatalf("unset marker changed the launch env:\n got %q\nwant %q", got, baseline)
	}

	test.Setenv(interactiveHostMarker, "1 verbatim=value")
	want := append(append(append([]string{}, launch...), interactiveHostMarker+"=1 verbatim=value"), memory...)
	if got := userLaunchCommand(context.Background(), root, manifest, "/not-executed/cli.js", nil).Env; !reflect.DeepEqual(got, want) {
		test.Fatalf("marker not forwarded verbatim to the launched process:\n got %q\nwant %q", got, want)
	}
}
