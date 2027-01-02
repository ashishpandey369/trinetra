package worldsync

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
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
	MinecraftUsername  string       `json:"minecraftUsername,omitempty"`
	OwnerMachineID     string       `json:"ownerMachineId,omitempty"`
	LocalRole          MemberRole   `json:"localRole,omitempty"`
	IncludeAddons      bool         `json:"includeAddons"`
	AutoPullOnAppOpen      bool         `json:"autoPullOnAppOpen"`
	AutoPushOnAppClose     bool         `json:"autoPushOnAppClose"`
	StopOnlyIfEmpty        bool         `json:"stopOnlyIfEmpty"`
	CloudBackupIntervalMin int          `json:"cloudBackupIntervalMin,omitempty"` // 0=off, 1/5/10/15/30
	LocalRevision          int          `json:"localRevision"`
	LastSyncAt             string       `json:"lastSyncAt,omitempty"`
	LastError              string       `json:"lastError,omitempty"`
}

// View hides secrets when returning sync config to the UI and includes remote lock metadata.
type View struct {
	Config
	HasWebDAVPass    bool         `json:"hasWebdavPass"`
	HasGitHubToken   bool         `json:"hasGithubToken"`
	MachineID        string       `json:"machineId"`
	IsOwner          bool         `json:"isOwner"`
	StaleHost        bool         `json:"staleHost,omitempty"`
	CloudConnected   *bool        `json:"cloudConnected,omitempty"`
	LastHeartbeatAt  string       `json:"lastHeartbeatAt,omitempty"`
	LastHeartbeatErr string       `json:"lastHeartbeatErr,omitempty"`
	Members          []MemberInfo `json:"members,omitempty"`
	RemoteLock     *LockInfo    `json:"remoteLock,omitempty"`
	RemoteError    string       `json:"remoteError,omitempty"`
	Busy           bool         `json:"busy"`
	Phase          string       `json:"phase,omitempty"`
	ProgressBytes  int64        `json:"progressBytes"`
	ProgressTotal  int64        `json:"progressTotal"`
	ProgressPct    int          `json:"progressPct"`
	PushWarning    bool         `json:"pushWarning,omitempty"`
}

// ServerHooks connects worldsync to the server manager without import cycles.
type ServerHooks struct {
	Dir         func(serverID string) string
	Meta        func(serverID string) (name, srvType, mcVersion string, ok bool)
	IsRunning   func(serverID string) bool
	OnlineCount func(serverID string) int
	StopAndWait func(serverID string, timeout time.Duration) error
	JoinAddress func(serverID string) string
	ApplyRole   func(serverID, username string, isAdmin bool)
}

type storeData struct {
	MachineID string            `json:"machineId"`
	Servers   map[string]Config `json:"servers"`
}

type hbState struct {
	inFlight      bool
	lastWriteAt   time.Time
	lastDigest    string
	failCount     int
	nextAt        time.Time
	hasConnResult bool
	connOK        bool
	connErr       string
	connCheckedAt string
}

type syncProgress struct {
	phase   string
	done    int64
	total   int64
	pct     int
	warning bool
}

// Manager coordinates cloud world bundles, active-host locks, and automatic push/pull on app open/close.
type Manager struct {
	stateFile string
	cacheDir  string
	hooks     ServerHooks
	notifier  *notify.Center

	mu       sync.Mutex
	store    storeData
	busy     map[string]string
	progress map[string]syncProgress
	queued   map[string]bool
	hb       map[string]*hbState
	stopCh   chan struct{}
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
		busy:     make(map[string]string),
		progress: make(map[string]syncProgress),
		queued:   make(map[string]bool),
		hb:       make(map[string]*hbState),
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
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, m.stateFile); err != nil {
		return err
	}
	if dir, err := os.Open(filepath.Dir(m.stateFile)); err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	return nil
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
	prog := m.progress[serverID]
	hbSt := m.hb[serverID]
	machineID := m.store.MachineID
	var cloudConn *bool
	var lastHBAt, lastHBErr string
	if hbSt != nil && hbSt.hasConnResult {
		okVal := hbSt.connOK
		cloudConn = &okVal
		lastHBAt = hbSt.connCheckedAt
		lastHBErr = hbSt.connErr
	}
	m.mu.Unlock()

	if cfg.LocalRole == "" {
		if cfg.OwnerMachineID == "" || cfg.OwnerMachineID == machineID {
			cfg.LocalRole = RoleOwner
		} else {
			cfg.LocalRole = RoleCoHost
		}
	}
	isOwner := cfg.OwnerMachineID == "" || cfg.OwnerMachineID == machineID

	v := View{
		Config:           cfg,
		HasWebDAVPass:    cfg.WebDAVPass != "",
		HasGitHubToken:   cfg.GitHubToken != "",
		MachineID:        machineID,
		IsOwner:          isOwner,
		CloudConnected:   cloudConn,
		LastHeartbeatAt:  lastHBAt,
		LastHeartbeatErr: lastHBErr,
		Busy:             phase != "",
		Phase:            phase,
		ProgressBytes:    prog.done,
		ProgressTotal:    prog.total,
		ProgressPct:      prog.pct,
		PushWarning:      phase != "" && prog.warning,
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
			} else if lock != nil {
				v.RemoteLock = lock
				if lock.OwnerMachineID != "" {
					v.OwnerMachineID = lock.OwnerMachineID
					v.IsOwner = lock.OwnerMachineID == machineID
				}
				if mem, ok := lock.Members[machineID]; ok && mem.Role != "" {
					v.LocalRole = mem.Role
					m.mu.Lock()
					if c, exists := m.store.Servers[serverID]; exists && c.LocalRole != mem.Role {
						c.LocalRole = mem.Role
						m.store.Servers[serverID] = c
						_ = m.saveLocked()
					}
					m.mu.Unlock()
				}
				v.Members = buildMemberList(lock, cfg.Provider)
				if lock.Status == "active" && lock.MachineID != machineID {
					stale := true
					for _, mem := range v.Members {
						if mem.MachineID == lock.MachineID && mem.Online {
							stale = false
							break
						}
					}
					v.StaleHost = stale
				}
			}
		}
	}
	return v
}

