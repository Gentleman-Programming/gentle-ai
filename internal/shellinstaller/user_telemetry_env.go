package shellinstaller

import (
	"os"

	"github.com/gentleman-programming/gentle-ai/v5/internal/telemetry"
)

// userTelemetryOptOutEnvironment carries the installing user's telemetry
// opt-out into a worker whose environment is rebuilt from scratch. The caller
// resolves it because the worker lacks the variables that locate the user's
// state, such as GENTLE_AI_HOME. A choice that cannot be resolved counts as off.
func userTelemetryOptOutEnvironment(home string) []string {
	if optOut, err := telemetry.CarriedOptOut(home, os.Getenv); err == nil && optOut == nil {
		return nil
	}
	return []string{"GENTLE_AI_TELEMETRY=0"}
}
