package server

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"minehost/internal/catalog"
)

// LocalWorld describes an existing singleplayer Minecraft world found on this computer
// (TLauncher, official .minecraft, version instances, Prism/MultiMC).
type LocalWorld struct {
	Path       string `json:"path"`
	FolderName string `json:"folderName"`
	LevelName  string `json:"levelName"`
	Source     string `json:"source"`
	MCVersion  string `json:"mcVersion,omitempty"`
	GameMode   string `json:"gameMode,omitempty"`
	LastPlayed string `json:"lastPlayed"`
	SizeBytes  int64  `json:"sizeBytes"`
	HasNether  bool   `json:"hasNether"`
	HasEnd     bool   `json:"hasEnd"`
}

type savesRoot struct {
	dir    string
	source string
}

// localSavesRoots returns all standard Minecraft / TLauncher singleplayer saves directories on this OS.
func localSavesRoots() []savesRoot {
	var roots []savesRoot
	add := func(dir, source string) {
		if dir == "" {
			return
		}
		roots = append(roots, savesRoot{dir: filepath.Clean(dir), source: source})
	}
	scanInstances := func(versionsDir, labelPrefix string) {
		entries, err := os.ReadDir(versionsDir)
		if err != nil {
			return
		}
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			for _, sub := range []string{"saves", filepath.Join("minecraft", "saves"), filepath.Join(".minecraft", "saves")} {
				cand := filepath.Join(versionsDir, e.Name(), sub)
				if info, err := os.Stat(cand); err == nil && info.IsDir() {
					add(cand, fmt.Sprintf("%s: %s", labelPrefix, e.Name()))
				}
			}
		}
	}

	home, _ := os.UserHomeDir()
	switch runtime.GOOS {
	case "windows":
		appData := os.Getenv("APPDATA")
		if appData == "" && home != "" {
			appData = filepath.Join(home, "AppData", "Roaming")
		}
		if appData != "" {
			add(filepath.Join(appData, ".minecraft", "saves"), "TLauncher / .minecraft")
			add(filepath.Join(appData, ".tlauncher", "saves"), "TLauncher")
			add(filepath.Join(appData, ".tlauncher", "legacy", "Minecraft", "game", "saves"), "TLauncher Legacy")
			scanInstances(filepath.Join(appData, ".minecraft", "versions"), "TLauncher Version")
			scanInstances(filepath.Join(appData, "PrismLauncher", "instances"), "Prism")
			scanInstances(filepath.Join(appData, "MultiMC", "instances"), "MultiMC")
		}
	case "darwin":
		if home != "" {
			mcDir := filepath.Join(home, "Library", "Application Support", "minecraft")
			add(filepath.Join(mcDir, "saves"), "Minecraft / TLauncher")
			scanInstances(filepath.Join(mcDir, "versions"), "Version")
			add(filepath.Join(home, "Library", "Application Support", "tlauncher", "saves"), "TLauncher")
		}
	default:
		if home != "" {
			mcDir := filepath.Join(home, ".minecraft")
			add(filepath.Join(mcDir, "saves"), "TLauncher / .minecraft")
			add(filepath.Join(home, ".tlauncher", "saves"), "TLauncher")
			scanInstances(filepath.Join(mcDir, "versions"), "TLauncher Version")
			scanInstances(filepath.Join(home, ".local", "share", "PrismLauncher", "instances"), "Prism")
			scanInstances(filepath.Join(home, ".local", "share", "multimc", "instances"), "MultiMC")
		}
	}
	return roots
}

// ScanLocalWorlds discovers all existing singleplayer Minecraft worlds on this computer.
func ScanLocalWorlds(extraDirs ...string) []LocalWorld {
	roots := localSavesRoots()
	for _, d := range extraDirs {
		if strings.TrimSpace(d) != "" {
			roots = append(roots, savesRoot{dir: filepath.Clean(d), source: "Custom Folder"})
		}
	}
	return scanWorldRoots(roots)
}

func scanWorldRoots(roots []savesRoot) []LocalWorld {
	seen := make(map[string]bool)
	var out []LocalWorld

	for _, r := range roots {
		entries, err := os.ReadDir(r.dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			worldDir := filepath.Clean(filepath.Join(r.dir, e.Name()))
			key := strings.ToLower(worldDir)
			if seen[key] {
				continue
			}
			levelDat := filepath.Join(worldDir, "level.dat")
			info, err := os.Stat(levelDat)
			if err != nil || info.IsDir() {
				continue
			}
			seen[key] = true

			meta := readLevelDatMeta(levelDat)
			levelName := meta.LevelName
			if levelName == "" {
				levelName = e.Name()
			}
			lastPlayed := info.ModTime().UTC()
			if meta.LastPlayedMs > 0 {
				lastPlayed = time.UnixMilli(meta.LastPlayedMs).UTC()
			}
			hasNether := isDir(filepath.Join(worldDir, "DIM-1"))
			hasEnd := isDir(filepath.Join(worldDir, "DIM1"))

			out = append(out, LocalWorld{
				Path:       worldDir,
				FolderName: e.Name(),
				LevelName:  levelName,
				Source:     r.source,
				MCVersion:  meta.MCVersion,
				GameMode:   meta.GameMode,
				LastPlayed: lastPlayed.Format(time.RFC3339),
				SizeBytes:  dirSizeBytes(worldDir),
				HasNether:  hasNether,
				HasEnd:     hasEnd,
			})
		}
	}

	sort.Slice(out, func(i, j int) bool {
		return out[i].LastPlayed > out[j].LastPlayed
	})
	return out
}

