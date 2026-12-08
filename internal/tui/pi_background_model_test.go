package tui

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/gentleman-programming/gentle-ai/v5/internal/cli"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
	"github.com/gentleman-programming/gentle-ai/v5/internal/opencode"
	"github.com/gentleman-programming/gentle-ai/v5/internal/pipeline"
	"github.com/gentleman-programming/gentle-ai/v5/internal/planner"
	"github.com/gentleman-programming/gentle-ai/v5/internal/state"
	"github.com/gentleman-programming/gentle-ai/v5/internal/system"
	"github.com/gentleman-programming/gentle-ai/v5/internal/tui/screens"
)

func piSDDReviewModel(background model.PiBackgroundIntent) Model {
	m := NewModel(system.DetectionResult{}, "dev")
	m.Screen = ScreenReview
	m.Cursor = 0
	m.Selection.Agents = []model.AgentID{model.AgentPi}
	m.Selection.Components = []model.ComponentID{model.ComponentEngram}
	m.PiBackgroundIntent = background
	return m
}

func TestPiBackgroundPromptVisibility(t *testing.T) {
	t.Setenv(cli.PiBackgroundSubagentsEnv, "")
	m := piSDDReviewModel("")

	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	state := updated.(Model)
	if state.Screen != ScreenPiBackground {
		t.Fatalf("screen = %v, want ScreenPiBackground", state.Screen)
	}
	if !strings.Contains(state.View(), "Enable managed background subagents (recommended)") {
		t.Fatalf("pi background prompt missing recommended enable choice:\n%s", state.View())
	}
	if state.Cursor != 0 || screens.PiBackgroundOptions()[0] != "Enable managed background subagents (recommended)" {
		t.Fatalf("default cursor = %d on %q, want the enable choice", state.Cursor, screens.PiBackgroundOptions()[state.Cursor])
	}
}

