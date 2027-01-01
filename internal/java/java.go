package java

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"

	"minehost/internal/download"
)

// RuntimeInfo describes a discovered or installed Java runtime.
type RuntimeInfo struct {
	Major      int    `json:"major"`
	VersionRaw string `json:"versionRaw"`
	Path       string `json:"path"`
	Managed    bool   `json:"managed"`
	Source     string `json:"source"` // "managed" or "system"
}

// ProgressCallback reports download/extract status updates.
type ProgressCallback func(phase string, downloaded, total int64)

// Manager detects system Java installations and installs Eclipse Temurin JREs locally.
type Manager struct {
	javaDir string
	mu      sync.Mutex
}

// NewManager creates a Java runtime manager storing managed JREs under javaDir.
func NewManager(javaDir string) *Manager {
	return &Manager{javaDir: javaDir}
}

// BinaryName returns "java.exe" on Windows and "java" elsewhere.
func BinaryName() string {
	if runtime.GOOS == "windows" {
		return "java.exe"
	}
	return "java"
}

var (
	versionQuotedRe = regexp.MustCompile(`version\s+"([^"]+)"`)
	versionBareRe   = regexp.MustCompile(`\b(?:openjdk|java)\s+([0-9][0-9._+-]*)`)
)

// ParseMajorVersion extracts the Java major version number from `java -version` output.
func ParseMajorVersion(output string) (major int, raw string, ok bool) {
	raw = ""
	if m := versionQuotedRe.FindStringSubmatch(output); len(m) == 2 {
		raw = m[1]
	} else if m := versionBareRe.FindStringSubmatch(output); len(m) == 2 {
		raw = m[1]
	} else {
		return 0, "", false
	}
	major = ParseMajorFromString(raw)
	if major <= 0 {
		return 0, raw, false
	}
	return major, raw, true
}

// ParseMajorFromString converts strings like "1.8.0_422", "17.0.12", "21", "25-ea" to major int.
func ParseMajorFromString(v string) int {
	v = strings.TrimSpace(v)
	if strings.HasPrefix(v, "1.") {
		rest := strings.TrimPrefix(v, "1.")
		parts := strings.FieldsFunc(rest, func(r rune) bool { return r == '.' || r == '_' || r == '-' || r == '+' })
		if len(parts) > 0 {
			if n, err := strconv.Atoi(parts[0]); err == nil {
				return n
			}
		}
	}
	parts := strings.FieldsFunc(v, func(r rune) bool { return r == '.' || r == '_' || r == '-' || r == '+' })
	if len(parts) > 0 {
		if n, err := strconv.Atoi(parts[0]); err == nil {
			return n
		}
	}
	return 0
}

// Probe inspects a Java binary path by executing `-version`.
func Probe(javaPath string, managed bool) (RuntimeInfo, error) {
	cmd := exec.Command(javaPath, "-version")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return RuntimeInfo{}, fmt.Errorf("run %s -version: %w", javaPath, err)
	}
	major, raw, ok := ParseMajorVersion(string(out))
	if !ok {
		return RuntimeInfo{}, fmt.Errorf("could not parse Java version from output: %s", strings.TrimSpace(string(out)))
	}
	source := "system"
	if managed {
		source = "managed"
	}
	return RuntimeInfo{
		Major:      major,
		VersionRaw: raw,
		Path:       javaPath,
		Managed:    managed,
		Source:     source,
	}, nil
}

