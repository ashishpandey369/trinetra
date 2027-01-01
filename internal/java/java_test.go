package java

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"
)

func TestParseMajorVersion(t *testing.T) {
	tests := []struct {
		name      string
		output    string
		wantMajor int
		wantOK    bool
	}{
		{
			name:      "Java 8 legacy format",
			output:    `java version "1.8.0_422"`,
			wantMajor: 8,
			wantOK:    true,
		},
		{
			name:      "Temurin Java 21",
			output:    `openjdk version "21.0.5" 2024-10-15 LTS`,
			wantMajor: 21,
			wantOK:    true,
		},
		{
			name:      "Temurin Java 25",
			output:    `openjdk version "25.0.1" 2025-10-21`,
			wantMajor: 25,
			wantOK:    true,
		},
		{
			name:      "Early access tag",
			output:    `openjdk version "25-ea" 2025-09-16`,
			wantMajor: 25,
			wantOK:    true,
		},
		{
			name:   "Garbage output",
			output: `not java at all`,
			wantOK: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			major, _, ok := ParseMajorVersion(tc.output)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tc.wantOK)
			}
			if ok && major != tc.wantMajor {
				t.Fatalf("major = %d, want %d", major, tc.wantMajor)
			}
		})
	}
}

func TestExtractZipRejectsTraversal(t *testing.T) {
	tmp := t.TempDir()
	zipPath := filepath.Join(tmp, "evil.zip")
	dest := filepath.Join(tmp, "out")

	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, err := zw.Create("../escape.txt")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte("boom"))
	_ = zw.Close()
	_ = f.Close()

	if err := extractZip(zipPath, dest); err == nil {
		t.Fatal("expected zip path traversal error, got nil")
	}
}

func TestExtractZipValid(t *testing.T) {
	tmp := t.TempDir()
	zipPath := filepath.Join(tmp, "ok.zip")
	dest := filepath.Join(tmp, "out")

	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, err := zw.Create("jdk-21/bin/java")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte("fake-java"))
	_ = zw.Close()
	_ = f.Close()

	if err := extractZip(zipPath, dest); err != nil {
		t.Fatalf("unexpected extract error: %v", err)
	}
	bin := findJavaBinary(dest)
	if bin == "" {
		// On Windows BinaryName() is java.exe; check the extracted file directly.
		if _, err := os.Stat(filepath.Join(dest, "jdk-21", "bin", "java")); err != nil {
			t.Fatalf("extracted file missing: %v", err)
		}
	}
}
