package engram

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A legacy gentle-ai write persisted the managed Antigravity global Engram entry
// with an extra boolean "disabled" key. That entry is still ours: it must be
// recognized as managed, and it must be removed when the plugin owns Engram.
// Recognizing only the 2-key shape preserved it forever and left agy exposing
// native mem_* tools beside Pi's engram server.
func TestIsManagedAntigravityGlobalEngramServerAcceptsLegacyDisabledKey(t *testing.T) {
	for _, tc := range []struct {
		name   string
		server map[string]any
		want   bool
	}{
		{
			name:   "two-key managed shape",
			server: map[string]any{"command": "/usr/local/bin/engram", "args": []any{"mcp"}},
			want:   true,
		},
		{
			name:   "legacy three-key shape with disabled false",
			server: map[string]any{"command": "/usr/local/bin/engram", "args": []any{"mcp"}, "disabled": false},
			want:   true,
		},
		{
			name:   "legacy three-key shape with disabled true",
			server: map[string]any{"command": "/usr/local/bin/engram", "args": []any{"mcp", "--tools=agent"}, "disabled": true},
			want:   true,
		},
		{
			name:   "disabled is not a boolean",
			server: map[string]any{"command": "/usr/local/bin/engram", "args": []any{"mcp"}, "disabled": "false"},
			want:   false,
		},
		{
			name:   "unknown extra key stays foreign",
			server: map[string]any{"command": "/usr/local/bin/engram", "args": []any{"mcp"}, "disabled": false, "env": map[string]any{"K": "V"}},
			want:   false,
		},
		{
			name:   "two keys plus unrelated third key stays foreign",
			server: map[string]any{"command": "/usr/local/bin/engram", "args": []any{"mcp"}, "timeout": 30},
			want:   false,
		},
		{
			name:   "foreign command is never managed",
			server: map[string]any{"command": "/opt/other/bin/other-mcp", "args": []any{"mcp"}, "disabled": false},
			want:   false,
		},
		{
			name:   "custom args stay foreign",
			server: map[string]any{"command": "/usr/local/bin/engram", "args": []any{"mcp", "--profile=custom"}, "disabled": false},
			want:   false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := isManagedAntigravityGlobalEngramServer(tc.server); got != tc.want {
				t.Fatalf("isManagedAntigravityGlobalEngramServer(%v) = %v, want %v", tc.server, got, tc.want)
			}
		})
	}
}

func writeAntigravityGlobalMCP(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "mcp_config.json")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(%q) error = %v", path, err)
	}
	return path
}

func TestRemoveManagedAntigravityGlobalEngramDropsLegacyDisabledEntry(t *testing.T) {
	path := writeAntigravityGlobalMCP(t, `{
  "mcpServers": {
    "context7": {"command": "npx", "args": ["-y", "@upstash/context7-mcp"]},
    "engram": {"command": "/usr/local/bin/engram", "args": ["mcp"], "disabled": false}
  }
}
`)
	removed, _, err := removeManagedAntigravityGlobalEngram(path)
	if err != nil {
		t.Fatalf("removeManagedAntigravityGlobalEngram error = %v", err)
	}
	if !removed {
		t.Fatalf("legacy 3-key managed entry was not removed")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile(%q) error = %v", path, err)
	}
	if strings.Contains(string(raw), `"engram"`) {
		t.Fatalf("managed engram key survived removal:\n%s", raw)
	}
	if !strings.Contains(string(raw), `"context7"`) {
		t.Fatalf("unrelated server was dropped:\n%s", raw)
	}
}

func TestRemoveManagedAntigravityGlobalEngramKeepsForeignEntries(t *testing.T) {
	for _, tc := range []struct {
		name    string
		content string
	}{
		{
			name: "extra unknown key",
			content: `{"mcpServers":{"engram":{"command":"/usr/local/bin/engram","args":["mcp"],"disabled":false,"env":{"K":"V"}}}}`,
		},
		{
			name: "custom command",
			content: `{"mcpServers":{"engram":{"command":"/opt/other/other-mcp","args":["mcp"],"disabled":false}}}`,
		},
		{
			name: "non-boolean disabled",
			content: `{"mcpServers":{"engram":{"command":"/usr/local/bin/engram","args":["mcp"],"disabled":"false"}}}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeAntigravityGlobalMCP(t, tc.content)
			removed, _, err := removeManagedAntigravityGlobalEngram(path)
			if err != nil {
				t.Fatalf("removeManagedAntigravityGlobalEngram error = %v", err)
			}
			if removed {
				t.Fatalf("foreign entry was removed")
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("ReadFile(%q) error = %v", path, err)
			}
			if string(raw) != tc.content {
				t.Fatalf("foreign entry was rewritten:\ngot:  %s\nwant: %s", raw, tc.content)
			}
		})
	}
}
