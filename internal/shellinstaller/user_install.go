package shellinstaller

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// UserInstallRequest, userConfirmation and UserInstallFromEntry are platform
// contracts: Windows binds a channel, Linux keeps its five-value selection.
// See user_selection_windows.go and user_selection_other.go.

type UserInstallResult struct {
	Destination, Prefix, Agent, State string
	// LauncherNote carries the user-facing launcher publication report
	// (#5740): published commands, occupied names and the PATH remediation
	// hint. Empty when no launcher was published.
	LauncherNote string
}

type userManifest struct {
	PNPM                                     *userPNPMManifest `json:"pnpm,omitempty"`
	Schema, Destination, Prefix, Agent, Mode string
	SupervisorSHA, NodeSHA                   string
	// Component pins recorded at install time. An empty pin on an otherwise
	// valid manifest is the pre-pin legacy layout: the update check then
	// reports the component as changed so the next update refreshes it.
	SDKLockSHA string `json:"sdk_lock_sha,omitempty"`
	// SDKVersion records the exact installed gentle-pi version of a stable
	// install, read from the lock the install generated (empty for Main SDK
	// installs, whose authority is the snapshot). A manifest without the field
	// is a pre-feature install: the update check reports the SDK as changed
	// once, and the next update records it.
	SDKVersion                    string `json:"sdk_version,omitempty"`
	ToolsSHA                      string `json:"tools_sha,omitempty"`
	CodeGraphSHA                  string `json:"codegraph_sha,omitempty"`
	Context7SHA                   string `json:"context7_sha,omitempty"`
	PrefixIdentity, AgentIdentity string
	GGA                           bool                  `json:"gga,omitempty"`
	CodeGraph                     bool                  `json:"codegraph,omitempty"`
	MainSDK                       *userSnapshotArtifact `json:"main_sdk,omitempty"`
	Replaced                      string                `json:"replaced,omitempty"`
	// RootRisk records that root published this installation with the explicit
	// acceptance binding; older manifests simply omit the field.
	RootRisk bool `json:"rootRisk,omitempty"`
}

const userSchema = "gentle-shell-user-install/v1"

// userSystemPath is the fixed PATH of every private process. NixOS keeps its
// system tools only in the last entry; /run is root-owned, so where that
// directory does not exist nobody else can supply it (#6429).
const userSystemPath = "/usr/bin:/bin:" + userNixOSSystemBin
const userNixOSSystemBin = "/run/current-system/sw/bin"

// userSystemTool returns the stock /usr/bin path of a system tool or, only when
// that is absent, the physical file behind its NixOS system profile entry. It
// never consults PATH and does not qualify the file: like /usr/bin, the profile
// is trusted because only root can change it.
func userSystemTool(name string) string {
	return userSystemToolIn("/usr/bin", userNixOSSystemBin, name)
}

func userSystemToolIn(stockBin, nixosBin, name string) string {
	stock := stockBin + "/" + name
	if _, err := os.Lstat(stock); os.IsNotExist(err) {
		if physical, err := filepath.EvalSymlinks(filepath.Join(nixosBin, name)); err == nil {
			return physical
		}
	}
	return stock
}

// UserCapabilityDrop is the setpriv every supervised launch starts through.
func UserCapabilityDrop() string { return userSystemTool("setpriv") }

func userBinding(root, name string) string {
	root = strings.ReplaceAll(root, "'", "'\\''")
	binding := "#!/bin/sh\nexec '" + root + "/supervisor' shell launch '" + root + "' \"$@\"\n"
	if name == "gentle-shell" {
		binding = "#!/bin/sh\nif test \"${1-}\" = install; then shift; exec '" + root + "/supervisor' shell install \"$@\"; fi\n" + binding[len("#!/bin/sh\n"):]
	}
	return binding
}

func userGraphRepairError(root, mode string, err error) error {
	if mode == "separate" && err != nil {
		return fmt.Errorf("%w\nSeparate repair: preserve target %q and its agent data; install into a different empty target with separate mode. Run gentle-ai shell install --help for inspection and confirmation flags; do not delete or reuse the damaged target", err, root)
	}
	return err
}

// userUnitMemoryMaxBytes, userUnitCPUs and userUnitTasksMax are the default
// session budget (DefaultUserUnitLimits): the systemd-run property path, the
// native D-Bus slice path, the exact leaf-limit check and the Windows job
// must all agree on these values (#5815). TasksMax 64 sat below the managed
// runtime's own footprint (~61 tasks with the default components), so any
// further fork inside the unit failed with EAGAIN; 512 restores real headroom
// while the unit stays a bounded sandbox. 8 GiB and 4 CPUs leave room for the
// builds and test suites an agent runs (#6055, #6150).
const (
	userUnitMemoryMaxBytes uint64 = 8 << 30
	userUnitCPUs           uint64 = 4
	userUnitTasksMax       uint64 = 512
)

