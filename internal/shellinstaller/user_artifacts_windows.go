//go:build windows

package shellinstaller

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Preserve the Windows artifact/retained JSON ABI while sharing the fixed
// canonical Main producer. ZIP/custody/provision/activation stay platform-owned.
type userWindowsArtifact = userSnapshotArtifact

func userWindowsMainArtifact(commit, archiveSHA string) (userWindowsArtifact, error) {
	return userMainDescriptor(commit, archiveSHA)
}

func userWindowsLowerHex(value string, length int) bool {
	return userSnapshotLowerHex(value, length)
}

func userWindowsMainSnapshot(ctx context.Context) (userWindowsArtifact, []byte, error) {
	return userMainSnapshot(ctx)
}

func userWindowsMainFiles(ctx context.Context, data []byte, artifact userWindowsArtifact) (map[string]*zip.File, error) {
	return userMainSourceFiles(ctx, data, artifact)
}

func userWindowsCompareMain(ctx context.Context, data []byte, artifact userWindowsArtifact, destination string) error {
	files, err := userWindowsMainFiles(ctx, data, artifact)
	if err != nil {
		return err
	}
	err = filepath.WalkDir(destination, func(path string, entry os.DirEntry, cause error) error {
		if cause != nil || ctx.Err() != nil {
			return errors.Join(cause, ctx.Err())
		}
		relative, err := filepath.Rel(destination, path)
		if err != nil || relative == "." {
			return err
		}
		relative = filepath.ToSlash(relative)
		if _, err := userWindowsIdentity(path, true); err != nil {
			return err
		}
		if (relative == "node_modules" || relative == ".gentle-ai") && entry.IsDir() {
			return filepath.SkipDir // Verified separately against npm and SumDB custody.
		}
		file, exists := files[relative]
		if !exists || entry.IsDir() != (file == nil || file.FileInfo().IsDir()) {
			return errors.New("Main source exact set/type differs")
		}
		delete(files, relative)
		if entry.IsDir() {
			return nil
		}
		stream, err := file.Open()
		if err != nil {
			return err
		}
		original, readErr := io.ReadAll(io.LimitReader(stream, int64(file.UncompressedSize64)+1))
		closeErr := stream.Close()
		actual, actualErr := userWindowsRead(path, int64(file.UncompressedSize64))
		if cause := errors.Join(readErr, closeErr, actualErr); cause != nil || !bytes.Equal(original, actual) {
			return errors.Join(cause, errors.New("Main source bytes differ from retained archive"))
		}
		return nil
	})
	if err != nil || len(files) != 0 {
		return errors.Join(err, errors.New("Main source missing/extra members"))
	}
	return nil
}

func userWindowsMainRead(root string, manifest userWindowsManifest) (userWindowsArtifact, error) {
	artifact, err := userWindowsMainArtifact(manifest.MainCommit, manifest.MainArchiveSHA)
	if err != nil {
		return userWindowsArtifact{}, err
	}
	data, err := userWindowsRead(filepath.Join(root, "main.json"), 4096)
	canonical, _ := json.Marshal(artifact)
	if err != nil || string(data) != string(canonical) {
		return userWindowsArtifact{}, errors.Join(err, errors.New("retained Main descriptor differs"))
	}
	return artifact, nil
}

