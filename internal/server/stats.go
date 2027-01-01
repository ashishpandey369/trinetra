package server

import (
	"math"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Stats holds live runtime metrics and currently connected players for a server.
type Stats struct {
	CPUPercent    float64  `json:"cpuPercent"`
	MemoryRSSMB   int64    `json:"memoryRssMB"`
	MemoryLimitMB int      `json:"memoryLimitMB"`
	UptimeSeconds int64    `json:"uptimeSeconds"`
	TPS           string   `json:"tps,omitempty"`
	OnlinePlayers []string `json:"onlinePlayers"`
	OnlineCount   int      `json:"onlineCount"`
	MaxPlayers    int      `json:"maxPlayers"`
}

type cpuSample struct {
	cpuSeconds float64
	at         time.Time
}

var (
	joinedGameRe = regexp.MustCompile(`:\s+([A-Za-z0-9_]{3,16}) joined the game\b`)
	leftGameRe   = regexp.MustCompile(`:\s+([A-Za-z0-9_]{3,16}) left the game\b`)
	tpsLineRe    = regexp.MustCompile(`TPS from last 1m,\s*5m,\s*15m:\s*([0-9.*]+)`)
	ansiStripRe  = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)
)

// trackPlayerAndTPS inspects a Minecraft server console line and updates online players & TPS.
func (ms *managedServer) trackPlayerAndTPS(line string) {
	clean := ansiStripRe.ReplaceAllString(line, "")
	if m := joinedGameRe.FindStringSubmatch(clean); len(m) == 2 {
		if ms.onlinePlayers == nil {
			ms.onlinePlayers = make(map[string]struct{})
		}
		ms.onlinePlayers[m[1]] = struct{}{}
	} else if m := leftGameRe.FindStringSubmatch(clean); len(m) == 2 {
		if ms.onlinePlayers != nil {
			for k := range ms.onlinePlayers {
				if strings.EqualFold(k, m[1]) {
					delete(ms.onlinePlayers, k)
				}
			}
		}
	}
	if m := tpsLineRe.FindStringSubmatch(clean); len(m) == 2 {
		ms.lastTPS = strings.TrimPrefix(m[1], "*")
	}
}

func (ms *managedServer) sortedOnlinePlayersLocked() []string {
	if len(ms.onlinePlayers) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(ms.onlinePlayers))
	for name := range ms.onlinePlayers {
		out = append(out, name)
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i]) < strings.ToLower(out[j])
	})
	return out
}

func (ms *managedServer) computeStatsLocked(maxPlayers int) Stats {
	players := ms.sortedOnlinePlayersLocked()
	st := Stats{
		MemoryLimitMB: ms.cfg.MemoryMB,
		TPS:           ms.lastTPS,
		OnlinePlayers: players,
		OnlineCount:   len(players),
		MaxPlayers:    maxPlayers,
	}
	if ms.startedAt != nil && (ms.status == StatusRunning || ms.status == StatusStarting || ms.status == StatusStopping) {
		st.UptimeSeconds = int64(time.Since(*ms.startedAt).Seconds())
		if st.UptimeSeconds < 0 {
			st.UptimeSeconds = 0
		}
	}
	if ms.cmd != nil && ms.cmd.Process != nil {
		if cpuSec, rssBytes, ok := sampleProcessStats(ms.cmd.Process.Pid); ok {
			st.MemoryRSSMB = rssBytes / (1024 * 1024)
			now := time.Now()
			if ms.lastCPU != nil {
				dt := now.Sub(ms.lastCPU.at).Seconds()
				dcpu := cpuSec - ms.lastCPU.cpuSeconds
				if dt >= 0.25 && dcpu >= 0 {
					ncpu := float64(max(1, runtime.NumCPU()))
					pct := (dcpu / dt) * 100.0 / ncpu
					if pct > 100.0 {
						pct = 100.0
					}
					st.CPUPercent = math.Round(pct*10) / 10
					ms.lastCPUPct = st.CPUPercent
					ms.lastCPU = &cpuSample{cpuSeconds: cpuSec, at: now}
				} else {
					st.CPUPercent = ms.lastCPUPct
				}
			} else {
				ms.lastCPU = &cpuSample{cpuSeconds: cpuSec, at: now}
			}
		}
	} else {
		ms.lastCPU = nil
		ms.lastCPUPct = 0
	}
	return st
}

func parseMaxPlayers(props map[string]string) int {
	if raw, ok := props["max-players"]; ok {
		if n, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && n > 0 {
			return n
		}
	}
	return 20
}
