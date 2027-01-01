package apps

import (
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

	discoverPlatformApps(add)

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
	s = strings.Trim(s, `"'`)
	if strings.ContainsAny(s, `/\`) {
		s = filepath.Base(s)
	}
	return strings.ToLower(strings.TrimSpace(s))
}

// RunningProcesses returns normalized lowercase process names via the native OS backend.
func RunningProcesses() []string {
	return runningPlatformProcesses()
}