var userWindowsArtifacts = []userWindowsArtifact{
	{"https://nodejs.org/dist/v24.18.0/node-v24.18.0-win-x64.zip", "0ae68406b42d7725661da979b1403ec9926da205c6770827f33aac9d8f26e821", "node.zip", "node-v24.18.0-win-x64", 64 << 20, 0},
	{"https://go.dev/dl/go1.27.1.windows-amd64.zip", "a3911b5e0e1b1053f25ed0675f4c1c6aad1e2bfcf253df2b9be4caabd2edd95d", "go.zip", "go", 128 << 20, 78931360},
	{"https://github.com/sharkdp/fd/releases/download/v10.5.0/fd-v10.5.0-x86_64-pc-windows-msvc.zip", "a227701b8551c35a9931d9f6da75503cf86d88e182d71fb849a70864c5d57cd7", "fd.zip", "fd-v10.5.0-x86_64-pc-windows-msvc", 32 << 20, 1535063},
	{"https://github.com/BurntSushi/ripgrep/releases/download/15.2.0/ripgrep-15.2.0-x86_64-pc-windows-msvc.zip", "71b2fef860abe467217a538ff31de02f5258807c0129f771846f87bd029aafc5", "rg.zip", "ripgrep-15.2.0-x86_64-pc-windows-msvc", 32 << 20, 1789611},
}

// userWindowsDownloadCacheDirectory resolves, creates and owns the private
// per-user download cache directory below the real LOCALAPPDATA, which is
// resolved from the user token even when the sanitized worker environment
// omits LOCALAPPDATA. Only the fixed supplier archives in
// userWindowsArtifacts are cached, keyed by their exact archive name; the
// Main snapshot descriptor and every mutable/user artifact are acquired
// through their own path and are never routed through userWindowsAcquire.
// Every failure — an unresolvable LOCALAPPDATA, a creation error, a
// foreign/aliased cache identity or a cache path that overlaps the
// installation destination — is a bypass, never an install failure: caching
// is a pure optimization. The overlap refusal preserves the publication
// invariant that the destination is absent, or a completed owned
// installation, at the mandatory pre-publication re-inspection: this cache is
// created before publication, so a cache path that equals, contains or lives
// inside the destination would make the installer create its own destination
// and every fresh install would abort with "Windows selection changed before
// publication".
func userWindowsDownloadCacheDirectory(destination string) (string, bool) {
	local, err := userWindowsLocalAppData()
	if err != nil {
		return "", false
	}
	cache := filepath.Join(local, "gentle-shell", "cache", "downloads")
	if userWindowsCacheOverlaps(destination, cache) {
		return "", false
	}
	if _, err := os.Lstat(cache); err != nil {
		if !errors.Is(err, os.ErrNotExist) || os.MkdirAll(cache, 0700) != nil {
			return "", false
		}
	}
	if err := userWindowsPrivate(cache); err != nil {
		return "", false // Foreign, aliased or otherwise uncertain cache custody.
	}
	return cache, true
}

// userWindowsCacheOverlaps reports whether the optional download cache and the
// installation destination overlap in either direction, so the cache can never
// create the destination before the pre-publication re-inspection. Paths that
// share only a textual prefix (…\gentle-shell and …\gentle-shell2) are
// siblings and do not overlap.
func userWindowsCacheOverlaps(destination, cache string) bool {
	return userWindowsPathWithin(destination, cache) || userWindowsPathWithin(cache, destination)
}

// userWindowsPathWithin reports whether child is parent or lives below it. An
// unrepresentable relationship is reported as containment: an uncertain cache
// path is refused rather than allowed to touch the destination.
//
// Two different drive letters are the one exception: filepath.Rel fails for
// them, but they provably cannot contain each other, and treating that failure
// as containment would disable the cache for every destination off the cache's
// drive. Only plain drive-letter volumes (C: vs d:, compared
// case-insensitively) qualify: a UNC share or a \\?\ spelling can name the
// same storage as a drive letter, so those keep failing closed.
func userWindowsPathWithin(parent, child string) bool {
	if parent == "" || child == "" {
		return false
	}
	parent, child = filepath.Clean(parent), filepath.Clean(child)
	parentVolume, childVolume := filepath.VolumeName(parent), filepath.VolumeName(child)
	if userWindowsDriveLetter(parentVolume) && userWindowsDriveLetter(childVolume) && !strings.EqualFold(parentVolume, childVolume) {
		return false
	}
	relative, err := filepath.Rel(parent, child)
	if err != nil {
		return true
	}
	return relative == "." || (relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)))
}

