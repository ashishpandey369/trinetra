package server

import "testing"

func TestTrackPlayerAndTPS(t *testing.T) {
	ms := &managedServer{onlinePlayers: make(map[string]struct{})}
	ms.trackPlayerAndTPS("[12:01:02 INFO]: Steve joined the game")
	ms.trackPlayerAndTPS("[12:01:05 INFO]: Alex_01 joined the game")
	ms.trackPlayerAndTPS("[12:02:00 INFO]: TPS from last 1m, 5m, 15m: *20.0, 20.0, 19.9")

	got := ms.sortedOnlinePlayersLocked()
	if len(got) != 2 || got[0] != "Alex_01" || got[1] != "Steve" {
		t.Fatalf("unexpected online players: %+v", got)
	}
	if ms.lastTPS != "20.0" {
		t.Fatalf("unexpected TPS: %q", ms.lastTPS)
	}

	ms.trackPlayerAndTPS("[12:03:00 INFO]: steve left the game")
	got = ms.sortedOnlinePlayersLocked()
	if len(got) != 1 || got[0] != "Alex_01" {
		t.Fatalf("expected Steve removed, got %+v", got)
	}
}

func TestParseMaxPlayers(t *testing.T) {
	if got := parseMaxPlayers(map[string]string{"max-players": "32"}); got != 32 {
		t.Fatalf("got %d, want 32", got)
	}
	if got := parseMaxPlayers(map[string]string{}); got != 20 {
		t.Fatalf("got default %d, want 20", got)
	}
}