// List returns all discovered managed and system Java runtimes sorted by major version descending.
func (m *Manager) List() []RuntimeInfo {
	seen := make(map[string]bool)
	var list []RuntimeInfo

	add := func(info RuntimeInfo) {
		key := filepath.Clean(info.Path)
		if runtime.GOOS == "windows" {
			key = strings.ToLower(key)
		}
		if seen[key] {
			return
		}
		seen[key] = true
		list = append(list, info)
	}

	// 1. Check MineHost-managed Temurin JREs.
	entries, err := os.ReadDir(m.javaDir)
	if err == nil {
		for _, e := range entries {
			if !e.IsDir() || !strings.HasPrefix(e.Name(), "temurin-") {
				continue
			}
			if bin := findJavaBinary(filepath.Join(m.javaDir, e.Name())); bin != "" {
				if info, err := Probe(bin, true); err == nil {
					add(info)
				}
			}
		}
	}

	// 2. Check JAVA_HOME and PATH.
	if javaHome := os.Getenv("JAVA_HOME"); javaHome != "" {
		cand := filepath.Join(javaHome, "bin", BinaryName())
		if info, err := Probe(cand, false); err == nil {
			add(info)
		}
	}
	if p, err := exec.LookPath(BinaryName()); err == nil {
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		if info, err := Probe(p, false); err == nil {
			add(info)
		}
	}

	sort.Slice(list, func(i, j int) bool {
		if list[i].Major != list[j].Major {
			return list[i].Major > list[j].Major
		}
		if list[i].Managed != list[j].Managed {
			return list[i].Managed
		}
		return list[i].Path < list[j].Path
	})
	return list
}

// FindCompatible returns a suitable Java runtime for the requested major version.
// For legacy versions (<= 16), it requires an exact match or closest compatible runtime (Java 8 for <= 1.16.5).
// For modern versions (17+), it prefers an exact major match, or falls back to a newer installed runtime if needed.
func (m *Manager) FindCompatible(requiredMajor int) (RuntimeInfo, bool) {
	runtimes := m.List()
	// Exact match first (preferring managed when equal).
	for _, rt := range runtimes {
		if rt.Major == requiredMajor {
			return rt, true
		}
	}
	// If requiredMajor >= 17, accept a newer runtime only when no exact match exists.
	// Note: Minecraft 1.20.x often fails on Java 25/older ASM mods, so we prefer downloading exact
	// match inside Ensure() unless an exact match is already present.
	return RuntimeInfo{}, false
}

// Ensure finds an exact-major Java runtime or downloads Eclipse Temurin JRE automatically.
func (m *Manager) Ensure(ctx context.Context, requiredMajor int, cb ProgressCallback) (RuntimeInfo, error) {
	if requiredMajor <= 0 {
		requiredMajor = 21
	}

	if rt, ok := m.FindCompatible(requiredMajor); ok {
		if cb != nil {
			cb(fmt.Sprintf("Using Java %d (%s)", rt.Major, rt.Source), 0, 0)
		}
		return rt, nil
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	// Double-check after acquiring lock (another server creation may have just installed it).
	if rt, ok := m.FindCompatible(requiredMajor); ok {
		return rt, nil
	}

	targetMajor := resolveAdoptiumMajor(ctx, requiredMajor)
	return m.installTemurin(ctx, targetMajor, cb)
}

// InstallExplicit downloads and installs a specific Temurin JRE major version.
func (m *Manager) InstallExplicit(ctx context.Context, major int, cb ProgressCallback) (RuntimeInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.installTemurin(ctx, major, cb)
}

// Remove deletes a MineHost-managed Temurin installation.
func (m *Manager) Remove(major int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	dir := filepath.Join(m.javaDir, fmt.Sprintf("temurin-%d", major))
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return fmt.Errorf("managed Java %d is not installed", major)
	}
	return os.RemoveAll(dir)
}

type adoptiumReleasesResp struct {
	AvailableReleases    []int `json:"available_releases"`
	AvailableLTSReleases []int `json:"available_lts_releases"`
}

func resolveAdoptiumMajor(ctx context.Context, required int) int {
	// If Adoptium publishes the exact major, use it; otherwise pick the next available LTS release.
	data, err := download.GetJSONBytes(ctx, "https://api.adoptium.net/v3/info/available_releases")
	if err != nil {
		return nearestFallbackMajor(required)
	}
	var resp adoptiumReleasesResp
	if err := json.Unmarshal(data, &resp); err != nil {
		return nearestFallbackMajor(required)
	}
	for _, r := range resp.AvailableReleases {
		if r == required {
			return required
		}
	}
	sort.Ints(resp.AvailableLTSReleases)
	for _, lts := range resp.AvailableLTSReleases {
		if lts >= required {
			return lts
		}
	}
	if len(resp.AvailableLTSReleases) > 0 {
		return resp.AvailableLTSReleases[len(resp.AvailableLTSReleases)-1]
	}
	return nearestFallbackMajor(required)
}