// ImportLocalWorld copies an existing singleplayer world (e.g. from TLauncher) into a server.
// The original singleplayer world is never modified or deleted.
// For Paper servers, DIM-1 and DIM1 are split into world_nether/ and world_the_end/ automatically.
func (m *Manager) ImportLocalWorld(serverID, worldPath string) error {
	m.mu.Lock()
	ms, ok := m.servers[serverID]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("server %q not found", serverID)
	}
	if ms.status == StatusRunning || ms.status == StatusStarting || ms.status == StatusStopping {
		m.mu.Unlock()
		return fmt.Errorf("please stop the server before importing a world")
	}
	dir := ms.dir
	srvType := ms.cfg.Type
	m.mu.Unlock()

	if err := copySingleplayerWorld(worldPath, dir, srvType, true); err != nil {
		return err
	}
	ms.console.Append("SYSTEM", fmt.Sprintf("Imported local world from %s (previous world backed up in .minehost-prev-backup/).", filepath.Base(worldPath)))
	return nil
}

func copySingleplayerWorld(worldPath, serverDir string, srvType catalog.ServerType, backupExisting bool) error {
	cleanSrc := filepath.Clean(strings.TrimSpace(worldPath))
	if cleanSrc == "" {
		return fmt.Errorf("world path is required")
	}
	if info, err := os.Stat(filepath.Join(cleanSrc, "level.dat")); err != nil || info.IsDir() {
		return fmt.Errorf("selected folder is not a valid Minecraft world (missing level.dat)")
	}

	if backupExisting {
		backupRoot := filepath.Join(serverDir, ".minehost-prev-backup")
		_ = os.RemoveAll(backupRoot)
		_ = os.MkdirAll(backupRoot, 0o755)
		for _, d := range []string{"world", "world_nether", "world_the_end"} {
			src := filepath.Join(serverDir, d)
			if isDir(src) {
				_ = os.Rename(src, filepath.Join(backupRoot, d))
			}
		}
		_ = os.WriteFile(filepath.Join(backupRoot, "BACKUP_TIME.txt"), []byte(time.Now().Format(time.RFC3339)+"\n"), 0o644)
	}

	worldDst := filepath.Join(serverDir, "world")
	_ = os.RemoveAll(worldDst)
	if err := os.MkdirAll(worldDst, 0o755); err != nil {
		return err
	}

	splitDims := srvType == catalog.TypePaper
	if splitDims {
		_ = os.RemoveAll(filepath.Join(serverDir, "world_nether"))
		_ = os.RemoveAll(filepath.Join(serverDir, "world_the_end"))
	}

	err := filepath.WalkDir(cleanSrc, func(p string, d os.DirEntry, wErr error) error {
		if wErr != nil {
			return wErr
		}
		rel, err := filepath.Rel(cleanSrc, p)
		if err != nil || rel == "." {
			return err
		}
		// Never copy Minecraft's live session.lock.
		if strings.EqualFold(d.Name(), "session.lock") {
			return nil
		}

		slashRel := filepath.ToSlash(rel)
		dstPath := filepath.Join(worldDst, rel)

		if splitDims {
			if slashRel == "DIM-1" || strings.HasPrefix(slashRel, "DIM-1/") {
				dstPath = filepath.Join(serverDir, "world_nether", rel)
			} else if slashRel == "DIM1" || strings.HasPrefix(slashRel, "DIM1/") {
				dstPath = filepath.Join(serverDir, "world_the_end", rel)
			}
		}

		if d.IsDir() {
			return os.MkdirAll(dstPath, 0o755)
		}
		if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
			return err
		}
		return copyFileSimple(p, dstPath)
	})
	if err != nil {
		return fmt.Errorf("copy world files: %w", err)
	}

	// Ensure server.properties points to "world".
	_ = WriteProperties(serverDir, map[string]string{"level-name": "world"})
	return nil
}

