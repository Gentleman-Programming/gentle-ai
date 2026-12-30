package update

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// httpClient is the HTTP client used for GitHub API calls.
// Package-level var for testability (swap in tests via t.Cleanup).
var httpClient = &http.Client{Timeout: 5 * time.Second}

// ghLookPath is exec.LookPath for "gh". Package-level for testability.
var ghLookPath = exec.LookPath

// githubRelease represents the subset of GitHub's release response we need.
type githubRelease struct {
	TagName    string `json:"tag_name"`
	HTMLURL    string `json:"html_url"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
}

type githubCommit struct {
	SHA     string `json:"sha"`
	HTMLURL string `json:"html_url"`
	// Commit carries the committer date so the beta main-head check can tell
	// whether a local pseudo-version build is already ahead of the fetched
	// commit instead of offering every prefix mismatch as an update.
	Commit struct {
		Committer struct {
			Date time.Time `json:"date"`
		} `json:"committer"`
	} `json:"commit"`
}

// resolveGitHubToken returns a GitHub token for API auth, trying in order:
// 1. GITHUB_TOKEN env var
// 2. GH_TOKEN env var (gh CLI convention)
// 3. `gh auth token` CLI output (if gh is available)
// Returns empty string if neither is available.
func resolveGitHubToken() string {
	if token := strings.TrimSpace(os.Getenv("GITHUB_TOKEN")); token != "" {
		return token
	}
	if token := strings.TrimSpace(os.Getenv("GH_TOKEN")); token != "" {
		return token
	}
	if ghPath, err := ghLookPath("gh"); err == nil {
		var out bytes.Buffer
		cmd := exec.Command(ghPath, "auth", "token")
		cmd.Stdout = &out
		if err := cmd.Run(); err == nil {
			if token := strings.TrimSpace(out.String()); token != "" {
				return token
			}
		}
	}
	return ""
}

// fetchLatestRelease fetches the latest release from a GitHub repository.
// Supports optional GITHUB_TOKEN/GH_TOKEN env vars or `gh auth token` to avoid rate limits.
func fetchLatestRelease(ctx context.Context, owner, repo string) (githubRelease, error) {
	url := fmt.Sprintf("https://api.github.com/repos/%s/%s/releases/latest", owner, repo)

	resp, err := doGitHubRequest(ctx, url)
	if err != nil {
		return githubRelease{}, err
	}
	defer resp.Body.Close()

	if err := checkGitHubResponse(resp, owner, repo); err != nil {
		return githubRelease{}, err
	}

	var release githubRelease
	if err := json.NewDecoder(resp.Body).Decode(&release); err != nil {
		return githubRelease{}, fmt.Errorf("decode github release: %w", err)
	}

	return release, nil
}

// latestReleaseFromRedirect reads the latest release from where its public page
// redirects to. Unlike the API, it has no anonymous quota shared by everyone on
// the same network.
func latestReleaseFromRedirect(ctx context.Context, owner, repo string) (githubRelease, bool) {
	page := fmt.Sprintf("https://github.com/%s/%s/releases/latest", owner, repo)
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, page, nil)
	if err != nil {
		return githubRelease{}, false
	}
	client := *httpClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return githubRelease{}, false
	}
	defer resp.Body.Close()
	location := resp.Header.Get("Location")
	_, tag, _ := strings.Cut(location, "/releases/tag/")
	return githubRelease{TagName: tag, HTMLURL: location}, tag != ""
}

func fetchMainCommit(ctx context.Context, owner, repo string) (githubCommit, error) {
	return fetchCommit(ctx, owner, repo, "main")
}

func fetchCommit(ctx context.Context, owner, repo, ref string) (githubCommit, error) {
	endpoint := fmt.Sprintf("https://api.github.com/repos/%s/%s/commits/%s", owner, repo, url.PathEscape(ref))

	resp, err := doGitHubRequest(ctx, endpoint)
	if err != nil {
		return githubCommit{}, err
	}
	defer resp.Body.Close()

	if err := checkGitHubResponse(resp, owner, repo); err != nil {
		return githubCommit{}, err
	}

	var commit githubCommit
	if err := json.NewDecoder(resp.Body).Decode(&commit); err != nil {
		return githubCommit{}, fmt.Errorf("decode github commit: %w", err)
	}
	return commit, nil
}

type githubCommitComparison struct {
	Status   string `json:"status"`
	AheadBy  int    `json:"ahead_by"`
	BehindBy *int   `json:"behind_by"`
}

// compareCommits compares already resolved commit SHAs, not moving refs.
func compareCommits(ctx context.Context, owner, repo, base, head string) (githubCommitComparison, error) {
	// The comparison metadata covers the range even when the commit list is paginated.
	endpoint := fmt.Sprintf("https://api.github.com/repos/%s/%s/compare/%s...%s?per_page=1", owner, repo, base, head)
	resp, err := doGitHubRequest(ctx, endpoint)
	if err != nil {
		return githubCommitComparison{}, err
	}
	defer resp.Body.Close()
	if err := checkGitHubResponse(resp, owner, repo); err != nil {
		return githubCommitComparison{}, err
	}
	var comparison githubCommitComparison
	if err := json.NewDecoder(resp.Body).Decode(&comparison); err != nil {
		return githubCommitComparison{}, fmt.Errorf("decode github commit comparison: %w", err)
	}
	return comparison, nil
}

// fetchBetaModulePath reads the module directive at the same immutable commit
// reported by the main-head check. Raw content needs no GitHub credentials.
func fetchBetaModulePath(ctx context.Context, owner, repo, sha string) (string, error) {
	if !validBetaCommit(sha) {
		return "", fmt.Errorf("invalid beta commit SHA")
	}
	url := fmt.Sprintf("https://raw.githubusercontent.com/%s/%s/%s/go.mod", owner, repo, sha)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("fetch beta go.mod: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("fetch beta go.mod: HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1024*1024+1))
	if err != nil || len(body) > 1024*1024 {
		return "", fmt.Errorf("read beta go.mod: invalid or oversized response: %v", err)
	}
	module := ""
	for _, line := range strings.Split(string(body), "\n") {
		fields := strings.Fields(strings.SplitN(line, "//", 2)[0])
		if len(fields) == 0 || fields[0] != "module" {
			continue
		}
		if module != "" || len(fields) != 2 {
			return "", fmt.Errorf("invalid beta module directive")
		}
		module = fields[1]
		if strings.HasPrefix(module, "\"") {
			module, err = strconv.Unquote(module)
			if err != nil {
				return "", fmt.Errorf("invalid beta module directive: %w", err)
			}
		}
	}
	if !validBetaModulePath(module, owner, repo) {
		return "", fmt.Errorf("unexpected beta module path %q", module)
	}
	return module, nil
}

var betaCommitPattern = regexp.MustCompile(`^[0-9a-fA-F]{40}$`)

func validBetaCommit(sha string) bool { return betaCommitPattern.MatchString(sha) }

func validBetaModulePath(module, owner, repo string) bool {
	base := strings.ToLower(fmt.Sprintf("github.com/%s/%s", owner, repo))
	if module == base {
		return true
	}
	suffix := strings.TrimPrefix(module, base+"/v")
	if suffix == module || suffix == "" {
		return false
	}
	n, err := strconv.Atoi(suffix)
	return err == nil && n >= 2 && strconv.Itoa(n) == suffix
}

// fetchLatestReleaseMatchingPattern fetches releases and returns the newest non-draft,
// non-prerelease release whose tag matches tagPattern. Use this for repositories with
// multiple release channels where GitHub's /latest endpoint can point at the wrong channel.
func fetchLatestReleaseMatchingPattern(ctx context.Context, owner, repo, tagPattern string) (githubRelease, error) {
	pattern, err := regexp.Compile(tagPattern)
	if err != nil {
		return githubRelease{}, fmt.Errorf("compile release tag pattern for %s/%s: %w", owner, repo, err)
	}

	releasesURL := fmt.Sprintf("https://api.github.com/repos/%s/%s/releases?per_page=100", owner, repo)
	seenPages := make(map[string]struct{})
	for releasesURL != "" {
		if _, seen := seenPages[releasesURL]; seen {
			return githubRelease{}, fmt.Errorf("github releases pagination loop detected for %s/%s", owner, repo)
		}
		seenPages[releasesURL] = struct{}{}

		resp, err := doGitHubRequest(ctx, releasesURL)
		if err != nil {
			return githubRelease{}, err
		}

		body, readErr := readSuccessfulGitHubBody(resp, owner, repo, "github releases")
		if readErr != nil {
			return githubRelease{}, readErr
		}

		releases, err := decodeGitHubReleases(body)
		if err != nil {
			return githubRelease{}, err
		}
		for _, release := range releases {
			if release.Draft || release.Prerelease {
				continue
			}
			if pattern.MatchString(strings.TrimSpace(release.TagName)) {
				return release, nil
			}
		}
		releasesURL = nextGitHubPage(resp.Header.Get("Link"))
	}
	return githubRelease{}, fmt.Errorf("no release matching %q found for %s/%s", tagPattern, owner, repo)
}

func readSuccessfulGitHubBody(resp *http.Response, owner, repo, bodyName string) ([]byte, error) {
	defer resp.Body.Close()
	if err := checkGitHubResponse(resp, owner, repo); err != nil {
		return nil, err
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", bodyName, err)
	}
	return body, nil
}

func decodeGitHubReleases(body []byte) ([]githubRelease, error) {
	var releases []githubRelease
	if err := json.Unmarshal(body, &releases); err != nil {
		var release githubRelease
		if singleErr := json.Unmarshal(body, &release); singleErr != nil {
			return nil, fmt.Errorf("decode github releases: %w", err)
		}
		releases = []githubRelease{release}
	}
	return releases, nil
}

func nextGitHubPage(linkHeader string) string {
	for _, part := range strings.Split(linkHeader, ",") {
		sections := strings.Split(part, ";")
		if len(sections) < 2 {
			continue
		}
		hasNextRel := false
		for _, section := range sections[1:] {
			if strings.TrimSpace(section) == `rel="next"` {
				hasNextRel = true
				break
			}
		}
		if !hasNextRel {
			continue
		}
		rawURL := strings.Trim(strings.TrimSpace(sections[0]), "<>")
		parsed, err := url.Parse(rawURL)
		if err != nil || parsed.Scheme == "" || parsed.Host == "" {
			continue
		}
		return parsed.String()
	}
	return ""
}

func doGitHubRequest(ctx context.Context, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("build github request: %w", err)
	}

	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "gentle-ai-update-check")

	if token := resolveGitHubToken(); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("github API request failed: %w", err)
	}
	return resp, nil
}

var errGitHubRateLimit = errors.New("github API rate limit exceeded")

func checkGitHubResponse(resp *http.Response, owner, repo string) error {
	switch resp.StatusCode {
	case http.StatusOK:
		return nil
	case http.StatusForbidden, http.StatusTooManyRequests:
		return fmt.Errorf("%w (HTTP %d)", errGitHubRateLimit, resp.StatusCode)
	case http.StatusNotFound:
		return fmt.Errorf("no releases found for %s/%s (HTTP 404)", owner, repo)
	default:
		return fmt.Errorf("github API returned HTTP %d for %s/%s", resp.StatusCode, owner, repo)
	}
}