func nearestFallbackMajor(required int) int {
	switch {
	case required <= 8:
		return 8
	case required <= 11:
		return 11
	case required <= 17:
		return 17
	case required <= 21:
		return 21
	default:
		return 25
	}
}

func adoptiumPlatform() (osName, arch, ext string, err error) {
	switch runtime.GOOS {
	case "windows":
		osName = "windows"
		ext = ".zip"
	case "linux":
		osName = "linux"
		ext = ".tar.gz"
	case "darwin":
		osName = "mac"
		ext = ".tar.gz"
	default:
		return "", "", "", fmt.Errorf("unsupported operating system: %s", runtime.GOOS)
	}

	switch runtime.GOARCH {
	case "amd64":
		arch = "x64"
	case "arm64":
		arch = "aarch64"
	default:
		return "", "", "", fmt.Errorf("unsupported CPU architecture: %s", runtime.GOARCH)
	}
	return osName, arch, ext, nil
}

func (m *Manager) installTemurin(ctx context.Context, major int, cb ProgressCallback) (RuntimeInfo, error) {
	osName, arch, ext, err := adoptiumPlatform()
	if err != nil {
		return RuntimeInfo{}, err
	}

	url := fmt.Sprintf("https://api.adoptium.net/v3/binary/latest/%d/ga/%s/%s/jre/hotspot/normal/eclipse", major, osName, arch)
	tmpArchive := filepath.Join(m.javaDir, fmt.Sprintf("temurin-%d-download%s", major, ext))
	destDir := filepath.Join(m.javaDir, fmt.Sprintf("temurin-%d", major))
	stagingDir := destDir + ".staging"

	_ = os.Remove(tmpArchive)
	_ = os.RemoveAll(stagingDir)

	if cb != nil {
		cb(fmt.Sprintf("Downloading Eclipse Temurin Java %d JRE…", major), 0, -1)
	}

	err = download.File(ctx, download.Options{
		URL:      url,
		DestPath: tmpArchive,
		OnProgress: func(downloaded, total int64) {
			if cb != nil {
				cb(fmt.Sprintf("Downloading Eclipse Temurin Java %d JRE…", major), downloaded, total)
			}
		},
	})
	if err != nil {
		_ = os.Remove(tmpArchive)
		return RuntimeInfo{}, fmt.Errorf("download Java %d: %w", major, err)
	}
	defer func() { _ = os.Remove(tmpArchive) }()

	if cb != nil {
		cb(fmt.Sprintf("Extracting Java %d runtime…", major), 0, 0)
	}

	if err := extractArchive(tmpArchive, stagingDir); err != nil {
		_ = os.RemoveAll(stagingDir)
		return RuntimeInfo{}, fmt.Errorf("extract Java %d: %w", major, err)
	}

	_ = os.RemoveAll(destDir)
	if err := os.Rename(stagingDir, destDir); err != nil {
		_ = os.RemoveAll(stagingDir)
		return RuntimeInfo{}, fmt.Errorf("finalize Java %d install: %w", major, err)
	}

	bin := findJavaBinary(destDir)
	if bin == "" {
		return RuntimeInfo{}, fmt.Errorf("installed Java %d archive did not contain %s", major, BinaryName())
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(bin, 0o755)
	}

	info, err := Probe(bin, true)
	if err != nil {
		return RuntimeInfo{}, fmt.Errorf("verify installed Java %d: %w", major, err)
	}

	if cb != nil {
		cb(fmt.Sprintf("Java %d ready", info.Major), 0, 0)
	}
	return info, nil
}

// findJavaBinary locates bin/java (or bin/java.exe) inside an extracted JRE folder (depth <= 4).
func findJavaBinary(root string) string {
	target := BinaryName()
	var found string
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || found != "" {
			return nil
		}
		rel, rErr := filepath.Rel(root, path)
		if rErr == nil && strings.Count(rel, string(os.PathSeparator)) > 4 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.IsDir() && strings.EqualFold(d.Name(), target) && strings.EqualFold(filepath.Base(filepath.Dir(path)), "bin") {
			found = path
		}
		return nil
	})
	return found
}
