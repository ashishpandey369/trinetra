package updater

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"minehost/internal/config"
	"minehost/internal/download"
	"minehost/internal/notify"
)

// State describes the current update lifecycle phase.
type State string

const (
	StateIdle        State = "idle"
	StateChecking    State = "checking"
	StateUpToDate    State = "up-to-date"
	StateAvailable   State = "available"
	StateDownloading State = "downloading"
	StateVerifying   State = "verifying"
	StateInstalling  State = "installing"
	StateRestarting  State = "restarting"
	StateError       State = "error"
)

// Status is exposed to the Settings UI.
type Status struct {
	CurrentVersion  string `json:"currentVersion"`
	LatestVersion   string `json:"latestVersion,omitempty"`
	UpdateAvailable bool   `json:"updateAvailable"`
	State           State  `json:"state"`
	Message         string `json:"message,omitempty"`
	Error           string `json:"error,omitempty"`
	AssetName       string `json:"assetName,omitempty"`
	ReleaseURL      string `json:"releaseUrl,omitempty"`
	ReleaseNotes    string `json:"releaseNotes,omitempty"`
	ExePath         string `json:"exePath,omitempty"`
	Downloaded      int64  `json:"downloaded"`
	Total           int64  `json:"total"`
	CheckedAt       string `json:"checkedAt,omitempty"`
}

type githubRelease struct {
	TagName string `json:"tag_name"`
	HTMLURL string `json:"html_url"`
	Body    string `json:"body"`
	Assets  []struct {
		Name               string `json:"name"`
		Size               int64  `json:"size"`
		BrowserDownloadURL string `json:"browser_download_url"`
	} `json:"assets"`
}

// Manager checks GitHub Releases for newer MineHost binaries, verifies SHA-256 checksums,
// replaces the running executable safely on Windows or Linux, and relaunches it.
type Manager struct {
	repoOwner       string
	repoName        string
	currentVersion  string
	notifier        *notify.Center
	onBeforeRestart func()

	mu            sync.Mutex
	status        Status
	downloadURL   string
	checksumsURL  string
	assetExpected int64
	checkedAt     time.Time
	listenPort    int
}

// SetListenPort records the HTTP dashboard port so in-app relaunch binds to the exact same port.
func (m *Manager) SetListenPort(port int) {
	m.mu.Lock()
	m.listenPort = port
	m.mu.Unlock()
}

// NewManager creates an updater bound to a GitHub repository.
func NewManager(repoOwner, repoName, currentVersion string, notifier *notify.Center, onBeforeRestart func()) *Manager {
	exe, _ := os.Executable()
	if abs, err := filepath.Abs(exe); err == nil {
		exe = abs
	}
	return &Manager{
		repoOwner:       repoOwner,
		repoName:        repoName,
		currentVersion:  strings.TrimPrefix(strings.TrimSpace(currentVersion), "v"),
		notifier:        notifier,
		onBeforeRestart: onBeforeRestart,
		status: Status{
			CurrentVersion: strings.TrimPrefix(strings.TrimSpace(currentVersion), "v"),
			State:          StateIdle,
			ExePath:        exe,
		},
	}
}

// Status returns a snapshot of the current update status.
func (m *Manager) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.status
}

// AssetNameFor returns the expected release binary name for the given OS/arch.
func AssetNameFor(goos, goarch string) string {
	name := fmt.Sprintf("minehost-%s-%s", goos, goarch)
	if goos == "windows" {
		name += ".exe"
	}
	return name
}

