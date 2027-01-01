//go:build windows

package tray

import (
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"
)

const (
	wmDestroy    = 0x0002
	wmCommand    = 0x0111
	wmUser       = 0x0400
	wmTrayIcon   = wmUser + 42
	wmLButtonUp  = 0x0202
	wmLButtonDbl = 0x0203
	wmRButtonUp  = 0x0205

	nimAdd    = 0x00000000
	nimDelete = 0x00000002
	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004

	mfString    = 0x00000000
	mfSeparator = 0x00000800
	tpmBottom   = 0x0020
	tpmRightBtn = 0x0002

	imageIcon      = 1
	lrLoadFromFile = 0x0010
	idiApplication = 32512

	menuOpenID = 1001
	menuQuitID = 1002
)

var (
	modUser32               = syscall.NewLazyDLL("user32.dll")
	modShell32              = syscall.NewLazyDLL("shell32.dll")
	modKernel32             = syscall.NewLazyDLL("kernel32.dll")
	procRegisterClassExW    = modUser32.NewProc("RegisterClassExW")
	procCreateWindowExW     = modUser32.NewProc("CreateWindowExW")
	procDefWindowProcW      = modUser32.NewProc("DefWindowProcW")
	procGetMessageW         = modUser32.NewProc("GetMessageW")
	procTranslateMessage    = modUser32.NewProc("TranslateMessage")
	procDispatchMessageW    = modUser32.NewProc("DispatchMessageW")
	procPostQuitMessage     = modUser32.NewProc("PostQuitMessage")
	procPostMessageW        = modUser32.NewProc("PostMessageW")
	procDestroyWindow       = modUser32.NewProc("DestroyWindow")
	procCreatePopupMenu     = modUser32.NewProc("CreatePopupMenu")
	procAppendMenuW         = modUser32.NewProc("AppendMenuW")
	procDestroyMenu         = modUser32.NewProc("DestroyMenu")
	procGetCursorPos        = modUser32.NewProc("GetCursorPos")
	procSetForegroundWindow = modUser32.NewProc("SetForegroundWindow")
	procTrackPopupMenu      = modUser32.NewProc("TrackPopupMenu")
	procLoadIconW           = modUser32.NewProc("LoadIconW")
	procLoadImageW          = modUser32.NewProc("LoadImageW")
	procShellNotifyIconW    = modShell32.NewProc("Shell_NotifyIconW")
	procGetModuleHandleW    = modKernel32.NewProc("GetModuleHandleW")
)

type wndClassExW struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     syscall.Handle
	hIcon         syscall.Handle
	hCursor       syscall.Handle
	hbrBackground syscall.Handle
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       syscall.Handle
}

type point struct {
	x int32
	y int32
}

type msg struct {
	hwnd    syscall.Handle
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      point
}

type notifyIconDataW struct {
	cbSize           uint32
	hWnd             syscall.Handle
	uID              uint32
	uFlags           uint32
	uCallbackMessage uint32
	hIcon            syscall.Handle
	szTip            [128]uint16
	dwState          uint32
	dwStateMask      uint32
	szInfo           [256]uint16
	uVersion         uint32
	szInfoTitle      [64]uint16
	dwInfoFlags      uint32
}

var (
	activeOpenFn func()
	activeQuitFn func()
	trayHWND     syscall.Handle
)

// Options configures the background system tray icon.
type Options struct {
	Tooltip string
	IconDir string
	IconICO []byte
	IconPNG []byte
	OnOpen  func()
	OnQuit  func()
}

