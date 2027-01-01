package app

import (
	"bytes"
	"os"
	"testing"
)

func TestMomentumHelp(t *testing.T) {
	var out bytes.Buffer
	const want = "\n  momentum hook --agent claude-code\n               Read one host hook event from stdin; reassess active work at most once\n"
	if err := RunArgs([]string{"--help"}, &out); err != nil || !bytes.Contains(out.Bytes(), []byte(want)) {
		t.Fatalf("missing Momentum help %q: %v, %q", want, err, out.String())
	}
}

func TestMomentumBypassesDetection(t *testing.T) {
	t.Setenv("GENTLE_AI_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	in, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	stdin, check := os.Stdin, ensureCurrentOSSupported
	defer func() { os.Stdin, ensureCurrentOSSupported = stdin, check }()
	os.Stdin = in
	ensureCurrentOSSupported = func() error {
		t.Fatal("hook reached platform setup")
		return nil
	}
	var out bytes.Buffer
	for _, args := range [][]string{
		{"momentum", "hook", "--agent", "unknown"},
		{"momentum", "hook", "--agent", "codex"},
		{"momentum", "hook", "--agent", "claude-code", "extra"},
	} {
		err := RunArgs(args, &out)
		if err == nil || err.Error() != "usage: gentle-ai momentum hook --agent claude-code" || out.Len() != 0 {
			t.Errorf("%v: %v, %q", args, err, out.String())
		}
	}
	if err := RunArgs([]string{"momentum", "hook", "--agent", "claude-code"}, &out); err != nil || out.Len() != 0 {
		t.Fatalf("empty hook: %v, %q", err, out.String())
	}
}