// Check queries GitHub Releases for the latest release and compares versions.
func (m *Manager) Check(ctx context.Context) (Status, error) {
	m.mu.Lock()
	if m.status.State == StateDownloading || m.status.State == StateVerifying || m.status.State == StateInstalling || m.status.State == StateRestarting {
		st := m.status
		m.mu.Unlock()
		return st, nil
	}
	m.status.State = StateChecking
	m.status.Error = ""
	m.status.Message = "Checking GitHub Releases…"
	m.mu.Unlock()

	apiURL := fmt.Sprintf("https://api.github.com/repos/%s/%s/releases/latest", m.repoOwner, m.repoName)
	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, apiURL, nil)
	if err != nil {
		return m.fail(err), err
	}
	req.Header.Set("User-Agent", config.UserAgent)
	req.Header.Set("Accept", "application/vnd.github+json")

	resp, err := download.Client.Do(req)
	if err != nil {
		err = fmt.Errorf("could not check GitHub for updates: %w", err)
		return m.fail(err), err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		err = fmt.Errorf("GitHub API returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
		return m.fail(err), err
	}

	var rel githubRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&rel); err != nil {
		err = fmt.Errorf("parse release metadata: %w", err)
		return m.fail(err), err
	}

	latest := strings.TrimPrefix(strings.TrimSpace(rel.TagName), "v")
	wantAsset := AssetNameFor(runtime.GOOS, runtime.GOARCH)

	var dlURL, sumURL string
	var dlSize int64
	for _, a := range rel.Assets {
		if strings.EqualFold(a.Name, wantAsset) {
			dlURL = a.BrowserDownloadURL
			dlSize = a.Size
		}
		if strings.EqualFold(a.Name, "SHA256SUMS.txt") {
			sumURL = a.BrowserDownloadURL
		}
	}

	available := CompareVersions(latest, m.currentVersion) > 0
	m.mu.Lock()
	m.downloadURL = dlURL
	m.checksumsURL = sumURL
	m.assetExpected = dlSize
	m.status.LatestVersion = latest
	m.status.UpdateAvailable = available
	m.status.AssetName = wantAsset
	m.status.ReleaseURL = rel.HTMLURL
	m.status.ReleaseNotes = strings.TrimSpace(rel.Body)
	m.status.CheckedAt = time.Now().Format(time.RFC3339)
	m.checkedAt = time.Now()
	m.status.Error = ""
	if available {
		if dlURL == "" {
			m.status.State = StateError
			m.status.Error = fmt.Sprintf("Release v%s does not contain %s", latest, wantAsset)
		} else {
			m.status.State = StateAvailable
			m.status.Message = fmt.Sprintf("Update v%s is ready to install!", latest)
		}
	} else {
		m.status.State = StateUpToDate
		m.status.Message = fmt.Sprintf("You are on the latest version (v%s).", m.currentVersion)
	}
	st := m.status
	m.mu.Unlock()
	return st, nil
}

// StartInstall checks for updates if needed, downloads the matching binary, verifies SHA-256,
// installs it over the current executable, and relaunches MineHost asynchronously.
func (m *Manager) StartInstall() (Status, error) {
	m.mu.Lock()
	if m.status.State == StateDownloading || m.status.State == StateVerifying || m.status.State == StateInstalling || m.status.State == StateRestarting {
		st := m.status
		m.mu.Unlock()
		return st, fmt.Errorf("an update is already in progress")
	}
	m.status.State = StateChecking
	m.status.Error = ""
	m.status.Downloaded = 0
	m.status.Total = -1
	m.status.Message = "Checking latest release…"
	st := m.status
	m.mu.Unlock()

	go m.installAsync()
	return st, nil
}

func (m *Manager) installAsync() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	m.mu.Lock()
	useCached := m.status.UpdateAvailable && m.downloadURL != "" && time.Since(m.checkedAt) < 5*time.Minute
	m.mu.Unlock()

	if !useCached {
		st, err := m.Check(ctx)
		if err != nil {
			m.emitNotify("error", "Update Check Failed", err.Error())
			return
		}
		if !st.UpdateAvailable {
			return
		}
	}

	m.mu.Lock()
	dlURL := m.downloadURL
	sumURL := m.checksumsURL
	assetName := m.status.AssetName
	exePath := m.status.ExePath
	latestVer := m.status.LatestVersion
	m.mu.Unlock()

	if dlURL == "" || exePath == "" {
		m.fail(fmt.Errorf("no matching release asset (%s) found for download", assetName))
		return
	}

	// Optional SHA256SUMS.txt lookup before downloading.
	expectedSHA256 := ""
	if sumURL != "" {
		m.setState(StateDownloading, "Fetching release checksums…", 0, -1)
		if sumData, sErr := fetchBytes(ctx, sumURL); sErr == nil {
			expectedSHA256 = parseSHA256Sums(string(sumData), assetName)
		}
	}

	newPath := exePath + ".new"
	_ = os.Remove(newPath)

	m.setState(StateDownloading, fmt.Sprintf("Downloading MineHost v%s (%s)…", latestVer, assetName), 0, -1)
	err := download.File(ctx, download.Options{
		URL:            dlURL,
		DestPath:       newPath,
		ExpectedSHA256: expectedSHA256,
		OnProgress: func(downloaded, total int64) {
			m.setState(StateDownloading, fmt.Sprintf("Downloading MineHost v%s…", latestVer), downloaded, total)
		},
	})
	if err != nil {
		_ = os.Remove(newPath)
		err = fmt.Errorf("download update failed: %w", err)
		m.fail(err)
		m.emitNotify("error", "Update Failed", err.Error())
		return
	}

	m.setState(StateVerifying, "Verifying downloaded executable…", 0, 0)
	if expectedSHA256 != "" {
		if err := verifyFileSHA256(newPath, expectedSHA256); err != nil {
			_ = os.Remove(newPath)
			m.fail(err)
			m.emitNotify("error", "Update Verification Failed", err.Error())
			return
		}
	}

	if runtime.GOOS != "windows" {
		if err := os.Chmod(newPath, 0o755); err != nil {
			_ = os.Remove(newPath)
			m.fail(fmt.Errorf("mark updated binary executable: %w", err))
			return
		}
	}

	m.setState(StateInstalling, fmt.Sprintf("Installing MineHost v%s and relaunching…", latestVer), 0, 0)
	m.emitNotify("success", "Update Downloaded", fmt.Sprintf("Installing MineHost v%s and restarting…", latestVer))

	// Give the HTTP status poll a brief moment to see "restarting".
	time.Sleep(700 * time.Millisecond)
	m.setState(StateRestarting, fmt.Sprintf("Relaunching MineHost v%s…", latestVer), 0, 0)
	time.Sleep(400 * time.Millisecond)

	m.mu.Lock()
	listenPort := m.listenPort
	m.mu.Unlock()

	if runtime.GOOS == "windows" {
		if err := m.launchWindowsUpdater(exePath, newPath, listenPort); err != nil {
			_ = os.Remove(newPath)
			m.fail(err)
			m.emitNotify("error", "Update Install Failed", err.Error())
			return
		}
		if m.onBeforeRestart != nil {
			m.onBeforeRestart()
		}
		os.Exit(0)
	}

	// Unix/Linux: rename safely over running binary, release ports/servers FIRST, then relaunch detached!
	if err := os.Rename(newPath, exePath); err != nil {
		// Fallback for filesystems that disallow direct overwrite rename.
		_ = os.Remove(exePath)
		if err2 := os.Rename(newPath, exePath); err2 != nil {
			_ = os.Remove(newPath)
			m.fail(fmt.Errorf("replace executable (%s): %w", exePath, err2))
			m.emitNotify("error", "Update Install Failed", err2.Error())
			return
		}
	}
	if m.onBeforeRestart != nil {
		m.onBeforeRestart()
	}
	cmd := exec.Command(exePath, relaunchArgsWithPort(os.Args[1:], listenPort)...)
	cmd.Dir = filepath.Dir(exePath)
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		m.fail(fmt.Errorf("relaunch updated binary: %w", err))
		return
	}
	os.Exit(0)
}

