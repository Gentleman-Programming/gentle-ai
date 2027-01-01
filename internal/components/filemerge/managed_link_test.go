package filemerge

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func linkOrSkip(t *testing.T, target, link string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
}

func TestResolveManagedPathFollowsLinksInsideRoot(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "dotfiles", "CLAUDE.md")
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	inner := filepath.Join(root, "inner.md")
	linkOrSkip(t, target, inner)
	outer := filepath.Join(root, ".claude", "CLAUDE.md")
	linkOrSkip(t, filepath.Join("..", "inner.md"), outer)

	got, err := ResolveManagedPath(root, outer)
	if err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(target)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("resolved = %q, want %q", got, want)
	}
	for _, path := range []string{target, filepath.Join(root, "missing.md")} {
		if got, err := ResolveManagedPath(root, path); err != nil || got != path {
			t.Fatalf("ResolveManagedPath(%q) = %q, %v; want it unchanged", path, got, err)
		}
	}
}

func TestResolveManagedPathRefusesUnsafeTargets(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "home")
	outside := filepath.Join(base, "outside.md")
	if err := os.MkdirAll(filepath.Join(root, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outside, []byte("private\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pivot := filepath.Join(root, "pivot")
	linkOrSkip(t, base, pivot)
	loop := filepath.Join(root, "loop.md")
	for name, tc := range map[string]struct{ target, want string }{
		"outside":               {outside, "is outside"},
		"outside through pivot": {filepath.Join(pivot, "outside.md"), "is outside"},
		"directory":             {filepath.Join(root, "dir"), "not a regular file"},
		"dangling":              {filepath.Join(root, "missing.md"), "refusing to follow symlink"},
		"loop":                  {loop, "refusing to follow symlink"},
	} {
		t.Run(name, func(t *testing.T) {
			link := filepath.Join(root, strings.ReplaceAll(name, " ", "-")+".md")
			linkOrSkip(t, tc.target, link)
			if got, err := ResolveManagedPath(root, link); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("ResolveManagedPath() = %q, %v; want error containing %q", got, err, tc.want)
			}
			if got := ManagedTarget(root, link); got != link {
				t.Fatalf("ManagedTarget() = %q; want the refused link itself", got)
			}
		})
	}
}

// OpenCode-family settings refuse links in every writer; restore may still
// write a linked one back.
func TestResolveManagedPathRefusesOpenCodeSettingsLinks(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, "settings")
	if err := os.WriteFile(target, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"opencode.json", "opencode.jsonc"} {
		link := filepath.Join(root, name)
		if err := os.Symlink(target, link); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		if got, err := ResolveManagedPath(root, link); err == nil {
			t.Fatalf("ResolveManagedPath(%s) = %q; want refusal", name, got)
		}
		if got := ManagedTarget(root, link); got != link {
			t.Fatalf("ManagedTarget(%s) = %q; want the link, which the writer refuses", name, got)
		}
		if got, err := ResolveLinkWithin(root, link); err != nil || got != target {
			t.Fatalf("ResolveLinkWithin(%s) = %q, %v; want %q", name, got, err, target)
		}
	}
}
