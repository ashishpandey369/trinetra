//go:build !windows

package server

import (
	"bufio"
	"os"
	"runtime"
	"strconv"
	"strings"
)

// sampleProcessStats reads CPU ticks and RSS bytes on Linux via /proc/<pid>.
func sampleProcessStats(pid int) (cpuSeconds float64, rssBytes int64, ok bool) {
	if pid <= 0 {
		return 0, 0, false
	}
	statPath := "/proc/" + strconv.Itoa(pid) + "/stat"
	data, err := os.ReadFile(statPath)
	if err != nil {
		return 0, 0, false
	}
	// comm field is wrapped in parentheses and may contain spaces; find the last ')'.
	raw := string(data)
	closeIdx := strings.LastIndexByte(raw, ')')
	if closeIdx < 0 || closeIdx+2 >= len(raw) {
		return 0, 0, false
	}
	fields := strings.Fields(raw[closeIdx+2:])
	// fields[11] = utime (14th overall), fields[12] = stime (15th overall)
	if len(fields) >= 13 {
		utime, _ := strconv.ParseUint(fields[11], 10, 64)
		stime, _ := strconv.ParseUint(fields[12], 10, 64)
		const clkTck = 100.0 // standard USER_HZ on Linux
		cpuSeconds = float64(utime+stime) / clkTck
	}

	// Read VmRSS from /proc/<pid>/status.
	statusFile, err := os.Open("/proc/" + strconv.Itoa(pid) + "/status")
	if err == nil {
		defer statusFile.Close()
		sc := bufio.NewScanner(statusFile)
		for sc.Scan() {
			line := sc.Text()
			if strings.HasPrefix(line, "VmRSS:") {
				parts := strings.Fields(line)
				if len(parts) >= 2 {
					if kb, pErr := strconv.ParseInt(parts[1], 10, 64); pErr == nil {
						rssBytes = kb * 1024
					}
				}
				break
			}
		}
	}
	_ = runtime.NumCPU
	return cpuSeconds, rssBytes, true
}
