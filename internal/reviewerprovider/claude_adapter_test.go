package reviewerprovider

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

const claudeAdapterHelperEnvironment = "GENTLE_AI_REVIEWER_PROVIDER_CLAUDE_HELPER"
const claudeAdapterPromptPathEnvironment = "GENTLE_AI_REVIEWER_PROVIDER_CLAUDE_PROMPT_PATH"
const claudeAdapterArgumentsPathEnvironment = "GENTLE_AI_REVIEWER_PROVIDER_CLAUDE_ARGUMENTS_PATH"

func TestClaudeAdapterReturnsNoBytesWhenUnavailable(t *testing.T) {
	adapter := &ClaudeAdapter{LookPath: func(string) (string, error) { return "", errors.New("not found") }}
	raw, err := adapter.Review(context.Background(), NewInvocation([]byte("provider prompt")))
	if err == nil || !strings.Contains(err.Error(), "claude reviewer transport unavailable") {
		t.Fatalf("Review() error = %v, want unavailable transport error", err)
	}
	if raw != nil {
		t.Fatalf("Review() raw = %q with transport error, want no result bytes", raw)
	}
}

func TestClaudeAdapterUsesStdinAndReturnsUntouchedRawOutput(t *testing.T) {
	promptPath := filepath.Join(t.TempDir(), "prompt")
	argumentsPath := filepath.Join(t.TempDir(), "arguments")
	t.Setenv(claudeAdapterHelperEnvironment, "1")
	t.Setenv(claudeAdapterPromptPathEnvironment, promptPath)
	t.Setenv(claudeAdapterArgumentsPathEnvironment, argumentsPath)

	adapter := &ClaudeAdapter{
		LookPath: func(string) (string, error) { return "claude", nil },
		commandContext: func(ctx context.Context, _ string, arguments ...string) *exec.Cmd {
			return exec.CommandContext(ctx, os.Args[0], append([]string{"-test.run=^TestClaudeAdapterHelperProcess$", "--"}, arguments...)...)
		},
	}
	prompt := []byte("provider prompt\nwith bytes")
	raw, err := adapter.Review(context.Background(), NewInvocation(prompt))
	if err != nil {
		t.Fatal(err)
	}
	if want := []byte("raw\x00reviewer\xffoutput"); !bytes.Equal(raw, want) {
		t.Fatalf("Review() = %q, want untouched raw bytes %q", raw, want)
	}
	if got, err := os.ReadFile(promptPath); err != nil || !bytes.Equal(got, prompt) {
		t.Fatalf("reviewer stdin = %q, %v; want %q", got, err, prompt)
	}
	arguments, err := os.ReadFile(argumentsPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(arguments), string(prompt)) {
		t.Fatalf("claude arguments carried provider prompt: %q", arguments)
	}
	if strings.Contains(string(arguments), "--bare") {
		t.Fatal("claude arguments carry --bare: bare mode never reads OAuth or keychain credentials, so subscription-authenticated machines cannot run the reviewer")
	}
	for _, flag := range []string{"--print", "--output-format", "text", "--tools", "", "--setting-sources", "--system-prompt"} {
		if !strings.Contains(string(arguments), flag) {
			t.Fatalf("claude arguments = %q, missing %q", arguments, flag)
		}
	}
}

