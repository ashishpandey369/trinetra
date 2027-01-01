package download

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"minehost/internal/config"
)

// ProgressFunc reports downloaded bytes, total bytes (-1 if unknown), and human phase label.
type ProgressFunc func(downloaded, total int64)

// Client is a shared HTTP client with sensible defaults.
var Client = &http.Client{
	Timeout: 0, // per-request context controls deadline
	Transport: &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		MaxIdleConns:          16,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
	},
}

// GetJSONBytes fetches a URL with the MineHost User-Agent and returns its response body.
func GetJSONBytes(ctx context.Context, rawURL string) ([]byte, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", config.UserAgent)
	req.Header.Set("Accept", "application/json")

	resp, err := Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("HTTP %d from %s: %s", resp.StatusCode, rawURL, strings.TrimSpace(string(body)))
	}
	return io.ReadAll(io.LimitReader(resp.Body, 16<<20)) // 16 MB safety cap for metadata JSON
}

// Options configures a file download with optional checksum verification.
type Options struct {
	URL            string
	DestPath       string
	ExpectedSHA1   string
	ExpectedSHA256 string
	OnProgress     ProgressFunc
}

// File downloads a URL atomically to DestPath, verifying any provided checksum.
// Retries transient network errors and HTTP 429/502/503/504 up to 3 attempts.
func File(ctx context.Context, opts Options) error {
	if err := os.MkdirAll(filepath.Dir(opts.DestPath), 0o755); err != nil {
		return fmt.Errorf("create target directory: %w", err)
	}

	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(attempt) * 1200 * time.Millisecond):
			}
		}
		retryable, err := downloadFileOnce(ctx, opts)
		if err == nil {
			return nil
		}
		lastErr = err
		if !retryable || ctx.Err() != nil {
			return err
		}
	}
	return lastErr
}

func downloadFileOnce(ctx context.Context, opts Options) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, opts.URL, nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("User-Agent", config.UserAgent)

	resp, err := Client.Do(req)
	if err != nil {
		return true, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusBadGateway || resp.StatusCode == http.StatusServiceUnavailable || resp.StatusCode == http.StatusGatewayTimeout {
		return true, fmt.Errorf("download failed (HTTP %d) for %s", resp.StatusCode, opts.URL)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return false, fmt.Errorf("download failed (HTTP %d) for %s", resp.StatusCode, opts.URL)
	}

	tmpPath := opts.DestPath + ".part"
	out, err := os.Create(tmpPath)
	if err != nil {
		return false, fmt.Errorf("create temp file: %w", err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	var writers []io.Writer
	writers = append(writers, out)

	var h1, h256 hash.Hash
	if opts.ExpectedSHA1 != "" {
		h1 = sha1.New()
		writers = append(writers, h1)
	}
	if opts.ExpectedSHA256 != "" {
		h256 = sha256.New()
		writers = append(writers, h256)
	}

	mw := io.MultiWriter(writers...)
	total := resp.ContentLength
	var downloaded int64
	buf := make([]byte, 64*1024)
	lastReport := time.Now()

	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if _, wErr := mw.Write(buf[:n]); wErr != nil {
				_ = out.Close()
				return false, fmt.Errorf("write download: %w", wErr)
			}
			downloaded += int64(n)
			if opts.OnProgress != nil && (time.Since(lastReport) >= 120*time.Millisecond || readErr == io.EOF) {
				opts.OnProgress(downloaded, total)
				lastReport = time.Now()
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			_ = out.Close()
			return true, fmt.Errorf("read download stream: %w", readErr)
		}
	}

	if err := out.Sync(); err != nil {
		_ = out.Close()
		return false, fmt.Errorf("flush downloaded file: %w", err)
	}
	if err := out.Close(); err != nil {
		return false, fmt.Errorf("close downloaded file: %w", err)
	}

	if h1 != nil {
		got := hex.EncodeToString(h1.Sum(nil))
		if !strings.EqualFold(got, opts.ExpectedSHA1) {
			return true, fmt.Errorf("SHA-1 checksum mismatch: got %s, expected %s", got, opts.ExpectedSHA1)
		}
	}
	if h256 != nil {
		got := hex.EncodeToString(h256.Sum(nil))
		if !strings.EqualFold(got, opts.ExpectedSHA256) {
			return true, fmt.Errorf("SHA-256 checksum mismatch: got %s, expected %s", got, opts.ExpectedSHA256)
		}
	}

	if opts.OnProgress != nil {
		opts.OnProgress(downloaded, total)
	}

	if err := os.Rename(tmpPath, opts.DestPath); err != nil {
		return false, fmt.Errorf("finalize download: %w", err)
	}
	cleanup = false
	return false, nil
}
