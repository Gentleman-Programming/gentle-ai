package oddruntime

import (
	"context"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

var (
	spec    = regexp.MustCompile("(?m)^[ \\t]*(?:[-*+][ \\t]+)?Spec:[ \\t]*`?(odd/tasks/[^/\\\\\\s,`()]+\\.md)`?(?:[ \\t,.(]+)[^\\n]*?\\bT[0-9]+\\b")
	risk    = regexp.MustCompile(`(?m)(?:^[ \t]*(?:[-*+][ \t]+)?|[.!?][ \t]+)Risk:[ \t]*item[ \t]+[1-6]\b`)
	heading = regexp.MustCompile(`^ {0,3}#{1,6} `)
	bullet  = regexp.MustCompile(`^(?:[-*+]|\d+[.)])(?: +|$)`)
)

func hasTask(root *os.Root, prompt string) bool {
	if root == nil {
		return false
	}
	for _, m := range spec.FindAllStringSubmatch(prompt, -1) {
		info, err := root.Lstat(m[1])
		if err == nil && info.Mode().IsRegular() {
			return true
		}
	}
	return false
}

// Keep the literal prefix of each claim. Two globs sharing a prefix cannot
// establish independence, even if they might match different files.
func surfaces(root *os.Root, prompt string) map[string]bool {
	if root == nil {
		return nil
	}
	var section map[string]bool
	var sections []map[string]bool
	for line := range strings.SplitSeq(prompt, "\n") {
		line = strings.TrimRight(strings.TrimSuffix(line, "\r"), " ")
		if heading.MatchString(line) {
			section = nil
			if strings.EqualFold(line, "## Allowed edit surfaces") {
				section = map[string]bool{}
				sections = append(sections, section)
			}
			continue
		}
		if section == nil || line == "" {
			continue
		}
		name := bullet.ReplaceAllString(strings.TrimLeft(line, " "), "")
		if len(name) > 2 && name[0] == '`' && name[len(name)-1] == '`' {
			name = name[1 : len(name)-1]
		} else if strings.IndexFunc(name, unicode.IsSpace) >= 0 {
			return nil
		}
		name = strings.TrimPrefix(name, "./")
		if name == "." || !fs.ValidPath(name) || !filepath.IsLocal(name) || strings.HasPrefix(name, "~") || strings.ContainsAny(name, "`:\\{},\u2028\u2029") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
			return nil
		}
		if _, err := path.Match(name, ""); err != nil {
			return nil
		}
		section[name] = true
	}
	if len(sections) == 0 {
		return nil
	}
	for _, other := range sections[1:] {
		if !maps.Equal(sections[0], other) {
			return nil
		}
	}
	prefixes := map[string]bool{}
	for name := range sections[0] {
		prefix := ""
		for part := range strings.SplitSeq(name, "/") {
			if strings.ContainsAny(part, "*?[") {
				break
			}
			prefix = path.Join(prefix, part)
			info, err := root.Lstat(prefix)
			if err == nil && info.Mode()&os.ModeSymlink != 0 || err != nil && !os.IsNotExist(err) {
				return nil
			}
		}
		if prefix == "" {
			return nil
		}
		prefixes[norm.NFC.String(strings.ToLower(prefix))] = true
	}
	return prefixes
}

func disjoint(claims map[string]int) bool {
	for name, owner := range claims {
		for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
			if other, ok := claims[dir]; ok && other != owner {
				return false
			}
		}
	}
	return true
}

var commit = regexp.MustCompile("(?im)\\b(?:baseline|base|candidate)\\b(?:[ \\t]+(?:commit|sha|ref|revision))?[ \\t]*[:=][ \\t]*`?([0-9a-f]{7,64})(?:`|[ \\t\\r,;.]|$)")

// Ask Git once about explicit IDs only. Neither ambiguous names nor a failed
// lookup process establish a missing commit. Never run handoff commands.
func missingCommit(cwd, prompt string) bool {
	var ids strings.Builder
	for _, m := range commit.FindAllStringSubmatch(prompt, -1) {
		if strings.ContainsAny(m[1], "0123456789") && strings.ContainsAny(m[1], "abcdefABCDEF") {
			ids.WriteString(m[1] + "^{commit}\n")
		}
	}
	if ids.Len() == 0 {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "cat-file", "--batch-check")
	cmd.Dir = cwd
	cmd.Env = []string{"LC_ALL=C", "GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull}
	cmd.Stdin = strings.NewReader(ids.String())
	var diagnostics strings.Builder
	cmd.Stderr = &diagnostics
	out, err := cmd.Output()
	if err != nil || strings.Contains(diagnostics.String(), "ambiguous") {
		return false
	}
	for line := range strings.SplitSeq(string(out), "\n") {
		if strings.HasSuffix(line, " missing") {
			return true
		}
	}
	return false
}
