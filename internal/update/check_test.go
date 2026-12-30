package update

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/system"
)

func TestUpdateCatalogOmitsExternalOpenCodePlugins(t *testing.T) {
	for _, tool := range Tools {
		if tool.Name == "opencode-subagent-statusline" || tool.Name == "opencode-sdd-engram-manage" {
			t.Errorf("retired plugin %q remains in update catalog", tool.Name)
		}
	}
}

func TestMain(m *testing.M) {
	if err := os.Unsetenv("GENTLE_AI_CHANNEL"); err != nil {
		panic(err)
	}
	// Every HTTP call in this package is local to a test transport. Never
	// inspect an ambient gh login or forward ambient credentials to fixtures.
	ghLookPath = func(string) (string, error) { return "", exec.ErrNotFound }
	if err := os.Setenv("GITHUB_TOKEN", "local-test-token"); err != nil {
		panic(err)
	}
	if err := os.Setenv("GH_TOKEN", ""); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}

// --- TestDetectInstalledVersion ---

func TestDetectInstalledVersion(t *testing.T) {
	tests := []struct {
		name          string
		tool          ToolInfo
		currentBuild  string
		lookPathFn    func(string) (string, error)
		execCommandFn func(string, ...string) *exec.Cmd
		wantVersion   string
	}{
		{
			name:         "gentle-ai uses build var",
			tool:         ToolInfo{Name: "gentle-ai", DetectCmd: nil},
			currentBuild: "1.5.0",
			wantVersion:  "1.5.0",
		},
		{
			name:         "gentle-ai dev build",
			tool:         ToolInfo{Name: "gentle-ai", DetectCmd: nil},
			currentBuild: "dev",
			wantVersion:  "dev",
		},
		{
			name: "engram version parsed from output",
			tool: ToolInfo{Name: "engram", DetectCmd: []string{"engram", "version"}},
			lookPathFn: func(string) (string, error) {
				return "/usr/local/bin/engram", nil
			},
			execCommandFn: func(name string, args ...string) *exec.Cmd {
				return mockCmd("echo", "engram v0.3.2")
			},
			wantVersion: "0.3.2",
		},
		{
			name: "engram dev output is preserved as dev sentinel",
			tool: ToolInfo{Name: "engram", DetectCmd: []string{"engram", "version"}},
			lookPathFn: func(string) (string, error) {
				return "/usr/local/bin/engram", nil
			},
			execCommandFn: func(name string, args ...string) *exec.Cmd {
				return mockCmd("echo", "engram dev")
			},
			wantVersion: "dev",
		},
		{
			name: "gga not installed",
			tool: ToolInfo{Name: "gga", DetectCmd: []string{"gga", "--version"}},
			lookPathFn: func(string) (string, error) {
				return "", fmt.Errorf("not found")
			},
			wantVersion: "",
		},
		{
			name: "binary exists but version command fails",
			tool: ToolInfo{Name: "engram", DetectCmd: []string{"engram", "version"}},
			lookPathFn: func(string) (string, error) {
				return "/usr/local/bin/engram", nil
			},
			execCommandFn: func(name string, args ...string) *exec.Cmd {
				return mockCmd("false") // exits with error
			},
			wantVersion: "",
		},
		{
			name: "unparseable version output",
			tool: ToolInfo{Name: "gga", DetectCmd: []string{"gga", "--version"}},
			lookPathFn: func(string) (string, error) {
				return "/usr/local/bin/gga", nil
			},
			execCommandFn: func(name string, args ...string) *exec.Cmd {
				return mockCmd("echo", "gga - no version info")
			},
			wantVersion: "",
		},
		{
			name:        "empty detect cmd slice",
			tool:        ToolInfo{Name: "test", DetectCmd: []string{}},
			wantVersion: "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			origLookPath := lookPath
			origExecCommand := execCommand
			t.Cleanup(func() {
				lookPath = origLookPath
				execCommand = origExecCommand
			})

			if tc.lookPathFn != nil {
				lookPath = tc.lookPathFn
			}
			if tc.execCommandFn != nil {
				execCommand = tc.execCommandFn
			}

			got := detectInstalledVersion(context.Background(), tc.tool, tc.currentBuild)
			if got != tc.wantVersion {
				t.Fatalf("detectInstalledVersion() = %q, want %q", got, tc.wantVersion)
			}
		})
	}
}

// TestDetectInstalledVersionFallbackPaths verifies that detectInstalledVersion
// reports a version when LookPath fails but the binary is present at a known
// fallback path (the Windows post-install stale-PATH scenario, issue #177).
func TestDetectInstalledVersionFallbackPaths(t *testing.T) {
	// Create a real executable in a temp dir to serve as the "known install dir".
	tmpDir := t.TempDir()
	binaryName := "mytool"
	binaryPath := filepath.Join(tmpDir, binaryName)
	if err := os.WriteFile(binaryPath, []byte("placeholder"), 0o755); err != nil {
		t.Fatal(err)
	}

	tool := ToolInfo{
		Name:      "mytool",
		DetectCmd: []string{binaryName, "--version"},
		FallbackPaths: func(homeDir, localAppData string) []string {
			return []string{filepath.Join(tmpDir, binaryName)}
		},
	}

	origLookPath := lookPath
	origExecCommand := execCommand
	origOsStat := osStat
	origUserHomeDir := userHomeDir
	t.Cleanup(func() {
		lookPath = origLookPath
		execCommand = origExecCommand
		osStat = origOsStat
		userHomeDir = origUserHomeDir
	})

	// Simulate stale PATH: LookPath always fails.
	lookPath = func(string) (string, error) { return "", fmt.Errorf("not found") }

	// Simulate the detect command succeeding when run with the full binary path.
	execCommand = func(name string, args ...string) *exec.Cmd {
		if name == binaryPath {
			return mockCmd("echo", "mytool 1.2.3")
		}
		return mockCmd("false")
	}

	// osStat must be real so the fallback path check finds the file.
	osStat = os.Stat

	userHomeDir = func() (string, error) { return t.TempDir(), nil }

	got := detectInstalledVersion(context.Background(), tool, "")
	if got != "1.2.3" {
		t.Fatalf("detectInstalledVersion() = %q, want %q (LookPath failed but binary at fallback path)", got, "1.2.3")
	}
}

// TestDetectInstalledVersionFallbackPathsNotFoundStillNotInstalled verifies
// that when LookPath fails AND the binary is not at any fallback path,
// detectInstalledVersion correctly returns "" (not installed).
func TestDetectInstalledVersionFallbackPathsNotFoundStillNotInstalled(t *testing.T) {
	tool := ToolInfo{
		Name:      "mytool",
		DetectCmd: []string{"mytool", "--version"},
		FallbackPaths: func(homeDir, localAppData string) []string {
			return []string{"/nonexistent/path/to/mytool"}
		},
	}

	origLookPath := lookPath
	origOsStat := osStat
	origUserHomeDir := userHomeDir
	t.Cleanup(func() {
		lookPath = origLookPath
		osStat = origOsStat
		userHomeDir = origUserHomeDir
	})

	lookPath = func(string) (string, error) { return "", fmt.Errorf("not found") }
	osStat = func(string) (os.FileInfo, error) { return nil, os.ErrNotExist }
	userHomeDir = func() (string, error) { return t.TempDir(), nil }

	got := detectInstalledVersion(context.Background(), tool, "")
	if got != "" {
		t.Fatalf("detectInstalledVersion() = %q, want empty when binary not at any fallback path", got)
	}
}

// TestDetectInstalledVersionFallbackPathsNoFallbackDefined verifies backward
// compatibility: when FallbackPaths is nil, the original behavior is preserved.
func TestDetectInstalledVersionFallbackPathsNoFallbackDefined(t *testing.T) {
	tool := ToolInfo{
		Name:          "mytool",
		DetectCmd:     []string{"mytool", "--version"},
		FallbackPaths: nil,
	}

	origLookPath := lookPath
	t.Cleanup(func() { lookPath = origLookPath })

	lookPath = func(string) (string, error) { return "", fmt.Errorf("not found") }

	got := detectInstalledVersion(context.Background(), tool, "")
	if got != "" {
		t.Fatalf("detectInstalledVersion() = %q, want empty when LookPath fails and no fallback defined", got)
	}
}

func TestBetaTargetBindsModuleAndFullCommit(t *testing.T) {
	t.Setenv("GENTLE_AI_CHANNEL", "beta")
	const sha = "972997650b51abcdef0123456789abcdef012345"
	var mainRequests atomic.Int32
	orig := httpClient
	t.Cleanup(func() { httpClient = orig })
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/Gentleman-Programming/gentle-ai/commits/main":
			next := sha
			if mainRequests.Add(1) > 1 {
				next = "6eff4a1ba110abcdef0123456789abcdef012345"
			}
			json.NewEncoder(w).Encode(githubCommit{SHA: next})
		case "/Gentleman-Programming/gentle-ai/" + sha + "/go.mod":
			fmt.Fprint(w, "module github.com/gentleman-programming/gentle-ai/v4\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	httpClient = server.Client()
	httpClient.Transport = &testTransport{server: server, forwardRaw: true}
	result := checkSingleTool(context.Background(), Tools[0], "3.0.0-0.20260614151827-6eff4a1ba110", system.PlatformProfile{})
	want := "go install github.com/gentleman-programming/gentle-ai/v4/cmd/gentle-ai@" + sha
	if result.Status != UpdateAvailable || result.UpdateHint != want || result.BetaCommit != sha || result.BetaModulePath != "github.com/gentleman-programming/gentle-ai/v4" {
		t.Fatalf("beta result = %+v; want %s", result, want)
	}
	moved, err := fetchMainCommit(context.Background(), "Gentleman-Programming", "gentle-ai")
	if err != nil || moved.SHA == sha {
		t.Fatalf("main did not move: %+v, %v", moved, err)
	}
	pinned, err := ValidatedBetaSourceInstallCommand(result)
	if err != nil || pinned != want {
		t.Fatalf("main moved but checked target changed: %q, %v", pinned, err)
	}
}

func TestBetaCheckRejectsUntrustedMetadata(t *testing.T) {
	const sha = "972997650b51abcdef0123456789abcdef012345"
	cases := []struct {
		name, sha, module string
		status            int
	}{
		{name: "missing go.mod", sha: sha, status: http.StatusNotFound},
		{name: "wrong repository", sha: sha, module: "github.com/other/gentle-ai/v4"},
		{name: "invalid semantic major", sha: sha, module: "github.com/gentleman-programming/gentle-ai/v1"},
		{name: "malformed major", sha: sha, module: "github.com/gentleman-programming/gentle-ai/v04"},
		{name: "malformed module directive", sha: sha, module: "github.com/gentleman-programming/gentle-ai/v4 extra"},
		{name: "truncated commit", sha: "972997650b51", module: "github.com/gentleman-programming/gentle-ai/v4"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GENTLE_AI_CHANNEL", "beta")
			original := httpClient
			t.Cleanup(func() { httpClient = original })
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/repos/Gentleman-Programming/gentle-ai/commits/main" {
					json.NewEncoder(w).Encode(githubCommit{SHA: tc.sha})
					return
				}
				http.NotFound(w, r)
			}))
			defer server.Close()
			httpClient = server.Client()
			httpClient.Transport = &testTransport{server: server, module: tc.module, rawStatus: tc.status}
			got := checkSingleTool(context.Background(), Tools[0], "3.0.0-0.20260614151827-6eff4a1ba110", system.PlatformProfile{})
			if got.Status != CheckFailed || got.Err == nil || strings.HasPrefix(got.LatestVersion, "main@") || got.BetaCommit != "" || got.BetaModulePath != "" || strings.Contains(got.UpdateHint, "go install") {
				t.Fatalf("unchecked beta metadata advertised: %+v", got)
			}
		})
	}
}

