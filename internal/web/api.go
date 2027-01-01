package web

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"minehost/internal/catalog"
	"minehost/internal/config"
	"minehost/internal/java"
	"minehost/internal/server"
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
	paths     *config.Paths
	javaMgr   *java.Manager
	catalog   *catalog.Service
	serverMgr *server.Manager
	mux       *http.ServeMux

	javaMu    sync.Mutex
	javaState javaInstallState
}

// NewHandler builds an http.Handler serving both the embedded dashboard and JSON API.
func NewHandler(paths *config.Paths, javaMgr *java.Manager, cat *catalog.Service, mgr *server.Manager) (http.Handler, error) {
	h := &Handler{
		paths:     paths,
		javaMgr:   javaMgr,
		catalog:   cat,
		serverMgr: mgr,
		mux:       http.NewServeMux(),
	}

	h.mux.HandleFunc("GET /api/info", h.handleInfo)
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
	writeJSON(w, http.StatusOK, map[string]any{
		"version":    config.AppVersion,
		"os":         runtime.GOOS,
		"arch":       runtime.GOARCH,
		"dataDir":    h.paths.DataDir,
		"serversDir": h.paths.ServersDir,
		"javaDir":    h.paths.JavaDir,
		"localIps":   server.LocalIPv4Addresses(),
	})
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
		Name         string `json:"name"`
		MemoryMB     int    `json:"memoryMB"`
		Port         int    `json:"port"`
		ExtraJVMArgs string `json:"extraJvmArgs"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	view, err := h.serverMgr.UpdateConfig(r.PathValue("id"), body.Name, body.MemoryMB, body.Port, body.ExtraJVMArgs)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (h *Handler) handleServerDelete(w http.ResponseWriter, r *http.Request) {
	if err := h.serverMgr.Delete(r.PathValue("id")); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (h *Handler) handleServerEULA(w http.ResponseWriter, r *http.Request) {
	if err := h.serverMgr.AcceptEULA(r.PathValue("id")); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "accepted"})
}

func (h *Handler) handleServerStart(w http.ResponseWriter, r *http.Request) {
	if err := h.serverMgr.Start(r.PathValue("id")); err != nil {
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
	if err := OpenFolder(view.Dir); err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("open folder: %v", err))
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "opened", "dir": view.Dir})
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
	if err := h.serverMgr.WriteProperties(r.PathValue("id"), body.Properties); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "saved"})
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
