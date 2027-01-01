package server

import (
	"crypto/md5"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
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
	}, nil
}

// UpdateVerification updates online-mode / white-list / enforce-secure-profile and reloads whitelist when running.
func (m *Manager) UpdateVerification(id string, onlineMode, whitelistOn, enforceSecure *bool) error {
	updates := make(map[string]string)
	if onlineMode != nil {
		updates["online-mode"] = boolStr(*onlineMode)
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
	if whitelistOn != nil {
		if *whitelistOn {
			_ = m.SendCommand(id, "whitelist on")
		} else {
			_ = m.SendCommand(id, "whitelist off")
		}
		_ = m.SendCommand(id, "whitelist reload")
	}
	return nil
}

// PlayerAction applies whitelist, op, ban, pardon, or kick actions.
// While the server is running it uses live console commands; while stopped it updates JSON files directly.
func (m *Manager) PlayerAction(id, action, username, reason string) error {
	u, err := ValidateUsername(username)
	if err != nil {
		return err
	}

	m.mu.Lock()
	ms, ok := m.servers[id]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("server %q not found", id)
	}
	dir := ms.dir
	running := ms.status == StatusRunning || ms.status == StatusStarting
	m.mu.Unlock()

	if running {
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
			return fmt.Errorf("unsupported player action %q", action)
		}
		return m.SendCommand(id, cmd)
	}

	// Offline edits update Minecraft's JSON files directly.
	switch action {
	case "whitelist-add":
		return upsertPlayerList(filepath.Join(dir, "whitelist.json"), PlayerEntry{UUID: OfflineUUID(u), Name: u})
	case "whitelist-remove":
		return removePlayerList(filepath.Join(dir, "whitelist.json"), u)
	case "op":
		return upsertPlayerList(filepath.Join(dir, "ops.json"), PlayerEntry{UUID: OfflineUUID(u), Name: u, Level: 4})
	case "deop":
		return removePlayerList(filepath.Join(dir, "ops.json"), u)
	case "ban":
		return upsertPlayerList(filepath.Join(dir, "banned-players.json"), PlayerEntry{UUID: OfflineUUID(u), Name: u, Reason: cleanOneLine(reason)})
	case "pardon":
		return removePlayerList(filepath.Join(dir, "banned-players.json"), u)
	case "kick":
		return fmt.Errorf("server is not running, so there is nobody online to kick")
	default:
		return fmt.Errorf("unsupported player action %q", action)
	}
}

func readPlayerList(path string) []PlayerEntry {
	data, err := os.ReadFile(path)
	if err != nil {
		return []PlayerEntry{}
	}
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
	return os.WriteFile(path, data, 0o644)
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
