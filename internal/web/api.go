package web

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"minehost/internal/apps"
	"minehost/internal/autolaunch"
	"minehost/internal/catalog"
	"minehost/internal/config"
	"minehost/internal/download"
	"minehost/internal/java"
	"minehost/internal/network"
	"minehost/internal/notify"
	"minehost/internal/server"
	"minehost/internal/updater"
	"minehost/internal/worldsync"
)

//go:embed dist/*
var staticFS embed.FS

type javaInstallState struct {
	Active     bool   `json:"active"`
	Major      int    `json:"major"`
	Phase      string `json:"phase"`
	Downloaded int64  `json:"downloaded"`
	Total      int64  `json:"total"`
	Error      string `json:"error,omitempty"`
}

// Handler wires MineHost's REST API, SSE console stream, and embedded web dashboard.
type Handler struct {
	paths         *config.Paths
	javaMgr       *java.Manager
	catalog       *catalog.Service
	serverMgr     *server.Manager
	autoLaunchMgr *autolaunch.Manager
	notifier      *notify.Center
	updateMgr     *updater.Manager
	upnpMgr       *network.UPnPManager
	playitMgr     *network.PlayitManager
	syncMgr       *worldsync.Manager
	mux           *http.ServeMux

	javaMu    sync.Mutex
	javaState javaInstallState
}

