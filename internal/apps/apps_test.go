package apps

import "testing"

func TestMatchesAppWindowTitleAndCmdline(t *testing.T) {
	running := []string{
		"javaw.exe",
		"title:tlauncher 2.9319",
		"applicationframehost.exe",
		"title:whatsapp",
		"discord.exe",
	}

	if !MatchesApp(running, "tlauncher.exe", "TLauncher") {
		t.Fatal("expected TLauncher to match window title 'title:tlauncher 2.9319'")
	}
	if !MatchesApp(running, "whatsapp.exe", "WhatsApp") {
		t.Fatal("expected WhatsApp to match window title 'title:whatsapp'")
	}
	if !MatchesApp(running, "discord.exe", "Discord") {
		t.Fatal("expected Discord to match process 'discord.exe'")
	}
	if MatchesApp(running, "javaw.exe", "") {
		t.Fatal("generic javaw.exe wrapper must not trigger bare rule")
	}
	if MatchesApp(running, "spotify.exe", "Spotify") {
		t.Fatal("Spotify should not match when not running")
	}
	// When TLauncher hides its launcher window after clicking Enter the game,
	// the running Minecraft window must keep the TLauncher rule active!
	inGame := []string{"javaw.exe", "title:minecraft* 1.21.4 - multiplayer (3rd-party server)"}
	if !MatchesApp(inGame, "tlauncher", "TLauncher") {
		t.Fatal("expected TLauncher rule to stay active while Minecraft game window is open")
	}
	// MineHost's own title must never keep a launcher rule falsely active.
	onlyMineHost := []string{"title:minehost — minecraft server studio"}
	if MatchesApp(onlyMineHost, "tlauncher", "TLauncher") {
		t.Fatal("MineHost window title must not keep TLauncher rule active")
	}
}
