//go:build windows

package apps

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

const (
	th32csSnapProcess = 0x00000002
	maxPath           = 260
)

type processEntry32W struct {
	Size            uint32
	Usage           uint32
	ProcessID       uint32
	DefaultHeapID   uintptr
	ModuleID        uint32
	Threads         uint32
	ParentProcessID uint32
	PriClassBase    int32
	Flags           uint32
	ExeFile         [maxPath]uint16
}

var (
	modKernel32Apps          = syscall.NewLazyDLL("kernel32.dll")
	procCreateToolhelp32Snap = modKernel32Apps.NewProc("CreateToolhelp32Snapshot")
	procProcess32FirstW      = modKernel32Apps.NewProc("Process32FirstW")
	procProcess32NextW       = modKernel32Apps.NewProc("Process32NextW")

	modUser32Apps         = syscall.NewLazyDLL("user32.dll")
	procEnumWindows       = modUser32Apps.NewProc("EnumWindows")
	procIsWindowVisible   = modUser32Apps.NewProc("IsWindowVisible")
	procGetWindowTextW    = modUser32Apps.NewProc("GetWindowTextW")
	procGetWindowTextLenW = modUser32Apps.NewProc("GetWindowTextLengthW")
)

var (
	winTitleMu        sync.Mutex
	winTitleCollector []string
	winEnumCallback   = syscall.NewCallback(enumWindowProc)
)

func enumWindowProc(hwnd syscall.Handle, _ uintptr) uintptr {
	vis, _, _ := procIsWindowVisible.Call(uintptr(hwnd))
	if vis == 0 {
		return 1
	}
	length, _, _ := procGetWindowTextLenW.Call(uintptr(hwnd))
	if length <= 0 || length > 256 {
		return 1
	}
	buf := make([]uint16, length+1)
	ret, _, _ := procGetWindowTextW.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if ret > 0 {
		title := strings.ToLower(strings.TrimSpace(syscall.UTF16ToString(buf[:ret])))
		// Skip MineHost's own window so watching "MineHost" or substring titles never self-triggers.
		if title != "" && !strings.Contains(title, "minehost") {
			winTitleCollector = append(winTitleCollector, title)
		}
	}
	return 1
}

// runningPlatformProcesses enumerates running Windows executables via Win32 Toolhelp32 API
// AND visible window titles via EnumWindows (zero subprocess spawning).
// Window titles are critical for detecting apps like TLauncher (runs as javaw.exe)
// and UWP/Store WhatsApp (runs as ApplicationFrameHost.exe / WhatsApp.Root.exe).
func runningPlatformProcesses() []string {
	seen := make(map[string]bool)
	var out []string
	add := func(s string) {
		s = strings.ToLower(strings.TrimSpace(s))
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}

	// 1. Native Win32 process list.
	snap, _, _ := procCreateToolhelp32Snap.Call(th32csSnapProcess, 0)
	if snap != uintptr(syscall.InvalidHandle) && snap != 0 {
		var entry processEntry32W
		entry.Size = uint32(unsafe.Sizeof(entry))
		if ret, _, _ := procProcess32FirstW.Call(snap, uintptr(unsafe.Pointer(&entry))); ret != 0 {
			for {
				add(syscall.UTF16ToString(entry.ExeFile[:]))
				if ret, _, _ = procProcess32NextW.Call(snap, uintptr(unsafe.Pointer(&entry))); ret == 0 {
					break
				}
			}
		}
		_ = syscall.CloseHandle(syscall.Handle(snap))
	}

	// 2. Visible window titles (catches TLauncher running inside javaw.exe, WhatsApp Store app, etc.).
	// Serialized by winTitleMu because EnumWindows writes to a package-level slice.
	winTitleMu.Lock()
	winTitleCollector = nil
	_, _, _ = procEnumWindows.Call(winEnumCallback, 0)
	titles := append([]string(nil), winTitleCollector...)
	winTitleCollector = nil
	winTitleMu.Unlock()
	for _, t := range titles {
		add("title:" + t)
	}

	return out
}