// NewHandler builds an http.Handler serving both the embedded dashboard and JSON API.
func NewHandler(
	paths *config.Paths,
	javaMgr *java.Manager,
	cat *catalog.Service,
	mgr *server.Manager,
	autoMgr *autolaunch.Manager,
	notifier *notify.Center,
	updateMgr *updater.Manager,
	upnpMgr *network.UPnPManager,
	playitMgr *network.PlayitManager,
	syncMgr *worldsync.Manager,
) (http.Handler, error) {
	h := &Handler{
		paths:         paths,
		javaMgr:       javaMgr,
		catalog:       cat,
		serverMgr:     mgr,
		autoLaunchMgr: autoMgr,
		notifier:      notifier,
		updateMgr:     updateMgr,
		upnpMgr:       upnpMgr,
		playitMgr:     playitMgr,
		syncMgr:       syncMgr,
		mux:           http.NewServeMux(),
	}

	h.mux.HandleFunc("GET /api/info", h.handleInfo)
	h.mux.HandleFunc("GET /api/internet/status", h.handleInternetStatus)
	h.mux.HandleFunc("POST /api/internet/upnp/open", h.handleUPnPOpen)
	h.mux.HandleFunc("POST /api/internet/upnp/close", h.handleUPnPClose)
	h.mux.HandleFunc("POST /api/internet/playit/install", h.handlePlayitInstall)
	h.mux.HandleFunc("POST /api/internet/playit/start", h.handlePlayitStart)
	h.mux.HandleFunc("POST /api/internet/playit/stop", h.handlePlayitStop)
	h.mux.HandleFunc("GET /api/update/status", h.handleUpdateStatus)
	h.mux.HandleFunc("POST /api/update/check", h.handleUpdateCheck)
	h.mux.HandleFunc("POST /api/update/install", h.handleUpdateInstall)
	h.mux.HandleFunc("GET /api/network/public-ip", h.handlePublicIP)
	h.mux.HandleFunc("POST /api/app/install-shortcut", h.handleInstallShortcut)
	h.mux.HandleFunc("GET /api/notifications", h.handleNotifications)
	h.mux.HandleFunc("GET /api/apps", h.handleAppsList)

	h.mux.HandleFunc("GET /api/autolaunch", h.handleAutoLaunchList)
	h.mux.HandleFunc("POST /api/autolaunch", h.handleAutoLaunchCreate)
	h.mux.HandleFunc("DELETE /api/autolaunch/{id}", h.handleAutoLaunchDelete)
	h.mux.HandleFunc("POST /api/autolaunch/{id}/toggle", h.handleAutoLaunchToggle)
	h.mux.HandleFunc("POST /api/autolaunch/{id}/launch", h.handleAutoLaunchLaunch)
	h.mux.HandleFunc("GET /api/autolaunch/login", h.handleLoginAutostartGet)
	h.mux.HandleFunc("PUT /api/autolaunch/login", h.handleLoginAutostartPut)

	h.mux.HandleFunc("GET /api/catalog/versions", h.handleCatalogVersions)
	h.mux.HandleFunc("GET /api/java", h.handleJavaList)
	h.mux.HandleFunc("POST /api/java/install", h.handleJavaInstall)
	h.mux.HandleFunc("DELETE /api/java/{major}", h.handleJavaDelete)

	h.mux.HandleFunc("GET /api/servers", h.handleServersList)
	h.mux.HandleFunc("POST /api/servers", h.handleServersCreate)
	h.mux.HandleFunc("GET /api/servers/{id}", h.handleServerGet)
	h.mux.HandleFunc("PUT /api/servers/{id}", h.handleServerUpdate)
	h.mux.HandleFunc("DELETE /api/servers/{id}", h.handleServerDelete)
	h.mux.HandleFunc("POST /api/servers/{id}/eula", h.handleServerEULA)
	h.mux.HandleFunc("POST /api/servers/{id}/start", h.handleServerStart)
	h.mux.HandleFunc("POST /api/servers/{id}/stop", h.handleServerStop)
	h.mux.HandleFunc("POST /api/servers/{id}/restart", h.handleServerRestart)
	h.mux.HandleFunc("POST /api/servers/{id}/kill", h.handleServerKill)
	h.mux.HandleFunc("POST /api/servers/{id}/command", h.handleServerCommand)
	h.mux.HandleFunc("POST /api/servers/{id}/open-folder", h.handleServerOpenFolder)
	h.mux.HandleFunc("GET /api/servers/{id}/properties", h.handlePropertiesGet)
	h.mux.HandleFunc("PUT /api/servers/{id}/properties", h.handlePropertiesPut)
	h.mux.HandleFunc("GET /api/servers/{id}/players", h.handlePlayersGet)
	h.mux.HandleFunc("POST /api/servers/{id}/players/{action}", h.handlePlayerAction)
	h.mux.HandleFunc("PUT /api/servers/{id}/verification", h.handleVerificationPut)
	h.mux.HandleFunc("POST /api/servers/{id}/fix-auth", h.handleServerFixAuth)
	h.mux.HandleFunc("GET /api/servers/{id}/sync", h.handleSyncGet)
	h.mux.HandleFunc("PUT /api/servers/{id}/sync", h.handleSyncPut)
	h.mux.HandleFunc("POST /api/servers/{id}/sync/push", h.handleSyncPush)
	h.mux.HandleFunc("POST /api/servers/{id}/sync/backup-now", h.handleSyncBackupNow)
	h.mux.HandleFunc("POST /api/servers/{id}/sync/pull", h.handleSyncPull)
	h.mux.HandleFunc("POST /api/servers/{id}/sync/test", h.handleSyncTest)
	h.mux.HandleFunc("POST /api/sync/test", h.handleSyncTestGlobal)
	h.mux.HandleFunc("POST /api/servers/{id}/sync/invite", h.handleSyncInvite)
	h.mux.HandleFunc("POST /api/servers/{id}/sync/heartbeat", h.handleSyncHeartbeat)
	h.mux.HandleFunc("POST /api/servers/{id}/snapshot", h.handleServerSnapshot)
	h.mux.HandleFunc("GET /api/servers/{id}/snapshots", h.handleServerSnapshotsList)
	h.mux.HandleFunc("POST /api/servers/{id}/snapshots/restore", h.handleServerSnapshotRestore)
	h.mux.HandleFunc("DELETE /api/servers/{id}/snapshots/{name}", h.handleServerSnapshotDelete)
	h.mux.HandleFunc("GET /api/servers/{id}/icon", h.handleServerIconGet)
	h.mux.HandleFunc("POST /api/servers/{id}/icon", h.handleServerIconUpload)
	h.mux.HandleFunc("DELETE /api/servers/{id}/icon", h.handleServerIconDelete)
	h.mux.HandleFunc("GET /api/servers/{id}/logs/download", h.handleLogsDownload)
	h.mux.HandleFunc("POST /api/servers/{id}/sync/members/{machineId}/role", h.handleSyncMemberRole)
	h.mux.HandleFunc("GET /api/servers/{id}/sync/export", h.handleSyncExport)
	h.mux.HandleFunc("POST /api/servers/{id}/sync/import", h.handleSyncImport)
	h.mux.HandleFunc("GET /api/worlds/local", h.handleLocalWorldsList)
	h.mux.HandleFunc("POST /api/servers/{id}/worlds/import-local", h.handleLocalWorldImport)
	h.mux.HandleFunc("POST /api/invites/preview", h.handleInvitePreview)
	h.mux.HandleFunc("POST /api/invites/accept", h.handleInviteAccept)
	h.mux.HandleFunc("GET /api/servers/{id}/logs/stream", h.handleLogsStream)

	distSub, err := fs.Sub(staticFS, "dist")
	if err != nil {
		return nil, err
	}
	fileServer := http.FileServer(http.FS(distSub))
	h.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeError(w, http.StatusNotFound, "API endpoint not found")
			return
		}
		// Prevent stale cached HTML/JS/CSS after an in-app auto-update restart.
		if r.URL.Path == "/" || strings.HasSuffix(r.URL.Path, ".html") || strings.HasSuffix(r.URL.Path, ".js") || strings.HasSuffix(r.URL.Path, ".css") {
			w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
			w.Header().Set("Pragma", "no-cache")
		}
		fileServer.ServeHTTP(w, r)
	})

	return h.withSecurityHeaders(h.mux), nil
}

