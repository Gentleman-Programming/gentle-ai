//go:build linux || darwin

package shellinstaller

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"time"

	assets "github.com/gentleman-programming/gentle-ai/v5/scripts"
)

// The POSIX installation flow shared by Linux and darwin. Each platform keeps
// its public entry points and supplies the per-OS hooks this flow calls:
// userBootstrapPublish, userOwnedRun, userLaunchLimits and userExecutable.

// userCanonicalRequest resolves each operator-supplied path once with
// userCanonicalPath before the strict checks. Paths that are not clean and
// absolute stay verbatim so those checks refuse them with their own message.
func userCanonicalRequest(req UserInstallRequest) (UserInstallRequest, error) {
	for _, path := range []*string{&req.Destination, &req.SharedPrefix, &req.SharedAgent} {
		if !privateHierarchyPath(*path) {
			continue
		}
		canonical, err := userCanonicalPath(*path)
		if err != nil {
			return req, err
		}
		*path = canonical
	}
	return req, nil
}

func userValidateInstall(req UserInstallRequest) error {
	if err := userExperienceSupported(req.Experience); err != nil {
		return err
	}
	if req.Experience != nil && req.Mode != "separate" {
		switch req.Mode {
		case "shared":
			if req.Experience.SDKSource == "main-preview" {
				return experienceError("Main preview is not available with the retained Shared prefix; use On my existing Pi or Separate")
			}
		case "agent":
			// Every selection is staged privately; the agent is only the settings home.
		default:
			return experienceError("explicit experience requires a fresh Separate, Shared or agent-reuse runtime")
		}
	}
	req, err := userCanonicalRequest(req)
	if err != nil {
		return err
	}
	if !userSelectionPath(req.Destination) || (req.Mode != "separate" && req.Mode != "shared" && req.Mode != "agent") {
		return privateError("refused", errors.New("choose separate or shared mode and a canonical absolute target using only ASCII letters, digits, /, _, . or -"))
	}
	parent, err := privateDirectory(filepath.Dir(req.Destination))
	if err != nil {
		return err
	}
	fresh := true
	reconfigure := req.Experience != nil && userReconfigureTarget() == req.Destination
	if err := privateDestination(req.Destination); err != nil {
		if req.Experience != nil && !reconfigure {
			return experienceError("explicit experience requires a new empty target; existing preferences are preserved")
		}
		fresh = false
		if reconfigure {
			manifest, readErr := userReadInstallationManifest(req.Destination)
			if readErr != nil || manifest.Mode != req.Mode || (req.Mode == "shared" && (manifest.Prefix != req.SharedPrefix || manifest.Agent != req.SharedAgent)) {
				return err
			}
		} else {
			manifest, readErr := userReadManifest(context.Background(), req.Destination)
			if readErr != nil || manifest.Mode != req.Mode || (req.Mode == "shared" && (manifest.Prefix != req.SharedPrefix || manifest.Agent != req.SharedAgent)) {
				return err
			}
		}
	}
	if req.Mode == "separate" {
		if req.SharedPrefix != "" || req.SharedAgent != "" {
			return privateError("refused", errors.New("separate mode cannot select shared paths"))
		}
		return nil
	}
	if req.Mode == "agent" {
		if req.SharedPrefix != "" || req.SharedAgent == "" || !privateHierarchyPath(req.SharedAgent) || userPathsOverlap(req.SharedAgent, req.Destination) {
			return privateError("refused", errors.New("agent reuse requires one absolute existing agent disjoint from the target"))
		}
		if fresh {
			return userAgentPreflight(req.SharedAgent, req.Destination, req.Experience)
		}
		return nil
	}
	if userPathsOverlap(req.SharedPrefix, req.SharedAgent) {
		return errors.New("shared prefix and agent must be disjoint")
	}
	for _, path := range []string{req.SharedPrefix, req.SharedAgent} {
		if !userSelectionPath(path) || userPathsOverlap(path, req.Destination) {
			return privateError("refused", errors.New("shared paths must use the supported target character set and remain disjoint from the target in both directions"))
		}
		selected, err := privateDirectory(path)
		if err != nil {
			return err
		}
		if selected.Sys().(*syscall.Stat_t).Dev != parent.Sys().(*syscall.Stat_t).Dev {
			return errors.New("shared recovery requires one physical filesystem")
		}
	}
	if fresh {
		if err := userToolBinAvailable(req.SharedAgent); err != nil {
			return err
		}
	}
	// The selected stock Pi is the operator's file, not one this installer wrote.
	_, err = privateForeignPhysical(filepath.Join(req.SharedPrefix, "lib/node_modules/@earendil-works/pi-coding-agent/dist/bundle/cli.js"))
	return err
}

func userInspectInstall(req UserInstallRequest) (string, error) {
	if err := userExperienceSupported(req.Experience); err != nil {
		return "", err
	}
	req, err := userCanonicalRequest(req)
	if err != nil {
		return "", err
	}
	if err := ValidateUserInstall(req); err != nil {
		return "", err
	}
	if _, statErr := os.Lstat(req.Destination); statErr == nil {
		data, err := os.ReadFile(filepath.Join(req.Destination, "installation.json"))
		if err != nil {
			return "", err
		}
		identity, err := userIdentity(req.Destination)
		return userConfirmation(req, identity+fmt.Sprintf("%x", sha256.Sum256(data))), err
	}
	identity, err := userIdentity(filepath.Dir(req.Destination))
	if err != nil {
		return "", err
	}
	if req.Mode == "shared" || req.Mode == "agent" {
		paths := []string{req.SharedPrefix, req.SharedAgent}
		if req.Mode == "agent" {
			paths = []string{req.SharedAgent}
		}
		var stamps []string
		for pass := 0; pass < 2; pass++ {
			for index, path := range paths {
				stamp, inspectErr := userTreeStamp(path)
				if inspectErr != nil {
					return "", inspectErr
				}
				if pass == 0 {
					stamps = append(stamps, stamp)
					identity += ":" + stamp
				} else if stamps[index] != stamp {
					return "", errors.New("shared selection changed between inspections")
				}
			}
		}
	}
	return userConfirmation(req, identity), nil
}

func userEnvironment(root, prefix, agent string) []string {
	return []string{"HOME=" + root + "/home", "TMPDIR=" + root + "/tmp", "XDG_CONFIG_HOME=" + root + "/config", "XDG_STATE_HOME=" + root + "/state",
		"GENTLE_PI_CONFIG_HOME=" + root + "/config", "PI_CODING_AGENT_DIR=" + agent, "GENTLE_PI_AGENT_HOME=" + agent, "GENTLE_PI_NO_SKILL_REGISTRY=1",
		"PATH=" + root + "/runtime/node/bin:/usr/bin:/bin", "NPM_CONFIG_PREFIX=" + prefix, "npm_config_prefix=" + prefix,
		"NPM_CONFIG_IGNORE_SCRIPTS=true", "npm_config_ignore_scripts=true", "NPM_CONFIG_USERCONFIG=" + root + "/config/user.npmrc",
		"NPM_CONFIG_GLOBALCONFIG=" + root + "/config/global.npmrc", "NPM_CONFIG_CACHE=" + root + "/runtime/cache", "NPM_CONFIG_AUDIT=false", "NPM_CONFIG_FUND=false", "NODE_USE_SYSTEM_CA=1"}
}

type userDirectInstallKey struct{}

func userDirectInstall(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	direct, _ := ctx.Value(userDirectInstallKey{}).(bool)
	return direct
}

// userUnixNpmNetworkTimeout mirrors NPM_NETWORK_TIMEOUT in
// scripts/provision-gentle-shell-private-global.mjs (1200000 ms), the helper
// the Unix flow runs for both global provisioning and verification: the
// budget one network-bound npm run may take. The .mjs file stays the source
// of truth; the deadline guard test parses it to keep this mirror honest.
const userUnixNpmNetworkTimeout = 20 * time.Minute

// userUnixProvisionBound is the external budget a single network-bound
// provision invocation (global install or verify) may consume.
const userUnixProvisionBound = userUnixNpmNetworkTimeout

// userUnixInstallBound budgets the whole staged install: global provisioning
// and the verify readback each may run one network-bound npm composition,
// with a further invocation of margin for the main channel, plus headroom
// for bootstrap, extraction and publication. The former 870s bound aligned
// with the Windows 900s bound that expired after publish in the field
// (issue #5714).
const userUnixInstallBound = 3*userUnixProvisionBound + 10*time.Minute

