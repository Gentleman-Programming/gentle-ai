//go:build windows

package shellinstaller

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

func userWindowsVerifyArchive(ctx context.Context, root string, artifact userWindowsArtifact, destination, member string) error {
	data, err := userWindowsRead(filepath.Join(root, "runtime/archives", artifact.Archive), artifact.Bound)
	if err != nil {
		return err
	}
	selected, err := userWindowsZIP(ctx, data, artifact, "", artifact.Prefix+"/"+member)
	if err != nil {
		return err
	}
	if artifact.Archive == "fd.zip" || artifact.Archive == "rg.zip" {
		actual, err := userWindowsRead(filepath.Join(destination, member), 32<<20)
		if err != nil || !bytes.Equal(actual, selected) {
			return errors.Join(err, errors.New("Windows stock helper differs from retained supplier"))
		}
		return nil
	}
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return err
	}
	for _, file := range reader.File {
		if file.FileInfo().IsDir() {
			continue
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		stream, err := file.Open()
		if err != nil {
			return err
		}
		original, readErr := io.ReadAll(io.LimitReader(stream, int64(file.UncompressedSize64)+1))
		closeErr := stream.Close()
		relative := strings.TrimPrefix(file.Name, artifact.Prefix+"/")
		actual, actualErr := userWindowsRead(filepath.Join(destination, filepath.FromSlash(relative)), int64(file.UncompressedSize64))
		if cause := errors.Join(readErr, closeErr, actualErr); cause != nil || !bytes.Equal(original, actual) {
			return errors.Join(cause, errors.New("Windows private toolchain differs from retained supplier"))
		}
	}
	return nil
}

// userWindowsVerify is the complete integrity verification. It stays on
// install, idempotent install and explicit check: it walks the whole owned
// inventory, compares every installed artefact with the retained archives and
// runs provision verify. Launch must stay fast and therefore uses the
// narrower userWindowsVerifyLaunch trust boundary instead.
func userWindowsVerify(ctx context.Context, root string, stdout, stderr io.Writer) error {
	manifest, err := userWindowsManifestRead(root)
	if err != nil {
		return err
	}
	image, err := userWindowsRead(filepath.Join(root, "supervisor.exe"), 256<<20)
	if err != nil || userWindowsSHA(image) != manifest.SupervisorSHA {
		return errors.Join(err, errors.New("owned Windows supervisor differs"))
	}
	prefix, err := userWindowsIdentity(filepath.Join(root, "prefix"), true)
	if err != nil || prefix != manifest.PrefixIdentity {
		return errors.Join(err, errors.New("owned Windows prefix identity differs"))
	}
	agent, err := userWindowsIdentity(filepath.Join(root, "agent"), true)
	if err != nil || agent != manifest.AgentIdentity {
		return errors.Join(err, errors.New("owned Windows agent identity differs"))
	}
	if err := userWindowsInventory(root, userWindowsInventoryLaunch); err != nil {
		return err
	}
	for _, product := range []string{"pi", "gentle-shell"} {
		binding, err := userWindowsRead(filepath.Join(root, "bin", product+".cmd"), 8192)
		if err != nil || !bytes.Equal(binding, userWindowsBinding(root, product)) {
			return errors.Join(err, errors.New("owned Windows command binding differs"))
		}
	}
	// The pinned Go artifact is intentionally absent when the installation
	// reused a system Go toolchain. The decision is made once, before any
	// archive is read: only a valid canonical in-target marker accepts the
	// absence, and a present but invalid marker is refused outright. Every
	// other artifact keeps its exact retained-archive comparison.
	goZipRequired, err := userWindowsVerifyGoZipRequired(root)
	if err != nil {
		return err
	}
	for i, artifact := range userWindowsArtifacts {
		destination, member := filepath.Join(root, "agent/bin"), strings.TrimSuffix(artifact.Archive, ".zip")+".exe"
		if i < 2 {
			directory := "node"
			if i == 1 {
				directory = "go"
			}
			destination = filepath.Join(root, "runtime", directory)
			member = "node.exe"
			if i == 1 {
				member = "bin/go.exe"
			}
		}
		if i == 1 && !goZipRequired {
			continue
		}
		if err := userWindowsVerifyArchive(ctx, root, artifact, destination, member); err != nil {
			return err
		}
	}
	if manifest.MainCommit != "" {
		artifact, err := userWindowsMainRead(root, manifest)
		if err != nil {
			return err
		}
		data, err := userWindowsRead(filepath.Join(root, "runtime/archives/main.zip"), artifact.Bound)
		if err != nil {
			return err
		}
		if err := userWindowsCompareMain(ctx, data, artifact, filepath.Join(root, "prefix/node_modules/gentle-pi")); err != nil {
			return err
		}
	}
	return userWindowsProvision(ctx, root, "verify", stdout, stderr)
}