// userWindowsDownloadCacheHit returns cached archive bytes only when the
// exact-name entry is owned (no reparse point, current-SID owner, private
// DACL, NTFS, canonical path), stays within the artifact byte bound and
// matches the artifact descriptor's exact size and SHA-256. Anything else is
// a miss; unverified cache bytes are never returned.
func userWindowsDownloadCacheHit(ctx context.Context, artifact userWindowsArtifact, destination string) ([]byte, bool) {
	if ctx.Err() != nil {
		return nil, false
	}
	cache, ok := userWindowsDownloadCacheDirectory(destination)
	if !ok {
		return nil, false
	}
	entry := filepath.Join(cache, artifact.Archive)
	data, err := userWindowsRead(entry, artifact.Bound)
	if err != nil {
		return nil, false
	}
	if (artifact.Size != 0 && int64(len(data)) != artifact.Size) || userWindowsSHA(data) != artifact.SHA {
		// A partial or corrupt entry (for example left by a crash) would
		// otherwise fail verification on every run: discard it so the
		// verified download can take its place.
		userWindowsDownloadCacheDiscard(entry)
		return nil, false
	}
	return data, true
}

// userWindowsDownloadCacheDiscard removes entry only when it is an owned
// regular file (current-SID owner, single link, no reparse point) inside the
// already verified cache directory. Anything else is left untouched.
func userWindowsDownloadCacheDiscard(entry string) {
	info, err := os.Lstat(entry)
	if err != nil || !info.Mode().IsRegular() {
		return
	}
	if _, err := userWindowsIdentity(entry, true); err != nil {
		return
	}
	_ = os.Remove(entry)
}

// userWindowsDownloadCacheStore best-effort retains already verified supplier
// bytes under their exact archive name. The bytes are written to a private
// temporary name first and renamed into place, so a crash never leaves a
// partial entry under the final name. Any failure is dropped and the
// temporary file removed; an entry another concurrent install already stored
// is replaced by these equally verified bytes (and every entry is re-verified
// before any later read).
func userWindowsDownloadCacheStore(artifact userWindowsArtifact, data []byte, destination string) {
	cache, ok := userWindowsDownloadCacheDirectory(destination)
	if !ok {
		return
	}
	entry := filepath.Join(cache, artifact.Archive)
	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return
	}
	temporary := entry + ".partial-" + hex.EncodeToString(suffix[:])
	if err := userWindowsWrite(temporary, data); err != nil {
		if !errors.Is(err, os.ErrExist) {
			_ = os.Remove(temporary) // Only this call created the random name.
		}
		return
	}
	if err := os.Rename(temporary, entry); err != nil {
		_ = os.Remove(temporary)
	}
}

// userWindowsAcquire returns the pinned supplier archive bytes for target:
// served from the optional download cache when it holds a verified entry and
// downloaded otherwise. The cache is only consulted when it cannot overlap the
// installation destination; a refused cache is a bypass, never an install
// failure.
func userWindowsAcquire(ctx context.Context, artifact userWindowsArtifact, target, destination string) ([]byte, error) {
	if data, hit := userWindowsDownloadCacheHit(ctx, artifact, destination); hit {
		if err := userWindowsWrite(target, data); err != nil {
			return nil, err
		}
		return data, nil
	}
	data, err := userWindowsAcquireNetwork(ctx, artifact)
	if err != nil {
		return nil, err // A failed download never writes the cache.
	}
	if err := userWindowsWrite(target, data); err != nil {
		return nil, err
	}
	userWindowsDownloadCacheStore(artifact, data, destination)
	return data, nil
}

// userWindowsSupplierRedirect admits at most four HTTPS redirect hops without
// userinfo or fragment to the fixed supplier hosts or a GitHub release-asset
// host under githubusercontent.com. The pinned SHA/size, not the host,
// authenticate the bytes.
func userWindowsSupplierRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > 4 || req.URL.Scheme != "https" || req.URL.User != nil || req.URL.Fragment != "" {
		return errors.New("Windows supplier redirect refused")
	}
	host := req.URL.Hostname()
	if host != "nodejs.org" && host != "dl.google.com" && !userDownloadGitHubAssetHost(host) {
		return errors.New("Windows supplier redirect host refused")
	}
	return nil
}

