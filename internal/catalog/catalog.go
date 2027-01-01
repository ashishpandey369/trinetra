package catalog

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"minehost/internal/download"
)

// ServerType represents supported Minecraft Java Edition server flavors.
type ServerType string

const (
	TypeVanilla ServerType = "vanilla"
	TypePaper   ServerType = "paper"
	TypeFabric  ServerType = "fabric"
)

// VersionOption is exposed to the UI for version selection.
type VersionOption struct {
	ID     string `json:"id"`
	Stable bool   `json:"stable"`
}

// Artifact describes a downloadable server JAR and its expected Java requirement.
type Artifact struct {
	Type           ServerType
	MCVersion      string
	BuildLabel     string // e.g., "vanilla", "paper build #94 (BETA)", "fabric loader 0.20.1"
	FileName       string
	URL            string
	ExpectedSHA1   string
	ExpectedSHA256 string
	JavaMajor      int
}

type mojangManifest struct {
	Latest struct {
		Release  string `json:"release"`
		Snapshot string `json:"snapshot"`
	} `json:"latest"`
	Versions []struct {
		ID          string `json:"id"`
		Type        string `json:"type"`
		URL         string `json:"url"`
		ReleaseTime string `json:"releaseTime"`
	} `json:"versions"`
}

type mojangVersionMeta struct {
	ID          string `json:"id"`
	JavaVersion *struct {
		Component    string `json:"component"`
		MajorVersion int    `json:"majorVersion"`
	} `json:"javaVersion"`
	Downloads struct {
		Server *struct {
			SHA1 string `json:"sha1"`
			Size int64  `json:"size"`
			URL  string `json:"url"`
		} `json:"server"`
	} `json:"downloads"`
}

// Service fetches and caches version lists and server JAR metadata from official APIs.
type Service struct {
	mu             sync.Mutex
	mojangCache    *mojangManifest
	mojangCachedAt time.Time
	paperCache     []VersionOption
	paperCachedAt  time.Time
	fabricCache    []VersionOption
	fabricCachedAt time.Time
	javaCache      map[string]int
}

// NewService creates a new catalog service.
func NewService() *Service {
	return &Service{
		javaCache: make(map[string]int),
	}
}

const cacheTTL = 10 * time.Minute

func (s *Service) getMojangManifest(ctx context.Context) (*mojangManifest, error) {
	s.mu.Lock()
	if s.mojangCache != nil && time.Since(s.mojangCachedAt) < cacheTTL {
		m := s.mojangCache
		s.mu.Unlock()
		return m, nil
	}
	s.mu.Unlock()

	data, err := download.GetJSONBytes(ctx, "https://piston-meta.mojang.com/mc/game/version_manifest_v2.json")
	if err != nil {
		return nil, fmt.Errorf("fetch Mojang version manifest: %w", err)
	}
	var m mojangManifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("parse Mojang version manifest: %w", err)
	}

	s.mu.Lock()
	s.mojangCache = &m
	s.mojangCachedAt = time.Now()
	s.mu.Unlock()
	return &m, nil
}

// ListVersions returns available Minecraft versions for the given server software.
func (s *Service) ListVersions(ctx context.Context, serverType ServerType, includeSnapshots bool) ([]VersionOption, error) {
	var all []VersionOption
	var err error

	switch serverType {
	case TypeVanilla:
		all, err = s.listVanillaVersions(ctx)
	case TypePaper:
		all, err = s.listPaperVersions(ctx)
	case TypeFabric:
		all, err = s.listFabricVersions(ctx)
	default:
		return nil, fmt.Errorf("unsupported server type: %s", serverType)
	}
	if err != nil {
		return nil, err
	}

	if includeSnapshots {
		return all, nil
	}
	filtered := make([]VersionOption, 0, len(all))
	for _, v := range all {
		if v.Stable {
			filtered = append(filtered, v)
		}
	}
	return filtered, nil
}

func (s *Service) listVanillaVersions(ctx context.Context) ([]VersionOption, error) {
	m, err := s.getMojangManifest(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]VersionOption, 0, len(m.Versions))
	for _, v := range m.Versions {
		// Mojang only consistently provides dedicated server JARs for release/snapshot lines from 1.2.5+
		// We still expose all entries returned by the manifest; Resolve will report if a very old version lacks a server JAR.
		out = append(out, VersionOption{
			ID:     v.ID,
			Stable: v.Type == "release",
		})
	}
	return out, nil
}

