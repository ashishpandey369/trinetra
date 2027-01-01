package catalog

import "testing"

func TestInferJavaMajor(t *testing.T) {
	cases := []struct {
		version string
		want    int
	}{
		{"26.4.1", 25},
		{"26.1.1", 25},
		{"1.21.11", 21},
		{"1.21", 21},
		{"1.20.6", 21},
		{"1.20.4", 17},
		{"1.19.4", 17},
		{"1.18.2", 17},
		{"1.17.1", 16},
		{"1.16.5", 8},
		{"1.12.2", 8},
	}
	for _, tc := range cases {
		if got := InferJavaMajor(tc.version); got != tc.want {
			t.Errorf("InferJavaMajor(%q) = %d, want %d", tc.version, got, tc.want)
		}
	}
}

func TestCompareVersionDesc(t *testing.T) {
	if !compareVersionDesc("26.4.1", "26.4") {
		t.Error("expected 26.4.1 > 26.4")
	}
	if !compareVersionDesc("26.4", "26.4-rc-2") {
		t.Error("expected 26.4 > 26.4-rc-2")
	}
	if !compareVersionDesc("26.1", "1.21.11") {
		t.Error("expected 26.1 > 1.21.11")
	}
	if !compareVersionDesc("1.21.11", "1.21.4") {
		t.Error("expected 1.21.11 > 1.21.4")
	}
}

func TestPickBestPaperBuild(t *testing.T) {
	builds := []paperBuildResp{
		{ID: 100, Channel: "ALPHA", Downloads: map[string]struct {
			Name      string `json:"name"`
			URL       string `json:"url"`
			Size      int64  `json:"size"`
			Checksums struct {
				SHA256 string `json:"sha256"`
			} `json:"checksums"`
		}{"server:default": {URL: "https://example/100.jar"}}},
		{ID: 95, Channel: "STABLE", Downloads: map[string]struct {
			Name      string `json:"name"`
			URL       string `json:"url"`
			Size      int64  `json:"size"`
			Checksums struct {
				SHA256 string `json:"sha256"`
			} `json:"checksums"`
		}{"server:default": {URL: "https://example/95.jar"}}},
		{ID: 98, Channel: "STABLE", Downloads: map[string]struct {
			Name      string `json:"name"`
			URL       string `json:"url"`
			Size      int64  `json:"size"`
			Checksums struct {
				SHA256 string `json:"sha256"`
			} `json:"checksums"`
		}{"server:default": {URL: "https://example/98.jar"}}},
	}

	best := pickBestPaperBuild(builds)
	if best.ID != 98 {
		t.Fatalf("got build #%d, want #98 (highest STABLE)", best.ID)
	}
}
