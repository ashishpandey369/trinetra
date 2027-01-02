package worldsync

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"minehost/internal/config"
	"minehost/internal/download"
)

const (
	bundleFileName = "world-bundle.zip"
	lockFileName   = "active-host.json"
)

// ProgressFunc reports uploaded bytes and total bytes during world bundle transfer.
type ProgressFunc func(done, total int64)

type countingReader struct {
	r          io.Reader
	done       int64
	total      int64
	lastReport time.Time
	cb         ProgressFunc
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if n > 0 {
		c.done += int64(n)
		if c.cb != nil && (time.Since(c.lastReport) >= 120*time.Millisecond || err == io.EOF) {
			c.cb(c.done, c.total)
			c.lastReport = time.Now()
		}
	}
	return n, err
}

// Provider abstracts online/shared cloud storage for world-bundle.zip + active-host.json.
type Provider interface {
	ReadLock(ctx context.Context) (*LockInfo, error)
	WriteLock(ctx context.Context, lock LockInfo) error
	UploadBundle(ctx context.Context, localZipPath string, onProgress ProgressFunc) error
	DownloadBundle(ctx context.Context, destZipPath string) error
	Test(ctx context.Context) error
}

// buildProvider instantiates the selected storage backend from Config.
func buildProvider(cfg Config) (Provider, error) {
	switch cfg.Provider {
	case ProviderFolder:
		dir := strings.TrimSpace(cfg.FolderPath)
		if dir == "" {
			return nil, fmt.Errorf("shared folder path is required")
		}
		return &folderProvider{dir: dir}, nil

	case ProviderWebDAV:
		base := normalizeWebDAVURL(cfg.WebDAVURL)
		if base == "" {
			return nil, fmt.Errorf("WebDAV folder URL is required (e.g. Koofr, Nextcloud, pCloud)")
		}
		return &webdavProvider{
			baseURL:  base,
			username: strings.TrimSpace(cfg.WebDAVUser),
			password: cfg.WebDAVPass,
		}, nil

	case ProviderGitHub:
		repo := strings.TrimSpace(cfg.GitHubRepo)
		token := strings.TrimSpace(cfg.GitHubToken)
		if repo == "" || !strings.Contains(repo, "/") {
			return nil, fmt.Errorf("GitHub repository must be in owner/repo format")
		}
		if token == "" {
			return nil, fmt.Errorf("GitHub personal access token is required for direct upload/download")
		}
		tag := "world-sync-" + cfg.ServerID
		return &githubReleaseProvider{
			repo:  repo,
			token: token,
			tag:   tag,
		}, nil

	default:
		return nil, fmt.Errorf("cloud sync is not configured yet (choose GitHub Release Slot, WebDAV Cloud Drive, or Shared Folder)")
	}
}

// --- 1. Local / Synced Folder Provider (Google Drive Desktop, OneDrive, Dropbox, Syncthing, LAN) ---

type folderProvider struct {
	dir string
}

func (p *folderProvider) ReadLock(ctx context.Context) (*LockInfo, error) {
	_ = ctx
	data, err := os.ReadFile(filepath.Join(p.dir, lockFileName))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var lock LockInfo
	if err := json.Unmarshal(data, &lock); err != nil {
		return nil, err
	}
	return &lock, nil
}