func TestCheckSingleToolGentleAIBetaComparesMainHead(t *testing.T) {
	t.Setenv("GENTLE_AI_CHANNEL", "beta")

	origClient := httpClient
	t.Cleanup(func() { httpClient = origClient })

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/repos/Gentleman-Programming/gentle-ai/releases/latest":
			json.NewEncoder(w).Encode(githubRelease{TagName: "v1.40.3", HTMLURL: "https://github.com/Gentleman-Programming/gentle-ai/releases/tag/v1.40.3"})
		case "/repos/Gentleman-Programming/gentle-ai/commits/main":
			json.NewEncoder(w).Encode(githubCommit{SHA: "972997650b51abcdef0123456789abcdef012345", HTMLURL: "https://github.com/Gentleman-Programming/gentle-ai/commit/972997650b51abcdef0123456789abcdef012345"})
		default:
			// Stray or misdirected request: reply 404 and let the test's
			// main-goroutine assertions decide (see simulateStrayForeignRequest).
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	httpClient = server.Client()
	httpClient.Transport = &testTransport{server: server}

	result := checkSingleTool(context.Background(), Tools[0], "1.40.3-0.20260614151827-6eff4a1ba110", system.PlatformProfile{})

	if result.Status != UpdateAvailable {
		t.Fatalf("status = %q, want %q", result.Status, UpdateAvailable)
	}
	if result.LatestVersion != "main@972997650b51" {
		t.Fatalf("LatestVersion = %q, want main@972997650b51", result.LatestVersion)
	}
	if !strings.Contains(result.ReleaseURL, "/compare/6eff4a1ba110...972997650b51") {
		t.Fatalf("ReleaseURL = %q, want compare URL with local and remote commits", result.ReleaseURL)
	}
}

func TestCheckSingleToolGentleAIPseudoVersionComparesMainHeadWithoutChannel(t *testing.T) {
	unsetUpdateChannelEnv(t)

	origClient := httpClient
	t.Cleanup(func() { httpClient = origClient })

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/repos/Gentleman-Programming/gentle-ai/releases/latest":
			json.NewEncoder(w).Encode(githubRelease{TagName: "v1.40.3", HTMLURL: "https://github.com/Gentleman-Programming/gentle-ai/releases/tag/v1.40.3"})
		case "/repos/Gentleman-Programming/gentle-ai/commits/main":
			json.NewEncoder(w).Encode(githubCommit{SHA: "b6872c69e3e4abcdef0123456789abcdef012345", HTMLURL: "https://github.com/Gentleman-Programming/gentle-ai/commit/b6872c69e3e4abcdef0123456789abcdef012345"})
		default:
			// Stray or misdirected request: reply 404 and let the test's
			// main-goroutine assertions decide (see simulateStrayForeignRequest).
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	httpClient = server.Client()
	httpClient.Transport = &testTransport{server: server}

	result := checkSingleTool(context.Background(), Tools[0], "1.40.3-0.20260614211459-6eff4a1ba110", system.PlatformProfile{})

	if result.Status != UpdateAvailable {
		t.Fatalf("status = %q, want %q", result.Status, UpdateAvailable)
	}
	if result.LatestVersion != "main@b6872c69e3e4" {
		t.Fatalf("LatestVersion = %q, want main@b6872c69e3e4", result.LatestVersion)
	}
	if !strings.Contains(result.ReleaseURL, "/compare/6eff4a1ba110...b6872c69e3e4") {
		t.Fatalf("ReleaseURL = %q, want compare URL with local and remote commits", result.ReleaseURL)
	}
}

func TestCheckFilteredGentleAIResolvesOnlyPlainBetaReleaseTags(t *testing.T) {
	const sha = "972997650b51abcdef0123456789abcdef012345"
	for _, tc := range []struct {
		name, channel, version, wantLatest string
		brew, wantTag                      bool
		wantStatus                         UpdateStatus
	}{
		{name: "prefixed beta release", channel: "beta", version: "v4.6.0", wantTag: true, wantStatus: UpToDate, wantLatest: "main@972997650b51"},
		{name: "beta pseudo-version", channel: "beta", version: "v4.6.1-0.20261121151827-972997650b51", wantStatus: UpToDate, wantLatest: "main@972997650b51"},
		{name: "stable release", channel: "stable", version: "4.6.0", wantStatus: UpdateAvailable, wantLatest: "4.6.1"},
		{name: "Homebrew on beta", channel: "beta", version: "4.6.0", brew: true, wantStatus: UpdateAvailable, wantLatest: "4.6.1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GENTLE_AI_CHANNEL", tc.channel)
			profile := system.PlatformProfile{OS: "darwin"}
			if tc.brew {
				profile.PackageManager = "brew"
				original := homebrewOwnershipDetector
				t.Cleanup(func() { homebrewOwnershipDetector = original })
				homebrewOwnershipDetector = func(string) (HomebrewOwnership, error) { return HomebrewFormula, nil }
			}

			var tagRequests, mainRequests, releaseRequests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/repos/Gentleman-Programming/gentle-ai/commits/refs/tags/v4.6.0":
					tagRequests.Add(1)
					json.NewEncoder(w).Encode(githubCommit{SHA: sha})
				case "/repos/Gentleman-Programming/gentle-ai/commits/main":
					mainRequests.Add(1)
					json.NewEncoder(w).Encode(githubCommit{SHA: sha})
				case "/repos/Gentleman-Programming/gentle-ai/releases/latest":
					releaseRequests.Add(1)
					json.NewEncoder(w).Encode(githubRelease{TagName: "v4.6.1"})
				default:
					t.Errorf("unexpected request: %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(server.Close)
			original := httpClient
			t.Cleanup(func() { httpClient = original })
			httpClient = server.Client()
			httpClient.Transport = &testTransport{server: server}

			results := CheckFiltered(context.Background(), tc.version, profile, []string{"gentle-ai"})
			if len(results) != 1 {
				t.Fatalf("check returned %d results, want one", len(results))
			}
			assertResult(t, results[0], "gentle-ai", tc.wantStatus, tc.version, tc.wantLatest)
			if got := tagRequests.Load(); got > 1 || (got == 1) != tc.wantTag {
				t.Errorf("tag requests = %d, want tag request = %v", got, tc.wantTag)
			}
			if wantMain := tc.channel == "beta" && !tc.brew; (mainRequests.Load() == 1) != wantMain || (releaseRequests.Load() == 1) == wantMain {
				t.Errorf("main requests = %d, release requests = %d; want only one request, main = %v", mainRequests.Load(), releaseRequests.Load(), wantMain)
			}
			if tc.brew && results[0].UpdateHint != "brew upgrade --formula gentle-ai" {
				t.Errorf("Homebrew hint = %q", results[0].UpdateHint)
			}
		})
	}
}

