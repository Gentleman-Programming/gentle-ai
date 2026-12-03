//go:build windows

package shellinstaller

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"

	"golang.org/x/sys/windows"
)

// userWindowsInventoryFixture builds a private installed-artefact tree plus the
// runtime state an owned launch legitimately leaves behind.
func userWindowsInventoryFixture(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "owned")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := userWindowsPrivate(root); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"runtime/node/node.exe", "prefix/node_modules/gentle-pi/package.json", "agent/settings.json", "config/gentle-shell.json"} {
		userWindowsInventoryFile(t, root, file)
	}
	return root
}

func userWindowsInventoryFile(t *testing.T, root, relative string) string {
	t.Helper()
	name := filepath.Join(root, filepath.FromSlash(relative))
	if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte("fixture-only, never executed"), 0600); err != nil {
		t.Fatal(err)
	}
	return name
}

func userWindowsForeignACE(t *testing.T, directory string) {
	t.Helper()
	if err := os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	sid, err := userWindowsSID()
	if err != nil {
		t.Fatal(err)
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;" + sid + ")(A;OICI;FA;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	acl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(directory, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		t.Fatal(err)
	}
}

func userWindowsJunction(t *testing.T, link, target string) {
	t.Helper()
	if output, err := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Skipf("unelevated junction unavailable: %v %s", err, output)
	}
}

func TestUserWindowsInventoryLaunchAcceptsMutableState(t *testing.T) {
	root := userWindowsInventoryFixture(t)
	// Go escapes uppercase module paths with "!"; Pi names sessions after the caller CWD.
	for _, state := range []string{
		"home/go/pkg/mod/github.com/!burnt!sushi/toml@v1.4.0/decode.go",
		"state/go-build/0a/0a1b-d",
		"tmp/pi-bash-output.txt",
		"runtime/cache/_cacache/index-v5/aa/bb",
		"agent/sessions/--C--R&D-proj!x--/2026-10-08_session.jsonl",
	} {
		userWindowsInventoryFile(t, root, state)
	}
	userWindowsInventoryFile(t, root, "agent/sessions/--C--100%^done--/session.jsonl")
	if err := userWindowsInventory(root, userWindowsInventoryLaunch); err != nil {
		t.Fatalf("legitimate runtime state refused at launch: %v", err)
	}
	if err := userWindowsInventory(root, userWindowsInventoryInstalled); err == nil {
		t.Fatal("pre-publication inventory admitted selection-unsafe names")
	}
}

// Runtime state is not an installed artefact: caches and sessions written
// after publication may exceed the artefact byte bounds. Every per-entry
// guard still applies and only a fresh pre-publication stage keeps every one
// of its bytes bounded.
func TestUserWindowsInventoryLaunchByteBoundsExemptRuntimeState(t *testing.T) {
	root := userWindowsInventoryFixture(t)
	if err := os.Truncate(userWindowsInventoryFile(t, root, "home/go/pkg/mod/cache/download/github.com/giant/@v/v9.9.9.zip"), (2<<30)+(1<<20)); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(userWindowsInventoryFile(t, root, "tmp/npm-audit.jsonl"), 40<<20); err != nil {
		t.Fatal(err)
	}
	// A user-installed Pi extension may place a 300 MiB native binary in the
	// agent's own npm package tree (see the reported 284 MiB claude.exe).
	if err := os.Truncate(userWindowsInventoryFile(t, root, "agent/npm/node_modules/@tower/claw/claude.exe"), 300<<20); err != nil {
		t.Fatal(err)
	}
	if err := userWindowsInventory(root, userWindowsInventoryLaunch); err != nil {
		t.Fatalf("grown runtime state refused at launch: %v", err)
	}
	if err := userWindowsInventory(root, userWindowsInventoryInstalled); err == nil {
		t.Fatal("pre-publication inventory admitted unbounded runtime bytes")
	}
	if err := os.Truncate(userWindowsInventoryFile(t, root, "prefix/node_modules/giant-pi/blob"), 33<<20); err != nil {
		t.Fatal(err)
	}
	if err := userWindowsInventory(root, userWindowsInventoryLaunch); err == nil {
		t.Fatal("oversized artefact byte admitted inside prefix")
	}
}

