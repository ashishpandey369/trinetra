package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestValidateUsernameAndOfflineUUID(t *testing.T) {
	if got, err := ValidateUsername("  Steve_123 "); err != nil || got != "Steve_123" {
		t.Fatalf("expected valid username Steve_123, got %q err=%v", got, err)
	}
	for _, bad := range []string{"ab", "this_name_is_way_too_long", "bad name", "bad-name"} {
		if _, err := ValidateUsername(bad); err == nil {
			t.Errorf("expected error for invalid username %q", bad)
		}
	}
	uuid := OfflineUUID("Steve")
	if len(uuid) != 36 || strings.Count(uuid, "-") != 4 {
		t.Fatalf("unexpected UUID format: %q", uuid)
	}
	if uuid != OfflineUUID("Steve") {
		t.Fatal("OfflineUUID should be deterministic")
	}
}

func TestPlayerActionOfflineAndReadVerification(t *testing.T) {
	dir := t.TempDir()
	mgr := &Manager{servers: map[string]*managedServer{
		"srv1": {
			cfg:     Config{ID: "srv1", Name: "Test"},
			dir:     dir,
			status:  StatusStopped,
			console: NewConsoleBuffer(50),
		},
	}}

	info, err := mgr.PlayerAction("srv1", "whitelist-add", "Alex_01", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(info.Whitelist) != 1 || info.Whitelist[0].Name != "Alex_01" {
		t.Fatalf("expected Alex_01 in whitelist, got %+v", info.Whitelist)
	}

	// Case-insensitive duplicate updates instead of duplicating.
	info, err = mgr.PlayerAction("srv1", "whitelist-add", "alex_01", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(info.Whitelist) != 1 {
		t.Fatalf("expected 1 deduplicated entry, got %+v", info.Whitelist)
	}

	info, err = mgr.PlayerAction("srv1", "op", "Alex_01", "")
	if err != nil || len(info.Ops) != 1 {
		t.Fatalf("expected OP entry, got %+v err=%v", info.Ops, err)
	}

	info, err = mgr.PlayerAction("srv1", "ban", "Griefer99", "tnt")
	if err != nil || len(info.Banned) != 1 || info.Banned[0].Reason != "tnt" {
		t.Fatalf("expected ban entry, got %+v err=%v", info.Banned, err)
	}

	// BOM-prefixed JSON still parses cleanly.
	bom := append([]byte{0xEF, 0xBB, 0xBF}, []byte(`[{"uuid":"abc","name":"BomUser"}]`)...)
	if err := os.WriteFile(filepath.Join(dir, "whitelist.json"), bom, 0o644); err != nil {
		t.Fatal(err)
	}
	check, err := mgr.ReadVerification("srv1")
	if err != nil || len(check.Whitelist) != 1 || check.Whitelist[0].Name != "BomUser" {
		t.Fatalf("BOM parse failed: %+v err=%v", check.Whitelist, err)
	}
}

func TestPlayerActionRejectsWhileStarting(t *testing.T) {
	mgr := &Manager{servers: map[string]*managedServer{
		"srv1": {
			cfg:     Config{ID: "srv1", Name: "Test"},
			dir:     t.TempDir(),
			status:  StatusStarting,
			console: NewConsoleBuffer(10),
		},
	}}
	if _, err := mgr.PlayerAction("srv1", "whitelist-add", "Steve", ""); err == nil {
		t.Fatal("expected error while server is starting")
	}
}

func TestWaitForLivePlayerUpdateRejectsUnknownPlayer(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "server.properties"), []byte("online-mode=true\n"), 0o644)
	ch := make(chan LogEntry, 2)
	ch <- LogEntry{Level: "INFO", Line: "[12:00:00 INFO]: That player does not exist"}
	_, err := waitForLivePlayerUpdate(dir, "whitelist-add", "FakeTLauncherUser", ch, time.Second)
	if err == nil || !strings.Contains(err.Error(), "Online Mode OFF") {
		t.Fatalf("expected helpful offline-mode error, got: %v", err)
	}
}