func userRunInstall(ctx context.Context, req UserInstallRequest) (result UserInstallResult, err error) {
	if ctx == nil || ctx.Err() != nil {
		return result, privateError("canceled", context.Canceled)
	}
	// GGA is retired from the shell installer. Force it inert before any
	// inspection, staging or manifest recording so an old profile or a crafted
	// transport cannot silently enable it; such a request then fails its
	// physical confirmation check below.
	userForceGGAInert(req.Experience)
	if userDirectInstall(ctx) {
		if err = userDirectKernelCheck(); err != nil {
			return result, err
		}
	} else if err = UserKernelCheck(); err != nil {
		return result, err
	}
	if req, err = userCanonicalRequest(req); err != nil {
		return result, err
	}
	userShellStepBegin(ctx, 1, 5, "Validate the selection and target")
	userShellDetail(ctx, 1, 5, "Checking the destination and private parent")
	userShellDetail(ctx, 1, 5, "Verifying the inspected selection")
	userShellStep(ctx, 1, 5, "Selection and target validated")
	confirmation, err := InspectUserInstall(req)
	if err != nil || req.Confirmation != confirmation {
		return result, privateError("refused", errors.Join(err, errors.New("physical selection confirmation differs")))
	}
	release, err := userAcquireOperationLock(req.Destination)
	if err != nil {
		return result, err
	}
	defer userReleaseOperationLock(release, &err)
	if _, statErr := os.Lstat(req.Destination); statErr == nil && userReconfigureTarget() != req.Destination {
		manifest, err := userReadManifest(ctx, req.Destination)
		if err != nil {
			return result, err
		}
		if manifest.PNPM != nil {
			return UserInstallResult{req.Destination, manifest.Prefix, manifest.Agent, "ComponentInstalled", ""}, nil
		}
		if err = userVerifyInstalledGlobal(ctx, req.Destination, manifest); err != nil {
			return result, userGraphRepairError(req.Destination, req.Mode, err)
		}
		if err = userVerifyRecordedSuppliers(ctx, req.Destination, manifest); err != nil {
			return result, err
		}
		if err = userNativeReadback(ctx, filepath.Join(manifest.Prefix, "lib/node_modules/gentle-pi/.gentle-ai")); err != nil {
			return result, err
		}
		return UserInstallResult{req.Destination, manifest.Prefix, manifest.Agent, "ComponentInstalled", ""}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, userUnixInstallBound)
	defer cancel()
	// Registered before the workspace finish so it observes the final outcome:
	// any failure after the first write to the operator's Pi agent restores it.
	// Once publication commits, the manifest is bound to the agent and the
	// rollback is disarmed: later failures are reported, never restored.
	var agentRollback *userAgentRollback
	ctx, published := userWithPublicationCommit(ctx)
	defer func() {
		if agentRollback != nil && err != nil {
			result, err = UserInstallResult{}, agentRollback.settle(err, *published, filepath.Dir(req.Destination))
		}
	}()
	if _, statErr := os.Lstat(req.Destination); statErr == nil && userReconfigureTarget() == req.Destination {
		release, lockErr := userSessionLock(req.Destination, true)
		if lockErr != nil {
			return result, lockErr
		}
		defer userReleaseOperationLock(release, &err)
		if err := userCheckShellProcesses(req.Destination); err != nil {
			return result, err
		}
		// A reconfigure that only changes the SDK update channel swaps the
		// installed SDK declaration in place; components, preferences,
		// runtimes and the supervisor stay untouched. Any other reconfigure
		// keeps the full retire-and-reinstall below.
		if result, applied, err := userUnixChannelOverlay(ctx, req); err != nil {
			return result, err
		} else if applied {
			return result, nil
		}
	}
	// A component-scoped update reuses the recorded installation: the scope is
	// bound to the reconfigure target and the recorded manifest supplies the
	// trusted prefix/agent/runtime sources. Nothing else may enter reuse.
	scope, scopeErr := userInstallScopeOf(req)
	if scopeErr != nil {
		return result, scopeErr
	}
	var existing *userManifest
	if !scope.full {
		if userReconfigureTarget() != req.Destination {
			return result, privateError("refused", errors.New("a component update requires the reconfigure target binding"))
		}
		recorded, manifestErr := userReadReusableManifest(ctx, req.Destination, scope)
		if manifestErr != nil {
			return result, privateError("refused", fmt.Errorf("component update requires a recorded installation: %w", manifestErr))
		}
		existing = &recorded
	} else if recorded, manifestErr := userReadManifest(ctx, req.Destination); manifestErr == nil {
		// A full reconfigure of a recorded installation still rebuilds a fresh
		// stage, so the operator state is carried from the recorded agent.
		existing = &recorded
	}
	userShellStepBegin(ctx, 2, 5, "Prepare the private stage and preferences")
	userShellDetail(ctx, 2, 5, "Creating the private staging workspace")
	workspace, err := os.MkdirTemp(filepath.Dir(req.Destination), ".gentle-user-")
	if err != nil {
		return result, err
	}
	identity, err := privateDirectory(workspace)
	sharedProvisioningStarted := false
	defer func() {
		result, err = userInstallFinish(ctx, result, err, workspace, identity, req, sharedProvisioningStarted)
	}()
	if err != nil {
		return result, err
	}
	root := filepath.Join(workspace, "installed")
	userShellDetail(ctx, 2, 5, "Validating the stage preferences")
	stageFiles, err := userValidateInstallStage(ctx, req.Mode, req.Experience)
	if err != nil {
		return result, err
	}
	userShellDetail(ctx, 2, 5, "Creating the private staging skeleton")
	if err = userStageSkeleton(root); err != nil {
		return result, err
	}
	if !scope.full {
		userShellDetail(ctx, 2, 5, "Reusing unchanged components from the installation")
		if err = userReuseComponents(ctx, root, req, existing, scope); err != nil {
			return result, err
		}
	}
	userShellDetail(ctx, 2, 5, "Writing persona and recommended preferences")
	if err = userStagePreferences(ctx, root, req.Mode, req.Experience, stageFiles); err != nil {
		return result, err
	}
	userShellStep(ctx, 2, 5, "Private stage and preferences prepared")
	userShellStepBegin(ctx, 3, 5, "Install the runtime and pinned suppliers")
	if err = userWriteBootstrapHelpers(root); err != nil {
		return result, err
	}
	if scope.reused[UserComponentNode] {
		userShellDetail(ctx, 3, 5, "Reusing the installed Node runtime")
	} else {
		userShellDetail(ctx, 3, 5, "Downloading Node 24.18.0")
		if err = userBootstrap(ctx, root, workspace); err != nil {
			return result, fmt.Errorf("runtime acquisition: %w", err)
		}
	}
	userShellDetail(ctx, 3, 5, "Verifying the pinned Node runtime")
	node := filepath.Join(root, "runtime/node/bin/node")
	if _, err = privateNativeFile(ctx, node, 0700, privateNativeNodeSize, privateNativeNodeSHA); err != nil {
		return result, fmt.Errorf("bootstrap Node readback: %w", err)
	}
	userShellDetail(ctx, 3, 5, "Provisioning bundled assets")
	if err = userProvisionAssets(ctx, root, true); err != nil {
		return result, err
	}
	helperPath := filepath.Join(root, "provision.mjs")
	prefix, agent := filepath.Join(root, "prefix"), filepath.Join(root, "agent")
	finalPrefix, finalAgent := filepath.Join(req.Destination, "prefix"), filepath.Join(req.Destination, "agent")
	if req.Mode == "shared" {
		prefix, agent, finalPrefix, finalAgent = req.SharedPrefix, req.SharedAgent, req.SharedPrefix, req.SharedAgent
	}
	if req.Mode == "agent" {
		agent, finalAgent = req.SharedAgent, req.SharedAgent
		if err = userSnapshotOwnedAgentSettings(ctx, agent, root); err != nil {
			return result, fmt.Errorf("agent settings preimage: %w", err)
		}
	}
	// Acquire and verify pinned fd/rg inside the private stage before any
	// selected Shared object changes; binding into AGENT/bin comes later.
	userShellDetail(ctx, 3, 5, "Downloading pinned tools")
	if err = userToolsAcquire(ctx, root); err != nil {
		return result, fmt.Errorf("pinned tool acquisition: %w", err)
	}
	userShellDetail(ctx, 3, 5, "Preparing optional CodeGraph")
	if scope.reused[UserComponentCodeGraph] && req.Experience != nil && req.Experience.CodeGraph == "on" {
		userShellDetail(ctx, 3, 5, "Reusing the installed CodeGraph library")
	} else if err = userCodeGraphProvision(ctx, root, req.Mode, req.Experience); err != nil {
		return result, fmt.Errorf("optional CodeGraph provisioning: %w", err)
	}
	if req.Experience != nil && req.Experience.CodeGraph == "on" {
		if err = userStageCodeGraphExecutable(ctx, root, req.Destination); err != nil {
			return result, err
		}
	}
	freshConfirmation, inspectErr := InspectUserInstall(req)
	if inspectErr != nil || freshConfirmation != req.Confirmation {
		return result, privateError("preimage", errors.Join(inspectErr, errors.New("selected files changed before global provisioning")))
	}
	sharedProvisioningStarted = req.Mode == "shared" && !scope.reused[UserComponentSDK]
	if req.Mode == "agent" {
		// Global provisioning is the first write to the operator's agent; a
		// reused agent still receives the Context7 restage, so the rollback
		// image is taken regardless of the component scope.
		if agentRollback, err = userBeginAgentRollback(agent); err != nil {
			return result, fmt.Errorf("agent rollback image: %w", err)
		}
	}
	var list userReviewedList
	if !scope.reused[UserComponentSDK] {
		// Only Stable takes the generated reviewed-list route (S23/M4): the
		// selected list is resolved once and written into the stage so the
		// provisioner and the supplier check below verify exactly this list;
		// its newest release is the version the generated lock pins. A Main
		// preview request stages no list and keeps the frozen modern lock's
		// stock base, exactly as before the route existed.
		if list, err = userStageSDKReviewedList(ctx, root, req); err != nil {
			return result, err
		}
		userShellDetail(ctx, 3, 5, "Installing the global runtime")
		cmd := exec.CommandContext(ctx, node, helperPath, root, prefix, agent, finalPrefix, req.Destination, req.Mode, "install")
		cmd.Dir, cmd.Env = filepath.Join(root, "project"), userEnvironment(root, prefix, agent)
		if output, err := userOwnedRun(ctx, cmd, cancel); err != nil {
			return result, fmt.Errorf("global provisioning: %w; bounded output: %s", err, output)
		}
	} else {
		// A reused SDK runs no supplier; its recorded version — or the frozen
		// lock's for a manifest predating the field (S23/M3) — resolves the
		// supplier authority below.
		userShellDetail(ctx, 3, 5, "Reusing the installed global runtime")
	}
	pkg := filepath.Join(prefix, "lib/node_modules/gentle-pi")
	// The supplier files are advisory data since #5994: the generated lock's
	// registry SRI anchors the tree, so a listed entry's digests only inform.
	// A rebuilt Stable SDK resolves npm `latest` and compares its supplier
	// digests against the staged selected list when listed, warning instead of
	// refusing. A rebuilt Main preview SDK keeps the frozen lock's stock base,
	// compared against the embedded entry like every pre-list install
	// (S23/M4). A reused SDK carries its recorded version — or the frozen
	// lock's version for a manifest predating the field (S23/M3) — and runs no
	// supplier, so an entry is required only when one exists: the selected
	// list first, then the embedded copy (S23/L1).
	version := ""
	var installerSHA, resolverSHA string
	authenticate := true
	if scope.reused[UserComponentSDK] {
		if existing != nil {
			version = existing.SDKVersion
		}
		if version == "" {
			if version, err = userFrozenLockGentlePiVersion(); err != nil {
				return result, err
			}
		}
		if installerSHA, resolverSHA, authenticate, err = userReusedSupplierPins(ctx, version); err != nil {
			return result, err
		}
	} else if userMainPreviewRequest(req) {
		if version, err = userFrozenLockGentlePiVersion(); err != nil {
			return result, err
		}
		if list, _, err = userEmbeddedReviewedList(); err != nil {
			return result, err
		}
		if installerSHA, resolverSHA, err = userStableSupplierPins(list, version); err != nil {
			return result, err
		}
	} else {
		// The channel is the contract (#5994): the generated lock resolved npm
		// `latest` and the resolved version is the install. The reviewed table
		// only advises: compare the supplier digests when the installed
		// version is listed on the staged selected list, warn otherwise.
		if version, err = userStageGentlePiVersion(root); err != nil {
			return result, err
		}
		if entry, found := list.Releases[version]; found {
			installerSHA, resolverSHA = entry.Installer, entry.Binary
		} else {
			authenticate = false
			userShellDetail(ctx, 3, 5, fmt.Sprintf("gentle-pi@%s is outside the reviewed supplier table; supplier file digests unchecked", version))
		}
	}
	if authenticate {
		for _, source := range []struct{ name, pin string }{{"scripts/gentle-ai-installer.mjs", installerSHA}, {"runtime/gentle-ai-binary.mjs", resolverSHA}} {
			// Advisory: the physical readback still refuses (transport), but a
			// digest that differs from the reviewed entry only warns.
			stamp, stampErr := userSourceFile(ctx, filepath.Join(pkg, source.name), -1, "")
			if stampErr != nil {
				return result, fmt.Errorf("authenticate native supplier %q: %w", source.name, stampErr)
			}
			if digest := stamp[len(stamp)-64:]; digest != source.pin {
				userShellDetail(ctx, 3, 5, fmt.Sprintf("Supplier advisory: gentle-pi@%s file %s differs from its reviewed entry", version, source.name))
			}
		}
	}
	if !scope.reused[UserComponentSDK] {
		userShellDetail(ctx, 3, 5, "Verifying the native supplier")
		cmd := exec.CommandContext(ctx, node, "--input-type=module", "-e", privateNativeInvoke)
		cmd.Dir, cmd.Env = pkg, userEnvironment(root, prefix, agent)
		if output, err := userOwnedRun(ctx, cmd, cancel); err != nil {
			return result, fmt.Errorf("native supplier: %w; bounded output: %s", err, output)
		}
	}
	if err = userNativeReadback(ctx, filepath.Join(pkg, ".gentle-ai")); err != nil {
		return result, fmt.Errorf("native supplier readback: %w", err)
	}
	// The reused-SDK readback below verifies settings.npmCommand against the
	// current two-element command. Migrate exactly the pre-#6528 legacy value
	// here: after the fresh selection confirmation and, for the Agent mode,
	// after its preimage and rollback image were recorded.
	restoreNpmCommand, err := userMigrateReusedSDKNpmCommand(agent, finalPrefix, req.Destination, scope)
	if restoreNpmCommand != nil && req.Mode == "shared" {
		// A Shared reused-SDK update writes the selected live agent before
		// publication; restore the recorded settings if the update fails
		// before publication commits, including a committed replacement whose
		// tail failed. A published installation keeps the migrated command.
		// Agent mode is restored by its rollback image and Separate migrates
		// only its discarded private stage.
		defer func() {
			if err == nil || *published {
				return
			}
			if restoreErr := restoreNpmCommand(); restoreErr != nil {
				err = errors.Join(err, fmt.Errorf("legacy npmCommand restore: %w", restoreErr))
			}
		}()
	}
	if err != nil {
		return result, err
	}
	if err = userPostNativeReadback(ctx, root, prefix, agent, finalPrefix, req.Destination, req.Mode, scope, existing); err != nil {
		return result, fmt.Errorf("post-native global readback: %w", err)
	}
	if req.Mode == "shared" && req.Experience != nil && !scope.reused[UserComponentContext7] {
		if err = userStageContext7Shared(ctx, req.SharedAgent, req.Experience.Context7); err != nil {
			return result, fmt.Errorf("shared Context7 staging: %w", err)
		}
	}
	if req.Mode == "agent" && req.Experience != nil && !scope.reused[UserComponentContext7] {
		if err = userStageOwnedAgentContext7(ctx, agent, req.Experience.Context7, root); err != nil {
			return result, fmt.Errorf("agent Context7: %w", err)
		}
	}
	userShellStep(ctx, 3, 5, "Runtime and pinned suppliers installed")
	userShellStepBegin(ctx, 4, 5, "Apply optional runtimes and the SDK channel")
	userShellDetail(ctx, 4, 5, "Applying the selected SDK channel")
	var mainSDK *userSnapshotArtifact
	if scope.reused[UserComponentSDK] {
		userShellDetail(ctx, 4, 5, "Retaining the installed SDK channel")
		mainSDK = existing.MainSDK
	} else if mainSDK, err = userInstallMainSDK(ctx, root, req.Destination, prefix, agent, req.Experience); err != nil {
		return result, userMainSDKFailure("Main SDK + stock provider", err)
	}
	if _, statErr := os.Lstat(req.Destination); req.Mode == "agent" && errors.Is(statErr, os.ErrNotExist) {
		// A fresh agent install sets Pi's own fd/rg aside inside the stage;
		// the agent rollback restores them on any failure before the commit.
		userShellDetail(ctx, 4, 5, "Setting Pi's own fd/rg aside inside the installation")
		if err = userSetAsideAgentTools(ctx, agent, root); err != nil {
			return result, fmt.Errorf("set aside Pi's fd/rg: %w", err)
		}
	}
	// A bind refusal here follows Shared provisioning: it stays uncertain and
	// keeps the staged recovery root instead of claiming an atomic rollback.
	userShellDetail(ctx, 4, 5, "Binding pinned tools into the agent")
	if err = userTools(ctx, root, agent, !scope.reused[UserComponentSDK]); err != nil {
		return result, privateError("source", err)
	}
	var carryWindow *userCarryWindow
	if req.Mode == "separate" {
		// A rebuilt agent must not look like a fresh installation to the
		// operator: provider logins, sessions, project state and user models
		// survive every update through the recorded installation's agent; the
		// isolated home, config and state hold the logins, links to the real
		// home, model profiles and hook state.
		if carryWindow, err = userCarryOperatorState(ctx, req.Destination, existing, !scope.reused[UserComponentSDK], root, agent, os.Stderr); err != nil {
			return result, err
		}
	}
	userShellDetail(ctx, 4, 5, "Recording supervisor provenance")
	self, err := userExecutable()
	if err != nil {
		return result, err
	}
	selfSHA, err := userCopySupervisor(ctx, self, filepath.Join(root, "supervisor"))
	if err != nil {
		return result, fmt.Errorf("supervisor provenance: %w", err)
	}
	userShellDetail(ctx, 4, 5, "Preparing the installation manifest")
	manifest := userManifest{Schema: userSchema, Destination: req.Destination, Prefix: finalPrefix, Agent: finalAgent, Mode: req.Mode, SupervisorSHA: selfSHA, NodeSHA: privateNativeNodeSHA}
	manifest.RootRisk = os.Getuid() == 0
	manifest.MainSDK = mainSDK
	// Shell installs never provision or record GGA; the bit stays false.
	manifest.GGA = false
	manifest.CodeGraph = req.Experience != nil && req.Experience.CodeGraph == "on"
	// Component pins: the stock lock governs the stable SDK; a selected Main
	// snapshot is governed by its own artifact SHA. The CodeGraph and
	// Context7 pins are the deterministic derivations of this build.
	if mainSDK == nil {
		if manifest.SDKLockSHA, err = userSDKLockSHA(); err != nil {
			return result, err
		}
		// Record the exact installed gentle-pi version: the stable update check
		// compares it against the newest listed release of the selected
		// reviewed list, which is the version the generated lock just pinned.
		// A reused-SDK stage never reads a lock, because it may not carry one:
		// it records the version the supplier check above authenticated — the
		// recorded manifest's, or the frozen lock's for a manifest predating
		// the field (S23/M3).
		if manifest.SDKVersion, err = userRecordedSDKVersion(root, scope.reused[UserComponentSDK], version); err != nil {
			return result, err
		}
	}
	if manifest.ToolsSHA, err = userToolsPinSHA(); err != nil {
		return result, err
	}
	if manifest.CodeGraph {
		if manifest.CodeGraphSHA, err = userCodeGraphPinSHA(); err != nil {
			return result, err
		}
	}
	if req.Experience != nil && req.Experience.Context7 != "" {
		if manifest.Context7SHA, err = userContext7EntrySHA(req.Experience.Context7); err != nil {
			return result, err
		}
	}
	manifest.PrefixIdentity, err = userIdentity(prefix)
	if err == nil {
		manifest.AgentIdentity, err = userSelectedAgentIdentity(req.Mode, agent)
	}
	if err != nil {
		return result, err
	}
	userShellStep(ctx, 4, 5, "Optional runtimes and SDK channel applied")
	if req.Mode == "agent" {
		if err = userCaptureAgentPostImages(agent, root); err != nil {
			return result, fmt.Errorf("agent post-image evidence: %w", err)
		}
	}
	userShellStepBegin(ctx, 5, 5, "Publish, verify and register the installation")
	userShellDetail(ctx, 5, 5, "Publishing the staged installation")
	result, err = userPublishManifest(ctx, root, prefix, agent, manifest)
	if err == nil {
		userReportCarryWindow(carryWindow, req.Destination, os.Stderr)
	}
	if err == nil {
		userShellDetail(ctx, 5, 5, "Registering the published installation")
		userShellStep(ctx, 5, 5, "Published, verified and registered")
	}
	return result, err
}

