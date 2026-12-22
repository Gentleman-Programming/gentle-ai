//go:build windows

package shellinstaller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
	"unsafe"

	assets "github.com/gentleman-programming/gentle-ai/v5/scripts"
	"golang.org/x/sys/windows"
)

const userWindowsSchema = "gentle-shell-windows-separate/v1"

type userWindowsManifest struct {
	Schema, Destination, SID, Identity, SupervisorSHA string
	PrefixIdentity, AgentIdentity                     string
	SelectionSHA                                      string
	MainCommit, MainArchiveSHA, LockSHA               string
	// Component pins recorded at install time. An empty pin on an otherwise
	// valid manifest is the pre-pin legacy layout: the update check then
	// reports the component as changed so the next update refreshes it.
	// Every pin is omitempty so a pre-pin manifest still re-serializes to its
	// exact on-disk bytes, which userWindowsManifestRead requires.
	SDKLockSHA string `json:",omitempty"`
	// SDKVersion records the exact gentle-pi version the staged generated lock
	// resolved: the installed stable SDK version the update check compares
	// against the newest reviewed release. An empty field is a pre-feature
	// install reported outdated once. Main installs record the stock lock's
	// version too; Main detection never reads it.
	SDKVersion   string `json:",omitempty"`
	ToolsSHA     string `json:",omitempty"`
	GoSHA        string `json:",omitempty"`
	CodeGraph    bool   `json:"codegraph,omitempty"`
	CodeGraphSHA string `json:",omitempty"`
	Context7SHA  string `json:",omitempty"`
}

func UserKernelCheck() error {
	// UserKernelGate (user_experience_files.go) is the test seam mirroring the
	// darwin userKernelGate pattern. It is unset in production, so the real
	// qualification below always runs.
	if UserKernelGate != nil {
		return UserKernelGate()
	}
	version := windows.RtlGetVersion()
	var processMachine, nativeMachine uint16
	if err := windows.IsWow64Process2(windows.CurrentProcess(), &processMachine, &nativeMachine); err != nil {
		return err
	}
	if err := windowsKernelQualificationError(runtime.GOARCH, nativeMachine, version.MajorVersion, version.BuildNumber, version.ProductType); err != nil {
		return err
	}
	if windows.GetCurrentProcessToken().IsElevated() {
		return errors.New("run Gentle Shell from your normal Windows account, not an Administrator terminal")
	}
	return nil
}

func userWindowsWorkerCheck() error {
	if err := UserKernelCheck(); err != nil {
		return err
	}
	_, err := userWindowsJobOwned()
	return err
}

// The current process runs in the exact job the owned supervisor created
// for the budget its GENTLE_SHELL_UNIT_LIMITS entry names (absent: the
// defaults). It returns that budget.
func userWindowsJobOwned() (UserUnitLimits, error) {
	budget, err := userUnitLimitsFromEnv(os.Environ())
	if err != nil {
		return UserUnitLimits{}, err
	}
	want, wantCPU := userWindowsLimits(budget)
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	if err := windows.QueryInformationJobObject(0, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits)), nil); err != nil {
		return UserUnitLimits{}, err
	}
	var cpu userWindowsCPU
	if err := windows.QueryInformationJobObject(0, windows.JobObjectCpuRateControlInformation, uintptr(unsafe.Pointer(&cpu)), uint32(unsafe.Sizeof(cpu)), nil); err != nil {
		return UserUnitLimits{}, err
	}
	if limits.BasicLimitInformation.LimitFlags != want.BasicLimitInformation.LimitFlags || limits.BasicLimitInformation.ActiveProcessLimit != want.BasicLimitInformation.ActiveProcessLimit || limits.JobMemoryLimit != want.JobMemoryLimit || cpu != wantCPU {
		return UserUnitLimits{}, errors.New("physical Windows worker Job Object limits differ")
	}
	return budget, nil
}

