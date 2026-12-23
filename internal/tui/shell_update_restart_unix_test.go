//go:build linux || darwin

package tui

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/gentleman-programming/gentle-ai/v5/internal/shellinstaller"
)

func TestUnixReopenRejectsRedirectedOutput(t *testing.T) {
	launch := &shellTerminalLaunch{target: t.TempDir()}
	launch.SetStdin(os.Stdin)
	launch.SetStdout(io.Discard)
	launch.SetStderr(os.Stderr)
	if err := launch.Run(); err == nil || !strings.Contains(err.Error(), "interactive terminal") {
		t.Fatalf("expected terminal refusal before launch, got %v", err)
	}
}

func TestUnixUpdateRestart(t *testing.T) {
	for _, outcome := range []string{"success", "launch failure", "decline", "cancel", "failed", "idle"} {
		t.Run(outcome, func(t *testing.T) {
			unsetShellRunEnv(t)
			root := filepath.Join(t.TempDir(), "updated shell")
			t.Setenv("GENTLE_AI_RECONFIGURE_TARGET", root)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			calls := 0
			m := Model{Screen: ScreenShellInstall, Width: 100, Height: 32}.WithShellInstallRunner(func(_ context.Context, req shellinstaller.UserInstallRequest, _ func(shellinstaller.UserInstallProgress)) error {
				calls++
				if req.Destination != root {
					t.Fatalf("wrong update destination %q", req.Destination)
				}
				if outcome == "failed" {
					return errors.New("update failed")
				}
				return nil
			})
			m.shellInstallSelection.Request = shellinstaller.UserInstallRequest{Destination: root, Mode: "separate"}
			m.shellInstallRun = &shellInstallRun{cancel: cancel, steps: []shellInstallStep{{Label: "Update"}}}
			events := make(chan shellInstallEvent, 1)
			m.shellInstallEvents = events
			update := func(msg tea.Msg) tea.Cmd {
				next, cmd := m.Update(msg)
				m = next.(Model)
				return cmd
			}
			enter := tea.KeyMsg{Type: tea.KeyEnter}
			reopen := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}}
			wait := waitShellInstallEvent(events)
			if outcome != "idle" {
				for i := 0; i < 2; i++ {
					recheck := make(chan struct{})
					update(shellInstallEvent{active: true, recheck: recheck, err: errors.New("still running")})
					assertViewContains(t, m.View(), "Enter: recheck", "Esc: cancel")
					if update(reopen) != nil {
						t.Fatal("reopen while busy")
					}
					if outcome == "cancel" {
						wait = update(tea.KeyMsg{Type: tea.KeyEsc})
						if ctx.Err() == nil {
							t.Fatal("worker not cancelled")
						}
						break
					}
					wait = update(enter)
					select {
					case <-recheck:
					default:
						t.Fatal("worker not released to recheck")
					}
				}
			}
			err := ctx.Err()
			if err == nil {
				err = m.shellInstallRunner(ctx, m.shellInstallSelection.Request, nil)
			}
			events <- shellInstallEvent{done: true, err: err}
			update(wait())
			if (calls == 0) != (outcome == "cancel") {
				t.Fatalf("worker calls = %d", calls)
			}
			if err != nil || outcome == "idle" {
				if strings.Contains(m.View(), "r: reopen") || update(reopen) != nil {
					t.Fatal("unexpected restart offer or command")
				}
				return
			}
			assertViewContains(t, m.View(), "r: reopen", "this terminal", "Enter: finish")
			if outcome == "decline" {
				if _, ok := update(enter)().(tea.QuitMsg); !ok {
					t.Fatal("declining should quit")
				}
				return
			}
			cmd := update(reopen)
			if cmd == nil || update(reopen) != nil || update(enter) != nil || os.Getenv("GENTLE_AI_RECONFIGURE_TARGET") != "" {
				t.Fatal("expected one exclusive handoff after clearing update environment")
			}
			if _, direct := cmd().(shellReopenResult); direct {
				t.Fatal("launched without releasing the terminal")
			}
			if outcome == "launch failure" {
				if update(shellReopenResult{errors.New("sensitive detail")}) != nil || strings.Contains(m.View(), "sensitive detail") {
					t.Fatal("reopen failure quit or leaked details")
				}
				assertViewContains(t, m.View(), "Installation complete", "Update succeeded", "manually")
			} else if _, ok := update(shellReopenResult{})().(tea.QuitMsg); !ok {
				t.Fatal("installer did not finish when Shell exited")
			}
			if update(reopen) != nil || m.shellInstallRun.err != nil {
				t.Fatal("restart repeated or changed successful result")
			}
		})
	}
}
