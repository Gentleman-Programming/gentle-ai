//go:build linux || darwin

package shellinstaller

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// Exercise the handoff after manifest verification without a pinned Node
// distribution. The real binding must select this supervisor with no old args.
func TestUnixReopenForegroundBinding(t *testing.T) {
	root := filepath.Join(userUnixTempRoot(t), "updated shell's target")
	if err := os.MkdirAll(filepath.Join(root, "bin"), 0700); err != nil {
		t.Fatal(err)
	}
	binding := userManifestBinding(root, "gentle-shell", userManifest{})
	if err := os.WriteFile(filepath.Join(root, "bin", "gentle-shell"), []byte(binding), 0700); err != nil {
		t.Fatal(err)
	}
	supervisor := "#!/bin/sh\nprintf '%s\\n' \"$@\" >> \"${0%/*}/launches\"\n"
	if err := os.WriteFile(filepath.Join(root, "supervisor"), []byte(supervisor), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", "")
	if err := userRunShellBinding(root); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(root, "launches"))
	if err != nil || string(got) != "shell\nlaunch\n"+root+"\n" {
		t.Fatalf("foreground invocation = %q, err = %v", got, err)
	}
}

func TestUnixReopenDistinguishesStartFailureFromExit(t *testing.T) {
	root := userUnixTempRoot(t)
	launcher := filepath.Join(root, "bin", "gentle-shell")
	if err := os.Mkdir(filepath.Dir(launcher), 0700); err != nil {
		t.Fatal(err)
	}
	if err := userRunShellBinding(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing launcher: %v", err)
	}
	script := "#!/bin/sh\n: > \"${0%/*}/started\"\nexit 7\n"
	if err := os.WriteFile(launcher, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	if err := userRunShellBinding(root); err != nil {
		t.Errorf("session exit reported as launch failure: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "bin", "started")); err != nil {
		t.Fatalf("session did not run: %v", err)
	}
}

func TestUnixReopenRefusesUnverifiedLauncher(t *testing.T) {
	root := userRecordedInstallFixture(t)
	marker := filepath.Join(root, "started")
	if err := os.WriteFile(filepath.Join(root, "bin", "gentle-shell"), []byte("#!/bin/sh\n: > \"${0%/*}/../started\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"relative", root + "/.", root} {
		if err := ReopenUserShell(target); err == nil || errors.Is(err, errors.ErrUnsupported) {
			t.Fatalf("expected destination or manifest refusal for %q, got %v", target, err)
		}
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unverified launcher ran")
	}
}
