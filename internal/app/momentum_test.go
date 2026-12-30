package app

import (
	"bytes"
	"os"
	"testing"
)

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
		{"momentum", "hook", "--agent", "codex", "extra"},
	} {
		err := RunArgs(args, &out)
		if err == nil || err.Error() != "usage: gentle-ai momentum hook --agent <claude-code|codex>" || out.Len() != 0 {
			t.Errorf("%v: %v, %q", args, err, out.String())
		}
	}
	if err := RunArgs([]string{"momentum", "hook", "--agent", "codex"}, &out); err != nil || out.Len() != 0 {
		t.Fatalf("empty hook: %v, %q", err, out.String())
	}
}
