//go:build linux || windows

package cli

import (
	"bytes"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/shellinstaller"
)

// shellLimitsHome points os.UserHomeDir at a fresh directory on Linux (HOME)
// and Windows (USERPROFILE).
func shellLimitsHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return home
}

func TestShellLimitsShowSetReset(t *testing.T) {
	home := shellLimitsHome(t)

	var out bytes.Buffer
	if err := RunShell([]string{"limits"}, &out); err != nil {
		t.Fatalf("show defaults: %v", err)
	}
	if want := "Gentle Shell unit limits (defaults)\n  cpus     4\n  memory   8G\n  swap     0\n  tasks    512\n"; out.String() != want {
		t.Fatalf("show defaults output:\n%q\nwant\n%q", out.String(), want)
	}

	out.Reset()
	if err := RunShell([]string{"limits", "--cpus", "1", "--memory", "12G", "--tasks", "2048"}, &out); err != nil {
		t.Fatalf("set: %v", err)
	}
	got, err := shellinstaller.LoadUserUnitLimits(home)
	want := shellinstaller.UserUnitLimits{MemoryMaxBytes: 12 << 30, SwapMaxBytes: 0, CPUs: 1, TasksMax: 2048}
	if err != nil || got != want {
		t.Fatalf("saved %+v (%v), want %+v", got, err, want)
	}
	if want := "Gentle Shell unit limits " + shellinstaller.UserUnitLimitsPath(home) + "\n  cpus     1\n  memory   12G\n  swap     0\n  tasks    2048\nApplies from the next Gentle Shell launch.\n"; out.String() != want {
		t.Fatalf("set output:\n%q\nwant\n%q", out.String(), want)
	}

	// Flags left out keep their saved value.
	out.Reset()
	if err := RunShell([]string{"limits", "--tasks", "4096"}, &out); err != nil {
		t.Fatalf("partial set: %v", err)
	}
	got, _ = shellinstaller.LoadUserUnitLimits(home)
	if got.MemoryMaxBytes != 12<<30 || got.CPUs != 1 || got.TasksMax != 4096 {
		t.Fatalf("partial set lost saved values: %+v", got)
	}

	out.Reset()
	if err := RunShell([]string{"limits", "--reset"}, &out); err != nil {
		t.Fatalf("reset: %v", err)
	}
	got, _ = shellinstaller.LoadUserUnitLimits(home)
	if got != shellinstaller.DefaultUserUnitLimits() || !strings.Contains(out.String(), "(defaults)") {
		t.Fatalf("reset left %+v:\n%s", got, out.String())
	}
}

// shellLimitsRefused runs each refused invocation against a saved setting and
// requires an error, no output and byte-identical saved setting.
func shellLimitsRefused(t *testing.T, home string, invocations [][]string) {
	t.Helper()
	if err := RunShell([]string{"limits", "--cpus", "1", "--memory", "2G", "--tasks", "1024"}, &bytes.Buffer{}); err != nil {
		t.Fatalf("seed setting: %v", err)
	}
	before, err := os.ReadFile(shellinstaller.UserUnitLimitsPath(home))
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range invocations {
		var out bytes.Buffer
		if err := RunShell(args, &out); err == nil || out.Len() != 0 {
			t.Fatalf("%v accepted or printed: %v %q", args, err, out.String())
		}
		after, err := os.ReadFile(shellinstaller.UserUnitLimitsPath(home))
		if err != nil || !bytes.Equal(before, after) {
			t.Fatalf("%v changed the saved setting: %v\n%s\nwant\n%s", args, err, after, before)
		}
	}
}

func TestShellLimitsRefusesInvalidValues(t *testing.T) {
	home := shellLimitsHome(t)
	shellLimitsRefused(t, home, [][]string{
		{"limits", "--cpus", "0"},
		{"limits", "--cpus", "100000"},
		{"limits", "--memory", "512M"},
		{"limits", "--memory", "lots"},
		{"limits", "--tasks", "63"},
		{"limits", "--tasks", "65537"},
		{"limits", "--reset", "--cpus", "2"},
		{"limits", "extra"},
	})
	if runtime.NumCPU() < 100000 {
		var out bytes.Buffer
		err := RunShell([]string{"limits", "--cpus", "100000"}, &out)
		if err == nil || !strings.Contains(err.Error(), "this machine has") {
			t.Fatalf("cpus above host count must name the host count, got %v", err)
		}
	}
}

func TestShellHelpMentionsLimits(t *testing.T) {
	var out bytes.Buffer
	if err := RunShell([]string{"--help"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "gentle-ai shell limits") {
		t.Fatalf("shell help does not document limits:\n%s", out.String())
	}
}