func InspectUserInstall(req UserInstallRequest) (string, error) {
	if req.Experience != nil && req.Experience.SDKSource == "main-preview" {
		req.Channel = "main"
	}
	if err := userExperienceSupported(req.Experience); err != nil {
		return "", err
	}
	channel, err := UserInstallChannel(req.Channel)
	if err != nil {
		return "", err
	}
	req.Channel = channel
	if err := UserKernelCheck(); err != nil {
		return "", err
	}
	if req.Mode != "separate" || req.SharedPrefix != "" || req.SharedAgent != "" || filepath.Base(req.Destination) == "." || filepath.Base(req.Destination) == string(filepath.Separator) {
		return "", errors.New("Windows MVP supports Separate only; existing Pi, configuration and bindings stay untouched")
	}
	parent, err := userWindowsIdentity(filepath.Dir(req.Destination), true)
	if err != nil || !filepath.IsAbs(req.Destination) || filepath.Clean(req.Destination) != req.Destination || strings.ContainsAny(req.Destination, "\x00\r\n\"%&|<>^!") {
		return "", errors.Join(err, errors.New("select an owned canonical Windows installation path"))
	}
	identity := "absent"
	reconfigure := req.Experience != nil && userWindowsReconfigureTarget() == req.Destination
	if _, err := os.Lstat(req.Destination); err == nil {
		if req.Experience != nil && !reconfigure {
			return "", experienceError("explicit experience requires a new empty target; existing preferences are preserved")
		}
		selected, err := userWindowsIdentity(req.Destination, true)
		if err != nil {
			return "", err
		}
		manifest, err := userWindowsManifestRead(req.Destination)
		if err != nil || manifest.Identity != selected {
			return "", errors.Join(err, errors.New("destination is not a completed owned Windows installation; no overwrite or recovery attempted"))
		}
		// A confirmed reconfigure retires the existing tree to its .replaced-
		// backup before staging and publishes into the now-absent destination,
		// so the confirmation binds to the publication-time state instead of
		// the identity of the tree being replaced; the manifest check above
		// still gates the retire. Without this, the mandatory pre-publication
		// re-inspection can never match the wizard-approved token.
		if !reconfigure {
			identity = selected
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	sid, err := userWindowsSID()
	if err != nil {
		return "", err
	}
	return userConfirmation(req, sid+"|"+parent+"|"+identity), nil
}

func userWindowsEnvironment(root string) ([]string, error) {
	system, err := windows.GetWindowsDirectory()
	if err != nil {
		return nil, err
	}
	if _, err := userWindowsIdentity(system, false); err != nil {
		return nil, err
	}
	env := []string{"SystemRoot=" + system, "WINDIR=" + system, "SystemDrive=" + filepath.VolumeName(system)}
	// The host announces a managed reconfigure (and its registry home) through
	// these variables; the sanitized worker environment is built from scratch,
	// so they must be forwarded explicitly or the managed-update intent is lost.
	for _, name := range []string{"GENTLE_AI_RECONFIGURE_TARGET", "GENTLE_AI_SHELL_REGISTRY_HOME", "GENTLE_AI_MAIN_FALLBACK"} {
		if value := os.Getenv(name); value != "" {
			env = append(env, name+"="+value)
		}
	}
	home, err := userWindowsProfileFolder()
	if err != nil {
		return nil, err
	}
	env = append(env, userTelemetryOptOutEnvironment(home)...)
	if root == "" {
		return append(env, "PATH="+filepath.Join(system, "System32")), nil
	}
	goBin := userWindowsSystemGoBin(root) // Best-effort: doubt keeps the pinned runtime Go entry.
	prefix, agent := filepath.Join(root, "prefix"), filepath.Join(root, "agent")
	return append(env,
		"HOME="+filepath.Join(root, "home"), "USERPROFILE="+filepath.Join(root, "home"),
		"APPDATA="+filepath.Join(root, "config"), "LOCALAPPDATA="+filepath.Join(root, "state"),
		"TEMP="+filepath.Join(root, "tmp"), "TMP="+filepath.Join(root, "tmp"),
		"GENTLE_PI_CONFIG_HOME="+filepath.Join(root, "config"), "PI_CODING_AGENT_DIR="+agent,
		"GENTLE_PI_AGENT_HOME="+agent, "GENTLE_PI_NO_SKILL_REGISTRY=1",
		"GENTLE_SHELL_HOME="+agent, "GENTLE_SHELL_CONFIG="+filepath.Join(root, "config/gentle-shell.json"),
		// Go's own defaults below the private HOME/LOCALAPPDATA, made explicit
		// because launch verification classifies them as mutable runtime state.
		"GOPATH="+filepath.Join(root, "home/go"), "GOMODCACHE="+filepath.Join(root, "home/go/pkg/mod"), "GOCACHE="+filepath.Join(root, "state/go-build"),
		"PATH="+strings.Join([]string{filepath.Join(root, "runtime/node"), goBin, filepath.Join(root, "runtime/codegraph/bin"), filepath.Join(system, "System32")}, string(os.PathListSeparator)),
		"NPM_CONFIG_PREFIX="+prefix, "NPM_CONFIG_IGNORE_SCRIPTS=true", "NPM_CONFIG_AUDIT=false", "NPM_CONFIG_FUND=false",
		"NPM_CONFIG_USERCONFIG="+filepath.Join(root, "config/user.npmrc"), "NPM_CONFIG_GLOBALCONFIG="+filepath.Join(root, "config/global.npmrc"),
		"NPM_CONFIG_CACHE="+filepath.Join(root, "runtime/cache"), "NODE_USE_SYSTEM_CA=1"), nil
}

// userWindowsExecutable is the running installer image in its long form.
// GetModuleFileName reports the path as launched, which may use 8.3 short
// components (for example C:\Users\JOHNSM~1 for a long or spaced user name);
// the short name is the same directory entry, not an alias. Expansion follows
// no reparse point and keeps the drive, so the identity check that follows
// still refuses subst/mapped drives, junctions and symbolic links.
func userWindowsExecutable() (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	short, err := windows.UTF16PtrFromString(self)
	if err != nil {
		return "", err
	}
	var long [windows.MAX_LONG_PATH]uint16
	length, err := windows.GetLongPathName(short, &long[0], uint32(len(long)))
	if err != nil || length == 0 || length >= uint32(len(long)) {
		return "", errors.Join(err, errors.New("Windows installer image path cannot be expanded"))
	}
	return windows.UTF16ToString(long[:length]), nil
}

func userWindowsBinding(root, product string) []byte {
	return []byte("@echo off\r\n\"" + filepath.Join(root, "supervisor.exe") + "\" shell launch \"" + root + "\" " + product + " %*\r\n")
}

// Canonical complete JSON rejects missing, duplicate, aliased and unknown fields.
// The retained selection is the six-field provision ABI: install writes it
// without the profile, whose preferences live in the staged config/state/mcp
// files, so a retained Experience is never consumed and is refused.
func userWindowsSelection(data []byte, root string) (UserInstallRequest, error) {
	var req UserInstallRequest
	if err := json.Unmarshal(data, &req); err != nil {
		return UserInstallRequest{}, err
	}
	if req.Experience != nil {
		return UserInstallRequest{}, errors.New("Windows retained selection carries an experience profile; preferences are retained only in the staged configuration")
	}
	canonical, _ := json.Marshal(req)
	if string(data) != string(canonical) || req.Destination != root || req.Mode != "separate" || req.SharedPrefix != "" || req.SharedAgent != "" || (req.Channel != "stable" && req.Channel != "main") {
		return UserInstallRequest{}, errors.New("Windows retained selection fields/root differ")
	}
	return req, nil
}

// userWindowsReconfigureTarget reports the exact reconfigure target the host
// selected for a managed update. Empty when this is a fresh install.
func userWindowsReconfigureTarget() string {
	value := os.Getenv("GENTLE_AI_RECONFIGURE_TARGET")
	if value == "" || !filepath.IsAbs(value) || filepath.Clean(value) != value {
		return ""
	}
	return value
}

func userWindowsManifestRead(root string) (userWindowsManifest, error) {
	return userWindowsManifestReadAs(root, root)
}

// userWindowsManifestReadAs validates the tree at root against the original
// active destination it was published for. The active-tree path keeps
// userWindowsManifestRead (root and destination are the same); a replaced
// backup validates the selection and manifest against the destination the
// retired tree still records, while its physical identity is re-read from
// wherever the tree now lives.
func userWindowsManifestReadAs(root, destination string) (userWindowsManifest, error) {
	var manifest userWindowsManifest
	data, err := userWindowsRead(filepath.Join(root, "manifest.json"), 4096)
	if err != nil {
		return manifest, err
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return manifest, err
	}
	selection, selectionErr := userWindowsRead(filepath.Join(root, "selection.json"), 4096)
	if selectionErr != nil || userWindowsSHA(selection) != manifest.SelectionSHA {
		return manifest, errors.Join(selectionErr, errors.New("Windows selection binding differs"))
	}
	selected, err := userWindowsSelection(selection, destination)
	if err != nil {
		return manifest, err
	}
	if selected.Channel == "main" {
		if _, err := userWindowsMainRead(root, manifest); err != nil {
			return manifest, err
		}
	} else if manifest.MainCommit != "" || manifest.MainArchiveSHA != "" {
		return manifest, errors.New("stable selection contains Main authority")
	}
	lock, err := userWindowsRead(filepath.Join(root, "source/package-lock.json"), 32<<20)
	if err != nil || userWindowsSHA(lock) != manifest.LockSHA {
		return manifest, errors.Join(err, errors.New("retained generated lock differs"))
	}
	canonical, _ := json.Marshal(manifest)
	identity, identityErr := userWindowsIdentity(root, true)
	sid, sidErr := userWindowsSID()
	if string(data) != string(canonical)+"\n" || manifest.Schema != userWindowsSchema || manifest.Destination != destination || manifest.SID != sid || manifest.Identity != identity || identityErr != nil || sidErr != nil {
		return manifest, errors.Join(identityErr, sidErr, errors.New("Windows manifest/physical owner differs"))
	}
	return manifest, nil
}

// Keep whole small failures, never a plausible-looking prefix of a large one.
// The sanitized worker environment contains no caller credentials or config.
type userWindowsProvisionDiagnostic struct {
	data     []byte
	withheld bool
}

// userWindowsVerifyBound budgets the complete post-publish verification: one
// network-bound provision verify run plus headroom for the full archive
// read-back and inventory walk.
const userWindowsVerifyBound = 2 * userWindowsProvisionBound

// userWindowsVerifyContext gives the post-publish verification its own budget,
// decoupled from any inherited install deadline: by the time the stage is
// published the install budget is spent, and killing the verification would
// leave the installation "published ... remains unqualified" (issue #5714).
// Dropping the inherited deadline must not drop the cooperative cancellation
// channel, so a Done on the parent context is forwarded unless its cause is
// the parent's own deadline; the worker context carries the cooperative
// cancel channel (userWindowsCancelWatch) and console interrupts, never a
// deadline of its own.
func userWindowsVerifyContext(ctx context.Context) (context.Context, context.CancelFunc) {
	verifyCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), userWindowsVerifyBound)
	go func() {
		select {
		case <-ctx.Done():
			if context.Cause(ctx) != context.DeadlineExceeded {
				cancel()
			}
		case <-verifyCtx.Done():
		}
	}()
	return verifyCtx, cancel
}