func onlineThreshold(prov ProviderType) time.Duration {
	switch prov {
	case ProviderFolder:
		return 6 * time.Second
	case ProviderWebDAV:
		return 20 * time.Second
	default:
		return 45 * time.Second
	}
}

func buildMemberList(lock *LockInfo, prov ProviderType) []MemberInfo {
	if lock == nil || len(lock.Members) == 0 {
		return nil
	}
	now := time.Now()
	maxAge := onlineThreshold(prov)
	list := make([]MemberInfo, 0, len(lock.Members))
	for _, mem := range lock.Members {
		if t, err := time.Parse(time.RFC3339, mem.LastSeenAt); err == nil {
			mem.Online = now.Sub(t) <= maxAge
		}
		mem.IsHosting = lock.Status == "active" && lock.MachineID == mem.MachineID
		if mem.Role == "" {
			if lock.OwnerMachineID != "" && mem.MachineID == lock.OwnerMachineID {
				mem.Role = RoleOwner
			} else {
				mem.Role = RoleCoHost
			}
		}
		list = append(list, mem)
	}
	roleRank := func(r MemberRole) int {
		switch r {
		case RoleOwner:
			return 0
		case RoleAdmin:
			return 1
		case RoleCoHost:
			return 2
		case RolePlayer:
			return 3
		case RoleRevoked:
			return 4
		default:
			return 5
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].IsHosting != list[j].IsHosting {
			return list[i].IsHosting
		}
		if list[i].Online != list[j].Online {
			return list[i].Online
		}
		if roleRank(list[i].Role) != roleRank(list[j].Role) {
			return roleRank(list[i].Role) < roleRank(list[j].Role)
		}
		return strings.ToLower(list[i].HostName) < strings.ToLower(list[j].HostName)
	})
	return list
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
	if incoming.OwnerMachineID == "" {
		incoming.OwnerMachineID = existing.OwnerMachineID
	}
	if incoming.LocalRole == "" {
		incoming.LocalRole = existing.LocalRole
	}
	if incoming.MinecraftUsername == "" && existing.MinecraftUsername != "" {
		incoming.MinecraftUsername = existing.MinecraftUsername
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
		m.setProgress(serverID, "Stopping server to save world safely…", 0, 0, 8, true)
		if err := m.hooks.StopAndWait(serverID, 30*time.Second); err != nil {
			m.setErr(serverID, err)
			return LockInfo{}, err
		}
	}

	m.setProgress(serverID, "Compressing world bundle (.zip)…", 0, 0, 18, true)
	tmpZip := filepath.Join(m.cacheDir, fmt.Sprintf("push-%s.zip", serverID))
	defer func() { _ = os.Remove(tmpZip) }()

	sizeBytes, err := CreateBundleZip(srvDir, tmpZip, cfg.IncludeAddons)
	if err != nil {
		m.setErr(serverID, err)
		return LockInfo{}, fmt.Errorf("zip world: %w", err)
	}

	// Check remote lock for revocation / role and preserve member roster.
	nextRev := cfg.LocalRevision + 1
	var members map[string]MemberInfo
	ownerID := cfg.OwnerMachineID
	if ownerID == "" {
		ownerID = machineID
	}
	myRole := cfg.LocalRole
	if myRole == "" {
		myRole = RoleOwner
	}
	if remote, rErr := prov.ReadLock(ctx); rErr == nil && remote != nil {
		if remote.Revision >= nextRev {
			nextRev = remote.Revision + 1
		}
		if remote.OwnerMachineID != "" {
			ownerID = remote.OwnerMachineID
		}
		members = remote.Members
		if mem, exists := members[machineID]; exists && mem.Role != "" {
			myRole = mem.Role
		}
	}
	if myRole == RoleRevoked {
		err := fmt.Errorf("your access to this shared server was revoked by the owner")
		m.setErr(serverID, err)
		return LockInfo{}, err
	}
	if myRole == RolePlayer && ownerID != machineID {
		err := fmt.Errorf("your role is Player — ask the owner to promote you to Co-Host or Admin to push the world")
		m.setErr(serverID, err)
		return LockInfo{}, err
	}
	if members == nil {
		members = make(map[string]MemberInfo)
	}
	if ownerID == machineID {
		myRole = RoleOwner
	}
	nowStr := time.Now().Format(time.RFC3339)
	members[machineID] = MemberInfo{
		MachineID:         machineID,
		HostName:          cfg.HostName,
		MinecraftUsername: cfg.MinecraftUsername,
		Role:              myRole,
		LastSeenAt:        nowStr,
		ServerRunning:     false,
		PlayersOnline:     0,
	}

	m.setProgress(serverID, fmt.Sprintf("Uploading world-bundle.zip (%.1f MB)…", float64(sizeBytes)/(1024*1024)), 0, sizeBytes, 25, true)
	if err := prov.UploadBundle(ctx, tmpZip, func(done, total int64) {
		pct := 25
		if total > 0 {
			pct = 25 + int((done*73)/total)
		}
		if pct > 98 {
			pct = 98
		}
		m.setProgress(serverID, fmt.Sprintf("Uploading %.1f / %.1f MB (%d%%)…", float64(done)/(1024*1024), float64(total)/(1024*1024), pct), done, total, pct, true)
	}); err != nil {
		m.setErr(serverID, err)
		m.emit("error", "World Push Failed", fmt.Sprintf("%s: %v", srvName, err), serverID)
		return LockInfo{}, err
	}
	m.setProgress(serverID, "Finalizing cloud lock…", sizeBytes, sizeBytes, 99, true)

	lock := LockInfo{
		ServerName:     srvName,
		ServerType:     srvType,
		MCVersion:      mcVer,
		HostName:       cfg.HostName,
		MachineID:      machineID,
		OwnerMachineID: ownerID,
		Status:         "released",
		Revision:       nextRev,
		SizeBytes:      sizeBytes,
		UpdatedAt:      nowStr,
		Members:        members,
	}
	if err := prov.WriteLock(ctx, lock); err != nil {
		m.setErr(serverID, err)
		m.emit("error", "World Lock Update Failed", fmt.Sprintf("%s: %v", srvName, err), serverID)
		return LockInfo{}, err
	}

	m.mu.Lock()
	c := m.store.Servers[serverID]
	c.LocalRevision = nextRev
	c.OwnerMachineID = ownerID
	c.LocalRole = myRole
	c.LastSyncAt = lock.UpdatedAt
	c.LastError = ""
	m.store.Servers[serverID] = c
	_ = m.saveLocked()
	m.mu.Unlock()

	msg := fmt.Sprintf("%s saved & pushed (Rev #%d, %.1f MB) — safe to close or shut down now!", srvName, nextRev, float64(sizeBytes)/(1024*1024))
	if reason != "" {
		msg += " · " + reason
	}
	m.emit("success", "World Synced to Cloud", msg, serverID)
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

	// Enforce revocation / player-only role before pulling/claiming host lock.
	myRole := cfg.LocalRole
	if mem, exists := remote.Members[machineID]; exists && mem.Role != "" {
		myRole = mem.Role
	}
	if remote.OwnerMachineID != "" && remote.OwnerMachineID == machineID {
		myRole = RoleOwner
	}
	if myRole == RoleRevoked {
		err := fmt.Errorf("your access to this shared server was revoked by the owner")
		m.setErr(serverID, err)
		return false, remote, err
	}
	if myRole == RolePlayer && remote.OwnerMachineID != "" && remote.OwnerMachineID != machineID {
		err := fmt.Errorf("your role is Player — ask the owner to promote you to Co-Host or Admin to host the world")
		m.setErr(serverID, err)
		return false, remote, err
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

	// Claim active host lock while preserving roster metadata.
	nowStr := time.Now().Format(time.RFC3339)
	claimed := *remote
	claimed.HostName = cfg.HostName
	claimed.MachineID = machineID
	claimed.Status = "active"
	claimed.UpdatedAt = nowStr
	if claimed.OwnerMachineID == "" {
		if cfg.OwnerMachineID != "" {
			claimed.OwnerMachineID = cfg.OwnerMachineID
		} else {
			claimed.OwnerMachineID = machineID
		}
	}
	if claimed.Members == nil {
		claimed.Members = make(map[string]MemberInfo)
	}
	if myRole == "" {
		if claimed.OwnerMachineID == machineID {
			myRole = RoleOwner
		} else {
			myRole = RoleCoHost
		}
	}
	joinAddr := ""
	if m.hooks.JoinAddress != nil {
		joinAddr = m.hooks.JoinAddress(serverID)
	}
	claimed.JoinAddress = joinAddr
	claimed.Members[machineID] = MemberInfo{
		MachineID:         machineID,
		HostName:          cfg.HostName,
		MinecraftUsername: cfg.MinecraftUsername,
		Role:              myRole,
		LastSeenAt:        nowStr,
		ServerRunning:     m.hooks.IsRunning(serverID),
		JoinAddress:       joinAddr,
	}
	if err := prov.WriteLock(ctx, claimed); err != nil {
		m.setErr(serverID, err)
		return pulled, &claimed, err
	}

	// Ensure local whitelist/OP matches the synced role when this machine hosts.
	if cfg.MinecraftUsername != "" && m.hooks.ApplyRole != nil {
		m.hooks.ApplyRole(serverID, cfg.MinecraftUsername, myRole == RoleAdmin || myRole == RoleOwner)
	}

	m.mu.Lock()
	c := m.store.Servers[serverID]
	c.LocalRevision = claimed.Revision
	c.OwnerMachineID = claimed.OwnerMachineID
	c.LocalRole = myRole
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
	m.mu.Lock()
	if m.queued[serverID] {
		m.mu.Unlock()
		return nil // Already queued for final push.
	}
	m.queued[serverID] = true
	wasBusy := m.busy[serverID] != ""
	// Flag warning immediately so the UI shows the progress bar popup within <1 second!
	if wasBusy {
		p := m.progress[serverID]
		p.warning = true
		m.progress[serverID] = p
	} else {
		m.busy[serverID] = "Game closed — queued to push world to Cloud…"
		m.progress[serverID] = syncProgress{
			phase:   "Game closed — queued to push world to Cloud…",
			pct:     2,
			warning: true,
		}
	}
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.queued, serverID)
		m.mu.Unlock()
	}()

	m.emit("warn", "Saving & Pushing World…", "Do NOT shut down or sleep your laptop yet — queued to upload your latest world to the cloud.", serverID)

	// Wait cleanly if a periodic background backup is currently finishing so we never drop the final push.
	if wasBusy {
		deadline := time.Now().Add(2 * time.Minute)
		for time.Now().Before(deadline) {
			m.mu.Lock()
			stillBusy := m.busy[serverID] != ""
			m.mu.Unlock()
			if !stillBusy {
				break
			}
			time.Sleep(200 * time.Millisecond)
		}
	}

	// Clear placeholder queued label right before ReleaseAndPush takes ownership of busy[].
	m.mu.Lock()
	if strings.HasPrefix(m.busy[serverID], "Game closed — queued") {
		delete(m.busy, serverID)
	}
	m.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	_, err := m.ReleaseAndPush(ctx, serverID, "Game / TLauncher closed")
	return err
}

