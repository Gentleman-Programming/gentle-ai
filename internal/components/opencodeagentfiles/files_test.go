package opencodeagentfiles

import (
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

// The verifier is emitted as a native V2 agent file, and that file is what runs.
// Its shared verification method must be inlined there, not left as a carrier.
func TestRenderInlinesVerifyMethod(t *testing.T) {
	rendered, err := Render(model.AgentOpenCode, "gentle-ai-verify")
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	if strings.Contains(rendered, "{{GENTLE_AI_VERIFY_METHOD}}") {
		t.Fatal("rendered verifier still carries the unexpanded verification method marker")
	}
	if !strings.Contains(rendered, "# Shared Verification Method") {
		t.Fatal("rendered verifier does not contain the shared verification method")
	}
}
