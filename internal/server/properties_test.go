package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadWritePropertiesPreservesCommentsAndSanitizes(t *testing.T) {
	dir := t.TempDir()
	initial := "# Header comment\nmotd=Old MOTD\nserver-port=25565\n# Keep me\npvp=true\n"
	if err := os.WriteFile(filepath.Join(dir, "server.properties"), []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}

	err := WriteProperties(dir, map[string]string{
		"motd":        "New MOTD\ninjected=true",
		"max-players": "12",
	})
	if err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(filepath.Join(dir, "server.properties"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if !strings.Contains(text, "# Header comment") || !strings.Contains(text, "# Keep me") {
		t.Fatalf("comments were lost:\n%s", text)
	}
	if strings.Contains(text, "\ninjected=true") {
		t.Fatalf("newline injection was not sanitized:\n%s", text)
	}

	props, err := ReadProperties(dir)
	if err != nil {
		t.Fatal(err)
	}
	if props["max-players"] != "12" || props["server-port"] != "25565" || props["pvp"] != "true" {
		t.Fatalf("unexpected props: %+v", props)
	}
}

func TestConsoleBufferRingAndSubscribe(t *testing.T) {
	cb := NewConsoleBuffer(3)
	cb.Append("INFO", "line 1")
	cb.Append("INFO", "line 2")
	cb.Append("WARN", "line 3")
	cb.Append("ERROR", "line 4")

	snap, ch, unsub := cb.Subscribe()
	defer unsub()
	if len(snap) != 3 {
		t.Fatalf("snap len = %d, want 3", len(snap))
	}
	if snap[0].Line != "line 2" || snap[2].Line != "line 4" {
		t.Fatalf("unexpected ring contents: %+v", snap)
	}

	cb.Append("SYSTEM", "live line")
	got := <-ch
	if got.Line != "live line" || got.Level != "SYSTEM" {
		t.Fatalf("unexpected live entry: %+v", got)
	}
}

func TestSlugify(t *testing.T) {
	if got := slugify("  My Cool SMP!! 2027 "); got != "my-cool-smp-2027" {
		t.Fatalf("slugify = %q, want my-cool-smp-2027", got)
	}
	if got := slugify("!!!"); got != "server" {
		t.Fatalf("slugify fallback = %q, want server", got)
	}
}
