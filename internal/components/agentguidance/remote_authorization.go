package agentguidance

import (
	"strings"

	"github.com/gentleman-programming/gentle-ai/v5/internal/assets"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/filemerge"
)

// RemoteAuthorizationSectionID names the managed section that carries the
// behavioral boundary inside a guidance carrier.
const RemoteAuthorizationSectionID = "remote-authorization"

// InjectRemoteAuthorization projects the canonical behavioral boundary into a
// prompt without changing native permissions. Repeated projection is a no-op.
// Executor integrations can reuse it without importing coordinator routing.
func InjectRemoteAuthorization(prompt string) string {
	contract := assets.MustRead("generic/remote-authorization-contract.md")
	return filemerge.InjectMarkdownSection(prompt, RemoteAuthorizationSectionID, strings.TrimSpace(contract))
}