// An installation failure must not strand the worker's stage: its owned tools
// may have primed caches beyond the artefact bounds before the stage was
// abandoned.
func TestUserWindowsInventoryCleanupRemovesGrownRuntimeState(t *testing.T) {
	root := userWindowsInventoryFixture(t)
	if err := os.Truncate(userWindowsInventoryFile(t, root, "runtime/cache/_cacache/content-v2/big"), 33<<20); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(userWindowsInventoryFile(t, root, "home/alias-blob"), (2<<30)+(1<<20)); err != nil {
		t.Fatal(err)
	}
	if err := userWindowsInventory(root, userWindowsInventoryCleanup); err != nil {
		t.Fatalf("grown stage runtime state made the stage unremovable: %v", err)
	}
}

// The aggregate artefact bound survives the runtime-state exemption: only
// installed artefact bytes count towards the 2 GiB total.
func TestUserWindowsInventoryLaunchKeepsAggregateArtefactBound(t *testing.T) {
	root := userWindowsInventoryFixture(t)
	for i := 0; i < 70; i++ {
		if err := os.Truncate(userWindowsInventoryFile(t, root, "prefix/node_modules/blob"+strconv.Itoa(i)), 31<<20); err != nil {
			t.Fatal(err)
		}
	}
	if err := userWindowsInventory(root, userWindowsInventoryLaunch); err == nil {
		t.Fatal("aggregate artefact bytes admitted beyond the 2 GiB bound")
	}
	if err := userWindowsInventory(root, userWindowsInventoryCleanup); err == nil {
		t.Fatal("cleanup aggregate artefact bytes admitted beyond the bound")
	}
}

