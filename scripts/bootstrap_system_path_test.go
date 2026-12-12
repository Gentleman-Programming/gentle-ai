//go:build linux || darwin

package scripts

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// The pinned archive line of each kernel branch, replaced by a stub archive so
// the whole helper runs without the publisher download.
var bootstrapPinnedLine = map[string]string{
	"linux":  "accepted=783130984963db7ba9cbd01089eaf2c2efb055c7c1693c943174b967b3050cb8 bytes=57224421",
	"darwin": "accepted=e1a97e14c99c803e96c7339403282ea05a499c32f8d83defe9ef5ec66f979ed1 bytes=52087559",
}

// bootstrapTools is every program the helper finds by name on either kernel
// (tar -z runs gzip on Linux). A NixOS-like host has them only in its profile.
var bootstrapTools = []string{"awk", "basename", "bash", "cat", "chmod", "cp", "cut", "dirname", "env", "find", "gzip", "id", "mkdir", "mktemp", "mv", "perl", "realpath", "rm", "sh", "sha256sum", "shasum", "sort", "stat", "tar", "timeout", "tr", "uname", "wc", "xargs"}

// bootstrapStubNode answers the helper's Node and npm version probes.
const bootstrapStubNode = "#!/bin/sh\ncase \"$*\" in *-cli.js*) echo 11.16.0;; *) echo v24.18.0;; esac\n"

// bootstrapStubArchive writes a gzip tar laid out like the publisher archive
// (top directory, bin/node, the npm and npx package entries and the stock
// bin/npm link) and returns its path, SHA-256 and size.
func bootstrapStubArchive(t *testing.T, node string) (string, string, int64) {
	t.Helper()
	var data bytes.Buffer
	gz := gzip.NewWriter(&data)
	tw := tar.NewWriter(gz)
	top := "node-v24.18.0-stub/"
	for _, entry := range []struct {
		name, body, link string
		mode             int64
	}{
		{name: "bin/", mode: 0755},
		{name: "lib/node_modules/npm/bin/", mode: 0755},
		{name: "bin/node", body: node, mode: 0755},
		{name: "lib/node_modules/npm/bin/npm-cli.js", body: "// npm\n", mode: 0644},
		{name: "lib/node_modules/npm/bin/npx-cli.js", body: "// npx\n", mode: 0644},
		{name: "bin/npm", link: "../lib/node_modules/npm/bin/npm-cli.js", mode: 0777},
	} {
		header := &tar.Header{Name: top + entry.name, Mode: entry.mode, Size: int64(len(entry.body)), Typeflag: tar.TypeReg}
		if strings.HasSuffix(entry.name, "/") {
			header.Typeflag = tar.TypeDir
		} else if entry.link != "" {
			header.Typeflag, header.Linkname = tar.TypeSymlink, entry.link
		}
		if err := tw.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(entry.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "node.tgz")
	if err := os.WriteFile(path, data.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data.Bytes())
	return path, hex.EncodeToString(sum[:]), int64(data.Len())
}

// bootstrapStubScript is the embedded helper accepting the stub archive in
// place of this kernel's pinned one. Each old/new pair in edits then replaces
// every occurrence of old; an edit whose old text is absent changes nothing,
// which can only make the expected outcome fail, never pass.
func bootstrapStubScript(t *testing.T, sum string, size int64, edits ...string) []byte {
	t.Helper()
	pinned, ok := bootstrapPinnedLine[runtime.GOOS]
	if !ok {
		t.Skipf("no pinned Node archive for %s", runtime.GOOS)
	}
	script, err := ReadPrivateHelper("bootstrap-gentle-shell-private-node.sh")
	if err != nil {
		t.Fatal(err)
	}
	text := string(script)
	if strings.Count(text, pinned) != 1 {
		t.Fatalf("helper no longer pins %q once", pinned)
	}
	text = strings.Replace(text, pinned, "accepted="+sum+" bytes="+strconv.FormatInt(size, 10), 1)
	for i := 0; i+1 < len(edits); i += 2 {
		text = strings.ReplaceAll(text, edits[i], edits[i+1])
	}
	return []byte(text)
}

// bootstrapAssertPublished checks the success line and the verified tree:
// Linux publishes the destination, darwin hands over the stage.
func bootstrapAssertPublished(t *testing.T, destination, output string, err error) {
	t.Helper()
	tree := destination
	if runtime.GOOS == "darwin" {
		match := regexp.MustCompile(`^Node bootstrap staged: Node=24\.18\.0 npm=11\.16\.0 package-install=not-run launch=not-run Ready=false stage=(.+)\n$`).FindStringSubmatch(output)
		if err != nil || match == nil {
			t.Fatalf("bootstrap = %v, %q", err, output)
		}
		tree = match[1]
	} else if err != nil || output != "Node bootstrap only: Node=24.18.0 npm=11.16.0 package-install=not-run launch=not-run Ready=false\n" {
		t.Fatalf("bootstrap = %v, %q", err, output)
	}
	sums, readErr := os.ReadFile(filepath.Join(tree, "BOOTSTRAP-SHA256SUMS"))
	if readErr != nil || !bytes.Contains(sums, []byte("./bin/node\n")) || !bytes.Contains(sums, []byte("./bin/npm\n")) {
		t.Fatalf("bootstrap inventory = %v, %q", readErr, sums)
	}
}

// bootstrapDirs returns n new empty directories.
func bootstrapDirs(t *testing.T, n int) []string {
	t.Helper()
	dirs := make([]string, n)
	for i := range dirs {
		dir, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		dirs[i] = dir
	}
	return dirs
}

// On a stock host the installer passes /usr/bin:/bin and the helper keeps
// running every tool, bash included, from there: the first bash on that PATH
// is the /bin/bash the helper used to name (#6429).
func TestBootstrapStubStockLayout(t *testing.T) {
	archive, sum, size := bootstrapStubArchive(t, bootstrapStubNode)
	destination, output, err := bootstrapExec(t, bootstrapStubScript(t, sum, size), archive, "/usr/bin:/bin")
	bootstrapAssertPublished(t, destination, output, err)
	fixed, err := os.Stat("/bin/bash")
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"/usr/bin", "/bin"} {
		if found, err := os.Stat(filepath.Join(dir, "bash")); err == nil {
			if !os.SameFile(found, fixed) {
				t.Fatalf("%s/bash is not /bin/bash", dir)
			}
			break
		}
	}
}