func (d *userWindowsProvisionDiagnostic) Write(p []byte) (int, error) {
	if d.withheld || len(p) > (16<<10)-len(d.data) {
		d.data, d.withheld = nil, true
	} else {
		d.data = append(d.data, p...)
	}
	return len(p), nil // Always drain the pipe, including wholly withheld output.
}

func (d *userWindowsProvisionDiagnostic) String() string {
	if d.withheld || !utf8.Valid(d.data) || strings.ContainsRune(string(d.data), 0) {
		return "whole diagnostic withheld (size, UTF-8, or NUL guard)"
	}
	return fmt.Sprintf("%q", d.data) // Escape terminal controls rather than emitting them.
}

func userWindowsProvision(ctx context.Context, root, action string, stdout, stderr io.Writer) error {
	helper, err := assets.ReadWindowsUserHelper()
	if err != nil {
		return err
	}
	actual, err := userWindowsRead(filepath.Join(root, "provision.mjs"), int64(len(helper)))
	if err != nil || string(actual) != string(helper) {
		return errors.Join(err, errors.New("Windows provision source differs"))
	}
	env, err := userWindowsEnvironment(root)
	if err != nil {
		return err
	}
	command := exec.CommandContext(ctx, filepath.Join(root, "runtime/node/node.exe"), filepath.Join(root, "provision.mjs"), root, action)
	command.Dir, command.Env = filepath.Join(root, "project"), env
	diagnostic := &userWindowsProvisionDiagnostic{}
	command.Stdout, command.Stderr, command.WaitDelay = stdout, io.MultiWriter(stderr, diagnostic), 2*time.Second
	if err := command.Run(); err != nil { // Already inside the read-back bounded Job Object.
		return fmt.Errorf("Windows provision %s failed: %w; stderr=%s", action, err, diagnostic)
	}
	return nil
}

// Runtime state written after publication by the owned Go, npm, Node and Pi
// processes: GOPATH/GOMODCACHE, GOCACHE, TEMP, the npm cache, the agent's own
// npm package tree written when the user installs Pi extensions, and Pi
// sessions named after the caller CWD, plus the operator config an update
// carries. None of it is an installed artefact.
var userWindowsMutableState = []string{"home", "config", "state", "tmp", "runtime/cache", "agent/sessions", "agent/npm"}

type userWindowsInventoryMode int

const (
	// Complete stage before publication: every name must stay selection-safe.
	userWindowsInventoryInstalled userWindowsInventoryMode = iota
	// Complete walk with every per-entry owner/DACL/reparse/hard-link/type and
	// resource check. Only names strictly below a fixed mutable state root may
	// be data names; the roots themselves and all artefacts stay strict.
	userWindowsInventoryLaunch
	// Complete owned stage before removal; data names permitted below the stage.
	userWindowsInventoryCleanup
	// Complete update stage before publication: installer artefacts stay as
	// strict as a fresh stage, but the operator state carried from the retired
	// installation (sessions and the agent's own npm tree) keeps the launch
	// treatment, so a grown session or extension never blocks an update.
	userWindowsInventoryCarried
)

// Operator state an update stage carries from the retired installation: the agent
// sessions and npm tree plus the isolated home, config and state.
var userWindowsCarriedState = []string{"agent/sessions", "agent/npm", "home", "config", "state"}

// An update stage holds the retired operator state, either carried after a
// rebuilt SDK or moved in with the reused agent tree; a fresh stage holds none.
func userWindowsPublicationInventory(installed *userWindowsManifest) userWindowsInventoryMode {
	if installed != nil {
		return userWindowsInventoryCarried
	}
	return userWindowsInventoryInstalled
}

