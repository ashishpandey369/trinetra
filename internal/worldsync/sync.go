package worldsync

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"minehost/internal/notify"
)

// ProviderType identifies the configured cloud sync backend.
type ProviderType string

const (
	ProviderNone   ProviderType = "none"
	ProviderFolder ProviderType = "folder"
	ProviderWebDAV ProviderType = "webdav"
	ProviderGitHub ProviderType = "github"
)

// Config persists cloud sync settings for a single Minecraft server.
type Config struct {
	ServerID           string       `json:"serverId"`
	Provider           ProviderType `json:"provider"`
	FolderPath         string       `json:"folderPath,omitempty"`
	WebDAVURL          string       `json:"webdavUrl,omitempty"`
	WebDAVUser         string       `json:"webdavUser,omitempty"`
	WebDAVPass         string       `json:"webdavPass,omitempty"`
	GitHubRepo         string       `json:"githubRepo,omitempty"`
	GitHubToken        string       `json:"githubToken,omitempty"`
	HostName           string       `json:"hostName,omitempty"`
	IncludeAddons      bool         `json:"includeAddons"`
	AutoPullOnAppOpen  bool         `json:"autoPullOnAppOpen"`
	AutoPushOnAppClose bool         `json:"autoPushOnAppClose"`
	StopOnlyIfEmpty    bool         `json:"stopOnlyIfEmpty"`
	LocalRevision      int          `json:"localRevision"`
	LastSyncAt         string       `json:"lastSyncAt,omitempty"`
	LastError          string       `json:"lastError,omitempty"`
}

// View hides secrets when returning sync config to the UI and includes remote lock metadata.
type View struct {
	Config
	HasWebDAVPass  bool      `json:"hasWebdavPass"`
	HasGitHubToken bool      `json:"hasGithubToken"`
	MachineID      string    `json:"machineId"`
	RemoteLock     *LockInfo `json:"remoteLock,omitempty"`
	RemoteError    string    `json:"remoteError,omitempty"`
	Busy           bool      `json:"busy"`
	Phase          string    `json:"phase,omitempty"`
}

// ServerHooks connects worldsync to the server manager without import cycles.
type ServerHooks struct {
	Dir         func(serverID string) string
	Meta        func(serverID string) (name, srvType, mcVersion string, ok bool)
	IsRunning   func(serverID string) bool
	OnlineCount func(serverID string) int
	StopAndWait func(serverID string, timeout time.Duration) error
}

type storeData struct {
	MachineID string            `json:"machineId"`
	Servers   map[string]Config `json:"servers"`
}

// Manager coordinates cloud world bundles, active-host locks, and automatic push/pull on app open/close.
type Manager struct {
	stateFile string
	cacheDir  string
	hooks     ServerHooks
	notifier  *notify.Center

	mu     sync.Mutex
	store  storeData
	busy   map[string]string
}

// NewManager creates a world sync manager backed by stateFile.
func NewManager(stateFile, cacheDir string, hooks ServerHooks, notifier *notify.Center) (*Manager, error) {
	m := &Manager{
		stateFile: stateFile,
		cacheDir:  cacheDir,
		hooks:     hooks,
		notifier:  notifier,
		store: storeData{
			Servers: make(map[string]Config),
		},
		busy: make(map[string]string),
	}
	if err := m.load(); err != nil {
		return nil, err
	}
	if m.store.MachineID == "" {
		var b [8]byte
		_, _ = rand.Read(b[:])
		m.store.MachineID = hex.EncodeToString(b[:])
		_ = m.saveLocked()
	}
	return m, nil
}

func defaultHostName() string {
	h, err := os.Hostname()
	if err != nil || strings.TrimSpace(h) == "" {
		return "MineHost-PC"
	}
	return strings.TrimSpace(h)
}

func (m *Manager) load() error {
	data, err := os.ReadFile(m.stateFile)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read worldsync state: %w", err)
	}
	var st storeData
	if err := json.Unmarshal(data, &st); err != nil {
		return fmt.Errorf("parse worldsync state: %w", err)
	}
	if st.Servers == nil {
		st.Servers = make(map[string]Config)
	}
	m.store = st
	return nil
}

func (m *Manager) saveLocked() error {
	if err := os.MkdirAll(filepath.Dir(m.stateFile), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(m.store, "", "  ")
	if err != nil {
		return err
	}
	tmp := m.stateFile + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, m.stateFile)
}

