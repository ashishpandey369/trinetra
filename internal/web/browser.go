package web

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// OpenAppWindow launches MineHost in a dedicated desktop app window (Chrome/Edge/Chromium --app mode)
// when available, falling back gracefully to the user's default browser.
func OpenAppWindow(url string, preferAppMode bool) error {
	if preferAppMode {
		if bin, args := findAppWindowBrowser(url); bin != "" {
			cmd := exec.Command(bin, args...)
			if err := cmd.Start(); err == nil {
				return nil
			}
		}
	}
	return OpenBrowser(url)
}

func findAppWindowBrowser(url string) (string, []string) {
	appArg := "--app=" + url
	baseArgs := []string{appArg, "--window-size=1240,820"}

	switch runtime.GOOS {
	case "windows":
		candidates := []string{
			filepath.Join(os.Getenv("ProgramFiles(x86)"), `Microsoft\Edge\Application\msedge.exe`),
			filepath.Join(os.Getenv("ProgramFiles"), `Microsoft\Edge\Application\msedge.exe`),
			filepath.Join(os.Getenv("ProgramFiles"), `Google\Chrome\Application\chrome.exe`),
			filepath.Join(os.Getenv("LOCALAPPDATA"), `Google\Chrome\Application\chrome.exe`),
			filepath.Join(os.Getenv("ProgramFiles"), `BraveSoftware\Brave-Browser\Application\brave.exe`),
		}
		for _, p := range candidates {
			if p != "" {
				if _, err := os.Stat(p); err == nil {
					return p, baseArgs
				}
			}
		}
		for _, name := range []string{"msedge.exe", "chrome.exe", "brave.exe"} {
			if p, err := exec.LookPath(name); err == nil {
				return p, baseArgs
			}
		}
	case "linux":
		for _, name := range []string{"google-chrome", "chromium", "chromium-browser", "microsoft-edge", "brave-browser"} {
			if p, err := exec.LookPath(name); err == nil {
				return p, baseArgs
			}
		}
	case "darwin":
		for _, appPath := range []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
			"/Applications/Brave Browser.app/Contents/MacOS/Brave Browser",
		} {
			if _, err := os.Stat(appPath); err == nil {
				return appPath, baseArgs
			}
		}
	}
	return "", nil
}

// OpenBrowser opens the given URL in the user's default web browser.
func OpenBrowser(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	return cmd.Start()
}

// OpenFolder opens a directory in the OS file manager.
func OpenFolder(path string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("explorer", path)
	case "darwin":
		cmd = exec.Command("open", path)
	default:
		cmd = exec.Command("xdg-open", path)
	}
	return cmd.Start()
}

// EmbeddedIcon returns raw bytes for the embedded icon.png and icon.ico assets.
func EmbeddedIcon() (pngBytes []byte, icoBytes []byte) {
	pngBytes, _ = staticFS.ReadFile("dist/icon.png")
	icoBytes, _ = staticFS.ReadFile("dist/icon.ico")
	return pngBytes, icoBytes
}

// linuxDesktopDir returns the user's real Desktop directory (respects XDG localized names).
func linuxDesktopDir(home string) string {
	if xdgBin, err := exec.LookPath("xdg-user-dir"); err == nil {
		if out, err := exec.Command(xdgBin, "DESKTOP").Output(); err == nil {
			dir := strings.TrimSpace(string(out))
			if dir != "" && dir != home {
				if info, err := os.Stat(dir); err == nil && info.IsDir() {
					return dir
				}
			}
		}
	}
	return filepath.Join(home, "Desktop")
}

func desktopShortcutExists() bool {
	switch runtime.GOOS {
	case "linux":
		home, err := os.UserHomeDir()
		if err != nil {
			return false
		}
		_, err = os.Stat(filepath.Join(linuxDesktopDir(home), "MineHost.desktop"))
		return err == nil
	case "windows":
		// Check standard USERPROFILE Desktop and ask PowerShell only when needed.
		if up := os.Getenv("USERPROFILE"); up != "" {
			if _, err := os.Stat(filepath.Join(up, "Desktop", "MineHost.lnk")); err == nil {
				return true
			}
			if _, err := os.Stat(filepath.Join(up, "OneDrive", "Desktop", "MineHost.lnk")); err == nil {
				return true
			}
		}
		return false
	default:
		return true
	}
}

// EnsureDesktopShortcutOnce creates or refreshes the Desktop/Start Menu/App Launcher icon whenever
// it does not exist yet or the MineHost executable path has changed (e.g. moved or updated).
func EnsureDesktopShortcutOnce(dataDir string) {
	if dataDir == "" {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		return
	}
	exe, _ = filepath.Abs(exe)
	// Avoid polluting the user's Desktop when running binaries from temp dirs.
	tmpDir := os.TempDir()
	if tmpDir != "" && strings.HasPrefix(exe, tmpDir) {
		return
	}
	marker := filepath.Join(dataDir, ".shortcut-installed")
	prevExe := ""
	if b, err := os.ReadFile(marker); err == nil {
		prevExe = strings.TrimSpace(string(b))
	}
	// Skip only when shortcut points to this exact executable AND still exists on Desktop.
	if prevExe == exe && desktopShortcutExists() {
		return
	}
	if _, err := InstallDesktopShortcut(); err == nil {
		_ = os.WriteFile(marker, []byte(exe+"\n"), 0o644)
	}
}

