//go:build windows

package shellinstaller

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestUserWindowsJobPhysicalLimits(t *testing.T) {
	for name, tc := range map[string]struct {
		budget    UserUnitLimits
		processes uint32
		memory    uintptr
		cpus      uint64
	}{
		"defaults":   {DefaultUserUnitLimits(), 512, 8 << 30, 4},
		"configured": {UserUnitLimits{MemoryMaxBytes: 2 << 30, CPUs: 2, TasksMax: 128}, 128, 2 << 30, 2},
	} {
		t.Run(name, func(t *testing.T) {
			job, err := userWindowsJob(tc.budget)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = windows.CloseHandle(job) })
			var memory windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
			if err := windows.QueryInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&memory)), uint32(unsafe.Sizeof(memory)), nil); err != nil {
				t.Fatal(err)
			}
			if memory.BasicLimitInformation.LimitFlags != userWindowsJobFlags || memory.BasicLimitInformation.ActiveProcessLimit != tc.processes || memory.JobMemoryLimit != tc.memory {
				t.Fatalf("physical job limits differ: %#v", memory)
			}
			var cpu userWindowsCPU
			if err := windows.QueryInformationJobObject(job, windows.JobObjectCpuRateControlInformation, uintptr(unsafe.Pointer(&cpu)), uint32(unsafe.Sizeof(cpu)), nil); err != nil {
				t.Fatal(err)
			}
			if cpu.Flags != 5 || cpu.Rate != uint32(min(10000, tc.cpus*10000/uint64(runtime.NumCPU()))) {
				t.Fatalf("physical CPU hard cap differs: %#v", cpu)
			}
		})
	}
}

// The rate is the configured CPUs' share of the machine, in 1/100 percent,
// clamped to the whole machine.
func TestUserWindowsCPURate(t *testing.T) {
	for _, tc := range []struct {
		cpus uint64
		host int
		want uint32
	}{{1, 1, 10000}, {1, 4, 2500}, {4, 4, 10000}, {4, 16, 2500}, {4, 32, 1250}, {8, 4, 10000}, {4, 3, 10000}, {1, 3, 3333}, {1024, 2, 10000}} {
		if got := userWindowsCPURate(tc.cpus, tc.host); got != tc.want {
			t.Errorf("userWindowsCPURate(%d, %d) = %d, want %d", tc.cpus, tc.host, got, tc.want)
		}
	}
}

// Owned-job fixture worker: records whether it sees itself inside the exact
// job its own GENTLE_SHELL_UNIT_LIMITS entry names, and how many members its
// job lists (the list buffer must hold the configured process limit).
func TestUserWindowsOwnedFixture(t *testing.T) {
	marker := os.Getenv("GENTLE_WINDOWS_OWNED_MARKER")
	if marker == "" {
		return
	}
	result := "owned"
	if _, err := userWindowsJobOwned(); err != nil {
		result = err.Error()
	}
	_ = os.WriteFile(marker, []byte(result), 0600)
	os.Exit(0)
}

func TestUserWindowsJobOwnedUsesConfiguredBudget(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	configured := UserUnitLimits{MemoryMaxBytes: 2 << 30, CPUs: 2, TasksMax: 128}
	for _, tc := range []struct {
		name   string
		job    UserUnitLimits
		env    []string
		result string
	}{
		{"configured job and entry", configured, []string{configured.environment()}, "owned"},
		{"default job without entry", DefaultUserUnitLimits(), nil, "owned"},
		{"configured job without entry", configured, nil, "physical Windows worker Job Object limits differ"},
		{"default job with configured entry", DefaultUserUnitLimits(), []string{configured.environment()}, "physical Windows worker Job Object limits differ"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			marker := filepath.Join(t.TempDir(), "owned.txt")
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			command := exec.CommandContext(ctx, self, "-test.run=^TestUserWindowsOwnedFixture$")
			command.Env = append([]string{"GENTLE_WINDOWS_OWNED_MARKER=" + marker, "SystemRoot=" + os.Getenv("SystemRoot")}, tc.env...)
			release, err := userWindowsStart(command, tc.job)
			if err != nil {
				t.Fatal(err)
			}
			waitErr := command.Wait()
			if err := release(); err != nil {
				t.Error(err)
			}
			if got, err := os.ReadFile(marker); err != nil || string(got) != tc.result {
				t.Fatalf("owned check = %q (%v, %v), want %q", got, err, waitErr, tc.result)
			}
		})
	}
}