func TestClaudeAdapterExecutesWithSavedModelAndEffortOnlyWhenValid(t *testing.T) {
	for _, tc := range []struct {
		name       string
		model      model.ClaudeModelAlias
		effort     model.ClaudeEffort
		wantModel  string
		wantEffort string
	}{
		{"configured", model.ClaudeModelHaiku, model.ClaudeEffortDefault, "haiku", ""},
		{"missing", "", model.ClaudeEffortDefault, "", ""},
		{"invalid model", "unknown", model.ClaudeEffortLow, "", ""},
		{"opus low", model.ClaudeModelOpus, model.ClaudeEffortLow, "opus", "low"},
		{"opus medium", model.ClaudeModelOpus, model.ClaudeEffortMedium, "opus", "medium"},
		{"opus high", model.ClaudeModelOpus, model.ClaudeEffortHigh, "opus", "high"},
		{"opus xhigh", model.ClaudeModelOpus, model.ClaudeEffortXHigh, "opus", "xhigh"},
		{"opus max", model.ClaudeModelOpus, model.ClaudeEffortMax, "opus", "max"},
		{"sonnet max", model.ClaudeModelSonnet, model.ClaudeEffortMax, "sonnet", "max"},
		{"fable xhigh", model.ClaudeModelFable, model.ClaudeEffortXHigh, "fable", "xhigh"},
		{"default effort", model.ClaudeModelOpus, model.ClaudeEffortDefault, "opus", ""},
		{"invalid effort", model.ClaudeModelOpus, "invalid", "opus", ""},
		{"unsupported effort", model.ClaudeModelHaiku, model.ClaudeEffortLow, "haiku", ""},
		{"sonnet xhigh", model.ClaudeModelSonnet, model.ClaudeEffortXHigh, "sonnet", "xhigh"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			argumentsPath := filepath.Join(t.TempDir(), "arguments")
			t.Setenv(claudeAdapterHelperEnvironment, "1")
			t.Setenv(claudeAdapterPromptPathEnvironment, filepath.Join(t.TempDir(), "prompt"))
			t.Setenv(claudeAdapterArgumentsPathEnvironment, argumentsPath)
			adapter := &ClaudeAdapter{
				Model:    tc.model,
				Effort:   tc.effort,
				LookPath: func(string) (string, error) { return "claude", nil },
				commandContext: func(ctx context.Context, _ string, arguments ...string) *exec.Cmd {
					return exec.CommandContext(ctx, os.Args[0], append([]string{"-test.run=^TestClaudeAdapterHelperProcess$", "--"}, arguments...)...)
				},
			}
			raw, err := adapter.Review(context.Background(), NewInvocation([]byte("opaque prompt")))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(raw, []byte("raw\x00reviewer\xffoutput")) {
				t.Fatalf("Review() = %q, want untouched raw output", raw)
			}
			data, err := os.ReadFile(argumentsPath)
			if err != nil {
				t.Fatal(err)
			}
			args := strings.Split(string(data), "\n")
			for flag, want := range map[string]string{"--model": tc.wantModel, "--effort": tc.wantEffort} {
				count := 0
				for i, arg := range args {
					if arg != flag {
						continue
					}
					count++
					if want == "" || i+1 >= len(args) || args[i+1] != want {
						t.Fatalf("unexpected %s arguments: %q", flag, args)
					}
				}
				if want != "" && count != 1 {
					t.Fatalf("want exactly one %s %s in %q", flag, want, args)
				}
			}
			for i, arg := range args {
				if arg == "--setting-sources" && i+1 < len(args) && args[i+1] == "" {
					return
				}
			}
			t.Fatal("reviewer must retain empty setting sources")
		})
	}
}

// Issue #4039: the reviewer transport must launch the resolved client binary
// directly by argv, never through a shell that could split an unquoted path
// on its first space. This exercises the real (unmocked) commandContext, with
// the binary itself placed under a directory whose name contains a space --
// exactly the shape of a "Program Files" or per-user-profile install path --
// and asserts it launches and returns output normally.
func TestClaudeAdapterLaunchesBinaryWhosePathContainsASpace(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shebang script; the Windows .cmd/.bat quoting path is covered by windows_batch_cmdline_test.go")
	}
	scriptDir := filepath.Join(t.TempDir(), "Program Files", "claude cli")
	if err := os.MkdirAll(scriptDir, 0o755); err != nil {
		t.Fatal(err)
	}
	binaryPath := filepath.Join(scriptDir, "claude")
	script := "#!/bin/sh\ncat >/dev/null\nprintf 'stub reviewer output'\n"
	if err := os.WriteFile(binaryPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	adapter := &ClaudeAdapter{LookPath: func(string) (string, error) { return binaryPath, nil }}
	raw, err := adapter.Review(context.Background(), NewInvocation([]byte("provider prompt")))
	if err != nil {
		t.Fatalf("Review() error = %v, want the space-containing path to launch directly with no shell involved", err)
	}
	if string(raw) != "stub reviewer output" {
		t.Fatalf("Review() = %q, want %q", raw, "stub reviewer output")
	}
}

