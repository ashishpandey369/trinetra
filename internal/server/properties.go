package server

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// DefaultProperties returns sensible initial server.properties values for new servers.
func DefaultProperties(motd string, port int) map[string]string {
	if motd == "" {
		motd = "A Minecraft Server hosted with MineHost"
	}
	if port <= 0 {
		port = 25565
	}
	return map[string]string{
		"motd":                motd,
		"server-port":         fmt.Sprintf("%d", port),
		"gamemode":            "survival",
		"difficulty":          "normal",
		"max-players":         "20",
		"online-mode":         "true",
		"pvp":                 "true",
		"white-list":          "false",
		"view-distance":       "10",
		"simulation-distance": "10",
		"spawn-protection":    "16",
		"allow-nether":        "true",
		"hardcore":            "false",
		"enable-command-block": "false",
	}
}

// ReadProperties reads key=value pairs from server.properties.
// Missing file returns an empty map without error.
func ReadProperties(serverDir string) (map[string]string, error) {
	path := filepath.Join(serverDir, "server.properties")
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()

	props := make(map[string]string)
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "!") {
			continue
		}
		sep := strings.IndexAny(line, "=:")
		if sep < 0 {
			continue
		}
		key := strings.TrimSpace(line[:sep])
		val := strings.TrimSpace(line[sep+1:])
		if key != "" {
			props[key] = val
		}
	}
	return props, scanner.Err()
}

// WriteProperties updates server.properties in place while preserving existing comments and ordering.
func WriteProperties(serverDir string, updates map[string]string) error {
	path := filepath.Join(serverDir, "server.properties")
	var lines []string
	seen := make(map[string]bool)

	if data, err := os.ReadFile(path); err == nil {
		rawLines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
		for i, line := range rawLines {
			// Skip trailing empty line added by final newline.
			if i == len(rawLines)-1 && line == "" {
				continue
			}
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "!") {
				lines = append(lines, line)
				continue
			}
			sep := strings.IndexAny(trimmed, "=:")
			if sep < 0 {
				lines = append(lines, line)
				continue
			}
			key := strings.TrimSpace(trimmed[:sep])
			if newVal, ok := updates[key]; ok {
				lines = append(lines, key+"="+sanitizePropValue(newVal))
				seen[key] = true
			} else {
				lines = append(lines, line)
			}
		}
	} else if !os.IsNotExist(err) {
		return err
	} else {
		lines = append(lines, "# Minecraft server properties (managed by MineHost)")
	}

	var extraKeys []string
	for k := range updates {
		if !seen[k] {
			extraKeys = append(extraKeys, k)
		}
	}
	sort.Strings(extraKeys)
	for _, k := range extraKeys {
		cleanKey := sanitizePropKey(k)
		if cleanKey == "" {
			continue
		}
		lines = append(lines, cleanKey+"="+sanitizePropValue(updates[k]))
	}

	content := strings.Join(lines, "\n") + "\n"
	return writeFileAtomic(path, []byte(content), 0o644)
}

// writeFileAtomic writes data to a sibling temp file, fsyncs it, closes it, and renames atomically
// so a power cut or crash never leaves an empty or corrupted config/player JSON file.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, perm)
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
	var renameErr error
	for attempt := 0; attempt < 4; attempt++ {
		if renameErr = os.Rename(tmp, path); renameErr == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if renameErr != nil {
		return renameErr
	}
	// Best-effort parent directory fsync (guarantees rename entry survives hard power loss on Linux).
	if dir, err := os.Open(filepath.Dir(path)); err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	return nil
}

func sanitizePropKey(k string) string {
	k = strings.TrimSpace(k)
	k = strings.NewReplacer("\r", "", "\n", "", "=", "", ":", "").Replace(k)
	return k
}

func sanitizePropValue(v string) string {
	return strings.NewReplacer("\r", "", "\n", "").Replace(v)
}