func (s *Service) fetchMojangVersionMeta(ctx context.Context, mcVersion string) (*mojangVersionMeta, error) {
	m, err := s.getMojangManifest(ctx)
	if err != nil {
		return nil, err
	}
	var metaURL string
	for _, v := range m.Versions {
		if v.ID == mcVersion {
			metaURL = v.URL
			break
		}
	}
	if metaURL == "" {
		return nil, fmt.Errorf("Minecraft version %q not found in Mojang manifest", mcVersion)
	}
	data, err := download.GetJSONBytes(ctx, metaURL)
	if err != nil {
		return nil, fmt.Errorf("fetch metadata for %s: %w", mcVersion, err)
	}
	var meta mojangVersionMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		return nil, fmt.Errorf("parse metadata for %s: %w", mcVersion, err)
	}
	if meta.JavaVersion != nil && meta.JavaVersion.MajorVersion > 0 {
		s.mu.Lock()
		s.javaCache[mcVersion] = meta.JavaVersion.MajorVersion
		s.mu.Unlock()
	}
	return &meta, nil
}

// ResolveJavaMajor determines the exact Java major version required for a Minecraft version.
func (s *Service) ResolveJavaMajor(ctx context.Context, mcVersion string) int {
	s.mu.Lock()
	if cached, ok := s.javaCache[mcVersion]; ok {
		s.mu.Unlock()
		return cached
	}
	s.mu.Unlock()

	if meta, err := s.fetchMojangVersionMeta(ctx, mcVersion); err == nil && meta.JavaVersion != nil && meta.JavaVersion.MajorVersion > 0 {
		return meta.JavaVersion.MajorVersion
	}
	return InferJavaMajor(mcVersion)
}

// InferJavaMajor provides a safe fallback mapping when Mojang metadata isn't reachable.
func InferJavaMajor(mcVersion string) int {
	clean := strings.TrimSpace(mcVersion)
	if clean == "" {
		return 21
	}
	// Strip suffixes like -rc-1, -pre1
	if idx := strings.IndexAny(clean, "-+ "); idx != -1 {
		clean = clean[:idx]
	}
	parts := strings.Split(clean, ".")
	major, err := strconv.Atoi(parts[0])
	if err != nil {
		return 21
	}
	// Minecraft's year-based versioning (26.1+, 27.x, etc.) requires Java 25+.
	if major >= 26 {
		return 25
	}
	if major == 1 && len(parts) >= 2 {
		minor, err := strconv.Atoi(parts[1])
		if err != nil {
			return 21
		}
		patch := 0
		if len(parts) >= 3 {
			patch, _ = strconv.Atoi(parts[2])
		}
		switch {
		case minor >= 21:
			return 21
		case minor == 20 && patch >= 5:
			return 21
		case minor >= 18:
			return 17
		case minor == 17:
			return 16
		default:
			return 8
		}
	}
	return 21
}

// Resolve finds the download URL, checksum, and required Java version for the chosen server.
func (s *Service) Resolve(ctx context.Context, serverType ServerType, mcVersion string) (*Artifact, error) {
	switch serverType {
	case TypeVanilla:
		return s.resolveVanilla(ctx, mcVersion)
	case TypePaper:
		return s.resolvePaper(ctx, mcVersion)
	case TypeFabric:
		return s.resolveFabric(ctx, mcVersion)
	default:
		return nil, fmt.Errorf("unsupported server type: %s", serverType)
	}
}

func (s *Service) resolveVanilla(ctx context.Context, mcVersion string) (*Artifact, error) {
	meta, err := s.fetchMojangVersionMeta(ctx, mcVersion)
	if err != nil {
		return nil, err
	}
	if meta.Downloads.Server == nil || meta.Downloads.Server.URL == "" {
		return nil, fmt.Errorf("Minecraft %s does not provide an official dedicated server JAR", mcVersion)
	}
	javaMajor := InferJavaMajor(mcVersion)
	if meta.JavaVersion != nil && meta.JavaVersion.MajorVersion > 0 {
		javaMajor = meta.JavaVersion.MajorVersion
	}
	return &Artifact{
		Type:         TypeVanilla,
		MCVersion:    mcVersion,
		BuildLabel:   "Vanilla " + mcVersion,
		FileName:     "server.jar",
		URL:          meta.Downloads.Server.URL,
		ExpectedSHA1: meta.Downloads.Server.SHA1,
		JavaMajor:    javaMajor,
	}, nil
}

// isStableVersionString returns true when a version string has no pre-release/rc/snapshot markers.
func isStableVersionString(v string) bool {
	lower := strings.ToLower(v)
	for _, marker := range []string{"-pre", "-rc", "-snapshot", "alpha", "beta", "w"} {
		if strings.Contains(lower, marker) {
			return false
		}
	}
	return true
}