func (h *Handler) withSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		// Block cross-site state-changing requests from arbitrary web pages.
		if strings.HasPrefix(r.URL.Path, "/api/") && r.Method != http.MethodGet && r.Method != http.MethodHead {
			if origin := r.Header.Get("Origin"); origin != "" {
				expected := "http://" + r.Host
				expectedHTTPS := "https://" + r.Host
				if origin != expected && origin != expectedHTTPS {
					writeError(w, http.StatusForbidden, "cross-origin API request rejected")
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func (h *Handler) handleInfo(w http.ResponseWriter, r *http.Request) {
	exePath := ""
	if h.updateMgr != nil {
		exePath = h.updateMgr.Status().ExePath
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"version":    config.AppVersion,
		"os":         runtime.GOOS,
		"arch":       runtime.GOARCH,
		"exePath":    exePath,
		"dataDir":    h.paths.DataDir,
		"serversDir": h.paths.ServersDir,
		"javaDir":    h.paths.JavaDir,
		"localIps":   server.LocalIPv4Addresses(),
	})
}

func (h *Handler) handleUpdateStatus(w http.ResponseWriter, r *http.Request) {
	if h.updateMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "updater unavailable")
		return
	}
	writeJSON(w, http.StatusOK, h.updateMgr.Status())
}

func (h *Handler) handleUpdateCheck(w http.ResponseWriter, r *http.Request) {
	if h.updateMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "updater unavailable")
		return
	}
	st, err := h.updateMgr.Check(r.Context())
	if err != nil {
		writeJSON(w, http.StatusBadGateway, st)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (h *Handler) handleUpdateInstall(w http.ResponseWriter, r *http.Request) {
	if h.updateMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "updater unavailable")
		return
	}
	st, err := h.updateMgr.StartInstall()
	if err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, st)
}

func (h *Handler) handlePublicIP(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.ipify.org", nil)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	req.Header.Set("User-Agent", config.UserAgent)
	resp, err := download.Client.Do(req)
	if err != nil {
		writeError(w, http.StatusBadGateway, "could not reach public IP service")
		return
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64))
	ipStr := strings.TrimSpace(string(body))
	if net.ParseIP(ipStr) == nil {
		writeError(w, http.StatusBadGateway, "unexpected public IP response")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"ip": ipStr})
}

func (h *Handler) handleInternetStatus(w http.ResponseWriter, r *http.Request) {
	var upnpSt network.UPnPStatus
	var playitSt network.PlayitStatus
	if h.upnpMgr != nil {
		upnpSt = h.upnpMgr.Status()
	}
	if h.playitMgr != nil {
		playitSt = h.playitMgr.Status()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"upnp":   upnpSt,
		"playit": playitSt,
	})
}

func (h *Handler) handleUPnPOpen(w http.ResponseWriter, r *http.Request) {
	if h.upnpMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "UPnP unavailable")
		return
	}
	var body struct {
		Port int    `json:"port"`
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	st, err := h.upnpMgr.OpenPort(r.Context(), body.Port, body.Name)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error(), "upnp": st})
		return
	}
	if h.notifier != nil {
		h.notifier.Emit("success", "UPnP Port Opened", fmt.Sprintf("Port %d forwarded (%s)", st.Port, st.Address), "")
	}
	writeJSON(w, http.StatusOK, map[string]any{"upnp": st})
}

