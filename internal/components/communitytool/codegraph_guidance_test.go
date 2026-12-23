package communitytool

import "testing"

// Uninstall removes only released texts, so a changed text whose digest is not
// listed would stay in every prompt.
func TestCurrentCodeGraphGuidanceIsListedAsReleased(t *testing.T) {
	if !IsReleasedCodeGraphGuidance(CodeGraphGuidanceMarkdown()) {
		t.Fatal("append the SHA-256 of the new CodeGraphGuidanceMarkdown text to releasedCodeGraphGuidance and keep the previous ones")
	}
}
