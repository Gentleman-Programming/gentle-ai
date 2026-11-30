package shellinstaller

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestUserUnitLimitsDefaultWithoutSetting(t *testing.T) {
	home := t.TempDir()
	limits, err := LoadUserUnitLimits(home)
	if err != nil {
		t.Fatalf("missing setting must load the defaults: %v", err)
	}
	if limits != DefaultUserUnitLimits() {
		t.Fatalf("missing setting = %+v, want defaults %+v", limits, DefaultUserUnitLimits())
	}
	want := UserUnitLimits{MemoryMaxBytes: 8 << 30, SwapMaxBytes: 0, CPUs: 4, TasksMax: 512}
	if DefaultUserUnitLimits() != want {
		t.Fatalf("defaults changed: %+v, want %+v", DefaultUserUnitLimits(), want)
	}
}

func TestUserUnitLimitsSaveLoadReset(t *testing.T) {
	home := t.TempDir()
	set := UserUnitLimits{MemoryMaxBytes: 12 << 30, SwapMaxBytes: 0, CPUs: 1, TasksMax: 2048}
	if err := SaveUserUnitLimits(home, set); err != nil {
		t.Fatalf("save: %v", err)
	}
	info, err := os.Stat(UserUnitLimitsPath(home))
	// Windows has no Unix permission bits: Go reports 0666 for any writable
	// file, and the profile directory ACL protects the setting.
	if err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
		t.Fatalf("setting file mode = %v (%v), want 0600", info, err)
	}
	got, err := LoadUserUnitLimits(home)
	if err != nil || got != set {
		t.Fatalf("load = %+v (%v), want %+v", got, err, set)
	}
	if err := ResetUserUnitLimits(home); err != nil {
		t.Fatalf("reset: %v", err)
	}
	if err := ResetUserUnitLimits(home); err != nil {
		t.Fatalf("reset without a setting must succeed: %v", err)
	}
	got, err = LoadUserUnitLimits(home)
	if err != nil || got != DefaultUserUnitLimits() {
		t.Fatalf("after reset = %+v (%v), want defaults", got, err)
	}
}

func TestUserUnitLimitsRejectsInvalidSetting(t *testing.T) {
	for name, content := range map[string]string{
		"not json":      "nope",
		"zero memory":   `{"memory_max_bytes":0,"swap_max_bytes":0,"cpus":1,"tasks_max":512}`,
		"below memory":  `{"memory_max_bytes":1048576,"swap_max_bytes":0,"cpus":1,"tasks_max":512}`,
		"zero cpus":     `{"memory_max_bytes":3221225472,"swap_max_bytes":0,"cpus":0,"tasks_max":512}`,
		"tasks too low": `{"memory_max_bytes":3221225472,"swap_max_bytes":0,"cpus":1,"tasks_max":63}`,
		"unaligned mem": `{"memory_max_bytes":1395864371,"swap_max_bytes":0,"cpus":1,"tasks_max":512}`,
		"unaligned swp": `{"memory_max_bytes":3221225472,"swap_max_bytes":4097,"cpus":1,"tasks_max":512}`,
		"unknown field": `{"memory_max_bytes":3221225472,"swap_max_bytes":0,"cpus":1,"tasks_max":512,"x":1}`,
	} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			path := UserUnitLimitsPath(home)
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadUserUnitLimits(home); err == nil || !strings.Contains(err.Error(), path) {
				t.Fatalf("invalid setting must refuse and name %s, got %v", path, err)
			}
		})
	}
}

func TestUserUnitLimitsEnvironmentRoundTrip(t *testing.T) {
	set := UserUnitLimits{MemoryMaxBytes: 12 << 30, SwapMaxBytes: 0, CPUs: 6, TasksMax: 2048}
	entry := set.environment()
	if entry != "GENTLE_SHELL_UNIT_LIMITS=12884901888/0/6/2048" {
		t.Fatalf("environment entry = %q", entry)
	}
	got, err := userUnitLimitsFromEnv([]string{"HOME=/h", entry})
	if err != nil || got != set {
		t.Fatalf("parsed %+v (%v), want %+v", got, err, set)
	}
	got, err = userUnitLimitsFromEnv([]string{"HOME=/h"})
	if err != nil || got != DefaultUserUnitLimits() {
		t.Fatalf("absent entry = %+v (%v), want defaults", got, err)
	}
	for _, bad := range []string{"1395864371/0/1/512", "max/0/1/512", "3221225472/0/1", "3221225472/0/0/512", "3221225472/0/1/63", ""} {
		if _, err := userUnitLimitsFromEnv([]string{"GENTLE_SHELL_UNIT_LIMITS=" + bad}); err == nil {
			t.Fatalf("invalid entry %q accepted", bad)
		}
	}
	if set.cpuMax() != "600000 100000" || DefaultUserUnitLimits().cpuMax() != "400000 100000" {
		t.Fatalf("cpu.max = %q / %q", set.cpuMax(), DefaultUserUnitLimits().cpuMax())
	}
}

