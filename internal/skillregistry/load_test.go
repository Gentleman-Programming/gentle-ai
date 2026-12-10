package skillregistry

import (
	"os"
	"path/filepath"
	"testing"
)

const curatedRegistry = "# Skill Registry — curated\n\n| Skill | Trigger / description | Scope | Path |\n| --- | --- | --- | --- |\n| `x` | y | z | `/p` |\n"

func writeCurated(t *testing.T, home string) string {
	t.Helper()
	src := filepath.Join(home, "curated.md")
	if err := os.WriteFile(src, []byte(curatedRegistry), 0o644); err != nil {
		t.Fatal(err)
	}
	return src
}

func TestLoadInstallsCuratedRegistryAndMarksLoaded(t *testing.T) {
	cwd, home := t.TempDir(), t.TempDir()
	res, err := Load(cwd, home, writeCurated(t, home))
	if err != nil {
		t.Fatal(err)
	}
	if res.Reason != "manually-loaded" {
		t.Errorf("Reason = %q, want manually-loaded", res.Reason)
	}
	got, err := os.ReadFile(filepath.Join(cwd, RegistryRelPath))
	if err != nil || string(got) != curatedRegistry {
		t.Fatalf("registry bytes differ from curated input: %v", err)
	}
	if cache := readRegistryCache(filepath.Join(cwd, CacheRelPath)); !cache.Loaded {
		t.Error("cache not marked loaded")
	}
}

func TestLoadRejectsInvalidCuratedRegistry(t *testing.T) {
	cwd, home := t.TempDir(), t.TempDir()
	src := filepath.Join(home, "bad.md")
	if err := os.WriteFile(src, []byte("not a registry"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(cwd, home, src); err == nil {
		t.Fatal("expected error for a non-registry document")
	}
	if _, err := os.Stat(filepath.Join(cwd, RegistryRelPath)); !os.IsNotExist(err) {
		t.Error("invalid load wrote the registry")
	}
}

func TestLoadRejectsEmptyPath(t *testing.T) {
	if _, err := Load(t.TempDir(), t.TempDir(), "   "); err == nil {
		t.Fatal("expected error for an empty load path")
	}
}

func TestRefreshPreservesLoadedRegistry(t *testing.T) {
	cwd, home := t.TempDir(), t.TempDir()
	if _, err := Load(cwd, home, writeCurated(t, home)); err != nil {
		t.Fatal(err)
	}
	res, err := Regenerate(cwd, home, false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Reason != "manually-loaded" || res.Regenerated {
		t.Fatalf("refresh did not preserve the loaded registry: %+v", res)
	}
	got, _ := os.ReadFile(filepath.Join(cwd, RegistryRelPath))
	if string(got) != curatedRegistry {
		t.Error("refresh overwrote the curated registry")
	}
}

func TestRefreshForceRegeneratesLoadedRegistry(t *testing.T) {
	cwd, home := t.TempDir(), t.TempDir()
	if _, err := Load(cwd, home, writeCurated(t, home)); err != nil {
		t.Fatal(err)
	}
	res, err := Regenerate(cwd, home, true)
	if err != nil {
		t.Fatal(err)
	}
	if res.Reason == "manually-loaded" {
		t.Error("--force did not return to generated mode")
	}
	if cache := readRegistryCache(filepath.Join(cwd, CacheRelPath)); cache.Loaded {
		t.Error("--force did not clear the loaded marker")
	}
}
