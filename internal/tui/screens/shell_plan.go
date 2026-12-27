package screens

import (
	"fmt"
	"strings"

	"github.com/gentleman-programming/gentle-ai/v5/internal/tui/styles"
)

// RenderShellPlan lists the installation steps the host worker will complete in
// order after the terminal is restored. It grants no installation authority.
// A short terminal drops steps before the telemetry choice and the controls.
func RenderShellPlan(steps []string, width, height int, telemetry ...string) string {
	if width <= 0 || height <= 0 {
		return ""
	}
	lines := []string{styles.TitleStyle.Render("Installation plan")}
	for index, step := range steps {
		lines = append(lines, fmt.Sprintf("  %d. %s", index+1, step))
	}
	var footer []string
	if len(telemetry) > 0 {
		footer = append([]string{""}, telemetry...)
	}
	footer = append(footer, "", styles.HelpStyle.Render("Enter: install • Esc: back"))
	footer = footer[max(0, len(footer)-height):]
	lines = lines[:min(len(lines), height-len(footer))]
	return strings.Join(append(lines, footer...), "\n")
}
