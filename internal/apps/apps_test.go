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
}
