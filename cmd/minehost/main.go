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
	"syscall"
	"time"

	"minehost/internal/catalog"
	"minehost/internal/config"
	"minehost/internal/java"
	"minehost/internal/server"
	"minehost/internal/web"
)

func main() {
	host := flag.String("host", "127.0.0.1", "Interface to bind the dashboard HTTP server to")
	port := flag.Int("port", 8080, "Port for the MineHost web dashboard (auto-picks another if busy)")
	dataDir := flag.String("data-dir", "", "Custom directory to store servers, Java runtimes, and config")
	noBrowser := flag.Bool("no-browser", false, "Do not automatically open the web dashboard in a browser")
	showVersion := flag.Bool("version", false, "Print version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Printf("MineHost %s\n", config.AppVersion)
		return
	}

	paths, err := config.NewPaths(*dataDir)
	if err != nil {
		log.Fatalf("Failed to initialize data directory: %v", err)
	}

	javaMgr := java.NewManager(paths.JavaDir)
	cat := catalog.NewService()
	serverMgr, err := server.NewManager(paths, javaMgr, cat)
	if err != nil {
		log.Fatalf("Failed to load servers: %v", err)
	}

	handler, err := web.NewHandler(paths, javaMgr, cat, serverMgr)
	if err != nil {
		log.Fatalf("Failed to initialize web dashboard: %v", err)
	}

	ln, actualPort, err := listenWithFallback(*host, *port)
	if err != nil {
		log.Fatalf("Failed to start HTTP server: %v", err)
	}

	url := fmt.Sprintf("http://%s:%d", displayHost(*host), actualPort)
	httpSrv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	fmt.Println("====================================================")
	fmt.Printf("  MineHost v%s is running!\n", config.AppVersion)
	fmt.Printf("  Dashboard : %s\n", url)
	fmt.Printf("  Data Dir  : %s\n", paths.DataDir)
	fmt.Println("  Press Ctrl+C to stop MineHost and running servers.")
	fmt.Println("====================================================")

	if !*noBrowser {
		go func() {
			time.Sleep(250 * time.Millisecond)
			_ = web.OpenBrowser(url)
		}()
	}

	go func() {
		if err := httpSrv.Serve(ln); err != nil && err != http.ErrServerClosed {
			log.Fatalf("HTTP server error: %v", err)
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	<-sigCh

	fmt.Println("\nShutting down MineHost and saving running servers…")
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