// GetView returns sanitized sync config and optionally fetches remote active-host.json status.
func (m *Manager) GetView(ctx context.Context, serverID string, checkRemote bool) View {
	m.mu.Lock()
	cfg, ok := m.store.Servers[serverID]
	if !ok {
		cfg = Config{
			ServerID:           serverID,
			Provider:           ProviderNone,
			HostName:           defaultHostName(),
			AutoPullOnAppOpen:  true,
			AutoPushOnAppClose: true,
			StopOnlyIfEmpty:    false,
		}
	}
	phase := m.busy[serverID]
	machineID := m.store.MachineID
	m.mu.Unlock()

	v := View{
		Config:         cfg,
		HasWebDAVPass:  cfg.WebDAVPass != "",
		HasGitHubToken: cfg.GitHubToken != "",
		MachineID:      machineID,
		Busy:           phase != "",
		Phase:          phase,
	}
	// Never return secrets back to the browser.
	v.WebDAVPass = ""
	v.GitHubToken = ""

	if checkRemote && cfg.Provider != ProviderNone && cfg.Provider != "" {
		prov, err := buildProvider(cfg)
		if err != nil {
			v.RemoteError = err.Error()
		} else {
			lock, rErr := prov.ReadLock(ctx)
			if rErr != nil {
				v.RemoteError = rErr.Error()
			} else {
				v.RemoteLock = lock
			}
		}
	}
	return v
}

// SaveConfig updates sync configuration while preserving existing secrets if blanked in the form.
func (m *Manager) SaveConfig(serverID string, incoming Config) (View, error) {
	m.mu.Lock()
	existing := m.store.Servers[serverID]
	incoming.ServerID = serverID
	if incoming.Provider == "" {
		incoming.Provider = ProviderNone
	}
	if incoming.HostName == "" {
		incoming.HostName = defaultHostName()
	}
	if incoming.WebDAVPass == "" {
		incoming.WebDAVPass = existing.WebDAVPass
	}
	if incoming.GitHubToken == "" {
		incoming.GitHubToken = existing.GitHubToken
	}
	if incoming.LocalRevision == 0 {
		incoming.LocalRevision = existing.LocalRevision
	}
	if incoming.LastSyncAt == "" {
		incoming.LastSyncAt = existing.LastSyncAt
	}
	m.store.Servers[serverID] = incoming
	if err := m.saveLocked(); err != nil {
		m.mu.Unlock()
		return View{}, err
	}
	m.mu.Unlock()
	return m.GetView(context.Background(), serverID, true), nil
}

// ReleaseAndPush stops the server cleanly, zips the world, uploads world-bundle.zip,
// and updates active-host.json with status="released" and incremented revision.
func (m *Manager) ReleaseAndPush(ctx context.Context, serverID string, reason string) (LockInfo, error) {
	m.mu.Lock()
	cfg, ok := m.store.Servers[serverID]
	if !ok || cfg.Provider == ProviderNone || cfg.Provider == "" {
		m.mu.Unlock()
		return LockInfo{}, fmt.Errorf("cloud sync is not configured for this server")
	}
	if m.busy[serverID] != "" {
		m.mu.Unlock()
		return LockInfo{}, fmt.Errorf("sync is already in progress (%s)", m.busy[serverID])
	}
	m.busy[serverID] = "Preparing world backup…"
	machineID := m.store.MachineID
	m.mu.Unlock()
	defer m.clearBusy(serverID)

	srvDir := m.hooks.Dir(serverID)
	srvName, srvType, mcVer, exists := m.hooks.Meta(serverID)
	if !exists || srvDir == "" {
		return LockInfo{}, fmt.Errorf("server %q not found", serverID)
	}

	prov, err := buildProvider(cfg)
	if err != nil {
		m.setErr(serverID, err)
		return LockInfo{}, err
	}

	if m.hooks.IsRunning(serverID) {
		m.setPhase(serverID, "Stopping server to save world safely…")
		if err := m.hooks.StopAndWait(serverID, 30*time.Second); err != nil {
			m.setErr(serverID, err)
			return LockInfo{}, err
		}
	}

	m.setPhase(serverID, "Compressing world bundle (.zip)…")
	tmpZip := filepath.Join(m.cacheDir, fmt.Sprintf("push-%s.zip", serverID))
	defer func() { _ = os.Remove(tmpZip) }()

	sizeBytes, err := CreateBundleZip(srvDir, tmpZip, cfg.IncludeAddons)
	if err != nil {
		m.setErr(serverID, err)
		return LockInfo{}, fmt.Errorf("zip world: %w", err)
	}

	// Determine next revision from remote lock if higher than local.
	nextRev := cfg.LocalRevision + 1
	if remote, rErr := prov.ReadLock(ctx); rErr == nil && remote != nil && remote.Revision >= nextRev {
		nextRev = remote.Revision + 1
	}

	m.setPhase(serverID, fmt.Sprintf("Uploading world-bundle.zip (%.1f MB)…", float64(sizeBytes)/(1024*1024)))
	if err := prov.UploadBundle(ctx, tmpZip); err != nil {
		m.setErr(serverID, err)
		m.emit("error", "World Push Failed", fmt.Sprintf("%s: %v", srvName, err), serverID)
		return LockInfo{}, err
	}

	lock := LockInfo{
		ServerName: srvName,
		ServerType: srvType,
		MCVersion:  mcVer,
		HostName:   cfg.HostName,
		MachineID:  machineID,
		Status:     "released",
		Revision:   nextRev,
		SizeBytes:  sizeBytes,
		UpdatedAt:  time.Now().Format(time.RFC3339),
	}
	if err := prov.WriteLock(ctx, lock); err != nil {
		m.setErr(serverID, err)
		m.emit("error", "World Lock Update Failed", fmt.Sprintf("%s: %v", srvName, err), serverID)
		return LockInfo{}, err
	}

	m.mu.Lock()
	c := m.store.Servers[serverID]
	c.LocalRevision = nextRev
	c.LastSyncAt = lock.UpdatedAt
	c.LastError = ""
	m.store.Servers[serverID] = c
	_ = m.saveLocked()
	m.mu.Unlock()

	msg := fmt.Sprintf("%s saved & pushed (Rev #%d, %.1f MB)", srvName, nextRev, float64(sizeBytes)/(1024*1024))
	if reason != "" {
		msg += " · " + reason
	}
	m.emit("success", "World Synced to Drive", msg, serverID)
	return lock, nil
}