// InstallDesktopShortcut creates a proper app launcher entry on Linux (both App Menu and Desktop)
// or a Desktop + Start Menu shortcut on Windows, with the native MineHost icon attached.
func InstallDesktopShortcut() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	exe, _ = filepath.Abs(exe)
	pngBytes, icoBytes := EmbeddedIcon()

	switch runtime.GOOS {
	case "linux":
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		appDir := filepath.Join(home, ".local", "share", "applications")
		iconDir := filepath.Join(home, ".local", "share", "minehost")
		if err := os.MkdirAll(appDir, 0o755); err != nil {
			return "", err
		}
		iconLine := ""
		if len(pngBytes) > 0 && os.MkdirAll(iconDir, 0o755) == nil {
			iconPath := filepath.Join(iconDir, "minehost.png")
			if os.WriteFile(iconPath, pngBytes, 0o644) == nil {
				iconLine = fmt.Sprintf("Icon=%s\n", iconPath)
			}
		}
		content := fmt.Sprintf(`[Desktop Entry]
Type=Application
Name=MineHost
GenericName=Minecraft Server Studio
Comment=Host Vanilla, Paper, and Fabric Minecraft servers locally
Exec="%s"
%sTerminal=false
Categories=Game;Utility;Network;
StartupNotify=true
`, exe, iconLine)
		appEntry := filepath.Join(appDir, "minehost.desktop")
		if err := os.WriteFile(appEntry, []byte(content), 0o755); err != nil {
			return "", err
		}
		if updBin, err := exec.LookPath("update-desktop-database"); err == nil {
			_ = exec.Command(updBin, appDir).Run()
		}
		// Also place a trusted launcher icon on the real Desktop directory when it exists.
		desktopDir := linuxDesktopDir(home)
		if info, err := os.Stat(desktopDir); err == nil && info.IsDir() {
			deskEntry := filepath.Join(desktopDir, "MineHost.desktop")
			if os.WriteFile(deskEntry, []byte(content), 0o755) == nil {
				if gio, err := exec.LookPath("gio"); err == nil {
					_ = exec.Command(gio, "set", deskEntry, "metadata::trusted", "true").Run()
				}
				return fmt.Sprintf("%s and %s", deskEntry, appEntry), nil
			}
		}
		return appEntry, nil

	case "windows":
		iconDir := os.Getenv("APPDATA")
		if iconDir == "" {
			if home, hErr := os.UserHomeDir(); hErr == nil {
				iconDir = filepath.Join(home, "AppData", "Roaming")
			}
		}
		iconPath := ""
		if len(icoBytes) > 0 && iconDir != "" {
			mineDir := filepath.Join(iconDir, "MineHost")
			if os.MkdirAll(mineDir, 0o755) == nil {
				p := filepath.Join(mineDir, "minehost.ico")
				if os.WriteFile(p, icoBytes, 0o644) == nil {
					iconPath = p
				}
			}
		}
		psExe := strings.ReplaceAll(exe, "'", "''")
		psWorkDir := strings.ReplaceAll(filepath.Dir(exe), "'", "''")
		iconLine := ""
		if iconPath != "" {
			iconLine = fmt.Sprintf("  $sc.IconLocation = '%s,0'", strings.ReplaceAll(iconPath, "'", "''"))
		}
		script := fmt.Sprintf(`
$ErrorActionPreference = 'Stop'
$ws = New-Object -ComObject WScript.Shell
$targets = New-Object System.Collections.Generic.List[string]
$desk1 = [Environment]::GetFolderPath('Desktop')
if ($desk1 -and (Test-Path $desk1)) { $targets.Add((Join-Path $desk1 'MineHost.lnk')) }
$desk2 = Join-Path $env:USERPROFILE 'Desktop'
if ($desk2 -and (Test-Path $desk2) -and ($desk2 -ne $desk1)) { $targets.Add((Join-Path $desk2 'MineHost.lnk')) }
$startMenu = [Environment]::GetFolderPath('Programs')
if ($startMenu -and (Test-Path $startMenu)) { $targets.Add((Join-Path $startMenu 'MineHost.lnk')) }
foreach ($target in $targets) {
  $sc = $ws.CreateShortcut($target)
  $sc.TargetPath = '%s'
  $sc.WorkingDirectory = '%s'
  $sc.Description = 'MineHost — Minecraft Server Studio'
%s
  $sc.Save()
}
if (Get-Command ie4uinit.exe -ErrorAction SilentlyContinue) {
  Start-Process -FilePath 'ie4uinit.exe' -ArgumentList '-show' -WindowStyle Hidden -ErrorAction SilentlyContinue
}
`, psExe, psWorkDir, iconLine)
		cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", script)
		if out, err := cmd.CombinedOutput(); err != nil {
			return "", fmt.Errorf("create Windows shortcut: %w (%s)", err, strings.TrimSpace(string(out)))
		}
		return "Desktop and Start Menu (MineHost.lnk)", nil

	default:
		return "", fmt.Errorf("shortcut installation is supported on Windows and Linux")
	}
}
