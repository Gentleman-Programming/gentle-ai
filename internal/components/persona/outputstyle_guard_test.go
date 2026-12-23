package persona

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/gentleman-programming/gentle-ai/v5/internal/components/filemerge"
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
		// The merge accepts these, so the ownership check must read them too.
		{"user custom preserved with UTF-8 BOM", "\ufeff" + `{"outputStyle":"MyCustomStyle"}`, "MyCustomStyle"},
		{"user custom preserved with line comment", "{\n  // my style\n  \"outputStyle\": \"MyCustomStyle\"\n}\n", "MyCustomStyle"},
		{"user custom preserved with trailing comma", `{"outputStyle":"MyCustomStyle",}`, "MyCustomStyle"},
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
			settings, err := filemerge.UnmarshalJSONObject(content)
			if err != nil {
				t.Fatal(err)
			}
			if got := settings["outputStyle"]; got != tc.want {
				t.Fatalf("outputStyle = %v, want %q", got, tc.want)
			}
		})
	}
}
