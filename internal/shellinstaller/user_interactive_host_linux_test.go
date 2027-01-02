//go:build linux

package shellinstaller

import (
	"context"
	"reflect"
	"slices"
	"testing"
)

// isolateUnitEnvironment pins every caller input the unit allowlist reads, so
// the expected environment is exact.
func isolateUnitEnvironment(test *testing.T) {
	test.Helper()
	test.Setenv("HOME", test.TempDir())
	for _, name := range []string{"GENTLE_AI_SHELL_STEPS", "GENTLE_AI_SHELL_REGISTRY_HOME", "GENTLE_AI_RECONFIGURE_TARGET", "GENTLE_AI_MAIN_FALLBACK"} {
		test.Setenv(name, "")
	}
	test.Setenv(userLauncherOnPathIntent, "1")
}

// The delegated unit is started with `env -i`: only its allowlist reaches the
// worker that runs internal-launch. Both the user and the root unit carry the
// caller's marker verbatim when set and stay unchanged when it is unset, and
// the marker sits inside the allowlist, before the supervised program.
func TestUnitEnvironmentForwardsInteractiveHost(test *testing.T) {
	base := []string{"HOME=/base", "PATH=/usr/bin:/bin"}
	unit, receipt := "gentle-shell-0123456789abcdef", "/tmp/.gentle-unit-x/kernel.json"
	paths := map[string]struct {
		environment func(context.Context, []string, string, string) ([]string, error)
		arguments   func(string, bool, string, string, []string, []string) []string
	}{
		"user": {userUnitEnvironment, userServiceArgs},
		"root": {rootUnitEnvironment, rootServiceArgs},
	}
	for name, path := range paths {
		test.Run(name, func(test *testing.T) {
			isolateUnitEnvironment(test)
			today := []string{"HOME=/base", "PATH=/usr/bin:/bin", "GENTLE_SHELL_UNIT=" + unit, "GENTLE_SHELL_UNIT_RECEIPT=" + receipt, userLauncherOnPathIntent + "=1"}

			unsetInteractiveHost(test)
			got, err := path.environment(context.Background(), slices.Clone(base), unit, receipt)
			if err != nil || !reflect.DeepEqual(got, today) {
				test.Fatalf("unset marker changed the unit env: %q, %v; want %q", got, err, today)
			}

			test.Setenv(interactiveHostMarker, "1 verbatim=value")
			want := slices.Insert(slices.Clone(today), 4, interactiveHostMarker+"=1 verbatim=value")
			got, err = path.environment(context.Background(), slices.Clone(base), unit, receipt)
			if err != nil || !reflect.DeepEqual(got, want) {
				test.Fatalf("marker not forwarded verbatim into the unit env: %q, %v; want %q", got, err, want)
			}
			args := path.arguments(unit, false, "/owned/supervisor", "/caller/project", []string{"internal-launch"}, got)
			env, program := slices.Index(args, "-i"), slices.Index(args, UserCapabilityDrop())
			if marker := slices.Index(args, interactiveHostMarker+"=1 verbatim=value"); env < 0 || marker <= env || marker >= program {
				test.Fatalf("marker outside the env -i allowlist: %q", args)
			}
		})
	}
}