// relaunchArgs preserves user flags while ensuring -no-browser is set so an in-app update
// reloads the already-open dashboard window instead of spawning a duplicate tab/window.
func relaunchArgs(existing []string) []string {
	return relaunchArgsWithPort(existing, 0)
}

// relaunchArgsWithPort preserves user flags, adds -no-browser, and pins -port so the
// relaunched app binds to the exact same port the open dashboard window is polling.
func relaunchArgsWithPort(existing []string, port int) []string {
	out := make([]string, 0, len(existing)+3)
	hasNoBrowser := false
	for i := 0; i < len(existing); i++ {
		a := existing[i]
		// Drop any previous -port flag if we're pinning the actual active port.
		if port > 0 && (a == "-port" || a == "--port") {
			i++ // skip value
			continue
		}
		if port > 0 && (strings.HasPrefix(a, "-port=") || strings.HasPrefix(a, "--port=")) {
			continue
		}
		out = append(out, a)
		if a == "-no-browser" || a == "--no-browser" || strings.HasPrefix(a, "-no-browser=") || strings.HasPrefix(a, "--no-browser=") {
			hasNoBrowser = true
		}
	}
	if port > 0 {
		out = append(out, "-port", strconv.Itoa(port))
	}
	if !hasNoBrowser {
		out = append(out, "-no-browser")
	}
	return out
}

