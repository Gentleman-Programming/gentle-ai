package permissions

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/agents"
	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

// injectTwice seeds the settings file, injects twice and returns the file
// content after the first and the second run.
func injectTwice(t *testing.T, id model.AgentID, seed string) (string, string) {
	t.Helper()
	home := t.TempDir()
	adapter, _ := agents.NewAdapter(id)
	path := adapter.SettingsPath(home)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(seed), 0o644); err != nil {
		t.Fatal(err)
	}
	var contents [2]string
	for i := range contents {
		if _, err := Inject(home, adapter); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		contents[i] = string(raw)
	}
	return contents[0], contents[1]
}

func TestRemoteAskUpgradeFingerprint(t *testing.T) {
	const all = `"ssh":"ask","ssh *":"ask","scp":"ask","scp *":"ask","sftp":"ask","sftp *":"ask","rsync":"ask","rsync *":"ask"`
	seedWith := func(keys string) string {
		return `{"permission":{"bash":{"*":"allow",` + keys + `,"make deploy":"ask"}}}`
	}
	for _, id := range []model.AgentID{model.AgentOpenCode, model.AgentKilocode} {
		t.Run(string(id)+"/untouched migrates and is idempotent", func(t *testing.T) {
			first, second := injectTwice(t, id, seedWith(all))
			if first != second {
				t.Errorf("second run changed the file:\nfirst:  %s\nsecond: %s", first, second)
			}
			for _, command := range []string{"ssh", "ssh host", "scp", "scp a b", "sftp", "sftp host", "rsync", "rsync a b"} {
				if got := remoteAction(t, []byte(second), command); got != "deny" {
					t.Errorf("%q = %s, want deny", command, got)
				}
			}
			if got := remoteAction(t, []byte(second), "make deploy"); got != "ask" {
				t.Errorf("unrelated key touched: make deploy = %s, want ask", got)
			}
		})
		t.Run(string(id)+"/customized allow is untouched", func(t *testing.T) {
			first, second := injectTwice(t, id, seedWith(strings.Replace(all, `"ssh *":"ask"`, `"ssh *":"allow"`, 1)))
			if first != second {
				t.Errorf("second run changed the file")
			}
			if got := remoteAction(t, []byte(second), "ssh host"); got != "allow" {
				t.Errorf("ssh host = %s, want allow", got)
			}
			for _, command := range []string{"scp", "scp a b", "sftp", "sftp host", "rsync", "rsync a b"} {
				if got := remoteAction(t, []byte(second), command); got != "ask" {
					t.Errorf("%q = %s, want ask (migrated despite customization)", command, got)
				}
			}
		})
		t.Run(string(id)+"/seven of eight keys is untouched", func(t *testing.T) {
			_, second := injectTwice(t, id, seedWith(strings.Replace(all, `,"rsync *":"ask"`, "", 1)))
			for _, command := range []string{"ssh", "ssh host", "scp", "scp a b", "sftp", "sftp host", "rsync"} {
				if got := remoteAction(t, []byte(second), command); got != "ask" {
					t.Errorf("%q = %s, want ask (migrated a partial fingerprint)", command, got)
				}
			}
		})
	}
}
