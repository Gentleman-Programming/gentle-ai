//go:build windows

package shellinstaller

// Regression for #6399. A synthetic child runs inside the session Job Object
// through userWindowsStart, command.Wait() and release(), the order
// RunUserEntry uses, with a small budget passed directly. When the job refuses
// it memory or a new process, the stderr the launcher handed to the child must
// receive one line naming the limit, its value and the gentle-ai shell limits
// flag that raises it. When no limit is reached, no such line may appear.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

const (
	limitReportEnv   = "GENTLE_SHELL_LIMIT_REPORT_CHILD"
	limitReportRun   = "-test.run=^TestUserWindowsLimitReportChild$"
	limitReportStep  = 16 << 20 // bytes committed per step
	limitReportSteps = 32       // at most 512 MiB of commit charge, never written
	limitReportSpawn = 8        // grandchildren attempted, each held until the spawn loop ends
)

// Child side. Runs only when the parent test re-executes this test binary.
// Printing the Windows error number and exiting with code 3 is this child's
// own choice; the number is printed without the localized system text.
func TestUserWindowsLimitReportChild(t *testing.T) {
	switch os.Getenv(limitReportEnv) {
	case "":
		return
	case "commit":
		for step := 1; step <= limitReportSteps; step++ {
			if _, err := windows.VirtualAlloc(0, limitReportStep, windows.MEM_RESERVE|windows.MEM_COMMIT, windows.PAGE_READWRITE); err != nil {
				var errno syscall.Errno
				errors.As(err, &errno)
				fmt.Fprintf(os.Stderr, "VirtualAlloc step %d failed: errno=%d\n", step, uintptr(errno))
				os.Exit(3)
			}
		}
		os.Exit(0)
	case "spawn":
		failed := false
		var started []*exec.Cmd
		var gates []io.Closer // one stdin pipe per started grandchild
		for index := 1; index <= limitReportSpawn; index++ {
			grandchild := exec.Command(os.Args[0], limitReportRun)
			grandchild.Env = []string{limitReportEnv + "=hold", "SystemRoot=" + os.Getenv("SystemRoot")}
			gate, err := grandchild.StdinPipe()
			if err == nil {
				err = grandchild.Start() // a failed Start closes both ends of the pipe
			}
			if err != nil {
				var errno syscall.Errno
				errors.As(err, &errno)
				fmt.Fprintf(os.Stderr, "spawn %d start failed: errno=%d\n", index, uintptr(errno))
				failed = true
				continue
			}
			started = append(started, grandchild)
			gates = append(gates, gate)
		}
		for _, gate := range gates { // release every grandchild only now, so they all overlap
			_ = gate.Close()
		}
		for _, grandchild := range started {
			failed = grandchild.Wait() != nil || failed
		}
		if failed {
			os.Exit(3)
		}
		os.Exit(0)
	case "hold": // until the spawning child closes, or dies holding, the stdin pipe
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	case "fail": // a failure the budget has no part in
		fmt.Fprintln(os.Stderr, "synthetic failure")
		os.Exit(3)
	}
	os.Exit(4)
}

func TestUserWindowsLimitReport(t *testing.T) {
	// Budgets are passed directly; the saved gentle-ai shell limits setting is never read.
	memory := UserUnitLimits{MemoryMaxBytes: 256 << 20, CPUs: 2, TasksMax: 64}
	tasks := UserUnitLimits{MemoryMaxBytes: 1 << 30, CPUs: 2, TasksMax: 4}
	roomy := UserUnitLimits{MemoryMaxBytes: 1 << 30, CPUs: 2, TasksMax: 64}
	const (
		memoryReport = `gentle-ai: this Gentle Shell session hit its memory limit of 256M. Raise it with "gentle-ai shell limits --memory SIZE"; it applies from the next launch.`
		tasksReport  = `gentle-ai: this Gentle Shell session hit its process limit of 4. Raise it with "gentle-ai shell limits --tasks N"; it applies from the next launch.`
	)
	for _, test := range []struct {
		name, mode string
		budget     UserUnitLimits
		exit       int
		errno      windows.Errno // the refusal the child must report; 0 for none
		report     string        // the exact line expected; "" for none
	}{
		{"memory limit reached", "commit", memory, 3, windows.ERROR_COMMITMENT_LIMIT, memoryReport},
		{"process limit reached", "spawn", tasks, 3, windows.ERROR_NOT_ENOUGH_QUOTA, tasksReport},
		{"memory within budget", "commit", roomy, 0, 0, ""},
		{"processes within budget", "spawn", roomy, 0, 0, ""},
		{"failure without a limit", "fail", tasks, 3, 0, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			self, err := os.Executable()
			if err != nil {
				t.Fatal(err) // Nothing started yet.
			}
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			command := exec.CommandContext(ctx, self, limitReportRun, "-test.count=1")
			command.Env = []string{limitReportEnv + "=" + test.mode, "SystemRoot=" + os.Getenv("SystemRoot")}
			var stdout, stderr bytes.Buffer
			command.Stdout, command.Stderr = &stdout, &stderr
			release, err := userWindowsStart(command, test.budget)
			if err != nil {
				t.Fatal(err) // userWindowsStart released the job and reaped the child itself.
			}
			released := false
			defer func() { // Only a panic can leave before release(); never leak the child or the job.
				if !released {
					_ = command.Process.Kill()
					_ = command.Wait()
					_ = release()
				}
			}()
			waitErr := command.Wait()
			releaseErr := release()
			released = true

			// Nothing below stops the test early: every check is t.Errorf.
			wantWait := "<nil>"
			if test.exit != 0 {
				wantWait = fmt.Sprintf("exit status %d", test.exit)
			}
			if got := fmt.Sprint(waitErr); got != wantWait || command.ProcessState.ExitCode() != test.exit {
				t.Errorf("Wait = %q with exit code %d, want %q with %d", got, command.ProcessState.ExitCode(), wantWait, test.exit)
			}
			if releaseErr != nil {
				t.Errorf("release error = %v, want nil", releaseErr)
			}
			// The child's own account of why it failed: only the expected refusal.
			refusals, expected := strings.Count(stderr.String(), "errno="), strings.Count(stderr.String(), fmt.Sprintf("errno=%d\n", uintptr(test.errno)))
			if (test.errno == 0 && refusals != 0) || (test.errno != 0 && (expected == 0 || expected != refusals)) {
				t.Errorf("child reported %d refusals, %d of them errno=%d", refusals, expected, uintptr(test.errno))
			}
			var reports, want []string
			for _, line := range strings.Split(stdout.String()+stderr.String(), "\n") {
				if strings.Contains(line, "limit") {
					reports = append(reports, line)
				}
			}
			if test.report != "" {
				want = []string{test.report}
			}
			if !slices.Equal(reports, want) {
				t.Errorf("limit report lines = %q, want %q", reports, want)
			}
			if t.Failed() {
				t.Logf("child stdout: %q\nchild stderr:\n%s", stdout.String(), stderr.String())
			}
		})
	}
}
