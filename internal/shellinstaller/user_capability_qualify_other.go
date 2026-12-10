//go:build !linux && !darwin

package shellinstaller

import (
	"context"
	"errors"
)

// QualifyCapabilityDrop refuses here: no capability-clearing helper custody
// backend exists outside Linux and macOS, matching this package's
// unsupported-platform contract.
func QualifyCapabilityDrop(context.Context, string) error {
	return errors.New("capability-clearing helper qualification requires Linux or macOS")
}