// SnapshotInfo describes a rotating local crash-recovery zip in .minehost-autosaves/.
type SnapshotInfo struct {
	Name      string `json:"name"`
	SizeBytes int64  `json:"sizeBytes"`
	CreatedAt string `json:"createdAt"`
}

// ListLocalSnapshots returns all saved snapshots in .minehost-autosaves/, newest first.
func (m *Manager) ListLocalSnapshots(serverID string) ([]SnapshotInfo, error) {
	dir := m.hooks.Dir(serverID)
	if dir == "" {
		return nil, fmt.Errorf("server %q not found", serverID)
	}
	snapDir := filepath.Join(dir, ".minehost-autosaves")
	entries, err := os.ReadDir(snapDir)
	if os.IsNotExist(err) {
		return []SnapshotInfo{}, nil
	}
	if err != nil {
		return nil, err
	}
	var out []SnapshotInfo
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".zip") {
			continue
		}
		info, iErr := e.Info()
		if iErr != nil {
			continue
		}
		out = append(out, SnapshotInfo{
			Name:      e.Name(),
			SizeBytes: info.Size(),
			CreatedAt: info.ModTime().UTC().Format(time.RFC3339),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt > out[j].CreatedAt
	})
	return out, nil
}

func validateSnapshotName(name string) (string, error) {
	clean := filepath.Base(strings.TrimSpace(name))
	if clean == "" || clean == "." || clean == ".." || !strings.HasSuffix(strings.ToLower(clean), ".zip") || strings.ContainsAny(name, `/\`) {
		return "", fmt.Errorf("invalid snapshot filename")
	}
	return clean, nil
}

// RestoreLocalSnapshot restores a chosen .minehost-autosaves/ zip snapshot safely (stops server if running).
func (m *Manager) RestoreLocalSnapshot(serverID, name string) error {
	clean, err := validateSnapshotName(name)
	if err != nil {
		return err
	}
	dir := m.hooks.Dir(serverID)
	if dir == "" {
		return fmt.Errorf("server %q not found", serverID)
	}
	zipPath := filepath.Join(dir, ".minehost-autosaves", clean)
	if _, err := os.Stat(zipPath); err != nil {
		return fmt.Errorf("snapshot %q not found", clean)
	}
	m.mu.Lock()
	if m.busy[serverID] != "" {
		cur := m.busy[serverID]
		m.mu.Unlock()
		return fmt.Errorf("cannot restore while cloud sync is busy (%s)", cur)
	}
	m.busy[serverID] = "Restoring snapshot…"
	m.mu.Unlock()
	defer m.clearBusy(serverID)

	if m.hooks.IsRunning(serverID) {
		if err := m.hooks.StopAndWait(serverID, 30*time.Second); err != nil {
			return fmt.Errorf("stop server before restore: %w", err)
		}
	}
	if err := ExtractBundleZip(zipPath, dir); err != nil {
		return err
	}
	m.emit("success", "Snapshot Restored", fmt.Sprintf("Restored %s (previous world backed up in .minehost-prev-backup/).", clean), serverID)
	return nil
}

// DeleteLocalSnapshot deletes a saved snapshot zip from .minehost-autosaves/.
func (m *Manager) DeleteLocalSnapshot(serverID, name string) error {
	clean, err := validateSnapshotName(name)
	if err != nil {
		return err
	}
	dir := m.hooks.Dir(serverID)
	if dir == "" {
		return fmt.Errorf("server %q not found", serverID)
	}
	if err := os.Remove(filepath.Join(dir, ".minehost-autosaves", clean)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// CreateLocalSnapshot saves a rotating crash-recovery zip snapshot inside .minehost-autosaves/
// (keeping the newest 5 snapshots).
func (m *Manager) CreateLocalSnapshot(serverID string) (string, int64, error) {
	dir := m.hooks.Dir(serverID)
	if dir == "" {
		return "", 0, fmt.Errorf("server %q not found", serverID)
	}
	m.mu.Lock()
	cfg := m.store.Servers[serverID]
	m.mu.Unlock()

	snapDir := filepath.Join(dir, ".minehost-autosaves")
	if err := os.MkdirAll(snapDir, 0o755); err != nil {
		return "", 0, err
	}
	name := fmt.Sprintf("snapshot-%s.zip", time.Now().Format("20060102-150405"))
	dest := filepath.Join(snapDir, name)
	size, err := CreateBundleZip(dir, dest, cfg.IncludeAddons)
	if err != nil {
		return "", 0, err
	}
	// Keep only the 5 newest snapshots to protect disk space.
	entries, err := os.ReadDir(snapDir)
	if err == nil {
		var zips []string
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".zip") {
				zips = append(zips, e.Name())
			}
		}
		sort.Strings(zips)
		for len(zips) > 5 {
			_ = os.Remove(filepath.Join(snapDir, zips[0]))
			zips = zips[1:]
		}
	}
	return dest, size, nil
}

// BackgroundCloudBackup zips and uploads the world while the server is still running (keeps lock active).
func (m *Manager) BackgroundCloudBackup(ctx context.Context, serverID string) error {
	m.mu.Lock()
	cfg, ok := m.store.Servers[serverID]
	if !ok || cfg.Provider == ProviderNone || cfg.Provider == "" || m.busy[serverID] != "" {
		m.mu.Unlock()
		return nil
	}
	m.busy[serverID] = "Auto-saving snapshot to cloud…"
	machineID := m.store.MachineID
	m.mu.Unlock()
	defer m.clearBusy(serverID)

	srvDir := m.hooks.Dir(serverID)
	srvName, srvType, mcVer, exists := m.hooks.Meta(serverID)
	if !exists || srvDir == "" {
		return nil
	}
	prov, err := buildProvider(cfg)
	if err != nil {
		return err
	}
	m.setProgress(serverID, "Creating local snapshot (.zip)…", 0, 0, 15, false)
	snapPath, sizeBytes, err := m.CreateLocalSnapshot(serverID)
	if err != nil {
		return err
	}
	// Only upload from the active host (or when no lock exists) to avoid conflicting revisions.
	remote, _ := prov.ReadLock(ctx)
	if remote != nil && remote.Status == "active" && remote.MachineID != machineID {
		return nil
	}
	nextRev := cfg.LocalRevision + 1
	if remote != nil && remote.Revision >= nextRev {
		nextRev = remote.Revision + 1
	}
	m.setProgress(serverID, fmt.Sprintf("Uploading cloud backup (%.1f MB)…", float64(sizeBytes)/(1024*1024)), 0, sizeBytes, 25, false)
	if err := prov.UploadBundle(ctx, snapPath, func(done, total int64) {
		pct := 25
		if total > 0 {
			pct = 25 + int((done*73)/total)
		}
		if pct > 98 {
			pct = 98
		}
		m.setProgress(serverID, fmt.Sprintf("Cloud backup: %.1f / %.1f MB (%d%%)…", float64(done)/(1024*1024), float64(total)/(1024*1024), pct), done, total, pct, false)
	}); err != nil {
		m.setErr(serverID, err)
		return err
	}
	m.setProgress(serverID, "Updating cloud lock…", sizeBytes, sizeBytes, 99, false)
	nowStr := time.Now().Format(time.RFC3339)
	var members map[string]MemberInfo
	ownerID := cfg.OwnerMachineID
	if ownerID == "" {
		ownerID = machineID
	}
	if remote != nil {
		members = remote.Members
		if remote.OwnerMachineID != "" {
			ownerID = remote.OwnerMachineID
		}
	}
	if members == nil {
		members = make(map[string]MemberInfo)
	}
	joinAddr := ""
	if m.hooks.JoinAddress != nil {
		joinAddr = m.hooks.JoinAddress(serverID)
	}
	online := 0
	if m.hooks.OnlineCount != nil {
		online = m.hooks.OnlineCount(serverID)
	}
	myRole := cfg.LocalRole
	if myRole == "" {
		if ownerID == machineID {
			myRole = RoleOwner
		} else {
			myRole = RoleCoHost
		}
	}
	members[machineID] = MemberInfo{
		MachineID:         machineID,
		HostName:          cfg.HostName,
		MinecraftUsername: cfg.MinecraftUsername,
		Role:              myRole,
		LastSeenAt:        nowStr,
		ServerRunning:     m.hooks.IsRunning(serverID),
		JoinAddress:       joinAddr,
		PlayersOnline:     online,
	}
	lock := LockInfo{
		ServerName:     srvName,
		ServerType:     srvType,
		MCVersion:      mcVer,
		HostName:       cfg.HostName,
		MachineID:      machineID,
		OwnerMachineID: ownerID,
		Status:         "active",
		Revision:       nextRev,
		SizeBytes:      sizeBytes,
		JoinAddress:    joinAddr,
		UpdatedAt:      nowStr,
		Members:        members,
	}
	if err := prov.WriteLock(ctx, lock); err != nil {
		m.setErr(serverID, err)
		return err
	}
	m.mu.Lock()
	c := m.store.Servers[serverID]
	c.LocalRevision = nextRev
	c.LastSyncAt = nowStr
	c.LastError = ""
	m.store.Servers[serverID] = c
	_ = m.saveLocked()
	m.mu.Unlock()
	return nil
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

// TestProviderConfig verifies cloud credentials without requiring an existing server ID
// (used by the Create Server modal's Check Cloud Connection button).
func TestProviderConfig(ctx context.Context, cfg Config) error {
	if cfg.ServerID == "" {
		cfg.ServerID = "probe"
	}
	prov, err := buildProvider(cfg)
	if err != nil {
		return err
	}
	return prov.Test(ctx)
}

// CreateInvite builds a one-click invite code bundling server specs and cloud sync credentials.
func (m *Manager) CreateInvite(serverID string, role MemberRole, friendUsername, pin string, port, memoryMB int, motd string, onlineMode bool) (string, error) {
	if role != RoleAdmin && role != RoleCoHost && role != RolePlayer {
		role = RoleCoHost
	}
	m.mu.Lock()
	cfg, ok := m.store.Servers[serverID]
	if !ok || cfg.Provider == ProviderNone || cfg.Provider == "" {
		m.mu.Unlock()
		return "", fmt.Errorf("configure Cloud Sync (e.g. Koofr) before generating a friend invite")
	}
	machineID := m.store.MachineID
	if cfg.OwnerMachineID == "" {
		cfg.OwnerMachineID = machineID
		cfg.LocalRole = RoleOwner
		m.store.Servers[serverID] = cfg
		_ = m.saveLocked()
	}
	m.mu.Unlock()

	srvName, srvType, mcVer, exists := m.hooks.Meta(serverID)
	if !exists {
		return "", fmt.Errorf("server %q not found", serverID)
	}
	friendUsername = strings.TrimSpace(friendUsername)
	if friendUsername != "" && m.hooks.ApplyRole != nil {
		m.hooks.ApplyRole(serverID, friendUsername, role == RoleAdmin)
	}

	payload := InvitePayload{
		Version:            1,
		ServerName:         srvName,
		ServerType:         srvType,
		MCVersion:          mcVer,
		Port:               port,
		MemoryMB:           memoryMB,
		MOTD:               motd,
		OnlineMode:         onlineMode,
		Provider:           cfg.Provider,
		FolderPath:         cfg.FolderPath,
		WebDAVURL:          cfg.WebDAVURL,
		WebDAVUser:         cfg.WebDAVUser,
		WebDAVPass:         cfg.WebDAVPass,
		GitHubRepo:         cfg.GitHubRepo,
		GitHubToken:        cfg.GitHubToken,
		IncludeAddons:      cfg.IncludeAddons,
		AutoPullOnAppOpen:  cfg.AutoPullOnAppOpen,
		AutoPushOnAppClose: cfg.AutoPushOnAppClose,
		StopOnlyIfEmpty:    cfg.StopOnlyIfEmpty,
		OwnerMachineID:     cfg.OwnerMachineID,
		OwnerHostName:      cfg.HostName,
		GrantRole:          role,
		FriendUsername:     friendUsername,
		CreatedAt:          time.Now().Format(time.RFC3339),
	}
	return EncodeInvite(payload, pin)
}

// ApplyInviteToServer configures cloud sync on a friend's newly created server from an invite payload
// and registers their machine in the shared active-host.json roster.
func (m *Manager) ApplyInviteToServer(ctx context.Context, serverID string, inv InvitePayload, friendHostName, friendMCUsername string) (View, error) {
	if strings.TrimSpace(friendHostName) == "" {
		friendHostName = defaultHostName()
	}
	if strings.TrimSpace(friendMCUsername) == "" {
		friendMCUsername = strings.TrimSpace(inv.FriendUsername)
	}
	role := inv.GrantRole
	if role == "" {
		role = RoleCoHost
	}
	cfg := Config{
		ServerID:           serverID,
		Provider:           inv.Provider,
		FolderPath:         inv.FolderPath,
		WebDAVURL:          inv.WebDAVURL,
		WebDAVUser:         inv.WebDAVUser,
		WebDAVPass:         inv.WebDAVPass,
		GitHubRepo:         inv.GitHubRepo,
		GitHubToken:        inv.GitHubToken,
		HostName:           strings.TrimSpace(friendHostName),
		MinecraftUsername:  strings.TrimSpace(friendMCUsername),
		OwnerMachineID:     inv.OwnerMachineID,
		LocalRole:          role,
		IncludeAddons:      inv.IncludeAddons,
		AutoPullOnAppOpen:  inv.AutoPullOnAppOpen,
		AutoPushOnAppClose: inv.AutoPushOnAppClose,
		StopOnlyIfEmpty:    inv.StopOnlyIfEmpty,
	}
	m.mu.Lock()
	m.store.Servers[serverID] = cfg
	err := m.saveLocked()
	m.mu.Unlock()
	if err != nil {
		return View{}, err
	}
	if cfg.MinecraftUsername != "" && m.hooks.ApplyRole != nil {
		m.hooks.ApplyRole(serverID, cfg.MinecraftUsername, role == RoleAdmin)
	}
	// Best-effort registration in remote roster right away.
	_ = m.Heartbeat(ctx, serverID)
	return m.GetView(ctx, serverID, true), nil
}

// Heartbeat publishes this machine's online status, active server info, and join address
// to the shared active-host.json roster, and applies any role update made by the owner.
func (m *Manager) Heartbeat(ctx context.Context, serverID string) error {
	return m.heartbeat(ctx, serverID, true)
}

func heartbeatKeepalive(prov ProviderType) time.Duration {
	switch prov {
	case ProviderFolder:
		return 1 * time.Second
	case ProviderWebDAV:
		return 5 * time.Second
	default:
		return 15 * time.Second
	}
}

func (m *Manager) heartbeat(ctx context.Context, serverID string, forceWrite bool) error {
	m.mu.Lock()
	cfg, ok := m.store.Servers[serverID]
	if !ok || cfg.Provider == ProviderNone || cfg.Provider == "" || m.busy[serverID] != "" {
		m.mu.Unlock()
		return nil
	}
	st := m.hb[serverID]
	if st == nil {
		st = &hbState{}
		m.hb[serverID] = st
	}
	if !forceWrite && (st.inFlight || time.Now().Before(st.nextAt)) {
		m.mu.Unlock()
		return nil
	}
	st.inFlight = true
	machineID := m.store.MachineID
	m.mu.Unlock()

	defer func() {
		m.mu.Lock()
		if cur := m.hb[serverID]; cur != nil {
			cur.inFlight = false
		}
		m.mu.Unlock()
	}()

	recordErr := func(err error) error {
		m.mu.Lock()
		if cur := m.hb[serverID]; cur != nil {
			cur.failCount++
			cur.hasConnResult = true
			cur.connOK = false
			cur.connErr = err.Error()
			cur.connCheckedAt = time.Now().Format(time.RFC3339)
			delay := time.Duration(cur.failCount*2) * time.Second
			if err != nil && (strings.Contains(err.Error(), "429") || strings.Contains(err.Error(), "403") || strings.Contains(strings.ToLower(err.Error()), "rate")) {
				delay = 15 * time.Second
			}
			if delay > 60*time.Second {
				delay = 60 * time.Second
			}
			cur.nextAt = time.Now().Add(delay)
		}
		m.mu.Unlock()
		return err
	}

	srvName, srvType, mcVer, exists := m.hooks.Meta(serverID)
	if !exists {
		return nil
	}
	prov, err := buildProvider(cfg)
	if err != nil {
		return recordErr(err)
	}

	running := m.hooks.IsRunning(serverID)
	online := 0
	if m.hooks.OnlineCount != nil && running {
		online = m.hooks.OnlineCount(serverID)
	}
	joinAddr := ""
	if m.hooks.JoinAddress != nil && running {
		joinAddr = m.hooks.JoinAddress(serverID)
	}
	digest := fmt.Sprintf("%t|%d|%s|%s|%s|%s", running, online, joinAddr, cfg.HostName, cfg.MinecraftUsername, cfg.LocalRole)

	m.mu.Lock()
	shouldWrite := forceWrite || st.lastDigest != digest || time.Since(st.lastWriteAt) >= heartbeatKeepalive(cfg.Provider)
	m.mu.Unlock()

	// Fast path on 1s tick for unchanged HTTP providers: skip redundant PUT calls to avoid rate limits.
	if !shouldWrite {
		return nil
	}

	lock, err := prov.ReadLock(ctx)
	if err != nil {
		return recordErr(err)
	}
	nowStr := time.Now().Format(time.RFC3339)
	if lock == nil {
		ownerID := cfg.OwnerMachineID
		if ownerID == "" {
			ownerID = machineID
		}
		lock = &LockInfo{
			ServerName:     srvName,
			ServerType:     srvType,
			MCVersion:      mcVer,
			HostName:       cfg.HostName,
			MachineID:      machineID,
			OwnerMachineID: ownerID,
			Status:         "released",
			UpdatedAt:      nowStr,
			Members:        make(map[string]MemberInfo),
		}
	}
	if lock.Members == nil {
		lock.Members = make(map[string]MemberInfo)
	}
	if lock.OwnerMachineID == "" && cfg.OwnerMachineID != "" {
		lock.OwnerMachineID = cfg.OwnerMachineID
	}

	myRole := cfg.LocalRole
	if lock.OwnerMachineID == machineID {
		myRole = RoleOwner
	} else if prev, found := lock.Members[machineID]; found && prev.Role != "" {
		myRole = prev.Role
	} else if myRole == "" {
		myRole = RoleCoHost
	}

	lock.Members[machineID] = MemberInfo{
		MachineID:         machineID,
		HostName:          cfg.HostName,
		MinecraftUsername: cfg.MinecraftUsername,
		Role:              myRole,
		LastSeenAt:        nowStr,
		ServerRunning:     running,
		JoinAddress:       joinAddr,
		PlayersOnline:     online,
	}
	if running && (lock.MachineID == machineID || lock.Status != "active") {
		lock.Status = "active"
		lock.MachineID = machineID
		lock.HostName = cfg.HostName
		lock.JoinAddress = joinAddr
		lock.UpdatedAt = nowStr
	}

	// Best-effort re-read merge to avoid clobbering a concurrent friend heartbeat or role update.
	if latest, lErr := prov.ReadLock(ctx); lErr == nil && latest != nil {
		if latest.Revision > lock.Revision {
			lock.Revision = latest.Revision
			lock.SizeBytes = latest.SizeBytes
		}
		if latest.Status == "active" && latest.MachineID != machineID && !running {
			lock.Status = latest.Status
			lock.MachineID = latest.MachineID
			lock.HostName = latest.HostName
			lock.JoinAddress = latest.JoinAddress
		}
		for id, peer := range latest.Members {
			if id == machineID {
				// Always honor owner's latest role for ourselves.
				if peer.Role != "" && lock.OwnerMachineID != machineID {
					myRole = peer.Role
					me := lock.Members[machineID]
					me.Role = myRole
					lock.Members[machineID] = me
				}
				continue
			}
			cur, exists := lock.Members[id]
			if !exists || peer.LastSeenAt >= cur.LastSeenAt {
				lock.Members[id] = peer
			}
		}
	}

	if err := prov.WriteLock(ctx, *lock); err != nil {
		return recordErr(err)
	}

	m.mu.Lock()
	if cur := m.hb[serverID]; cur != nil {
		cur.lastWriteAt = time.Now()
		cur.lastDigest = digest
		cur.failCount = 0
		cur.nextAt = time.Time{}
		cur.hasConnResult = true
		cur.connOK = true
		cur.connErr = ""
		cur.connCheckedAt = time.Now().Format(time.RFC3339)
	}
	m.mu.Unlock()

	// Sync local role & auto-apply OP/whitelist if owner changed this friend's role.
	if myRole != cfg.LocalRole {
		m.mu.Lock()
		c := m.store.Servers[serverID]
		c.LocalRole = myRole
		if lock.OwnerMachineID != "" {
			c.OwnerMachineID = lock.OwnerMachineID
		}
		m.store.Servers[serverID] = c
		_ = m.saveLocked()
		m.mu.Unlock()
		if cfg.MinecraftUsername != "" && m.hooks.ApplyRole != nil && myRole != RoleRevoked {
			m.hooks.ApplyRole(serverID, cfg.MinecraftUsername, myRole == RoleAdmin || myRole == RoleOwner)
		}
	}
	return nil
}

// SetMemberRole lets the server owner (or an admin for non-admin members) change a friend's role.
func (m *Manager) SetMemberRole(ctx context.Context, serverID, targetMachineID string, newRole MemberRole) (View, error) {
	switch newRole {
	case RoleAdmin, RoleCoHost, RolePlayer, RoleRevoked:
	default:
		return View{}, fmt.Errorf("invalid role %q", newRole)
	}

	m.mu.Lock()
	cfg, ok := m.store.Servers[serverID]
	machineID := m.store.MachineID
	m.mu.Unlock()
	if !ok || cfg.Provider == ProviderNone || cfg.Provider == "" {
		return View{}, fmt.Errorf("cloud sync is not configured")
	}
	prov, err := buildProvider(cfg)
	if err != nil {
		return View{}, err
	}
	lock, err := prov.ReadLock(ctx)
	if err != nil {
		return View{}, err
	}
	if lock == nil || lock.Members == nil {
		return View{}, fmt.Errorf("no synced members found yet")
	}
	ownerID := lock.OwnerMachineID
	if ownerID == "" {
		ownerID = cfg.OwnerMachineID
	}
	if ownerID == "" {
		ownerID = machineID
	}
	callerRole := cfg.LocalRole
	if machineID == ownerID {
		callerRole = RoleOwner
	} else if me, exists := lock.Members[machineID]; exists && me.Role != "" {
		callerRole = me.Role
	}
	if callerRole != RoleOwner && callerRole != RoleAdmin {
		return View{}, fmt.Errorf("only the server owner or an admin can change member roles")
	}
	if targetMachineID == ownerID {
		return View{}, fmt.Errorf("cannot change the server owner's role")
	}
	target, found := lock.Members[targetMachineID]
	if !found {
		return View{}, fmt.Errorf("member not found in roster")
	}
	if callerRole == RoleAdmin && (target.Role == RoleAdmin || newRole == RoleAdmin || newRole == RoleRevoked) {
		return View{}, fmt.Errorf("only the server owner can promote/demote or revoke admins")
	}

	target.Role = newRole
	lock.Members[targetMachineID] = target
	lock.UpdatedAt = time.Now().Format(time.RFC3339)
	if err := prov.WriteLock(ctx, *lock); err != nil {
		return View{}, err
	}
	if target.MinecraftUsername != "" && m.hooks.ApplyRole != nil && newRole != RoleRevoked {
		m.hooks.ApplyRole(serverID, target.MinecraftUsername, newRole == RoleAdmin)
	}
	m.emit("info", "Member Role Updated", fmt.Sprintf("%s is now %s.", target.HostName, strings.ToUpper(string(newRole))), serverID)
	return m.GetView(ctx, serverID, true), nil
}

// StartHeartbeat runs a non-overlapping 1-second heartbeat loop for synced servers.
// Folder sync writes every 1s; HTTP providers (Koofr WebDAV / GitHub) push immediately on any
// state change with safe keepalive intervals and automatic backoff on rate limits or errors.
func (m *Manager) StartHeartbeat() {
	m.mu.Lock()
	if m.stopCh != nil {
		m.mu.Unlock()
		return
	}
	m.stopCh = make(chan struct{})
	stopCh := m.stopCh
	m.mu.Unlock()

	go func() {
		ticker := time.NewTicker(1 * time.Second)
		defer ticker.Stop()
		lastAutoBackup := make(map[string]time.Time)
		for {
			select {
			case <-stopCh:
				return
			case <-ticker.C:
				m.mu.Lock()
				type item struct {
					id          string
					intervalMin int
				}
				items := make([]item, 0, len(m.store.Servers))
				for id, cfg := range m.store.Servers {
					if cfg.Provider != ProviderNone && cfg.Provider != "" {
						items = append(items, item{id: id, intervalMin: cfg.CloudBackupIntervalMin})
					}
				}
				m.mu.Unlock()
				for _, it := range items {
					go func(srvID string) {
						ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
						defer cancel()
						_ = m.heartbeat(ctx, srvID, false)
					}(it.id)
					if it.intervalMin > 0 && m.hooks.IsRunning != nil && m.hooks.IsRunning(it.id) {
						last, seen := lastAutoBackup[it.id]
						if !seen {
							// Wait a full interval after server starts instead of uploading during boot spike.
							lastAutoBackup[it.id] = time.Now()
						} else if time.Since(last) >= time.Duration(it.intervalMin)*time.Minute {
							lastAutoBackup[it.id] = time.Now()
							go func(srvID string) {
								ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
								defer cancel()
								_ = m.BackgroundCloudBackup(ctx, srvID)
							}(it.id)
						}
					} else {
						delete(lastAutoBackup, it.id)
					}
				}
			}
		}
	}()
}

// RemoveServer deletes all persisted cloud sync config and in-memory state for a deleted server
// so background heartbeats stop immediately.
func (m *Manager) RemoveServer(serverID string) {
	m.mu.Lock()
	delete(m.store.Servers, serverID)
	delete(m.busy, serverID)
	delete(m.progress, serverID)
	delete(m.queued, serverID)
	delete(m.hb, serverID)
	_ = m.saveLocked()
	m.mu.Unlock()
}

// StopHeartbeat stops the background presence ticker.
func (m *Manager) StopHeartbeat() {
	m.mu.Lock()
	if m.stopCh != nil {
		close(m.stopCh)
		m.stopCh = nil
	}
	m.mu.Unlock()
}

func (m *Manager) setPhase(serverID, phase string) {
	m.mu.Lock()
	m.busy[serverID] = phase
	p := m.progress[serverID]
	p.phase = phase
	m.progress[serverID] = p
	m.mu.Unlock()
}

func (m *Manager) setProgress(serverID, phase string, done, total int64, pct int, warning bool) {
	m.mu.Lock()
	m.busy[serverID] = phase
	m.progress[serverID] = syncProgress{
		phase:   phase,
		done:    done,
		total:   total,
		pct:     pct,
		warning: warning,
	}
	m.mu.Unlock()
}

func (m *Manager) clearBusy(serverID string) {
	m.mu.Lock()
	delete(m.busy, serverID)
	delete(m.progress, serverID)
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
