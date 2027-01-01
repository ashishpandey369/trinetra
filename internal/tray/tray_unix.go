//go:build !windows

package tray

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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

// Start attempts to launch a lightweight GTK3 system tray icon via python3 + PyGObject on Linux.
// If GTK/desktop tray isn't available, it returns a no-op stop function so MineHost runs smoothly headless.
func Start(opts Options) func() {
	iconPath := ""
	if len(opts.IconPNG) > 0 && opts.IconDir != "" {
		_ = os.MkdirAll(opts.IconDir, 0o755)
		p := filepath.Join(opts.IconDir, "minehost.png")
		if err := os.WriteFile(p, opts.IconPNG, 0o644); err == nil {
			iconPath = p
		}
	}
	if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return func() {}
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		return func() {}
	}

	script := `import sys, os
try:
    import gi
    gi.require_version("Gtk", "3.0")
    from gi.repository import Gtk
except Exception:
    sys.exit(2)

icon_path = sys.argv[1] if len(sys.argv) > 1 else ""
tooltip = sys.argv[2] if len(sys.argv) > 2 else "MineHost"

def emit(ev):
    sys.stdout.write(ev + "\n")
    sys.stdout.flush()

menu = Gtk.Menu()
item_open = Gtk.MenuItem(label="Open MineHost")
item_open.connect("activate", lambda *_: emit("open"))
menu.append(item_open)
menu.append(Gtk.SeparatorMenuItem())
item_quit = Gtk.MenuItem(label="Quit MineHost")
item_quit.connect("activate", lambda *_: (emit("quit"), Gtk.main_quit()))
menu.append(item_quit)
menu.show_all()

try:
    gi.require_version("AppIndicator3", "0.1")
    from gi.repository import AppIndicator3
    ind = AppIndicator3.Indicator.new("minehost", icon_path or "applications-games", AppIndicator3.IndicatorCategory.APPLICATION_STATUS)
    ind.set_status(AppIndicator3.IndicatorStatus.ACTIVE)
    ind.set_title(tooltip)
    ind.set_menu(menu)
except Exception:
    si = Gtk.StatusIcon()
    if icon_path and os.path.exists(icon_path):
        si.set_from_file(icon_path)
    else:
        si.set_from_icon_name("applications-games")
    si.set_tooltip_text(tooltip)
    si.connect("activate", lambda *_: emit("open"))
    si.connect("popup-menu", lambda icon, btn, t: menu.popup(None, None, Gtk.StatusIcon.position_menu, icon, btn, t))

Gtk.main()
`
	cmd := exec.Command(pyBin, "-c", script, iconPath, opts.Tooltip)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return func() {}
	}
	if err := cmd.Start(); err != nil {
		return func() {}
	}

	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			switch strings.TrimSpace(sc.Text()) {
			case "open":
				if opts.OnOpen != nil {
					go opts.OnOpen()
				}
			case "quit":
				if opts.OnQuit != nil {
					go opts.OnQuit()
				}
				return
			}
		}
		_ = cmd.Wait()
	}()

	return func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	}
}
