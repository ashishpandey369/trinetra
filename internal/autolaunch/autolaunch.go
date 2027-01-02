package autolaunch

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"minehost/internal/apps"
	"minehost/internal/notify"
)

// Mode defines how an auto-launch rule triggers.
type Mode string

const (
	ModeApp     Mode = "app"
	ModeAddress Mode = "address"
)

// Rule configures automatic Minecraft server startup when an app opens or an address is joined.
type Rule struct {
	ID            string     `json:"id"`
	ServerID      string     `json:"serverId"`
	ServerName    string     `json:"serverName,omitempty"`
	Mode          Mode       `json:"mode"`
	Enabled       bool       `json:"enabled"`
	AppName       string     `json:"appName,omitempty"`
	ProcessName   string     `json:"processName,omitempty"`
	ExecPath      string     `json:"execPath,omitempty"`
	Address       string     `json:"address,omitempty"`
	BindAddr      string     `json:"bindAddr,omitempty"`
	WakeOnPing    bool       `json:"wakeOnPing,omitempty"`
	Notify        bool       `json:"notify"`
	CreatedAt     time.Time  `json:"createdAt"`
	LastTriggered *time.Time `json:"lastTriggered,omitempty"`
	LastError     string     `json:"lastError,omitempty"`
}

// RuleView enriches a Rule with live runtime state for the UI.
type RuleView struct {
	Rule
	ActiveState string `json:"activeState"` // watching, listening, app-running, paused, server-running, error
}

// ServerHooks connects the auto-launch engine to the server manager without import cycles.
type ServerHooks struct {
	IsRunning   func(serverID string) bool
	ServerName  func(serverID string) string
	Start       func(serverID string, reason string) error
	BeforeStart func(serverID string, reason string) error
	OnAppClosed func(serverID string, appName string)
}

// Manager persists and runs Auto Launch watchers for both installed apps and Minecraft addresses.
type Manager struct {
	stateFile string
	hooks     ServerHooks
	notifier  *notify.Center

	mu            sync.Mutex
	rules         []Rule
	prevAppActive map[string]bool
	pendingClose  map[string]time.Time
	listeners     map[string]*addressListener
	stopCh        chan struct{}
	started       bool
}

// NewManager creates an auto-launch manager backed by stateFile.
func NewManager(stateFile string, hooks ServerHooks, notifier *notify.Center) (*Manager, error) {
	m := &Manager{
		stateFile:     stateFile,
		hooks:         hooks,
		notifier:      notifier,
		prevAppActive: make(map[string]bool),
		pendingClose:  make(map[string]time.Time),
		listeners:     make(map[string]*addressListener),
		stopCh:        make(chan struct{}),
	}
	if err := m.load(); err != nil {
		return nil, err
	}
	return m, nil
}

func (m *Manager) Start() {
	m.mu.Lock()
	if m.started {
		m.mu.Unlock()
		return
	}
	m.started = true
	m.mu.Unlock()

	go m.watchLoop()
}

func (m *Manager) Stop() {
	m.mu.Lock()
	if !m.started {
		m.mu.Unlock()
		return
	}
	m.started = false
	close(m.stopCh)
	for id, l := range m.listeners {
		l.stop()
		delete(m.listeners, id)
	}
	m.mu.Unlock()
}

func (m *Manager) load() error {
	data, err := os.ReadFile(m.stateFile)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read autolaunch config: %w", err)
	}
	var rules []Rule
	if err := json.Unmarshal(data, &rules); err != nil {
		return fmt.Errorf("parse autolaunch config: %w", err)
	}
	m.rules = rules
	return nil
}