func (h *Handler) handleUPnPClose(w http.ResponseWriter, r *http.Request) {
	if h.upnpMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "UPnP unavailable")
		return
	}
	var body struct {
		Port int `json:"port"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	st, err := h.upnpMgr.ClosePort(r.Context(), body.Port)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error(), "upnp": st})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"upnp": st})
}

func (h *Handler) handlePlayitInstall(w http.ResponseWriter, r *http.Request) {
	if h.playitMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "playit.gg unavailable")
		return
	}
	if err := h.playitMgr.Install(); err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"playit": h.playitMgr.Status()})
}

func (h *Handler) handlePlayitStart(w http.ResponseWriter, r *http.Request) {
	if h.playitMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "playit.gg unavailable")
		return
	}
	if err := h.playitMgr.Start(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"playit": h.playitMgr.Status()})
}

func (h *Handler) handlePlayitStop(w http.ResponseWriter, r *http.Request) {
	if h.playitMgr != nil {
		h.playitMgr.Stop()
	}
	writeJSON(w, http.StatusOK, map[string]any{"playit": h.playitMgr.Status()})
}

func (h *Handler) handleInstallShortcut(w http.ResponseWriter, r *http.Request) {
	location, err := InstallDesktopShortcut()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if h.notifier != nil {
		h.notifier.Emit("success", "Desktop Shortcut Created", fmt.Sprintf("Installed MineHost launcher at %s", location), "")
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "installed", "location": location})
}

func (h *Handler) handleNotifications(w http.ResponseWriter, r *http.Request) {
	if h.notifier == nil {
		writeJSON(w, http.StatusOK, map[string]any{"events": []notify.Event{}})
		return
	}
	afterStr := r.URL.Query().Get("after")
	if afterStr != "" {
		afterID, err := strconv.ParseInt(afterStr, 10, 64)
		if err == nil {
			writeJSON(w, http.StatusOK, map[string]any{"events": h.notifier.Since(afterID)})
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": h.notifier.Latest(30)})
}

func (h *Handler) handleAppsList(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"apps": apps.DiscoverInstalled()})
}

func (h *Handler) handleAutoLaunchList(w http.ResponseWriter, r *http.Request) {
	var rules []autolaunch.RuleView
	if h.autoLaunchMgr != nil {
		rules = h.autoLaunchMgr.List()
	} else {
		rules = []autolaunch.RuleView{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"rules":          rules,
		"loginAutostart": autolaunch.GetLoginAutostart(),
	})
}

func (h *Handler) handleAutoLaunchCreate(w http.ResponseWriter, r *http.Request) {
	if h.autoLaunchMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "auto-launch manager unavailable")
		return
	}
	var req autolaunch.Rule
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	rv, err := h.autoLaunchMgr.Add(req)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if h.notifier != nil {
		desc := fmt.Sprintf("Auto-launch enabled for %s", rv.ServerName)
		if rv.Mode == autolaunch.ModeApp {
			desc = fmt.Sprintf("Will start %s when %s opens", rv.ServerName, rv.AppName)
		} else if rv.Mode == autolaunch.ModeAddress {
			desc = fmt.Sprintf("Will start %s when Minecraft joins %s", rv.ServerName, rv.Address)
		}
		h.notifier.Emit("info", "Auto-Launch Saved", desc, rv.ServerID)
	}
	writeJSON(w, http.StatusCreated, rv)
}

func (h *Handler) handleAutoLaunchDelete(w http.ResponseWriter, r *http.Request) {
	if h.autoLaunchMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "auto-launch manager unavailable")
		return
	}
	if err := h.autoLaunchMgr.Delete(r.PathValue("id")); err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (h *Handler) handleAutoLaunchToggle(w http.ResponseWriter, r *http.Request) {
	if h.autoLaunchMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "auto-launch manager unavailable")
		return
	}
	var body struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if err := h.autoLaunchMgr.Toggle(r.PathValue("id"), body.Enabled); err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "updated"})
}

func (h *Handler) handleAutoLaunchLaunch(w http.ResponseWriter, r *http.Request) {
	if h.autoLaunchMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "auto-launch manager unavailable")
		return
	}
	if err := h.autoLaunchMgr.LaunchBoth(r.PathValue("id")); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "launched"})
}

func (h *Handler) handleLoginAutostartGet(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]bool{"enabled": autolaunch.GetLoginAutostart()})
}

func (h *Handler) handleLoginAutostartPut(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if err := autolaunch.SetLoginAutostart(body.Enabled); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"enabled": body.Enabled})
}

func (h *Handler) handleCatalogVersions(w http.ResponseWriter, r *http.Request) {
	serverType := catalog.ServerType(strings.ToLower(r.URL.Query().Get("type")))
	if serverType == "" {
		serverType = catalog.TypePaper
	}
	snapshots := r.URL.Query().Get("snapshots") == "true"
	versions, err := h.catalog.ListVersions(r.Context(), serverType, snapshots)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"type":     serverType,
		"versions": versions,
	})
}

func (h *Handler) handleJavaList(w http.ResponseWriter, r *http.Request) {
	h.javaMu.Lock()
	state := h.javaState
	h.javaMu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"runtimes":  h.javaMgr.List(),
		"install":   state,
		"supported": []int{25, 21, 17, 11, 8},
	})
}

func (h *Handler) handleJavaInstall(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Major int `json:"major"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if body.Major < 8 || body.Major > 30 {
		writeError(w, http.StatusBadRequest, "unsupported Java major version")
		return
	}

	h.javaMu.Lock()
	if h.javaState.Active {
		h.javaMu.Unlock()
		writeError(w, http.StatusConflict, "another Java installation is already in progress")
		return
	}
	h.javaState = javaInstallState{
		Active: true,
		Major:  body.Major,
		Phase:  fmt.Sprintf("Starting Java %d download…", body.Major),
		Total:  -1,
	}
	h.javaMu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		defer cancel()
		_, err := h.javaMgr.InstallExplicit(ctx, body.Major, func(phase string, got, total int64) {
			h.javaMu.Lock()
			h.javaState.Phase = phase
			h.javaState.Downloaded = got
			h.javaState.Total = total
			h.javaMu.Unlock()
		})
		h.javaMu.Lock()
		h.javaState.Active = false
		if err != nil {
			h.javaState.Error = err.Error()
			h.javaState.Phase = ""
		} else {
			h.javaState.Error = ""
			h.javaState.Phase = fmt.Sprintf("Java %d installed", body.Major)
		}
		h.javaMu.Unlock()
	}()

	writeJSON(w, http.StatusAccepted, map[string]string{"status": "started"})
}

func (h *Handler) handleJavaDelete(w http.ResponseWriter, r *http.Request) {
	major, err := strconv.Atoi(r.PathValue("major"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid Java major version")
		return
	}
	if err := h.javaMgr.Remove(major); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "removed"})
}

func (h *Handler) handleServersList(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"servers": h.serverMgr.List()})
}

func (h *Handler) handleServersCreate(w http.ResponseWriter, r *http.Request) {
	var req server.CreateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	view, err := h.serverMgr.Create(req)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, view)
}