// Launch trust boundary: launches run every second, so verification is
// restricted to the objects the launch itself executes and their owned
// identity — manifest/selection/lock custody, the supervisor image hash,
// prefix/agent identity, the bin/*.cmd command bindings, and the presence and
// ownership of the Node executable plus the owned shell package/CLI entry
// points. It deliberately does not read or decompress runtime/archives, does
// not walk the full installed inventory, and does not run provision verify;
// that full archive, per-file and npm-package integrity remains enforced by
// userWindowsVerify on install, idempotent install and explicit check.
func userWindowsVerifyLaunch(ctx context.Context, root string) error {
	manifest, err := userWindowsManifestRead(root)
	if err != nil {
		return err
	}
	image, err := userWindowsRead(filepath.Join(root, "supervisor.exe"), 256<<20)
	if err != nil || userWindowsSHA(image) != manifest.SupervisorSHA {
		return errors.Join(err, errors.New("owned Windows supervisor differs"))
	}
	prefix, err := userWindowsIdentity(filepath.Join(root, "prefix"), true)
	if err != nil || prefix != manifest.PrefixIdentity {
		return errors.Join(err, errors.New("owned Windows prefix identity differs"))
	}
	agent, err := userWindowsIdentity(filepath.Join(root, "agent"), true)
	if err != nil || agent != manifest.AgentIdentity {
		return errors.Join(err, errors.New("owned Windows agent identity differs"))
	}
	for _, product := range []string{"pi", "gentle-shell"} {
		binding, err := userWindowsRead(filepath.Join(root, "bin", product+".cmd"), 8192)
		if err != nil || !bytes.Equal(binding, userWindowsBinding(root, product)) {
			return errors.Join(err, errors.New("owned Windows command binding differs"))
		}
	}
	if _, err := userWindowsIdentity(filepath.Join(root, "runtime/node/node.exe"), true); err != nil {
		return errors.Join(err, errors.New("owned Windows Node executable differs"))
	}
	for _, product := range []string{"pi", "gentle-shell"} {
		if _, err := userWindowsIdentity(userWindowsLaunchCLI(root, product), true); err != nil {
			return errors.Join(err, fmt.Errorf("owned Windows %s launch entry differs", product))
		}
	}
	return ctx.Err()
}

// userWindowsLaunchVerify is the exact seam the launch case verifies through.
// It is a variable only so tests can observe which verifier launch selects;
// production behaviour is the fast userWindowsVerifyLaunch boundary above.
var userWindowsLaunchVerify = userWindowsVerifyLaunch

