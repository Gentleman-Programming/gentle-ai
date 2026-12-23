package tui

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/gentleman-programming/gentle-ai/v5/internal/shellinstaller"
)

// A fixture image under the target, running with its cwd outside it, can
// be renamed on Windows. Wait for EOF to exit normally, never kill it.
func TestUpdateProcessFixture(t *testing.T) {
	if os.Getenv("UPDATE_FIXTURE_CHILD") == "1" {
		_, _ = io.Copy(io.Discard, os.Stdin)
	}
}

func TestUpdateRestart(t *testing.T) {
	for _, outcome := range []string{"success", "cancel", "failed", "idle", "clean"} {
		t.Run(outcome, func(t *testing.T) {
			unsetShellRunEnv(t)
			root := t.TempDir()
			if outcome != "clean" {
				t.Setenv("GENTLE_AI_RECONFIGURE_TARGET", root)
			}
			active := outcome != "idle" && outcome != "clean"
			var release func()
			if active {
				exe, err := os.Executable()
				if err != nil {
					t.Fatal(err)
				}
				image, err := os.ReadFile(exe)
				if err != nil {
					t.Fatal(err)
				}
				path := filepath.Join(root, "supervisor.exe")
				if err := os.WriteFile(path, image, 0700); err != nil {
					t.Fatal(err)
				}
				child := exec.Command(path, "-test.run=^TestUpdateProcessFixture$")
				child.Env = append(os.Environ(), "UPDATE_FIXTURE_CHILD=1")
				pipe, err := child.StdinPipe()
				if err != nil {
					t.Fatal(err)
				}
				if err := child.Start(); err != nil {
					t.Fatal(err)
				}
				release = func() {
					if child.ProcessState == nil {
						_ = pipe.Close()
						if err := child.Wait(); err != nil {
							t.Error(err)
						}
					}
				}
				defer release()
			}
			calls := 0
			m := Model{Screen: ScreenShellInstall, Width: 110, Height: 35}.WithShellInstallRunner(func(context.Context, shellinstaller.UserInstallRequest, func(shellinstaller.UserInstallProgress)) error {
				calls++
				if outcome == "failed" {
					return errors.New("verification refused")
				}
				return nil
			})
			next, cmd := m.launchShellInstall(shellinstaller.UserInstallRequest{Destination: root, Mode: "separate"}, false)
			m = next.(Model)
			drain := func() {
				for cmd != nil && !m.shellInstallRun.done {
					next, cmd = m.Update(cmd())
					m = next.(Model)
				}
			}
			drain()
			if active {
				assertViewContains(t, m.View(), "supervisor.exe", "Enter: recheck", "Esc: cancel", "outside")
				if calls != 0 {
					t.Fatal("worker started before release")
				}
				if outcome == "success" {
					next, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
					m = next.(Model)
					drain()
					assertViewContains(t, m.View(), "supervisor.exe", "Enter: recheck")
					if calls != 0 {
						t.Fatal("recheck bypassed an active process")
					}
				}
				release()
				key := tea.KeyEnter
				if outcome == "cancel" {
					key = tea.KeyEsc
				}
				next, cmd = m.Update(tea.KeyMsg{Type: key})
				m = next.(Model)
				drain()
			}
			if (calls == 0) != (outcome == "cancel") || calls > 1 {
				t.Fatalf("worker calls = %d", calls)
			}
			view := m.View()
			if strings.Contains(view, "r: reopen") != (outcome == "success") {
				t.Fatalf("incorrect restart offer:\n%s", view)
			}
			if outcome == "success" {
				m.Height = 9
				if strings.Count(m.View(), "\n") >= m.Height {
					t.Fatal("restart offer scrolls off the terminal")
				}
				next, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
				if cmd == nil {
					t.Fatal("reopen ignored")
				}
				next, _ = next.(Model).Update(cmd())
				assertViewContains(t, next.(Model).View(), "Installation complete", "could not reopen")
			}
		})
	}
}