// Start launches a native Win32 system tray icon (zero CGO) and returns a stop function.
func Start(opts Options) func() {
	activeOpenFn = opts.OnOpen
	activeQuitFn = opts.OnQuit

	iconPath := ""
	if len(opts.IconICO) > 0 && opts.IconDir != "" {
		_ = os.MkdirAll(opts.IconDir, 0o755)
		p := filepath.Join(opts.IconDir, "minehost.ico")
		if err := os.WriteFile(p, opts.IconICO, 0o644); err == nil {
			iconPath = p
		}
	}

	ready := make(chan struct{})
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		hInst, _, _ := procGetModuleHandleW.Call(0)
		className, _ := syscall.UTF16PtrFromString("MineHostTrayWindow")
		wndProc := syscall.NewCallback(trayWndProc)

		wc := wndClassExW{
			cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
			lpfnWndProc:   wndProc,
			hInstance:     syscall.Handle(hInst),
			lpszClassName: className,
		}
		_, _, _ = procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

		hwnd, _, _ := procCreateWindowExW.Call(
			0,
			uintptr(unsafe.Pointer(className)),
			uintptr(unsafe.Pointer(className)),
			0, 0, 0, 0, 0, 0, 0, hInst, 0,
		)
		trayHWND = syscall.Handle(hwnd)
		close(ready)
		if trayHWND == 0 {
			return
		}

		var hIcon syscall.Handle
		if iconPath != "" {
			if p, err := syscall.UTF16PtrFromString(iconPath); err == nil {
				r, _, _ := procLoadImageW.Call(0, uintptr(unsafe.Pointer(p)), imageIcon, 0, 0, lrLoadFromFile)
				hIcon = syscall.Handle(r)
			}
		}
		if hIcon == 0 {
			r, _, _ := procLoadIconW.Call(0, uintptr(idiApplication))
			hIcon = syscall.Handle(r)
		}

		var nid notifyIconDataW
		nid.cbSize = uint32(unsafe.Sizeof(nid))
		nid.hWnd = trayHWND
		nid.uID = 1
		nid.uFlags = nifMessage | nifIcon | nifTip
		nid.uCallbackMessage = wmTrayIcon
		nid.hIcon = hIcon
		tip := opts.Tooltip
		if tip == "" {
			tip = "MineHost — Running in Background"
		}
		if utf16Tip, err := syscall.UTF16FromString(tip); err == nil {
			copy(nid.szTip[:len(nid.szTip)-1], utf16Tip)
		}
		_, _, _ = procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))
		defer func() {
			_, _, _ = procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
		}()

		var m msg
		for {
			ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
			if int32(ret) <= 0 {
				break
			}
			_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
			_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
		}
	}()

	<-ready
	return func() {
		if trayHWND != 0 {
			_, _, _ = procPostMessageW.Call(uintptr(trayHWND), wmDestroy, 0, 0)
		}
	}
}

func showTrayMenu(hwnd syscall.Handle) {
	menu, _, _ := procCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer func() { _, _, _ = procDestroyMenu.Call(menu) }()

	openLabel, _ := syscall.UTF16PtrFromString("Open MineHost")
	quitLabel, _ := syscall.UTF16PtrFromString("Quit MineHost")
	_, _, _ = procAppendMenuW.Call(menu, mfString, menuOpenID, uintptr(unsafe.Pointer(openLabel)))
	_, _, _ = procAppendMenuW.Call(menu, mfSeparator, 0, 0)
	_, _, _ = procAppendMenuW.Call(menu, mfString, menuQuitID, uintptr(unsafe.Pointer(quitLabel)))

	var pt point
	_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	_, _, _ = procSetForegroundWindow.Call(uintptr(hwnd))
	_, _, _ = procTrackPopupMenu.Call(menu, tpmBottom|tpmRightBtn, uintptr(pt.x), uintptr(pt.y), 0, uintptr(hwnd), 0)
}

func trayWndProc(hwnd syscall.Handle, message uint32, wParam, lParam uintptr) uintptr {
	switch message {
	case wmTrayIcon:
		switch uint32(lParam) {
		case wmLButtonUp, wmLButtonDbl:
			if activeOpenFn != nil {
				go activeOpenFn()
			}
		case wmRButtonUp:
			showTrayMenu(hwnd)
		}
		return 0
	case wmCommand:
		switch int(wParam & 0xFFFF) {
		case menuOpenID:
			if activeOpenFn != nil {
				go activeOpenFn()
			}
		case menuQuitID:
			if activeQuitFn != nil {
				go activeQuitFn()
			}
			_, _, _ = procDestroyWindow.Call(uintptr(hwnd))
		}
		return 0
	case wmDestroy:
		_, _, _ = procPostQuitMessage.Call(0)
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(uintptr(hwnd), uintptr(message), wParam, lParam)
	return r
}