func TestUsesBetaMainHeadCheck(t *testing.T) {
	tests := []struct {
		name           string
		channel        string
		channelSet     bool
		tool           ToolInfo
		currentVersion string
		want           bool
	}{
		{
			name:           "explicit beta channel uses main head for stable version",
			channel:        "beta",
			channelSet:     true,
			tool:           Tools[0],
			currentVersion: "1.40.3",
			want:           true,
		},
		{
			name:           "pseudo-version uses main head without channel",
			tool:           Tools[0],
			currentVersion: "1.40.3-0.20260614211459-b6872c69e3e4",
			want:           true,
		},
		{
			name:           "stable semver without channel uses latest release",
			tool:           Tools[0],
			currentVersion: "1.40.3",
			want:           false,
		},
		{
			name:           "invalid version without channel uses latest release",
			tool:           Tools[0],
			currentVersion: "1.40.3-local",
			want:           false,
		},
		{
			name:           "timestamp and sha shaped invalid version uses latest release",
			tool:           Tools[0],
			currentVersion: "not-a-go-version-20260614211459-deadbee",
			want:           false,
		},
		{
			name:           "other tool pseudo-version still uses latest release",
			tool:           ToolInfo{Name: "engram", Owner: "Gentleman-Programming", Repo: "engram"},
			currentVersion: "1.40.3-0.20260614211459-b6872c69e3e4",
			want:           false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.channelSet {
				t.Setenv("GENTLE_AI_CHANNEL", tt.channel)
			} else {
				unsetUpdateChannelEnv(t)
			}

			got := usesBetaMainHeadCheck(tt.tool, tt.currentVersion)
			if got != tt.want {
				t.Fatalf("usesBetaMainHeadCheck() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestCheckSingleToolGentleAIStableVersionWithoutChannelComparesLatestRelease(t *testing.T) {
	unsetUpdateChannelEnv(t)

	origClient := httpClient
	t.Cleanup(func() { httpClient = origClient })

	var moduleRequested atomic.Bool
	var mainHeadRequested atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/repos/Gentleman-Programming/gentle-ai/releases/latest":
			json.NewEncoder(w).Encode(githubRelease{TagName: "v1.40.4", HTMLURL: "https://github.com/Gentleman-Programming/gentle-ai/releases/tag/v1.40.4"})
		case "/repos/Gentleman-Programming/gentle-ai/commits/main":
			// Record the prohibited request; the assertion runs on the
			// main goroutine after the check completes.
			mainHeadRequested.Store(true)
			http.NotFound(w, r)
		default:
			// Stray or misdirected request: reply 404 and let the test's
			// main-goroutine assertions decide (see simulateStrayForeignRequest).
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	httpClient = server.Client()
	httpClient.Transport = &testTransport{server: server, moduleRequested: &moduleRequested}

	simulateStrayForeignRequest(t, server)

	result := checkSingleTool(context.Background(), Tools[0], "1.40.3", system.PlatformProfile{})

	if mainHeadRequested.Load() || moduleRequested.Load() {
		t.Fatal("stable channel must not request main HEAD or beta go.mod")
	}
	if result.Status != UpdateAvailable {
		t.Fatalf("status = %q, want %q", result.Status, UpdateAvailable)
	}
	if result.LatestVersion != "1.40.4" {
		t.Fatalf("LatestVersion = %q, want 1.40.4", result.LatestVersion)
	}
	if result.ReleaseURL != "https://github.com/Gentleman-Programming/gentle-ai/releases/tag/v1.40.4" {
		t.Fatalf("ReleaseURL = %q, want latest release URL", result.ReleaseURL)
	}
}

func TestCheckSingleToolGentleAIBetaAcceptsLocalCommitPrefix(t *testing.T) {
	t.Setenv("GENTLE_AI_CHANNEL", "beta")

	origClient := httpClient
	t.Cleanup(func() { httpClient = origClient })

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/repos/Gentleman-Programming/gentle-ai/releases/latest":
			json.NewEncoder(w).Encode(githubRelease{TagName: "v1.40.3", HTMLURL: "https://github.com/Gentleman-Programming/gentle-ai/releases/tag/v1.40.3"})
		case "/repos/Gentleman-Programming/gentle-ai/commits/main":
			json.NewEncoder(w).Encode(githubCommit{SHA: "6eff4a1ba110abcdef0123456789abcdef012345", HTMLURL: "https://github.com/Gentleman-Programming/gentle-ai/commit/6eff4a1ba110abcdef0123456789abcdef012345"})
		default:
			// Stray or misdirected request: reply 404 and let the test's
			// main-goroutine assertions decide (see simulateStrayForeignRequest).
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	httpClient = server.Client()
	httpClient.Transport = &testTransport{server: server}

	result := checkSingleTool(context.Background(), Tools[0], "1.40.3-0.20260614151827-6eff4a1ba110", system.PlatformProfile{})

	if result.Status != UpToDate {
		t.Fatalf("status = %q, want %q", result.Status, UpToDate)
	}
	if result.LatestVersion != "main@6eff4a1ba110" {
		t.Fatalf("LatestVersion = %q, want main@6eff4a1ba110", result.LatestVersion)
	}
}

func TestCheckSingleToolBrewOwnedGentleAIAdvertisesStableChannel(t *testing.T) {
	// A brew-owned install can only ever receive the tap's stable formula, so
	// the checker must not advertise a main-head beta target it cannot deliver
	// (issue #2323 / #2319 offer half: advertisement derived from the installer's
	// actual resolution).
	unsetUpdateChannelEnv(t)

	origDetector := homebrewOwnershipDetector
	homebrewOwnershipDetector = func(string) (HomebrewOwnership, error) { return HomebrewFormula, nil }
	t.Cleanup(func() { homebrewOwnershipDetector = origDetector })

	origClient := httpClient
	t.Cleanup(func() { httpClient = origClient })

	var mainHeadRequested atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/repos/Gentleman-Programming/gentle-ai/releases/latest":
			json.NewEncoder(w).Encode(githubRelease{TagName: "v1.40.4", HTMLURL: "https://github.com/Gentleman-Programming/gentle-ai/releases/tag/v1.40.4"})
		case "/repos/Gentleman-Programming/gentle-ai/commits/main":
			// Record the prohibited request; the assertion runs on the
			// main goroutine after the check completes.
			mainHeadRequested.Store(true)
			http.NotFound(w, r)
		default:
			// Stray or misdirected request: reply 404 and let the test's
			// main-goroutine assertions decide (see simulateStrayForeignRequest).
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	httpClient = server.Client()
	httpClient.Transport = &testTransport{server: server}

	profile := system.PlatformProfile{OS: "darwin", PackageManager: "brew"}
	result := checkSingleTool(context.Background(), Tools[0], "1.40.3-0.20260614151827-6eff4a1ba110", profile)

	if mainHeadRequested.Load() {
		t.Fatal("brew-owned gentle-ai must not request main HEAD: brew cannot deliver a main@sha target")
	}
	if strings.HasPrefix(result.LatestVersion, "main@") {
		t.Fatalf("LatestVersion = %q, want the stable release brew would deliver, not a main-head advertisement", result.LatestVersion)
	}
	if result.LatestVersion != "1.40.4" {
		t.Fatalf("LatestVersion = %q, want 1.40.4", result.LatestVersion)
	}
	if result.Status != UpdateAvailable {
		t.Fatalf("status = %q, want %q", result.Status, UpdateAvailable)
	}
	if result.UpdateHint != "brew upgrade --formula gentle-ai" {
		t.Fatalf("UpdateHint = %q, want the brew instruction that delivers the advertised target", result.UpdateHint)
	}
}

func TestCheckSingleToolGentleAIBetaHintNamesAdvertisedTarget(t *testing.T) {
	// When the checker advertises main@<sha>, the printed instruction must
	// install that channel. The stable install.sh hint silently replaces a beta
	// build with the latest stable release (issue #2323).
	unsetUpdateChannelEnv(t)

	origClient := httpClient
	t.Cleanup(func() { httpClient = origClient })

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/repos/Gentleman-Programming/gentle-ai/releases/latest":
			json.NewEncoder(w).Encode(githubRelease{TagName: "v1.40.3", HTMLURL: "https://github.com/Gentleman-Programming/gentle-ai/releases/tag/v1.40.3"})
		case "/repos/Gentleman-Programming/gentle-ai/commits/main":
			json.NewEncoder(w).Encode(githubCommit{SHA: "972997650b51abcdef0123456789abcdef012345", HTMLURL: "https://github.com/Gentleman-Programming/gentle-ai/commit/972997650b51abcdef0123456789abcdef012345"})
		default:
			// Stray or misdirected request: reply 404 and let the test's
			// main-goroutine assertions decide (see simulateStrayForeignRequest).
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	httpClient = server.Client()
	httpClient.Transport = &testTransport{server: server}

	profile := system.PlatformProfile{OS: "linux", PackageManager: "apt"}
	result := checkSingleTool(context.Background(), Tools[0], "1.40.3-0.20260614151827-6eff4a1ba110", profile)

	if result.Status != UpdateAvailable {
		t.Fatalf("status = %q, want %q", result.Status, UpdateAvailable)
	}
	if result.LatestVersion != "main@972997650b51" {
		t.Fatalf("LatestVersion = %q, want main@972997650b51", result.LatestVersion)
	}
	derived, err := ValidatedBetaSourceInstallCommand(result)
	if err != nil {
		t.Fatal(err)
	}
	if result.UpdateHint != derived {
		t.Fatalf("UpdateHint = %q, want the instruction derived from the advertised target: %q", result.UpdateHint, derived)
	}
	if result.UpdateHint != "go install github.com/gentleman-programming/gentle-ai/v3/cmd/gentle-ai@972997650b51abcdef0123456789abcdef012345" {
		t.Fatalf("UpdateHint = %q, want the pinned go install command", result.UpdateHint)
	}
}

func TestCheckSingleToolGentleAIBetaNewerLocalPseudoVersionIsNotOffered(t *testing.T) {
	// A local build whose pseudo-version timestamp is newer than the remote
	// main-head commit date is not behind main: offering "update available" on
	// a bare prefix mismatch advertises a downgrade as an upgrade (issue #2319
	// offer half).
	unsetUpdateChannelEnv(t)

	origClient := httpClient
	t.Cleanup(func() { httpClient = origClient })

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/repos/Gentleman-Programming/gentle-ai/releases/latest":
			json.NewEncoder(w).Encode(githubRelease{TagName: "v1.40.3", HTMLURL: "https://github.com/Gentleman-Programming/gentle-ai/releases/tag/v1.40.3"})
		case "/repos/Gentleman-Programming/gentle-ai/commits/main":
			// Real API shape: the commit date rides inside commit.committer.date.
			fmt.Fprint(w, `{"sha":"aaaabbbbcccc0123456789abcdef0123456789ab","html_url":"https://github.com/Gentleman-Programming/gentle-ai/commit/aaaabbbbcccc0123456789abcdef0123456789ab","commit":{"committer":{"date":"2026-07-25T10:00:00Z"}}}`)
		default:
			// Stray or misdirected request: reply 404 and let the test's
			// main-goroutine assertions decide (see simulateStrayForeignRequest).
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	httpClient = server.Client()
	httpClient.Transport = &testTransport{server: server}

	// Local pseudo-version timestamp 2026-08-01 15:26:09 UTC is newer than the
	// remote commit date 2026-07-25.
	result := checkSingleTool(context.Background(), Tools[0], "1.40.3-0.20260801152609-6eff4a1ba110", system.PlatformProfile{})

	if result.Status != UpToDate {
		t.Fatalf("status = %q, want %q: local build is newer than remote main HEAD", result.Status, UpToDate)
	}
}

func TestCheckSingleToolGentleAIBetaOlderLocalPseudoVersionStillOffered(t *testing.T) {
	// The ordering guard must not suppress the genuine offer: a local build
	// older than the remote main-head commit keeps UpdateAvailable.
	unsetUpdateChannelEnv(t)

	origClient := httpClient
	t.Cleanup(func() { httpClient = origClient })

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/repos/Gentleman-Programming/gentle-ai/releases/latest":
			json.NewEncoder(w).Encode(githubRelease{TagName: "v1.40.3", HTMLURL: "https://github.com/Gentleman-Programming/gentle-ai/releases/tag/v1.40.3"})
		case "/repos/Gentleman-Programming/gentle-ai/commits/main":
			fmt.Fprint(w, `{"sha":"aaaabbbbcccc0123456789abcdef0123456789ab","html_url":"https://github.com/Gentleman-Programming/gentle-ai/commit/aaaabbbbcccc0123456789abcdef0123456789ab","commit":{"committer":{"date":"2026-08-01T00:00:00Z"}}}`)
		default:
			// Stray or misdirected request: reply 404 and let the test's
			// main-goroutine assertions decide (see simulateStrayForeignRequest).
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	httpClient = server.Client()
	httpClient.Transport = &testTransport{server: server}

	// Local pseudo-version timestamp 2026-06-14 predates the remote commit.
	result := checkSingleTool(context.Background(), Tools[0], "1.40.3-0.20260614151827-6eff4a1ba110", system.PlatformProfile{})

	if result.Status != UpdateAvailable {
		t.Fatalf("status = %q, want %q", result.Status, UpdateAvailable)
	}
	if result.LatestVersion != "main@aaaabbbbcccc" {
		t.Fatalf("LatestVersion = %q, want main@aaaabbbbcccc", result.LatestVersion)
	}
	if !strings.Contains(result.ReleaseURL, "/compare/6eff4a1ba110...aaaabbbbcccc") {
		t.Fatalf("ReleaseURL = %q, want compare URL with local and remote commits", result.ReleaseURL)
	}
}

func TestParseVersionFromOutput_DevSentinel(t *testing.T) {
	if got := parseVersionFromOutput("engram dev"); got != "dev" {
		t.Fatalf("parseVersionFromOutput(engram dev) = %q, want %q", got, "dev")
	}
}

// --- TestFetchLatestRelease ---

func TestFetchLatestRelease(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		body    interface{}
		wantTag string
		wantURL string
		wantErr bool
	}{
		{
			name:   "success 200",
			status: http.StatusOK,
			body: githubRelease{
				TagName: "v1.2.3",
				HTMLURL: "https://github.com/owner/repo/releases/tag/v1.2.3",
			},
			wantTag: "v1.2.3",
			wantURL: "https://github.com/owner/repo/releases/tag/v1.2.3",
		},
		{
			name:    "rate limit 403",
			status:  http.StatusForbidden,
			body:    map[string]string{"message": "rate limit exceeded"},
			wantErr: true,
		},
		{
			name:    "not found 404",
			status:  http.StatusNotFound,
			body:    map[string]string{"message": "Not Found"},
			wantErr: true,
		},
		{
			name:    "server error 500",
			status:  http.StatusInternalServerError,
			body:    map[string]string{"message": "Internal Server Error"},
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				json.NewEncoder(w).Encode(tc.body)
			}))
			defer server.Close()

			origClient := httpClient
			t.Cleanup(func() { httpClient = origClient })

			// Override the HTTP client to point at the test server.
			// We also need to override the URL construction, so we use a custom transport.
			httpClient = server.Client()

			// We can't easily override the URL in fetchLatestRelease, so let's test
			// via a helper that accepts a base URL. Instead, we'll use a roundTripper
			// that redirects requests to our test server.
			httpClient.Transport = &testTransport{server: server}

			release, err := fetchLatestRelease(context.Background(), "owner", "repo")
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				return
			}

			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if release.TagName != tc.wantTag {
				t.Fatalf("TagName = %q, want %q", release.TagName, tc.wantTag)
			}

			if release.HTMLURL != tc.wantURL {
				t.Fatalf("HTMLURL = %q, want %q", release.HTMLURL, tc.wantURL)
			}
		})
	}
}