func TestPiBackgroundPriorStateSkipsPrompt(t *testing.T) {
	t.Setenv(cli.PiBackgroundSubagentsEnv, "")
	for _, tt := range []struct {
		name        string
		prior       model.PiBackgroundIntent
		recorded    bool
		gentlePi    bool
		want        model.PiBackgroundIntent
		wantPersist model.PiBackgroundIntent
	}{
		{name: "on", prior: model.PiBackgroundOn, want: model.PiBackgroundOn},
		{name: "off after the switch", prior: model.PiBackgroundOff, recorded: true, want: model.PiBackgroundOff},
		{name: "off is switched on once", prior: model.PiBackgroundOff, want: model.PiBackgroundOn, wantPersist: model.PiBackgroundOn},
		{name: "off kept when gentle-pi already recorded its marker", prior: model.PiBackgroundOff, gentlePi: true, want: model.PiBackgroundOff, wantPersist: model.PiBackgroundOff},
	} {
		t.Run(tt.name, func(t *testing.T) {
			configDir := t.TempDir()
			t.Setenv("GENTLE_AI_PI_CONFIG_DIR", configDir)
			if tt.gentlePi {
				if err := os.WriteFile(filepath.Join(configDir, "background-subagents-default-on.json"), []byte("{\"schema\":\"gentle-pi.background-subagents-default-on/v1\"}\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			m := NewModel(system.DetectionResult{}, "dev", state.InstallState{PiBackgroundIntent: tt.prior, PiBackgroundDefaultOnApplied: tt.recorded})
			m.Screen = ScreenReview
			m.Cursor = 0
			m.Selection.Agents = []model.AgentID{model.AgentPi}
			m.Selection.Components = []model.ComponentID{model.ComponentEngram}
			updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
			state := updated.(Model)
			if state.Screen != ScreenInstalling {
				t.Fatalf("screen = %v, want ScreenInstalling", state.Screen)
			}
			if state.PiBackgroundIntent != tt.want || state.PiBackgroundPersist != tt.wantPersist {
				t.Fatalf("pi background intent/persist = %q/%q, want %q/%q", state.PiBackgroundIntent, state.PiBackgroundPersist, tt.want, tt.wantPersist)
			}
			if cmd == nil {
				t.Fatal("install command = nil")
			}
		})
	}
}

func TestPiBackgroundChoiceFeedsInstall(t *testing.T) {
	for _, tt := range []struct {
		name   string
		cursor int
		want   model.PiBackgroundIntent
	}{
		{name: "enable managed background", cursor: 0, want: model.PiBackgroundOn},
		{name: "keep foreground", cursor: 1, want: model.PiBackgroundOff},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m := piSDDReviewModel("")
			m.Screen = ScreenPiBackground
			m.Cursor = tt.cursor
			var got model.PiBackgroundIntent
			var gotPersist model.PiBackgroundIntent
			m.ExecuteFn = func(_ model.Selection, _ planner.ResolvedPlan, _ system.DetectionResult, _, _ model.OpenCodeBackgroundIntent, piBackground, piPersist model.PiBackgroundIntent, _ pipeline.ProgressFunc) pipeline.ExecutionResult {
				got = piBackground
				gotPersist = piPersist
				return pipeline.ExecutionResult{}
			}

			updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
			state := updated.(Model)
			if state.Screen != ScreenInstalling || state.PiBackgroundIntent != tt.want || state.PiBackgroundPersist != tt.want {
				t.Fatalf("screen/pi background = %v/%q/%q, want installing/%q/%q", state.Screen, state.PiBackgroundIntent, state.PiBackgroundPersist, tt.want, tt.want)
			}
			if cmd == nil {
				t.Fatal("install command = nil")
			}
			if result, ok := cmd().(tea.BatchMsg); ok {
				for _, command := range result {
					if command == nil {
						continue
					}
					if _, ok := command().(PipelineDoneMsg); ok {
						break
					}
				}
			}
			if got != tt.want || gotPersist != tt.want {
				t.Fatalf("executor pi background/persist = %q/%q, want %q/%q", got, gotPersist, tt.want, tt.want)
			}
		})
	}
}

func TestPiBackgroundCancellationLeavesChoiceUnchanged(t *testing.T) {
	t.Setenv(cli.PiBackgroundSubagentsEnv, "")
	for _, tt := range []struct {
		name string
		key  tea.KeyMsg
	}{
		{name: "escape", key: tea.KeyMsg{Type: tea.KeyEsc}},
		{name: "back option", key: tea.KeyMsg{Type: tea.KeyEnter}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m := piSDDReviewModel("")
			updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
			state := updated.(Model)
			if state.Screen != ScreenPiBackground {
				t.Fatalf("screen = %v, want ScreenPiBackground", state.Screen)
			}
			if tt.name == "back option" {
				state.Cursor = len(screens.PiBackgroundOptions())
			}

			updated, _ = state.Update(tt.key)
			state = updated.(Model)
			if state.Screen != ScreenReview || state.PiBackgroundIntent != "" || state.PiBackgroundPersist != "" {
				t.Fatalf("cancelled state = %v/%q/%q, want review/empty/empty", state.Screen, state.PiBackgroundIntent, state.PiBackgroundPersist)
			}
		})
	}
}

func TestOpenCodeBackgroundPromptChainsIntoPiBackground(t *testing.T) {
	t.Setenv(cli.OpenCodeBackgroundSubagentsEnv, "")
	t.Setenv(cli.PiBackgroundSubagentsEnv, "")
	m := piSDDReviewModel("")
	m.Selection.Agents = []model.AgentID{model.AgentOpenCode, model.AgentPi}
	m.Selection.Components = []model.ComponentID{model.ComponentSDD}

	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	state := updated.(Model)
	if state.Screen != ScreenOpenCodeBackground {
		t.Fatalf("screen = %v, want ScreenOpenCodeBackground first", state.Screen)
	}
	state.Cursor = 0 // enable managed OpenCode background
	updated, _ = state.Update(tea.KeyMsg{Type: tea.KeyEnter})
	state = updated.(Model)
	if state.Screen != ScreenPiBackground {
		t.Fatalf("screen = %v, want ScreenPiBackground after OpenCode choice", state.Screen)
	}
	if state.BackgroundIntent != model.OpenCodeBackgroundOn || state.BackgroundPersist != model.OpenCodeBackgroundOn {
		t.Fatalf("opencode choice lost: %q/%q", state.BackgroundIntent, state.BackgroundPersist)
	}
}

