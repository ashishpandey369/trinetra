package catalog

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"minehost/internal/download"
)

type fabricGameVersion struct {
	Version string `json:"version"`
	Stable  bool   `json:"stable"`
}

type fabricLoaderVersion struct {
	Version string `json:"version"`
	Stable  bool   `json:"stable"`
}

type fabricInstallerVersion struct {
	Version string `json:"version"`
	Stable  bool   `json:"stable"`
}

func (s *Service) listFabricVersions(ctx context.Context) ([]VersionOption, error) {
	s.mu.Lock()
	if s.fabricCache != nil && time.Since(s.fabricCachedAt) < cacheTTL {
		out := append([]VersionOption(nil), s.fabricCache...)
		s.mu.Unlock()
		return out, nil
	}
	s.mu.Unlock()

	data, err := download.GetJSONBytes(ctx, "https://meta.fabricmc.net/v2/versions/game")
	if err != nil {
		return nil, fmt.Errorf("fetch Fabric game versions: %w", err)
	}
	var games []fabricGameVersion
	if err := json.Unmarshal(data, &games); err != nil {
		return nil, fmt.Errorf("parse Fabric game versions: %w", err)
	}
	out := make([]VersionOption, 0, len(games))
	for _, g := range games {
		out = append(out, VersionOption{
			ID:     g.Version,
			Stable: g.Stable,
		})
	}

	s.mu.Lock()
	s.fabricCache = out
	s.fabricCachedAt = time.Now()
	s.mu.Unlock()
	return append([]VersionOption(nil), out...), nil
}

func (s *Service) resolveFabric(ctx context.Context, mcVersion string) (*Artifact, error) {
	// Fetch latest stable loader version.
	loaderData, err := download.GetJSONBytes(ctx, "https://meta.fabricmc.net/v2/versions/loader")
	if err != nil {
		return nil, fmt.Errorf("fetch Fabric loader versions: %w", err)
	}
	var loaders []fabricLoaderVersion
	if err := json.Unmarshal(loaderData, &loaders); err != nil || len(loaders) == 0 {
		return nil, fmt.Errorf("no Fabric loader versions available")
	}
	loaderVer := loaders[0].Version
	for _, l := range loaders {
		if l.Stable {
			loaderVer = l.Version
			break
		}
	}

	// Fetch latest stable installer version.
	instData, err := download.GetJSONBytes(ctx, "https://meta.fabricmc.net/v2/versions/installer")
	if err != nil {
		return nil, fmt.Errorf("fetch Fabric installer versions: %w", err)
	}
	var installers []fabricInstallerVersion
	if err := json.Unmarshal(instData, &installers); err != nil || len(installers) == 0 {
		return nil, fmt.Errorf("no Fabric installer versions available")
	}
	instVer := installers[0].Version
	for _, inst := range installers {
		if inst.Stable {
			instVer = inst.Version
			break
		}
	}

	dlURL := fmt.Sprintf("https://meta.fabricmc.net/v2/versions/loader/%s/%s/%s/server/jar", mcVersion, loaderVer, instVer)
	return &Artifact{
		Type:       TypeFabric,
		MCVersion:  mcVersion,
		BuildLabel: fmt.Sprintf("Fabric %s (loader %s)", mcVersion, loaderVer),
		FileName:   "server.jar",
		URL:        dlURL,
		JavaMajor:  s.ResolveJavaMajor(ctx, mcVersion),
	}, nil
}
