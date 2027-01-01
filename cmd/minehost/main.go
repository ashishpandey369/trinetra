package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"minehost/internal/autolaunch"
	"minehost/internal/catalog"
	"minehost/internal/config"
	"minehost/internal/java"
	"minehost/internal/network"
	"minehost/internal/notify"
	"minehost/internal/server"
	"minehost/internal/tray"
	"minehost/internal/updater"
	"minehost/internal/web"
	"minehost/internal/worldsync"
)

func main() {
	host := flag.String("host", "127.0.0.1", "Interface to bind the dashboard HTTP server to")
	port := flag.Int("port", 8080, "Port for the MineHost web dashboard (auto-picks another if busy)")
	dataDir := flag.String("data-dir", "", "Custom directory to store servers, Java runtimes, and config")
	noBrowser := flag.Bool("no-browser", false, "Do not automatically open the app window / browser")
	appMode := flag.Bool("app-mode", true, "Open MineHost in a standalone desktop app window when Chrome/Edge/Chromium is installed")
	enableTray := flag.Bool("tray", true, "Run with a background system tray icon (Windows & Linux desktop)")
	noShortcut := flag.Bool("no-shortcut", false, "Do not auto-create Desktop/Start Menu shortcut on first launch")
	installShortcut := flag.Bool("install-shortcut", false, "Create a Desktop/Start Menu/Application Launcher shortcut and exit")
	showVersion := flag.Bool("version", false, "Print version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Printf("MineHost %s\n", config.AppVersion)
		return
	}

	if *installShortcut {
		loc, err := web.InstallDesktopShortcut()
		if err != nil {
			log.Fatalf("Failed to install shortcut: %v", err)
		}
		fmt.Printf("MineHost shortcut installed: %s\n", loc)
		return
	}

	paths, err := config.NewPaths(*dataDir)
	if err != nil {
		log.Fatalf("Failed to initialize data directory: %v", err)
	}
	if !*noShortcut {
		go web.EnsureDesktopShortcutOnce(paths.DataDir)
	}

	notifier := notify.NewCenter(60)
	javaMgr := java.NewManager(paths.JavaDir)
	cat := catalog.NewService()
	serverMgr, err := server.NewManager(paths, javaMgr, cat)
	if err != nil {
		log.Fatalf("Failed to load servers: %v", err)
	}
	serverMgr.SetEventCallback(func(level, title, message, serverID string) {
		notifier.Emit(level, title, message, serverID)
	})

	upnpMgr := network.NewUPnPManager()
	playitMgr := network.NewPlayitManager(filepath.Join(paths.DataDir, "bin"))

	syncMgr, err := worldsync.NewManager(paths.WorldSyncFile, paths.CacheDir, worldsync.ServerHooks{
		Dir:         serverMgr.Dir,
		Meta:        serverMgr.Meta,
		IsRunning:   serverMgr.IsRunning,
		OnlineCount: serverMgr.OnlineCount,
		StopAndWait: serverMgr.StopAndWait,
		JoinAddress: func(serverID string) string {
			if st := playitMgr.Status(); st.PublicAddr != "" {
				return st.PublicAddr
			}
			if v, err := serverMgr.Get(serverID); err == nil {
				if v.JoinLAN != "" {
					return v.JoinLAN
				}
				return v.JoinLocal
			}
			return ""
		},
		ApplyRole: func(serverID, username string, isAdmin bool) {
			if username == "" {
				return
			}
			_, _ = serverMgr.PlayerAction(serverID, "whitelist-add", username, "")
			if isAdmin {
				_, _ = serverMgr.PlayerAction(serverID, "op", username, "")
			} else {
				_, _ = serverMgr.PlayerAction(serverID, "deop", username, "")
			}
		},
	}, notifier)
	if err != nil {
		log.Fatalf("Failed to load world sync config: %v", err)
	}
	syncMgr.StartHeartbeat()

	autoMgr, err := autolaunch.NewManager(paths.AutoLaunchFile, autolaunch.ServerHooks{
		IsRunning:  serverMgr.IsRunning,
		ServerName: serverMgr.Name,
		BeforeStart: func(serverID, reason string) error {
			if cs, err := serverMgr.Console(serverID); err == nil {
				cs.Append("SYSTEM", "Checking online drive for latest world before starting…")
			}
			return syncMgr.AutoPullOnAppOpen(serverID)
		},
		OnAppClosed: func(serverID, appName string) {
			if cs, err := serverMgr.Console(serverID); err == nil {
				cs.Append("SYSTEM", fmt.Sprintf("%s closed — saving & pushing world if Cloud Sync is enabled…", appName))
			}
			_ = syncMgr.AutoPushOnAppClose(serverID)
		},
		Start: func(serverID, reason string) error {
			if cs, err := serverMgr.Console(serverID); err == nil {
				cs.Append("SYSTEM", "Auto-launch triggered: "+reason)
			}
			return serverMgr.Start(serverID)
		},
	}, notifier)
	if err != nil {
		log.Fatalf("Failed to load auto-launch rules: %v", err)
	}
	autoMgr.Start()

	stopTray := func() {}
	var httpSrv *http.Server
	updateMgr := updater.NewManager(config.RepoOwner, config.RepoName, config.AppVersion, notifier, func() {
		syncMgr.StopHeartbeat()
		autoMgr.Stop()
		playitMgr.Stop()
		serverMgr.ShutdownAll(20 * time.Second)
		stopTray()
		if httpSrv != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = httpSrv.Shutdown(ctx)
		}
	})

	handler, err := web.NewHandler(paths, javaMgr, cat, serverMgr, autoMgr, notifier, updateMgr, upnpMgr, playitMgr, syncMgr)
	if err != nil {
		log.Fatalf("Failed to initialize web dashboard: %v", err)
	}

	ln, actualPort, err := listenWithFallback(*host, *port)
	if err != nil {
		log.Fatalf("Failed to start HTTP server: %v", err)
	}
	updateMgr.SetListenPort(actualPort)

	url := fmt.Sprintf("http://%s:%d", displayHost(*host), actualPort)
	httpSrv = &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	fmt.Println("====================================================")
	fmt.Printf("  MineHost v%s is running!\n", config.AppVersion)
	fmt.Printf("  App URL   : %s\n", url)
	fmt.Printf("  Data Dir  : %s\n", paths.DataDir)
	fmt.Println("  Press Ctrl+C to stop MineHost and running servers.")
	fmt.Println("====================================================")

	if !*noBrowser {
		go func() {
			time.Sleep(250 * time.Millisecond)
			_ = web.OpenAppWindow(url, *appMode)
		}()
	}

	go func() {
		if err := httpSrv.Serve(ln); err != nil && err != http.ErrServerClosed {
			log.Fatalf("HTTP server error: %v", err)
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)

	if *enableTray {
		pngBytes, icoBytes := web.EmbeddedIcon()
		stopTray = tray.Start(tray.Options{
			Tooltip: fmt.Sprintf("MineHost v%s — Running in Background", config.AppVersion),
			IconDir: paths.DataDir,
			IconICO: icoBytes,
			IconPNG: pngBytes,
			OnOpen: func() {
				_ = web.OpenAppWindow(url, *appMode)
			},
			OnQuit: func() {
				sigCh <- os.Interrupt
			},
		})
	}
	<-sigCh
	stopTray()

	fmt.Println("\nShutting down MineHost and saving running servers…")
	syncMgr.StopHeartbeat()
	autoMgr.Stop()
	playitMgr.Stop()
	serverMgr.ShutdownAll(30 * time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(ctx)
}

func listenWithFallback(host string, preferredPort int) (net.Listener, int, error) {
	if preferredPort > 0 {
		for p := preferredPort; p < preferredPort+15 && p <= 65535; p++ {
			ln, err := net.Listen("tcp", fmt.Sprintf("%s:%d", host, p))
			if err == nil {
				return ln, p, nil
			}
		}
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("%s:0", host))
	if err != nil {
		return nil, 0, err
	}
	return ln, ln.Addr().(*net.TCPAddr).Port, nil
}

func displayHost(host string) string {
	if host == "" || host == "0.0.0.0" || host == "::" {
		return "127.0.0.1"
	}
	return host
}