func (p *folderProvider) WriteLock(ctx context.Context, lock LockInfo) error {
	_ = ctx
	if err := os.MkdirAll(p.dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(lock, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(p.dir, lockFileName+".tmp")
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(p.dir, lockFileName))
}

func (p *folderProvider) UploadBundle(ctx context.Context, localZipPath string, onProgress ProgressFunc) error {
	_ = ctx
	if err := os.MkdirAll(p.dir, 0o755); err != nil {
		return err
	}
	src, err := os.Open(localZipPath)
	if err != nil {
		return err
	}
	defer src.Close()
	st, err := src.Stat()
	if err != nil {
		return err
	}
	var r io.Reader = src
	if onProgress != nil {
		onProgress(0, st.Size())
		r = &countingReader{r: src, total: st.Size(), cb: onProgress}
	}
	dest := filepath.Join(p.dir, bundleFileName)
	tmp := dest + ".tmp"
	if err := writeToFile(tmp, r); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if onProgress != nil {
		onProgress(st.Size(), st.Size())
	}
	return os.Rename(tmp, dest)
}

func (p *folderProvider) DownloadBundle(ctx context.Context, destZipPath string) error {
	_ = ctx
	src := filepath.Join(p.dir, bundleFileName)
	if _, err := os.Stat(src); err != nil {
		return fmt.Errorf("world bundle not found in shared folder: %s", src)
	}
	return copyFile(src, destZipPath)
}

func (p *folderProvider) Test(ctx context.Context) error {
	_ = ctx
	if err := os.MkdirAll(p.dir, 0o755); err != nil {
		return err
	}
	probe := filepath.Join(p.dir, ".minehost-write-test")
	if err := os.WriteFile(probe, []byte("ok"), 0o644); err != nil {
		return fmt.Errorf("folder is not writable: %w", err)
	}
	_ = os.Remove(probe)
	return nil
}

// --- 2. WebDAV Provider (Direct HTTPS — Koofr, Nextcloud, OwnCloud, pCloud, Box, etc. — zero extra apps!) ---

type webdavProvider struct {
	baseURL  string
	username string
	password string
}

// normalizeWebDAVURL percent-encodes each path segment (handles spaces & special chars in folder names)
// without double-encoding already-escaped segments.
func normalizeWebDAVURL(raw string) string {
	s := strings.TrimRight(strings.TrimSpace(raw), "/")
	if s == "" {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return s
	}
	rawParts := strings.Split(strings.TrimRight(u.Path, "/"), "/")
	encParts := make([]string, len(rawParts))
	for i, seg := range rawParts {
		if seg == "" {
			continue
		}
		if unesc, uErr := url.PathUnescape(seg); uErr == nil {
			seg = unesc
		}
		encParts[i] = url.PathEscape(seg)
	}
	u.RawPath = strings.Join(encParts, "/")
	u.Path = strings.Join(rawParts, "/")
	return strings.TrimRight(u.String(), "/")
}

func (p *webdavProvider) fileURL(name string) string {
	return p.baseURL + "/" + url.PathEscape(name)
}

func (p *webdavProvider) do(ctx context.Context, method, url string, body io.Reader, contentLength int64) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", config.UserAgent)
	if p.username != "" || p.password != "" {
		req.SetBasicAuth(p.username, p.password)
	}
	if contentLength >= 0 {
		req.ContentLength = contentLength
	}
	return download.Client.Do(req)
}

func (p *webdavProvider) ReadLock(ctx context.Context) (*LockInfo, error) {
	rctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	resp, err := p.do(rctx, http.MethodGet, p.fileURL(lockFileName), nil, -1)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("WebDAV GET lock returned HTTP %d", resp.StatusCode)
	}
	var lock LockInfo
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&lock); err != nil {
		return nil, err
	}
	return &lock, nil
}

func (p *webdavProvider) ensureCollection(ctx context.Context) error {
	mkResp, err := p.do(ctx, "MKCOL", p.baseURL, nil, 0)
	if err == nil {
		code := mkResp.StatusCode
		_ = mkResp.Body.Close()
		if code == http.StatusUnauthorized || code == http.StatusForbidden {
			return fmt.Errorf("login failed (HTTP %d) — use your generated Koofr App Password, NOT your main login password", code)
		}
		if code != http.StatusConflict && code != http.StatusNotFound {
			return nil
		}
	}
	// Parent folder(s) missing (HTTP 409/404): create each nested segment under the root path.
	schemeEnd := strings.Index(p.baseURL, "://")
	if schemeEnd < 0 {
		return nil
	}
	rest := p.baseURL[schemeEnd+3:]
	parts := strings.Split(rest, "/")
	if len(parts) <= 2 {
		return nil
	}
	cur := p.baseURL[:schemeEnd+3] + parts[0]
	for _, seg := range parts[1:] {
		if seg == "" {
			continue
		}
		cur += "/" + seg
		if r, e := p.do(ctx, "MKCOL", cur, nil, 0); e == nil {
			_ = r.Body.Close()
		}
	}
	return nil
}

