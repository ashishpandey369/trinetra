package apps

import (
	"bufio"
	"encoding/csv"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// AppInfo describes an installed application discovered on the host computer.
type AppInfo struct {
	Name        string `json:"name"`
	ProcessName string `json:"processName"`
	ExecPath    string `json:"execPath,omitempty"`
	Running     bool   `json:"running"`
	Source      string `json:"source"` // desktop, shortcut, running, preset
}

// DiscoverInstalled lists installed applications on Windows or Linux along with currently running status.
func DiscoverInstalled() []AppInfo {
	running := RunningProcesses()
	seen := make(map[string]AppInfo)

	add := func(a AppInfo) {
		a.Name = strings.TrimSpace(a.Name)
		a.ProcessName = normalizeProcessKey(a.ProcessName)
		if a.Name == "" || a.ProcessName == "" {
			return
		}
		if existing, ok := seen[a.ProcessName]; ok {
			if existing.ExecPath == "" && a.ExecPath != "" {
				existing.ExecPath = a.ExecPath
			}
			existing.Running = existing.Running || isMatchRunning(running, a.ProcessName)
			seen[a.ProcessName] = existing
			return
		}
		a.Running = isMatchRunning(running, a.ProcessName)
		seen[a.ProcessName] = a
	}

	switch runtime.GOOS {
	case "windows":
		discoverWindows(add)
	case "linux":
		discoverLinux(add)
	}

	// Always include popular launchers/apps so users can pick them even before installing.
	for _, preset := range commonPresets() {
		add(preset)
	}

	out := make([]AppInfo, 0, len(seen))
	for _, a := range seen {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Running != out[j].Running {
			return out[i].Running
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
}

func commonPresets() []AppInfo {
	if runtime.GOOS == "windows" {
		return []AppInfo{
			{Name: "TLauncher", ProcessName: "tlauncher.exe", Source: "preset"},
			{Name: "Minecraft Launcher", ProcessName: "minecraft.exe", Source: "preset"},
			{Name: "WhatsApp", ProcessName: "whatsapp.exe", Source: "preset"},
			{Name: "Discord", ProcessName: "discord.exe", Source: "preset"},
			{Name: "Prism Launcher", ProcessName: "prismlauncher.exe", Source: "preset"},
			{Name: "Modrinth App", ProcessName: "modrinth app.exe", Source: "preset"},
		}
	}
	return []AppInfo{
		{Name: "TLauncher", ProcessName: "tlauncher", Source: "preset"},
		{Name: "Minecraft Launcher", ProcessName: "minecraft-launcher", Source: "preset"},
		{Name: "Prism Launcher", ProcessName: "prismlauncher", Source: "preset"},
		{Name: "Modrinth App", ProcessName: "modrinth-app", Source: "preset"},
		{Name: "WhatsApp", ProcessName: "whatsapp", Source: "preset"},
		{Name: "Discord", ProcessName: "discord", Source: "preset"},
	}
}

// IsAppRunning checks whether the given app/process name (or executable path basename) is currently running.
func IsAppRunning(target string) bool {
	key := normalizeProcessKey(target)
	if key == "" {
		return false
	}
	return isMatchRunning(RunningProcesses(), key)
}

func isMatchRunning(running []string, targetKey string) bool {
	targetBase := strings.TrimSuffix(targetKey, ".exe")
	for _, proc := range running {
		if proc == targetKey || proc == targetBase {
			return true
		}
		procBase := strings.TrimSuffix(proc, ".exe")
		if procBase == targetBase {
			return true
		}
		// Allow substring matching for Electron/Java launcher cmdlines (e.g. "tlauncher" matching "java ... tlauncher.jar").
		if len(targetBase) >= 4 && strings.Contains(proc, targetBase) {
			return true
		}
	}
	return false
}

func normalizeProcessKey(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	// Strip surrounding quotes and arguments if a user pasted a command line.
	s = strings.Trim(s, `"'`)
	if strings.ContainsAny(s, `/\`) {
		s = filepath.Base(s)
	}
	return strings.ToLower(strings.TrimSpace(s))
}

// RunningProcesses returns normalized lowercase process names and short command-line tokens.
func RunningProcesses() []string {
	switch runtime.GOOS {
	case "windows":
		return runningWindows()
	case "linux":
		return runningLinux()
	default:
		return runningUnixPS()
	}
}

func runningLinux() []string {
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
		if !e.IsDir() || e.Name()[0] < '0' || e.Name()[0] > '9' {
			continue
		}
		pidDir := filepath.Join("/proc", e.Name())
		if comm, err := os.ReadFile(filepath.Join(pidDir, "comm")); err == nil {
			add(string(comm))
		}
		if cmdline, err := os.ReadFile(filepath.Join(pidDir, "cmdline")); err == nil && len(cmdline) > 0 {
			joined := strings.ToLower(strings.ReplaceAll(string(cmdline), "\x00", " "))
			// Keep short identifier for Java JARs (like TLauncher) without bloating memory.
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
		if line != "" {
			out = append(out, filepath.Base(line))
		}
	}
	return out
}

func runningWindows() []string {
	cmd := exec.Command("tasklist", "/FO", "CSV", "/NH")
	data, err := cmd.Output()
	if err != nil {
		return nil
	}
	r := csv.NewReader(strings.NewReader(string(data)))
	rows, err := r.ReadAll()
	if err != nil {
		return nil
	}
	seen := make(map[string]bool)
	var out []string
	for _, row := range rows {
		if len(row) == 0 {
			continue
		}
		name := strings.ToLower(strings.TrimSpace(row[0]))
		if name != "" && !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	return out
}

func discoverLinux(add func(AppInfo)) {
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
			info, ok := parseDesktopFile(filepath.Join(dir, e.Name()))
			if ok {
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
	if noDisplay || hidden || name == "" || execLine == "" {
		return AppInfo{}, false
	}

	// Skip MineHost itself.
	if strings.EqualFold(name, "MineHost") {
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
	fields := strings.Fields(execLine)
	for _, tok := range fields {
		tok = strings.Trim(tok, `"'`)
		if tok == "" || strings.Contains(tok, "=") || tok == "env" || tok == "flatpak" || tok == "run" || strings.HasPrefix(tok, "-") || strings.HasPrefix(tok, "%") {
			continue
		}
		return filepath.Base(tok)
	}
	return ""
}

func discoverWindows(add func(AppInfo)) {
	var roots []string
	if programData := os.Getenv("ProgramData"); programData != "" {
		roots = append(roots, filepath.Join(programData, `Microsoft\Windows\Start Menu\Programs`))
	}
	if appData := os.Getenv("APPDATA"); appData != "" {
		roots = append(roots, filepath.Join(appData, `Microsoft\Windows\Start Menu\Programs`))
	}
	for _, root := range roots {
		_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if !strings.EqualFold(filepath.Ext(d.Name()), ".lnk") {
				return nil
			}
			base := strings.TrimSuffix(d.Name(), filepath.Ext(d.Name()))
			lower := strings.ToLower(base)
			if strings.Contains(lower, "uninstall") || strings.Contains(lower, "readme") || strings.Contains(lower, "help") || lower == "minehost" {
				return nil
			}
			add(AppInfo{
				Name:        base,
				ProcessName: strings.ToLower(base) + ".exe",
				ExecPath:    path,
				Source:      "shortcut",
			})
			return nil
		})
	}
}