// PullAndClaim fetches active-host.json, downloads world-bundle.zip if newer (or forced),
// backs up the local world, extracts the new world, and marks this machine as active host.
func (m *Manager) PullAndClaim(ctx context.Context, serverID string, force bool) (pulled bool, lock *LockInfo, err error) {
	m.mu.Lock()
	cfg, ok := m.store.Servers[serverID]
	if !ok || cfg.Provider == ProviderNone || cfg.Provider == "" {
		m.mu.Unlock()
		return false, nil, fmt.Errorf("cloud sync is not configured for this server")
	}
	if m.busy[serverID] != "" {
		m.mu.Unlock()
		return false, nil, fmt.Errorf("sync is already in progress (%s)", m.busy[serverID])
	}
	m.busy[serverID] = "Checking cloud world revision…"
	machineID := m.store.MachineID
	m.mu.Unlock()
	defer m.clearBusy(serverID)

	srvDir := m.hooks.Dir(serverID)
	srvName, srvType, mcVer, exists := m.hooks.Meta(serverID)
	if !exists || srvDir == "" {
		return false, nil, fmt.Errorf("server %q not found", serverID)
	}

	prov, err := buildProvider(cfg)
	if err != nil {
		m.setErr(serverID, err)
		return false, nil, err
	}

	remote, err := prov.ReadLock(ctx)
	if err != nil {
		m.setErr(serverID, err)
		return false, nil, err
	}
	if remote == nil {
		return false, nil, nil // Nothing pushed yet.
	}

	if remote.Status == "active" && remote.MachineID != machineID && !force {
		return false, remote, fmt.Errorf("world is currently hosted by %s (Rev #%d). Wait for them to close/release, or force take over", remote.HostName, remote.Revision)
	}

	if remote.MCVersion != "" && mcVer != "" && remote.MCVersion != mcVer && !force {
		return false, remote, fmt.Errorf("version mismatch: cloud world is %s %s, but this server is %s %s", remote.ServerType, remote.MCVersion, srvType, mcVer)
	}

	needDownload := force || remote.Revision > cfg.LocalRevision
	if needDownload {
		if m.hooks.IsRunning(serverID) {
			return false, remote, fmt.Errorf("stop the server before pulling a newer world bundle")
		}
		m.setPhase(serverID, fmt.Sprintf("Downloading world-bundle.zip (Rev #%d)…", remote.Revision))
		tmpZip := filepath.Join(m.cacheDir, fmt.Sprintf("pull-%s.zip", serverID))
		defer func() { _ = os.Remove(tmpZip) }()
		if err := prov.DownloadBundle(ctx, tmpZip); err != nil {
			m.setErr(serverID, err)
			m.emit("error", "World Pull Failed", fmt.Sprintf("%s: %v", srvName, err), serverID)
			return false, remote, err
		}
		m.setPhase(serverID, "Extracting world bundle (saving local backup first)…")
		if err := ExtractBundleZip(tmpZip, srvDir); err != nil {
			m.setErr(serverID, err)
			m.emit("error", "World Extract Failed", fmt.Sprintf("%s: %v", srvName, err), serverID)
			return false, remote, err
		}
		pulled = true
	}

	// Claim active host lock.
	claimed := *remote
	claimed.HostName = cfg.HostName
	claimed.MachineID = machineID
	claimed.Status = "active"
	claimed.UpdatedAt = time.Now().Format(time.RFC3339)
	if err := prov.WriteLock(ctx, claimed); err != nil {
		m.setErr(serverID, err)
		return pulled, &claimed, err
	}

	m.mu.Lock()
	c := m.store.Servers[serverID]
	c.LocalRevision = claimed.Revision
	c.LastSyncAt = claimed.UpdatedAt
	c.LastError = ""
	m.store.Servers[serverID] = c
	_ = m.saveLocked()
	m.mu.Unlock()

	if pulled {
		m.emit("success", "Pulled Latest World", fmt.Sprintf("%s updated to Rev #%d from %s!", srvName, remote.Revision, remote.HostName), serverID)
	}
	return pulled, &claimed, nil
}

