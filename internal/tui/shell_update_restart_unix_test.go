//go:build linux || darwin

package tui

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestUnixUpdateRecheckWithoutUnsupportedReopen(t *testing.T) {
	m := Model{Screen: ScreenShellInstall, Width: 100, Height: 32}
	m.shellInstallRun = &shellInstallRun{steps: []shellInstallStep{{Label: "Update"}}}
	next, _ := m.Update(shellInstallEvent{active: true, recheck: make(chan struct{}), err: errors.New("still running")})
	assertViewContains(t, next.View(), "Enter: recheck", "Esc: cancel")
	next, _ = next.Update(tea.KeyMsg{Type: tea.KeyEnter})
	next, _ = next.Update(shellInstallEvent{done: true})
	_, cmd := next.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	if strings.Contains(next.View(), "r: reopen") || cmd != nil {
		t.Fatal("offered unsupported Unix reopen after recheck")
	}
}