// userWindowsLaunch verifies the launch trust boundary and then runs the
// owned product inside the bounded owned Job Object.
func userWindowsLaunch(ctx context.Context, root, product string, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	// The boundary reads only a few owned files; it cannot take the 900s the
	// complete verification may legitimately need.
	verification, cancel := context.WithTimeout(ctx, 120*time.Second)
	cause := userWindowsLaunchVerify(verification, root)
	cancel()
	if cause != nil {
		return cause
	}
	env, err := userWindowsLaunchEnvironment(root)
	if err != nil {
		return err
	}
	cli := userWindowsLaunchCLI(root, product)
	forward := []string{cli}
	if product == "gentle-shell" {
		forward = append(forward, "--isolated", "--") // Caller flags cannot redirect the Shell home/package.
	}
	command := exec.CommandContext(ctx, filepath.Join(root, "runtime/node/node.exe"), append(forward, args...)...)
	command.Env, command.Stdin, command.Stdout, command.Stderr, command.WaitDelay = env, stdin, stdout, stderr, 2*time.Second
	return command.Run() // Inherits the caller CWD and the bounded owned Job Object.
}

func userWindowsConsoleSave() func() error {
	type console struct {
		handle windows.Handle
		mode   uint32
	}
	var saved []console
	for _, file := range []*os.File{os.Stdin, os.Stdout, os.Stderr} {
		handle := windows.Handle(file.Fd())
		var mode uint32
		if windows.GetConsoleMode(handle, &mode) == nil {
			saved = append(saved, console{handle, mode})
		}
	}
	return func() error {
		var cause error
		for _, item := range saved {
			cause = errors.Join(cause, windows.SetConsoleMode(item.handle, item.mode))
		}
		return cause
	}
}

// userWindowsNpmNetworkTimeout mirrors NPM_NETWORK_TIMEOUT in
// scripts/provision-gentle-shell-windows.mjs and
// scripts/provision-gentle-shell-private-global.mjs (1200000 ms): the budget
// one network-bound npm run inside provision may take. The .mjs files stay
// the source of truth; the deadline guard test parses them to keep this
// mirror honest.
const userWindowsNpmNetworkTimeout = 20 * time.Minute

// userWindowsProvisionBound is the external budget a single provision
// invocation (install, main-channel overlay or verify) may consume.
const userWindowsProvisionBound = userWindowsNpmNetworkTimeout

// userWindowsInstallBound budgets the whole install entry: provision runs the
// network-bound npm composition three times (install, main-channel overlay
// and the post-publish verify), plus headroom for archive extraction,
// inventory walks and publication. The former 900s bound expired after the
// publish step in the field (issue #5714), reporting a healthy installation
// as unqualified.
const userWindowsInstallBound = 3*userWindowsProvisionBound + 10*time.Minute

func userWindowsEntryContext(ctx context.Context, action string) (context.Context, context.CancelFunc) {
	if action == "launch" {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, userWindowsInstallBound)
}

func userWindowsLaunchCLI(root, product string) string {
	if product == "gentle-shell" {
		return filepath.Join(root, "prefix/node_modules/gentle-pi/bin/gentle-shell.mjs")
	}
	return filepath.Join(root, "prefix/node_modules/@earendil-works/pi-coding-agent/dist/bundle/cli.js")
}