func TestFetchLatestReleaseMatchingPatternSkipsPiChannel(t *testing.T) {
	var serverURL string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/Gentleman-Programming/engram/releases" || r.URL.Query().Get("per_page") != "100" {
			// Stray or misdirected request: reply 404 and let the test's
			// main-goroutine assertions decide (see simulateStrayForeignRequest).
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Query().Get("page") {
		case "":
			w.Header().Set("Link", fmt.Sprintf(`<%s/repos/Gentleman-Programming/engram/releases?per_page=100&page=2>; rel="next"`, serverURL))
			json.NewEncoder(w).Encode([]githubRelease{
				{TagName: "pi-v0.1.7", HTMLURL: "https://github.com/Gentleman-Programming/engram/releases/tag/pi-v0.1.7"},
			})
		case "2":
			json.NewEncoder(w).Encode([]githubRelease{
				{TagName: "v1.15.13", HTMLURL: "https://github.com/Gentleman-Programming/engram/releases/tag/v1.15.13"},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	serverURL = server.URL
	defer server.Close()

	origClient := httpClient
	t.Cleanup(func() { httpClient = origClient })
	httpClient = server.Client()
	httpClient.Transport = &testTransport{server: server}

	simulateStrayForeignRequest(t, server)

	release, err := fetchLatestReleaseMatchingPattern(context.Background(), "Gentleman-Programming", "engram", `^v[0-9]+\.[0-9]+\.[0-9]+$`)
	if err != nil {
		t.Fatalf("fetchLatestReleaseMatchingPattern() error = %v", err)
	}
	if release.TagName != "v1.15.13" {
		t.Fatalf("TagName = %q, want v1.15.13", release.TagName)
	}
}

func TestFetchLatestReleaseMatchingPatternRejectsPaginationLoop(t *testing.T) {
	var serverURL string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Link", fmt.Sprintf(`<%s/repos/Gentleman-Programming/engram/releases?per_page=100>; rel="next"`, serverURL))
		json.NewEncoder(w).Encode([]githubRelease{{TagName: "pi-v0.1.7"}})
	}))
	serverURL = server.URL
	defer server.Close()

	origClient := httpClient
	t.Cleanup(func() { httpClient = origClient })
	httpClient = server.Client()
	httpClient.Transport = &testTransport{server: server}

	_, err := fetchLatestReleaseMatchingPattern(context.Background(), "Gentleman-Programming", "engram", `^v[0-9]+\.[0-9]+\.[0-9]+$`)
	if err == nil || !strings.Contains(err.Error(), "pagination loop detected") {
		t.Fatalf("expected pagination loop error, got %v", err)
	}
}

func TestNextGitHubPageFindsRelAfterOtherParameters(t *testing.T) {
	got := nextGitHubPage(`<https://api.github.com/repos/o/r/releases?per_page=100&page=2>; type="application/json"; rel="next"`)
	want := "https://api.github.com/repos/o/r/releases?per_page=100&page=2"
	if got != want {
		t.Fatalf("nextGitHubPage() = %q, want %q", got, want)
	}
}

// TestFetchLatestRelease_Timeout verifies timeout handling.
func TestFetchLatestRelease_Timeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Block until context is cancelled — simulates a slow server.
		<-r.Context().Done()
	}))
	defer server.Close()

	origClient := httpClient
	t.Cleanup(func() { httpClient = origClient })

	httpClient = server.Client()
	httpClient.Transport = &testTransport{server: server}

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // cancel immediately to force timeout

	_, err := fetchLatestRelease(ctx, "owner", "repo")
	if err == nil {
		t.Fatalf("expected timeout error, got nil")
	}
}

// TestFetchLatestRelease_GithubToken verifies that GITHUB_TOKEN is sent as Bearer.
func TestFetchLatestRelease_GithubToken(t *testing.T) {
	var gotAuth string
	var gotUserAgent string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotUserAgent = r.Header.Get("User-Agent")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		json.NewEncoder(w).Encode(githubRelease{TagName: "v1.0.0"})
	}))
	defer server.Close()

	origClient := httpClient
	t.Cleanup(func() { httpClient = origClient })

	httpClient = server.Client()
	httpClient.Transport = &testTransport{server: server}

	t.Setenv("GITHUB_TOKEN", "  test-token-123  ")

	_, err := fetchLatestRelease(context.Background(), "owner", "repo")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if gotAuth != "Bearer test-token-123" {
		t.Fatalf("Authorization = %q, want %q", gotAuth, "Bearer test-token-123")
	}

	if gotUserAgent != "gentle-ai-update-check" {
		t.Fatalf("User-Agent = %q, want %q", gotUserAgent, "gentle-ai-update-check")
	}
}

// TestResolveGitHubToken_EnvVarWins verifies GITHUB_TOKEN takes precedence over gh CLI.
func TestResolveGitHubToken_EnvVarWins(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "env-token")
	if got := resolveGitHubToken(); got != "env-token" {
		t.Fatalf("resolveGitHubToken() = %q, want %q", got, "env-token")
	}
}

// TestResolveGitHubToken_GHTokenFallback verifies GH_TOKEN is used when
// GITHUB_TOKEN is unset, matching the gh CLI environment convention.
func TestResolveGitHubToken_GHTokenFallback(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("GH_TOKEN", " gh-token ")

	if got := resolveGitHubToken(); got != "gh-token" {
		t.Fatalf("resolveGitHubToken() = %q, want %q", got, "gh-token")
	}
}

// TestResolveGitHubToken_EmptyWhenNoEnvAndNoGh verifies empty string returned when
// GITHUB_TOKEN is unset and gh is not in PATH.
func TestResolveGitHubToken_EmptyWhenNoEnvAndNoGh(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("GH_TOKEN", "")
	origLookPath := ghLookPath
	t.Cleanup(func() { ghLookPath = origLookPath })
	ghLookPath = func(string) (string, error) { return "", fmt.Errorf("not found") }

	if got := resolveGitHubToken(); got != "" {
		t.Fatalf("resolveGitHubToken() = %q, want empty", got)
	}
}

// --- TestCheckAll ---

func TestCheckAll(t *testing.T) {
	mockNoHomebrew(t)
	// Set up fake GitHub API that returns different versions per repo.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)

		path := r.URL.Path
		var release githubRelease
		switch {
		case contains(path, "gentle-ai"):
			release = githubRelease{TagName: "v1.5.0", HTMLURL: "https://github.com/Gentleman-Programming/gentle-ai/releases/tag/v1.5.0"}
		case contains(path, "gentleman-guardian-angel"):
			release = githubRelease{TagName: "v2.0.0", HTMLURL: "https://github.com/Gentleman-Programming/gentleman-guardian-angel/releases/tag/v2.0.0"}
		case contains(path, "sub-agent-statusline"):
			release = githubRelease{TagName: "v0.4.0", HTMLURL: "https://github.com/Joaquinvesapa/sub-agent-statusline/releases/tag/v0.4.0"}
		case contains(path, "sdd-engram-plugin"):
			release = githubRelease{TagName: "v1.1.7", HTMLURL: "https://github.com/j0k3r-dev-rgl/sdd-engram-plugin/releases/tag/v1.1.7"}
		case contains(path, "engram"):
			release = githubRelease{TagName: "v0.4.0", HTMLURL: "https://github.com/Gentleman-Programming/engram/releases/tag/v0.4.0"}
		}
		json.NewEncoder(w).Encode(release)
	}))
	defer server.Close()

	origClient := httpClient
	origLookPath := lookPath
	origExecCommand := execCommand
	origUserHomeDir := userHomeDir
	t.Cleanup(func() {
		httpClient = origClient
		lookPath = origLookPath
		execCommand = origExecCommand
		userHomeDir = origUserHomeDir
	})

	httpClient = server.Client()
	httpClient.Transport = &testTransport{server: server}

	// Mock: engram is installed at v0.3.2, gga is not installed.
	lookPath = func(name string) (string, error) {
		switch name {
		case "engram":
			return "/usr/local/bin/engram", nil
		case "gga":
			return "", fmt.Errorf("not found")
		default:
			return "", fmt.Errorf("not found")
		}
	}
	execCommand = func(name string, args ...string) *exec.Cmd {
		if name == "engram" {
			return mockCmd("echo", "engram v0.3.2")
		}
		return mockCmd("false")
	}
	pluginHome := t.TempDir()
	userHomeDir = func() (string, error) { return pluginHome, nil }

	profile := system.PlatformProfile{OS: "darwin", PackageManager: "brew", Supported: true}
	results := CheckAll(context.Background(), "1.5.0", profile)

	if len(results) != 3 {
		t.Fatalf("len(results) = %d, want 3", len(results))
	}

	// gentle-ai: 1.5.0 local == 1.5.0 remote → UpToDate
	assertResult(t, results[0], "gentle-ai", UpToDate, "1.5.0", "1.5.0")

	// engram: 0.3.2 local < 0.4.0 remote → UpdateAvailable
	assertResult(t, results[1], "engram", UpdateAvailable, "0.3.2", "0.4.0")

	// gga: not installed
	assertResult(t, results[2], "gga", NotInstalled, "", "2.0.0")
}