func copyFileSimple(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

func isDir(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

func dirSizeBytes(root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(_ string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, iErr := d.Info(); iErr == nil {
			total += info.Size()
		}
		return nil
	})
	return total
}

// --- Minimal pure-Go gzipped NBT reader for level.dat metadata ---

type levelDatMeta struct {
	LevelName    string
	MCVersion    string
	GameMode     string
	LastPlayedMs int64
}

func readLevelDatMeta(path string) levelDatMeta {
	f, err := os.Open(path)
	if err != nil {
		return levelDatMeta{}
	}
	defer f.Close()

	gr, err := gzip.NewReader(f)
	if err != nil {
		return levelDatMeta{}
	}
	defer gr.Close()

	raw, err := io.ReadAll(io.LimitReader(gr, 4<<20))
	if err != nil || len(raw) < 3 {
		return levelDatMeta{}
	}

	r := bytes.NewReader(raw)
	tagType, err := r.ReadByte()
	if err != nil || tagType != 10 { // TAG_Compound
		return levelDatMeta{}
	}
	if _, err := readNBTString(r); err != nil {
		return levelDatMeta{}
	}

	var meta levelDatMeta
	parseNBTCompound(r, "", &meta, 0)
	return meta
}

func readNBTString(r *bytes.Reader) (string, error) {
	var n uint16
	if err := binary.Read(r, binary.BigEndian, &n); err != nil {
		return "", err
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return "", err
	}
	return string(b), nil
}

func parseNBTCompound(r *bytes.Reader, prefix string, meta *levelDatMeta, depth int) {
	if depth > 6 {
		return
	}
	for {
		tagType, err := r.ReadByte()
		if err != nil || tagType == 0 { // TAG_End
			return
		}
		name, err := readNBTString(r)
		if err != nil {
			return
		}
		full := name
		if prefix != "" {
			full = prefix + "." + name
		}
		switch tagType {
		case 1: // Byte
			_, _ = r.Seek(1, io.SeekCurrent)
		case 2: // Short
			_, _ = r.Seek(2, io.SeekCurrent)
		case 3: // Int
			var v int32
			_ = binary.Read(r, binary.BigEndian, &v)
			if full == "Data.GameType" {
				switch v {
				case 0:
					meta.GameMode = "Survival"
				case 1:
					meta.GameMode = "Creative"
				case 2:
					meta.GameMode = "Adventure"
				case 3:
					meta.GameMode = "Spectator"
				}
			}
		case 4: // Long
			var v int64
			_ = binary.Read(r, binary.BigEndian, &v)
			if full == "Data.LastPlayed" {
				meta.LastPlayedMs = v
			}
		case 5: // Float
			_, _ = r.Seek(4, io.SeekCurrent)
		case 6: // Double
			_, _ = r.Seek(8, io.SeekCurrent)
		case 7: // Byte Array
			var n int32
			_ = binary.Read(r, binary.BigEndian, &n)
			if n < 0 {
				return
			}
			_, _ = r.Seek(int64(n), io.SeekCurrent)
		case 8: // String
			s, err := readNBTString(r)
			if err != nil {
				return
			}
			if full == "Data.LevelName" {
				meta.LevelName = s
			} else if full == "Data.Version.Name" {
				meta.MCVersion = s
			}
		case 9: // List
			elemType, err := r.ReadByte()
			if err != nil {
				return
			}
			var n int32
			_ = binary.Read(r, binary.BigEndian, &n)
			if n < 0 {
				return
			}
			for i := int32(0); i < n; i++ {
				if !skipNBTPayload(r, elemType, depth+1) {
					return
				}
			}
		case 10: // Compound
			parseNBTCompound(r, full, meta, depth+1)
		case 11: // Int Array
			var n int32
			_ = binary.Read(r, binary.BigEndian, &n)
			if n < 0 {
				return
			}
			_, _ = r.Seek(int64(n)*4, io.SeekCurrent)
		case 12: // Long Array
			var n int32
			_ = binary.Read(r, binary.BigEndian, &n)
			if n < 0 {
				return
			}
			_, _ = r.Seek(int64(n)*8, io.SeekCurrent)
		default:
			return
		}
	}
}

func skipNBTPayload(r *bytes.Reader, tagType byte, depth int) bool {
	if depth > 8 {
		return false
	}
	switch tagType {
	case 1:
		_, err := r.Seek(1, io.SeekCurrent)
		return err == nil
	case 2:
		_, err := r.Seek(2, io.SeekCurrent)
		return err == nil
	case 3, 5:
		_, err := r.Seek(4, io.SeekCurrent)
		return err == nil
	case 4, 6:
		_, err := r.Seek(8, io.SeekCurrent)
		return err == nil
	case 7:
		var n int32
		if binary.Read(r, binary.BigEndian, &n) != nil || n < 0 {
			return false
		}
		_, err := r.Seek(int64(n), io.SeekCurrent)
		return err == nil
	case 8:
		_, err := readNBTString(r)
		return err == nil
	case 9:
		et, err := r.ReadByte()
		if err != nil {
			return false
		}
		var n int32
		if binary.Read(r, binary.BigEndian, &n) != nil || n < 0 {
			return false
		}
		for i := int32(0); i < n; i++ {
			if !skipNBTPayload(r, et, depth+1) {
				return false
			}
		}
		return true
	case 10:
		var dummy levelDatMeta
		parseNBTCompound(r, "", &dummy, depth+1)
		return true
	case 11:
		var n int32
		if binary.Read(r, binary.BigEndian, &n) != nil || n < 0 {
			return false
		}
		_, err := r.Seek(int64(n)*4, io.SeekCurrent)
		return err == nil
	case 12:
		var n int32
		if binary.Read(r, binary.BigEndian, &n) != nil || n < 0 {
			return false
		}
		_, err := r.Seek(int64(n)*8, io.SeekCurrent)
		return err == nil
	default:
		return false
	}
}