// AutoPullOnAppOpen is called automatically by Auto Launch when TLauncher opens.
func (m *Manager) AutoPullOnAppOpen(serverID string) error {
	m.mu.Lock()
	cfg, ok := m.store.Servers[serverID]
	m.mu.Unlock()
	if !ok || cfg.Provider == ProviderNone || cfg.Provider == "" || !cfg.AutoPullOnAppOpen {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	_, _, err := m.PullAndClaim(ctx, serverID, false)
	if err != nil {
		m.emit("warn", "Auto-Pull Skipped", err.Error(), serverID)
	}
	return err
}

// AutoPushOnAppClose is called automatically by Auto Launch when TLauncher closes.
func (m *Manager) AutoPushOnAppClose(serverID string) error {
	m.mu.Lock()
	cfg, ok := m.store.Servers[serverID]
	m.mu.Unlock()
	if !ok || cfg.Provider == ProviderNone || cfg.Provider == "" || !cfg.AutoPushOnAppClose {
		return nil
	}
	if cfg.StopOnlyIfEmpty && m.hooks.OnlineCount != nil && m.hooks.OnlineCount(serverID) > 0 {
		m.emit("info", "World Push Skipped", "Friends are still playing on your server — leaving it running.", serverID)
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	_, err := m.ReleaseAndPush(ctx, serverID, "TLauncher closed")
	return err
}

// TestConnection verifies credentials & read/write access on the configured cloud provider.
// If override is non-nil, it tests the provided settings (falling back to saved secrets when blank).
func (m *Manager) TestConnection(ctx context.Context, serverID string, override *Config) error {
	m.mu.Lock()
	cfg := m.store.Servers[serverID]
	if override != nil {
		merged := *override
		merged.ServerID = serverID
		if merged.WebDAVPass == "" {
			merged.WebDAVPass = cfg.WebDAVPass
		}
		if merged.GitHubToken == "" {
			merged.GitHubToken = cfg.GitHubToken
		}
		cfg = merged
	}
	m.mu.Unlock()

	prov, err := buildProvider(cfg)
	if err != nil {
		return err
	}
	return prov.Test(ctx)
}

func (m *Manager) setPhase(serverID, phase string) {
	m.mu.Lock()
	m.busy[serverID] = phase
	m.mu.Unlock()
}

func (m *Manager) clearBusy(serverID string) {
	m.mu.Lock()
	delete(m.busy, serverID)
	m.mu.Unlock()
}

func (m *Manager) setErr(serverID string, err error) {
	m.mu.Lock()
	c := m.store.Servers[serverID]
	c.LastError = err.Error()
	m.store.Servers[serverID] = c
	_ = m.saveLocked()
	m.mu.Unlock()
}

func (m *Manager) emit(level, title, msg, serverID string) {
	if m.notifier != nil {
		m.notifier.Emit(level, title, msg, serverID)
	}
}