// userWindowsAcquireNetwork downloads one pinned supplier archive. Connect,
// TLS and response-header timeouts bound each attempt, an inactivity timeout
// bounds the body and userDownloadCeiling bounds the whole acquisition, so a
// slow but progressing transfer completes. Transient failures are retried a
// bounded number of times; a digest/size mismatch never is.
func userWindowsAcquireNetwork(ctx context.Context, artifact userWindowsArtifact) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, userDownloadCeiling)
	defer cancel()
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.DisableCompression = true
	transport.ResponseHeaderTimeout = 30 * time.Second
	client := &http.Client{Transport: userDownloadIdle(transport, userDownloadIdleTimeout), CheckRedirect: userWindowsSupplierRedirect}
	defer transport.CloseIdleConnections()
	var data []byte
	err := userDownloadRetry(ctx, func(ctx context.Context) error {
		var attemptErr error
		data, attemptErr = userWindowsFetchOnce(ctx, client, artifact)
		return attemptErr
	})
	return data, err
}

func userWindowsFetchOnce(ctx context.Context, client *http.Client, artifact userWindowsArtifact) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, artifact.URL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept-Encoding", "identity")
	response, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if err := userDownloadStatus(response.StatusCode); err != nil {
		return nil, errors.Join(err, errors.New("Windows supplier status refused"))
	}
	if response.ContentLength > artifact.Bound {
		return nil, errors.New("Windows supplier byte bound refused")
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, artifact.Bound+1))
	if err != nil || int64(len(data)) > artifact.Bound || (artifact.Size != 0 && int64(len(data)) != artifact.Size) || userWindowsSHA(data) != artifact.SHA {
		return nil, errors.Join(err, errors.New("Windows supplier digest/size differs"))
	}
	return data, nil
}

// Parsing/extraction is reached only inside the qualified Windows worker.
// ZIP names, link modes, duplicates and aggregate inflation are checked before
// publishing any extracted object. Archives remain retained for later readback.
func userWindowsZIP(ctx context.Context, data []byte, artifact userWindowsArtifact, destination, member string) ([]byte, error) {
	reader, err := userSnapshotZIP(ctx, data, artifact)
	if err != nil {
		return nil, err
	}
	var selected []byte
	for _, file := range reader.File {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if file.FileInfo().IsDir() || (member != "" && file.Name != member) {
			continue
		}
		stream, err := file.Open()
		if err != nil {
			return nil, err
		}
		content, readErr := io.ReadAll(io.LimitReader(stream, int64(file.UncompressedSize64)+1))
		closeErr := stream.Close()
		if err := errors.Join(readErr, closeErr); err != nil || uint64(len(content)) != file.UncompressedSize64 {
			return nil, errors.Join(err, errors.New("Windows archive physical member differs"))
		}
		if member != "" {
			selected = content
			continue
		}
		relative := strings.TrimPrefix(file.Name, artifact.Prefix+"/")
		if relative == file.Name {
			return nil, errors.New("Windows archive root is not a regular member")
		}
		target := filepath.Join(destination, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return nil, err
		}
		if err := userWindowsWrite(target, content); err != nil {
			return nil, err
		}
	}
	if member != "" && selected == nil {
		return nil, fmt.Errorf("Windows archive member missing: %s", member)
	}
	return selected, nil
}

// userWindowsDriveLetter reports whether volume is a plain drive letter such as C:.
func userWindowsDriveLetter(volume string) bool {
	return len(volume) == 2 && volume[1] == ':' && (volume[0]|0x20) >= 'a' && (volume[0]|0x20) <= 'z'
}
