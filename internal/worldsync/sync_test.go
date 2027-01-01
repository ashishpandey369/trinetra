package worldsync

import (
	"archive/zip"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestBundleCreateAndExtract(t *testing.T) {
	srcDir := t.TempDir()
	dstDir := t.TempDir()
	zipPath := filepath.Join(t.TempDir(), "bundle.zip")

	_ = os.MkdirAll(filepath.Join(srcDir, "world", "region"), 0o755)
	_ = os.MkdirAll(filepath.Join(srcDir, "world_nether"), 0o755)
	_ = os.MkdirAll(filepath.Join(srcDir, "logs"), 0o755)
	_ = os.WriteFile(filepath.Join(srcDir, "world", "region", "r.0.0.mca"), []byte("house-data"), 0o644)
	_ = os.WriteFile(filepath.Join(srcDir, "world", "session.lock"), []byte("lock"), 0o644)
	_ = os.WriteFile(filepath.Join(srcDir, "world_nether", "level.dat"), []byte("nether"), 0o644)
	_ = os.WriteFile(filepath.Join(srcDir, "server.properties"), []byte("online-mode=false\n"), 0o644)
	_ = os.WriteFile(filepath.Join(srcDir, "server.jar"), []byte("should-skip"), 0o644)
	_ = os.WriteFile(filepath.Join(srcDir, "logs", "latest.log"), []byte("should-skip"), 0o644)

	size, err := CreateBundleZip(srcDir, zipPath, false)
	if err != nil || size == 0 {
		t.Fatalf("CreateBundleZip failed: size=%d err=%v", size, err)
	}

	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	names := make(map[string]bool)
	for _, f := range zr.File {
		names[f.Name] = true
	}
	_ = zr.Close()
	if !names["world/region/r.0.0.mca"] || !names["world_nether/level.dat"] || !names["server.properties"] {
		t.Fatalf("missing expected bundle entries: %+v", names)
	}
	if names["server.jar"] || names["logs/latest.log"] || names["world/session.lock"] {
		t.Fatalf("unexpected excluded file included: %+v", names)
	}

	// Put an existing file in dstDir to verify backup creation.
	_ = os.MkdirAll(filepath.Join(dstDir, "world"), 0o755)
	_ = os.WriteFile(filepath.Join(dstDir, "world", "old.txt"), []byte("old"), 0o644)

	if err := ExtractBundleZip(zipPath, dstDir); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dstDir, "world", "region", "r.0.0.mca"))
	if err != nil || string(got) != "house-data" {
		t.Fatalf("extracted house missing: %q err=%v", string(got), err)
	}
	if _, err := os.Stat(filepath.Join(dstDir, ".minehost-prev-backup", "world", "old.txt")); err != nil {
		t.Fatalf("expected rollback backup file, err=%v", err)
	}
}

func TestTwoHostHandOffCycle(t *testing.T) {
	shared := t.TempDir()
	dirA := t.TempDir()
	dirB := t.TempDir()

	_ = os.MkdirAll(filepath.Join(dirA, "world"), 0o755)
	_ = os.WriteFile(filepath.Join(dirA, "world", "house.dat"), []byte("ashish-home-v1"), 0o644)

	makeMgr := func(dir, name string) *Manager {
		t.Helper()
		m, err := NewManager(filepath.Join(t.TempDir(), "ws.json"), t.TempDir(), ServerHooks{
			Dir:         func(string) string { return dir },
			Meta:        func(string) (string, string, string, bool) { return "SMP", "paper", "1.21.11", true },
			IsRunning:   func(string) bool { return false },
			StopAndWait: func(string, time.Duration) error { return nil },
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		_, err = m.SaveConfig("smp", Config{
			Provider:   ProviderFolder,
			FolderPath: shared,
			HostName:   name,
		})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}

	hostA := makeMgr(dirA, "Ashish")
	hostB := makeMgr(dirB, "Friend")

	ctx := context.Background()
	// 1. Ashish pushes Rev 1 & releases lock.
	lock1, err := hostA.ReleaseAndPush(ctx, "smp", "closed TLauncher")
	if err != nil || lock1.Revision != 1 || lock1.Status != "released" {
		t.Fatalf("push rev 1 failed: %+v err=%v", lock1, err)
	}

	// 2. Friend pulls Rev 1 & claims lock.
	pulled, lock2, err := hostB.PullAndClaim(ctx, "smp", false)
	if err != nil || !pulled || lock2.Status != "active" {
		t.Fatalf("friend pull failed: pulled=%v lock=%+v err=%v", pulled, lock2, err)
	}
	bData, _ := os.ReadFile(filepath.Join(dirB, "world", "house.dat"))
	if string(bData) != "ashish-home-v1" {
		t.Fatalf("friend didn't receive house: %q", string(bData))
	}

	// 3. While Friend holds active lock, Ashish cannot overwrite/pull without force.
	if _, _, err := hostA.PullAndClaim(ctx, "smp", false); err == nil {
		t.Fatal("expected lock conflict error while friend is active")
	}

	// 4. Friend builds a farm, pushes Rev 2 & releases lock.
	_ = os.WriteFile(filepath.Join(dirB, "world", "house.dat"), []byte("ashish-home+friend-farm-v2"), 0o644)
	lock3, err := hostB.ReleaseAndPush(ctx, "smp", "friend done")
	if err != nil || lock3.Revision != 2 {
		t.Fatalf("friend push rev 2 failed: %+v err=%v", lock3, err)
	}

	// 5. Ashish regains host and gets both house + farm!
	pulled, _, err = hostA.PullAndClaim(ctx, "smp", false)
	if err != nil || !pulled {
		t.Fatalf("ashish regain failed: pulled=%v err=%v", pulled, err)
	}
	aData, _ := os.ReadFile(filepath.Join(dirA, "world", "house.dat"))
	if string(aData) != "ashish-home+friend-farm-v2" {
		t.Fatalf("ashish didn't receive farm: %q", string(aData))
	}
}