func (m *Manager) saveLocked() error {
	if err := os.MkdirAll(filepath.Dir(m.stateFile), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(m.rules, "", "  ")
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
	return os.Rename(tmp, m.stateFile)
}

func newID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// List returns all auto-launch rules with their live state.
func (m *Manager) List() []RuleView {
	runningProcs := apps.RunningProcesses()
	m.mu.Lock()
	defer m.mu.Unlock()

	out := make([]RuleView, 0, len(m.rules))
	for _, r := range m.rules {
		if m.hooks.ServerName != nil {
			if name := m.hooks.ServerName(r.ServerID); name != "" {
				r.ServerName = name
			}
		}
		rv := RuleView{Rule: r}
		srvRunning := m.hooks.IsRunning != nil && m.hooks.IsRunning(r.ServerID)
		switch {
		case !r.Enabled:
			rv.ActiveState = "paused"
		case srvRunning:
			rv.ActiveState = "server-running"
		case r.Mode == ModeAddress:
			if l, ok := m.listeners[r.ID]; ok && l.isListening() {
				rv.ActiveState = "listening"
			} else if r.LastError != "" {
				rv.ActiveState = "error"
			} else {
				rv.ActiveState = "watching"
			}
		case r.Mode == ModeApp:
			if apps.MatchesApp(runningProcs, r.ProcessName, r.AppName) {
				rv.ActiveState = "app-running"
			} else {
				rv.ActiveState = "watching"
			}
		}
		out = append(out, rv)
	}
	return out
}

// Add validates and persists a new auto-launch rule.
func (m *Manager) Add(r Rule) (RuleView, error) {
	r.ServerID = strings.TrimSpace(r.ServerID)
	if r.ServerID == "" {
		return RuleView{}, fmt.Errorf("please select a server to auto-launch")
	}
	if m.hooks.ServerName != nil {
		name := m.hooks.ServerName(r.ServerID)
		if name == "" {
			return RuleView{}, fmt.Errorf("selected server not found")
		}
		r.ServerName = name
	}

	switch r.Mode {
	case ModeApp:
		r.AppName = strings.TrimSpace(r.AppName)
		r.ProcessName = strings.TrimSpace(r.ProcessName)
		r.ExecPath = strings.TrimSpace(r.ExecPath)
		if r.ProcessName == "" {
			r.ProcessName = r.AppName
		}
		if r.AppName == "" {
			r.AppName = r.ProcessName
		}
		if r.ProcessName == "" {
			return RuleView{}, fmt.Errorf("please select or enter an application to watch")
		}
	case ModeAddress:
		bind, display, _, err := NormalizeListenAddress(r.Address, 25565)
		if err != nil {
			return RuleView{}, err
		}
		r.Address = display
		r.BindAddr = bind
	default:
		return RuleView{}, fmt.Errorf("unsupported auto-launch mode %q (choose 'app' or 'address')", r.Mode)
	}

	r.ID = newID()
	r.Enabled = true
	r.CreatedAt = time.Now()

	m.mu.Lock()
	m.rules = append(m.rules, r)
	// Seed current app running state so adding an already-open app waits for its next launch.
	if r.Mode == ModeApp {
		m.prevAppActive[r.ID] = apps.IsAppRunning(r.ProcessName, r.AppName)
	}
	if err := m.saveLocked(); err != nil {
		m.mu.Unlock()
		return RuleView{}, err
	}
	m.mu.Unlock()

	m.reconcileListeners()
	return RuleView{Rule: r, ActiveState: "watching"}, nil
}

// Toggle enables or disables a rule.
func (m *Manager) Toggle(id string, enabled bool) error {
	m.mu.Lock()
	found := false
	for i := range m.rules {
		if m.rules[i].ID == id {
			m.rules[i].Enabled = enabled
			if enabled {
				m.rules[i].LastError = ""
				if m.rules[i].Mode == ModeApp {
					m.prevAppActive[id] = apps.IsAppRunning(m.rules[i].ProcessName, m.rules[i].AppName)
				}
			}
			found = true
			break
		}
	}
	if !found {
		m.mu.Unlock()
		return fmt.Errorf("auto-launch rule not found")
	}
	if err := m.saveLocked(); err != nil {
		m.mu.Unlock()
		return err
	}
	m.mu.Unlock()
	m.reconcileListeners()
	return nil
}

// Delete removes a rule and stops its listener if active.
func (m *Manager) Delete(id string) error {
	m.mu.Lock()
	idx := -1
	for i := range m.rules {
		if m.rules[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		m.mu.Unlock()
		return fmt.Errorf("auto-launch rule not found")
	}
	m.rules = append(m.rules[:idx], m.rules[idx+1:]...)
	delete(m.prevAppActive, id)
	if l, ok := m.listeners[id]; ok {
		l.stop()
		delete(m.listeners, id)
	}
	err := m.saveLocked()
	m.mu.Unlock()
	return err
}

// RemoveByServer cleans up all auto-launch rules associated with a deleted server.
func (m *Manager) RemoveByServer(serverID string) {
	m.mu.Lock()
	kept := m.rules[:0]
	changed := false
	for _, r := range m.rules {
		if r.ServerID == serverID {
			changed = true
			delete(m.prevAppActive, r.ID)
			if l, ok := m.listeners[r.ID]; ok {
				l.stop()
				delete(m.listeners, r.ID)
			}
			continue
		}
		kept = append(kept, r)
	}
	if changed {
		m.rules = kept
		_ = m.saveLocked()
	}
	m.mu.Unlock()
}

// SyncServerPort updates any address auto-launch rules bound to serverID when its port changes
// and restarts affected listeners so wake-on-join stays pointed at the active port.
func (m *Manager) SyncServerPort(serverID string, newPort int) {
	if newPort < 1024 || newPort > 65535 {
		return
	}
	m.mu.Lock()
	changed := false
	for i := range m.rules {
		r := &m.rules[i]
		if r.ServerID != serverID || r.Mode != ModeAddress {
			continue
		}
		host := r.Address
		if idx := strings.LastIndex(host, ":"); idx > 0 && !strings.Contains(host[idx:], "]") {
			host = host[:idx]
		}
		bind, display, _, err := NormalizeListenAddress(fmt.Sprintf("%s:%d", host, newPort), newPort)
		if err != nil {
			continue
		}
		if r.BindAddr != bind || r.Address != display {
			r.BindAddr = bind
			r.Address = display
			r.LastError = ""
			changed = true
			if l, ok := m.listeners[r.ID]; ok {
				l.stop()
				delete(m.listeners, r.ID)
			}
		}
	}
	if changed {
		_ = m.saveLocked()
	}
	m.mu.Unlock()
	if changed {
		m.reconcileListeners()
	}
}

// ReleaseListenersForServer stops any wake-on-join address listener bound for serverID
// so starting the Minecraft server does not collide with the listener on the same port.
func (m *Manager) ReleaseListenersForServer(serverID string) {
	m.mu.Lock()
	for _, r := range m.rules {
		if r.ServerID == serverID {
			if l, ok := m.listeners[r.ID]; ok {
				l.stop()
				delete(m.listeners, r.ID)
			}
		}
	}
	m.mu.Unlock()
}

// LaunchBoth starts the linked app (e.g., TLauncher or WhatsApp) AND its Minecraft server at the same time.
func (m *Manager) LaunchBoth(id string) error {
	m.mu.Lock()
	var target *Rule
	for i := range m.rules {
		if m.rules[i].ID == id {
			cp := m.rules[i]
			target = &cp
			break
		}
	}
	m.mu.Unlock()
	if target == nil {
		return fmt.Errorf("auto-launch rule not found")
	}

	var appErr error
	if target.Mode == ModeApp {
		// Mark app active right away so the watcher doesn't fire a duplicate trigger 1s later.
		m.mu.Lock()
		m.prevAppActive[target.ID] = true
		m.mu.Unlock()
		appErr = apps.LaunchApp(target.ExecPath, target.ProcessName, target.AppName)
	}

	m.triggerRule(*target, fmt.Sprintf("Launched %s + server together", target.AppName))
	if appErr != nil {
		return fmt.Errorf("server starting, but could not open app: %w", appErr)
	}
	return nil
}

func (m *Manager) watchLoop() {
	m.reconcileListeners()
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-m.stopCh:
			return
		case <-ticker.C:
			m.pollAppRules()
			m.reconcileListeners()
		}
	}
}