// userPublishManifest is the shared publication boundary. A renamed destination
// is retained on sync/readback failure; success requires final physical readback.
func userPublishManifest(ctx context.Context, root, prefix, agent string, manifest userManifest) (result UserInstallResult, err error) {
	backup, replaced, err := userBeginShellReplacement(manifest.Destination)
	if err != nil {
		return result, err
	}
	switched := false
	if replaced {
		manifest.Replaced = backup
		defer func() {
			if err != nil && !switched {
				err = errors.Join(err, userRestoreShellReplacement(manifest.Destination, backup))
			}
		}()
	}
	data, err := json.Marshal(manifest)
	if err != nil {
		return result, err
	}
	if err = userToolWrite(filepath.Join(root, "installation.json"), data, 0600); err != nil {
		return result, err
	}
	for _, name := range []string{"gentle-shell", "pi"} {
		binding := userManifestBinding(manifest.Destination, name, manifest)
		if err = userToolWrite(filepath.Join(root, "bin", name), []byte(binding), 0700); err != nil {
			return result, err
		}
	}
	freshPrefix, identityErr := userIdentity(prefix)
	if identityErr != nil || !userIdentityMatches(manifest.PrefixIdentity, freshPrefix) {
		return result, privateError("preimage", identityErr)
	}
	if freshAgent, identityErr := userSelectedAgentIdentity(manifest.Mode, agent); identityErr != nil || !userIdentityMatches(manifest.AgentIdentity, freshAgent) {
		return result, privateError("preimage", identityErr)
	}
	if err = privateDestination(manifest.Destination); err != nil || ctx.Err() != nil {
		return result, privateError("preimage", errors.Join(err, ctx.Err()))
	}
	if err = userRenameNoReplace(root, manifest.Destination); err != nil {
		return result, err
	}
	switched = true
	userMarkPublicationCommitted(ctx)
	if err = userDirectorySync(filepath.Dir(manifest.Destination)); err != nil {
		return result, privateError("uncertain", err)
	}
	if _, err = userReadManifest(ctx, manifest.Destination); err != nil {
		return result, privateError("uncertain", err)
	}
	registryErr := userRecordPublishedShell(manifest)
	launcherNote := ""
	if manifest.Mode == "separate" {
		report, err := PublishUserShellLauncher(manifest.Destination)
		if err != nil {
			return result, fmt.Errorf("installation published but launcher registration failed: %w", err)
		}
		launcherNote = userShellLauncherNote(report)
	}
	// Registration is bookkeeping for Manage, never installation authority:
	// a refusal is reported with the result and never retracts the install.
	launcherNote = userJoinNote(launcherNote, userRegistryNote(registryErr))
	// The publication is renamed, read back and registered; drop only the
	// ephemeral caches. Failure is reported but never retracts the install.
	if cleanupErr := userPublishEphemeralCleanup(manifest.Destination); cleanupErr != nil {
		fmt.Fprintf(os.Stderr, "Installation is published and verified, but ephemeral cleanup failed; installer caches may remain in %q: %v\n", manifest.Destination, cleanupErr)
	}
	return UserInstallResult{manifest.Destination, manifest.Prefix, manifest.Agent, "ComponentInstalled", launcherNote}, nil
}

