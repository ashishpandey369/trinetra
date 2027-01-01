package server

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"minehost/internal/catalog"
	"minehost/internal/config"
	"minehost/internal/download"
	"minehost/internal/java"
)

// Status represents a server's runtime lifecycle state.
type Status string

const (
	StatusInstalling Status = "installing"
	StatusStopped    Status = "stopped"
	StatusStarting   Status = "starting"
	StatusRunning    Status = "running"
	StatusStopping   Status = "stopping"
	StatusError      Status = "error"
)

// Config holds persistent metadata for a Minecraft server instance.
type Config struct {
	ID           string             `json:"id"`
	Name         string             `json:"name"`
	Type         catalog.ServerType `json:"type"`
	MCVersion    string             `json:"mcVersion"`
	BuildLabel   string             `json:"buildLabel"`
	MemoryMB     int                `json:"memoryMB"`
	Port         int                `json:"port"`
	JavaMajor    int                `json:"javaMajor"`
	JavaPath     string             `json:"javaPath,omitempty"`
	EULAAccepted bool               `json:"eulaAccepted"`
	CreatedAt       time.Time          `json:"createdAt"`
	LastStarted     *time.Time         `json:"lastStarted,omitempty"`
	ExtraJVMArgs    string             `json:"extraJvmArgs,omitempty"`
	AutoRestartTime string             `json:"autoRestartTime,omitempty"` // optional "HH:MM" local daily restart
}

// View is the API-friendly snapshot of a server including live status and progress.
type View struct {
	Config
	Dir              string   `json:"dir"`
	WorldDir         string   `json:"worldDir"`
	SnapshotsDir     string   `json:"snapshotsDir"`
	SnapshotCount    int      `json:"snapshotCount"`
	LastSavedAt      *string  `json:"lastSavedAt,omitempty"`
	HasIcon          bool     `json:"hasIcon"`
	CrashHint        string   `json:"crashHint,omitempty"`
	DirSizeBytes     int64    `json:"dirSizeBytes"`
	Status           Status   `json:"status"`
	PID              int      `json:"pid,omitempty"`
	StartedAt        *string  `json:"startedAt,omitempty"`
	SetupPhase       string   `json:"setupPhase,omitempty"`
	SetupBytes       int64    `json:"setupBytes,omitempty"`
	SetupTotal       int64    `json:"setupTotal,omitempty"`
	ErrorMessage     string   `json:"errorMessage,omitempty"`
	LocalIPs         []string `json:"localIps"`
	JoinLocal        string   `json:"joinLocal"`
	JoinLAN          string   `json:"joinLan,omitempty"`
	HasServerJar     bool     `json:"hasServerJar"`
	OnlineMode       bool     `json:"onlineMode"`
	WhitelistEnabled bool     `json:"whitelistEnabled"`
	AuthErrorHint    string   `json:"authErrorHint,omitempty"`
	Stats            Stats    `json:"stats"`
}

// CreateRequest captures user input from the Create Server wizard.
type CreateRequest struct {
	Name         string             `json:"name"`
	Type         catalog.ServerType `json:"type"`
	MCVersion    string             `json:"mcVersion"`
	MemoryMB     int                `json:"memoryMB"`
	Port         int                `json:"port"`
	EULAAccepted bool               `json:"eulaAccepted"`
	OnlineMode     *bool              `json:"onlineMode,omitempty"`
	MOTD           string             `json:"motd"`
	LocalWorldPath string             `json:"localWorldPath,omitempty"`
}

type managedServer struct {
	cfg           Config
	dir           string
	status        Status
	setupPhase    string
	setupBytes    int64
	setupTotal    int64
	errorMessage  string
	crashHint     string
	authErrorHint string
	startedAt     *time.Time
	lastSavedAt   *time.Time
	cmd           *exec.Cmd
	stdin         io.WriteCloser
	console       *ConsoleBuffer
	doneCh        chan struct{}
	onlinePlayers map[string]struct{}
	lastTPS       string
	lastCPU       *cpuSample
	lastCPUPct    float64
}

// EventCallback receives server lifecycle notifications (online, stopped, error, ready).
type EventCallback func(level, title, message, serverID string)

// Manager coordinates all Minecraft server instances owned by MineHost.
type Manager struct {
	paths   *config.Paths
	javaMgr *java.Manager
	catalog *catalog.Service

	mu      sync.Mutex
	servers map[string]*managedServer
	onEvent EventCallback
}

// SetEventCallback registers a listener for server lifecycle notifications.
func (m *Manager) SetEventCallback(cb EventCallback) {
	m.mu.Lock()
	m.onEvent = cb
	m.mu.Unlock()
}

func (m *Manager) emitEvent(level, title, message, serverID string) {
	m.mu.Lock()
	cb := m.onEvent
	m.mu.Unlock()
	if cb != nil {
		cb(level, title, message, serverID)
	}
}

// NewManager creates a server manager and loads any previously saved servers from disk.
func NewManager(paths *config.Paths, javaMgr *java.Manager, cat *catalog.Service) (*Manager, error) {
	m := &Manager{
		paths:   paths,
		javaMgr: javaMgr,
		catalog: cat,
		servers: make(map[string]*managedServer),
	}
	if err := m.loadState(); err != nil {
		return nil, err
	}
	return m, nil
}