func (m *Manager) pollAppRules() {
	running := apps.RunningProcesses()
	var triggers []Rule
	var closed []Rule

	now := time.Now()
	m.mu.Lock()
	for _, r := range m.rules {
		if !r.Enabled || r.Mode != ModeApp {
			continue
		}
		active := apps.MatchesApp(running, r.ProcessName, r.AppName)
		wasActive := m.prevAppActive[r.ID]
		if active {
			delete(m.pendingClose, r.ID)
			m.prevAppActive[r.ID] = true
			if !wasActive {
				triggers = append(triggers, r)
			}
		} else if wasActive {
			// Debounce app close by 5s so launcher→game window handoffs never trigger a false stop/push.
			if since, pending := m.pendingClose[r.ID]; !pending {
				m.pendingClose[r.ID] = now
			} else if now.Sub(since) >= 5*time.Second {
				delete(m.pendingClose, r.ID)
				m.prevAppActive[r.ID] = false
				closed = append(closed, r)
			}
		}
	}
	m.mu.Unlock()

	for _, r := range triggers {
		m.triggerRule(r, fmt.Sprintf("Detected app %q launched", r.AppName))
	}
	for _, r := range closed {
		if m.hooks.OnAppClosed != nil {
			go m.hooks.OnAppClosed(r.ServerID, r.AppName)
		}
	}
}