// userPublishEphemeralCleanup drops the installer's ephemeral caches after a
// verified publication. It is a variable only so tests can observe whether
// the publish tail calls it; production always uses userInstallEphemeralCleanup.
var userPublishEphemeralCleanup = userInstallEphemeralCleanup

// userRecover restores the saved Shared preimages of ROOT after a fresh printed
// confirmation. The restore command runs as an owned installer command:
// inside the qualified unit on Linux, under userSupervise on darwin.
func userRecover(ctx context.Context, args []string, stdout io.Writer) error {
	if len(args) != 2 || !privateHierarchyPath(args[0]) {
		return errors.New("recovery: supply ROOT and inspect or printed confirmation")
	}
	root := args[0]
	identity, err := userIdentity(root)
	if err != nil {
		return err
	}
	selectionPath := filepath.Join(root, "state/selection.json")
	upgrade := filepath.Join(root, "state/upgrade/selection.json")
	if _, statErr := os.Lstat(upgrade); statErr == nil {
		selectionPath = upgrade
	} else if !os.IsNotExist(statErr) {
		return statErr
	}
	selectionInfo, err := privatePhysical(selectionPath)
	if err != nil || selectionInfo.Size() > 4096 || selectionInfo.Mode().Perm()&0022 != 0 || selectionInfo.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
		return errors.New("recovery selection is absent or malformed; preserve evidence")
	}
	data, err := os.ReadFile(selectionPath)
	var selection struct{ Mode, Prefix, Agent, FinalPrefix, FinalRoot, PrefixSHA, AgentSHA string }
	if err != nil || len(data) > 4096 || json.Unmarshal(data, &selection) != nil || selection.Mode != "shared" || !privateHierarchyPath(selection.Prefix) || !privateHierarchyPath(selection.Agent) || !privateHierarchyPath(selection.FinalRoot) || !privateHierarchyPath(selection.FinalPrefix) || selection.FinalPrefix != selection.Prefix {
		return errors.New("recovery selection is absent or malformed; preserve evidence")
	}
	for _, digest := range []string{selection.PrefixSHA, selection.AgentSHA} {
		if len(digest) != 64 || strings.Trim(digest, "0123456789abcdef") != "" {
			return errors.New("recovery preimage hashes are absent or malformed; preserve evidence")
		}
	}
	binding := map[string]string{"selectionSHA": fmt.Sprintf("%x", sha256.Sum256(data))}
	for key, selected := range map[string]string{"rootID": root, "prefixID": selection.Prefix, "agentID": selection.Agent} {
		id, err := userRecoveryID(selected)
		if err != nil {
			return err
		}
		binding[key] = id
	}
	for _, name := range []string{"prefix.preimage", "agent.preimage"} {
		stamp, err := userTreeStamp(filepath.Join(filepath.Dir(selectionPath), name))
		if err != nil {
			return err
		}
		identity += ":" + stamp
	}
	identity += ":" + binding["prefixID"] + ":" + binding["agentID"]
	token := fmt.Sprintf("%x", sha256.Sum256(append(data, []byte(identity)...)))
	if args[1] == "inspect" {
		_, err := fmt.Fprintf(stdout, "Recovery confirmation: %s\nSelected prefix: %q\nSelected agent: %q\n", token, selection.Prefix, selection.Agent)
		return err
	}
	if args[1] != token {
		return errors.New("fresh recovery confirmation differs")
	}
	node := filepath.Join(root, "runtime/node/bin/node")
	if _, err := privateNativeFile(ctx, node, 0700, privateNativeNodeSize, privateNativeNodeSHA); err != nil {
		return err
	}
	helperBytes, err := assets.ReadUserHelper()
	if err != nil {
		return err
	}
	helper := filepath.Join(root, "provision.mjs")
	if _, err := privateNativeFile(ctx, helper, 0400, int64(len(helperBytes)), fmt.Sprintf("%x", sha256.Sum256(helperBytes))); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	authority, err := json.Marshal(binding)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, node, helper, root, selection.Prefix, selection.Agent, selection.FinalPrefix, selection.FinalRoot, "shared", "restore", string(authority))
	cmd.Dir, cmd.Env = filepath.Join(root, "project"), userEnvironment(root, selection.Prefix, selection.Agent)
	_, err = userOwnedRun(ctx, cmd, cancel)
	if err != nil {
		failure := privateError("uncertain", err)
		failure.Workspace, failure.Destination = root, selection.Prefix
		return failure // The restore command may already have moved shared data.
	}
	_, err = fmt.Fprintf(stdout, "Restored selected shared preimages; preserve recovery evidence at %q\n", root)
	return err
}