// Linux and Windows share the memory and CPU rules; Windows has no swap
// budget (its job limits committed memory) and keeps its historical floor of
// 64 processes, while Linux keeps 512 tasks (#5815, #6150).
func TestUserUnitLimitsValidateByPlatform(t *testing.T) {
	base := UserUnitLimits{MemoryMaxBytes: 8 << 30, SwapMaxBytes: 0, CPUs: 4, TasksMax: 512}
	with := func(change func(*UserUnitLimits)) UserUnitLimits {
		l := base
		change(&l)
		return l
	}
	for _, tc := range []struct {
		name   string
		goos   string
		limits UserUnitLimits
		valid  bool
	}{
		{"linux defaults", "linux", base, true},
		{"windows defaults", "windows", base, true},
		{"linux swap", "linux", with(func(l *UserUnitLimits) { l.SwapMaxBytes = 8 << 30 }), true},
		{"windows swap", "windows", with(func(l *UserUnitLimits) { l.SwapMaxBytes = 8 << 30 }), false},
		{"linux 64 tasks", "linux", with(func(l *UserUnitLimits) { l.TasksMax = 64 }), false},
		{"linux 511 tasks", "linux", with(func(l *UserUnitLimits) { l.TasksMax = 511 }), false},
		{"windows 64 tasks", "windows", with(func(l *UserUnitLimits) { l.TasksMax = 64 }), true},
		{"windows 63 tasks", "windows", with(func(l *UserUnitLimits) { l.TasksMax = 63 }), false},
		{"windows 65536 tasks", "windows", with(func(l *UserUnitLimits) { l.TasksMax = 65536 }), true},
		{"windows 65537 tasks", "windows", with(func(l *UserUnitLimits) { l.TasksMax = 65537 }), false},
		{"windows below 1G", "windows", with(func(l *UserUnitLimits) { l.MemoryMaxBytes = 512 << 20 }), false},
		{"windows above 1T", "windows", with(func(l *UserUnitLimits) { l.MemoryMaxBytes = 2 << 40 }), false},
		{"windows unaligned memory", "windows", with(func(l *UserUnitLimits) { l.MemoryMaxBytes = 1395864371 }), false},
		{"windows zero cpus", "windows", with(func(l *UserUnitLimits) { l.CPUs = 0 }), false},
		{"windows 1025 cpus", "windows", with(func(l *UserUnitLimits) { l.CPUs = 1025 }), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.limits.validateFor(tc.goos); (err == nil) != tc.valid {
				t.Fatalf("validateFor(%s, %+v) = %v, want valid %v", tc.goos, tc.limits, err, tc.valid)
			}
		})
	}
	if err := with(func(l *UserUnitLimits) { l.SwapMaxBytes = 1 << 30 }).validateFor("windows"); err == nil || err.Error() != "swap must be 0 on Windows, where the job limits committed memory; got 1073741824 bytes" {
		t.Fatalf("Windows swap refusal = %v", err)
	}
	if err := with(func(l *UserUnitLimits) { l.TasksMax = 63 }).validateFor("windows"); err == nil || err.Error() != "tasks must be between 64 and 65536, got 63" {
		t.Fatalf("Windows tasks refusal = %v", err)
	}
}

func TestParseUserUnitSize(t *testing.T) {
	for in, want := range map[string]uint64{"0": 0, "3G": 3 << 30, "12g": 12 << 30, "512M": 512 << 20, "1T": 1 << 40, "4096": 0, "1.5G": 3 << 29, "1.3G": 1331 << 20, "1048577": 1 << 20} {
		got, err := ParseUserUnitSize(in)
		if err != nil || got != want {
			t.Fatalf("ParseUserUnitSize(%q) = %d (%v), want %d", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "max", "-1G", "12X", "G"} {
		if _, err := ParseUserUnitSize(bad); err == nil {
			t.Fatalf("ParseUserUnitSize(%q) accepted", bad)
		}
	}
}