func TestUserWindowsInventoryLaunchKeepsArtefactGuards(t *testing.T) {
	for _, tt := range []struct {
		name   string
		mutate func(t *testing.T, root string)
	}{
		{"bang artefact directory", func(t *testing.T, root string) {
			userWindowsInventoryFile(t, root, "prefix/node_modules/x!y/index.js")
		}},
		{"state hard link to artefact", func(t *testing.T, root string) {
			if err := os.MkdirAll(filepath.Join(root, "home"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Link(filepath.Join(root, "runtime/node/node.exe"), filepath.Join(root, "home/alias.exe")); err != nil {
				t.Fatal(err)
			}
		}},
		{"state root junction", func(t *testing.T, root string) {
			userWindowsJunction(t, filepath.Join(root, "tmp"), t.TempDir())
		}},
		{"artefact junction", func(t *testing.T, root string) {
			userWindowsJunction(t, filepath.Join(root, "prefix/node_modules/alias"), t.TempDir())
		}},
		{"state root foreign ACE", func(t *testing.T, root string) {
			userWindowsForeignACE(t, filepath.Join(root, "state"))
		}},
		{"state root replaced by file", func(t *testing.T, root string) {
			userWindowsInventoryFile(t, root, "home")
		}},
		{"metacharacter artefact directory", func(t *testing.T, root string) {
			userWindowsInventoryFile(t, root, "prefix/node_modules/a&b/index.js")
		}},
		// Descendants of mutable state keep every per-entry guard.
		{"nested junction in agent npm tree", func(t *testing.T, root string) {
			parent := filepath.Join(root, filepath.FromSlash("agent/npm/node_modules/@tower/claw"))
			if err := os.MkdirAll(parent, 0700); err != nil {
				t.Fatal(err)
			}
			userWindowsJunction(t, filepath.Join(parent, "pkg"), t.TempDir())
		}},
		{"nested junction in module cache", func(t *testing.T, root string) {
			parent := filepath.Join(root, filepath.FromSlash("home/go/pkg/mod/github.com/!burnt!sushi"))
			if err := os.MkdirAll(parent, 0700); err != nil {
				t.Fatal(err)
			}
			userWindowsJunction(t, filepath.Join(parent, "toml@v1.4.0"), t.TempDir())
		}},
		{"nested symlink in build cache", func(t *testing.T, root string) {
			target := userWindowsInventoryFile(t, root, "state/go-build/real")
			if err := os.Symlink(target, filepath.Join(root, "state/go-build/alias")); err != nil {
				t.Skipf("unelevated symlink unavailable: %v", err)
			}
		}},
		{"nested foreign ACE in session", func(t *testing.T, root string) {
			userWindowsForeignACE(t, filepath.Join(root, filepath.FromSlash("agent/sessions/--C--R&D!x--")))
		}},
		{"nested hard link within state", func(t *testing.T, root string) {
			first := userWindowsInventoryFile(t, root, "state/go-build/0a/first")
			if err := os.Link(first, filepath.Join(root, "state/go-build/0a/second")); err != nil {
				t.Fatal(err)
			}
		}},
		{"nested hard link in session", func(t *testing.T, root string) {
			foreign := filepath.Join(t.TempDir(), "foreign.jsonl")
			if err := os.WriteFile(foreign, []byte("foreign"), 0600); err != nil {
				t.Fatal(err)
			}
			userWindowsInventoryFile(t, root, "agent/sessions/--C--x--/keep")
			if err := os.Link(foreign, filepath.Join(root, "agent/sessions/--C--x--/linked.jsonl")); err != nil {
				t.Skipf("cross-directory hard link unavailable: %v", err)
			}
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := userWindowsInventoryFixture(t)
			tt.mutate(t, root)
			if err := userWindowsInventory(root, userWindowsInventoryLaunch); err == nil {
				t.Fatalf("%s admitted at launch", tt.name)
			}
		})
	}
}

// Installed executable bytes are compared with the retained archive on every
// launch; runtime state beside them does not participate in that comparison.
func TestUserWindowsLaunchArtefactBytesStayVerified(t *testing.T) {
	ctx := context.Background()
	root := userWindowsInventoryFixture(t)
	data, artifact := userWindowsZipFixture(t, "fixture/node.exe", "fixture/lib/module.js")
	if err := os.MkdirAll(filepath.Join(root, "runtime/archives"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := userWindowsWrite(filepath.Join(root, "runtime/archives", artifact.Archive), data); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(root, "runtime/fixture")
	if _, err := userWindowsZIP(ctx, data, artifact, destination, ""); err != nil {
		t.Fatal(err)
	}
	userWindowsInventoryFile(t, root, "home/go/pkg/mod/cache/download/github.com/!burnt!sushi/toml/@v/v1.4.0.zip")
	userWindowsInventoryFile(t, root, "state/go-build/trim.txt")
	if err := userWindowsVerifyArchive(ctx, root, artifact, destination, "node.exe"); err != nil {
		t.Fatalf("untampered artefact refused beside runtime state: %v", err)
	}
	if err := userWindowsInventory(root, userWindowsInventoryLaunch); err != nil {
		t.Fatalf("runtime state refused: %v", err)
	}
	if err := os.WriteFile(filepath.Join(destination, "node.exe"), []byte("tampered executable"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := userWindowsVerifyArchive(ctx, root, artifact, destination, "node.exe"); err == nil {
		t.Fatal("tampered installed executable admitted")
	}
}

// An update stage carries the retired operator state (#6245): sessions and the
// agent's own npm tree may exceed the artefact byte bounds and use data names,
// exactly as at launch. Every other stage byte stays an installer artefact.
func TestUserWindowsInventoryCarriedAdmitsOperatorStateOnly(t *testing.T) {
	root := userWindowsInventoryFixture(t)
	if err := os.Truncate(userWindowsInventoryFile(t, root, "agent/npm/node_modules/@anthropic-ai/claude-agent-sdk-win32-x64/claude.exe"), 300<<20); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(userWindowsInventoryFile(t, root, "agent/sessions/--C--R&D-proj!x--/2026-11-21_session.jsonl"), 56<<20); err != nil {
		t.Fatal(err)
	}
	if err := userWindowsInventory(root, userWindowsInventoryInstalled); err == nil {
		t.Fatal("fresh pre-publication inventory admitted operator state")
	}
	if err := userWindowsInventory(root, userWindowsInventoryCarried); err != nil {
		t.Fatalf("carried operator state refused before publication: %v", err)
	}
	for _, artefact := range []string{"tmp/giant.bin", "runtime/cache/giant.bin", "prefix/node_modules/giant-pi/blob"} {
		blob := userWindowsInventoryFile(t, root, artefact)
		if err := os.Truncate(blob, 33<<20); err != nil {
			t.Fatal(err)
		}
		if err := userWindowsInventory(root, userWindowsInventoryCarried); err == nil {
			t.Fatalf("oversized stage artefact %s admitted by carried inventory", artefact)
		}
		if err := os.Remove(blob); err != nil {
			t.Fatal(err)
		}
	}
	userWindowsInventoryFile(t, root, "tmp/100%^done/file")
	if err := userWindowsInventory(root, userWindowsInventoryCarried); err == nil {
		t.Fatal("selection-unsafe name outside carried operator state admitted")
	}
}

func TestUserWindowsPublicationInventorySelectsCarriedOnlyForUpdates(t *testing.T) {
	if got := userWindowsPublicationInventory(nil); got != userWindowsInventoryInstalled {
		t.Fatalf("fresh stage inventory = %v, want installed", got)
	}
	if got := userWindowsPublicationInventory(&userWindowsManifest{}); got != userWindowsInventoryCarried {
		t.Fatalf("update stage inventory = %v, want carried", got)
	}
}

// Carried mode relaxes data names alone, independently of any byte bound.
func TestUserWindowsInventoryCarriedAdmitsSessionDataNames(t *testing.T) {
	root := userWindowsInventoryFixture(t)
	userWindowsInventoryFile(t, root, "agent/sessions/--C--100%^done--/session.jsonl")
	if err := userWindowsInventory(root, userWindowsInventoryInstalled); err == nil {
		t.Fatal("fresh pre-publication inventory admitted a session data name")
	}
	if err := userWindowsInventory(root, userWindowsInventoryCarried); err != nil {
		t.Fatalf("carried session data name refused: %v", err)
	}
}

// The tmp root is fresh installer output; home, config and state carry operator data.
func TestUserWindowsInventoryCarriedKeepsOtherStateRootsStrict(t *testing.T) {
	for _, entry := range []struct {
		label, name string
		size        int64
	}{{"tmp_data_name", "tmp/a!b/f", 0}, {"tmp_oversized", "tmp/giant.bin", 33 << 20}} {
		// The label keeps metacharacters out of the t.TempDir() fixture root.
		t.Run(entry.label, func(t *testing.T) {
			root := userWindowsInventoryFixture(t)
			if err := os.Truncate(userWindowsInventoryFile(t, root, entry.name), entry.size); err != nil {
				t.Fatal(err)
			}
			if err := userWindowsInventory(root, userWindowsInventoryCarried); err == nil {
				t.Fatalf("carried inventory admitted %s outside operator state", entry.name)
			}
		})
	}
}

// Relaxed size and names never relax the per-entry ownership guards.
func TestUserWindowsInventoryCarriedKeepsSessionGuards(t *testing.T) {
	root := userWindowsInventoryFixture(t)
	session := filepath.Join(root, "agent", "sessions", "--C--proj--")
	userWindowsForeignACE(t, session)
	userWindowsInventoryFile(t, root, "agent/sessions/--C--proj--/session.jsonl")
	if err := userWindowsInventory(root, userWindowsInventoryCarried); err == nil {
		t.Fatal("carried inventory admitted a session directory writable by another account")
	}
}

// Carried home, config and state data may use data names and exceed artefact bounds.
func TestUserWindowsInventoryCarriedAdmitsHomeAndStateData(t *testing.T) {
	root := userWindowsInventoryFixture(t)
	if err := os.Truncate(userWindowsInventoryFile(t, root, "home/.claude/big.bin"), 33<<20); err != nil {
		t.Fatal(err)
	}
	userWindowsInventoryFile(t, root, "state/100%^done/f")
	if err := os.Truncate(userWindowsInventoryFile(t, root, "config/app/storage.db"), 40<<20); err != nil {
		t.Fatal(err)
	}
	// The update stage before publication and the launch verification after it.
	for _, mode := range []userWindowsInventoryMode{userWindowsInventoryCarried, userWindowsInventoryLaunch} {
		if err := userWindowsInventory(root, mode); err != nil {
			t.Fatalf("mode %d: carried home/config/state data refused: %v", mode, err)
		}
	}
}
