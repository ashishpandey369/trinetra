package server

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSaveServerIconResizesTo64(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 120, 80))
	for y := 0; y < 80; y++ {
		for x := 0; x < 120; x++ {
			src.SetNRGBA(x, y, color.NRGBA{R: 45, G: 180, B: 100, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, src); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := SaveServerIcon(dir, bytes.NewReader(buf.Bytes())); err != nil {
		t.Fatal(err)
	}
	if !HasServerIcon(dir) {
		t.Fatal("expected HasServerIcon to return true")
	}
	data, err := os.ReadFile(filepath.Join(dir, "server-icon.png"))
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds().Dx() != 64 || img.Bounds().Dy() != 64 {
		t.Fatalf("expected 64x64 server icon, got %dx%d", img.Bounds().Dx(), img.Bounds().Dy())
	}
}

func TestDiagnoseCrash(t *testing.T) {
	cases := []struct {
		line string
		want string
	}{
		{"FAILED TO BIND TO PORT!", "Port is already in use"},
		{"java.lang.OutOfMemoryError: Java heap space", "Out of RAM"},
		{"UnsupportedClassVersionError: class file version 69.0", "Wrong Java version"},
		{"You need to agree to the EULA in order to run the server.", "EULA"},
		{"world/session.lock: already locked", "session.lock"},
	}
	for _, tc := range cases {
		got := diagnoseCrash([]LogEntry{{Level: "ERROR", Line: tc.line}})
		if !strings.Contains(got, tc.want) {
			t.Errorf("diagnoseCrash(%q) = %q, expected to contain %q", tc.line, got, tc.want)
		}
	}
}