var (
	validIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,48}$`)
	slugRe    = regexp.MustCompile(`[^a-z0-9]+`)
)

func slugify(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	s = slugRe.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-_")
	if s == "" {
		s = "server"
	}
	if len(s) > 36 {
		s = strings.TrimRight(s[:36], "-_")
	}
	return s
}

func (m *Manager) loadState() error {
	data, err := os.ReadFile(m.paths.StateFile)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read servers state: %w", err)
	}
	var list []Config
	if err := json.Unmarshal(data, &list); err != nil {
		return fmt.Errorf("parse servers state: %w", err)
	}
	for _, cfg := range list {
		if !validIDRe.MatchString(cfg.ID) {
			continue
		}
		dir := filepath.Join(m.paths.ServersDir, cfg.ID)
		ms := &managedServer{
			cfg:     cfg,
			dir:     dir,
			status:  StatusStopped,
			console: NewConsoleBuffer(2000),
		}
		if info, err := os.Stat(filepath.Join(dir, "server.jar")); err != nil || info.Size() == 0 {
			if err == nil && info.Size() == 0 {
				ms.errorMessage = "server.jar is empty/corrupted — reinstall or recreate server"
			} else {
				ms.errorMessage = "server.jar missing — reinstall or recreate server"
			}
			ms.status = StatusError
		}
		m.servers[cfg.ID] = ms
	}
	return nil
}

func (m *Manager) saveStateLocked() error {
	list := make([]Config, 0, len(m.servers))
	for _, ms := range m.servers {
		list = append(list, ms.cfg)
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].CreatedAt.Before(list[j].CreatedAt)
	})
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(m.paths.StateFile, data, 0o644)
}

func (m *Manager) buildViewLocked(ms *managedServer, localIPs []string) View {
	port := ms.cfg.Port
	if port <= 0 {
		port = 25565
	}
	v := View{
		Config:        ms.cfg,
		Dir:           ms.dir,
		WorldDir:      filepath.Join(ms.dir, "world"),
		SnapshotsDir:  filepath.Join(ms.dir, ".minehost-autosaves"),
		Status:        ms.status,
		SetupPhase:    ms.setupPhase,
		SetupBytes:    ms.setupBytes,
		SetupTotal:    ms.setupTotal,
		ErrorMessage:  ms.errorMessage,
		CrashHint:     ms.crashHint,
		HasIcon:       HasServerIcon(ms.dir),
		LocalIPs:      localIPs,
		JoinLocal:     fmt.Sprintf("localhost:%d", port),
		AuthErrorHint: ms.authErrorHint,
	}
	if entries, err := os.ReadDir(v.SnapshotsDir); err == nil {
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".zip") {
				v.SnapshotCount++
			}
		}
	}
	if ms.lastSavedAt != nil {
		ls := ms.lastSavedAt.Format(time.RFC3339)
		v.LastSavedAt = &ls
	} else if st, err := os.Stat(filepath.Join(v.WorldDir, "level.dat")); err == nil {
		ls := st.ModTime().UTC().Format(time.RFC3339)
		v.LastSavedAt = &ls
	}
	if len(localIPs) > 0 {
		v.JoinLAN = fmt.Sprintf("%s:%d", localIPs[0], port)
	}
	if ms.cmd != nil && ms.cmd.Process != nil {
		v.PID = ms.cmd.Process.Pid
	}
	if ms.startedAt != nil {
		s := ms.startedAt.Format(time.RFC3339)
		v.StartedAt = &s
	}
	if _, err := os.Stat(filepath.Join(ms.dir, "server.jar")); err == nil {
		v.HasServerJar = true
	}
	v.OnlineMode = true
	maxPlayers := 20
	if props, err := ReadProperties(ms.dir); err == nil {
		if strings.EqualFold(props["online-mode"], "false") {
			v.OnlineMode = false
		}
		if strings.EqualFold(props["white-list"], "true") {
			v.WhitelistEnabled = true
		}
		maxPlayers = parseMaxPlayers(props)
	}
	v.Stats = ms.computeStatsLocked(maxPlayers)
	v.DirSizeBytes = CalcDirSize(ms.dir)
	return v
}

// List returns snapshots of all servers sorted by creation date.
func (m *Manager) List() []View {
	ips := LocalIPv4Addresses()
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]View, 0, len(m.servers))
	for _, ms := range m.servers {
		out = append(out, m.buildViewLocked(ms, ips))
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out
}

// Get returns a snapshot of a single server.
func (m *Manager) Get(id string) (View, error) {
	if !validIDRe.MatchString(id) {
		return View{}, fmt.Errorf("invalid server id")
	}
	ips := LocalIPv4Addresses()
	m.mu.Lock()
	defer m.mu.Unlock()
	ms, ok := m.servers[id]
	if !ok {
		return View{}, fmt.Errorf("server %q not found", id)
	}
	return m.buildViewLocked(ms, ips), nil
}

// Create validates input, registers a server immediately, and downloads Java + server JAR asynchronously.
func (m *Manager) Create(req CreateRequest) (View, error) {
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		return View{}, fmt.Errorf("server name is required")
	}
	if req.Type != catalog.TypeVanilla && req.Type != catalog.TypePaper && req.Type != catalog.TypeFabric {
		return View{}, fmt.Errorf("unsupported server type %q", req.Type)
	}
	req.MCVersion = strings.TrimSpace(req.MCVersion)
	if req.MCVersion == "" {
		return View{}, fmt.Errorf("Minecraft version is required")
	}
	if req.MemoryMB == 0 {
		req.MemoryMB = 2048
	}
	if req.MemoryMB < 512 || req.MemoryMB > 65536 {
		return View{}, fmt.Errorf("memory must be between 512 MB and 65536 MB")
	}
	if req.Port == 0 {
		req.Port = 25565
	}
	if req.Port < 1024 || req.Port > 65535 {
		return View{}, fmt.Errorf("port must be between 1024 and 65535")
	}

	m.mu.Lock()
	baseID := slugify(req.Name)
	id := baseID
	for suffix := 2; ; suffix++ {
		if _, exists := m.servers[id]; !exists {
			break
		}
		id = fmt.Sprintf("%s-%d", baseID, suffix)
	}
	dir := filepath.Join(m.paths.ServersDir, id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		m.mu.Unlock()
		return View{}, fmt.Errorf("create server directory: %w", err)
	}

	cfg := Config{
		ID:           id,
		Name:         req.Name,
		Type:         req.Type,
		MCVersion:    req.MCVersion,
		BuildLabel:   fmt.Sprintf("%s %s", strings.ToUpper(string(req.Type[:1]))+string(req.Type[1:]), req.MCVersion),
		MemoryMB:     req.MemoryMB,
		Port:         req.Port,
		JavaMajor:    catalog.InferJavaMajor(req.MCVersion),
		EULAAccepted: req.EULAAccepted,
		CreatedAt:    time.Now(),
	}
	ms := &managedServer{
		cfg:        cfg,
		dir:        dir,
		status:     StatusInstalling,
		setupPhase: "Preparing server setup…",
		console:    NewConsoleBuffer(2000),
	}
	m.servers[id] = ms
	if err := m.saveStateLocked(); err != nil {
		delete(m.servers, id)
		m.mu.Unlock()
		return View{}, err
	}
	ips := LocalIPv4Addresses()
	view := m.buildViewLocked(ms, ips)
	m.mu.Unlock()

	onlineMode := true
	if req.OnlineMode != nil {
		onlineMode = *req.OnlineMode
	}
	ms.console.Append("SYSTEM", fmt.Sprintf("Creating server '%s' (%s %s)…", req.Name, req.Type, req.MCVersion))
	go m.installServerAsync(ms, req.MOTD, onlineMode, req.LocalWorldPath)
	return view, nil
}

func (m *Manager) installServerAsync(ms *managedServer, motd string, onlineMode bool, localWorldPath string) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()

	setPhase := func(phase string, got, total int64) {
		m.mu.Lock()
		ms.setupPhase = phase
		ms.setupBytes = got
		ms.setupTotal = total
		m.mu.Unlock()
	}

	fail := func(err error) {
		m.mu.Lock()
		ms.status = StatusError
		ms.setupPhase = ""
		ms.setupBytes = 0
		ms.setupTotal = 0
		ms.errorMessage = err.Error()
		srvName := ms.cfg.Name
		srvID := ms.cfg.ID
		m.mu.Unlock()
		ms.console.Append("ERROR", "Setup failed: "+err.Error())
		m.emitEvent("error", "Server Setup Failed", fmt.Sprintf("%s: %s", srvName, err.Error()), srvID)
	}

	// 1. Resolve official server download metadata & required Java major version.
	setPhase("Fetching official server metadata…", 0, 0)
	artifact, err := m.catalog.Resolve(ctx, ms.cfg.Type, ms.cfg.MCVersion)
	if err != nil {
		fail(err)
		return
	}
	ms.console.Append("SYSTEM", fmt.Sprintf("Resolved %s (requires Java %d)", artifact.BuildLabel, artifact.JavaMajor))

	// 2. Ensure matching Java runtime is installed (auto-downloads Adoptium Temurin if needed).
	rt, err := m.javaMgr.Ensure(ctx, artifact.JavaMajor, func(phase string, got, total int64) {
		setPhase(phase, got, total)
	})
	if err != nil {
		fail(err)
		return
	}
	ms.console.Append("SYSTEM", fmt.Sprintf("Java %d ready (%s): %s", rt.Major, rt.Source, rt.Path))

	// 3. Download server JAR with checksum verification (when provided).
	jarPath := filepath.Join(ms.dir, "server.jar")
	setPhase(fmt.Sprintf("Downloading %s…", artifact.BuildLabel), 0, -1)
	err = download.File(ctx, download.Options{
		URL:            artifact.URL,
		DestPath:       jarPath,
		ExpectedSHA1:   artifact.ExpectedSHA1,
		ExpectedSHA256: artifact.ExpectedSHA256,
		OnProgress: func(downloaded, total int64) {
			setPhase(fmt.Sprintf("Downloading %s…", artifact.BuildLabel), downloaded, total)
		},
	})
	if err != nil {
		fail(fmt.Errorf("download server JAR: %w", err))
		return
	}
	ms.console.Append("SYSTEM", "Server JAR downloaded and verified.")

	// 4. Write initial server.properties & eula.txt.
	if motd == "" {
		motd = ms.cfg.Name
	}
	props := DefaultProperties(motd, ms.cfg.Port)
	if !onlineMode {
		props["online-mode"] = "false"
		props["enforce-secure-profile"] = "false"
	} else {
		props["online-mode"] = "true"
	}
	if err := WriteProperties(ms.dir, props); err != nil {
		fail(fmt.Errorf("write server.properties: %w", err))
		return
	}
	if err := writeEULA(ms.dir, ms.cfg.EULAAccepted); err != nil {
		fail(fmt.Errorf("write eula.txt: %w", err))
		return
	}
	if strings.TrimSpace(localWorldPath) != "" {
		setPhase("Importing selected TLauncher world…", 0, 0)
		if err := copySingleplayerWorld(localWorldPath, ms.dir, ms.cfg.Type, false); err != nil {
			ms.console.Append("WARN", fmt.Sprintf("Could not import local world: %v", err))
		} else {
			ms.console.Append("SYSTEM", fmt.Sprintf("Imported existing world '%s' into server!", filepath.Base(localWorldPath)))
		}
	}

	m.mu.Lock()
	ms.cfg.BuildLabel = artifact.BuildLabel
	ms.cfg.JavaMajor = artifact.JavaMajor
	ms.cfg.JavaPath = rt.Path
	ms.status = StatusStopped
	ms.setupPhase = ""
	ms.setupBytes = 0
	ms.setupTotal = 0
	ms.authErrorHint = ""
	ms.errorMessage = ""
	_ = m.saveStateLocked()
	m.mu.Unlock()

	if ms.cfg.EULAAccepted {
		ms.console.Append("SYSTEM", "Server is ready! Click Start to launch.")
		m.emitEvent("success", "Server Ready", fmt.Sprintf("%s (%s) is downloaded and ready to start!", ms.cfg.Name, ms.cfg.BuildLabel), ms.cfg.ID)
	} else {
		ms.console.Append("WARN", "Server is ready, but the Minecraft EULA has not been accepted yet.")
		m.emitEvent("warn", "Action Needed: Accept EULA", fmt.Sprintf("%s is ready, accept the Minecraft EULA to start it.", ms.cfg.Name), ms.cfg.ID)
	}
}

func writeEULA(dir string, accepted bool) error {
	val := "false"
	if accepted {
		val = "true"
	}
	content := fmt.Sprintf("# By changing the setting below to TRUE you are indicating your agreement to Mojang's EULA (https://aka.ms/MinecraftEULA).\n# Updated by MineHost on %s\neula=%s\n",
		time.Now().Format(time.RFC3339), val)
	return os.WriteFile(filepath.Join(dir, "eula.txt"), []byte(content), 0o644)
}

// AcceptEULA writes eula=true for the server and persists metadata.
func (m *Manager) AcceptEULA(id string) error {
	m.mu.Lock()
	ms, ok := m.servers[id]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("server %q not found", id)
	}
	dir := ms.dir
	m.mu.Unlock()

	if err := writeEULA(dir, true); err != nil {
		return err
	}

	m.mu.Lock()
	ms.cfg.EULAAccepted = true
	_ = m.saveStateLocked()
	m.mu.Unlock()

	ms.console.Append("SYSTEM", "Minecraft EULA accepted (eula=true).")
	return nil
}

// UpdateConfig updates non-destructive runtime parameters (name, memory, port, extra JVM args, daily auto-restart).
func (m *Manager) UpdateConfig(id string, name string, memoryMB, port int, extraJVMArgs string, autoRestartTime string) (View, error) {
	m.mu.Lock()
	ms, ok := m.servers[id]
	if !ok {
		m.mu.Unlock()
		return View{}, fmt.Errorf("server %q not found", id)
	}
	ms.cfg.AutoRestartTime = strings.TrimSpace(autoRestartTime)
	if name = strings.TrimSpace(name); name != "" {
		ms.cfg.Name = name
	}
	if memoryMB >= 512 && memoryMB <= 65536 {
		ms.cfg.MemoryMB = memoryMB
	}
	if port >= 1024 && port <= 65535 {
		ms.cfg.Port = port
	}
	ms.cfg.ExtraJVMArgs = strings.TrimSpace(extraJVMArgs)
	if err := m.saveStateLocked(); err != nil {
		m.mu.Unlock()
		return View{}, err
	}
	dir := ms.dir
	portVal := ms.cfg.Port
	ips := LocalIPv4Addresses()
	view := m.buildViewLocked(ms, ips)
	m.mu.Unlock()

	_ = WriteProperties(dir, map[string]string{"server-port": strconv.Itoa(portVal)})
	return view, nil
}

// Start launches the Minecraft server process.
func (m *Manager) Start(id string) error {
	m.mu.Lock()
	ms, ok := m.servers[id]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("server %q not found", id)
	}
	if ms.status == StatusInstalling {
		m.mu.Unlock()
		return fmt.Errorf("server is still installing")
	}
	if ms.status == StatusRunning || ms.status == StatusStarting || ms.status == StatusStopping {
		m.mu.Unlock()
		return fmt.Errorf("server is already %s", ms.status)
	}
	jarPath := filepath.Join(ms.dir, "server.jar")
	if _, err := os.Stat(jarPath); err != nil {
		m.mu.Unlock()
		return fmt.Errorf("server.jar not found in %s", ms.dir)
	}
	if !ms.cfg.EULAAccepted {
		m.mu.Unlock()
		return fmt.Errorf("please accept the Minecraft EULA before starting this server")
	}
	if !IsPortAvailable(ms.cfg.Port) {
		m.mu.Unlock()
		return fmt.Errorf("port %d is already in use by another program or server", ms.cfg.Port)
	}

	javaMajor := ms.cfg.JavaMajor
	if javaMajor <= 0 {
		javaMajor = catalog.InferJavaMajor(ms.cfg.MCVersion)
	}
	savedJavaPath := ms.cfg.JavaPath
	ms.status = StatusStarting
	ms.errorMessage = ""
	ms.setupPhase = "Checking Java runtime…"
	m.mu.Unlock()

	// Resolve Java outside lock so auto-download doesn't block UI requests.
	javaBin := savedJavaPath
	if javaBin != "" {
		if _, err := os.Stat(javaBin); err != nil {
			javaBin = ""
		}
	}
	if javaBin == "" {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		rt, err := m.javaMgr.Ensure(ctx, javaMajor, func(phase string, got, total int64) {
			m.mu.Lock()
			ms.setupPhase = phase
			ms.setupBytes = got
			ms.setupTotal = total
			m.mu.Unlock()
		})
		cancel()
		if err != nil {
			m.mu.Lock()
			ms.status = StatusError
			ms.setupPhase = ""
			ms.errorMessage = err.Error()
			m.mu.Unlock()
			ms.console.Append("ERROR", "Java setup failed: "+err.Error())
			return err
		}
		javaBin = rt.Path
		m.mu.Lock()
		ms.cfg.JavaPath = javaBin
		ms.cfg.JavaMajor = rt.Major
		_ = m.saveStateLocked()
		m.mu.Unlock()
	}

	// Ensure eula=true is synced on disk.
	_ = writeEULA(ms.dir, true)

	m.mu.Lock()
	ms.setupPhase = ""
	ms.setupBytes = 0
	ms.setupTotal = 0
	ms.authErrorHint = ""

	args := []string{
		fmt.Sprintf("-Xms%dM", min(ms.cfg.MemoryMB, max(512, ms.cfg.MemoryMB/2))),
		fmt.Sprintf("-Xmx%dM", ms.cfg.MemoryMB),
	}
	if ms.cfg.ExtraJVMArgs != "" {
		args = append(args, strings.Fields(ms.cfg.ExtraJVMArgs)...)
	}
	args = append(args, "-jar", "server.jar", "nogui")

	cmd := exec.Command(javaBin, args...)
	cmd.Dir = ms.dir
	configureCommand(cmd)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		ms.status = StatusError
		ms.errorMessage = err.Error()
		m.mu.Unlock()
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		ms.status = StatusError
		ms.errorMessage = err.Error()
		m.mu.Unlock()
		return err
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		ms.status = StatusError
		ms.errorMessage = err.Error()
		m.mu.Unlock()
		return err
	}

	if err := cmd.Start(); err != nil {
		ms.status = StatusError
		ms.errorMessage = err.Error()
		m.mu.Unlock()
		ms.console.Append("ERROR", "Failed to start Java process: "+err.Error())
		return err
	}

	now := time.Now()
	doneCh := make(chan struct{})
	ms.cmd = cmd
	ms.stdin = stdin
	ms.startedAt = &now
	ms.doneCh = doneCh
	ms.cfg.LastStarted = &now
	_ = m.saveStateLocked()
	m.mu.Unlock()

	ms.console.Append("SYSTEM", fmt.Sprintf("Launching %s with %s (-Xmx%dM)…", ms.cfg.BuildLabel, filepath.Base(javaBin), ms.cfg.MemoryMB))

	var wg sync.WaitGroup
	wg.Add(2)
	readStream := func(r io.Reader) {
		defer wg.Done()
		scanner := bufio.NewScanner(r)
		scanner.Buffer(make([]byte, 64*1024), 1024*1024)
		for scanner.Scan() {
			line := scanner.Text()
			level := DetectLogLevel(line)
			ms.console.Append(level, line)
			m.mu.Lock()
			ms.trackPlayerAndTPS(line)
			authAlert := false
			lowerLine := strings.ToLower(line)
			if strings.Contains(lowerLine, "failed to verify username") ||
				strings.Contains(lowerLine, "unverified username") ||
				strings.Contains(lowerLine, "invalid signature for profile public key") ||
				strings.Contains(lowerLine, "missing profile public key") {
				if ms.authErrorHint == "" {
					authAlert = true
				}
				ms.authErrorHint = "Connection failed: Unable to verify username! If joining from TLauncher or an offline launcher, click \"Switch to Offline Mode & Restart\" below."
			}
			srvName := ms.cfg.Name
			srvID := ms.cfg.ID
			m.mu.Unlock()
			if authAlert {
				m.emitEvent("warn", "Unable to Verify Player", fmt.Sprintf("%s rejected a login (online-mode=true). Open MineHost to switch to Offline Mode if using TLauncher.", srvName), srvID)
			}
			if strings.Contains(line, "Saved the game") || strings.Contains(line, "Saved the world") {
				now := time.Now().UTC()
				m.mu.Lock()
				ms.lastSavedAt = &now
				m.mu.Unlock()
			}
			if strings.Contains(line, "Done (") && strings.Contains(line, "! For help, type \"help\"") {
				var notifyName, notifyID string
				var notifyPort int
				m.mu.Lock()
				if ms.status == StatusStarting {
					ms.status = StatusRunning
					notifyName = ms.cfg.Name
					notifyID = ms.cfg.ID
					notifyPort = ms.cfg.Port
				}
				m.mu.Unlock()
				if notifyID != "" {
					m.emitEvent("success", "Server is ONLINE", fmt.Sprintf("%s is ready at localhost:%d", notifyName, notifyPort), notifyID)
					// Start 1-minute automatic world flush + optional daily auto-restart watcher.
					go func(id string, stop <-chan struct{}) {
						t := time.NewTicker(1 * time.Minute)
						defer t.Stop()
						lastRestartDate := ""
						warned5 := ""
						warned1 := ""
						for {
							select {
							case <-stop:
								return
							case <-t.C:
								_ = m.SendCommand(id, "save-all")
								m.mu.Lock()
								srv := m.servers[id]
								target := ""
								if srv != nil {
									target = strings.TrimSpace(srv.cfg.AutoRestartTime)
								}
								m.mu.Unlock()
								if target == "" {
									continue
								}
								now := time.Now()
								today := now.Format("2006-01-02")
								parsed, pErr := time.Parse("15:04", target)
								if pErr != nil {
									continue
								}
								scheduled := time.Date(now.Year(), now.Month(), now.Day(), parsed.Hour(), parsed.Minute(), 0, 0, now.Location())
								diff := scheduled.Sub(now)
								if diff > 4*time.Minute && diff <= 5*time.Minute+30*time.Second && warned5 != today {
									warned5 = today
									_ = m.SendCommand(id, "say [MineHost] Scheduled daily restart in 5 minutes!")
								} else if diff > 30*time.Second && diff <= 90*time.Second && warned1 != today {
									warned1 = today
									_ = m.SendCommand(id, "say [MineHost] Scheduled daily restart in 1 minute! Saving world...")
								} else if diff <= 30*time.Second && diff >= -60*time.Second && lastRestartDate != today {
									lastRestartDate = today
									_ = m.SendCommand(id, "say [MineHost] Restarting server now — back online in a moment!")
									go func() { _ = m.Restart(id) }()
									return
								}
							}
						}
					}(notifyID, doneCh)
				}
			}
		}
	}
	go readStream(stdout)
	go readStream(stderr)

	go func() {
		wg.Wait()
		err := cmd.Wait()
		var evLevel, evTitle, evMsg, evID string
		m.mu.Lock()
		prevStatus := ms.status
		ms.cmd = nil
		ms.stdin = nil
		ms.startedAt = nil
		ms.onlinePlayers = nil
		ms.lastTPS = ""
		ms.lastCPU = nil
		ms.lastCPUPct = 0
		evID = ms.cfg.ID
		if err != nil && prevStatus != StatusStopping {
			ms.status = StatusError
			ms.errorMessage = fmt.Sprintf("server exited with error: %v", err)
			ms.crashHint = diagnoseCrash(ms.console.Snapshot())
			ms.console.Append("ERROR", ms.errorMessage)
			if ms.crashHint != "" {
				ms.console.Append("WARN", "Diagnosis: "+ms.crashHint)
			}
			evLevel = "error"
			evTitle = "Server Crashed"
			evMsg = fmt.Sprintf("%s stopped unexpectedly: %v", ms.cfg.Name, err)
			if ms.crashHint != "" {
				evMsg += " — " + ms.crashHint
			}
		} else {
			ms.status = StatusStopped
			ms.crashHint = ""
			ms.console.Append("SYSTEM", "Server stopped.")
			evLevel = "info"
			evTitle = "Server Stopped"
			evMsg = fmt.Sprintf("%s has shut down cleanly.", ms.cfg.Name)
		}
		close(doneCh)
		m.mu.Unlock()
		m.emitEvent(evLevel, evTitle, evMsg, evID)
	}()

	return nil
}

// diagnoseCrash scans recent console output for common Minecraft server errors and returns
// a plain-English explanation + fix hint.
func diagnoseCrash(entries []LogEntry) string {
	start := len(entries) - 80
	if start < 0 {
		start = 0
	}
	var b strings.Builder
	for _, e := range entries[start:] {
		b.WriteString(strings.ToLower(e.Line))
		b.WriteByte('\n')
	}
	recent := b.String()
	switch {
	case strings.Contains(recent, "failed to bind to port") || strings.Contains(recent, "bindexception"):
		return "Port is already in use by another server or app. Change Server Port in Settings or stop the other server."
	case strings.Contains(recent, "unsupportedclassversionerror") || strings.Contains(recent, "has been compiled by a more recent version of the java runtime"):
		return "Wrong Java version for this Minecraft version. Open Java Runtimes and install the required Temurin JRE."
	case strings.Contains(recent, "outofmemoryerror") || strings.Contains(recent, "could not reserve enough space"):
		return "Out of RAM (memory). Increase or adjust Memory Allocation in Settings."
	case strings.Contains(recent, "agree to the eula"):
		return "Minecraft EULA is not accepted yet. Click Accept EULA above to start."
	case strings.Contains(recent, "session.lock") || strings.Contains(recent, "already locked"):
		return "Another Minecraft process is holding this world's session.lock. Close duplicate Java processes and try again."
	case strings.Contains(recent, "corrupt") || strings.Contains(recent, "invalid level.dat"):
		return "World file looks corrupted. Go to Settings → Snapshots and restore your latest clean snapshot."
	default:
		return ""
	}
}

// SendCommand writes a console command to a running server's stdin.
func (m *Manager) SendCommand(id, command string) error {
	command = strings.TrimSpace(command)
	if command == "" {
		return nil
	}
	m.mu.Lock()
	ms, ok := m.servers[id]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("server %q not found", id)
	}
	if ms.stdin == nil || (ms.status != StatusRunning && ms.status != StatusStarting) {
		m.mu.Unlock()
		return fmt.Errorf("server is not running")
	}
	stdin := ms.stdin
	m.mu.Unlock()

	if _, err := io.WriteString(stdin, command+"\n"); err != nil {
		return fmt.Errorf("write command: %w", err)
	}
	ms.console.Append("CMD", "> "+command)
	return nil
}

// Dir returns the filesystem path of a server folder, or empty string if missing.
func (m *Manager) Dir(id string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	ms, ok := m.servers[id]
	if !ok {
		return ""
	}
	return ms.dir
}

// Meta returns name, software type, and MC version for a server.
func (m *Manager) Meta(id string) (name, srvType, mcVersion string, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ms, exists := m.servers[id]
	if !exists {
		return "", "", "", false
	}
	return ms.cfg.Name, string(ms.cfg.Type), ms.cfg.MCVersion, true
}

// OnlineCount returns how many players are currently connected.
func (m *Manager) OnlineCount(id string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	ms, ok := m.servers[id]
	if !ok {
		return 0
	}
	return len(ms.onlinePlayers)
}

// StopAndWait gracefully stops a running server and blocks until the process exits cleanly.
func (m *Manager) StopAndWait(id string, timeout time.Duration) error {
	m.mu.Lock()
	ms, ok := m.servers[id]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("server %q not found", id)
	}
	doneCh := ms.doneCh
	running := ms.status == StatusRunning || ms.status == StatusStarting || ms.status == StatusStopping
	m.mu.Unlock()
	if !running || doneCh == nil {
		return nil
	}
	if err := m.Stop(id); err != nil {
		return err
	}
	select {
	case <-doneCh:
		return nil
	case <-time.After(timeout):
		_ = m.Kill(id)
		select {
		case <-doneCh:
			return nil
		case <-time.After(5 * time.Second):
			return fmt.Errorf("timed out waiting for server to stop")
		}
	}
}

// Stop sends "stop" gracefully and waits up to 25s before force-terminating.
func (m *Manager) Stop(id string) error {
	m.mu.Lock()
	ms, ok := m.servers[id]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("server %q not found", id)
	}
	if ms.cmd == nil || ms.doneCh == nil {
		ms.status = StatusStopped
		m.mu.Unlock()
		return nil
	}
	if ms.status == StatusStopping {
		m.mu.Unlock()
		return nil
	}
	ms.status = StatusStopping
	stdin := ms.stdin
	cmd := ms.cmd
	doneCh := ms.doneCh
	m.mu.Unlock()

	ms.console.Append("SYSTEM", "Sending graceful 'stop' command…")
	if stdin != nil {
		_, _ = io.WriteString(stdin, "stop\n")
	}

	go func() {
		select {
		case <-doneCh:
			return
		case <-time.After(25 * time.Second):
			ms.console.Append("WARN", "Server did not stop after 25s; forcing termination.")
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
		}
	}()
	return nil
}

// Kill forcefully terminates a running server process.
func (m *Manager) Kill(id string) error {
	m.mu.Lock()
	ms, ok := m.servers[id]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("server %q not found", id)
	}
	if ms.cmd == nil || ms.cmd.Process == nil {
		ms.status = StatusStopped
		m.mu.Unlock()
		return nil
	}
	ms.status = StatusStopping
	proc := ms.cmd.Process
	m.mu.Unlock()

	ms.console.Append("WARN", "Force killing server process…")
	return proc.Kill()
}

// Restart stops the server, waits for exit, and starts it again.
func (m *Manager) Restart(id string) error {
	m.mu.Lock()
	ms, ok := m.servers[id]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("server %q not found", id)
	}
	doneCh := ms.doneCh
	m.mu.Unlock()

	if doneCh != nil {
		if err := m.Stop(id); err != nil {
			return err
		}
		go func() {
			select {
			case <-doneCh:
			case <-time.After(30 * time.Second):
			}
			_ = m.Start(id)
		}()
		return nil
	}
	return m.Start(id)
}

// IsRunning returns true if the server is currently starting, running, or stopping.
func (m *Manager) IsRunning(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	ms, ok := m.servers[id]
	if !ok {
		return false
	}
	return ms.status == StatusRunning || ms.status == StatusStarting || ms.status == StatusStopping
}

// Name returns the display name of a server, or empty string if not found.
func (m *Manager) Name(id string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	ms, ok := m.servers[id]
	if !ok {
		return ""
	}
	return ms.cfg.Name
}

// Delete removes a server and ALL of its generated files (worlds, plugins, mods, logs, JAR, configs).
// When force is true, a running server is stopped first before deleting its folder.
func (m *Manager) Delete(id string, force bool) (int64, error) {
	m.mu.Lock()
	ms, ok := m.servers[id]
	if !ok {
		m.mu.Unlock()
		return 0, fmt.Errorf("server %q not found", id)
	}
	if ms.status == StatusInstalling {
		m.mu.Unlock()
		return 0, fmt.Errorf("cannot delete while installation is in progress")
	}
	running := ms.status == StatusRunning || ms.status == StatusStarting || ms.status == StatusStopping
	doneCh := ms.doneCh
	dir := ms.dir
	m.mu.Unlock()

	if running {
		if !force {
			return 0, fmt.Errorf("please stop the server before deleting it")
		}
		_ = m.Stop(id)
		if doneCh != nil {
			select {
			case <-doneCh:
			case <-time.After(15 * time.Second):
				_ = m.Kill(id)
				select {
				case <-doneCh:
				case <-time.After(5 * time.Second):
				}
			}
		}
	}

	// Safety guard: ensure we only ever delete a directory strictly inside ServersDir.
	cleanBase := filepath.Clean(m.paths.ServersDir)
	cleanTarget := filepath.Clean(dir)
	if cleanTarget == cleanBase || !strings.HasPrefix(cleanTarget, cleanBase+string(os.PathSeparator)) {
		return 0, fmt.Errorf("refusing to delete unsafe path: %s", cleanTarget)
	}

	freed := CalcDirSize(cleanTarget)

	m.mu.Lock()
	delete(m.servers, id)
	_ = m.saveStateLocked()
	m.mu.Unlock()

	if err := os.RemoveAll(cleanTarget); err != nil {
		return 0, fmt.Errorf("delete server files: %w", err)
	}
	return freed, nil
}

// Console returns the live ConsoleBuffer for a server.
func (m *Manager) Console(id string) (*ConsoleBuffer, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ms, ok := m.servers[id]
	if !ok {
		return nil, fmt.Errorf("server %q not found", id)
	}
	return ms.console, nil
}

// ReadProperties reads server.properties for the specified server.
func (m *Manager) ReadProperties(id string) (map[string]string, error) {
	m.mu.Lock()
	ms, ok := m.servers[id]
	if !ok {
		m.mu.Unlock()
		return nil, fmt.Errorf("server %q not found", id)
	}
	dir := ms.dir
	m.mu.Unlock()
	return ReadProperties(dir)
}

// WriteProperties updates server.properties and keeps server-port synced in metadata.
func (m *Manager) WriteProperties(id string, updates map[string]string) error {
	m.mu.Lock()
	ms, ok := m.servers[id]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("server %q not found", id)
	}
	dir := ms.dir
	m.mu.Unlock()

	if err := WriteProperties(dir, updates); err != nil {
		return err
	}
	if portStr, ok := updates["server-port"]; ok {
		if port, err := strconv.Atoi(strings.TrimSpace(portStr)); err == nil && port >= 1024 && port <= 65535 {
			m.mu.Lock()
			ms.cfg.Port = port
			_ = m.saveStateLocked()
			m.mu.Unlock()
		}
	}
	return nil
}

// ShutdownAll gracefully stops all running servers before MineHost exits.
func (m *Manager) ShutdownAll(timeout time.Duration) {
	m.mu.Lock()
	var ids []string
	var chans []chan struct{}
	for id, ms := range m.servers {
		if ms.cmd != nil && ms.doneCh != nil {
			ids = append(ids, id)
			chans = append(chans, ms.doneCh)
		}
	}
	m.mu.Unlock()

	for _, id := range ids {
		_ = m.Stop(id)
	}
	deadline := time.After(timeout)
	for i, ch := range chans {
		select {
		case <-ch:
		case <-deadline:
			// Force-kill any servers still stuck past timeout so exit/update releases ports cleanly.
			for _, id := range ids[i:] {
				_ = m.Kill(id)
			}
			return
		}
	}
}