func TestClaudeAdapterSendsThePromptAsPlainTextInItsOwnEnvironment(t *testing.T) {
	t.Setenv(claudeAdapterHelperEnvironment, "environment")
	t.Setenv("CLAUDE_CODE_DISABLE_ATTACHMENTS", "0")
	adapter := &ClaudeAdapter{
		LookPath: func(string) (string, error) { return "claude", nil },
		commandContext: func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
			return exec.CommandContext(ctx, os.Args[0], "-test.run=^TestClaudeAdapterHelperProcess$")
		},
	}
	raw, err := adapter.Review(context.Background(), NewInvocation([]byte("provider prompt")))
	if err != nil {
		t.Fatal(err)
	}
	if want := "1 " + os.Getenv("PATH"); string(raw) != want {
		t.Fatalf("reviewer environment = %q, want attachments off and the rest inherited: %q", raw, want)
	}
}

func TestClaudeAdapterHelperProcess(t *testing.T) {
	mode := os.Getenv(claudeAdapterHelperEnvironment)
	if mode == "" {
		return
	}
	if mode == "stdout-failure" {
		_, _ = os.Stdout.WriteString("Not logged in · Please run /login\n" + strings.Repeat("second line ", 100))
		os.Exit(1)
	}
	if mode == "environment" {
		_, _ = os.Stdout.WriteString(os.Getenv("CLAUDE_CODE_DISABLE_ATTACHMENTS") + " " + os.Getenv("PATH"))
		os.Exit(0)
	}
	prompt, err := io.ReadAll(os.Stdin)
	if err != nil {
		os.Exit(1)
	}
	if err := os.WriteFile(os.Getenv(claudeAdapterPromptPathEnvironment), prompt, 0o600); err != nil {
		os.Exit(1)
	}
	if err := os.WriteFile(os.Getenv(claudeAdapterArgumentsPathEnvironment), []byte(strings.Join(os.Args[1:], "\n")), 0o600); err != nil {
		os.Exit(1)
	}
	_, _ = os.Stdout.Write([]byte("raw\x00reviewer\xffoutput"))
	os.Exit(0)
}

// Issue #3289: a child that prints its reason to stdout (`Not logged in`) and
// exits non-zero produced `claude reviewer transport failed: exit status 1:`
// with nothing after the colon, because only stderr was formatted.
func TestClaudeAdapterFailureNamesStdoutReasonWhenStderrIsEmpty(t *testing.T) {
	t.Setenv(claudeAdapterHelperEnvironment, "stdout-failure")
	t.Setenv(claudeAdapterPromptPathEnvironment, filepath.Join(t.TempDir(), "prompt"))
	t.Setenv(claudeAdapterArgumentsPathEnvironment, filepath.Join(t.TempDir(), "arguments"))
	adapter := &ClaudeAdapter{
		LookPath: func(string) (string, error) { return "claude", nil },
		commandContext: func(ctx context.Context, _ string, arguments ...string) *exec.Cmd {
			return exec.CommandContext(ctx, os.Args[0], append([]string{"-test.run=^TestClaudeAdapterHelperProcess$", "--"}, arguments...)...)
		},
	}
	raw, err := adapter.Review(context.Background(), NewInvocation([]byte("provider prompt")))
	if raw != nil || err == nil || !strings.Contains(err.Error(), "claude reviewer transport failed") || !strings.Contains(err.Error(), "Not logged in") ||
		strings.Contains(err.Error(), "\n") || strings.Contains(err.Error(), "second line") || len(err.Error()) > 700 {
		t.Fatalf("Review() = %q, %v; want a single-line bounded transport failure naming the stdout reason", raw, err)
	}
}