func TestCheckSingleTool_EngramUsesBinaryReleaseChannel(t *testing.T) {
	mockNoHomebrew(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/repos/Gentleman-Programming/engram/releases":
			json.NewEncoder(w).Encode([]githubRelease{
				{TagName: "pi-v0.1.7", HTMLURL: "https://github.com/Gentleman-Programming/engram/releases/tag/pi-v0.1.7"},
				{TagName: "v1.15.13", HTMLURL: "https://github.com/Gentleman-Programming/engram/releases/tag/v1.15.13"},
			})
		default:
			// Stray or misdirected request: reply 404 and let the test's
			// main-goroutine assertions decide (see simulateStrayForeignRequest).
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	origClient := httpClient
	origLookPath := lookPath
	origExecCommand := execCommand
	t.Cleanup(func() {
		httpClient = origClient
		lookPath = origLookPath
		execCommand = origExecCommand
	})

	httpClient = server.Client()
	httpClient.Transport = &testTransport{server: server}
	lookPath = func(name string) (string, error) {
		if name == "engram" {
			return "/usr/local/bin/engram", nil
		}
		return "", fmt.Errorf("not found")
	}
	execCommand = func(name string, args ...string) *exec.Cmd {
		if name == "engram" {
			return exec.Command("echo", "engram 1.15.13")
		}
		return exec.Command("false")
	}

	result := checkSingleTool(context.Background(), Tools[1], "dev", system.PlatformProfile{OS: "darwin", PackageManager: "brew", Supported: true})
	assertResult(t, result, "engram", UpToDate, "1.15.13", "1.15.13")
	if result.ReleaseURL != "https://github.com/Gentleman-Programming/engram/releases/tag/v1.15.13" {
		t.Fatalf("ReleaseURL = %q, want binary channel release", result.ReleaseURL)
	}
}

func TestCheckAll_NetworkError(t *testing.T) {
	// Server that immediately closes connections.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Close the connection without responding properly.
		hj, ok := w.(http.Hijacker)
		if ok {
			conn, _, _ := hj.Hijack()
			conn.Close()
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	origClient := httpClient
	origLookPath := lookPath
	origExecCommand := execCommand
	t.Cleanup(func() {
		httpClient = origClient
		lookPath = origLookPath
		execCommand = origExecCommand
	})

	httpClient = server.Client()
	httpClient.Transport = &testTransport{server: server}

	lookPath = func(string) (string, error) { return "", fmt.Errorf("not found") }
	execCommand = func(name string, args ...string) *exec.Cmd { return mockCmd("false") }

	profile := system.PlatformProfile{OS: "linux", LinuxDistro: "ubuntu", PackageManager: "apt", Supported: true}
	results := CheckAll(context.Background(), "1.0.0", profile)

	// gentle-ai has no DetectCmd, so it gets currentBuildVersion "1.0.0" as local
	// but fetch fails → CheckFailed (it has a local version).
	if results[0].Status != CheckFailed {
		t.Fatalf("gentle-ai status = %q, want %q", results[0].Status, CheckFailed)
	}
	if results[0].Err == nil {
		t.Fatalf("gentle-ai expected error, got nil")
	}

	if results[1].Status != CheckFailed {
		t.Fatalf("engram status = %q, want %q", results[1].Status, CheckFailed)
	}
	if results[2].Status != CheckFailed {
		t.Fatalf("gga status = %q, want %q", results[2].Status, CheckFailed)
	}
}

func TestCheckFiltered_FetchErrorPreservesCheckFailedForMissingTool(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hj, ok := w.(http.Hijacker)
		if ok {
			conn, _, _ := hj.Hijack()
			conn.Close()
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	origClient := httpClient
	origLookPath := lookPath
	origExecCommand := execCommand
	t.Cleanup(func() {
		httpClient = origClient
		lookPath = origLookPath
		execCommand = origExecCommand
	})

	httpClient = server.Client()
	httpClient.Transport = &testTransport{server: server}
	lookPath = func(string) (string, error) { return "", fmt.Errorf("not found") }
	execCommand = func(name string, args ...string) *exec.Cmd { return mockCmd("false") }

	profile := system.PlatformProfile{OS: "darwin", PackageManager: "brew", Supported: true}
	results := CheckFiltered(context.Background(), "1.0.0", profile, []string{"engram"})

	if len(results) != 1 {
		t.Fatalf("len(results) = %d, want 1", len(results))
	}
	if results[0].Status != CheckFailed {
		t.Fatalf("engram status = %q, want %q", results[0].Status, CheckFailed)
	}
}

func TestCheckFilteredWindowsGentleAIRequiresExactStableSourceTag(t *testing.T) {
	t.Setenv("GENTLE_AI_CHANNEL", "stable")
	originalMajor := runningGoMajor
	t.Cleanup(func() { runningGoMajor = originalMajor })
	runningGoMajor = func() int { return 5 }

	for _, tc := range []struct {
		name, tag, wantLatest, wantCommand string
		httpStatus                         int
	}{
		{
			name: "before v5 publication", tag: "v4.6.0", wantLatest: "4.6.0",
			wantCommand: "go install github.com/gentleman-programming/gentle-ai/v4/cmd/gentle-ai@v4.6.0",
		},
		{
			name: "after v5 publication", tag: "v5.0.0", wantLatest: "5.0.0",
			wantCommand: "go install github.com/gentleman-programming/gentle-ai/v5/cmd/gentle-ai@v5.0.0",
		},
		{name: "missing tag"},
		{name: "prerelease is not a stable tag", tag: "v5.0.0-rc.1"},
		{name: "noncanonical tag", tag: "5.0.0"},
		{name: "invalid major", tag: "v999999999999999999999.0.0"},
		{name: "release is unavailable", httpStatus: http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/repos/Gentleman-Programming/gentle-ai/releases/latest" {
					t.Errorf("unexpected release request: %s", r.URL.Path)
					http.NotFound(w, r)
					return
				}
				if tc.httpStatus != 0 {
					w.WriteHeader(tc.httpStatus)
					return
				}
				json.NewEncoder(w).Encode(githubRelease{TagName: tc.tag})
			}))
			t.Cleanup(server.Close)
			originalClient := httpClient
			t.Cleanup(func() { httpClient = originalClient })
			httpClient = server.Client()
			httpClient.Transport = &testTransport{server: server}

			profile := system.PlatformProfile{OS: "windows", PackageManager: "winget"}
			const installed = "4.5.0"
			results := CheckFiltered(context.Background(), installed, profile, []string{"gentle-ai"})
			if len(results) != 1 {
				t.Fatalf("CheckFiltered returned %d results, want one", len(results))
			}
			result := results[0]
			rendered := RenderCLI(results)
			if tc.wantCommand != "" {
				assertResult(t, result, "gentle-ai", UpdateAvailable, installed, tc.wantLatest)
				wantHint := WindowsDistributionHoldMessage + " Install/update from source with Go 1.25.10+: " + tc.wantCommand
				if result.Err != nil || result.UpdateHint != wantHint || !strings.Contains(rendered, wantHint) || strings.Contains(rendered, "@latest") {
					t.Fatalf("stable target %q: hint=%q error=%v output=%q; want %q", tc.tag, result.UpdateHint, result.Err, rendered, wantHint)
				}
				return
			}
			assertResult(t, result, "gentle-ai", CheckFailed, installed, "")
			if result.Err == nil || !strings.Contains(rendered, "check failed") || strings.Contains(result.UpdateHint+rendered, "go install") {
				t.Fatalf("invalid stable target %q must not suggest a source install: hint=%q error=%v output=%q", tc.tag, result.UpdateHint, result.Err, rendered)
			}
			if tc.httpStatus == 0 && result.Err.Error() != "stable release tag is missing or invalid; rerun the update check" {
				t.Fatalf("invalid stable tag error = %q", result.Err)
			}
		})
	}
}

// --- TestUpdateHint ---

func TestUpdateHint(t *testing.T) {
	origHomebrewPackageInstalled := homebrewPackageInstalled
	t.Cleanup(func() { homebrewPackageInstalled = origHomebrewPackageInstalled })

	tests := []struct {
		name          string
		tool          ToolInfo
		profile       system.PlatformProfile
		brewInstalled bool
		want          string
	}{
		{
			name:          "gentle-ai macOS brew-owned",
			tool:          ToolInfo{Name: "gentle-ai"},
			profile:       system.PlatformProfile{OS: "darwin", PackageManager: "brew"},
			brewInstalled: true,
			want:          "brew upgrade gentle-ai",
		},
		{
			name:    "gentle-ai macOS non-brew",
			tool:    ToolInfo{Name: "gentle-ai"},
			profile: system.PlatformProfile{OS: "darwin", PackageManager: "brew"},
			want:    "gentle-ai upgrade (downloads pre-built binary)",
		},
		{
			name:    "gentle-ai linux",
			tool:    ToolInfo{Name: "gentle-ai"},
			profile: system.PlatformProfile{OS: "linux", PackageManager: "apt"},
			want:    "curl -fsSL https://raw.githubusercontent.com/Gentleman-Programming/gentle-ai/main/scripts/install.sh | bash",
		},
		{
			name:    "gentle-ai windows",
			tool:    ToolInfo{Name: "gentle-ai"},
			profile: system.PlatformProfile{OS: "windows", PackageManager: "winget"},
			want:    "Windows binary distribution and Scoop are temporarily unavailable until publicly trusted Authenticode signing is enforced. Source installation requires an exact stable release tag; rerun the update check.",
		},
		{
			name:          "engram macOS brew-owned",
			tool:          ToolInfo{Name: "engram"},
			profile:       system.PlatformProfile{OS: "darwin", PackageManager: "brew"},
			brewInstalled: true,
			want:          "brew upgrade engram",
		},
		{
			name:    "engram macOS non-brew",
			tool:    ToolInfo{Name: "engram"},
			profile: system.PlatformProfile{OS: "darwin", PackageManager: "brew"},
			want:    "gentle-ai upgrade (downloads pre-built binary)",
		},
		{
			name:    "engram linux",
			tool:    ToolInfo{Name: "engram"},
			profile: system.PlatformProfile{OS: "linux", PackageManager: "apt"},
			want:    "gentle-ai upgrade (downloads pre-built binary)",
		},
		{
			name:    "engram windows",
			tool:    ToolInfo{Name: "engram"},
			profile: system.PlatformProfile{OS: "windows", PackageManager: "winget"},
			want:    "gentle-ai upgrade (downloads pre-built binary)",
		},
		{
			name:          "gga macOS brew-owned",
			tool:          ToolInfo{Name: "gga"},
			profile:       system.PlatformProfile{OS: "darwin", PackageManager: "brew"},
			brewInstalled: true,
			want:          "brew upgrade gga",
		},
		{
			name:    "gga macOS non-brew",
			tool:    ToolInfo{Name: "gga"},
			profile: system.PlatformProfile{OS: "darwin", PackageManager: "brew"},
			want:    "See https://github.com/Gentleman-Programming/gentleman-guardian-angel",
		},
		{
			name:    "gga linux",
			tool:    ToolInfo{Name: "gga"},
			profile: system.PlatformProfile{OS: "linux", PackageManager: "apt"},
			want:    "See https://github.com/Gentleman-Programming/gentleman-guardian-angel",
		},
		{
			name:    "unknown tool",
			tool:    ToolInfo{Name: "unknown"},
			profile: system.PlatformProfile{OS: "darwin", PackageManager: "brew"},
			want:    "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			homebrewPackageInstalled = func(toolName string) bool {
				return toolName == tc.tool.Name && tc.brewInstalled
			}

			got := updateHint(tc.tool, tc.profile)
			if got != tc.want {
				t.Fatalf("updateHint(%q, %q) = %q, want %q", tc.tool.Name, tc.profile.OS, got, tc.want)
			}
		})
	}
}