const privateNativeInvoke = `import {installGentleAi} from './scripts/gentle-ai-installer.mjs'; const packageRoot=process.cwd(); await installGentleAi({packageRoot});`

// userStableSupplierPins returns the reviewed supplier file digests for the
// given gentle-pi version from the selected reviewed supplier list — the
// repository's only copy of the reviewed table.
func userStableSupplierPins(list userReviewedList, version string) (installer, resolver string, err error) {
	entry, ok := list.Releases[version]
	if !ok {
		return "", "", fmt.Errorf("reviewed supplier list has no entry for gentle-pi %s", version)
	}
	return entry.Installer, entry.Binary, nil
}

// userWriteBootstrapHelpers writes the staged provisioning helpers. They are
// needed by both the fresh Node bootstrap and a component-scoped reuse (the
// provisioner imports the platform-closure normalizer from the stage root),
// so the write is idempotent: an earlier 0400 copy from the other call site
// is removed before rewriting.
func userWriteBootstrapHelpers(root string) error {
	for _, name := range []string{"bootstrap-gentle-shell-private-node.sh", "complete-generated-lock-sri.mjs", "normalize-private-optional-platform-closure.mjs"} {
		data, err := assets.ReadPrivateHelper(name)
		if err != nil {
			return err
		}
		path := filepath.Join(root, name)
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := os.WriteFile(path, data, 0400); err != nil {
			return err
		}
	}
	return nil
}

func userBootstrap(ctx context.Context, root, workspace string) error {
	if err := os.Mkdir(filepath.Join(root, "runtime"), 0700); err != nil {
		return err
	}
	client, err := privateColdClient()
	if err != nil {
		return err
	}
	defer client.CloseIdleConnections()
	archive := filepath.Join(workspace, "node.tgz")
	if err := userBootstrapFetch(ctx, client, archive); err != nil {
		return err
	}
	if err := userWriteBootstrapHelpers(root); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", filepath.Join(root, "bootstrap-gentle-shell-private-node.sh"), "--destination", filepath.Join(root, "runtime/node"), "--node-archive", archive)
	cmd.Dir, cmd.Env = root, []string{"PATH=/usr/bin:/bin", "HOME=" + root, "TMPDIR=" + root}
	output, err := userOwnedRun(ctx, cmd, cancel)
	if err != nil {
		return fmt.Errorf("Node bootstrap: %w; bounded output: %s", err, output)
	}
	return userBootstrapPublish(ctx, output, filepath.Join(root, "runtime/node"))
}

// userBootstrapFetch retries the pinned Node download on transient failures.
// privateColdFetch creates the archive exclusively, so a retry first removes
// the partial archive its own failed attempt left; a pre-existing archive is
// never removed and still refuses the fetch.
func userBootstrapFetch(ctx context.Context, client *http.Client, archive string) error {
	_, statErr := os.Lstat(archive)
	preexisting := !errors.Is(statErr, os.ErrNotExist)
	attempts := 0
	return userDownloadRetry(ctx, func(ctx context.Context) error {
		if attempts++; attempts > 1 && !preexisting {
			if err := os.Remove(archive); err != nil && !errors.Is(err, os.ErrNotExist) {
				return privateError("acquisition", err)
			}
		}
		return privateColdFetch(ctx, client, archive, privateColdSize, privateColdSHA)
	})
}

// Selected Shared tools are never replaced. AGENT/bin must be absent or an
// owned physical 0700/0755 directory without fd or rg; links are not followed.
// The agent target admits Pi's own fd/rg for its set-aside instead
// (userAgentToolsAdmit); at bind time both find free slots here.
func userToolBinAvailable(agent string) error {
	bin := filepath.Join(agent, "bin")
	if _, err := os.Lstat(bin); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return privateError("refused", fmt.Errorf("inspect agent bin %q: %w", bin, err))
	}
	if err := privateNativeDirectory(bin); err != nil {
		return privateError("refused", fmt.Errorf("agent bin %q must be absent or an owned physical 0700/0755 directory: %w", bin, err))
	}
	var present []string
	for _, source := range userToolSources {
		if _, err := os.Lstat(filepath.Join(bin, source.name)); !errors.Is(err, os.ErrNotExist) {
			present = append(present, fmt.Sprintf("%s (%q)", source.name, filepath.Join(bin, source.name)))
		}
	}
	if len(present) != 0 {
		return privateError("refused", fmt.Errorf("agent bin %q already contains %s; Gentle Shell never replaces existing tools: move them out of that directory, then retry (Pi downloads its own copies again if they are ever missing)", bin, strings.Join(present, " and ")))
	}
	return nil
}

// Pinned archives land only in the private stage. Nothing here touches the
// selected agent, so acquisition failure precedes every Shared mutation.
func userToolsAcquire(ctx context.Context, root string) error {
	archives := filepath.Join(root, "runtime/tools")
	if err := os.Mkdir(archives, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	if err := privateNativeDirectory(archives); err != nil {
		return err
	}
	client, err := userToolsClient()
	if err != nil {
		return err
	}
	defer client.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(ctx, userDownloadCeiling)
	defer cancel()
	for _, source := range userToolSources {
		url := "https://github.com/" + source.repo + "/releases/download/" + source.tag + "/" + source.stem + ".tar.gz"
		data, err := userToolFetch(ctx, client, url, source)
		if err != nil {
			return err
		}
		if err := userToolWrite(filepath.Join(archives, source.name+".tgz"), data, 0600); err != nil {
			return err
		}
		if _, err := userToolBinary(ctx, archives, source); err != nil {
			return err
		}
	}
	return nil
}

// userToolRedirect admits at most four HTTPS redirect hops without userinfo,
// fragment or explicit port to a GitHub release-asset host under
// githubusercontent.com. The pinned SHA/size, not the host, authenticate the
// bytes.
func userToolRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > 4 || req.URL.Scheme != "https" || req.URL.User != nil || req.URL.Fragment != "" || req.URL.Port() != "" || !userDownloadGitHubAssetHost(req.URL.Hostname()) {
		return privateError("acquisition", nil)
	}
	return nil
}