func (p *webdavProvider) WriteLock(ctx context.Context, lock LockInfo) error {
	rctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	_ = p.ensureCollection(rctx)
	data, err := json.MarshalIndent(lock, "", "  ")
	if err != nil {
		return err
	}
	resp, err := p.do(rctx, http.MethodPut, p.fileURL(lockFileName), bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("WebDAV PUT lock returned HTTP %d", resp.StatusCode)
	}
	return nil
}

func (p *webdavProvider) UploadBundle(ctx context.Context, localZipPath string, onProgress ProgressFunc) error {
	_ = p.ensureCollection(ctx)
	f, err := os.Open(localZipPath)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	var body io.Reader = f
	if onProgress != nil {
		onProgress(0, st.Size())
		body = &countingReader{r: f, total: st.Size(), cb: onProgress}
	}
	resp, err := p.do(ctx, http.MethodPut, p.fileURL(bundleFileName), body, st.Size())
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("WebDAV upload failed (HTTP %d)", resp.StatusCode)
	}
	if onProgress != nil {
		onProgress(st.Size(), st.Size())
	}
	return nil
}

func (p *webdavProvider) DownloadBundle(ctx context.Context, destZipPath string) error {
	resp, err := p.do(ctx, http.MethodGet, p.fileURL(bundleFileName), nil, -1)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("WebDAV download failed (HTTP %d)", resp.StatusCode)
	}
	return writeToFile(destZipPath, resp.Body)
}

func (p *webdavProvider) Test(ctx context.Context) error {
	if !strings.HasPrefix(strings.ToLower(p.baseURL), "http://") && !strings.HasPrefix(strings.ToLower(p.baseURL), "https://") {
		return fmt.Errorf("folder URL must start with https:// (for Koofr: https://app.koofr.net/dav/Koofr/MineHost-SMP)")
	}
	if p.username == "" || p.password == "" {
		return fmt.Errorf("enter both your Koofr email and generated App Password first (click 'Get App Password' to create one)")
	}
	rctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	// Ensure folder exists (including nested parent folders when possible).
	if err := p.ensureCollection(rctx); err != nil {
		return err
	}
	probeURL := p.fileURL(".minehost-check")
	putResp, err := p.do(rctx, http.MethodPut, probeURL, strings.NewReader("ok"), 2)
	if err != nil {
		return fmt.Errorf("could not reach cloud drive: %w", err)
	}
	code := putResp.StatusCode
	_ = putResp.Body.Close()
	if code == http.StatusUnauthorized || code == http.StatusForbidden {
		return fmt.Errorf("login failed (HTTP %d) — double-check your Koofr email & generated App Password", code)
	}
	if code < 200 || code >= 300 {
		return fmt.Errorf("cloud write test failed (HTTP %d) — verify the WebDAV folder URL exists", code)
	}
	if delResp, err := p.do(rctx, http.MethodDelete, probeURL, nil, -1); err == nil {
		_ = delResp.Body.Close()
	}
	return nil
}

// --- 3. GitHub Releases Slot Provider (Zero extra apps, up to 2 GB per file, overwrites 1 release tag!) ---

type githubReleaseProvider struct {
	repo  string
	token string
	tag   string
}

type ghRel struct {
	ID        int64  `json:"id"`
	UploadURL string `json:"upload_url"`
	Assets    []struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
		URL  string `json:"url"`
	} `json:"assets"`
}

