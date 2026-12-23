package reviewassets_test

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/agents"
	"github.com/gentleman-programming/gentle-ai/v5/internal/components/reviewassets"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
	"gopkg.in/yaml.v3"
)

// Captured by actual sdd.Inject in the disposable af4ce122 worktree, TestParityCapture.
// The four Claude review-* lens hashes were re-pinned deliberately when the
// shared reviewerprovider.SeverityRules joined the rendered severity section,
// when those rules gained the observable-harm qualification, and when lens
// output stopped asking for the provider-owned subject hash; the input-side
// binding/context comparison remains.
// The five review-* lens hashes and the Claude and Kiro judges' hashes were
// re-pinned when the agent's `tools:` line started deciding the CodeGraph
// guidance variant (#6427): review-* declare `tools: []` and lose the guidance;
// the judges declare reads only, keep the CodeGraph MCP grant and receive only
// its MCP part. jd-fix-agent declares a shell tool and is unchanged.
// The Claude review-refuter hash moved
// when its body stopped demanding inspection from a tool-less agent (#6437).
// Review agents ship only to receipt-driven development runtimes: Cursor
// and Kiro receive only Judgment Day, and Kimi keeps its main agent.
var installedHashes = map[model.AgentID]map[string]string{
	model.AgentClaudeCode: {
		"jd-fix-agent.md": "dabc4eec0f53ce13f7ee6849ff324b570c6c9b23cbf07e185b02a5350c2b3054", "jd-judge-a.md": "071940da28bdd5d661b801ca6ebd3da76f4e60df1dff3a25825143b4403030fb", "jd-judge-b.md": "e9d89bb74b3dd86baa406dc533a32052082d11eb1cb084b016b16b47fce1da22", "review-readability.md": "469e5c71ef61672127ec943be1431131e5c9e1727698e98c5aeb3d45a1477570", "review-refuter.md": "a9454d95bdfd69c638d1eb32cb20ba0677520082e4ee931064ed680a9e121d6e", "review-reliability.md": "31c2c2d4a7ba337bc90d7fd638be187cd25f7da260459629ae998af2c66ac230", "review-resilience.md": "658957f569c7de7b15d6347c2fa76263a8fdfafda7d7ab895d15d068072b2851", "review-risk.md": "025ee6366efd602dd9849030eb68e4a2e92f46b4bcfbacb80ddcce7c3d14ee8d",
	},
	model.AgentKimi: {
		"gentleman.yaml": "4fd319f06d3381954556e7828c96bfc0901c428c1f00bacc407d1f63342349b1",
	},
	model.AgentKiroIDE: {
		"jd-fix-agent.md": "f60d26fa25e810c7c6d4526005b886aaca65d82337a51430206b22b605a3a265", "jd-judge-a.md": "dd2143a968e494ea26555b240429935f65486b04e528be77659714bce73dde44", "jd-judge-b.md": "1542a3b008a63a99dabb7d25c4bcaee617b1c6c97ee8edd9fe3f80dfe64ac2cf",
	},
}

func containsFile(files []string, path string) bool {
	for _, file := range files {
		if file == path {
			return true
		}
	}
	return false
}

func TestAllUnknownNativeAgentsLeaveLedgerAbsent(t *testing.T) {
	adapter, err := agents.NewAdapter(model.AgentKiroIDE)
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	initial, err := reviewassets.InstallNativeAgents(home, adapter, reviewassets.InstallOptions{})
	if err != nil || !initial.Changed {
		t.Fatalf("initial install: %+v, %v", initial, err)
	}
	ledger := filepath.Join(adapter.SubAgentsDir(home), reviewassets.OwnershipLedgerFilename)
	if err := os.Remove(ledger); err != nil {
		t.Fatal(err)
	}
	for _, guidance := range []string{"", "new guidance"} {
		result, err := reviewassets.InstallNativeAgents(home, adapter, reviewassets.InstallOptions{CodeGraphGuidanceMarkdown: guidance})
		if err != nil {
			t.Fatal(err)
		}
		if result.Changed || len(result.Files) != 0 || len(result.Skipped) != len(reviewassets.NativeAgentManifest[model.AgentKiroIDE]) {
			t.Fatalf("all-skipped install result = %+v", result)
		}
		if _, err := os.Lstat(ledger); !os.IsNotExist(err) {
			t.Fatalf("all-skipped ledger exists: %v", err)
		}
	}
}

