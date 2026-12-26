package cli

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/gentleman-programming/gentle-ai/v5/internal/components/filemerge"
	"github.com/gentleman-programming/gentle-ai/v5/internal/state"
)

// Only the operator-installed Codex hooks write this preference. Never infer
// consent from agent replies, tool output, a checkout or a previous receipt.
const (
	allowSessionPrompt  = "Allow RDD reviews for this session"
	revokeSessionPrompt = "Ask before RDD reviews"
)

func sessionConsentPath(id string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) || id == "" || strings.TrimSpace(id) != id {
		// refusal:by-design world-action: Only the host can supply session identity and home.
		return "", errors.New("review session identity unavailable; check the Codex session ID and home directory")
	}
	return filepath.Join(state.Dir(home), "review-sessions", fmt.Sprintf("%x", sha256.Sum256([]byte("codex:"+id)))), nil
}

// A concurrent grant can only publish for the generation it observed.
// Ending or revoking never waits for the grant write.
func readSessionValue(path string) string {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() != 64 {
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil || len(data) != 64 {
		return ""
	}
	return string(data)
}

func sessionScope(generation, root string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte("review-start:"+generation+":"+root)))
}

// Keep the new grant distinct from every legacy worktree digest. An upgrade
// cannot turn a previously narrow decision into session-wide consent.
func sessionGrant(generation, id string) string {
	return sessionScope(generation, "codex-session:"+id)
}

func sessionWorktree(root, worktree string) (string, error) {
	directory, err := reviewDirectoryID(root)
	if err != nil {
		return "", err
	}
	control, err := reviewDirectoryID(filepath.Join(root, ".git"))
	return sessionScope(worktree, directory+":"+control), err
}

func sessionAllowsReview(root, worktree, target string) (bool, error) {
	id := os.Getenv("CODEX_SESSION_ID")
	path, err := sessionConsentPath(id)
	if err != nil {
		return false, nil
	}
	dir := filepath.Join(filepath.Dir(path), sessionScope(id, root))
	asked := filepath.Join(dir, ".asked")
	if _, err := os.Lstat(path + ".asked"); !errors.Is(err, os.ErrNotExist) {
		asked = path + ".asked" // Retain pre-upgrade questions across resume.
	} else if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		// Pre-marker worktrees already have a directory. Never repair a
		// missing ledger there by replacing outstanding questions with none.
		if _, err := os.Lstat(dir + ".known"); !errors.Is(err, os.ErrNotExist) {
			// refusal:by-design world-action: Only the user can restore lost worktree history.
			return false, errors.New("restore the missing worktree question history before retrying START")
		}
		if err := os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
			return false, err
		}
		tmp, err := os.MkdirTemp(filepath.Dir(dir), ".questions-")
		if err != nil {
			return false, err
		}
		defer os.RemoveAll(tmp)
		if err := os.WriteFile(filepath.Join(tmp, ".asked"), nil, 0600); err != nil {
			return false, err
		}
		if err := os.Rename(tmp, dir); err != nil && !errors.Is(err, os.ErrExist) {
			return false, err
		}
	}
	key := sessionScope(target, root)
	const questionLimit = 1024 * 64
	info, err := os.Lstat(asked)
	if err != nil || !info.Mode().IsRegular() || info.Size()%64 != 0 {
		// refusal:by-design world-action: Only the original history can preserve outstanding prompts.
		return false, errors.New("review question history unavailable; restore it before retrying START")
	}
	f, err := os.OpenFile(asked, os.O_RDWR|os.O_APPEND, 0600)
	if err != nil {
		return false, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, questionLimit))
	if err != nil || int64(len(data)) < min(info.Size(), questionLimit) || len(data)%64 != 0 {
		// refusal:by-design world-action: The user must restore incomplete question history.
		return false, errors.New("incomplete review question history; restore it before retrying START")
	}
	// Mark an intact legacy ledger even if this target was already recorded.
	if _, err := os.Lstat(dir + ".known"); errors.Is(err, os.ErrNotExist) {
		if err := errors.Join(f.Sync(), filemerge.SyncDir(filepath.Dir(asked))); err != nil {
			return false, err
		}
		if _, err := filemerge.WriteFileAtomicMode(dir+".known", []byte("1"), 0600); err != nil {
			return false, err
		}
	} else if err != nil {
		return false, err
	}
	if len(data) == questionLimit || strings.Contains(string(data), key) {
		return false, nil
	}
	grant, generation := readSessionValue(path), readSessionValue(path+".active")
	if id == os.Getenv("CODEX_THREAD_ID") && generation != "" && worktree != "" && grant != "" {
		allowed := grant == sessionGrant(generation, id)
		if !allowed {
			// Grants written before session-wide consent remain worktree-only.
			identity, err := sessionWorktree(root, worktree)
			allowed = err == nil && grant == sessionScope(generation, identity)
		}
		if allowed {
			// Only authorize against an unchanged append-only question history.
			if latest, err := f.Stat(); err == nil && latest.Size() == int64(len(data)) {
				return true, nil
			}
		}
	}
	if _, err = io.WriteString(f, key); err != nil {
		return false, err
	}
	return false, f.Sync()
}