// launchPlatformApp starts an application or shortcut (.exe / .lnk / URI) on Windows safely
// (handles paths containing spaces, &, %, parentheses, etc. without cmd.exe escaping bugs).
func launchPlatformApp(execPath string) error {
	execPath = strings.TrimSpace(execPath)
	if execPath == "" {
		return nil
	}
	psPath := strings.ReplaceAll(execPath, "'", "''")
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", "Start-Process -FilePath '"+psPath+"'")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Start()
}

// discoverPlatformApps scans Windows Start Menu & Desktop shortcuts and resolves real .lnk TargetPath executables.
func discoverPlatformApps(add func(AppInfo)) {
	var lnkPaths []string
	var roots []string
	if programData := os.Getenv("ProgramData"); programData != "" {
		roots = append(roots, filepath.Join(programData, `Microsoft\Windows\Start Menu\Programs`))
	}
	if appData := os.Getenv("APPDATA"); appData != "" {
		roots = append(roots, filepath.Join(appData, `Microsoft\Windows\Start Menu\Programs`))
	}
	if home, err := os.UserHomeDir(); err == nil {
		roots = append(roots, filepath.Join(home, "Desktop"))
	}
	for _, root := range roots {
		_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.EqualFold(filepath.Ext(d.Name()), ".lnk") {
				return nil
			}
			base := strings.TrimSuffix(d.Name(), filepath.Ext(d.Name()))
			lower := strings.ToLower(base)
			if strings.Contains(lower, "uninstall") || strings.Contains(lower, "readme") || strings.Contains(lower, "help") || lower == "minehost" {
				return nil
			}
			lnkPaths = append(lnkPaths, path)
			return nil
		})
	}

	resolved := resolveWindowsShortcuts(lnkPaths)
	for _, path := range lnkPaths {
		base := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		procName := strings.ToLower(base)
		execPath := path
		if target, ok := resolved[strings.ToLower(path)]; ok && target != "" {
			tb := strings.ToLower(filepath.Base(target))
			// Never use generic java.exe / javaw.exe as the match key (TLauncher uses javaw.exe);
			// keep the app's own name so window-title matching catches it reliably without false triggers.
			if tb != "" && tb != "." && tb != "java.exe" && tb != "javaw.exe" {
				procName = tb
				execPath = target
			}
		}
		add(AppInfo{
			Name:        base,
			ProcessName: procName,
			ExecPath:    execPath,
			Source:      "shortcut",
		})
	}

	// Also auto-detect common TLauncher install locations if not in Start Menu.
	if appData := os.Getenv("APPDATA"); appData != "" {
		for _, cand := range []string{
			filepath.Join(appData, `.tlauncher\TLauncher.exe`),
			filepath.Join(appData, `.minecraft\TLauncher.exe`),
		} {
			if _, err := os.Stat(cand); err == nil {
				add(AppInfo{
					Name:        "TLauncher",
					ProcessName: "tlauncher",
					ExecPath:    cand,
					Source:      "detected",
				})
				break
			}
		}
	}
}

func resolveWindowsShortcuts(paths []string) map[string]string {
	out := make(map[string]string)
	if len(paths) == 0 {
		return out
	}
	script := `
$ws = New-Object -ComObject WScript.Shell
$roots = @($env:ProgramData + '\Microsoft\Windows\Start Menu\Programs', $env:APPDATA + '\Microsoft\Windows\Start Menu\Programs', [Environment]::GetFolderPath('Desktop'))
foreach ($r in $roots) {
  if (-not (Test-Path $r)) { continue }
  Get-ChildItem -Path $r -Filter '*.lnk' -Recurse -ErrorAction SilentlyContinue | ForEach-Object {
    try {
      $t = $ws.CreateShortcut($_.FullName).TargetPath
      if ($t -and $t.ToLower().EndsWith('.exe')) {
        Write-Output ($_.FullName + '|' + $t)
      }
    } catch {}
  }
}
`
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", script)
	data, err := cmd.Output()
	if err != nil {
		return out
	}
	sc := bufio.NewScanner(strings.NewReader(string(data)))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		idx := strings.IndexByte(line, '|')
		if idx <= 0 {
			continue
		}
		lnk := strings.ToLower(strings.TrimSpace(line[:idx]))
		target := strings.TrimSpace(line[idx+1:])
		if lnk != "" && target != "" {
			out[lnk] = target
		}
	}
	return out
}
