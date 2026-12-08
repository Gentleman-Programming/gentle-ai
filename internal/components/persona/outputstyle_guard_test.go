package persona

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/model"
)

// Injection must not clobber a user-owned outputStyle: it sets the managed style
// only when outputStyle is unset or already a managed value (#6129).
func TestInjectNeutralPreservesUserOutputStyle(t *testing.T) {
	for _, tc := range []struct {
		name     string
		existing string
		want     string
	}{
		{"user custom preserved", `{"outputStyle":"MyCustomStyle"}`, "MyCustomStyle"},
		{"managed Gentleman updated", `{"outputStyle":"Gentleman"}`, "Neutral"},
		{"unset gets managed", `{"permissions":{"allow":["Read"]}}`, "Neutral"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			settingsDir := filepath.Join(home, ".claude")
			if err := os.MkdirAll(settingsDir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(settingsDir, "settings.json"), []byte(tc.existing), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := Inject(home, claudeAdapter(), model.PersonaNeutral); err != nil {
				t.Fatal(err)
			}
			content, err := os.ReadFile(filepath.Join(settingsDir, "settings.json"))
			if err != nil {
				t.Fatal(err)
			}
			var settings map[string]any
			if err := json.Unmarshal(content, &settings); err != nil {
				t.Fatal(err)
			}
			if got := settings["outputStyle"]; got != tc.want {
				t.Fatalf("outputStyle = %v, want %q", got, tc.want)
			}
		})
	}
}
