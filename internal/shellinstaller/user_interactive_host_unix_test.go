//go:build linux || darwin

package shellinstaller

import (
	"reflect"
	"strings"
	"testing"
)

// The delegated unit rebuilds its environment from scratch with `env -i`, so the
// desktop-host marker the Gentle Shell server sets on the supervisor never reaches
// gentle-pi unless it is listed here. Without it gentle-pi publishes no desktop
// feed, and every subscription card that reads one hangs on "Reading its
// subscriptions..." (Gentleman-Programming/gentle-ai#6472).
func TestUserInteractiveHostEnvironment(test *testing.T) {
	test.Setenv("GENTLE_SHELL_INTERACTIVE_HOST", "1")
	if got, want := userInteractiveHostEnvironment(), []string{"GENTLE_SHELL_INTERACTIVE_HOST=1"}; !reflect.DeepEqual(got, want) {
		test.Fatalf("userInteractiveHostEnvironment() = %q, want %q", got, want)
	}
	test.Setenv("GENTLE_SHELL_INTERACTIVE_HOST", "")
	if got := userInteractiveHostEnvironment(); got != nil {
		test.Fatalf("unset marker forwarded as %q", got)
	}
}

// The marker must ride inside the `env -i` allowlist, not outside it: an entry
// appended after the program name would be read as an argument of the supervised
// `shell` subcommand.
func TestUserServiceCarriesInteractiveHost(test *testing.T) {
	test.Setenv("GENTLE_SHELL_INTERACTIVE_HOST", "1")
	args := userServiceArgs("gentle-shell-0123456789abcdef", false, "/owned/supervisor", "/caller/project", nil, userInteractiveHostEnvironment())
	joined := strings.Join(args, "\n")
	if !strings.Contains(joined, "/usr/bin/env\n-i\nGENTLE_SHELL_INTERACTIVE_HOST=1\n") {
		test.Fatalf("marker outside the allowlist: %q", joined)
	}
}
