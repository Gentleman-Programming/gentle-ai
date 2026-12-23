package shellinstaller

import (
	"fmt"
	"os"
	"strings"

	"github.com/gentleman-programming/gentle-ai/v5/internal/update"
)

// userHomebrewPrefixes are the shared Homebrew trees whose admin-group 0775
// directories the supervisor provenance check refuses as ancestors (#5814
// keeps that refusal). Paths use "/" on every OS so the rule stays testable.
var userHomebrewPrefixes = []string{"/opt/homebrew", "/usr/local/Cellar", "/usr/local/Homebrew"}

// userHomebrewRemediation composes the Homebrew remediation at use time. The
// source-install fallback follows the current release instead of pinning the
// tag of whichever release shipped this string (issue #6442): a pinned tag
// sends a reader on 5.2.0 back to v5.0.0.
func userHomebrewRemediation() string {
	return "; gentle-ai was started from Homebrew's shared prefix, whose group-writable directories it does not trust as a supervisor ancestor. " +
		"Keep Homebrew as it is (do not change Homebrew permissions) and run gentle-ai from a private directory instead: " +
		"either `" + update.GentleAISourceInstallCommand("") + "` into your own GOBIN, " +
		"or copy the gentle-ai binary into a user-owned 0755 directory (for example ~/.local/bin) and run it from there"
}

// userHomebrewHint returns the remediation appended to a supervisor ancestor
// refusal when the refused path lies in a Homebrew prefix, and "" otherwise.
func userHomebrewHint(path string) string {
	for _, prefix := range userHomebrewPrefixes {
		if path == prefix || strings.HasPrefix(path, prefix+"/") {
			return userHomebrewRemediation()
		}
	}
	return ""
}

// userSupervisorAncestorRefusal is the action-time refusal of an unsafe
// supervisor ancestor; a Homebrew ancestor adds its private-directory hint.
func userSupervisorAncestorRefusal(path string, owner uint32, mode os.FileMode) error {
	return privateError("source", fmt.Errorf("supervisor ancestor refused: path=%q owner=%d mode=%#o%s", path, owner, mode, userHomebrewHint(path)))
}