// Invalidate before cleanup. Windows may deny rename or removal while a
// reader has the generation open, even though truncation is permitted.
func invalidateSession(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !info.Mode().IsRegular() {
		// refusal:by-design world-action: A non-regular marker needs filesystem repair.
		return errors.New("invalid Codex session marker; check the review-sessions directory and permissions")
	}
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	current, err := f.Stat()
	if err != nil || !os.SameFile(info, current) {
		// refusal:by-design world-action: Only the session owner can stop concurrent hook changes.
		return errors.New("Codex review session changed; retry after concurrent hooks finish")
	}
	return f.Truncate(0)
}

func runSessionHook(in io.Reader, out io.Writer) error {
	var event struct {
		Event  string `json:"hook_event_name"`
		ID     string `json:"session_id"`
		Source string `json:"source"`
		Prompt string `json:"prompt"`
	}
	// Ignore unknown fields and never persist prompt or transcript data.
	data, err := io.ReadAll(io.LimitReader(in, 1<<20))
	if err != nil || json.Unmarshal(data, &event) != nil {
		// refusal:by-design world-action: The host must send valid hook JSON.
		return errors.New("invalid Codex review session event")
	}
	if event.Event == "UserPromptSubmit" && event.Prompt != allowSessionPrompt && event.Prompt != revokeSessionPrompt {
		return nil
	}
	if event.Event != "UserPromptSubmit" && event.Event != "SessionStart" && event.Event != "SessionEnd" {
		return nil
	}
	if event.Event == "SessionStart" && event.Source == "compact" {
		return nil
	}
	path, err := sessionConsentPath(event.ID)
	if err != nil {
		return err
	}
	active := path + ".active"
	if event.Event != "UserPromptSubmit" || event.Prompt == revokeSessionPrompt {
		if event.Event == "UserPromptSubmit" && readSessionValue(active) == "" {
			// refusal:by-design world-action: Codex must issue SessionStart before revocation.
			return errors.New("no active Codex review session; check SessionStart and restart Codex")
		}
		if err := invalidateSession(active); err != nil {
			return err
		}
		// These files are now inert, even if an open reader delays cleanup.
		_ = os.Remove(path)
	}
	if event.Event == "SessionEnd" || (event.Event == "SessionStart" && event.Source != "startup" && event.Source != "resume" && event.Source != "clear") {
		_ = os.Remove(active)
		return nil
	}
	if event.Event == "SessionStart" || event.Prompt == revokeSessionPrompt {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return err
		}
		var nonce [32]byte
		rand.Read(nonce[:])
		if _, err := filemerge.WriteFileAtomicMode(active, []byte(fmt.Sprintf("%x", nonce)), 0600); err != nil {
			return err
		}
		message := "RDD preference revoked. Restore any unavailable question history before retrying START."
		if event.Event == "SessionStart" {
			message = fmt.Sprintf("RDD: send %q to allow reviews across all repositories in this session only, or %q to revoke.", allowSessionPrompt, revokeSessionPrompt)
		}
		return json.NewEncoder(out).Encode(map[string]string{"systemMessage": message})
	}
	generation := readSessionValue(active)
	if generation == "" {
		// refusal:by-design world-action: Codex must issue SessionStart before granting.
		return errors.New("no active Codex review session; check SessionStart and restart Codex")
	}
	// No repository is required at prompt time. START still enforces both
	// global and clone-local policy before consulting this preference.
	global, err := readGlobalRDDMode()
	if err != nil {
		return err
	}
	if globalOnlyReviewModeStatus(global).Effective != "on" {
		return errors.New("RDD is disabled or unavailable globally; run gentle-ai review mode status --global-only before granting session consent")
	}
	scope := sessionGrant(generation, event.ID)
	result, err := filemerge.WriteFileAtomicMode(path, []byte(scope), 0600)
	if err != nil && !result.Changed && readSessionValue(path) != scope {
		return err
	}
	if readSessionValue(active) != generation {
		// refusal:by-design human-authority: Only the user can renew consent in a new generation.
		return errors.New("Codex review session changed; confirm your preference in the current session")
	}
	message := fmt.Sprintf("RDD preference recorded for all repositories in this Codex session. Restore any unavailable question history before START. No delivery permission. Send %q to revoke.", revokeSessionPrompt)
	if err != nil {
		message += " Grant may be active despite a storage error; durability not confirmed."
	}
	return json.NewEncoder(out).Encode(map[string]string{"systemMessage": message})
}