func (h *Handler) handleServerGet(w http.ResponseWriter, r *http.Request) {
	view, err := h.serverMgr.Get(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (h *Handler) handleServerUpdate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name            string `json:"name"`
		MemoryMB        int    `json:"memoryMB"`
		Port            int    `json:"port"`
		ExtraJVMArgs    string `json:"extraJvmArgs"`
		AutoRestartTime string `json:"autoRestartTime"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	id := r.PathValue("id")
	view, err := h.serverMgr.UpdateConfig(id, body.Name, body.MemoryMB, body.Port, body.ExtraJVMArgs, body.AutoRestartTime)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if h.autoLaunchMgr != nil && view.Port > 0 {
		h.autoLaunchMgr.SyncServerPort(id, view.Port)
	}
	writeJSON(w, http.StatusOK, view)
}

func (h *Handler) handleServerDelete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	force := r.URL.Query().Get("force") == "true"
	if h.autoLaunchMgr != nil {
		// Release any listening port before removing server files.
		h.autoLaunchMgr.RemoveByServer(id)
	}
	if h.syncMgr != nil {
		h.syncMgr.RemoveServer(id)
	}
	freed, err := h.serverMgr.Delete(id, force)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "deleted", "freedBytes": freed})
}

func (h *Handler) handleServerEULA(w http.ResponseWriter, r *http.Request) {
	if err := h.serverMgr.AcceptEULA(r.PathValue("id")); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "accepted"})
}

func (h *Handler) handleServerStart(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if h.autoLaunchMgr != nil {
		// Release any wake-on-join listener holding the server's port before starting Java.
		h.autoLaunchMgr.ReleaseListenersForServer(id)
	}
	if err := h.serverMgr.Start(id); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "starting"})
}

func (h *Handler) handleServerStop(w http.ResponseWriter, r *http.Request) {
	if err := h.serverMgr.Stop(r.PathValue("id")); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "stopping"})
}

func (h *Handler) handleServerRestart(w http.ResponseWriter, r *http.Request) {
	if err := h.serverMgr.Restart(r.PathValue("id")); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "restarting"})
}

func (h *Handler) handleServerKill(w http.ResponseWriter, r *http.Request) {
	if err := h.serverMgr.Kill(r.PathValue("id")); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "killed"})
}

func (h *Handler) handleServerCommand(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Command string `json:"command"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if err := h.serverMgr.SendCommand(r.PathValue("id"), body.Command); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "sent"})
}

func (h *Handler) handleServerOpenFolder(w http.ResponseWriter, r *http.Request) {
	view, err := h.serverMgr.Get(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	targetDir := view.Dir
	switch r.URL.Query().Get("target") {
	case "world":
		targetDir = view.WorldDir
	case "autosaves":
		targetDir = view.SnapshotsDir
	}
	_ = os.MkdirAll(targetDir, 0o755)
	if err := OpenFolder(targetDir); err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("open folder: %v", err))
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "opened", "dir": targetDir})
}

func (h *Handler) handleServerSnapshot(w http.ResponseWriter, r *http.Request) {
	if h.syncMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "snapshot manager unavailable")
		return
	}
	id := r.PathValue("id")
	if h.serverMgr.IsRunning(id) {
		_ = h.serverMgr.SendCommand(id, "save-all")
		time.Sleep(800 * time.Millisecond)
	}
	path, size, err := h.syncMgr.CreateLocalSnapshot(id)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if h.notifier != nil {
		h.notifier.Emit("success", "Snapshot Saved", fmt.Sprintf("Saved %s (%.1f MB) in .minehost-autosaves/", filepath.Base(path), float64(size)/(1024*1024)), id)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"file":      filepath.Base(path),
		"path":      path,
		"sizeBytes": size,
	})
}

func (h *Handler) handleServerSnapshotsList(w http.ResponseWriter, r *http.Request) {
	if h.syncMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "snapshot manager unavailable")
		return
	}
	snaps, err := h.syncMgr.ListLocalSnapshots(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"snapshots": snaps})
}

func (h *Handler) handleServerSnapshotRestore(w http.ResponseWriter, r *http.Request) {
	if h.syncMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "snapshot manager unavailable")
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if err := h.syncMgr.RestoreLocalSnapshot(r.PathValue("id"), req.Name); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "restored", "name": req.Name})
}

func (h *Handler) handleServerSnapshotDelete(w http.ResponseWriter, r *http.Request) {
	if h.syncMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "snapshot manager unavailable")
		return
	}
	if err := h.syncMgr.DeleteLocalSnapshot(r.PathValue("id"), r.PathValue("name")); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (h *Handler) handleServerIconGet(w http.ResponseWriter, r *http.Request) {
	dir := h.serverMgr.Dir(r.PathValue("id"))
	if dir == "" {
		writeError(w, http.StatusNotFound, "server not found")
		return
	}
	iconPath := filepath.Join(dir, "server-icon.png")
	if _, err := os.Stat(iconPath); err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "image/png")
	http.ServeFile(w, r, iconPath)
}