func RunUserEntry(ctx context.Context, self string, args []string, stdin io.Reader, stdout, stderr io.Writer) (err error) {
	if ctx == nil || ctx.Err() != nil || len(args) == 0 {
		return errors.New("missing or canceled Windows shell entry")
	}
	if err := UserKernelCheck(); err != nil {
		return err
	}
	if !strings.HasPrefix(args[0], "internal-") {
		ctx, cancel := userWindowsEntryContext(ctx, args[0])
		defer cancel()
		// The session budget (gentle-ai shell limits) is the caller's setting;
		// the worker environment has no HOME, so it is read here and rides in
		// GENTLE_SHELL_UNIT_LIMITS for the worker's exact job check.
		home, homeErr := os.UserHomeDir()
		if homeErr != nil {
			return homeErr
		}
		budget, budgetErr := LoadUserUnitLimits(home)
		if budgetErr != nil {
			return budgetErr
		}
		env, envErr := userWindowsEnvironment("")
		if envErr != nil {
			return envErr
		}
		env = append(env, budget.environment())
		cwd, cwdErr := os.Getwd()
		if cwdErr != nil {
			return cwdErr
		}
		restore := userWindowsConsoleSave()
		defer func() {
			err = errors.Join(err, restore())
			after, cause := os.Getwd()
			if cause != nil || after != cwd {
				err = errors.Join(err, cause, errors.New("Windows caller CWD differs after owned entry"))
			}
		}()
		forward := append([]string{"shell", "internal-" + args[0]}, args[1:]...)
		command := exec.CommandContext(ctx, self, forward...)
		command.Env, command.Stdin, command.Stdout, command.Stderr = env, stdin, stdout, stderr
		if args[0] == "install" {
			// The single caller context item for system-Go reuse: the absolute
			// go.exe resolved on the original process PATH. The bounded worker
			// revalidates the candidate completely before any trust decision;
			// no caller PATH, credentials or configuration are forwarded.
			if candidate := userWindowsSystemGoCandidate(); candidate != "" {
				command.Env = append(command.Env, userWindowsSystemGoCandidateEnv+"="+candidate)
			}
			// Install only: a launch follows the installed home's own setting.
			profile, profileErr := userWindowsProfileFolder()
			if profileErr != nil {
				return profileErr
			}
			command.Env = append(command.Env, userTelemetryOptOutEnvironment(profile)...)
		}
		if args[0] == "launch" {
			// The single caller context item for Git: the absolute git.exe
			// resolved on the original process PATH, revalidated by the worker
			// on every launch before only its directory joins the owned PATH.
			if candidate := userWindowsSystemGitCandidate(); candidate != "" {
				command.Env = append(command.Env, userWindowsSystemGitCandidateEnv+"="+candidate)
			}
			// Shared memory is decided here, outside the owned Job Object
			// the worker enters: a server started inside it dies with it.
			command.Env = append(command.Env, userEngramWindowsWorkerEnv(ctx, args)...)
		}
		grace := 2 * time.Second
		if args[0] == "install" {
			grace = 120 * time.Second // Quiesce owned descendants and remove the owned stage.
		}
		closeChannel, channelErr := userWindowsCooperative(command, grace)
		if channelErr != nil {
			return channelErr
		}
		release, startErr := userWindowsStart(command, budget)
		if startErr != nil {
			return errors.Join(startErr, closeChannel())
		}
		return errors.Join(command.Wait(), release(), closeChannel(), ctx.Err())
	}
	if err := userWindowsWorkerCheck(); err != nil {
		return err
	}
	ctx, stop, watchErr := userWindowsCancelWatch(ctx, os.Getenv(userWindowsCancelEnv))
	if watchErr != nil {
		return watchErr
	}
	defer stop()
	switch strings.TrimPrefix(args[0], "internal-") {
	case "check":
		return nil
	case "install":
		req, err := UserInstallFromEntry(args[1:])
		if err != nil {
			return err
		}
		result, err := RunUserInstall(ctx, req)
		if err != nil {
			return err
		}
		if _, err = fmt.Fprintf(stdout, "Installed %s (%s); owned commands %s and %s (personal PATH unchanged)\nCurrent CMD only: set \"PATH=%s;%%PATH%%\"\n", result.Destination, req.Channel, filepath.Join(result.Destination, "bin/gentle-shell.cmd"), filepath.Join(result.Destination, "bin/pi.cmd"), filepath.Join(result.Destination, "bin")); err == nil && result.LauncherNote != "" {
			_, err = fmt.Fprintln(stdout, result.LauncherNote)
		}
		return err
	case "launch":
		if len(args) < 3 || (args[2] != "pi" && args[2] != "gentle-shell") {
			return errors.New("missing owned Windows product/root")
		}
		return userWindowsLaunch(ctx, args[1], args[2], args[3:], stdin, stdout, stderr)
	default:
		return errors.New("Windows MVP supports check, Separate install and owned launch; no Shared/update/recovery")
	}
}
