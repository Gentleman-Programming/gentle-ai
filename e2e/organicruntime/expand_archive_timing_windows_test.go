package organicruntime_test

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestTemporaryExpandArchiveTiming is a measurement for #6449 and is removed
// before review: it runs the exact extraction OpenCode 1.18.10 runs for ripgrep
// under different environments and reports how long each takes.
func TestTemporaryExpandArchiveTiming(t *testing.T) {
	var archive bytes.Buffer
	writer := zip.NewWriter(&archive)
	for i := range 20 {
		entry, err := writer.Create(fmt.Sprintf("ripgrep/file-%d.txt", i))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write(bytes.Repeat([]byte("ripgrep"), 20000)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	cache := os.Getenv("PSModuleAnalysisCachePath")
	info, err := os.Stat(cache)
	t.Logf("PSModuleAnalysisCachePath=%q info=%+v err=%v", cache, info, err)
	t.Logf("PSModulePath=%q", os.Getenv("PSModulePath"))

	pass := func(names ...string) []string {
		var environment []string
		for _, name := range names {
			if value := os.Getenv(name); value != "" {
				environment = append(environment, name+"="+value)
			}
		}
		return environment
	}
	without := func(environment []string, name string) []string {
		var kept []string
		for _, entry := range environment {
			if !strings.HasPrefix(entry, name+"=") {
				kept = append(kept, entry)
			}
		}
		return kept
	}
	system := `PSModulePath=` + filepath.Join(os.Getenv("SYSTEMROOT"), "System32", "WindowsPowerShell", "v1.0", "Modules")
	for _, variant := range []struct {
		name        string
		environment func(home string) []string
	}{
		{"system modules only, no cache", func(home string) []string {
			return append(without(organicEnvironment(home), "PSModuleAnalysisCachePath"), system)
		}},
		{"full runner environment", func(string) []string { return os.Environ() }},
		{"organic with cache", organicEnvironment},
		{"organic with cache and runner PSModulePath", func(home string) []string {
			return append(organicEnvironment(home), pass("PSModulePath")...)
		}},
		{"organic with cache and LOCALAPPDATA, TEMP, ProgramFiles", func(home string) []string {
			return append(organicEnvironment(home), pass("LOCALAPPDATA", "APPDATA", "TEMP", "TMP", "ProgramFiles", "ProgramData", "windir", "PATHEXT", "COMSPEC")...)
		}},
		{"organic without cache", func(home string) []string {
			return without(organicEnvironment(home), "PSModuleAnalysisCachePath")
		}},
	} {
		directory := t.TempDir()
		source := filepath.Join(directory, "ripgrep.zip")
		if err := os.WriteFile(source, archive.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
		command := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command",
			"$global:ProgressPreference = 'SilentlyContinue'; $w = [Diagnostics.Stopwatch]::StartNew(); "+
				"$null = Get-Command Expand-Archive; [Console]::WriteLine('found after ' + $w.ElapsedMilliseconds); "+
				"Expand-Archive -LiteralPath '"+source+"' -DestinationPath '"+filepath.Join(directory, "out")+"' -Force; "+
				"[Console]::WriteLine('expanded after ' + $w.ElapsedMilliseconds + ' modules ' + $env:PSModulePath)")
		command.Dir = directory
		command.Env = variant.environment(t.TempDir())
		started := time.Now()
		output, err := command.CombinedOutput()
		cancel()
		t.Logf("TIMING %s: %s err=%v\n%s", variant.name, time.Since(started).Round(time.Millisecond), err, output)
	}
}