func TestUserWindowsProcessFixture(t *testing.T) {
	if os.Getenv("GENTLE_WINDOWS_PROCESS_FIXTURE") != "1" {
		return
	}
	cwd, err := os.Getwd()
	if err != nil {
		os.Exit(2)
	}
	if err := os.WriteFile(os.Getenv("GENTLE_WINDOWS_PROCESS_MARKER"), []byte(cwd), 0600); err != nil {
		os.Exit(3)
	}
	_, _ = os.Stdout.WriteString("fixture ran\n")
	os.Exit(0)
}

func userWindowsProcessFixture(t *testing.T) (*exec.Cmd, string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()
	marker := filepath.Join(cwd, "executed.txt")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	command := exec.CommandContext(ctx, self, "-test.run=^TestUserWindowsProcessFixture$")
	command.Dir = cwd
	command.Env = []string{"GENTLE_WINDOWS_PROCESS_FIXTURE=1", "GENTLE_WINDOWS_PROCESS_MARKER=" + marker, "SystemRoot=" + os.Getenv("SystemRoot")}
	return command, marker
}

func TestUserWindowsProcessStartsAfterBindingAndPreservesCWD(t *testing.T) {
	command, marker := userWindowsProcessFixture(t)
	var output bytes.Buffer
	command.Stdout = &output
	release, err := userWindowsStart(command, DefaultUserUnitLimits())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := release(); err != nil {
			t.Error(err)
		}
	}()
	if err := command.Wait(); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(marker)
	if err != nil || string(got) != command.Dir || output.String() != "fixture ran\n" {
		t.Fatalf("child CWD/output differ: %q, %q, %v", got, output.String(), err)
	}
}

// Cancellation fixture worker. "cooperative" records that its own context was
// canceled through the parent channel; "quiesce" starts an owned sleeping
// descendant and records whether job quiescence terminated it.
func TestUserWindowsCancelFixture(t *testing.T) {
	mode, marker := os.Getenv("GENTLE_WINDOWS_CANCEL_FIXTURE"), os.Getenv("GENTLE_WINDOWS_PROCESS_MARKER")
	switch mode {
	case "":
		return
	case "sleep":
		time.Sleep(time.Minute)
		os.Exit(5)
	case "cooperative":
		ctx, stop, err := userWindowsCancelWatch(context.Background(), os.Getenv(userWindowsCancelEnv))
		if err != nil {
			os.Exit(2)
		}
		defer stop()
		select {
		case <-ctx.Done():
		case <-time.After(20 * time.Second):
			os.Exit(4)
		}
		_ = os.WriteFile(marker, []byte("cleaned"), 0600)
		os.Exit(0)
	case "quiesce":
		self, _ := os.Executable()
		child := exec.Command(self, "-test.run=^TestUserWindowsCancelFixture$")
		child.Env = []string{"GENTLE_WINDOWS_CANCEL_FIXTURE=sleep", "SystemRoot=" + os.Getenv("SystemRoot")}
		if err := child.Start(); err != nil {
			os.Exit(2)
		}
		result := "quiesced"
		if err := userWindowsJobQuiesce(10 * time.Second); err != nil {
			result = err.Error()
		}
		if state, err := child.Process.Wait(); err != nil || state.ExitCode() == 5 {
			result += "; descendant survived"
		}
		_ = os.WriteFile(marker, []byte(result), 0600)
		os.Exit(0)
	}
	os.Exit(3)
}

func userWindowsCancelFixture(t *testing.T, ctx context.Context, mode string) (*exec.Cmd, string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(t.TempDir(), "marker.txt")
	command := exec.CommandContext(ctx, self, "-test.run=^TestUserWindowsCancelFixture$")
	command.Env = []string{"GENTLE_WINDOWS_CANCEL_FIXTURE=" + mode, "GENTLE_WINDOWS_PROCESS_MARKER=" + marker, "SystemRoot=" + os.Getenv("SystemRoot")}
	return command, marker
}

