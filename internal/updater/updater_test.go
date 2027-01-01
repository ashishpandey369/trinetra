package updater

import "testing"

func TestCompareVersions(t *testing.T) {
	tests := []struct {
		a, b string
		want int
	}{
		{"v1.2.0", "1.1.1", 1},
		{"1.1.1", "v1.2.0", -1},
		{"v1.2.0", "1.2.0", 0},
		{"1.2.10", "1.2.2", 1},
		{"2.0", "1.9.9", 1},
	}
	for _, tc := range tests {
		if got := CompareVersions(tc.a, tc.b); got != tc.want {
			t.Errorf("CompareVersions(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestAssetNameFor(t *testing.T) {
	if got := AssetNameFor("windows", "amd64"); got != "minehost-windows-amd64.exe" {
		t.Fatalf("unexpected windows asset: %q", got)
	}
	if got := AssetNameFor("linux", "arm64"); got != "minehost-linux-arm64" {
		t.Fatalf("unexpected linux asset: %q", got)
	}
}

func TestParseSHA256Sums(t *testing.T) {
	sums := `
0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef  minehost-linux-amd64
fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210 *minehost-windows-amd64.exe
`
	if got := parseSHA256Sums(sums, "minehost-linux-amd64"); got != "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef" {
		t.Fatalf("unexpected linux hash: %q", got)
	}
	if got := parseSHA256Sums(sums, "minehost-windows-amd64.exe"); got != "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210" {
		t.Fatalf("unexpected windows hash: %q", got)
	}
	if got := parseSHA256Sums(sums, "missing-file"); got != "" {
		t.Fatalf("expected empty hash for missing file, got %q", got)
	}
}

func TestRelaunchArgsWithPort(t *testing.T) {
	got := relaunchArgsWithPort([]string{"-data-dir", "/tmp/d", "-port", "8085"}, 8090)
	want := []string{"-data-dir", "/tmp/d", "-port", "8090", "-no-browser"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	got2 := relaunchArgsWithPort([]string{"-port=9000", "-no-browser"}, 8081)
	want2 := []string{"-no-browser", "-port", "8081"}
	if len(got2) != len(want2) {
		t.Fatalf("got %v, want %v", got2, want2)
	}
	for i := range want2 {
		if got2[i] != want2[i] {
			t.Fatalf("got %v, want %v", got2, want2)
		}
	}
}