func TestHomebrewPackageInstalledWithRequiresActiveBrewPath(t *testing.T) {
	brewPrefix := filepath.Join(t.TempDir(), "opt", "gentle-ai")
	brewBin := filepath.Join(brewPrefix, "bin", "gentle-ai")
	nonBrewBin := filepath.Join(t.TempDir(), "gentle-ai")

	run := func(name string, args ...string) *exec.Cmd {
		if name != "brew" {
			return mockCmd("false")
		}
		if len(args) >= 3 && args[0] == "list" && args[1] == "--formula" && args[2] == "gentle-ai" {
			return mockCmd("true")
		}
		if len(args) == 2 && args[0] == "--prefix" && args[1] == "gentle-ai" {
			return mockCmd("echo", brewPrefix)
		}
		return mockCmd("false")
	}

	if !homebrewPackageInstalledWith(run, func(string) (string, error) { return brewBin, nil }, "gentle-ai") {
		t.Fatal("expected brew-owned active path to be treated as Homebrew installed")
	}
	if homebrewPackageInstalledWith(run, func(string) (string, error) { return nonBrewBin, nil }, "gentle-ai") {
		t.Fatal("expected shadowing non-brew active path to avoid Homebrew")
	}
	if homebrewPackageInstalledWith(func(string, ...string) *exec.Cmd { return mockCmd("false") }, func(string) (string, error) { return brewBin, nil }, "gentle-ai") {
		t.Fatal("expected brew list failure to avoid Homebrew")
	}
	if homebrewPackageInstalledWith(func(string, ...string) *exec.Cmd { return mockCmd("true") }, func(string) (string, error) { return "", fmt.Errorf("not found") }, "gentle-ai") {
		t.Fatal("expected active path lookup failure to avoid Homebrew")
	}
}

// --- TestVersionComparison ---

func TestVersionComparison(t *testing.T) {
	tests := []struct {
		name   string
		local  string
		remote string
		want   UpdateStatus
	}{
		{name: "equal", local: "1.2.3", remote: "1.2.3", want: UpToDate},
		{name: "local newer major", local: "2.0.0", remote: "1.9.9", want: UpToDate},
		{name: "local newer minor", local: "1.3.0", remote: "1.2.9", want: UpToDate},
		{name: "local newer patch", local: "1.2.4", remote: "1.2.3", want: UpToDate},
		{name: "remote newer major", local: "1.0.0", remote: "2.0.0", want: UpdateAvailable},
		{name: "remote newer minor", local: "1.2.0", remote: "1.3.0", want: UpdateAvailable},
		{name: "remote newer patch", local: "1.2.3", remote: "1.2.4", want: UpdateAvailable},
		{name: "missing patch local", local: "1.2", remote: "1.2.1", want: UpdateAvailable},
		{name: "missing patch remote", local: "1.2.1", remote: "1.2", want: UpToDate},
		{name: "both missing patch equal", local: "1.2", remote: "1.2", want: UpToDate},
		{name: "zeros", local: "0.0.0", remote: "0.0.0", want: UpToDate},
		{name: "zero vs nonzero", local: "0.0.0", remote: "0.0.1", want: UpdateAvailable},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := compareVersions(tc.local, tc.remote)
			if got != tc.want {
				t.Fatalf("compareVersions(%q, %q) = %q, want %q", tc.local, tc.remote, got, tc.want)
			}
		})
	}
}

func TestNormalizeVersion(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want string
	}{
		{name: "with v prefix", raw: "v1.2.3", want: "1.2.3"},
		{name: "without prefix", raw: "1.2.3", want: "1.2.3"},
		{name: "with spaces", raw: "  v1.2.3  ", want: "1.2.3"},
		{name: "two parts", raw: "v1.2", want: "1.2"},
		{name: "dev", raw: "dev", want: "dev"},
		{name: "empty", raw: "", want: ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := normalizeVersion(tc.raw)
			if got != tc.want {
				t.Fatalf("normalizeVersion(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

func TestIsSemver(t *testing.T) {
	tests := []struct {
		version string
		want    bool
	}{
		{"1.2.3", true},
		{"1.2", true},
		{"0.0.0", true},
		{"dev", false},
		{"", false},
		{"abc", false},
	}

	for _, tc := range tests {
		t.Run(tc.version, func(t *testing.T) {
			got := isSemver(tc.version)
			if got != tc.want {
				t.Fatalf("isSemver(%q) = %v, want %v", tc.version, got, tc.want)
			}
		})
	}
}

func TestParseVersionParts(t *testing.T) {
	tests := []struct {
		name    string
		version string
		want    [3]int
	}{
		{name: "full semver", version: "1.2.3", want: [3]int{1, 2, 3}},
		{name: "two parts", version: "1.2", want: [3]int{1, 2, 0}},
		{name: "one part", version: "1", want: [3]int{1, 0, 0}},
		{name: "empty", version: "", want: [3]int{0, 0, 0}},
		{name: "non-numeric", version: "abc.def", want: [3]int{0, 0, 0}},
		{name: "large numbers", version: "100.200.300", want: [3]int{100, 200, 300}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := parseVersionParts(tc.version)
			if got != tc.want {
				t.Fatalf("parseVersionParts(%q) = %v, want %v", tc.version, got, tc.want)
			}
		})
	}
}

func TestParseVersionFromOutput(t *testing.T) {
	tests := []struct {
		name   string
		output string
		want   string
	}{
		{name: "engram v0.3.2", output: "engram v0.3.2", want: "0.3.2"},
		{name: "gga 1.0.0", output: "gga version 1.0.0", want: "1.0.0"},
		{name: "bare version", output: "2.1.0", want: "2.1.0"},
		{name: "no version", output: "no version info here", want: ""},
		{name: "empty", output: "", want: ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := parseVersionFromOutput(tc.output)
			if got != tc.want {
				t.Fatalf("parseVersionFromOutput(%q) = %q, want %q", tc.output, got, tc.want)
			}
		})
	}
}

// TestRegistryContents verifies the registry has all expected tools.
func TestRegistryContents(t *testing.T) {
	if len(Tools) != 3 {
		t.Fatalf("len(Tools) = %d, want 3", len(Tools))
	}

	expected := map[string]struct {
		owner string
		repo  string
	}{
		"gentle-ai": {owner: "Gentleman-Programming", repo: "gentle-ai"},
		"engram":    {owner: "Gentleman-Programming", repo: "engram"},
		"gga":       {owner: "Gentleman-Programming", repo: "gentleman-guardian-angel"},
	}

	for _, tool := range Tools {
		exp, ok := expected[tool.Name]
		if !ok {
			t.Fatalf("unexpected tool in registry: %q", tool.Name)
		}
		if tool.Owner != exp.owner {
			t.Fatalf("tool %q Owner = %q, want %q", tool.Name, tool.Owner, exp.owner)
		}
		if tool.Repo != exp.repo {
			t.Fatalf("tool %q Repo = %q, want %q", tool.Name, tool.Repo, exp.repo)
		}
	}

	// gentle-ai must have nil DetectCmd.
	if Tools[0].DetectCmd != nil {
		t.Fatalf("gentle-ai DetectCmd should be nil")
	}

	// engram and gga must have non-nil DetectCmd.
	if Tools[1].DetectCmd == nil {
		t.Fatalf("engram DetectCmd should not be nil")
	}
	if Tools[1].ReleaseTagPattern != `^v[0-9]+\.[0-9]+\.[0-9]+$` {
		t.Fatalf("engram ReleaseTagPattern = %q, want binary v* channel pattern", Tools[1].ReleaseTagPattern)
	}
	if Tools[2].DetectCmd == nil {
		t.Fatalf("gga DetectCmd should not be nil")
	}
}

// TestCheckAll_DevVersion verifies that "dev" build version results in DevBuild
// (not VersionUnknown — dev is a well-known sentinel for source-built binaries).
func TestCheckAll_DevVersion(t *testing.T) {
	mockNoHomebrew(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		json.NewEncoder(w).Encode(githubRelease{TagName: "v1.0.0"})
	}))
	defer server.Close()

	origClient := httpClient
	origLookPath := lookPath
	origExecCommand := execCommand

	// Override only the first tool (gentle-ai) by running CheckAll with "dev".
	origTools := Tools
	t.Cleanup(func() {
		httpClient = origClient
		lookPath = origLookPath
		execCommand = origExecCommand
		Tools = origTools
	})

	httpClient = server.Client()
	httpClient.Transport = &testTransport{server: server}

	// Restrict to just gentle-ai to isolate the test.
	Tools = []ToolInfo{Tools[0]}

	lookPath = func(string) (string, error) { return "", fmt.Errorf("not found") }
	execCommand = func(name string, args ...string) *exec.Cmd { return mockCmd("false") }

	profile := system.PlatformProfile{OS: "darwin", PackageManager: "brew", Supported: true}
	results := CheckAll(context.Background(), "dev", profile)

	if len(results) != 1 {
		t.Fatalf("len(results) = %d, want 1", len(results))
	}

	// The spec requires: "dev" build MUST be reported as DevBuild, not VersionUnknown.
	if results[0].Status != DevBuild {
		t.Fatalf("gentle-ai dev status = %q, want %q", results[0].Status, DevBuild)
	}
}

// --- TestCheckFiltered ---

// TestCheckFiltered verifies that CheckFiltered restricts results to the named tools
// and that the dev-build sentinel causes gentle-ai to be reported as DevBuild.
func TestCheckFiltered_SubsetOfTools(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		json.NewEncoder(w).Encode(githubRelease{TagName: "v1.0.0", HTMLURL: "https://github.com/example/repo/releases/tag/v1.0.0"})
	}))
	defer server.Close()

	origClient := httpClient
	origLookPath := lookPath
	origExecCommand := execCommand
	t.Cleanup(func() {
		httpClient = origClient
		lookPath = origLookPath
		execCommand = origExecCommand
	})

	httpClient = server.Client()
	httpClient.Transport = &testTransport{server: server}
	lookPath = func(name string) (string, error) {
		if name == "engram" {
			return "/usr/local/bin/engram", nil
		}
		return "", fmt.Errorf("not found")
	}
	execCommand = func(name string, args ...string) *exec.Cmd {
		if name == "engram" {
			return mockCmd("echo", "engram v0.9.9")
		}
		return mockCmd("false")
	}

	profile := system.PlatformProfile{OS: "darwin", PackageManager: "brew", Supported: true}

	// Request only "engram" — should return exactly 1 result.
	results := CheckFiltered(context.Background(), "1.0.0", profile, []string{"engram"})
	if len(results) != 1 {
		t.Fatalf("CheckFiltered(engram) len = %d, want 1", len(results))
	}
	if results[0].Tool.Name != "engram" {
		t.Fatalf("CheckFiltered(engram) tool = %q, want %q", results[0].Tool.Name, "engram")
	}
}