func (m *Manager) launchWindowsUpdater(exePath, newPath string, listenPort int) error {
	args := relaunchArgsWithPort(os.Args[1:], listenPort)
	pid := os.Getpid()
	psHelper := filepath.Join(os.TempDir(), fmt.Sprintf("minehost-update-%d.ps1", pid))
	logPath := filepath.Join(os.Getenv("APPDATA"), "MineHost", "updater.log")
	if os.Getenv("APPDATA") == "" {
		logPath = filepath.Join(os.TempDir(), "minehost-updater.log")
	}
	psExe := strings.ReplaceAll(exePath, "'", "''")
	psNew := strings.ReplaceAll(newPath, "'", "''")
	psDir := strings.ReplaceAll(filepath.Dir(exePath), "'", "''")
	psSelf := strings.ReplaceAll(psHelper, "'", "''")
	psLog := strings.ReplaceAll(logPath, "'", "''")

	argList := ""
	if len(args) > 0 {
		quoted := make([]string, 0, len(args))
		for _, a := range args {
			quoted = append(quoted, "'"+strings.ReplaceAll(a, "'", "''")+"'")
		}
		argList = " -ArgumentList @(" + strings.Join(quoted, ",") + ")"
	}

	script := fmt.Sprintf(`$ErrorActionPreference = 'Continue'
$targetPid = %d
$log = '%s'
function Write-Log($m) {
  try {
    $dir = Split-Path -Parent $log
    if ($dir -and -not (Test-Path $dir)) { New-Item -ItemType Directory -Path $dir -Force | Out-Null }
    Add-Content -Path $log -Value ((Get-Date -Format 's') + ' ' + $m)
  } catch {}
}
Write-Log "Waiting for PID $targetPid to exit..."
for ($i = 0; $i -lt 100; $i++) {
  if (-not (Get-Process -Id $targetPid -ErrorAction SilentlyContinue)) { break }
  Start-Sleep -Milliseconds 300
}
Start-Sleep -Milliseconds 400
$replaced = $false
for ($j = 0; $j -lt 25; $j++) {
  try {
    Move-Item -Path '%s' -Destination '%s' -Force -ErrorAction Stop
    $replaced = $true
    break
  } catch {
    try {
      Copy-Item -Path '%s' -Destination '%s' -Force -ErrorAction Stop
      Remove-Item -Path '%s' -Force -ErrorAction SilentlyContinue
      $replaced = $true
      break
    } catch {
      Write-Log "Retry $j failed: $($_.Exception.Message)"
      Start-Sleep -Milliseconds 500
    }
  }
}
if ($replaced) {
  Write-Log "Executable replaced successfully. Relaunching..."
  try {
    Start-Process -FilePath '%s' -WorkingDirectory '%s'%s -ErrorAction Stop
    Write-Log "Relaunched successfully."
  } catch {
    Write-Log "Relaunch failed: $($_.Exception.Message)"
  }
} else {
  Write-Log "ERROR: Could not replace executable after retries."
}
Remove-Item -Path '%s' -Force -ErrorAction SilentlyContinue
`, pid, psLog, psNew, psExe, psNew, psExe, psNew, psExe, psDir, argList, psSelf)

	if err := os.WriteFile(psHelper, []byte(script), 0o600); err != nil {
		return fmt.Errorf("write Windows updater script: %w", err)
	}
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-ExecutionPolicy", "Bypass", "-File", psHelper)
	return cmd.Start()
}

func (m *Manager) setState(state State, msg string, got, total int64) {
	m.mu.Lock()
	m.status.State = state
	m.status.Message = msg
	m.status.Downloaded = got
	m.status.Total = total
	m.mu.Unlock()
}

func (m *Manager) fail(err error) Status {
	m.mu.Lock()
	m.status.State = StateError
	m.status.Error = err.Error()
	m.status.Message = ""
	st := m.status
	m.mu.Unlock()
	return st
}

func (m *Manager) emitNotify(level, title, msg string) {
	if m.notifier != nil {
		m.notifier.Emit(level, title, msg, "")
	}
}

func fetchBytes(ctx context.Context, rawURL string) ([]byte, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", config.UserAgent)
	resp, err := download.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 1<<20))
}

func parseSHA256Sums(content, targetFile string) string {
	sc := bufio.NewScanner(strings.NewReader(content))
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 2 {
			continue
		}
		hash := strings.TrimSpace(fields[0])
		name := strings.TrimPrefix(strings.TrimSpace(fields[len(fields)-1]), "*")
		if strings.EqualFold(filepath.Base(name), targetFile) && len(hash) == 64 {
			return strings.ToLower(hash)
		}
	}
	return ""
}

func verifyFileSHA256(path, expectedHex string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	got := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(got, expectedHex) {
		return fmt.Errorf("SHA-256 mismatch: got %s, expected %s", got, expectedHex)
	}
	return nil
}

// CompareVersions compares two semver strings (e.g. "v1.2.0" vs "1.1.1").
// Returns 1 if a > b, -1 if a < b, 0 if equal.
func CompareVersions(a, b string) int {
	pa := parseVersionTuple(a)
	pb := parseVersionTuple(b)
	maxLen := len(pa)
	if len(pb) > maxLen {
		maxLen = len(pb)
	}
	for i := 0; i < maxLen; i++ {
		var va, vb int
		if i < len(pa) {
			va = pa[i]
		}
		if i < len(pb) {
			vb = pb[i]
		}
		if va > vb {
			return 1
		}
		if va < vb {
			return -1
		}
	}
	return 0
}

func parseVersionTuple(v string) []int {
	v = strings.TrimSpace(strings.TrimPrefix(strings.ToLower(v), "v"))
	if idx := strings.IndexAny(v, "-+"); idx != -1 {
		v = v[:idx]
	}
	if v == "" {
		return []int{0}
	}
	parts := strings.Split(v, ".")
	out := make([]int, 0, len(parts))
	for _, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			out = append(out, 0)
			continue
		}
		out = append(out, n)
	}
	return out
}