// userServicePropertyBase holds the identical sandbox properties for the user
// and system delegation paths: both create the same bounded transient unit.
// The unit budget comes from the GENTLE_SHELL_UNIT_LIMITS entry of env, the
// same entry the inner leaf check reads; without it the defaults apply. An
// invalid entry also builds the default unit, which the inner check refuses.
func userServicePropertyBase(unit string, interactive bool, cwd string, env []string) []string {
	limits, err := userUnitLimitsFromEnv(env)
	if err != nil {
		limits = DefaultUserUnitLimits()
	}
	result := []string{"--quiet", "--wait", "--collect", "--service-type=exec", "--expand-environment=no", "--description=Gentle Shell owned runtime", "--unit=" + unit, "--working-directory=" + cwd,
		fmt.Sprintf("--property=MemoryMax=%d", limits.MemoryMaxBytes), fmt.Sprintf("--property=MemorySwapMax=%d", limits.SwapMaxBytes), fmt.Sprintf("--property=CPUQuota=%d%%", limits.CPUs*100), "--property=CPUQuotaPeriodSec=100ms",
		fmt.Sprintf("--property=TasksMax=%d", limits.TasksMax), "--property=NoNewPrivileges=yes", "--property=UMask=0077", "--property=KillMode=control-group", "--property=TimeoutStopSec=2s",
		"--property=UnsetEnvironment=LD_PRELOAD LD_LIBRARY_PATH LD_AUDIT NODE_OPTIONS NODE_PATH"}
	if interactive {
		result = append(result, "--pty")
	} else {
		result = append(result, "--pipe")
	}
	return result
}

// userProgramIdentityEnv marks the supervised program as Gentle Shell. gentle-pi only
// publishes its per-session desktop feed when PI_PROGRAM_STATUS_APP says so — the JS
// launcher sets it, and without it Gentle Shell Desktop sees no session at all
// (Gentleman-Programming/gentle-shell#3419).
func userProgramIdentityEnv() []string {
	return []string{"PI_PROGRAM_STATUS_APP=gentle-shell"}
}

// userInteractiveHostEnvironment forwards, verbatim, the desktop-host marker the
// Gentle Shell server sets when it starts a supervised runtime. Every launch path
// rebuilds the environment from scratch: the delegated unit's `env -i`
// allowlist, the owned launch command and the PNPM Shell launch. A path that
// omits it strips the marker before gentle-pi, which then publishes no desktop
// feed, and every subscription card that reads one hangs on "Reading its
// subscriptions..." (#6472). An unset marker forwards nothing, so a plain
// terminal launch keeps its current environment.
func userInteractiveHostEnvironment() []string {
	if host := os.Getenv("GENTLE_SHELL_INTERACTIVE_HOST"); host != "" {
		return []string{"GENTLE_SHELL_INTERACTIVE_HOST=" + host}
	}
	return nil
}

func userServiceArgs(unit string, interactive bool, self, cwd string, args, env []string) []string {
	result := append([]string{"--user"}, userServicePropertyBase(unit, interactive, cwd, env)...)
	result = append(result, "/usr/bin/env", "-i")
	result = append(result, env...)
	return append(append(result, UserCapabilityDrop(), "--inh-caps=-all", "--ambient-caps=-all", "--no-new-privs", "--", self, "shell"), args...)
}

// rootServiceArgs mirrors the user unit for the system manager: root has no
// user manager to inherit, and none is created, so the identical sandbox
// properties are applied by a transient system unit instead.
func rootServiceArgs(unit string, interactive bool, self, cwd string, args, env []string) []string {
	result := userServicePropertyBase(unit, interactive, cwd, env)
	result = append(result, "/usr/bin/env", "-i")
	result = append(result, env...)
	return append(append(result, UserCapabilityDrop(), "--inh-caps=-all", "--ambient-caps=-all", "--no-new-privs", "--", self, "shell"), args...)
}

// Keep npm bytes intact; construct the PNPM command without rewriting path text.
func userManifestBinding(root, name string, manifest userManifest) string {
	if manifest.PNPM == nil {
		return userBinding(root, name)
	}
	root = strings.ReplaceAll(root, "'", "'\\''")
	binding := "#!/bin/sh\nexec '" + root + "/supervisor' shell launch-pnpm '" + root + "' '" + name + "' \"$@\"\n"
	if name == "gentle-shell" {
		binding = "#!/bin/sh\nif test \"${1-}\" = install; then shift; exec '" + root + "/supervisor' shell install \"$@\"; fi\n" + binding[len("#!/bin/sh\n"):]
	}
	return binding
}