// TestCheckFiltered_EmptyFilter verifies that an empty filter returns all tools (same as CheckAll).
func TestCheckFiltered_EmptyFilter(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		json.NewEncoder(w).Encode(githubRelease{TagName: "v1.0.0"})
	}))
	defer server.Close()

	origClient := httpClient
	origLookPath := lookPath
	origExecCommand := execCommand
	t.Cleanup(func() {
		httpClient = origClient
		lookPath = origLookPath
		execCommand = origExecCommand
	})

	httpClient = server.Client()
	httpClient.Transport = &testTransport{server: server}
	lookPath = func(string) (string, error) { return "", fmt.Errorf("not found") }
	execCommand = func(name string, args ...string) *exec.Cmd { return mockCmd("false") }

	profile := system.PlatformProfile{OS: "darwin", PackageManager: "brew", Supported: true}

	// nil filter → all tools (same as CheckAll).
	results := CheckFiltered(context.Background(), "1.0.0", profile, nil)
	if len(results) != len(Tools) {
		t.Fatalf("CheckFiltered(nil) len = %d, want %d", len(results), len(Tools))
	}
}

// TestCheckFiltered_UnknownToolIgnored verifies that requesting an unknown tool name is
// silently skipped without panicking or returning garbage results.
func TestCheckFiltered_UnknownToolIgnored(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		json.NewEncoder(w).Encode(githubRelease{TagName: "v1.0.0"})
	}))
	defer server.Close()

	origClient := httpClient
	origLookPath := lookPath
	origExecCommand := execCommand
	t.Cleanup(func() {
		httpClient = origClient
		lookPath = origLookPath
		execCommand = origExecCommand
	})

	httpClient = server.Client()
	httpClient.Transport = &testTransport{server: server}
	lookPath = func(string) (string, error) { return "", fmt.Errorf("not found") }
	execCommand = func(name string, args ...string) *exec.Cmd { return mockCmd("false") }

	profile := system.PlatformProfile{OS: "darwin", PackageManager: "brew", Supported: true}

	results := CheckFiltered(context.Background(), "1.0.0", profile, []string{"no-such-tool"})
	if len(results) != 0 {
		t.Fatalf("CheckFiltered(no-such-tool) len = %d, want 0", len(results))
	}
}

// TestCheckFiltered_DevBuildSemanticsForGentleAI verifies the design requirement:
// when the running gentle-ai binary reports version "dev", it is identified as a
// DevBuild and NOT reported as UpdateAvailable or VersionUnknown.
//
// The spec says:
//   - Dev build MUST be reported as development-build semantic
//   - gentle-ai self-upgrade is skipped while engram/gga remain eligible
func TestCheckFiltered_DevBuildSemanticsForGentleAI(t *testing.T) {
	mockNoHomebrew(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		json.NewEncoder(w).Encode(githubRelease{TagName: "v9.9.9"})
	}))
	defer server.Close()

	origClient := httpClient
	origLookPath := lookPath
	origExecCommand := execCommand
	origTools := Tools
	t.Cleanup(func() {
		httpClient = origClient
		lookPath = origLookPath
		execCommand = origExecCommand
		Tools = origTools
	})

	httpClient = server.Client()
	httpClient.Transport = &testTransport{server: server}
	lookPath = func(string) (string, error) { return "", fmt.Errorf("not found") }
	execCommand = func(name string, args ...string) *exec.Cmd { return mockCmd("false") }
	Tools = []ToolInfo{Tools[0]} // gentle-ai only

	profile := system.PlatformProfile{OS: "darwin", PackageManager: "brew", Supported: true}

	results := CheckFiltered(context.Background(), "dev", profile, nil)
	if len(results) != 1 {
		t.Fatalf("len = %d, want 1", len(results))
	}

	r := results[0]
	if r.Tool.Name != "gentle-ai" {
		t.Fatalf("tool = %q, want gentle-ai", r.Tool.Name)
	}

	// Dev build should be reported as DevBuild status, not VersionUnknown or UpdateAvailable.
	if r.Status != DevBuild {
		t.Fatalf("dev status = %q, want DevBuild; ensure DevBuild status is used for dev version builds", r.Status)
	}
}

// TestCheckFiltered_DevBuildSkipNotEligible verifies that in a mixed run,
// gentle-ai with "dev" version gets DevBuild while engram with a real version stays eligible.
func TestCheckFiltered_DevBuildSkipNotEligible(t *testing.T) {
	mockNoHomebrew(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)

		path := r.URL.Path
		var release githubRelease
		switch {
		case contains(path, "gentle-ai"):
			release = githubRelease{TagName: "v9.9.9"}
		case contains(path, "engram"):
			release = githubRelease{TagName: "v2.0.0"}
		default:
			release = githubRelease{TagName: "v1.0.0"}
		}
		json.NewEncoder(w).Encode(release)
	}))
	defer server.Close()

	origClient := httpClient
	origLookPath := lookPath
	origExecCommand := execCommand
	origTools := Tools
	t.Cleanup(func() {
		httpClient = origClient
		lookPath = origLookPath
		execCommand = origExecCommand
		Tools = origTools
	})

	httpClient = server.Client()
	httpClient.Transport = &testTransport{server: server}

	// engram is installed at v1.0.0
	lookPath = func(name string) (string, error) {
		if name == "engram" {
			return "/usr/local/bin/engram", nil
		}
		return "", fmt.Errorf("not found")
	}
	execCommand = func(name string, args ...string) *exec.Cmd {
		if name == "engram" {
			return mockCmd("echo", "engram v1.0.0")
		}
		return mockCmd("false")
	}
	// Only gentle-ai and engram for this test
	Tools = []ToolInfo{Tools[0], Tools[1]}

	profile := system.PlatformProfile{OS: "darwin", PackageManager: "brew", Supported: true}

	results := CheckFiltered(context.Background(), "dev", profile, nil)
	if len(results) != 2 {
		t.Fatalf("len = %d, want 2", len(results))
	}

	// gentle-ai should be DevBuild
	if results[0].Status != DevBuild {
		t.Fatalf("gentle-ai status = %q, want DevBuild", results[0].Status)
	}

	// engram should be UpdateAvailable (1.0.0 < 2.0.0)
	if results[1].Status != UpdateAvailable {
		t.Fatalf("engram status = %q, want UpdateAvailable", results[1].Status)
	}
}

// TestNoUpdatesPath verifies CheckFiltered returns correct statuses when nothing needs updating.
func TestNoUpdatesPath(t *testing.T) {
	mockNoHomebrew(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("LOCALAPPDATA", filepath.Join(home, "local"))
	originalStat := osStat
	t.Cleanup(func() { osStat = originalStat })
	// An absent PATH entry must not discover a real fallback installation,
	// especially a .ps1 shim that bypasses execCommand through PowerShell.
	osStat = func(string) (os.FileInfo, error) { return nil, os.ErrNotExist }
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)

		path := r.URL.Path
		var release githubRelease
		switch {
		case contains(path, "engram"):
			release = githubRelease{TagName: "v0.3.2"}
		case contains(path, "gentleman-guardian-angel"):
			release = githubRelease{TagName: "v1.0.0"}
		default:
			release = githubRelease{TagName: "v1.0.0"}
		}
		json.NewEncoder(w).Encode(release)
	}))
	defer server.Close()

	origClient := httpClient
	origLookPath := lookPath
	origExecCommand := execCommand
	origTools := Tools
	origOsStat := osStat
	origRunPowerShell := runPowerShell
	t.Cleanup(func() {
		httpClient = origClient
		lookPath = origLookPath
		execCommand = origExecCommand
		Tools = origTools
		osStat = origOsStat
		runPowerShell = origRunPowerShell
	})

	httpClient = server.Client()
	httpClient.Transport = &testTransport{server: server}

	// Absence includes fallback locations, not just PATH. Never let a local
	// GGA PowerShell shim escape the command fixture and run on the host.
	osStat = func(string) (os.FileInfo, error) { return nil, os.ErrNotExist }
	runPowerShell = func(context.Context, ...string) ([]byte, error) {
		t.Error("absent-tool detection must not execute PowerShell")
		return nil, fmt.Errorf("unexpected PowerShell execution")
	}

	// engram is at v0.3.2 (same as remote), gga is not installed
	lookPath = func(name string) (string, error) {
		if name == "engram" {
			return "/usr/local/bin/engram", nil
		}
		return "", fmt.Errorf("not found")
	}
	execCommand = func(name string, args ...string) *exec.Cmd {
		if name == "engram" {
			return mockCmd("echo", "engram v0.3.2")
		}
		return mockCmd("false")
	}
	// Only engram and gga for this test (skip gentle-ai to avoid dev-build behavior)
	Tools = []ToolInfo{Tools[1], Tools[2]}

	profile := system.PlatformProfile{OS: "darwin", PackageManager: "brew", Supported: true}

	results := CheckFiltered(context.Background(), "1.0.0", profile, nil)
	if len(results) != 2 {
		t.Fatalf("len = %d, want 2", len(results))
	}

	// engram: up to date
	if results[0].Status != UpToDate {
		t.Fatalf("engram status = %q, want UpToDate", results[0].Status)
	}

	// gga: not installed
	if results[1].Status != NotInstalled {
		t.Fatalf("gga status = %q, want NotInstalled", results[1].Status)
	}
}

// --- TestEngramHintNoBrew ---

// TestEngramHintNoBrew verifies that on non-brew platforms, engramHint
// no longer returns "go install..." — it should reflect binary download.
// This is the regression test for issue #160.
func TestEngramHintNoBrew(t *testing.T) {
	tests := []struct {
		name    string
		profile system.PlatformProfile
	}{
		{
			name:    "linux apt",
			profile: system.PlatformProfile{OS: "linux", PackageManager: "apt"},
		},
		{
			name:    "windows winget",
			profile: system.PlatformProfile{OS: "windows", PackageManager: "winget"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tool := ToolInfo{Name: "engram"}
			got := updateHint(tool, tc.profile)

			// Must NOT contain "go install".
			if contains(got, "go install") {
				t.Errorf("engramHint for non-brew should NOT contain 'go install', got %q", got)
			}

			// Must NOT be empty (should have some actionable hint).
			if got == "" {
				t.Errorf("engramHint for non-brew should not be empty")
			}
		})
	}
}

