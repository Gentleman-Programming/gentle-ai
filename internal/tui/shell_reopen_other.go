//go:build !linux && !darwin

package tui

import (
	tea "github.com/charmbracelet/bubbletea"
	"github.com/gentleman-programming/gentle-ai/v5/internal/shellinstaller"
)

const shellReopenOffer = "r: reopen updated Gentle Shell  •  Enter: finish"

func reopenShell(target string) tea.Cmd {
	return func() tea.Msg { return shellReopenResult{shellinstaller.ReopenUserShell(target)} }
}

func (m Model) finishShellReopen(err error) (tea.Model, tea.Cmd) {
	m.shellInstallRun.notice = "Started Gentle Shell in a new console."
	if err != nil {
		m.shellInstallRun.notice = "Update succeeded but could not reopen Gentle Shell: " + err.Error()
	}
	return m, nil
}
