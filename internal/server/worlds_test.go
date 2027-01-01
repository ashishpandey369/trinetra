package server

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"minehost/internal/catalog"
)

func writeFakeLevelDat(t *testing.T, path, levelName, mcVer string, gameType int32) {
	t.Helper()
	var buf bytes.Buffer
	writeStr := func(s string) {
		_ = binary.Write(&buf, binary.BigEndian, uint16(len(s)))
		buf.WriteString(s)
	}
	// Root Compound ""
	buf.WriteByte(10)
	writeStr("")
	// Data Compound
	buf.WriteByte(10)
	writeStr("Data")
	// LevelName String
	buf.WriteByte(8)
	writeStr("LevelName")
	writeStr(levelName)
	// GameType Int
	buf.WriteByte(3)
	writeStr("GameType")
	_ = binary.Write(&buf, binary.BigEndian, gameType)
	// Version Compound
	buf.WriteByte(10)
	writeStr("Version")
	buf.WriteByte(8)
	writeStr("Name")
	writeStr(mcVer)
	buf.WriteByte(0) // end Version
	buf.WriteByte(0) // end Data
	buf.WriteByte(0) // end Root

	var gz bytes.Buffer
	gw := gzip.NewWriter(&gz)
	_, _ = gw.Write(buf.Bytes())
	_ = gw.Close()

	if err := os.WriteFile(path, gz.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestScanAndImportLocalWorldPaperSplit(t *testing.T) {
	savesDir := t.TempDir()
	worldDir := filepath.Join(savesDir, "my_house")
	_ = os.MkdirAll(filepath.Join(worldDir, "region"), 0o755)
	_ = os.MkdirAll(filepath.Join(worldDir, "DIM-1", "region"), 0o755)
	_ = os.MkdirAll(filepath.Join(worldDir, "DIM1", "region"), 0o755)
	writeFakeLevelDat(t, filepath.Join(worldDir, "level.dat"), "Ashish House", "1.21.4", 0)
	_ = os.WriteFile(filepath.Join(worldDir, "session.lock"), []byte("lock"), 0o644)
	_ = os.WriteFile(filepath.Join(worldDir, "region", "r.0.0.mca"), []byte("overworld"), 0o644)
	_ = os.WriteFile(filepath.Join(worldDir, "DIM-1", "region", "r.0.0.mca"), []byte("nether"), 0o644)
	_ = os.WriteFile(filepath.Join(worldDir, "DIM1", "region", "r.0.0.mca"), []byte("end"), 0o644)

	// Junk dir without level.dat should be ignored.
	_ = os.MkdirAll(filepath.Join(savesDir, "not_a_world"), 0o755)

	worlds := scanWorldRoots([]savesRoot{{dir: savesDir, source: "TLauncher Test"}})
	if len(worlds) != 1 {
		t.Fatalf("expected 1 world, got %d: %+v", len(worlds), worlds)
	}
	w := worlds[0]
	if w.LevelName != "Ashish House" || w.MCVersion != "1.21.4" || w.GameMode != "Survival" || !w.HasNether || !w.HasEnd {
		t.Fatalf("unexpected world metadata: %+v", w)
	}

	srvDir := t.TempDir()
	if err := copySingleplayerWorld(w.Path, srvDir, catalog.TypePaper, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(srvDir, "world", "region", "r.0.0.mca")); err != nil {
		t.Fatalf("missing overworld region: %v", err)
	}
	if _, err := os.Stat(filepath.Join(srvDir, "world_nether", "DIM-1", "region", "r.0.0.mca")); err != nil {
		t.Fatalf("missing split Paper nether region: %v", err)
	}
	if _, err := os.Stat(filepath.Join(srvDir, "world_the_end", "DIM1", "region", "r.0.0.mca")); err != nil {
		t.Fatalf("missing split Paper end region: %v", err)
	}
	if _, err := os.Stat(filepath.Join(srvDir, "world", "session.lock")); !os.IsNotExist(err) {
		t.Fatal("session.lock should not be copied")
	}
	if _, err := os.Stat(filepath.Join(srvDir, "world", "DIM-1")); !os.IsNotExist(err) {
		t.Fatal("Paper server should split DIM-1 out of world/")
	}
	// Original TLauncher world must remain untouched.
	if _, err := os.Stat(filepath.Join(worldDir, "DIM-1", "region", "r.0.0.mca")); err != nil {
		t.Fatal("original TLauncher world was modified!")
	}
}