// TestInstallMethodFieldsOnRegistry verifies that InstallMethod is set on all tools.
func TestInstallMethodFieldsOnRegistry(t *testing.T) {
	for _, tool := range Tools {
		if tool.InstallMethod == "" {
			t.Errorf("tool %q has empty InstallMethod — must be set", tool.Name)
		}
	}

	// engram: uses binary download (not go-install) — GoImportPath must be empty.
	for _, tool := range Tools {
		switch tool.Name {
		case "engram":
			if tool.InstallMethod != InstallBinary {
				t.Errorf("engram InstallMethod = %q, want %q", tool.InstallMethod, InstallBinary)
			}
			if tool.GoImportPath != "" {
				t.Errorf("engram GoImportPath should be empty (binary download, not go-install), got %q", tool.GoImportPath)
			}
		}
	}
}

func TestBuildExecCmd_Ps1UsesPoershellFile(t *testing.T) {
	ps1Path := `C:\Users\test\bin\gga.ps1`

	gotBin, gotArgs := buildExecCmd(ps1Path, []string{"--version"})

	if gotBin == ps1Path {
		t.Fatalf("buildExecCmd returned the .ps1 path as argv[0]: %q — "+
			"exec.Command cannot launch .ps1 directly on Windows (CreateProcess rejects non-PE images). "+
			"Must be wrapped via the PowerShell resolver.", gotBin)
	}

	wantArgs := []string{"-NoProfile", "-File", ps1Path, "--version"}
	if len(gotArgs) != len(wantArgs) {
		t.Fatalf("buildExecCmd args len = %d, want %d; args = %v", len(gotArgs), len(wantArgs), gotArgs)
	}
	for i, want := range wantArgs {
		if gotArgs[i] != want {
			t.Fatalf("buildExecCmd args[%d] = %q, want %q; full args = %v", i, gotArgs[i], want, gotArgs)
		}
	}
}

func TestBuildExecCmd_NonPs1Passthrough(t *testing.T) {
	cases := []struct {
		binary string
		args   []string
	}{
		{"/usr/local/bin/engram", []string{"version"}},
		{`C:\Users\user\AppData\Local\engram\bin\engram.exe`, []string{"version"}},
		{"/home/user/.local/bin/gga", []string{"--version"}},
	}

	for _, c := range cases {
		gotBin, gotArgs := buildExecCmd(c.binary, c.args)
		if gotBin != c.binary {
			t.Errorf("buildExecCmd(%q) binary = %q, want passthrough %q", c.binary, gotBin, c.binary)
		}
		if len(gotArgs) != len(c.args) {
			t.Errorf("buildExecCmd(%q) args = %v, want %v", c.binary, gotArgs, c.args)
			continue
		}
		for i := range c.args {
			if gotArgs[i] != c.args[i] {
				t.Errorf("buildExecCmd(%q) args[%d] = %q, want %q", c.binary, i, gotArgs[i], c.args[i])
			}
		}
	}
}

// TestDetectInstalledVersionPs1FallbackInvokesViaPowershell verifies the full
// integration path: when LookPath fails for gga, the fallback finds a .ps1
// file on disk and dispatches it through the central PowerShell resolver.
func TestDetectInstalledVersionPs1FallbackInvokesViaPowershell(t *testing.T) {
	tmpDir := t.TempDir()
	ps1Path := filepath.Join(tmpDir, "gga.ps1")
	if err := os.WriteFile(ps1Path, []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}

	tool := ToolInfo{
		Name:      "gga",
		DetectCmd: []string{"gga", "--version"},
		FallbackPaths: func(homeDir, localAppData string) []string {
			return []string{ps1Path}
		},
	}

	origLookPath := lookPath
	origExecCommand := execCommand
	origRunPowerShell := runPowerShell
	origOsStat := osStat
	origUserHomeDir := userHomeDir
	t.Cleanup(func() {
		lookPath = origLookPath
		execCommand = origExecCommand
		runPowerShell = origRunPowerShell
		osStat = origOsStat
		userHomeDir = origUserHomeDir
	})

	// Simulate stale PATH: gga not found via LookPath.
	lookPath = func(string) (string, error) { return "", fmt.Errorf("not found") }
	osStat = os.Stat // real stat so the .ps1 file is found
	userHomeDir = func() (string, error) { return t.TempDir(), nil }

	// Capture the command planned for the PowerShell runner.
	var capturedBinary string
	var capturedArgs []string
	runPowerShell = func(_ context.Context, args ...string) ([]byte, error) {
		capturedBinary = powerShellCommand
		capturedArgs = append([]string{}, args...)
		return []byte("gga 1.2.3"), nil
	}

	got := detectInstalledVersion(context.Background(), tool, "")

	// Primary assertion: the binary must NOT be the .ps1 path itself.
	if capturedBinary == ps1Path {
		t.Fatalf("PowerShell runner received the .ps1 path as the executable (%q)", capturedBinary)
	}

	// The first arg must be -NoProfile (PowerShell wrapping).
	if len(capturedArgs) == 0 || capturedArgs[0] != "-NoProfile" {
		t.Fatalf("PowerShell args[0] = %q, want \"-NoProfile\"; full args = %v", func() string {
			if len(capturedArgs) > 0 {
				return capturedArgs[0]
			}
			return "(empty)"
		}(), capturedArgs)
	}

	// The -File flag must point to the .ps1 path.
	if len(capturedArgs) < 3 || capturedArgs[1] != "-File" || capturedArgs[2] != ps1Path {
		t.Fatalf("expected args [-NoProfile, -File, %q, ...], got %v", ps1Path, capturedArgs)
	}

	// The version must still be extracted from output.
	if got != "1.2.3" {
		t.Fatalf("detectInstalledVersion() = %q, want \"1.2.3\"", got)
	}
}

// --- helpers ---

func unsetUpdateChannelEnv(t *testing.T) {
	t.Helper()

	oldValue, hadValue := os.LookupEnv("GENTLE_AI_CHANNEL")
	if err := os.Unsetenv("GENTLE_AI_CHANNEL"); err != nil {
		t.Fatalf("unset GENTLE_AI_CHANNEL: %v", err)
	}
	t.Cleanup(func() {
		if hadValue {
			if err := os.Setenv("GENTLE_AI_CHANNEL", oldValue); err != nil {
				t.Fatalf("restore GENTLE_AI_CHANNEL: %v", err)
			}
			return
		}
		if err := os.Unsetenv("GENTLE_AI_CHANNEL"); err != nil {
			t.Fatalf("restore unset GENTLE_AI_CHANNEL: %v", err)
		}
	})
}

// simulateStrayForeignRequest sends the exact request shape issue #2483
// observed landing on this package's test servers during overlapping suite
// runs on one machine: a bare `GET /` from a foreign process whose closed
// httptest server's ephemeral port was reused by ours. Handlers must
// tolerate such strays (reply 404, never t.Fatalf, which is also undefined
// behavior off the test goroutine); only the code under test's own requests
// and the test's main-goroutine assertions may decide the outcome.
func simulateStrayForeignRequest(t *testing.T, server *httptest.Server) {
	t.Helper()
	resp, err := http.Get(server.URL)
	if err != nil {
		t.Fatalf("stray probe request: %v", err)
	}
	resp.Body.Close()
}

// testTransport redirects all requests to the test server.
type testTransport struct {
	server          *httptest.Server
	module          string
	rawStatus       int
	forwardRaw      bool
	moduleRequested *atomic.Bool
}

func (tt *testTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	// Existing beta fixtures have a v3 go.mod at each checked commit.
	// Explicit target-metadata tests use their own handler to override it.
	if !tt.forwardRaw && strings.HasPrefix(req.URL.Path, "/Gentleman-Programming/gentle-ai/") && strings.HasSuffix(req.URL.Path, "/go.mod") {
		if tt.moduleRequested != nil {
			tt.moduleRequested.Store(true)
		}
		if tt.rawStatus != 0 {
			return &http.Response{StatusCode: tt.rawStatus, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header), Request: req}, nil
		}
		module := tt.module
		if module == "" {
			module = "github.com/gentleman-programming/gentle-ai/v3"
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("module " + module + "\n")), Header: make(http.Header), Request: req}, nil
	}
	// Rewrite the request URL to point at the test server, preserving the path.
	req.URL.Scheme = "http"
	req.URL.Host = tt.server.Listener.Addr().String()
	return http.DefaultTransport.RoundTrip(req)
}

func assertResult(t *testing.T, r UpdateResult, wantName string, wantStatus UpdateStatus, wantInstalled, wantLatest string) {
	t.Helper()

	if r.Tool.Name != wantName {
		t.Fatalf("tool name = %q, want %q", r.Tool.Name, wantName)
	}
	if r.Status != wantStatus {
		t.Fatalf("%s status = %q, want %q (installed=%q, latest=%q, err=%v)",
			wantName, r.Status, wantStatus, r.InstalledVersion, r.LatestVersion, r.Err)
	}
	if r.InstalledVersion != wantInstalled {
		t.Fatalf("%s InstalledVersion = %q, want %q", wantName, r.InstalledVersion, wantInstalled)
	}
	if r.LatestVersion != wantLatest {
		t.Fatalf("%s LatestVersion = %q, want %q", wantName, r.LatestVersion, wantLatest)
	}
}

func contains(s, sub string) bool {
	for i := 0; i <= len(s)-len(sub); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func mockCmd(name string, args ...string) *exec.Cmd {
	if runtime.GOOS == "windows" {
		if name == "echo" {
			return exec.Command("cmd", "/c", "echo "+strings.Join(args, " "))
		}
		if name == "true" {
			return exec.Command("cmd", "/c", "exit 0")
		}
		if name == "false" {
			return exec.Command("cmd", "/c", "exit 1")
		}
	}
	return exec.Command(name, args...)
}

// GitHub's API answers 403 to whole networks once its anonymous quota is spent.
// The public page still says which is the latest release, for each tool's channel.
func TestFetchLatestReleaseForToolSurvivesGitHubAPIRateLimit(t *testing.T) {
	origClient := httpClient
	t.Cleanup(func() { httpClient = origClient })
	const page = "https://github.com/o/r/releases/tag/"
	tests := []struct {
		name, pattern, tag string
		wantErr            bool
	}{
		{"any release", "", "v1.2.3", false},
		{"its channel's release", `^v[0-9]+\.[0-9]+\.[0-9]+$`, "v1.2.3", false},
		{"another channel's release", `^v[0-9]+\.[0-9]+\.[0-9]+$`, "pi-v1.2.3", true},
		{"no redirect", "", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/o/r/releases/latest" && tt.tag != "" {
					http.Redirect(w, r, page+tt.tag, http.StatusFound)
					return
				}
				w.WriteHeader(http.StatusForbidden)
			}))
			defer server.Close()
			httpClient = server.Client()
			httpClient.Transport = &testTransport{server: server}

			release, err := fetchLatestReleaseForTool(context.Background(), ToolInfo{Owner: "o", Repo: "r", ReleaseTagPattern: tt.pattern})
			if tt.wantErr {
				if err == nil || !strings.Contains(err.Error(), "rate limit") {
					t.Fatalf("release = %+v, error = %v; want the API's own error", release, err)
				}
				return
			}
			if err != nil || release.TagName != tt.tag || release.HTMLURL != page+tt.tag {
				t.Fatalf("release = %+v, error = %v", release, err)
			}
		})
	}
}