func (p *githubReleaseProvider) apiDo(ctx context.Context, method, url string, body io.Reader, contentType string, contentLen int64) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", config.UserAgent)
	req.Header.Set("Authorization", "Bearer "+p.token)
	req.Header.Set("Accept", "application/vnd.github+json")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if contentLen >= 0 {
		req.ContentLength = contentLen
	}
	return download.Client.Do(req)
}

func (p *githubReleaseProvider) getOrCreateRelease(ctx context.Context, create bool) (*ghRel, error) {
	getURL := fmt.Sprintf("https://api.github.com/repos/%s/releases/tags/%s", p.repo, p.tag)
	resp, err := p.apiDo(ctx, http.MethodGet, getURL, nil, "", -1)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		var rel ghRel
		if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
			return nil, err
		}
		return &rel, nil
	}
	if resp.StatusCode != http.StatusNotFound || !create {
		if resp.StatusCode == http.StatusNotFound {
			return nil, nil
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("GitHub API HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	payload, _ := json.Marshal(map[string]any{
		"tag_name":   p.tag,
		"name":       "MineHost World Sync (" + p.tag + ")",
		"body":       "Automated world hand-off storage slot managed by MineHost.",
		"prerelease": true,
	})
	cURL := fmt.Sprintf("https://api.github.com/repos/%s/releases", p.repo)
	cResp, err := p.apiDo(ctx, http.MethodPost, cURL, bytes.NewReader(payload), "application/json", int64(len(payload)))
	if err != nil {
		return nil, err
	}
	defer cResp.Body.Close()
	if cResp.StatusCode < 200 || cResp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(cResp.Body, 512))
		return nil, fmt.Errorf("create GitHub sync release HTTP %d: %s", cResp.StatusCode, strings.TrimSpace(string(body)))
	}
	var rel ghRel
	if err := json.NewDecoder(cResp.Body).Decode(&rel); err != nil {
		return nil, err
	}
	return &rel, nil
}

func (p *githubReleaseProvider) uploadAsset(ctx context.Context, name, contentType string, r io.Reader, size int64) error {
	rel, err := p.getOrCreateRelease(ctx, true)
	if err != nil {
		return err
	}

	// Safe upload-first flow: upload new asset under a temporary name BEFORE deleting the previous
	// good copy, so a dropped connection mid-upload never destroys your backup.
	tmpName := name + ".uploading"
	for _, a := range rel.Assets {
		if a.Name == tmpName {
			delURL := fmt.Sprintf("https://api.github.com/repos/%s/releases/assets/%d", p.repo, a.ID)
			if dResp, dErr := p.apiDo(ctx, http.MethodDelete, delURL, nil, "", -1); dErr == nil {
				_ = dResp.Body.Close()
			}
		}
	}

	uploadBase := strings.Split(rel.UploadURL, "{")[0]
	upURL := uploadBase + "?name=" + tmpName
	resp, err := p.apiDo(ctx, http.MethodPost, upURL, r, contentType, size)
	if err != nil {
		return err
	}
	bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("GitHub asset upload HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(bodyBytes)))
	}
	var created struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(bodyBytes, &created); err != nil || created.ID == 0 {
		return fmt.Errorf("parse uploaded GitHub asset metadata failed")
	}

	// Delete previous asset(s) only AFTER the new upload succeeded.
	for _, a := range rel.Assets {
		if a.Name == name {
			delURL := fmt.Sprintf("https://api.github.com/repos/%s/releases/assets/%d", p.repo, a.ID)
			if dResp, dErr := p.apiDo(ctx, http.MethodDelete, delURL, nil, "", -1); dErr == nil {
				_ = dResp.Body.Close()
			}
		}
	}

	// Rename temp asset to final name via GitHub PATCH API.
	patchBody, _ := json.Marshal(map[string]string{"name": name})
	patchURL := fmt.Sprintf("https://api.github.com/repos/%s/releases/assets/%d", p.repo, created.ID)
	pResp, err := p.apiDo(ctx, http.MethodPatch, patchURL, bytes.NewReader(patchBody), "application/json", int64(len(patchBody)))
	if err != nil {
		return fmt.Errorf("finalize uploaded GitHub asset rename: %w", err)
	}
	defer pResp.Body.Close()
	if pResp.StatusCode < 200 || pResp.StatusCode >= 300 {
		pb, _ := io.ReadAll(io.LimitReader(pResp.Body, 512))
		return fmt.Errorf("finalize GitHub asset rename HTTP %d: %s", pResp.StatusCode, strings.TrimSpace(string(pb)))
	}
	return nil
}

