package apps

import (
	"fmt"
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
	Source      string `json:"source"` // desktop, shortcut, detected, preset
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
			existing.Running = existing.Running || MatchesApp(running, a.ProcessName, a.Name)
			seen[a.ProcessName] = existing
			return
		}
		a.Running = MatchesApp(running, a.ProcessName, a.Name)
		seen[a.ProcessName] = a
	}

	discoverPlatformApps(add)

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
			{Name: "TLauncher", ProcessName: "tlauncher", Source: "preset"},
			{Name: "Minecraft Launcher", ProcessName: "minecraft", Source: "preset"},
			{Name: "WhatsApp", ProcessName: "whatsapp", Source: "preset"},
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

// IsAppRunning checks whether the given app/process name or display name is currently running.
func IsAppRunning(processName, appName string) bool {
	return MatchesApp(RunningProcesses(), processName, appName)
}

// MatchesApp checks running process names, Linux cmdlines, and Windows visible window titles ("title:...").
func MatchesApp(running []string, processName, appName string) bool {
	keys := make([]string, 0, 2)
	if k := normalizeProcessKey(processName); k != "" {
		keys = append(keys, k)
	}
	if k := strings.ToLower(strings.TrimSpace(appName)); k != "" && k != normalizeProcessKey(processName) {
		keys = append(keys, k)
	}
	if len(keys) == 0 {
		return false
	}

	for _, key := range keys {
		keyBase := strings.TrimSuffix(key, ".exe")
		// Never match generic runtime wrappers directly.
		if keyBase == "java" || keyBase == "javaw" || keyBase == "applicationframehost" || keyBase == "minehost" {
			continue
		}
		// TLauncher & other Minecraft launchers hide their window once the game starts;
		// keep the rule active while the Minecraft game window itself is open.
		isMCLauncher := strings.Contains(keyBase, "tlauncher") || strings.Contains(keyBase, "prism") || strings.Contains(keyBase, "modrinth") || keyBase == "minecraft-launcher"
		for _, proc := range running {
			if strings.HasPrefix(proc, "title:") {
				title := strings.TrimPrefix(proc, "title:")
				if len(keyBase) >= 4 && strings.Contains(title, keyBase) {
					return true
				}
				if isMCLauncher && strings.Contains(title, "minecraft") && !strings.Contains(title, "minehost") {
					return true
				}
				continue
			}
			if proc == key || proc == keyBase {
				return true
			}
			procBase := strings.TrimSuffix(proc, ".exe")
			if procBase == keyBase {
				return true
			}
			if len(keyBase) >= 4 && strings.Contains(proc, keyBase) {
				return true
			}
		}
	}
	return false
}

// LaunchApp launches the given executable/shortcut path, or looks up an installed matching app.
func LaunchApp(execPath, processName, appName string) error {
	target := strings.TrimSpace(execPath)
	if target == "" {
		for _, a := range DiscoverInstalled() {
			if a.ExecPath != "" && (strings.EqualFold(a.ProcessName, processName) || strings.EqualFold(a.Name, appName)) {
				target = a.ExecPath
				break
			}
		}
	}
	if target == "" {
		return fmt.Errorf("executable path for %q not found — select it from the app list or enter its full path", appName)
	}
	return launchPlatformApp(target)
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

// RunningProcesses returns normalized lowercase process names and window titles via the native OS backend.
func RunningProcesses() []string {
	return runningPlatformProcesses()
}
