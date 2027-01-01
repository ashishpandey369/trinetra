package catalog

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"minehost/internal/download"
)

type paperProjectResp struct {
	Project struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"project"`
	// Fill v3 returns versions grouped by minor/major line, e.g. {"26.4": ["26.4.1", "26.4"], "1.21": ["1.21.11", ...]}
	Versions map[string][]string `json:"versions"`
}

type paperBuildResp struct {
	ID        int    `json:"id"`
	Time      string `json:"time"`
	Channel   string `json:"channel"`
	Downloads map[string]struct {
		Name      string `json:"name"`
		URL       string `json:"url"`
		Size      int64  `json:"size"`
		Checksums struct {
			SHA256 string `json:"sha256"`
		} `json:"checksums"`
	} `json:"downloads"`
}

func (s *Service) listPaperVersions(ctx context.Context) ([]VersionOption, error) {
	s.mu.Lock()
	if s.paperCache != nil && time.Since(s.paperCachedAt) < cacheTTL {
		out := append([]VersionOption(nil), s.paperCache...)
		s.mu.Unlock()
		return out, nil
	}
	s.mu.Unlock()

	data, err := download.GetJSONBytes(ctx, "https://fill.papermc.io/v3/projects/paper")
	if err != nil {
		return nil, fmt.Errorf("fetch PaperMC versions: %w", err)
	}
	var resp paperProjectResp
	if err := json.Unmarshal(data, &resp); err != nil {
		return nil, fmt.Errorf("parse PaperMC versions: %w", err)
	}

	seen := make(map[string]bool)
	var out []VersionOption
	for _, group := range resp.Versions {
		for _, v := range group {
			if seen[v] {
				continue
			}
			seen[v] = true
			out = append(out, VersionOption{
				ID:     v,
				Stable: isStableVersionString(v),
			})
		}
	}

	sort.Slice(out, func(i, j int) bool {
		return compareVersionDesc(out[i].ID, out[j].ID)
	})

	s.mu.Lock()
	s.paperCache = out
	s.paperCachedAt = time.Now()
	s.mu.Unlock()
	return append([]VersionOption(nil), out...), nil
}

func (s *Service) resolvePaper(ctx context.Context, mcVersion string) (*Artifact, error) {
	url := fmt.Sprintf("https://fill.papermc.io/v3/projects/paper/versions/%s/builds", mcVersion)
	data, err := download.GetJSONBytes(ctx, url)
	if err != nil {
		return nil, fmt.Errorf("fetch Paper builds for %s: %w", mcVersion, err)
	}
	var builds []paperBuildResp
	if err := json.Unmarshal(data, &builds); err != nil {
		return nil, fmt.Errorf("parse Paper builds for %s: %w", mcVersion, err)
	}
	if len(builds) == 0 {
		return nil, fmt.Errorf("no Paper builds found for Minecraft %s", mcVersion)
	}

	// Pick best build by channel priority (RECOMMENDED > STABLE > BETA > ALPHA > any), then highest ID.
	selected := pickBestPaperBuild(builds)
	dl, ok := selected.Downloads["server:default"]
	if !ok || dl.URL == "" {
		return nil, fmt.Errorf("Paper build #%d for %s is missing a server:default download", selected.ID, mcVersion)
	}

	label := fmt.Sprintf("Paper %s #%d", mcVersion, selected.ID)
	if selected.Channel != "" && !strings.EqualFold(selected.Channel, "STABLE") && !strings.EqualFold(selected.Channel, "RECOMMENDED") {
		label += fmt.Sprintf(" (%s)", selected.Channel)
	}

	return &Artifact{
		Type:           TypePaper,
		MCVersion:      mcVersion,
		BuildLabel:     label,
		FileName:       "server.jar",
		URL:            dl.URL,
		ExpectedSHA256: dl.Checksums.SHA256,
		JavaMajor:      s.ResolveJavaMajor(ctx, mcVersion),
	}, nil
}

func pickBestPaperBuild(builds []paperBuildResp) paperBuildResp {
	rank := func(ch string) int {
		switch strings.ToUpper(ch) {
		case "RECOMMENDED":
			return 4
		case "STABLE":
			return 3
		case "BETA":
			return 2
		case "ALPHA":
			return 1
		default:
			return 0
		}
	}
	best := builds[0]
	for _, b := range builds[1:] {
		if _, ok := b.Downloads["server:default"]; !ok {
			continue
		}
		rb, rBest := rank(b.Channel), rank(best.Channel)
		if rb > rBest || (rb == rBest && b.ID > best.ID) {
			best = b
		}
	}
	return best
}

// compareVersionDesc sorts Minecraft version strings newest-first (handles 26.4.1 and 1.21.11).
func compareVersionDesc(a, b string) bool {
	pa, sa := splitVersionParts(a)
	pb, sb := splitVersionParts(b)
	maxLen := len(pa)
	if len(pb) > maxLen {
		maxLen = len(pb)
	}
	for i := 0; i < maxLen; i++ {
		var va, vb int
		if i < len(pa) {
			va = pa[i]
		}
		if i < len(pb) {
			vb = pb[i]
		}
		if va != vb {
			return va > vb
		}
	}
	// Release (empty suffix) ranks higher than rc/pre/snapshot of same numeric base.
	if (sa == "") != (sb == "") {
		return sa == ""
	}
	return sa > sb
}

func splitVersionParts(v string) ([]int, string) {
	base := v
	suffix := ""
	if idx := strings.IndexAny(v, "-+"); idx != -1 {
		base = v[:idx]
		suffix = v[idx:]
	}
	rawParts := strings.Split(base, ".")
	nums := make([]int, 0, len(rawParts))
	for _, p := range rawParts {
		n, err := strconv.Atoi(p)
		if err != nil {
			suffix = v
			break
		}
		nums = append(nums, n)
	}
	return nums, suffix
}