func TestPiBackgroundSwitchWaitsForASelectionWithPi(t *testing.T) {
	t.Setenv(cli.PiBackgroundSubagentsEnv, "")
	t.Setenv("GENTLE_AI_PI_CONFIG_DIR", t.TempDir())
	m := NewModel(system.DetectionResult{}, "dev", state.InstallState{PiBackgroundIntent: model.PiBackgroundOff})
	m.Screen = ScreenReview
	m.Cursor = 0
	m.Selection.Agents = []model.AgentID{model.AgentClaudeCode}
	m.Selection.Components = []model.ComponentID{model.ComponentEngram}
	var gotPersist model.PiBackgroundIntent = "unset"
	m.ExecuteFn = func(_ model.Selection, _ planner.ResolvedPlan, _ system.DetectionResult, _, _ model.OpenCodeBackgroundIntent, _, piPersist model.PiBackgroundIntent, _ pipeline.ProgressFunc) pipeline.ExecutionResult {
		gotPersist = piPersist
		return pipeline.ExecutionResult{}
	}
	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	state := updated.(Model)
	if state.Screen != ScreenInstalling || state.PiBackgroundIntent != model.PiBackgroundOff || state.PiBackgroundPersist != "" {
		t.Fatalf("non-pi run = %v/%q/%q, want installing/off/empty", state.Screen, state.PiBackgroundIntent, state.PiBackgroundPersist)
	}
	if cmd == nil {
		t.Fatal("install command = nil")
	}
	if result, ok := cmd().(tea.BatchMsg); ok {
		for _, command := range result {
			if command == nil {
				continue
			}
			if _, ok := command().(PipelineDoneMsg); ok {
				break
			}
		}
	}
	if gotPersist != "" {
		t.Fatalf("executor pi persist = %q, want empty for a run without pi", gotPersist)
	}
}

func TestPiBackgroundChoiceSurvivesBackFromOpenCodeSDKConfirm(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "xdg"))
	t.Setenv("GENTLE_AI_PI_CONFIG_DIR", filepath.Join(home, "pi-config"))
	t.Setenv(cli.PiBackgroundSubagentsEnv, "")
	t.Setenv(cli.OpenCodeBackgroundSubagentsEnv, "")
	oldVersion := opencode.VersionRunnerOverride
	t.Cleanup(func() { opencode.VersionRunnerOverride = oldVersion })
	opencode.VersionRunnerOverride = func(context.Context, opencode.Command) (opencode.CommandOutput, error) {
		return opencode.CommandOutput{Stdout: []byte("2.0.18")}, nil
	}
	if err := os.MkdirAll(filepath.Join(home, "xdg", "opencode"), 0o755); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	npm, script := "npm", "#!/bin/sh\nexit 0\n"
	if runtime.GOOS == "windows" {
		npm, script = "npm.cmd", "@exit /b 0\r\n"
	}
	if err := os.WriteFile(filepath.Join(bin, npm), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	m := piSDDReviewModel("")
	m.Selection.Agents = []model.AgentID{model.AgentOpenCode, model.AgentPi}
	m.DependencyPlan.Agents = m.Selection.Agents
	m.BackgroundIntent = model.OpenCodeBackgroundOff
	enter := func(m Model) Model {
		t.Helper()
		updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
		return updated.(Model)
	}

	state := enter(m)
	if state.Screen != ScreenPiBackground {
		t.Fatalf("screen = %v, want ScreenPiBackground", state.Screen)
	}
	state.Cursor = 1 // Keep foreground: an explicit off.
	state = enter(state)
	if state.Screen != ScreenOpenCodeSDKConfirm {
		t.Fatalf("screen = %v, want ScreenOpenCodeSDKConfirm (err %v)", state.Screen, state.Err)
	}
	state = enter(state) // Back is the default choice.
	if state.Screen != ScreenReview {
		t.Fatalf("screen = %v, want ScreenReview after Back", state.Screen)
	}
	state.Cursor = 0
	state = enter(state)
	if state.Screen != ScreenOpenCodeSDKConfirm {
		t.Fatalf("screen = %v, want ScreenOpenCodeSDKConfirm again (err %v)", state.Screen, state.Err)
	}
	if state.PiBackgroundIntent != model.PiBackgroundOff || state.PiBackgroundPersist != model.PiBackgroundOff {
		t.Fatalf("pi background intent/persist = %q/%q, want the explicit off kept", state.PiBackgroundIntent, state.PiBackgroundPersist)
	}
}
