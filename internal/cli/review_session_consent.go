package cli

import (
	"context"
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
	"github.com/gentleman-programming/gentle-ai/v5/internal/reviewtransaction"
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
		return "", errors.New("review session identity unavailable")
	}
	return filepath.Join(state.Dir(home), "review-sessions", fmt.Sprintf("%x", sha256.Sum256([]byte("codex:"+id)))), nil
}

// A concurrent grant can only publish for the generation it observed.
// Ending or revoking never waits for the grant's repository checks.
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

func sessionAllowsReview(root, target string) (bool, error) {
	id := os.Getenv("CODEX_SESSION_ID")
	// A delegated tool process can inherit the parent session but runs in
	// its own thread. An unknown or inconsistent host must still ask.
	if id == "" || id != os.Getenv("CODEX_THREAD_ID") {
		return false, nil
	}
	path, err := sessionConsentPath(id)
	if err != nil {
		return false, nil
	}
	grant := readSessionValue(path)
	generation := readSessionValue(path + ".active")
	// An opt-in is prospective. Remember only question fingerprints, never
	// answers. Keep them across revocation and compaction until session end.
	asked := path + ".asked"
	key := sessionScope(target, root)
	const questionLimit = 1024 * 64
	info, err := os.Lstat(asked)
	if generation == "" && errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size()%64 != 0 {
		return false, errors.New("review question history unavailable; restore it before retrying START")
	}
	f, err := os.OpenFile(asked, os.O_RDWR|os.O_APPEND, 0600)
	if err != nil {
		return false, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, questionLimit))
	if err != nil || int64(len(data)) < min(info.Size(), questionLimit) || len(data)%64 != 0 {
		return false, errors.New("incomplete review question history; retry START")
	}
	if len(data) == questionLimit || strings.Contains(string(data), key) {
		return false, nil
	}
	if generation != "" && target != "" && grant == sessionScope(generation, root) {
		return true, nil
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
		return errors.New("invalid Codex session marker")
	}
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	current, err := f.Stat()
	if err != nil || !os.SameFile(info, current) {
		return errors.New("Codex review session changed")
	}
	return f.Truncate(0)
}

func runSessionHook(in io.Reader, out io.Writer) error {
	var event struct {
		Event  string `json:"hook_event_name"`
		ID     string `json:"session_id"`
		Source string `json:"source"`
		Cwd    string `json:"cwd"`
		Prompt string `json:"prompt"`
	}
	// Ignore unknown fields and never persist prompt or transcript data.
	data, err := io.ReadAll(io.LimitReader(in, 1<<20))
	if err != nil || json.Unmarshal(data, &event) != nil {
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
			return errors.New("no active Codex review session")
		}
		if err := invalidateSession(active); err != nil {
			return err
		}
		// These files are now inert, even if an open reader delays cleanup.
		_ = os.Remove(path)
	}
	if event.Event == "SessionEnd" || (event.Event == "SessionStart" && event.Source != "startup" && event.Source != "resume" && event.Source != "clear") {
		_ = os.Remove(active)
		_ = os.Remove(path + ".asked")
		return nil
	}
	if event.Event == "SessionStart" || event.Prompt == revokeSessionPrompt {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return err
		}
		if event.Event == "SessionStart" {
			// Only session initialization may create the question history.
			if f, err := os.OpenFile(path+".asked", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600); err == nil {
				if err := f.Close(); err != nil {
					return err
				}
			} else if !errors.Is(err, os.ErrExist) {
				return err
			}
		}
		var nonce [32]byte
		rand.Read(nonce[:])
		if _, err := filemerge.WriteFileAtomicMode(active, []byte(fmt.Sprintf("%x", nonce)), 0600); err != nil {
			return err
		}
		message := "RDD will ask before subsequent reviews."
		if event.Event == "SessionStart" {
			message = fmt.Sprintf("RDD: send %q in a Git workspace to allow reviews for this session only, or %q to revoke.", allowSessionPrompt, revokeSessionPrompt)
		}
		return json.NewEncoder(out).Encode(map[string]string{"systemMessage": message})
	}
	generation := readSessionValue(active)
	if generation == "" {
		return errors.New("no active Codex review session")
	}
	if !filepath.IsAbs(event.Cwd) {
		return errors.New("review consent requires an absolute workspace")
	}
	ctx := context.Background()
	root, err := (reviewtransaction.SnapshotBuilder{Repo: event.Cwd}).ResolveRepositoryRoot(ctx)
	if err != nil {
		return err
	}
	global, err := readGlobalRDDMode()
	if err != nil {
		return err
	}
	if _, err = reviewtransaction.AuthorizeRDDOperation(ctx, root, global, reviewtransaction.RDDOperationStart); err != nil {
		return err
	}
	if _, err = filemerge.WriteFileAtomicMode(path, []byte(sessionScope(generation, root)), 0600); err != nil {
		return err
	}
	if readSessionValue(active) != generation {
		return errors.New("Codex review session changed")
	}
	message := fmt.Sprintf("RDD reviews allowed for this session in %s. No delivery permission granted. Send %q to revoke.", root, revokeSessionPrompt)
	return json.NewEncoder(out).Encode(map[string]string{"systemMessage": message})
}
