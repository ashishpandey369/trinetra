package server

import (
	"bytes"
	"crypto/md5"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

var validUsernameRe = regexp.MustCompile(`^[A-Za-z0-9_]{3,16}$`)

// PlayerEntry matches Minecraft's whitelist.json / ops.json / banned-players.json format.
type PlayerEntry struct {
	UUID   string `json:"uuid"`
	Name   string `json:"name"`
	Level  int    `json:"level,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// VerificationInfo summarizes server access & verification settings plus player lists.
type VerificationInfo struct {
	OnlineMode           bool          `json:"onlineMode"`
	WhitelistEnabled     bool          `json:"whitelistEnabled"`
	EnforceSecureProfile bool          `json:"enforceSecureProfile"`
	Whitelist            []PlayerEntry `json:"whitelist"`
	Ops                  []PlayerEntry `json:"ops"`
	Banned               []PlayerEntry `json:"banned"`
	Message              string        `json:"message,omitempty"`
	Pending              bool          `json:"pending,omitempty"`
}

// OfflineUUID generates the standard Minecraft Java Edition UUIDv3 for "OfflinePlayer:<name>".
func OfflineUUID(username string) string {
	sum := md5.Sum([]byte("OfflinePlayer:" + username))
	sum[6] = (sum[6] & 0x0f) | 0x30 // version 3
	sum[8] = (sum[8] & 0x3f) | 0x80 // RFC 4122 variant
	return fmt.Sprintf("%x-%x-%x-%x-%x", sum[0:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16])
}

// ValidateUsername checks standard Minecraft Java Edition username rules.
func ValidateUsername(username string) (string, error) {
	u := strings.TrimSpace(username)
	if !validUsernameRe.MatchString(u) {
		return "", fmt.Errorf("username must be 3–16 characters using letters, numbers, or underscores")
	}
	return u, nil
}

// ReadVerification returns verification flags and player lists for a server.
func (m *Manager) ReadVerification(id string) (VerificationInfo, error) {
	m.mu.Lock()
	ms, ok := m.servers[id]
	if !ok {
		m.mu.Unlock()
		return VerificationInfo{}, fmt.Errorf("server %q not found", id)
	}
	dir := ms.dir
	m.mu.Unlock()

	return readVerificationDir(dir), nil
}

func readVerificationDir(dir string) VerificationInfo {
	props, _ := ReadProperties(dir)
	onlineMode := !strings.EqualFold(props["online-mode"], "false")
	whitelistOn := strings.EqualFold(props["white-list"], "true")
	enforceSecure := !strings.EqualFold(props["enforce-secure-profile"], "false")

	return VerificationInfo{
		OnlineMode:           onlineMode,
		WhitelistEnabled:     whitelistOn,
		EnforceSecureProfile: enforceSecure,
		Whitelist:            readPlayerList(filepath.Join(dir, "whitelist.json")),
		Ops:                  readPlayerList(filepath.Join(dir, "ops.json")),
		Banned:               readPlayerList(filepath.Join(dir, "banned-players.json")),
	}
}

// UpdateVerification updates online-mode / white-list / enforce-secure-profile,
// clears any auth error banner when switching offline, and reloads whitelist when running.
func (m *Manager) UpdateVerification(id string, onlineMode, whitelistOn, enforceSecure *bool) error {
	updates := make(map[string]string)
	if onlineMode != nil {
		updates["online-mode"] = boolStr(*onlineMode)
		// Automatically disable enforce-secure-profile for offline/TLauncher mode unless explicitly passed.
		if !*onlineMode && enforceSecure == nil {
			updates["enforce-secure-profile"] = "false"
		}
	}
	if whitelistOn != nil {
		updates["white-list"] = boolStr(*whitelistOn)
	}
	if enforceSecure != nil {
		updates["enforce-secure-profile"] = boolStr(*enforceSecure)
	}
	if len(updates) == 0 {
		return nil
	}
	if err := m.WriteProperties(id, updates); err != nil {
		return err
	}
	if onlineMode != nil {
		m.mu.Lock()
		if ms, ok := m.servers[id]; ok {
			ms.authErrorHint = ""
		}
		m.mu.Unlock()
	}
	if whitelistOn != nil && m.IsRunning(id) {
		if *whitelistOn {
			_ = m.SendCommand(id, "whitelist on")
		} else {
			_ = m.SendCommand(id, "whitelist off")
		}
		_ = m.SendCommand(id, "whitelist reload")
	}
	return nil
}

// SwitchOfflineAndRestart disables online-mode & enforce-secure-profile for TLauncher/offline play
// and restarts the server cleanly if it is running.
func (m *Manager) SwitchOfflineAndRestart(id string) error {
	off := false
	if err := m.UpdateVerification(id, &off, nil, &off); err != nil {
		return err
	}
	if m.IsRunning(id) {
		return m.Restart(id)
	}
	return nil
}

// PlayerAction applies whitelist, op, ban, pardon, or kick actions and returns the updated VerificationInfo.
// While the server is running it uses live console commands and waits briefly for confirmation;
// while stopped it updates Minecraft's JSON files directly.
func (m *Manager) PlayerAction(id, action, username, reason string) (VerificationInfo, error) {
	u, err := ValidateUsername(username)
	if err != nil {
		return VerificationInfo{}, err
	}

	m.mu.Lock()
	ms, ok := m.servers[id]
	if !ok {
		m.mu.Unlock()
		return VerificationInfo{}, fmt.Errorf("server %q not found", id)
	}
	dir := ms.dir
	status := ms.status
	console := ms.console
	m.mu.Unlock()

	if status == StatusStarting {
		return VerificationInfo{}, fmt.Errorf("server is still starting — wait until it shows RUNNING, or stop it to edit player lists")
	}
	if status == StatusStopping {
		return VerificationInfo{}, fmt.Errorf("server is stopping — wait a moment and try again")
	}

	if status == StatusRunning {
		var cmd string
		switch action {
		case "whitelist-add":
			cmd = "whitelist add " + u
		case "whitelist-remove":
			cmd = "whitelist remove " + u
		case "op":
			cmd = "op " + u
		case "deop":
			cmd = "deop " + u
		case "ban":
			cmd = "ban " + u
			if r := cleanOneLine(reason); r != "" {
				cmd += " " + r
			}
		case "pardon":
			cmd = "pardon " + u
		case "kick":
			cmd = "kick " + u
			if r := cleanOneLine(reason); r != "" {
				cmd += " " + r
			}
		default:
			return VerificationInfo{}, fmt.Errorf("unsupported player action %q", action)
		}

		// Subscribe before sending the command so we capture Minecraft's response line.
		_, logCh, unsub := console.Subscribe()
		defer unsub()

		if err := m.SendCommand(id, cmd); err != nil {
			return VerificationInfo{}, err
		}

		if action == "kick" {
			info := readVerificationDir(dir)
			info.Message = fmt.Sprintf("Sent kick command for %s", u)
			return info, nil
		}

		return waitForLivePlayerUpdate(dir, action, u, logCh, 4*time.Second)
	}

	// Offline edits update Minecraft's JSON files directly.
	switch action {
	case "whitelist-add":
		err = upsertPlayerList(filepath.Join(dir, "whitelist.json"), PlayerEntry{UUID: OfflineUUID(u), Name: u})
	case "whitelist-remove":
		err = removePlayerList(filepath.Join(dir, "whitelist.json"), u)
	case "op":
		err = upsertPlayerList(filepath.Join(dir, "ops.json"), PlayerEntry{UUID: OfflineUUID(u), Name: u, Level: 4})
	case "deop":
		err = removePlayerList(filepath.Join(dir, "ops.json"), u)
	case "ban":
		err = upsertPlayerList(filepath.Join(dir, "banned-players.json"), PlayerEntry{UUID: OfflineUUID(u), Name: u, Reason: cleanOneLine(reason)})
	case "pardon":
		err = removePlayerList(filepath.Join(dir, "banned-players.json"), u)
	case "kick":
		return VerificationInfo{}, fmt.Errorf("server is not running, so there is nobody online to kick")
	default:
		return VerificationInfo{}, fmt.Errorf("unsupported player action %q", action)
	}
	if err != nil {
		return VerificationInfo{}, err
	}
	info := readVerificationDir(dir)
	info.Message = formatActionSuccess(action, u, false)
	return info, nil
}

func waitForLivePlayerUpdate(dir, action, username string, logCh <-chan LogEntry, timeout time.Duration) (VerificationInfo, error) {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	poll := time.NewTicker(150 * time.Millisecond)
	defer poll.Stop()

	expectPresent := action == "whitelist-add" || action == "op" || action == "ban"
	targetFile := ""
	switch action {
	case "whitelist-add", "whitelist-remove":
		targetFile = filepath.Join(dir, "whitelist.json")
	case "op", "deop":
		targetFile = filepath.Join(dir, "ops.json")
	case "ban", "pardon":
		targetFile = filepath.Join(dir, "banned-players.json")
	}

	checkFile := func() bool {
		if targetFile == "" {
			return false
		}
		found := hasPlayer(readPlayerList(targetFile), username)
		return found == expectPresent
	}

	for {
		if checkFile() {
			info := readVerificationDir(dir)
			info.Message = formatActionSuccess(action, username, true)
			return info, nil
		}
		select {
		case entry, ok := <-logCh:
			if !ok {
				continue
			}
			if entry.Level == "CMD" {
				continue
			}
			lower := strings.ToLower(entry.Line)
			if isMinecraftPlayerError(lower) {
				info := readVerificationDir(dir)
				hint := ""
				if info.OnlineMode && (strings.Contains(lower, "does not exist") || strings.Contains(lower, "unknown")) {
					hint = " (If using TLauncher/offline accounts, turn Online Mode OFF and restart the server first.)"
				}
				return VerificationInfo{}, fmt.Errorf("Minecraft rejected %q: %s%s", username, strings.TrimSpace(entry.Line), hint)
			}
			if strings.Contains(lower, "already") || strings.Contains(lower, "nothing changed") || strings.Contains(lower, "not whitelisted") || strings.Contains(lower, "not an operator") || strings.Contains(lower, "not banned") {
				info := readVerificationDir(dir)
				info.Message = strings.TrimSpace(entry.Line)
				return info, nil
			}
		case <-poll.C:
			if checkFile() {
				info := readVerificationDir(dir)
				info.Message = formatActionSuccess(action, username, true)
				return info, nil
			}
		case <-deadline.C:
			info := readVerificationDir(dir)
			if checkFile() {
				info.Message = formatActionSuccess(action, username, true)
				return info, nil
			}
			info.Pending = true
			info.Message = fmt.Sprintf("Command sent for %s; waiting for Minecraft to finish updating the list. Check the Console if it does not appear.", username)
			return info, nil
		}
	}
}

func isMinecraftPlayerError(lowerLine string) bool {
	for _, pat := range []string{
		"that player does not exist",
		"player does not exist",
		"no player was found",
		"unknown player",
		"could not add",
		"could not ban",
		"unknown or incomplete command",
		"incorrect argument for command",
		"couldn't fetch profile",
		"failed to fetch profile",
	} {
		if strings.Contains(lowerLine, pat) {
			return true
		}
	}
	return false
}

func formatActionSuccess(action, username string, live bool) string {
	suffix := ""
	if !live {
		suffix = " (saved offline)"
	}
	switch action {
	case "whitelist-add":
		return fmt.Sprintf("Added %s to whitelist%s", username, suffix)
	case "whitelist-remove":
		return fmt.Sprintf("Removed %s from whitelist%s", username, suffix)
	case "op":
		return fmt.Sprintf("Granted OP to %s%s", username, suffix)
	case "deop":
		return fmt.Sprintf("Revoked OP from %s%s", username, suffix)
	case "ban":
		return fmt.Sprintf("Banned %s%s", username, suffix)
	case "pardon":
		return fmt.Sprintf("Unbanned %s%s", username, suffix)
	default:
		return fmt.Sprintf("Updated %s%s", username, suffix)
	}
}

func hasPlayer(list []PlayerEntry, username string) bool {
	for _, p := range list {
		if strings.EqualFold(p.Name, username) {
			return true
		}
	}
	return false
}

func readPlayerList(path string) []PlayerEntry {
	data, err := os.ReadFile(path)
	if err != nil {
		return []PlayerEntry{}
	}
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	var list []PlayerEntry
	if err := json.Unmarshal(data, &list); err != nil {
		return []PlayerEntry{}
	}
	if list == nil {
		return []PlayerEntry{}
	}
	sort.Slice(list, func(i, j int) bool {
		return strings.ToLower(list[i].Name) < strings.ToLower(list[j].Name)
	})
	return list
}

func upsertPlayerList(path string, entry PlayerEntry) error {
	list := readPlayerList(path)
	for i := range list {
		if strings.EqualFold(list[i].Name, entry.Name) {
			list[i] = entry
			return writePlayerList(path, list)
		}
	}
	list = append(list, entry)
	return writePlayerList(path, list)
}

func removePlayerList(path string, username string) error {
	list := readPlayerList(path)
	out := make([]PlayerEntry, 0, len(list))
	for _, p := range list {
		if !strings.EqualFold(p.Name, username) {
			out = append(out, p)
		}
	}
	return writePlayerList(path, out)
}

func writePlayerList(path string, list []PlayerEntry) error {
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, data, 0o644)
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func cleanOneLine(s string) string {
	return strings.TrimSpace(strings.NewReplacer("\r", " ", "\n", " ").Replace(s))
}

// CalcDirSize returns the total size in bytes of all files under root.
func CalcDirSize(root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(_ string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, iErr := d.Info(); iErr == nil {
			total += info.Size()
		}
		return nil
	})
	return total
}