func (m *Manager) reconcileListeners() {
	m.mu.Lock()
	rulesCopy := append([]Rule(nil), m.rules...)
	m.mu.Unlock()

	activeIDs := make(map[string]bool)
	for _, r := range rulesCopy {
		if r.Mode != ModeAddress {
			continue
		}
		activeIDs[r.ID] = true
		srvRunning := m.hooks.IsRunning != nil && m.hooks.IsRunning(r.ServerID)
		shouldListen := r.Enabled && !srvRunning

		m.mu.Lock()
		existing, exists := m.listeners[r.ID]
		if !shouldListen {
			if exists {
				existing.stop()
				delete(m.listeners, r.ID)
			}
			m.mu.Unlock()
			continue
		}
		if exists && existing.isListening() {
			m.mu.Unlock()
			continue
		}
		srvName := r.ServerName
		if m.hooks.ServerName != nil {
			if n := m.hooks.ServerName(r.ServerID); n != "" {
				srvName = n
			}
		}
		ruleCopy := r
		ln := newAddressListener(r.ID, r.ServerID, srvName, r.BindAddr, r.WakeOnPing, func(ruleID, serverID, remoteAddr string, isLogin bool) {
			reason := fmt.Sprintf("Connection from %s to %s", remoteAddr, ruleCopy.Address)
			if isLogin {
				reason = fmt.Sprintf("Player joined %s from %s", ruleCopy.Address, remoteAddr)
			}
			m.triggerRule(ruleCopy, reason)
		})
		m.listeners[r.ID] = ln
		m.mu.Unlock()

		if err := ln.start(); err != nil {
			m.recordRuleError(r.ID, fmt.Sprintf("Cannot listen on %s: %v", r.Address, err))
		} else {
			m.clearRuleError(r.ID)
		}
	}

	m.mu.Lock()
	for id, l := range m.listeners {
		if !activeIDs[id] {
			l.stop()
			delete(m.listeners, id)
		}
	}
	m.mu.Unlock()
}