// userWindowsUserSymlink reports whether entry is a symlink reparse point
// (Go reports junctions, mount points and other tags as irregular) strictly
// below home, config or state of a carried or launch inventory. The rebuildable
// caches the carry skips (userCarrySkipped) keep the artefact guards.
func userWindowsUserSymlink(root, path string, entry os.DirEntry, mode userWindowsInventoryMode) bool {
	if entry.Type()&os.ModeSymlink == 0 || (mode != userWindowsInventoryLaunch && mode != userWindowsInventoryCarried) {
		return false
	}
	// Windows names are case-insensitive: homeGO is the homego cache. Only
	// ASCII letters fold, as the roots are ASCII; Unicode folding would turn
	// a directory such as confİg into config.
	path, root = userWindowsASCIILower(path), userWindowsASCIILower(root)
	for cache := range userCarrySkipped {
		cachePath := filepath.Join(root, filepath.FromSlash(cache))
		if path == cachePath || strings.HasPrefix(path, cachePath+string(filepath.Separator)) {
			return false
		}
	}
	for _, name := range []string{"home", "config", "state"} {
		if strings.HasPrefix(path, filepath.Join(root, name)+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func userWindowsASCIILower(text string) string {
	return strings.Map(func(r rune) rune {
		if 'A' <= r && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, text)
}

func userWindowsInventory(root string, mode userWindowsInventoryMode) error {
	// Runtime state is not an installed artefact: caches and sessions written
	// after publication legitimately grow past the artefact byte bounds. Only
	// the fresh pre-publication stage keeps every one of its bytes bounded.
	state := map[string]bool{}
	roots := userWindowsMutableState
	switch mode {
	case userWindowsInventoryInstalled:
		roots = nil
	case userWindowsInventoryCarried:
		roots = userWindowsCarriedState
	}
	for _, relative := range roots {
		state[filepath.Join(root, filepath.FromSlash(relative))] = true
	}
	// Launch and carried operator state additionally treat names below these
	// roots as data names.
	mutable := map[string]bool{}
	if mode == userWindowsInventoryLaunch || mode == userWindowsInventoryCarried {
		mutable = state
	}
	stateDescendant := func(path string) bool {
		if len(state) == 0 {
			return false
		}
		for current := filepath.Dir(path); len(current) > len(root); current = filepath.Dir(current) {
			if state[current] {
				return true
			}
		}
		return false
	}
	dataRoot := func(path string) string {
		if mode == userWindowsInventoryCleanup {
			return root
		}
		for current := filepath.Dir(path); len(current) > len(root); current = filepath.Dir(current) {
			if mutable[current] {
				return current
			}
		}
		return ""
	}
	var count int
	var total int64
	return filepath.WalkDir(root, func(path string, entry os.DirEntry, cause error) error {
		if cause != nil {
			return cause
		}
		count++
		if count > 250000 {
			return errors.New("Windows inventory file-count bound")
		}
		if userWindowsUserSymlink(root, path, entry, mode) {
			// A user symlink strictly below home, config or state is admitted
			// without being followed or counted; its parent keeps every guard.
			_, err := userWindowsIdentityBelow(filepath.Dir(path), true, dataRoot(filepath.Dir(path)))
			return err
		}
		if _, err := userWindowsIdentityBelow(path, true, dataRoot(path)); err != nil {
			return err
		}
		if mutable[path] && !entry.IsDir() {
			return errors.New("Windows mutable state root is not a private directory")
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.IsDir() {
			if !info.Mode().IsRegular() {
				return errors.New("Windows inventory contains nonregular objects")
			}
			if stateDescendant(path) {
				// Runtime data keeps the per-entry guards above, but its size
				// belongs to no installed artefact bound.
				return nil
			}
			total += info.Size()
			bound := int64(32 << 20)
			if strings.HasPrefix(path, filepath.Join(root, "runtime/node")+string(filepath.Separator)) || strings.HasPrefix(path, filepath.Join(root, "runtime/go")+string(filepath.Separator)) || strings.HasPrefix(path, filepath.Join(root, "runtime/codegraph")+string(filepath.Separator)) || path == filepath.Join(root, "runtime/archives/go.zip") || path == filepath.Join(root, "runtime/archives/node.zip") || path == filepath.Join(root, "supervisor.exe") {
				bound = 256 << 20
			}
			if info.Size() > bound || total > 2<<30 {
				return errors.New("Windows inventory physical byte bound")
			}
		}
		return nil
	})
}

// Remove only the stage this worker created, with the same volume/file identity
// and a complete owned, alias-free inventory; anything uncertain is preserved.
func userWindowsStageRemove(stage, identity string) error {
	observed, err := userWindowsIdentity(stage, true)
	if err != nil || observed != identity {
		return errors.Join(err, fmt.Errorf("uncertain Windows stage identity; preserved %q", stage))
	}
	if err := userWindowsInventory(stage, userWindowsInventoryCleanup); err != nil {
		return errors.Join(err, fmt.Errorf("uncertain Windows stage inventory; preserved %q", stage))
	}
	return os.RemoveAll(stage)
}

// userWindowsRetireReplacement renames the owned destination to a fresh
// sibling TARGET.replaced-<UTC> backup and returns the backup path with the
// physical identity it carries, so a failed replacement can restore exactly
// that tree.
func userWindowsRetireReplacement(destination string, now time.Time) (backup, identity string, err error) {
	backup = destination + ".replaced-" + now.UTC().Format("20060102T150405Z")
	if _, err := os.Lstat(backup); !os.IsNotExist(err) {
		return "", "", errors.Join(err, errors.New("Windows replacement backup path is already occupied"))
	}
	identity, err = userWindowsIdentity(destination, true)
	if err != nil {
		return "", "", err
	}
	if _, err := UserUpdatePreflight(destination); err != nil {
		return "", "", err
	}
	if err := userWindowsRenameBusy(destination, destination, backup); err != nil {
		return "", "", err
	}
	return backup, identity, nil
}

// userWindowsRestoreReplacement moves the retired backup back to its original
// destination after a failure before publication. Like the Unix
// userRestoreShellReplacement it never removes or overwrites a destination
// that exists: both trees are then retained and reported. A backup whose
// physical identity changed since the retire is never restored.
func userWindowsRestoreReplacement(destination, backup, identity string) error {
	if _, err := os.Lstat(destination); err == nil {
		return fmt.Errorf("replacement failure left a destination at %q; both trees retained, backup retained at %s", destination, backup)
	} else if !errors.Is(err, os.ErrNotExist) {
		return errors.Join(err, fmt.Errorf("Windows destination state is uncertain; backup retained at %s", backup))
	}
	if observed, err := userWindowsIdentity(backup, true); err != nil || observed != identity {
		return errors.Join(err, fmt.Errorf("Windows replacement backup identity differs; not restored, backup retained at %s", backup))
	}
	// No replace-existing flag: a destination that appeared after the Lstat
	// check is never overwritten.
	if err := userWindowsMoveNoReplaceBusy(backup, backup, destination); err != nil {
		return errors.Join(err, fmt.Errorf("previous Windows installation could not be restored; backup retained at %s", backup))
	}
	return nil
}

// userWindowsReplacementFailure joins a pre-publication failure with the
// outcome of restoring the retired installation.
func userWindowsReplacementFailure(cause error, destination, backup, identity string) error {
	if restoreErr := userWindowsRestoreReplacement(destination, backup, identity); restoreErr != nil {
		return errors.Join(cause, restoreErr)
	}
	return errors.Join(cause, fmt.Errorf("previous Windows installation restored to %q", destination))
}

// userWindowsWorker is a background acquisition that writes into the stage.
// Stop cancels and joins it, so the stage is never removed while it writes.
type userWindowsWorker struct {
	cancel context.CancelFunc
	done   chan error
	joined bool
	err    error
}

func userWindowsStartWorker(ctx context.Context, work func(context.Context) error) *userWindowsWorker {
	workCtx, cancel := context.WithCancel(ctx)
	worker := &userWindowsWorker{cancel: cancel, done: make(chan error, 1)}
	go func() { worker.done <- work(workCtx) }()
	return worker
}

// Wait joins the worker and returns its result; later calls repeat it.
func (w *userWindowsWorker) Wait() error {
	if !w.joined {
		w.err, w.joined = <-w.done, true
		w.cancel()
	}
	return w.err
}

// Stop cancels a still-running worker and waits for it to return.
func (w *userWindowsWorker) Stop() {
	if !w.joined {
		w.cancel()
		_ = w.Wait()
	}
}

func RunUserInstall(ctx context.Context, req UserInstallRequest) (result UserInstallResult, err error) {
	if ctx == nil || ctx.Err() != nil {
		return result, errors.New("Windows installation canceled")
	}
	channel, err := UserInstallChannel(req.Channel)
	if err != nil {
		return result, err
	}
	req.Channel = channel
	// The experience carries the channel authority: an explicit Main-preview
	// SDK source always means the Main channel, exactly as the confirmation
	// inspection derives it. Without this mirror a reconfigure of a Main
	// installation would retire into a Stable reinstall.
	if req.Experience != nil && req.Experience.SDKSource == "main-preview" {
		req.Channel = userChannelMain
	}
	// GGA is retired from the shell installer. Force it inert before any
	// inspection, staging or recording so an old profile or a crafted transport
	// cannot silently enable it; such a request then fails its confirmation
	// check below.
	userForceGGAInert(req.Experience)
	if err := userWindowsWorkerCheck(); err != nil {
		return result, err
	}
	confirmation, err := InspectUserInstall(req)
	if err != nil || confirmation != req.Confirmation {
		return result, errors.Join(err, errors.New("physical Windows selection confirmation differs"))
	}
	release, err := userAcquireOperationLock(req.Destination)
	if err != nil {
		return result, err
	}
	defer userReleaseOperationLock(release, &err)
	var backup string
	// A component-scoped update reuses the recorded installation: the scope is
	// bound to the reconfigure target and the recorded manifest supplies the
	// trusted component sources. An empty scope is a full install.
	scope, scopeErr := userInstallScopeOf(req)
	if scopeErr != nil {
		return result, scopeErr
	}
	var installed *userWindowsManifest
	goReuse := false
	retire := false
	if _, err := os.Lstat(req.Destination); err == nil {
		// A reconfigure/replace of the managed target (channel switch or
		// component update) is a fresh install over a retired backup, so the
		// idempotent already-installed branch must not consume it.
		if userWindowsReconfigureTarget() != req.Destination {
			if err := userWindowsVerify(ctx, req.Destination, io.Discard, io.Discard); err != nil {
				return result, err
			}
			selection, err := userWindowsRead(filepath.Join(req.Destination, "selection.json"), 4096)
			selected, selectionErr := userWindowsSelection(selection, req.Destination)
			if err != nil || selectionErr != nil || selected.Channel != channel {
				return result, errors.Join(err, selectionErr, errors.New("existing installation channel differs; no replacement"))
			}
			// A previous attempt can publish and verify the target before the
			// launchers are registered. Repair that tail on an idempotent run.
			launcherReport, launcherErr := userWindowsPublishLauncher(req.Destination)
			if launcherErr != nil {
				return result, errors.Join(launcherErr, errors.New("existing Windows installation could not publish the gentle-shell commands"))
			}
			if cleanupErr := userWindowsEphemeralCleanup(req.Destination); cleanupErr != nil {
				fmt.Fprintf(os.Stderr, "Windows installation is verified, but ephemeral cleanup failed; installer caches may remain in %q: %v\n", req.Destination, cleanupErr)
			}
			return UserInstallResult{req.Destination, filepath.Join(req.Destination, "prefix"), filepath.Join(req.Destination, "agent"), "already-installed", userWindowsLauncherNote(launcherReport)}, nil
		}
		// A reconfigure that only changes the SDK update channel swaps the
		// installed SDK in place; components, preferences, runtimes and the
		// supervisor stay untouched. Any other reconfigure keeps the full
		// retire-and-reinstall below.
		if result, applied, err := userWindowsChannelOverlay(ctx, req); err != nil {
			return result, err
		} else if applied {
			launcherReport, launcherErr := userWindowsPublishLauncher(req.Destination)
			if launcherErr != nil {
				return result, errors.Join(launcherErr, errors.New("channel overlay could not confirm the gentle-shell commands"))
			}
			result.LauncherNote = userWindowsLauncherNote(launcherReport)
			if cleanupErr := userWindowsEphemeralCleanup(req.Destination); cleanupErr != nil {
				fmt.Fprintf(os.Stderr, "Windows channel overlay is published and verified, but ephemeral cleanup failed; installer caches may remain in %q: %v\n", req.Destination, cleanupErr)
			}
			return result, nil
		}
		// Reconfigure: retire the previous tree to its .replaced- backup so the
		// fresh install below can publish into the confirmed destination.
		// Read the recorded manifest before the retire rename moves it away.
		if !scope.full {
			if userWindowsReconfigureTarget() != req.Destination {
				return result, errors.New("a component update requires the reconfigure target binding")
			}
			recorded, manifestErr := userWindowsManifestRead(req.Destination)
			if manifestErr != nil {
				return result, fmt.Errorf("component update requires a recorded installation: %w", manifestErr)
			}
			installed = &recorded
			goReuse = userWindowsGoReusable(req.Destination, installed, scope)
		} else if recorded, manifestErr := userWindowsManifestRead(req.Destination); manifestErr == nil {
			// A full reconfigure of a recorded installation still rebuilds a
			// fresh stage, so the operator state is carried from the recorded
			// agent.
			installed = &recorded
		}
		retire = true
	}
	if !scope.full && installed == nil {
		return result, errors.New("a component update requires a recorded installation")
	}
	var mainArtifact userWindowsArtifact
	var mainData []byte
	if channel == "main" && !scope.reused[UserComponentSDK] {
		fmt.Fprintln(os.Stderr, "Windows install phase: main-acquire")
		mainArtifact, mainData, err = userWindowsMainSnapshot(ctx) // Confirmed choice, before first filesystem effect.
		if err != nil {
			return result, userMainSDKFailure("Main SDK acquisition", err)
		}
		if _, err := userWindowsMainFiles(ctx, mainData, mainArtifact); err != nil {
			return result, userMainSDKFailure("Main SDK acquisition", err)
		}
		fmt.Fprintf(os.Stderr, "Frozen canonical Gentle Shell Main: %s archive SHA256 %s (TLS publisher, not signed binary)\n", mainArtifact.Prefix, mainArtifact.SHA)
	}
	published := false
	if retire {
		// Reconfigure: retire the previous tree to its .replaced- backup so the
		// fresh install below can publish into the confirmed destination. The
		// pure acquisition above runs first, so a failed download never
		// retires anything.
		var backupIdentity string
		backup, backupIdentity, err = userWindowsRetireReplacement(req.Destination, time.Now())
		if err != nil {
			return result, err
		}
		fmt.Fprintf(os.Stderr, "Windows install phase: replaced previous installation %s -> %s\n", req.Destination, backup)
		// Registered before the stage cleanup, so it runs after it: every
		// failure before publication moves the retired tree back. A published
		// destination is never touched.
		defer func() {
			if !published {
				err = userWindowsReplacementFailure(err, req.Destination, backup, backupIdentity)
			}
		}()
	}
	parent := filepath.Dir(req.Destination)
	stage, err := os.MkdirTemp(parent, ".gentle-shell-windows-stage-")
	if err != nil {
		return result, err
	}
	stageIdentity, identityErr := userWindowsIdentity(stage, true)
	if identityErr != nil {
		return result, identityErr // Do not claim ownership or remove an unknown stage.
	}
	defer func() {
		if published {
			return
		}
		// A canceled provision kills only Node; its npm/Go descendants may still write.
		if cause := userWindowsJobQuiesce(30 * time.Second); cause != nil {
			err = errors.Join(err, cause, fmt.Errorf("owned Windows processes may still write; preserved %q", stage))
			return
		}
		err = errors.Join(err, userWindowsStageRemove(stage, stageIdentity))
	}()
	if err := userWindowsPrivate(stage); err != nil {
		return result, err
	}
	for _, directory := range []string{"home", "config", "state", "agent/bin", "tmp", "project", "runtime/cache", "runtime/archives", "runtime/node", "runtime/go", "bin"} {
		if err := os.MkdirAll(filepath.Join(stage, filepath.FromSlash(directory)), 0700); err != nil {
			return result, err
		}
	}
	// Component reuse copies the out-of-scope trees of the retired
	// installation into the stage before anything acquires or provisions.
	if !scope.full {
		fmt.Fprintln(os.Stderr, "Windows install phase: component-reuse")
		if err := userWindowsReuseComponents(ctx, stage, backup, installed, req, scope, goReuse); err != nil {
			return result, err
		}
	}
	// System-Go reuse is decided before any artifact is downloaded: a caller
	// go.exe that passes the full reuse contract replaces the pinned go.zip
	// acquisition and is recorded inside the staged target itself. Anything
	// else falls back to the pinned artifact unchanged.
	fmt.Fprintln(os.Stderr, "Windows install phase: system-go-detect")
	systemGo, systemGoOK := userWindowsSystemGoDetect(ctx)
	if systemGoOK && !goReuse {
		if err := userWindowsSystemGoStage(stage, systemGo); err != nil {
			return result, err
		}
		fmt.Fprintf(os.Stderr, "Windows install phase: system-go reused %s (%s)\n", systemGo.Version, systemGo.Go)
	}
	if err := userStageExperience(ctx, stage, req.Experience); err != nil {
		return result, err
	}
	if err := userStageTelemetryOptOut(stage); err != nil {
		return result, err
	}
	fmt.Fprintln(os.Stderr, "Windows install phase: codegraph-acquire")
	codegraph := userWindowsStartWorker(ctx, func(ctx context.Context) error {
		return userWindowsCodeGraphAcquire(ctx, stage, req, scope)
	})
	// Registered after the stage cleanup, so it runs before it: an early
	// return cancels and joins the acquisition before the stage is removed.
	defer codegraph.Stop()
	// The Windows stock provision helper requires its exact six-field
	// selection ABI. Preferences are already materialized in the staged
	// config/state/mcp files and must not widen this helper boundary.
	selection := userWindowsStagedSelection(req)
	if err := userWindowsWrite(filepath.Join(stage, "selection.json"), selection); err != nil {
		return result, err
	}
	started := time.Now()
	phase := func(step, artifact string) {
		fmt.Fprintf(os.Stderr, "Windows install phase: %s %s %dms\n", step, artifact, time.Since(started).Milliseconds())
	}
	type fetchedArtifact struct {
		data []byte
		err  error
	}
	fetched := make([]fetchedArtifact, len(userWindowsArtifacts))
	var downloads sync.WaitGroup
	for index, artifact := range userWindowsArtifacts {
		if userWindowsGoZipSkipped(systemGoOK, artifact.Archive) || (index == 1 && goReuse) {
			continue // System Go reused or the recorded Go runtime is reused: the pinned Go artifact is never acquired.
		}
		if index == 0 && scope.reused[UserComponentNode] {
			continue // The installed Node runtime is reused.
		}
		if index >= 2 && scope.reused[UserComponentSDK] {
			continue // The reused agent carries the pinned tools.
		}
		phase("acquire", artifact.Archive)
		downloads.Add(1)
		index, artifact := index, artifact
		go func() {
			defer downloads.Done()
			fetched[index].data, fetched[index].err = userWindowsAcquire(ctx, artifact, filepath.Join(stage, "runtime/archives", artifact.Archive), req.Destination)
		}()
	}
	downloads.Wait()
	for index, artifact := range userWindowsArtifacts {
		if userWindowsGoZipSkipped(systemGoOK, artifact.Archive) || (index == 1 && goReuse) {
			continue // The reused system/recorded Go needs no unpacked runtime/go tree.
		}
		if index == 0 && scope.reused[UserComponentNode] {
			continue // The installed Node runtime is reused.
		}
		if index >= 2 && scope.reused[UserComponentSDK] {
			continue // The reused agent carries the pinned tools.
		}
		if fetched[index].err != nil {
			return result, fetched[index].err
		}
		phase("unpack", artifact.Archive)
		data := fetched[index].data
		if index < 2 {
			directory := "node"
			if index == 1 {
				directory = "go"
			}
			if _, err := userWindowsZIP(ctx, data, artifact, filepath.Join(stage, "runtime", directory), ""); err != nil {
				return result, err
			}
		} else {
			name := strings.TrimSuffix(artifact.Archive, ".zip") + ".exe"
			member, err := userWindowsZIP(ctx, data, artifact, "", artifact.Prefix+"/"+name)
			if err != nil {
				return result, err
			}
			if err := userWindowsWrite(filepath.Join(stage, "agent/bin", name), member); err != nil {
				return result, err
			}
		}
	}
	if err := codegraph.Wait(); err != nil {
		return result, err
	}
	fmt.Fprintln(os.Stderr, "Windows install phase: codegraph-ready")
	if channel == "main" {
		if err := userWindowsStageMainMetadata(stage, scope.reused[UserComponentSDK], mainArtifact, mainData); err != nil {
			return result, err
		}
	}
	phase("runtimes-ready", "all")
	for _, name := range []string{"user.npmrc", "global.npmrc"} {
		if err := userWindowsWrite(filepath.Join(stage, "config", name), nil); err != nil {
			return result, err
		}
	}
	helper, err := assets.ReadWindowsUserHelper()
	if err != nil {
		return result, err
	}
	if err := userWindowsWrite(filepath.Join(stage, "provision.mjs"), helper); err != nil {
		return result, err
	}
	// The selected reviewed supplier list: the same list authority this build
	// just resolved (live repository copy with the embedded fallback) is
	// written into the stage, so the provisioner reads exactly the list
	// detection used, and the published installation retains it for verify.
	_, listBytes, err := userSelectedReviewedListFunc(ctx)
	if err != nil {
		return result, err
	}
	if err := userWindowsWrite(filepath.Join(stage, "gentle-pi-suppliers.json"), listBytes); err != nil {
		return result, err
	}
	lockHelper, err := assets.ReadPrivateHelper("complete-generated-lock-sri.mjs")
	if err != nil {
		return result, err
	}
	if err := userWindowsWrite(filepath.Join(stage, "complete-generated-lock-sri.mjs"), lockHelper); err != nil {
		return result, err
	}
	self, err := userWindowsExecutable()
	if err != nil {
		return result, err
	}
	image, err := userWindowsReadTrusted(self, 256<<20, false)
	if err != nil {
		return result, err
	}
	if err := userWindowsWrite(filepath.Join(stage, "supervisor.exe"), image); err != nil {
		return result, err
	}
	phase("provision", "stock")
	if !scope.reused[UserComponentSDK] {
		if err := userWindowsProvision(ctx, stage, "install", io.Discard, os.Stderr); err != nil {
			return result, err
		}
	} else {
		fmt.Fprintln(os.Stderr, "Windows install phase: provision-reused stock")
	}
	phase("provision-ready", "stock")
	if channel == "main" && !scope.reused[UserComponentSDK] {
		fmt.Fprintln(os.Stderr, "Windows install phase: overlay main")
		if err := userWindowsInventory(stage, userWindowsInventoryInstalled); err != nil {
			return result, userMainSDKFailure("Main SDK overlay", err)
		}
		gentle, stock := filepath.Join(stage, "prefix/node_modules/gentle-pi"), filepath.Join(stage, "stock-gentle-pi")
		if err := os.Rename(gentle, stock); err != nil {
			return result, userMainSDKFailure("Main SDK overlay", err)
		}
		if _, err := userWindowsZIP(ctx, mainData, mainArtifact, gentle, ""); err != nil {
			return result, userMainSDKFailure("Main SDK overlay", err)
		}
		for _, name := range []string{".gentle-ai", "node_modules"} {
			original := filepath.Join(stock, name)
			if _, err := os.Lstat(original); errors.Is(err, os.ErrNotExist) && name == "node_modules" {
				continue
			} else if err != nil {
				return result, userMainSDKFailure("Main SDK overlay", err)
			}
			if err := os.Rename(original, filepath.Join(gentle, name)); err != nil {
				return result, userMainSDKFailure("Main SDK overlay", err)
			}
		}
		if err := userWindowsCompareMain(ctx, mainData, mainArtifact, gentle); err != nil {
			return result, userMainSDKFailure("Main SDK overlay", err)
		}
		if err := userWindowsProvision(ctx, stage, "overlay", io.Discard, os.Stderr); err != nil {
			return result, userMainSDKFailure("Main SDK overlay", err)
		}
		fmt.Fprintln(os.Stderr, "Windows install phase: overlay-ready main")
	}
	// Declaration files and source maps are never loaded at run time. Each file
	// costs a real-time antivirus scan on first use, so dropping them shortens
	// the first launch. Best effort: only a cancelled context fails the install.
	phase("prune", "prefix")
	if err := userPrunePrefix(ctx, stage, scope.reused[UserComponentSDK], os.Stderr); err != nil {
		return result, err
	}
	if installed != nil && !scope.reused[UserComponentSDK] {
		// A rebuilt agent must not look like a fresh installation to the
		// operator: provider logins, sessions, project state and user models
		// survive every update through the retired installation's agent.
		fmt.Fprintln(os.Stderr, "Windows install phase: carry-operator-state")
		if err := userCarryAgentState(ctx, filepath.Join(backup, "agent"), filepath.Join(stage, "agent")); err != nil {
			return result, fmt.Errorf("operator state carry: %w", err)
		}
	}
	if installed != nil {
		// The isolated home, config and state hold the operator's logins,
		// model profiles and hook state; every replacement keeps them.
		fmt.Fprintln(os.Stderr, "Windows install phase: carry-home-config-state")
		if _, err := userCarryInstallState(ctx, backup, stage, os.Stderr, backup); err != nil {
			return result, fmt.Errorf("operator home/config/state carry: %w", err)
		}
	}
	for _, product := range []string{"pi", "gentle-shell"} {
		if err := userWindowsWrite(filepath.Join(stage, "bin", product+".cmd"), userWindowsBinding(req.Destination, product)); err != nil {
			return result, err
		}
	}
	if err := userWindowsInventory(stage, userWindowsPublicationInventory(installed)); err != nil {
		return result, err
	}
	observed, err := InspectUserInstall(req)
	if err != nil || observed != req.Confirmation {
		return result, errors.Join(err, errors.New("Windows selection changed before publication"))
	}
	prefixID, err := userWindowsIdentity(filepath.Join(stage, "prefix"), true)
	if err != nil {
		return result, err
	}
	agentID, err := userWindowsIdentity(filepath.Join(stage, "agent"), true)
	if err != nil {
		return result, err
	}
	sid, err := userWindowsSID()
	if err != nil {
		return result, err
	}
	lock, err := userWindowsRead(filepath.Join(stage, "source/package-lock.json"), 32<<20)
	if err != nil {
		return result, err
	}
	sdkVersion, err := userWindowsLockGentlePiVersion(lock)
	if err != nil {
		return result, err
	}
	manifest := userWindowsManifest{Schema: userWindowsSchema, Destination: req.Destination, SID: sid, Identity: stageIdentity, SupervisorSHA: userWindowsSHA(image), PrefixIdentity: prefixID, AgentIdentity: agentID, SelectionSHA: userWindowsSHA(selection), LockSHA: userWindowsSHA(lock), SDKVersion: sdkVersion}
	if channel == "main" {
		if !scope.reused[UserComponentSDK] {
			manifest.MainCommit, manifest.MainArchiveSHA = strings.TrimPrefix(mainArtifact.Prefix, "gentle-shell-"), mainArtifact.SHA
		} else if installed != nil {
			manifest.MainCommit, manifest.MainArchiveSHA = installed.MainCommit, installed.MainArchiveSHA
		}
	}
	// Component pins: the recorded pins let the next update check scope
	// itself. The provision helper digest covers the stock dependency seed;
	// the CodeGraph and Context7 pins derive from this build's composition.
	if pin, pinErr := userWindowsSDKLockSHA(); pinErr == nil {
		manifest.SDKLockSHA = pin
	} else {
		return result, pinErr
	}
	if pin, pinErr := userWindowsToolsPinSHA(); pinErr == nil {
		manifest.ToolsSHA = pin
	} else {
		return result, pinErr
	}
	if pin, pinErr := userWindowsGoPinSHA(); pinErr == nil {
		manifest.GoSHA = pin
	} else {
		return result, pinErr
	}
	manifest.CodeGraph = req.Experience != nil && req.Experience.CodeGraph == "on"
	if manifest.CodeGraph {
		if pin, pinErr := userWindowsCodeGraphPinSHA(); pinErr == nil {
			manifest.CodeGraphSHA = pin
		} else {
			return result, pinErr
		}
	}
	if req.Experience != nil && req.Experience.Context7 != "" {
		if pin, pinErr := userWindowsContext7EntrySHA(req.Experience.Context7); pinErr == nil {
			manifest.Context7SHA = pin
		} else {
			return result, pinErr
		}
	}
	encoded, _ := json.Marshal(manifest)
	if err := userWindowsWrite(filepath.Join(stage, "manifest.json"), append(encoded, '\n')); err != nil {
		return result, err
	}
	fmt.Fprintln(os.Stderr, "Windows install phase: publish")
	if err := userWindowsMoveNoReplaceBusy(stage, stage, req.Destination); err != nil {
		return result, err
	} // No replace-existing flag.
	published = true
	fmt.Fprintln(os.Stderr, "Windows install phase: verify")
	// The verification runs on its own budget: the install deadline is spent,
	// and an inherited deadline here would leave the published installation
	// unqualified (issue #5714). Cooperative cancellation still applies.
	verifyCtx, cancelVerify := userWindowsVerifyContext(ctx)
	defer cancelVerify()
	if err := userWindowsVerify(verifyCtx, req.Destination, io.Discard, io.Discard); err != nil {
		return result, errors.Join(err, errors.New("published Windows installation remains unqualified; preserved, no success reported"))
	}
	launcherReport, launcherErr := userWindowsPublishLauncher(req.Destination)
	if launcherErr != nil {
		return result, errors.Join(launcherErr, errors.New("published Windows installation could not publish the gentle-shell commands"))
	}
	result.LauncherNote = userWindowsLauncherNote(launcherReport)
	// The installation is published and verified; drop only the ephemeral
	// caches. runtime/archives stays: launch verification re-reads it.
	// Failure is reported but never retracts the published installation.
	if cleanupErr := userWindowsEphemeralCleanup(req.Destination); cleanupErr != nil {
		fmt.Fprintf(os.Stderr, "Windows installation is published and verified, but ephemeral cleanup failed; installer caches may remain in %q: %v\n", req.Destination, cleanupErr)
	}
	// A reconfigure retired the previous installation to its .replaced-
	// backup. Bound those backups to one recent tree now that the replacement
	// is published, verified and launched. Retention failure is reported but
	// never retracts the valid installation; uncertain candidates are
	// preserved whole and named.
	if backup != "" {
		if retentionErr := userWindowsPruneReplacedBackups(req.Destination, backup); retentionErr != nil {
			fmt.Fprintf(os.Stderr, "Windows installation is published and verified, but replaced-backup retention failed; older backups may remain beside %q: %v\n", req.Destination, retentionErr)
		}
	}
	return UserInstallResult{req.Destination, filepath.Join(req.Destination, "prefix"), filepath.Join(req.Destination, "agent"), "installed", result.LauncherNote}, nil
}

func userWindowsLocalAppData() (string, error) {
	if local := os.Getenv("LOCALAPPDATA"); local != "" {
		return local, nil
	}
	// The worker environment is deliberately private and may omit
	// LOCALAPPDATA. Resolve the real per-user folder from the token instead.
	local, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, windows.KF_FLAG_DEFAULT)
	if err != nil || local == "" {
		return "", errors.Join(err, errors.New("LOCALAPPDATA is unavailable"))
	}
	return local, nil
}

// RunUserLaunchProbe is the Windows stub of the Linux delegated-unit launch
// probe (#5713): Windows supervises the runtime through its own cooperative
// worker, so there is no transient-unit precondition to prove here.
func RunUserLaunchProbe(context.Context, string) error { return nil }

// userWindowsStageMainMetadata stages the acquired Main snapshot descriptor
// and archive. A component update that reuses the SDK already carried both
// from the retired installation and never acquired a snapshot, so it keeps
// the reused pair (#6239).
func userWindowsStageMainMetadata(stage string, reusedSDK bool, artifact userWindowsArtifact, data []byte) error {
	if reusedSDK {
		return nil
	}
	metadata, err := json.Marshal(artifact)
	if err != nil {
		return err
	}
	if err := userWindowsWrite(filepath.Join(stage, "main.json"), metadata); err != nil {
		return err
	}
	return userWindowsWrite(filepath.Join(stage, "runtime/archives/main.zip"), data)
}