func (h *Handler) handleServerIconUpload(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	dir := h.serverMgr.Dir(id)
	if dir == "" {
		writeError(w, http.StatusNotFound, "server not found")
		return
	}
	if err := r.ParseMultipartForm(10 << 20); err != nil {
		writeError(w, http.StatusBadRequest, "invalid image upload form")
		return
	}
	file, _, err := r.FormFile("icon")
	if err != nil {
		writeError(w, http.StatusBadRequest, "missing 'icon' image file")
		return
	}
	defer file.Close()
	if err := server.SaveServerIcon(dir, file); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if h.notifier != nil {
		h.notifier.Emit("success", "Server Icon Updated", "Saved 64×64 server-icon.png (restart server to show in Minecraft).", id)
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "saved"})
}

func (h *Handler) handleServerIconDelete(w http.ResponseWriter, r *http.Request) {
	dir := h.serverMgr.Dir(r.PathValue("id"))
	if dir == "" {
		writeError(w, http.StatusNotFound, "server not found")
		return
	}
	if err := os.Remove(filepath.Join(dir, "server-icon.png")); err != nil && !os.IsNotExist(err) {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (h *Handler) handleLogsDownload(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	console, err := h.serverMgr.Console(id)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	entries := console.Snapshot()
	var b strings.Builder
	for _, e := range entries {
		fmt.Fprintf(&b, "[%s] [%s] %s\n", e.Timestamp, e.Level, e.Line)
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s-console.log"`, id))
	_, _ = io.WriteString(w, b.String())
}

func (h *Handler) handlePropertiesGet(w http.ResponseWriter, r *http.Request) {
	props, err := h.serverMgr.ReadProperties(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"properties": props})
}

func (h *Handler) handlePropertiesPut(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Properties map[string]string `json:"properties"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	id := r.PathValue("id")
	if err := h.serverMgr.WriteProperties(id, body.Properties); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if h.autoLaunchMgr != nil {
		if ps, ok := body.Properties["server-port"]; ok {
			if p, err := strconv.Atoi(strings.TrimSpace(ps)); err == nil && p >= 1024 && p <= 65535 {
				h.autoLaunchMgr.SyncServerPort(id, p)
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "saved"})
}

func (h *Handler) handlePlayersGet(w http.ResponseWriter, r *http.Request) {
	info, err := h.serverMgr.ReadVerification(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (h *Handler) handlePlayerAction(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username string `json:"username"`
		Reason   string `json:"reason"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	info, err := h.serverMgr.PlayerAction(r.PathValue("id"), r.PathValue("action"), body.Username, body.Reason)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (h *Handler) handleVerificationPut(w http.ResponseWriter, r *http.Request) {
	var body struct {
		OnlineMode           *bool `json:"onlineMode"`
		WhitelistEnabled     *bool `json:"whitelistEnabled"`
		EnforceSecureProfile *bool `json:"enforceSecureProfile"`
		Restart              bool  `json:"restart"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	id := r.PathValue("id")
	if err := h.serverMgr.UpdateVerification(id, body.OnlineMode, body.WhitelistEnabled, body.EnforceSecureProfile); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.Restart && h.serverMgr.IsRunning(id) {
		_ = h.serverMgr.Restart(id)
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "saved"})
}

func (h *Handler) handleServerFixAuth(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := h.serverMgr.SwitchOfflineAndRestart(id); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if h.notifier != nil {
		h.notifier.Emit("info", "Switching to Offline Mode", "Set online-mode=false & enforce-secure-profile=false and restarting server…", id)
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "restarting"})
}

func (h *Handler) handleSyncGet(w http.ResponseWriter, r *http.Request) {
	if h.syncMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "world sync unavailable")
		return
	}
	check := r.URL.Query().Get("remote") != "false"
	writeJSON(w, http.StatusOK, h.syncMgr.GetView(r.Context(), r.PathValue("id"), check))
}

func (h *Handler) handleSyncPut(w http.ResponseWriter, r *http.Request) {
	if h.syncMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "world sync unavailable")
		return
	}
	var cfg worldsync.Config
	if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	view, err := h.syncMgr.SaveConfig(r.PathValue("id"), cfg)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (h *Handler) handleSyncPush(w http.ResponseWriter, r *http.Request) {
	if h.syncMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "world sync unavailable")
		return
	}
	id := r.PathValue("id")
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		_, _ = h.syncMgr.ReleaseAndPush(ctx, id, "manual release")
	}()
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "pushing"})
}

func (h *Handler) handleSyncBackupNow(w http.ResponseWriter, r *http.Request) {
	if h.syncMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "world sync unavailable")
		return
	}
	id := r.PathValue("id")
	if h.serverMgr.IsRunning(id) {
		_ = h.serverMgr.SendCommand(id, "save-all")
		time.Sleep(600 * time.Millisecond)
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		if err := h.syncMgr.BackgroundCloudBackup(ctx, id); err != nil {
			if h.notifier != nil {
				h.notifier.Emit("error", "Cloud Backup Failed", err.Error(), id)
			}
		} else if h.notifier != nil {
			h.notifier.Emit("success", "Cloud Backup Saved", "World snapshot uploaded to cloud successfully!", id)
		}
	}()
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "backing_up"})
}

func (h *Handler) handleSyncPull(w http.ResponseWriter, r *http.Request) {
	if h.syncMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "world sync unavailable")
		return
	}
	var body struct {
		Force bool `json:"force"`
		Start bool `json:"start"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	id := r.PathValue("id")
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		_, _, err := h.syncMgr.PullAndClaim(ctx, id, body.Force)
		if err == nil && body.Start {
			_ = h.serverMgr.Start(id)
		}
	}()
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "pulling"})
}

func (h *Handler) handleSyncTest(w http.ResponseWriter, r *http.Request) {
	if h.syncMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "world sync unavailable")
		return
	}
	var cfg worldsync.Config
	var override *worldsync.Config
	if err := json.NewDecoder(r.Body).Decode(&cfg); err == nil && cfg.Provider != "" {
		override = &cfg
	}
	if err := h.syncMgr.TestConnection(r.Context(), r.PathValue("id"), override); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "message": "Connection successful! Read & write verified."})
}