// userToolsClient keeps the cold client's connect/TLS/response-header bounds
// but replaces its whole-request timeout with a body inactivity timeout; the
// caller bounds the whole acquisition with userDownloadCeiling.
func userToolsClient() (*http.Client, error) {
	client, err := privateColdClient()
	if err != nil {
		return nil, err
	}
	transport := client.Transport.(*http.Transport)
	transport.TLSClientConfig = transport.TLSClientConfig.Clone()
	transport.TLSClientConfig.ServerName = "" // Verify each actual HTTPS host.
	client.Transport = userDownloadIdle(transport, userDownloadIdleTimeout)
	client.Timeout = 0
	client.CheckRedirect = userToolRedirect
	return client, nil
}

// userToolFetch downloads one pinned tool archive, retrying only transient
// failures. A size or SHA-256 mismatch is final.
func userToolFetch(ctx context.Context, client *http.Client, url string, source userToolSource) ([]byte, error) {
	var data []byte
	err := userDownloadRetry(ctx, func(ctx context.Context) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return err
		}
		response, err := client.Do(req)
		if err != nil {
			return privateError("acquisition", err)
		}
		if err := userDownloadStatus(response.StatusCode); err != nil {
			return privateError("acquisition", errors.Join(err, response.Body.Close()))
		}
		encoding := response.Header.Values("Content-Encoding")
		if response.ContentLength != source.size || response.Uncompressed || response.TLS == nil || len(response.TLS.VerifiedChains) == 0 || len(encoding) > 1 || (len(encoding) == 1 && encoding[0] != "" && encoding[0] != "identity") {
			return privateError("acquisition", errors.Join(response.Body.Close(), errors.New("helper response refused")))
		}
		body, readErr := io.ReadAll(io.LimitReader(response.Body, source.size+1))
		err = errors.Join(readErr, response.Body.Close(), ctx.Err())
		if err != nil || int64(len(body)) != source.size || fmt.Sprintf("%x", sha256.Sum256(body)) != source.pin {
			return privateError("acquisition", err)
		}
		data = body
		return nil
	})
	return data, err
}

func userToolBinary(ctx context.Context, archives string, source userToolSource) ([]byte, error) {
	archive := filepath.Join(archives, source.name+".tgz")
	if _, err := privateNativeFile(ctx, archive, 0600, source.size, source.pin); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(archive)
	if err != nil {
		return nil, err
	}
	return userToolMember(ctx, data, source.pin, source.stem+"/"+source.name)
}

// Stock Pi prefers agent/bin before probing PATH or downloading helpers.
// Retained archive authority also verifies every ordinary launch and idempotence.
func userTools(ctx context.Context, root, agent string, install bool) error {
	archives, bin := filepath.Join(root, "runtime/tools"), filepath.Join(agent, "bin")
	if install {
		// Guarded reinspection at bind time; exclusive writes below still refuse races.
		if err := userToolBinAvailable(agent); err != nil {
			return err
		}
		if err := os.Mkdir(bin, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
	}
	for _, dir := range []string{archives, bin} {
		if err := privateNativeDirectory(dir); err != nil {
			return err
		}
	}
	for _, source := range userToolSources {
		tool, err := userToolBinary(ctx, archives, source)
		if err != nil {
			return err
		}
		path := filepath.Join(bin, source.name)
		if install {
			if err := userToolWrite(path, tool, 0700); err != nil {
				return err
			}
		}
		if _, err := privateNativeFile(ctx, path, 0700, int64(len(tool)), fmt.Sprintf("%x", sha256.Sum256(tool))); err != nil {
			return err
		}
	}
	return nil
}

func userProvisionAssets(ctx context.Context, root string, stage bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := privateDirectory(root); err != nil {
		return err
	}
	for _, name := range []string{"user-locks", "user-locks/modern", "user-locks/prior"} {
		directory := filepath.Join(root, name)
		if stage {
			if err := os.Mkdir(directory, 0700); err != nil {
				return err
			}
		}
		if _, err := privateDirectory(directory); err != nil {
			return err
		}
	}
	files, err := assets.ReadUserAssets()
	if err != nil {
		return err
	}
	for name, data := range files {
		filename := filepath.Join(root, name)
		if stage {
			if err := userToolWrite(filename, data, 0400); err != nil {
				return err
			}
		}
		if _, err := privateNativeFile(ctx, filename, 0400, int64(len(data)), fmt.Sprintf("%x", sha256.Sum256(data))); err != nil {
			return err
		}
	}
	return nil
}

// userPostNativeReadback verifies the staged global tree after the native
// supplier step. A reused Main preview SDK carries an agent that already
// selects runtime/main-sdk, so it verifies that selection exactly as a fresh
// Main composition does; the stock verify would refuse it with "selected
// settings bindings changed". Every other stage verifies the stock package.
func userPostNativeReadback(ctx context.Context, root, prefix, agent, finalPrefix, finalRoot, mode string, scope userInstallScope, existing *userManifest) error {
	if scope.reused[UserComponentSDK] && existing != nil && existing.MainSDK != nil {
		return userMainSDKAction(ctx, root, finalRoot, prefix, agent, *existing.MainSDK, userMainSDKSelectedAction)
	}
	return userVerifyGlobal(ctx, root, prefix, agent, finalPrefix, finalRoot, mode)
}

func userVerifyGlobal(ctx context.Context, root, prefix, agent, finalPrefix, finalRoot, mode string) error {
	return userVerifyGlobalAction(ctx, root, prefix, agent, finalPrefix, finalRoot, mode, "verify")
}

func userVerifyGlobalAction(ctx context.Context, root, prefix, agent, finalPrefix, finalRoot, mode, action string) error {
	if err := userProvisionAssets(ctx, root, false); err != nil {
		return err
	}
	helper := filepath.Join(root, "provision.mjs")
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(root, "runtime/node/bin/node"), helper, root, prefix, agent, finalPrefix, finalRoot, mode, action)
	cmd.Dir, cmd.Env = filepath.Join(root, "project"), userEnvironment(root, prefix, agent)
	output, err := userOwnedRun(ctx, cmd, cancel)
	if err != nil {
		return fmt.Errorf("%w; bounded output: %s", err, output)
	}
	return nil
}

func userNativeReadback(ctx context.Context, root string) error {
	if _, err := privateDirectory(root); err != nil {
		return err
	}
	entries, err := privateNativeEntries(root)
	if err != nil || len(entries) != 1 || !strings.HasPrefix(entries[0].Name(), "v") {
		return privateError("readback", err)
	}
	// The stock installer names the bundle after its own pinned Gentle AI
	// release; the version is derived from the layout and cross-checked against
	// the manifest instead of a frozen literal.
	version := strings.TrimPrefix(entries[0].Name(), "v")
	if !userNativeSemver(version) {
		return privateError("readback", nil)
	}
	bundle := filepath.Join(root, entries[0].Name())
	if _, err := privateDirectory(bundle); err != nil {
		return err
	}
	members, err := privateNativeEntries(bundle)
	if err != nil || len(members) != 2 {
		return privateError("readback", err)
	}
	var manifest struct {
		Version      string `json:"version"`
		Asset        string `json:"asset"`
		AssetSha256  string `json:"assetSha256"`
		Method       string `json:"method"`
		BinarySha256 string `json:"binarySha256"`
	}
	integrity := filepath.Join(bundle, "integrity.json")
	if _, err := privateNativeFile(ctx, integrity, 0600, -1, ""); err != nil {
		return err
	}
	data, err := os.ReadFile(integrity)
	if err != nil || len(data) > 4096 || !strings.HasSuffix(string(data), "}\n") || strings.Contains(strings.TrimSuffix(string(data), "\n"), "\n") || json.Unmarshal(data, &manifest) != nil {
		return privateError("readback", err)
	}
	digest := func(value string) bool {
		decoded, err := hex.DecodeString(value)
		return err == nil && len(decoded) == sha256.Size
	}
	if manifest.Version != version || !digest(manifest.BinarySha256) {
		return privateError("readback", nil)
	}
	canonical := func(shape any) bool {
		var buffer bytes.Buffer
		encoder := json.NewEncoder(&buffer)
		encoder.SetEscapeHTML(false)
		return encoder.Encode(shape) == nil && bytes.Equal(data, buffer.Bytes())
	}
	if manifest.Method == "" {
		// Stock signed-release shape: the pinned archive and its extracted
		// binary, in the installer's exact canonical byte form.
		release := map[string]string{"linux": "linux_amd64", "darwin": "darwin_arm64"}[runtime.GOOS]
		canonicalSigned := struct {
			Version      string `json:"version"`
			Asset        string `json:"asset"`
			AssetSha256  string `json:"assetSha256"`
			BinarySha256 string `json:"binarySha256"`
		}{manifest.Version, manifest.Asset, manifest.AssetSha256, manifest.BinarySha256}
		if manifest.Asset != "gentle-ai_"+version+"_"+release+".tar.gz" || !digest(manifest.AssetSha256) || !canonical(canonicalSigned) {
			return privateError("readback", nil)
		}
	} else {
		// The stock Windows Go SumDB source-build shape is also admitted, again
		// only in its exact canonical byte form; any other method or field set
		// is a foreign manifest.
		var canonicalSource struct {
			Version        string          `json:"version"`
			Method         string          `json:"method"`
			Package        string          `json:"package"`
			Module         string          `json:"module"`
			Tag            string          `json:"tag"`
			Architecture   string          `json:"architecture"`
			BinarySha256   string          `json:"binarySha256"`
			ModuleChecksum string          `json:"moduleChecksum"`
			GoVersion      string          `json:"goVersion"`
			Goos           string          `json:"goos"`
			Goarch         string          `json:"goarch"`
			BuildMode      string          `json:"buildMode"`
			Compiler       string          `json:"compiler"`
			CgoEnabled     json.RawMessage `json:"cgoEnabled"`
		}
		if manifest.Method != "go-sumdb-source-build" || json.Unmarshal(data, &canonicalSource) != nil || !canonical(canonicalSource) {
			return privateError("readback", nil)
		}
	}
	if _, err := privateNativeFile(ctx, filepath.Join(bundle, "gentle-ai"), 0700, -1, manifest.BinarySha256); err != nil {
		return err
	}
	return nil
}

