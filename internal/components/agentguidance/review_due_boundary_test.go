package agentguidance

import (
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

// The provider's due decision, not a task boundary or failed assessment,
// controls entry into native review. Once it is due, the enabled switch already
// decided it: the review starts and nothing asks first.
func TestRoutingKeepsReviewDueAuthoritative(t *testing.T) {
	for _, agent := range []model.AgentID{model.AgentClaudeCode, model.AgentOpenCode} {
		t.Run(string(agent), func(t *testing.T) {
			body, err := RenderRouting(agent)
			if err != nil {
				t.Fatal(err)
			}
			for _, clause := range []string{
				"Review the pending slice only when `review_due` is true or the user explicitly asks",
				"otherwise preserve the pending boundary and proceed without starting review",
				"report the missing assessment proof; never infer `review_due` or construct a preflight transition",
				"Medium/high runs the native review only when `review_due` is true or the user explicitly asks",
				"it starts without asking whether to review",
				"When the user leaves this candidate unreviewed, obey and continue under ordinary policy",
				"Never skip an existing delivery gate",
				"The returned STATUS already carries the escalation; never append it again to STATUS or START.",
			} {
				if !strings.Contains(body, clause) {
					t.Errorf("missing provider-owned review entry clause %q", clause)
				}
			}
			for _, retired := range []string{
				"close the open slice first, assessing and reviewing it as the slice",
				"treat the commit as due and run the preflight STATUS",
				"Medium/high relays the existing candidate consent",
				"native review runs only on grant",
			} {
				if strings.Contains(body, retired) {
					t.Errorf("retains an unconditional native review route %q", retired)
				}
			}
		})
	}
}