// On a NixOS-like host /usr/bin and /bin hold none of the tools; the installer
// adds the system profile to PATH only once it qualifies, and the helper then
// finds every tool, bash and the probe's dirname included, through it. Without
// the profile the helper still refuses to look anywhere else (#6429).
func TestBootstrapStubNixOSLayout(t *testing.T) {
	dirs := bootstrapDirs(t, 3)
	usr, bin, profile := dirs[0], dirs[1], dirs[2]
	for _, tool := range bootstrapTools {
		for _, dir := range []string{"/usr/bin", "/bin"} {
			if _, err := os.Stat(filepath.Join(dir, tool)); err == nil {
				if err := os.Symlink(filepath.Join(dir, tool), filepath.Join(profile, tool)); err != nil {
					t.Fatal(err)
				}
				break
			}
		}
	}
	archive, sum, size := bootstrapStubArchive(t, bootstrapStubNode)
	script := bootstrapStubScript(t, sum, size, "/usr/bin:/bin", usr+":"+bin, "/run/current-system/sw/bin", profile)
	t.Run("qualified profile", func(t *testing.T) {
		destination, output, err := bootstrapExec(t, script, archive, usr+":"+bin+":"+profile)
		bootstrapAssertPublished(t, destination, output, err)
	})
	t.Run("profile not passed", func(t *testing.T) {
		destination, output, err := bootstrapExec(t, script, archive, usr+":"+bin)
		if err == nil || output != "" {
			t.Fatalf("bootstrap without tools = %v, %q; want a silent failure", err, output)
		}
		if _, err := os.Lstat(destination); !os.IsNotExist(err) {
			t.Fatalf("failed bootstrap left destination: %v", err)
		}
	})
}

// Any other inherited PATH is replaced by the fixed one: a decoy directory
// before or after the system directories is never searched.
func TestBootstrapStubIgnoresForeignPath(t *testing.T) {
	decoy := bootstrapDirs(t, 1)[0]
	marker := filepath.Join(decoy, "used")
	for _, tool := range []string{"dirname", "bash", "tar"} {
		stub := "#!/bin/sh\n: > '" + marker + "'\nexit 1\n"
		if err := os.WriteFile(filepath.Join(decoy, tool), []byte(stub), 0700); err != nil {
			t.Fatal(err)
		}
	}
	archive, sum, size := bootstrapStubArchive(t, bootstrapStubNode)
	script := bootstrapStubScript(t, sum, size)
	for _, path := range []string{decoy + ":/usr/bin:/bin", "/usr/bin:/bin:" + decoy} {
		t.Run(path, func(t *testing.T) {
			destination, output, err := bootstrapExec(t, script, archive, path)
			bootstrapAssertPublished(t, destination, output, err)
			if _, err := os.Lstat(marker); !os.IsNotExist(err) {
				t.Fatalf("decoy tool ran from inherited PATH %q", path)
			}
		})
	}
}

// When the kernel cannot start Node because its fixed dynamic loader is absent
// (NixOS without nix-ld), the helper names the NixOS requirement instead of a
// bare probe failure; with the loader present the stock refusal is unchanged.
// The stub Node's interpreter is absent, which fails exec exactly as a missing
// ELF loader does. darwin has no such loader, so there the test supplies one.
func TestBootstrapStubNamesNixLdWhenLoaderMissing(t *testing.T) {
	absent := filepath.Join(bootstrapDirs(t, 1)[0], "ld-linux-x86-64.so.2")
	archive, sum, size := bootstrapStubArchive(t, "#!"+absent+"\n")
	loader := func(path string) []string {
		if runtime.GOOS == "darwin" {
			return []string{"        handoff=stage\n", "        handoff=stage\n        loader=" + path + "\n"}
		}
		return []string{"/lib64/ld-linux-x86-64.so.2", path}
	}
	for _, tc := range []struct {
		name, loader, want string
	}{
		{"loader missing", absent, "STOP: Node cannot run: dynamic loader " + absent + " is missing; on NixOS set programs.nix-ld.enable = true\n"},
		{"loader present", archive, "STOP: stock Node probe failed\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			script := bootstrapStubScript(t, sum, size, loader(tc.loader)...)
			destination, output, err := bootstrapExec(t, script, archive, "/usr/bin:/bin")
			if err == nil || output != tc.want {
				t.Fatalf("bootstrap = %v, %q; want refusal %q", err, output, tc.want)
			}
			if _, err := os.Lstat(destination); !os.IsNotExist(err) {
				t.Fatalf("refused bootstrap left destination: %v", err)
			}
		})
	}
}