func TestUserWindowsCancellationIsCooperative(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	command, marker := userWindowsCancelFixture(t, ctx, "cooperative")
	closeChannel, err := userWindowsCooperative(command, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	release, err := userWindowsStart(command, DefaultUserUnitLimits())
	if err != nil {
		t.Fatal(errors.Join(err, closeChannel()))
	}
	started := time.Now()
	cancel()
	waitErr := command.Wait()
	if err := errors.Join(release(), closeChannel()); err != nil {
		t.Error(err)
	}
	got, err := os.ReadFile(marker)
	if err != nil || string(got) != "cleaned" || command.ProcessState.ExitCode() != 0 || time.Since(started) >= 30*time.Second {
		t.Fatalf("worker was not allowed to unwind: %q %v %v %v", got, err, waitErr, command.ProcessState)
	}
}

func TestUserWindowsCancelWatchRefusesForeignChannels(t *testing.T) {
	ctx, stop, err := userWindowsCancelWatch(context.Background(), "")
	if err != nil || ctx.Err() != nil {
		t.Fatalf("direct worker without channel: %v %v", err, ctx.Err())
	}
	stop()
	for _, name := range []string{`Local\foreign`, `Global\gentle-shell-windows-cancel-0123456789abcdef0123456789abcdef`, `Local\gentle-shell-windows-cancel-0123456789ABCDEF0123456789ABCDEF`, `Local\gentle-shell-windows-cancel-0123456789abcdef0123456789abcdef`} {
		if _, _, err := userWindowsCancelWatch(context.Background(), name); err == nil {
			t.Fatalf("foreign or absent cancellation channel admitted: %q", name)
		}
	}
}

func TestUserWindowsJobQuiesceStopsOwnedDescendants(t *testing.T) {
	if _, err := userWindowsJobOwned(); err == nil {
		t.Skip("already inside an owned-profile Windows job (e.g. a live Gentle Shell session): running the quiesce fixture here would terminate the session's own process tree")
	}
	// The configured budget lists its members with a buffer sized for its
	// own process limit, not the historical 64.
	configured := UserUnitLimits{MemoryMaxBytes: 2 << 30, CPUs: 1, TasksMax: 1024}
	for name, budget := range map[string]UserUnitLimits{"defaults": DefaultUserUnitLimits(), "configured": configured} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			command, marker := userWindowsCancelFixture(t, ctx, "quiesce")
			if budget != DefaultUserUnitLimits() {
				command.Env = append(command.Env, budget.environment())
			}
			release, err := userWindowsStart(command, budget)
			if err != nil {
				t.Fatal(err)
			}
			waitErr := command.Wait()
			if err := release(); err != nil {
				t.Error(err)
			}
			if got, err := os.ReadFile(marker); err != nil || string(got) != "quiesced" {
				t.Fatalf("owned descendants not quiesced: %q %v %v", got, err, waitErr)
			}
		})
	}
	if err := userWindowsJobQuiesce(time.Second); err == nil {
		t.Fatal("quiescence claimed outside an owned worker job")
	}
}

func TestUserWindowsProcessCannotRunBeforeJobBinding(t *testing.T) {
	previous := assignUserWindowsProcessToJob
	failure := errors.New("forced physical job binding refusal")
	assignUserWindowsProcessToJob = func(windows.Handle, windows.Handle) error { return failure }
	t.Cleanup(func() { assignUserWindowsProcessToJob = previous })
	command, marker := userWindowsProcessFixture(t)
	release, err := userWindowsStart(command, DefaultUserUnitLimits())
	if release != nil || !errors.Is(err, failure) {
		t.Fatalf("binding failure = (%v, %v)", release != nil, err)
	}
	if command.ProcessState == nil {
		t.Fatal("refused suspended child was not reaped")
	}
	if _, err := os.Lstat(marker); !os.IsNotExist(err) {
		t.Fatalf("child executed before binding: %v", err)
	}
}
