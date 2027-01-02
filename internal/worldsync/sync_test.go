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

func TestInviteAndTeamRoles(t *testing.T) {
	shared := t.TempDir()
	dirOwner := t.TempDir()
	dirFriend := t.TempDir()

	var appliedAdmin []string
	makeMgr := func(dir, name string) *Manager {
		t.Helper()
		m, err := NewManager(filepath.Join(t.TempDir(), "ws.json"), t.TempDir(), ServerHooks{
			Dir:         func(string) string { return dir },
			Meta:        func(string) (string, string, string, bool) { return "SMP", "paper", "1.21.4", true },
			IsRunning:   func(string) bool { return false },
			StopAndWait: func(string, time.Duration) error { return nil },
			JoinAddress: func(string) string { return "smp.joinmc.link" },
			ApplyRole: func(_ string, user string, isAdmin bool) {
				if isAdmin {
					appliedAdmin = append(appliedAdmin, user)
				}
			},
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}

	owner := makeMgr(dirOwner, "Owner-PC")
	friend := makeMgr(dirFriend, "Friend-PC")

	_, err := owner.SaveConfig("smp", Config{
		Provider:          ProviderFolder,
		FolderPath:        shared,
		HostName:          "Owner-PC",
		MinecraftUsername: "Ashish",
		IncludeAddons:     true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Plain invite roundtrip
	code, err := owner.CreateInvite("smp", RoleCoHost, "Rahul", "", 25565, 4096, "Our SMP", false)
	if err != nil {
		t.Fatal(err)
	}
	inv, err := DecodeInvite(code, "")
	if err != nil {
		t.Fatalf("decode plain invite failed: %v", err)
	}
	if inv.ServerName != "SMP" || inv.GrantRole != RoleCoHost || inv.FolderPath != shared {
		t.Fatalf("unexpected invite payload: %+v", inv)
	}

	// PIN-protected invite roundtrip
	pinCode, err := owner.CreateInvite("smp", RoleAdmin, "Priya", "4321", 25565, 4096, "Our SMP", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeInvite(pinCode, ""); err != ErrInviteNeedsPIN {
		t.Fatalf("expected ErrInviteNeedsPIN, got %v", err)
	}
	if _, err := DecodeInvite(pinCode, "0000"); err != ErrInviteInvalidPIN {
		t.Fatalf("expected ErrInviteInvalidPIN, got %v", err)
	}
	invPin, err := DecodeInvite(pinCode, "4321")
	if err != nil || invPin.GrantRole != RoleAdmin {
		t.Fatalf("PIN invite decode failed: %+v err=%v", invPin, err)
	}

	// Friend accepts invite and registers in roster
	ctx := context.Background()
	if err := owner.Heartbeat(ctx, "smp"); err != nil {
		t.Fatal(err)
	}
	view, err := friend.ApplyInviteToServer(ctx, "friend-smp", inv, "Friend-PC", "Rahul")
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Members) < 2 {
		t.Fatalf("expected at least 2 members in roster, got %+v", view.Members)
	}

	// Owner promotes Friend to Admin
	ownerView, err := owner.SetMemberRole(ctx, "smp", friend.store.MachineID, RoleAdmin)
	if err != nil {
		t.Fatalf("promote failed: %v", err)
	}
	foundAdmin := false
	for _, m := range ownerView.Members {
		if m.MachineID == friend.store.MachineID && m.Role == RoleAdmin {
			foundAdmin = true
		}
	}
	if !foundAdmin {
		t.Fatalf("friend not promoted to admin: %+v", ownerView.Members)
	}

	// Friend receives promoted role on next Heartbeat and gets OP applied
	if err := friend.Heartbeat(ctx, "friend-smp"); err != nil {
		t.Fatal(err)
	}
	if len(appliedAdmin) == 0 {
		t.Fatal("expected ApplyRole(isAdmin=true) to be triggered for promoted friend")
	}

	// Owner revokes Friend -> Friend cannot pull/push anymore
	if _, err := owner.SetMemberRole(ctx, "smp", friend.store.MachineID, RoleRevoked); err != nil {
		t.Fatal(err)
	}
	if _, _, err := friend.PullAndClaim(ctx, "friend-smp", true); err == nil {
		t.Fatal("expected revoked friend to be blocked from pulling")
	}
}

func TestOneSecondHeartbeatLoop(t *testing.T) {
	shared := t.TempDir()
	dir := t.TempDir()
	m, err := NewManager(filepath.Join(t.TempDir(), "ws.json"), t.TempDir(), ServerHooks{
		Dir:         func(string) string { return dir },
		Meta:        func(string) (string, string, string, bool) { return "SMP", "paper", "1.21.4", true },
		IsRunning:   func(string) bool { return true },
		OnlineCount: func(string) int { return 2 },
		StopAndWait: func(string, time.Duration) error { return nil },
		JoinAddress: func(string) string { return "localhost:25565" },
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.SaveConfig("smp", Config{
		Provider:   ProviderFolder,
		FolderPath: shared,
		HostName:   "FastHost",
	}); err != nil {
		t.Fatal(err)
	}
	m.StartHeartbeat()
	defer m.StopHeartbeat()

	time.Sleep(2400 * time.Millisecond)
	v := m.GetView(context.Background(), "smp", true)
	if len(v.Members) != 1 || !v.Members[0].Online || v.Members[0].PlayersOnline != 2 {
		t.Fatalf("expected live 1s heartbeat member online with 2 players, got %+v", v.Members)
	}
	if v.CloudConnected == nil || !*v.CloudConnected {
		t.Fatalf("expected CloudConnected=true after 1s heartbeat, got %+v", v.CloudConnected)
	}
}

func TestSnapshotListRestoreAndDelete(t *testing.T) {
	dir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir, "world"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "world", "level.dat"), []byte("version-1"), 0o644)

	m, err := NewManager(filepath.Join(t.TempDir(), "ws.json"), t.TempDir(), ServerHooks{
		Dir:         func(string) string { return dir },
		Meta:        func(string) (string, string, string, bool) { return "SMP", "paper", "1.21.4", true },
		IsRunning:   func(string) bool { return false },
		StopAndWait: func(string, time.Duration) error { return nil },
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	path, size, err := m.CreateLocalSnapshot("smp")
	if err != nil || size == 0 {
		t.Fatalf("CreateLocalSnapshot failed: size=%d err=%v", size, err)
	}
	snapName := filepath.Base(path)

	// Modify live world, then restore snapshot.
	_ = os.WriteFile(filepath.Join(dir, "world", "level.dat"), []byte("broken-v2"), 0o644)
	snaps, err := m.ListLocalSnapshots("smp")
	if err != nil || len(snaps) != 1 || snaps[0].Name != snapName {
		t.Fatalf("unexpected snapshots list: %+v err=%v", snaps, err)
	}
	if err := m.RestoreLocalSnapshot("smp", snapName); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "world", "level.dat"))
	if string(got) != "version-1" {
		t.Fatalf("expected restored world content 'version-1', got %q", string(got))
	}
	if err := m.DeleteLocalSnapshot("smp", snapName); err != nil {
		t.Fatal(err)
	}
	if snaps, _ := m.ListLocalSnapshots("smp"); len(snaps) != 0 {
		t.Fatalf("expected 0 snapshots after delete, got %d", len(snaps))
	}
}

func TestNormalizeWebDAVURLAndRemoveServer(t *testing.T) {
	got := normalizeWebDAVURL("https://app.koofr.net/dav/Koofr/My Survival World/")
	want := "https://app.koofr.net/dav/Koofr/My%20Survival%20World"
	if got != want {
		t.Fatalf("normalizeWebDAVURL got %q, want %q", got, want)
	}
	// Already escaped should not double-encode.
	if got2 := normalizeWebDAVURL(want); got2 != want {
		t.Fatalf("double-encoded URL: got %q, want %q", got2, want)
	}

	m, err := NewManager(filepath.Join(t.TempDir(), "ws.json"), t.TempDir(), ServerHooks{
		Dir:         func(string) string { return t.TempDir() },
		Meta:        func(string) (string, string, string, bool) { return "SMP", "paper", "1.21.4", true },
		IsRunning:   func(string) bool { return false },
		StopAndWait: func(string, time.Duration) error { return nil },
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = m.SaveConfig("old", Config{Provider: ProviderFolder, FolderPath: t.TempDir()})
	m.RemoveServer("old")
	v := m.GetView(context.Background(), "old", false)
	if v.Provider != ProviderNone {
		t.Fatalf("expected deleted server sync config removed, got %+v", v.Provider)
	}
}