func (p *githubReleaseProvider) downloadAsset(ctx context.Context, name string) (io.ReadCloser, error) {
	rel, err := p.getOrCreateRelease(ctx, false)
	if err != nil {
		return nil, err
	}
	if rel == nil {
		return nil, os.ErrNotExist
	}
	for _, a := range rel.Assets {
		if a.Name == name {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.URL, nil)
			if err != nil {
				return nil, err
			}
			req.Header.Set("User-Agent", config.UserAgent)
			req.Header.Set("Authorization", "Bearer "+p.token)
			req.Header.Set("Accept", "application/octet-stream")
			resp, err := download.Client.Do(req)
			if err != nil {
				return nil, err
			}
			if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				_ = resp.Body.Close()
				return nil, fmt.Errorf("GitHub asset download HTTP %d", resp.StatusCode)
			}
			return resp.Body, nil
		}
	}
	return nil, os.ErrNotExist
}

func (p *githubReleaseProvider) ReadLock(ctx context.Context) (*LockInfo, error) {
	rc, err := p.downloadAsset(ctx, lockFileName)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	var lock LockInfo
	if err := json.NewDecoder(io.LimitReader(rc, 1<<20)).Decode(&lock); err != nil {
		return nil, err
	}
	return &lock, nil
}

func (p *githubReleaseProvider) WriteLock(ctx context.Context, lock LockInfo) error {
	data, err := json.MarshalIndent(lock, "", "  ")
	if err != nil {
		return err
	}
	return p.uploadAsset(ctx, lockFileName, "application/json", bytes.NewReader(data), int64(len(data)))
}

func (p *githubReleaseProvider) UploadBundle(ctx context.Context, localZipPath string, onProgress ProgressFunc) error {
	f, err := os.Open(localZipPath)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	var body io.Reader = f
	if onProgress != nil {
		onProgress(0, st.Size())
		body = &countingReader{r: f, total: st.Size(), cb: onProgress}
	}
	if err := p.uploadAsset(ctx, bundleFileName, "application/zip", body, st.Size()); err != nil {
		return err
	}
	if onProgress != nil {
		onProgress(st.Size(), st.Size())
	}
	return nil
}

func (p *githubReleaseProvider) DownloadBundle(ctx context.Context, destZipPath string) error {
	rc, err := p.downloadAsset(ctx, bundleFileName)
	if err != nil {
		return err
	}
	defer rc.Close()
	return writeToFile(destZipPath, rc)
}

func (p *githubReleaseProvider) Test(ctx context.Context) error {
	if p.repo == "" || !strings.Contains(p.repo, "/") {
		return fmt.Errorf("enter repository in owner/repo format (e.g. yourname/mc-world)")
	}
	if p.token == "" {
		return fmt.Errorf("enter your GitHub personal access token with repo scope")
	}
	rctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	resp, err := p.apiDo(rctx, http.MethodGet, fmt.Sprintf("https://api.github.com/repos/%s", p.repo), nil, "", -1)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return fmt.Errorf("GitHub login failed (HTTP %d) — check your token and 'repo' permission", resp.StatusCode)
	}
	if resp.StatusCode == http.StatusNotFound {
		return fmt.Errorf("GitHub repository '%s' not found (check owner/repo spelling or token access)", p.repo)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("GitHub repo check failed (HTTP %d) — verify owner/repo and token scope", resp.StatusCode)
	}
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	return writeToFile(dst, in)
}

func writeToFile(dst string, r io.Reader) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp := dst + ".tmp"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, r); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}