func (h *Handler) handleSyncTestGlobal(w http.ResponseWriter, r *http.Request) {
	var cfg worldsync.Config
	if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if err := worldsync.TestProviderConfig(r.Context(), cfg); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "message": "Cloud connected! Read & write verified."})
}

func (h *Handler) handleSyncInvite(w http.ResponseWriter, r *http.Request) {
	if h.syncMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "world sync unavailable")
		return
	}
	id := r.PathValue("id")
	srv, err := h.serverMgr.Get(id)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	var req struct {
		Role           worldsync.MemberRole `json:"role"`
		FriendUsername string               `json:"friendUsername"`
		PIN            string               `json:"pin"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	props, _ := h.serverMgr.ReadProperties(id)
	motd := props["motd"]
	code, err := h.syncMgr.CreateInvite(id, req.Role, req.FriendUsername, req.PIN, srv.Port, srv.MemoryMB, motd, srv.OnlineMode)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"code":         code,
		"pinProtected": strings.TrimSpace(req.PIN) != "",
		"role":         req.Role,
	})
}

func (h *Handler) handleSyncHeartbeat(w http.ResponseWriter, r *http.Request) {
	if h.syncMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "world sync unavailable")
		return
	}
	id := r.PathValue("id")
	_ = h.syncMgr.Heartbeat(r.Context(), id)
	writeJSON(w, http.StatusOK, h.syncMgr.GetView(r.Context(), id, true))
}

func (h *Handler) handleSyncMemberRole(w http.ResponseWriter, r *http.Request) {
	if h.syncMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "world sync unavailable")
		return
	}
	var req struct {
		Role worldsync.MemberRole `json:"role"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	view, err := h.syncMgr.SetMemberRole(r.Context(), r.PathValue("id"), r.PathValue("machineId"), req.Role)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (h *Handler) handleInvitePreview(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Code string `json:"code"`
		PIN  string `json:"pin"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	pinProt := worldsync.IsPINProtected(req.Code)
	inv, err := worldsync.DecodeInvite(req.Code, req.PIN)
	if err != nil {
		status := http.StatusBadRequest
		if err == worldsync.ErrInviteNeedsPIN || err == worldsync.ErrInviteInvalidPIN {
			status = http.StatusUnauthorized
		}
		writeJSON(w, status, map[string]any{
			"error":        err.Error(),
			"pinProtected": pinProt,
		})
		return
	}
	writeJSON(w, http.StatusOK, inv.Preview(pinProt))
}

func (h *Handler) handleInviteAccept(w http.ResponseWriter, r *http.Request) {
	if h.syncMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "world sync unavailable")
		return
	}
	var req struct {
		Code              string `json:"code"`
		PIN               string `json:"pin"`
		HostName          string `json:"hostName"`
		MinecraftUsername string `json:"minecraftUsername"`
		PullNow           bool   `json:"pullNow"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	inv, err := worldsync.DecodeInvite(req.Code, req.PIN)
	if err != nil {
		status := http.StatusBadRequest
		if err == worldsync.ErrInviteNeedsPIN || err == worldsync.ErrInviteInvalidPIN {
			status = http.StatusUnauthorized
		}
		writeError(w, status, err.Error())
		return
	}
	onlineMode := inv.OnlineMode
	port := inv.Port
	if port < 1024 || port > 65535 {
		port = 25565
	}
	mem := inv.MemoryMB
	if mem < 1024 {
		mem = 2048
	}
	created, err := h.serverMgr.Create(server.CreateRequest{
		Name:         inv.ServerName,
		Type:         catalog.ServerType(inv.ServerType),
		MCVersion:    inv.MCVersion,
		MemoryMB:     mem,
		Port:         port,
		EULAAccepted: true,
		OnlineMode:   &onlineMode,
		MOTD:         inv.MOTD,
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if _, err := h.syncMgr.ApplyInviteToServer(r.Context(), created.ID, inv, req.HostName, req.MinecraftUsername); err != nil {
		writeError(w, http.StatusInternalServerError, "server created, but cloud sync setup failed: "+err.Error())
		return
	}
	if req.PullNow {
		go func(srvID string) {
			// Wait briefly for server.jar install to finish before pulling world zip.
			for i := 0; i < 60; i++ {
				time.Sleep(2 * time.Second)
				s, sErr := h.serverMgr.Get(srvID)
				if sErr != nil {
					return
				}
				if s.Status != server.StatusInstalling {
					break
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
			defer cancel()
			_, _, _ = h.syncMgr.PullAndClaim(ctx, srvID, false)
		}(created.ID)
	}
	if h.notifier != nil {
		h.notifier.Emit("success", "Joined Shared Server", fmt.Sprintf("%s configured automatically from %s's invite!", created.Name, inv.OwnerHostName), created.ID)
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"server": created,
		"role":   inv.GrantRole,
	})
}

func (h *Handler) handleSyncExport(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	dir := h.serverMgr.Dir(id)
	if dir == "" {
		writeError(w, http.StatusNotFound, "server not found")
		return
	}
	if h.serverMgr.IsRunning(id) {
		writeError(w, http.StatusConflict, "please stop the server before exporting the world zip")
		return
	}
	tmpZip := filepath.Join(h.paths.CacheDir, fmt.Sprintf("export-%s.zip", id))
	defer func() { _ = os.Remove(tmpZip) }()
	includeAddons := r.URL.Query().Get("addons") != "false"
	if _, err := worldsync.CreateBundleZip(dir, tmpZip, includeAddons); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.minehost-world.zip"`, id))
	http.ServeFile(w, r, tmpZip)
}

func (h *Handler) handleSyncImport(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	dir := h.serverMgr.Dir(id)
	if dir == "" {
		writeError(w, http.StatusNotFound, "server not found")
		return
	}
	if h.serverMgr.IsRunning(id) {
		writeError(w, http.StatusConflict, "please stop the server before importing a world zip")
		return
	}
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeError(w, http.StatusBadRequest, "invalid upload form")
		return
	}
	file, _, err := r.FormFile("bundle")
	if err != nil {
		writeError(w, http.StatusBadRequest, "missing 'bundle' zip file")
		return
	}
	defer file.Close()

	tmpZip := filepath.Join(h.paths.CacheDir, fmt.Sprintf("import-%s.zip", id))
	defer func() { _ = os.Remove(tmpZip) }()
	out, err := os.Create(tmpZip)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if _, err := io.Copy(out, io.LimitReader(file, 2<<30)); err != nil { // 2 GB cap
		_ = out.Close()
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = out.Close()

	if err := worldsync.ExtractBundleZip(tmpZip, dir); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if h.notifier != nil {
		h.notifier.Emit("success", "World Imported", "Extracted world bundle (previous world backed up in .minehost-prev-backup/).", id)
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "imported"})
}

func (h *Handler) handleLocalWorldsList(w http.ResponseWriter, r *http.Request) {
	extra := strings.TrimSpace(r.URL.Query().Get("dir"))
	var worlds []server.LocalWorld
	if extra != "" {
		worlds = server.ScanLocalWorlds(extra)
	} else {
		worlds = server.ScanLocalWorlds()
	}
	if worlds == nil {
		worlds = []server.LocalWorld{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"worlds": worlds})
}

func (h *Handler) handleLocalWorldImport(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		WorldPath string `json:"worldPath"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	cleanPath := filepath.Clean(strings.TrimSpace(req.WorldPath))
	// Only allow paths that actually appear in discovered Minecraft/TLauncher saves folders.
	allowed := false
	for _, lw := range server.ScanLocalWorlds() {
		if strings.EqualFold(filepath.Clean(lw.Path), cleanPath) {
			allowed = true
			cleanPath = lw.Path
			break
		}
	}
	if !allowed {
		writeError(w, http.StatusBadRequest, "selected path was not found in your TLauncher / Minecraft saves folder")
		return
	}
	if err := h.serverMgr.ImportLocalWorld(id, cleanPath); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if h.notifier != nil {
		h.notifier.Emit("success", "Local World Imported", fmt.Sprintf("Copied '%s' into server (original TLauncher world is untouched).", filepath.Base(cleanPath)), id)
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "imported"})
}

func (h *Handler) handleLogsStream(w http.ResponseWriter, r *http.Request) {
	console, err := h.serverMgr.Console(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	snap, ch, unsub := console.Subscribe()
	defer unsub()

	sendEntry := func(e server.LogEntry) bool {
		b, err := json.Marshal(e)
		if err != nil {
			return false
		}
		if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
			return false
		}
		return true
	}

	for _, e := range snap {
		if !sendEntry(e) {
			return
		}
	}
	flusher.Flush()

	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case entry, ok := <-ch:
			if !ok {
				return
			}
			if !sendEntry(entry) {
				return
			}
			flusher.Flush()
		case <-heartbeat.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