// userNativeSemver admits only canonical stock release versions: three
// dot-separated unsigned integer components with an optional prerelease,
// rejecting leading zeros, build metadata and every other spelling.
func userNativeSemver(version string) bool {
	const component = "(0|[1-9][0-9]*)"
	pattern := "^" + component + "\\." + component + "\\." + component + "(?:-[0-9A-Za-z-]+(?:\\.[0-9A-Za-z-]+)*)?$"
	matched, err := regexp.MatchString(pattern, version)
	return err == nil && matched
}

// userRecordedChecks names the recorded-installation verifications that apply
// to an update. A component in scope is replaced from the running build, so
// verifying its recorded bytes would refuse the update that replaces them. The
// supervisor is never reused either, so only the strict read verifies it.
type userRecordedChecks struct {
	node      bool
	sdk       bool
	codegraph bool
}

func userRecordedChecksFor(reuse *userInstallScope) userRecordedChecks {
	if reuse == nil {
		return userRecordedChecks{node: true, sdk: true, codegraph: true}
	}
	return userRecordedChecks{
		node:      reuse.reused[UserComponentNode],
		sdk:       reuse.reused[UserComponentSDK],
		codegraph: reuse.reused[UserComponentCodeGraph],
	}
}

func userReadManifest(ctx context.Context, root string) (userManifest, error) {
	return userReadRecordedManifest(ctx, root, nil)
}

// userReadReusableManifest validates the recorded installation a component-
// scoped update is about to reuse. It proves exactly what the update keeps: the
// manifest identity, the bin bindings, the custody of the installer-owned
// inventory, and the pins of the components outside scope. The recorded
// provisioner is never executed and a component in scope is never pinned,
// because the stage rebuilds both from the running build.
func userReadReusableManifest(ctx context.Context, root string, scope userInstallScope) (userManifest, error) {
	return userReadRecordedManifest(ctx, root, &scope)
}

func userReadRecordedManifest(ctx context.Context, root string, reuse *userInstallScope) (userManifest, error) {
	var manifest userManifest
	checks := userRecordedChecksFor(reuse)
	if _, err := privateDirectory(filepath.Dir(root)); err != nil {
		return manifest, err
	}
	if _, err := privateDirectory(root); err != nil {
		return manifest, err
	}
	path := filepath.Join(root, "installation.json")
	if _, err := privateNativeFile(ctx, path, 0600, -1, ""); err != nil {
		return manifest, err
	}
	data, err := os.ReadFile(path)
	if err != nil || len(data) > 4096 || json.Unmarshal(data, &manifest) != nil || manifest.Schema != userSchema || manifest.Destination != root || (manifest.Mode != "separate" && manifest.Mode != "shared" && manifest.Mode != "agent") {
		return manifest, privateError("refused", err)
	}
	if manifest.PNPM != nil {
		return userReadPNPMManifest(ctx, root, manifest)
	}
	if manifest.CodeGraph {
		if manifest.Mode != "separate" && manifest.Mode != "shared" && manifest.Mode != "agent" {
			return manifest, privateError("refused", errors.New("CodeGraph requires a Separate, Shared or agent manifest"))
		}
		if checks.codegraph {
			if err := userCodeGraphReadback(ctx, root); err != nil {
				return manifest, fmt.Errorf("CodeGraph retained integrity: %w", err)
			}
		}
	}
	for _, name := range []string{"gentle-shell", "pi"} {
		binding := userManifestBinding(root, name, manifest)
		if _, err := privateNativeFile(ctx, filepath.Join(root, "bin", name), 0700, int64(len(binding)), fmt.Sprintf("%x", sha256.Sum256([]byte(binding)))); err != nil {
			return manifest, err
		}
	}
	if actual, err := userIdentity(manifest.Prefix); err != nil || !userIdentityMatches(manifest.PrefixIdentity, actual) {
		return manifest, privateError("preimage", err)
	}
	if actual, err := userSelectedAgentIdentity(manifest.Mode, manifest.Agent); err != nil || !userIdentityMatches(manifest.AgentIdentity, actual) {
		return manifest, privateError("preimage", err)
	}
	if reuse == nil {
		if err := userRecordedPin(ctx, root, "supervisor", manifest.SupervisorSHA); err != nil {
			return manifest, err
		}
	}
	if checks.node {
		if err := userRecordedPin(ctx, root, "runtime/node/bin/node", privateNativeNodeSHA); err != nil {
			return manifest, err
		}
	}
	if checks.sdk {
		if err := userTools(ctx, root, manifest.Agent, false); err != nil {
			return manifest, privateError("source", err)
		}
	}
	if reuse == nil {
		if manifest.MainSDK != nil {
			if err := userVerifyInstalledGlobal(ctx, root, manifest); err != nil {
				return manifest, err
			}
		}
	} else if manifest.MainSDK != nil {
		if err := userVerifyReusableMain(ctx, root, manifest, checks); err != nil {
			return manifest, err
		}
	}
	return manifest, nil
}

func userRecordedPin(ctx context.Context, root, relative, pin string) error {
	if len(pin) != 64 {
		return privateError("source", nil)
	}
	// The pinned supervisor and node binaries are large; the stamp cache keeps
	// the full privateNativeFile hash for starts where ctime proves the bytes
	// unchanged (user_launch_pin_cache_unix.go).
	_, err := userPinnedFileCached(ctx, root, relative, 0700, pin)
	return err
}

// userVerifyReusableMain proves a recorded Main tree can be reused without
// executing the provisioner it recorded: the stage writes that helper from the
// running build before it runs anything. A reused SDK is still compared against
// the snapshot its manifest recorded.
func userVerifyReusableMain(ctx context.Context, root string, manifest userManifest, checks userRecordedChecks) error {
	if err := userMainBindingShape(root, manifest); err != nil {
		return err
	}
	if checks.sdk {
		return userCompareMainSource(ctx, root, *manifest.MainSDK)
	}
	return nil
}

// userRecordedAgent names the agent a rebuilt separate installation carries
// operator state from. Its destination fixes the agent, so a recorded tree that
// refused strict verification still contributes its operator state instead of
// rebuilding the agent as if this were a fresh installation.
func userRecordedAgent(destination string, recorded *userManifest) (string, bool) {
	agent := filepath.Join(destination, "agent")
	if recorded != nil {
		agent = recorded.Agent
	}
	if _, err := os.Lstat(agent); err != nil {
		return "", false
	}
	return agent, true
}

func userLaunchCommand(ctx context.Context, root string, manifest userManifest, cli string, args []string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, filepath.Join(root, "runtime/node/bin/node"), append([]string{cli}, args...)...)
	// Read-only stock Git probes must not refresh the caller's index. Explicit
	// Git writes still take their mandatory locks.
	// The launched program is Gentle Shell: gentle-pi publishes its desktop feed only when
	// the program identity says so (Gentleman-Programming/gentle-shell#3419). The service env
	// below is replaced here, so the entry belongs to this list. Stock `pi` and
	// `gentle-shell` share this launch (one binding, hash-verified on reread), so both carry
	// the identity by design; the PNPM launcher splits roles instead. The caller's
	// interactive-host marker is replaced away with it, so it rides here too (#6472).
	cmd.Env = append(append(userEnvironment(root, manifest.Prefix, manifest.Agent), "GIT_OPTIONAL_LOCKS=0"), userProgramIdentityEnv()...)
	cmd.Env = append(cmd.Env, userInteractiveHostEnvironment()...)
	// Shared memory: only the outer entry's Engram decision, never caller env;
	// a Separate launch without one runs with memory disabled.
	cmd.Env = append(cmd.Env, userEngramSeparateLaunch(manifest.Mode, userEngramContextEnv(ctx))...)
	// GGA is retired from the shell installer: no runtime PATH is extended.
	userCodeGraphLaunchEnv(root, manifest, cmd)
	return cmd // Empty Dir inherits the caller's project, not the installer stage.
}

