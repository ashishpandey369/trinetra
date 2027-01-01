package autolaunch

import (
	"bytes"
	"encoding/binary"
	"net"
	"path/filepath"
	"testing"
	"time"
)

func buildHandshakePacket(protoVer int, host string, port uint16, nextState int) []byte {
	var body bytes.Buffer
	writeVarInt(&body, 0) // packet ID 0 = handshake
	writeVarInt(&body, protoVer)
	writeString(&body, host)
	_ = binary.Write(&body, binary.BigEndian, port)
	writeVarInt(&body, nextState)

	var frame bytes.Buffer
	writeVarInt(&frame, body.Len())
	frame.Write(body.Bytes())
	return frame.Bytes()
}

func TestNormalizeListenAddress(t *testing.T) {
	bind, display, port, err := NormalizeListenAddress("localhost:25566", 25565)
	if err != nil {
		t.Fatal(err)
	}
	if bind != ":25566" || display != "localhost:25566" || port != 25566 {
		t.Fatalf("got (%q, %q, %d), want (:25566, localhost:25566, 25566)", bind, display, port)
	}

	bind, display, port, err = NormalizeListenAddress("192.168.1.42", 25565)
	if err != nil {
		t.Fatal(err)
	}
	if bind != "192.168.1.42:25565" || display != "192.168.1.42:25565" || port != 25565 {
		t.Fatalf("unexpected IP result: (%q, %q, %d)", bind, display, port)
	}

	if _, _, _, err := NormalizeListenAddress("localhost:80", 25565); err == nil {
		t.Fatal("expected error for privileged port < 1024")
	}
}

func TestReadHandshake(t *testing.T) {
	raw := buildHandshakePacket(769, "localhost", 25565, 2)
	nextState, protoVer, err := readHandshake(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if nextState != 2 || protoVer != 769 {
		t.Fatalf("got nextState=%d protoVer=%d, want 2, 769", nextState, protoVer)
	}
}

func TestAddressListenerWakesOnLogin(t *testing.T) {
	// Find a free port.
	tmp, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := tmp.Addr().String()
	_ = tmp.Close()

	woke := make(chan bool, 1)
	ln := newAddressListener("r1", "srv1", "TestWorld", addr, false, func(ruleID, serverID, remoteAddr string, isLogin bool) {
		woke <- isLogin
	})
	if err := ln.start(); err != nil {
		t.Fatal(err)
	}
	defer ln.stop()

	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	_, err = conn.Write(buildHandshakePacket(769, "127.0.0.1", 25565, 2))
	if err != nil {
		t.Fatal(err)
	}

	select {
	case isLogin := <-woke:
		if !isLogin {
			t.Fatal("expected isLogin=true")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for address wake callback")
	}
}

func TestManagerAddToggleDeleteAndCleanup(t *testing.T) {
	tmp := t.TempDir()
	stateFile := filepath.Join(tmp, "autolaunch.json")
	mgr, err := NewManager(stateFile, ServerHooks{
		IsRunning:  func(string) bool { return false },
		ServerName: func(id string) string { return "MySMP" },
		Start:      func(string, string) error { return nil },
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	rv, err := mgr.Add(Rule{
		ServerID:    "mysmp",
		Mode:        ModeApp,
		AppName:     "TLauncher",
		ProcessName: "tlauncher",
		ExecPath:    `C:\Users\demo\AppData\Roaming\.tlauncher\TLauncher.exe`,
		Notify:      true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !rv.Enabled || rv.ServerName != "MySMP" || rv.ExecPath == "" {
		t.Fatalf("unexpected rule view: %+v", rv)
	}

	if err := mgr.Toggle(rv.ID, false); err != nil {
		t.Fatal(err)
	}
	if list := mgr.List(); len(list) != 1 || list[0].Enabled {
		t.Fatalf("expected toggled disabled rule, got %+v", list)
	}

	mgr.RemoveByServer("mysmp")
	if list := mgr.List(); len(list) != 0 {
		t.Fatalf("expected rules cleaned up on server delete, got %+v", list)
	}
}
