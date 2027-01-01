package network

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"minehost/internal/config"
	"minehost/internal/download"
)

// PlayitStatus reports the current state of the optional playit.gg tunnel helper.
type PlayitStatus struct {
	Installed  bool     `json:"installed"`
	BinaryPath string   `json:"binaryPath,omitempty"`
	Running    bool     `json:"running"`
	Installing bool     `json:"installing"`
	ClaimURL   string   `json:"claimUrl,omitempty"`
	PublicAddr string   `json:"publicAddr,omitempty"`
	LastError  string   `json:"lastError,omitempty"`
	RecentLogs []string `json:"recentLogs"`
}

// PlayitManager locates, installs, starts, and monitors the official playit.gg agent.
type PlayitManager struct {
	binDir string

	mu         sync.Mutex
	cmd        *exec.Cmd
	doneCh     chan struct{}
	status     PlayitStatus
	installing bool
}

var (
	playitClaimRe = regexp.MustCompile(`https://playit\.gg/claim/[A-Za-z0-9_-]+`)
	playitAddrRe  = regexp.MustCompile(`\b[a-z0-9-]+(?:\.[a-z0-9-]+)*\.(?:joinmc\.link|playit\.gg|at\.ply\.gg)(?::\d{2,5})?\b`)
	stripANSIRe   = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)
)

// NewPlayitManager stores managed playit binaries under binDir.
func NewPlayitManager(binDir string) *PlayitManager {
	m := &PlayitManager{binDir: binDir}
	m.refreshBinaryLocked()
	return m
}

func playitBinaryName() string {
	if runtime.GOOS == "windows" {
		return "playit.exe"
	}
	return "playit"
}

func (m *PlayitManager) refreshBinaryLocked() {
	managed := filepath.Join(m.binDir, playitBinaryName())
	if _, err := os.Stat(managed); err == nil {
		m.status.Installed = true
		m.status.BinaryPath = managed
		return
	}
	if p, err := exec.LookPath(playitBinaryName()); err == nil {
		m.status.Installed = true
		m.status.BinaryPath = p
		return
	}
	m.status.Installed = false
	m.status.BinaryPath = ""
}

// Status returns a snapshot of the playit.gg tunnel state.
func (m *PlayitManager) Status() PlayitStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.refreshBinaryLocked()
	st := m.status
	st.Installing = m.installing
	if st.RecentLogs == nil {
		st.RecentLogs = []string{}
	} else {
		st.RecentLogs = append([]string(nil), st.RecentLogs...)
	}
	return st
}

// Install downloads the latest official playit-agent binary from GitHub Releases.
func (m *PlayitManager) Install() error {
	m.mu.Lock()
	if m.installing {
		m.mu.Unlock()
		return fmt.Errorf("playit.gg installation is already in progress")
	}
	m.installing = true
	m.status.LastError = ""
	m.mu.Unlock()

	go func() {
		defer func() {
			m.mu.Lock()
			m.installing = false
			m.mu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()

		dlURL, err := resolvePlayitDownloadURL(ctx)
		if err != nil {
			m.setError(err)
			return
		}
		if err := os.MkdirAll(m.binDir, 0o755); err != nil {
			m.setError(err)
			return
		}
		dest := filepath.Join(m.binDir, playitBinaryName())
		if err := download.File(ctx, download.Options{URL: dlURL, DestPath: dest}); err != nil {
			m.setError(fmt.Errorf("download playit.gg agent: %w", err))
			return
		}
		if runtime.GOOS != "windows" {
			_ = os.Chmod(dest, 0o755)
		}
		m.mu.Lock()
		m.refreshBinaryLocked()
		m.status.LastError = ""
		m.mu.Unlock()
	}()
	return nil
}

func resolvePlayitDownloadURL(ctx context.Context) (string, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, "https://api.github.com/repos/playit-cloud/playit-agent/releases/latest", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", config.UserAgent)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := download.Client.Do(req)
	if err != nil {
		return "", fmt.Errorf("fetch playit-agent release info: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("GitHub API returned HTTP %d for playit-agent", resp.StatusCode)
	}
	var rel struct {
		Assets []struct {
			Name               string `json:"name"`
			BrowserDownloadURL string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&rel); err != nil {
		return "", err
	}

	var wants []string
	switch runtime.GOOS + "/" + runtime.GOARCH {
	case "windows/amd64":
		wants = []string{"playit-windows-x86_64.exe", "playit-windows-x86_64-signed.exe"}
	case "windows/arm64":
		wants = []string{"playit-windows-aarch64.exe", "playit-windows-arm64.exe"}
	case "linux/amd64":
		wants = []string{"playit-linux-amd64", "playit-linux-x86_64"}
	case "linux/arm64":
		wants = []string{"playit-linux-aarch64", "playit-linux-arm64"}
	}
	for _, want := range wants {
		for _, a := range rel.Assets {
			if strings.EqualFold(a.Name, want) {
				return a.BrowserDownloadURL, nil
			}
		}
	}
	return "", fmt.Errorf("no playit-agent binary found for %s/%s — download manually from https://playit.gg/download", runtime.GOOS, runtime.GOARCH)
}

// Start launches the playit.gg tunnel agent and begins parsing its output for claim/tunnel URLs.
func (m *PlayitManager) Start() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cmd != nil {
		return nil
	}
	m.refreshBinaryLocked()
	if !m.status.Installed || m.status.BinaryPath == "" {
		return fmt.Errorf("playit.gg agent is not installed yet — click Install playit.gg first")
	}

	cmd := exec.Command(m.status.BinaryPath)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		m.status.LastError = err.Error()
		return err
	}
	done := make(chan struct{})
	m.cmd = cmd
	m.doneCh = done
	m.status.Running = true
	m.status.LastError = ""
	m.status.RecentLogs = nil

	var wg sync.WaitGroup
	wg.Add(2)
	scan := func(r io.Reader) {
		defer wg.Done()
		sc := bufio.NewScanner(r)
		for sc.Scan() {
			m.inspectLine(sc.Text())
		}
	}
	go scan(stdout)
	go scan(stderr)

	go func() {
		wg.Wait()
		_ = cmd.Wait()
		m.mu.Lock()
		if m.cmd == cmd {
			m.cmd = nil
			m.doneCh = nil
			m.status.Running = false
		}
		m.mu.Unlock()
		close(done)
	}()
	return nil
}

// Stop terminates the running playit.gg tunnel agent and waits briefly for it to exit cleanly.
func (m *PlayitManager) Stop() {
	m.mu.Lock()
	cmd := m.cmd
	done := m.doneCh
	m.cmd = nil
	m.doneCh = nil
	m.status.Running = false
	m.mu.Unlock()
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
		if done != nil {
			select {
			case <-done:
			case <-time.After(3 * time.Second):
			}
		}
	}
}

func (m *PlayitManager) inspectLine(raw string) {
	line := strings.TrimSpace(stripANSIRe.ReplaceAllString(raw, ""))
	if line == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.status.RecentLogs = append(m.status.RecentLogs, line)
	if len(m.status.RecentLogs) > 30 {
		m.status.RecentLogs = m.status.RecentLogs[len(m.status.RecentLogs)-30:]
	}
	if match := playitClaimRe.FindString(line); match != "" {
		m.status.ClaimURL = match
	}
	if match := playitAddrRe.FindString(line); match != "" {
		m.status.PublicAddr = match
	}
}

func (m *PlayitManager) setError(err error) {
	m.mu.Lock()
	m.status.LastError = err.Error()
	m.mu.Unlock()
}