// This pins the installed YAML configuration, not Claude's runtime enforcement.
func TestInstalledClaudeReviewAgentsHaveExplicitEmptyTools(t *testing.T) {
	adapter, err := agents.NewAdapter(model.AgentClaudeCode)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name     string
		guidance string
	}{
		{name: "without CodeGraph"},
		{name: "with CodeGraph", guidance: "Use CodeGraph before broad filesystem search."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			result, err := reviewassets.InstallNativeAgents(home, adapter, reviewassets.InstallOptions{
				CodeGraphGuidanceMarkdown: tc.guidance,
			})
			if err != nil {
				t.Fatal(err)
			}
			if !result.Changed || len(result.Skipped) != 0 {
				t.Fatalf("unexpected fresh install result: %+v", result)
			}
			for _, name := range []string{
				"review-risk.md", "review-readability.md", "review-reliability.md",
				"review-resilience.md", "review-refuter.md",
			} {
				t.Run(name, func(t *testing.T) {
					data, err := os.ReadFile(filepath.Join(adapter.SubAgentsDir(home), name))
					if err != nil {
						t.Fatal(err)
					}
					body, found := strings.CutPrefix(string(data), "---\n")
					if !found {
						t.Fatal("installed agent has no YAML frontmatter")
					}
					frontmatter, _, found := strings.Cut(body, "\n---\n")
					if !found {
						t.Fatal("installed agent has unterminated YAML frontmatter")
					}
					var fields map[string]any
					if err := yaml.Unmarshal([]byte(frontmatter), &fields); err != nil {
						t.Fatalf("parse installed frontmatter: %v", err)
					}
					value, present := fields["tools"]
					if !present {
						t.Fatal("tools must be explicit; omitting it inherits available tools")
					}
					tools, ok := value.([]any)
					if !ok || len(tools) != 0 {
						t.Fatalf("tools = %#v, want an explicit empty YAML sequence", value)
					}
				})
			}
		})
	}
}

func TestInstalledNativeAgentParity(t *testing.T) {
	count := 0
	for agent, expected := range installedHashes {
		t.Run(string(agent), func(t *testing.T) {
			home := t.TempDir()
			adapter, err := agents.NewAdapter(agent)
			if err != nil {
				t.Fatal(err)
			}
			opts := reviewassets.InstallOptions{CodeGraphGuidanceMarkdown: "Use CodeGraph before broad filesystem search."}
			result, err := reviewassets.InstallNativeAgents(home, adapter, opts)
			if err != nil {
				t.Fatal(err)
			}
			if !result.Changed || len(result.Files) != len(expected)+1 || !containsFile(result.Files, filepath.Join(adapter.SubAgentsDir(home), reviewassets.OwnershipLedgerFilename)) {
				t.Fatalf("unexpected install result: %+v", result)
			}
			entries, err := os.ReadDir(adapter.SubAgentsDir(home))
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != len(expected)+1 {
				t.Fatalf("installed %d entries, want %d agents plus ledger", len(entries), len(expected)+1)
			}
			for name, want := range expected {
				if strings.HasPrefix(name, "sdd-") {
					t.Fatal("SDD asset in retained fixture")
				}
				path := filepath.Join(adapter.SubAgentsDir(home), name)
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if got := fmt.Sprintf("%x", sha256.Sum256(data)); got != want {
					t.Errorf("%s hash: got %s want %s", name, got, want)
				}
			}
			second, err := reviewassets.InstallNativeAgents(home, adapter, opts)
			if err != nil {
				t.Fatal(err)
			}
			if second.Changed || len(second.Files) != 0 {
				t.Fatalf("second install changed files: %+v", second)
			}
		})
		count += len(expected)
	}
	if count != 12 {
		t.Fatalf("fixture has %d paths, want 12", count)
	}
}

// A v3.x Kimi gentleman.yaml predates the ownership ledger and declares every
// SDD subagent by path. Its released bytes are Gentle AI's, so the installer
// rewrites it; any other bytes stay preserved as before (#5253).
func TestKimiInstallRewritesReleasedPreLedgerParent(t *testing.T) {
	released, err := os.ReadFile(filepath.Join("..", "legacyassets", "testdata", "v3.7.0", "kimi-gentleman.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	adapter, err := agents.NewAdapter(model.AgentKimi)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name      string
		content   []byte
		rewritten bool
	}{
		{"released v3 bytes", released, true},
		{"edited v3 bytes", append(append([]byte(nil), released...), "    mine:\n      path: ./mine.yaml\n"...), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			path := filepath.Join(adapter.SubAgentsDir(home), "gentleman.yaml")
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, tc.content, 0o644); err != nil {
				t.Fatal(err)
			}
			result, err := reviewassets.InstallNativeAgents(home, adapter, reviewassets.InstallOptions{})
			if err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !tc.rewritten {
				if string(got) != string(tc.content) || !containsPath(result.Skipped, path) {
					t.Fatalf("edited parent was not preserved: %+v", result)
				}
				return
			}
			if string(got) == string(tc.content) || containsPath(result.Skipped, path) {
				t.Fatalf("released v3 parent was not rewritten: %+v", result)
			}
			ledger := readOwnershipLedger(t, filepath.Join(adapter.SubAgentsDir(home), reviewassets.OwnershipLedgerFilename))
			if ledger.Files["gentleman.yaml"] == "" {
				t.Fatal("rewritten parent not recorded in the ownership ledger")
			}
		})
	}
}