func (m *Manager) triggerRule(r Rule, reason string) {
	if m.hooks.IsRunning != nil && m.hooks.IsRunning(r.ServerID) {
		return
	}
	now := time.Now()
	m.mu.Lock()
	for i := range m.rules {
		if m.rules[i].ID == r.ID {
			m.rules[i].LastTriggered = &now
			m.rules[i].LastError = ""
			_ = m.saveLocked()
			break
		}
	}
	m.mu.Unlock()

	if r.Notify && m.notifier != nil {
		m.notifier.Emit("info", "Auto-Launch Triggered", fmt.Sprintf("Starting %s (%s)", r.ServerName, reason), r.ServerID)
	}

	if m.hooks.BeforeStart != nil {
		if err := m.hooks.BeforeStart(r.ServerID, reason); err != nil {
			m.recordRuleError(r.ID, err.Error())
			if r.Notify && m.notifier != nil {
				m.notifier.Emit("error", "Auto-Launch Stopped (World Sync)", fmt.Sprintf("Did not start %s to protect your world: %v", r.ServerName, err), r.ServerID)
			}
			return
		}
	}

	// Free any wake-on-join listener holding the server's port BEFORE starting Java.
	m.ReleaseListenersForServer(r.ServerID)

	if m.hooks.Start != nil {
		if err := m.hooks.Start(r.ServerID, reason); err != nil {
			m.recordRuleError(r.ID, err.Error())
			if m.notifier != nil {
				m.notifier.Emit("error", "Auto-Launch Failed", fmt.Sprintf("Could not start %s: %v", r.ServerName, err), r.ServerID)
			}
		}
	}
}

func (m *Manager) recordRuleError(id, msg string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.rules {
		if m.rules[i].ID == id {
			if m.rules[i].LastError != msg {
				m.rules[i].LastError = msg
				_ = m.saveLocked()
			}
			return
		}
	}
}

func (m *Manager) clearRuleError(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.rules {
		if m.rules[i].ID == id && m.rules[i].LastError != "" {
			m.rules[i].LastError = ""
			_ = m.saveLocked()
			return
		}
	}
}

// --- OS Login Autostart helpers ---

func linuxAutostartPath() (string, error) {
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "autostart", "minehost.desktop"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "autostart", "minehost.desktop"), nil
}

// GetLoginAutostart reports whether MineHost is configured to start automatically on OS login.
func GetLoginAutostart() bool {
	switch runtime.GOOS {
	case "windows":
		err := exec.Command("reg", "query", `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`, "/v", "MineHost").Run()
		return err == nil
	case "linux":
		p, err := linuxAutostartPath()
		if err != nil {
			return false
		}
		_, err = os.Stat(p)
		return err == nil
	default:
		return false
	}
}

// SetLoginAutostart enables or disables launching MineHost quietly in the background on OS login.
func SetLoginAutostart(enable bool) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	exe, _ = filepath.Abs(exe)

	switch runtime.GOOS {
	case "windows":
		if enable {
			val := fmt.Sprintf(`"%s" -no-browser`, exe)
			return exec.Command("reg", "add", `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`, "/v", "MineHost", "/t", "REG_SZ", "/d", val, "/f").Run()
		}
		return exec.Command("reg", "delete", `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`, "/v", "MineHost", "/f").Run()
	case "linux":
		p, err := linuxAutostartPath()
		if err != nil {
			return err
		}
		if !enable {
			if err := os.Remove(p); os.IsNotExist(err) {
				return nil
			} else {
				return err
			}
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		content := fmt.Sprintf("[Desktop Entry]\nType=Application\nName=MineHost\nComment=Local Minecraft Server Studio\nExec=\"%s\" -no-browser\nTerminal=false\nX-GNOME-Autostart-enabled=true\n", exe)
		return os.WriteFile(p, []byte(content), 0o644)
	default:
		return fmt.Errorf("login autostart is supported on Windows and Linux")
	}
}
