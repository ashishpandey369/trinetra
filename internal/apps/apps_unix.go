//go:build !windows

package apps

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

func runningPlatformProcesses() []string {
	if runtime.GOOS == "linux" {
		return runningLinuxProc()
	}
	return runningUnixPS()
}

func runningLinuxProc() []string {
	selfPID := strconv.Itoa(os.Getpid())
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return runningUnixPS()
	}
	seen := make(map[string]bool)
	var out []string
	add := func(s string) {
		s = strings.ToLower(strings.TrimSpace(s))
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, e := range entries {
		if !e.IsDir() || e.Name()[0] < '0' || e.Name()[0] > '9' || e.Name() == selfPID {
			continue
		}
		pidDir := filepath.Join("/proc", e.Name())
		if comm, err := os.ReadFile(filepath.Join(pidDir, "comm")); err == nil {
			c := strings.ToLower(strings.TrimSpace(string(comm)))
			if c != "minehost" {
				add(c)
			}
		}
		if cmdline, err := os.ReadFile(filepath.Join(pidDir, "cmdline")); err == nil && len(cmdline) > 0 {
			joined := strings.ToLower(strings.ReplaceAll(string(cmdline), "\x00", " "))
			// Skip MineHost itself and dedicated Minecraft server child JVMs.
			if strings.Contains(joined, "server.jar") && strings.Contains(joined, "nogui") {
				continue
			}
			if strings.Contains(joined, "minehost") {
				continue
			}
			if strings.Contains(joined, ".jar") || strings.Contains(joined, "whatsapp") || strings.Contains(joined, "tlauncher") || strings.Contains(joined, "minecraft") {
				add(joined)
			}
			parts := strings.Fields(joined)
			if len(parts) > 0 {
				add(filepath.Base(parts[0]))
			}
		}
	}
	return out
}

func runningUnixPS() []string {
	cmd := exec.Command("ps", "-eo", "comm=")
	data, err := cmd.Output()
	if err != nil {
		return nil
	}
	var out []string
	sc := bufio.NewScanner(strings.NewReader(string(data)))
	for sc.Scan() {
		line := strings.ToLower(strings.TrimSpace(sc.Text()))
		if line != "" && line != "minehost" {
			out = append(out, filepath.Base(line))
		}
	}
	return out
}

func launchPlatformApp(execPath string) error {
	execPath = strings.TrimSpace(execPath)
	if execPath == "" {
		return nil
	}
	// Strip freedesktop field codes (%u, %f, %U, %F) from .desktop Exec lines.
	parts := strings.Fields(execPath)
	clean := make([]string, 0, len(parts))
	for _, p := range parts {
		if strings.HasPrefix(p, "%") {
			continue
		}
		clean = append(clean, strings.Trim(p, `"'`))
	}
	if len(clean) == 0 {
		return nil
	}
	cmd := exec.Command(clean[0], clean[1:]...)
	return cmd.Start()
}

func discoverPlatformApps(add func(AppInfo)) {
	dirs := []string{
		"/usr/share/applications",
		"/usr/local/share/applications",
	}
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs,
			filepath.Join(home, ".local/share/applications"),
			filepath.Join(home, ".local/share/flatpak/exports/share/applications"),
		)
	}
	dirs = append(dirs, "/var/lib/flatpak/exports/share/applications")

	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".desktop") {
				continue
			}
			if info, ok := parseDesktopFile(filepath.Join(dir, e.Name())); ok {
				add(info)
			}
		}
	}
}

func parseDesktopFile(path string) (AppInfo, bool) {
	f, err := os.Open(path)
	if err != nil {
		return AppInfo{}, false
	}
	defer f.Close()

	var inDesktopEntry bool
	var name, execLine string
	var noDisplay, hidden bool

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") {
			inDesktopEntry = (line == "[Desktop Entry]")
			continue
		}
		if !inDesktopEntry {
			continue
		}
		idx := strings.IndexByte(line, '=')
		if idx < 0 {
			continue
		}
		key := strings.TrimSpace(line[:idx])
		val := strings.TrimSpace(line[idx+1:])
		switch key {
		case "Name":
			if name == "" {
				name = val
			}
		case "Exec":
			if execLine == "" {
				execLine = val
			}
		case "NoDisplay":
			noDisplay = strings.EqualFold(val, "true")
		case "Hidden":
			hidden = strings.EqualFold(val, "true")
		}
	}
	if noDisplay || hidden || name == "" || execLine == "" || strings.EqualFold(name, "MineHost") {
		return AppInfo{}, false
	}
	proc := extractExecBinary(execLine)
	if proc == "" {
		return AppInfo{}, false
	}
	return AppInfo{
		Name:        name,
		ProcessName: proc,
		ExecPath:    execLine,
		Source:      "desktop",
	}, true
}

func extractExecBinary(execLine string) string {
	for _, tok := range strings.Fields(execLine) {
		tok = strings.Trim(tok, `"'`)
		if tok == "" || strings.Contains(tok, "=") || tok == "env" || tok == "flatpak" || tok == "run" || strings.HasPrefix(tok, "-") || strings.HasPrefix(tok, "%") {
			continue
		}
		return filepath.Base(tok)
	}
	return ""
}
