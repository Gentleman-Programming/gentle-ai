package releasepolicy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"gopkg.in/yaml.v3"
)

// productWebsite is the default Gentle AI website.
const productWebsite = "https://gentlemanprogramming.com/"

// TestPublishedHomepagesPointToTheProductWebsite pins issue 6461: the npm
// manifest and the Homebrew formula GoReleaser publishes must name the Gentle
// AI website instead of the GitHub repository.
func TestPublishedHomepagesPointToTheProductWebsite(t *testing.T) {
	root := filepath.Clean(filepath.Join("..", ".."))

	manifest, err := os.ReadFile(filepath.Join(root, "package.json"))
	if err != nil {
		t.Fatalf("read package.json: %v", err)
	}
	var npm struct {
		Homepage string `json:"homepage"`
	}
	if err := json.Unmarshal(manifest, &npm); err != nil {
		t.Fatalf("decode package.json: %v", err)
	}
	if npm.Homepage != productWebsite {
		t.Errorf("package.json homepage = %q, want %q", npm.Homepage, productWebsite)
	}

	configBytes, err := os.ReadFile(filepath.Join(root, ".goreleaser.yaml"))
	if err != nil {
		t.Fatalf("read .goreleaser.yaml: %v", err)
	}
	var config struct {
		Brews []struct {
			Homepage string `yaml:"homepage"`
		} `yaml:"brews"`
	}
	if err := yaml.Unmarshal(configBytes, &config); err != nil {
		t.Fatalf("decode .goreleaser.yaml: %v", err)
	}
	if len(config.Brews) != 1 {
		t.Fatalf("expected one Homebrew formula in .goreleaser.yaml, got %d", len(config.Brews))
	}
	if config.Brews[0].Homepage != productWebsite {
		t.Errorf(".goreleaser.yaml brews[0].homepage = %q, want %q", config.Brews[0].Homepage, productWebsite)
	}
}