// userRootRiskBanner warns on every launch of an installation running as
// root: the delegated sandbox guarantees are disabled for that identity.
func userRootRiskBanner(stderr io.Writer) {
	userRootRiskBannerUID(stderr, os.Getuid())
}

func userRootRiskBannerUID(stderr io.Writer, uid int) {
	if uid != 0 || stderr == nil {
		return
	}
	_, _ = fmt.Fprintln(stderr, "WARNING: running as root; the private installation sandbox (capability drop, NoNewPrivileges, delegated unit limits) is disabled for this root-risk installation")
}

// userLaunchSealRead reads a small installer-owned JSON file for the launch
// drift probe. The probe only decides which refusal to emit, so it uses a
// relaxed custody check — regular file, caller-owned, bounded size — without
// darwin's extended-metadata custody (BSD flags, ACL, quarantine). A probe
// misread can only skip the self-update guidance and defer to the strict
// verify, which keeps the full custody and remains the authority. This keeps
// the inconclusive-fallback behavior identical on Linux and darwin.
func userLaunchSealRead(ctx context.Context, path string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	before, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, fmt.Errorf("seal %q is not a regular file", path)
	}
	stat, ok := before.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != uint32(os.Getuid()) {
		return nil, fmt.Errorf("seal %q is not owned by the caller", path)
	}
	if before.Size() > 1<<20 {
		return nil, fmt.Errorf("seal %q exceeds the read bound", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	after, err := os.Lstat(path)
	if err != nil || !os.SameFile(before, after) || after.Size() != before.Size() || int64(len(data)) != before.Size() {
		return nil, errors.New("seal changed during read")
	}
	return data, nil
}

// userLaunchInstalledPiVersion returns the installed pi-coding-agent version
// recorded by its own package.json, or ok=false when the read is inconclusive.
func userLaunchInstalledPiVersion(ctx context.Context, prefix string) (version string, ok bool) {
	data, err := userLaunchSealRead(ctx, filepath.Join(prefix, "lib/node_modules/@earendil-works/pi-coding-agent/package.json"))
	if err != nil {
		return "", false
	}
	var metadata struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	}
	if json.Unmarshal(data, &metadata) != nil || metadata.Name != "@earendil-works/pi-coding-agent" || metadata.Version == "" {
		return "", false
	}
	return metadata.Version, true
}

// userLaunchRecordedPiVersion returns the pi-coding-agent version sealed in the
// installation's global graph, or ok=false when the seal is absent or malformed.
func userLaunchRecordedPiVersion(ctx context.Context, root string) (version string, ok bool) {
	data, err := userLaunchSealRead(ctx, filepath.Join(root, "state/global-graph.json"))
	if err != nil {
		return "", false
	}
	var observed []struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	}
	if json.Unmarshal(data, &observed) != nil {
		return "", false
	}
	for _, entry := range observed {
		if entry.Name == "@earendil-works/pi-coding-agent" && entry.Version != "" {
			return entry.Version, true
		}
	}
	return "", false
}

// userLaunchGlobalDrift reports the installed and recorded pi-coding-agent
// versions and whether the installed version is strictly newer — the residue
// of a genuine Pi self-update. The installer's intentional prior-cohort
// transition moves to an OLDER version and is never reported as drift: it
// falls through to the strict verify, which already compares the prior cohort
// against state/prior-global-graph.json. Malformed or inconclusive reads also
// defer to verify (fail-closed).
func userLaunchGlobalDrift(ctx context.Context, root, prefix string) (installed, recorded string, drifted bool) {
	installed, ok := userLaunchInstalledPiVersion(ctx, prefix)
	if !ok {
		return "", "", false
	}
	recorded, ok = userLaunchRecordedPiVersion(ctx, root)
	if !ok {
		return "", "", false
	}
	if !userReviewedListSemver(installed) || !userReviewedListSemver(recorded) {
		return installed, recorded, false
	}
	return installed, recorded, userReviewedListVersionLess(recorded, installed)
}

// userLaunchSelfUpdateError describes the detected self-update and points to
// the in-place TUI reconfigure that re-acquires and re-seals the graph. It
// never advises deleting the target or installing into a different one.
func userLaunchSelfUpdateError(root, installed, recorded string) error {
	return fmt.Errorf("Gentle Shell refused launch: Pi was self-updated in place (installed @earendil-works/pi-coding-agent %s, recorded graph seal %s), so the authenticated global graph no longer matches.\nRepair in place: run `gentle-ai shell install` (no flags) and choose to reconfigure this existing installation at %q, which re-acquires and re-seals the graph with the new Pi version. Do not delete the target or install into a different one.", installed, recorded, root)
}

// userLaunchVerify lets tests substitute the stock verifier; production runs
// userVerifyInstalledGlobal.
var userLaunchVerify = userVerifyInstalledGlobal

// userLaunchPrepare runs the pre-exec verification for a stock launch. A Pi
// self-update is refused with actionable in-place repair guidance instead of
// being silently re-provisioned (issue #5812); non-drift verification keeps its
// existing repair error. Main SDK installs verify through userReadManifest and
// never reach this path.
func userLaunchPrepare(ctx context.Context, root string, manifest userManifest) error {
	if installed, recorded, drifted := userLaunchGlobalDrift(ctx, root, manifest.Prefix); drifted {
		return userLaunchSelfUpdateError(root, installed, recorded)
	}
	if err := userLaunchVerify(ctx, root, manifest); err != nil {
		return userGraphRepairError(root, manifest.Mode, err)
	}
	return nil
}

func userLaunch(ctx context.Context, root string, args []string, stdin io.Reader, stdout, stderr io.Writer) (err error) {
	userRootRiskBanner(stderr)
	release, err := userSessionLock(root, false)
	if err != nil {
		return err
	}
	defer userReleaseOperationLock(release, &err)
	ctx = userEngramLaunchScope(ctx, root, args)
	manifest, err := userReadManifest(ctx, root)
	if err != nil {
		return err
	}
	cli := filepath.Join(manifest.Prefix, "lib/node_modules/@earendil-works/pi-coding-agent/dist/bundle/cli.js")
	if _, err := userSourceFile(ctx, cli, -1, ""); err != nil {
		return userGraphRepairError(root, manifest.Mode, err)
	}
	// userReadManifest already proved the Main SDK graph for this exact launch
	// (its reuse==nil path runs userVerifyInstalledGlobal for MainSDK) and only
	// stat/read operations ran since; re-running the provisioner here doubled
	// every launch's verification cost while leaving the unverified window at
	// least as wide as the one it closed. Stock-only installs keep their single
	// pre-exec verification, which only this call performs. A Pi self-update
	// that rewrote the authenticated prefix is refused here with in-place repair
	// guidance (issue #5812), never repaired inside verify.
	if manifest.MainSDK == nil {
		if err := userLaunchPrepare(ctx, root, manifest); err != nil {
			return err
		}
	}
	// S23/M1: a tree without a staged reviewed list keeps its supplier files
	// authenticated against the embedded entry on every launch.
	if err := userVerifyRecordedSuppliers(ctx, root, manifest); err != nil {
		return err
	}
	if err := userNativeReadback(ctx, filepath.Join(manifest.Prefix, "lib/node_modules/gentle-pi/.gentle-ai")); err != nil {
		return err
	}
	cmd := userLaunchCommand(ctx, root, manifest, cli, args)
	limited, err := userLaunchLimits(cmd)
	if err != nil {
		return err
	}
	settled := false
	defer func() {
		if !settled {
			_ = limited(nil) // Start failed: release the limits attestation.
		}
	}()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, stderr
	return userLaunchGroup(cmd, stdin, func(err error) error {
		settled = true
		if manifest.CodeGraph {
			if readbackErr := userCodeGraphReadback(context.Background(), root); readbackErr != nil {
				failure := privateError("uncertain", errors.Join(err, readbackErr))
				failure.Workspace, failure.Destination = root, root
				return failure
			}
		}
		if readbackErr := userVerifyInstalledGlobal(context.Background(), root, manifest); readbackErr != nil {
			failure := privateError("uncertain", errors.Join(err, readbackErr))
			failure.Workspace, failure.Destination = root, manifest.Prefix
			return failure
		}
		if supplierErr := userVerifyRecordedSuppliers(context.Background(), root, manifest); supplierErr != nil {
			failure := privateError("uncertain", errors.Join(err, supplierErr))
			failure.Workspace, failure.Destination = root, manifest.Prefix
			return failure
		}
		return err
	})
}
