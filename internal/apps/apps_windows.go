//go:build windows

package apps

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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
)

// runningPlatformProcesses enumerates running Windows executables directly via Win32 Toolhelp32 API
// (zero subprocess spawning, near-zero CPU usage when polling Auto Launch rules).
func runningPlatformProcesses() []string {
	snap, _, _ := procCreateToolhelp32Snap.Call(th32csSnapProcess, 0)
	if snap == uintptr(syscall.InvalidHandle) || snap == 0 {
		return nil
	}
	defer syscall.CloseHandle(syscall.Handle(snap))

	var entry processEntry32W
	entry.Size = uint32(unsafe.Sizeof(entry))
	ret, _, _ := procProcess32FirstW.Call(snap, uintptr(unsafe.Pointer(&entry)))
	if ret == 0 {
		return nil
	}

	seen := make(map[string]bool)
	var out []string
	for {
		name := strings.ToLower(strings.TrimSpace(syscall.UTF16ToString(entry.ExeFile[:])))
		if name != "" && !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
		ret, _, _ = procProcess32NextW.Call(snap, uintptr(unsafe.Pointer(&entry)))
		if ret == 0 {
			break
		}
	}
	return out
}

// discoverPlatformApps scans Windows Start Menu shortcuts and resolves real .lnk TargetPath executables
// in a single batched PowerShell pass.
func discoverPlatformApps(add func(AppInfo)) {
	var lnkPaths []string
	var roots []string
	if programData := os.Getenv("ProgramData"); programData != "" {
		roots = append(roots, filepath.Join(programData, `Microsoft\Windows\Start Menu\Programs`))
	}
	if appData := os.Getenv("APPDATA"); appData != "" {
		roots = append(roots, filepath.Join(appData, `Microsoft\Windows\Start Menu\Programs`))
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

	// Resolve real target executables via one PowerShell call (fast & accurate for Discord, TLauncher, Chrome, etc.).
	resolved := resolveWindowsShortcuts(lnkPaths)
	for _, path := range lnkPaths {
		base := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		procName := strings.ToLower(base) + ".exe"
		execPath := path
		if target, ok := resolved[strings.ToLower(path)]; ok && target != "" {
			execPath = target
			if tb := filepath.Base(target); tb != "" && tb != "." {
				procName = strings.ToLower(tb)
			}
		}
		add(AppInfo{
			Name:        base,
			ProcessName: procName,
			ExecPath:    execPath,
			Source:      "shortcut",
		})
	}
}

func resolveWindowsShortcuts(paths []string) map[string]string {
	out := make(map[string]string)
	if len(paths) == 0 {
		return out
	}
	script := `
$ws = New-Object -ComObject WScript.Shell
$roots = @($env:ProgramData + '\Microsoft\Windows\Start Menu\Programs', $env:APPDATA + '\Microsoft\Windows\Start Menu\Programs')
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
