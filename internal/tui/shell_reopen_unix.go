//go:build linux || darwin

package tui

import (
	"errors"
	"io"
	"os"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/term"
	"github.com/gentleman-programming/gentle-ai/v5/internal/shellinstaller"
)

const shellReopenOffer = "r: reopen updated Gentle Shell in this terminal  •  Enter: finish"

func reopenShell(target string) tea.Cmd {
	return tea.Exec(&shellTerminalLaunch{target: target}, func(err error) tea.Msg {
		return shellReopenResult{err}
	})
}

// Bubble Tea releases raw mode before Run and restores it before the result.
// Only hand off the standard streams when they are also the TUI's terminal.
type shellTerminalLaunch struct {
	target string
	stdin  io.Reader
	stdout io.Writer
	stderr io.Writer
}

func (c *shellTerminalLaunch) SetStdin(r io.Reader)  { c.stdin = r }
func (c *shellTerminalLaunch) SetStdout(w io.Writer) { c.stdout = w }
func (c *shellTerminalLaunch) SetStderr(w io.Writer) { c.stderr = w }

func (c *shellTerminalLaunch) Run() error {
	if c.stdin != os.Stdin || c.stdout != os.Stdout || c.stderr != os.Stderr ||
		!term.IsTerminal(os.Stdin.Fd()) || !term.IsTerminal(os.Stdout.Fd()) || !term.IsTerminal(os.Stderr.Fd()) {
		return errors.New("reopening Gentle Shell requires an interactive terminal")
	}
	return shellinstaller.ReopenUserShell(c.target)
}

func (m Model) finishShellReopen(err error) (tea.Model, tea.Cmd) {
	if err != nil {
		m.shellInstallRun.notice = "Update succeeded. Could not reopen; start Gentle Shell manually."
		return m, nil
	}
	m.shellChannelRestore = nil
	return m, tea.Quit
}
