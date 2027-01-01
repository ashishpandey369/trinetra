package worldsync

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// MemberRole describes a friend's permissions in the shared server group.
type MemberRole string

const (
	RoleOwner   MemberRole = "owner"
	RoleAdmin   MemberRole = "admin"
	RoleCoHost  MemberRole = "cohost"
	RolePlayer  MemberRole = "player"
	RoleRevoked MemberRole = "revoked"
)

// MemberInfo tracks each MineHost friend synced to this server.
type MemberInfo struct {
	MachineID         string     `json:"machineId"`
	HostName          string     `json:"hostName"`
	MinecraftUsername string     `json:"minecraftUsername,omitempty"`
	Role              MemberRole `json:"role"`
	LastSeenAt        string     `json:"lastSeenAt"`
	ServerRunning     bool       `json:"serverRunning"`
	JoinAddress       string     `json:"joinAddress,omitempty"`
	PlayersOnline     int        `json:"playersOnline"`
	Online            bool       `json:"online,omitempty"` // computed when returning View
	IsHosting         bool       `json:"isHosting,omitempty"`
}

// LockInfo is stored as active-host.json inside the shared cloud location to prevent dual-hosting
// and share live presence + admin/co-host roles across friends' MineHost instances.
type LockInfo struct {
	ServerName     string                `json:"serverName"`
	ServerType     string                `json:"serverType"`
	MCVersion      string                `json:"mcVersion"`
	HostName       string                `json:"hostName"`
	MachineID      string                `json:"machineId"`
	OwnerMachineID string                `json:"ownerMachineId,omitempty"`
	Status         string                `json:"status"` // "active" or "released"
	Revision       int                   `json:"revision"`
	SizeBytes      int64                 `json:"sizeBytes"`
	JoinAddress    string                `json:"joinAddress,omitempty"`
	UpdatedAt      string                `json:"updatedAt"`
	Members        map[string]MemberInfo `json:"members,omitempty"`
}

// Included top-level config/player files (always synced).
var syncFiles = []string{
	"server.properties",
	"whitelist.json",
	"ops.json",
	"banned-players.json",
	"banned-ips.json",
	"eula.txt",
	"server-icon.png",
}

// Included world directories (always synced when present).
var syncWorldDirs = []string{
	"world",
	"world_nether",
	"world_the_end",
}

// Optional addon directories (synced when IncludeAddons is true).
var syncAddonDirs = []string{
	"plugins",
	"mods",
	"config",
}

// worldDirsForServer returns the standard world folders plus any custom level-name configured in server.properties.
func worldDirsForServer(serverDir string) []string {
	dirs := append([]string(nil), syncWorldDirs...)
	if data, err := os.ReadFile(filepath.Join(serverDir, "server.properties")); err == nil {
		for _, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "level-name=") {
				name := strings.TrimSpace(strings.TrimPrefix(line, "level-name="))
				// Clean and guard against path traversal.
				if name != "" && name != "world" && !strings.ContainsAny(name, `/\`) && name != "." && name != ".." {
					dirs = append(dirs, name, name+"_nether", name+"_the_end")
				}
				break
			}
		}
	}
	return dirs
}

// CreateBundleZip compresses the server's worlds, configs, player lists (and optionally plugins/mods)
// into a single zip file, excluding heavy/static files like server.jar, Java, libraries, cache, and logs.
func CreateBundleZip(serverDir, destZip string, includeAddons bool) (int64, error) {
	if err := os.MkdirAll(filepath.Dir(destZip), 0o755); err != nil {
		return 0, err
	}
	tmpPath := destZip + ".tmp"
	f, err := os.Create(tmpPath)
	if err != nil {
		return 0, fmt.Errorf("create bundle zip: %w", err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	zw := zip.NewWriter(f)
	dirs := worldDirsForServer(serverDir)
	if includeAddons {
		dirs = append(dirs, syncAddonDirs...)
	}

	for _, fn := range syncFiles {
		full := filepath.Join(serverDir, fn)
		info, err := os.Stat(full)
		if err != nil || info.IsDir() {
			continue
		}
		if err := addFileToZip(zw, full, fn); err != nil {
			_ = zw.Close()
			_ = f.Close()
			return 0, err
		}
	}

	for _, dirName := range dirs {
		fullDir := filepath.Join(serverDir, dirName)
		info, err := os.Stat(fullDir)
		if err != nil || !info.IsDir() {
			continue
		}
		err = filepath.WalkDir(fullDir, func(path string, d os.DirEntry, wErr error) error {
			if wErr != nil || d.IsDir() {
				return nil
			}
			// Skip lock files written by live Minecraft processes.
			if strings.EqualFold(d.Name(), "session.lock") {
				return nil
			}
			rel, rErr := filepath.Rel(serverDir, path)
			if rErr != nil {
				return rErr
			}
			return addFileToZip(zw, path, filepath.ToSlash(rel))
		})
		if err != nil {
			_ = zw.Close()
			_ = f.Close()
			return 0, err
		}
	}

	if err := zw.Close(); err != nil {
		_ = f.Close()
		return 0, err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return 0, err
	}
	if err := f.Close(); err != nil {
		return 0, err
	}

	st, err := os.Stat(tmpPath)
	if err != nil {
		return 0, err
	}
	if err := os.Rename(tmpPath, destZip); err != nil {
		return 0, err
	}
	cleanup = false
	return st.Size(), nil
}

func addFileToZip(zw *zip.Writer, fullPath, zipName string) error {
	src, err := os.Open(fullPath)
	if err != nil {
		return err
	}
	defer src.Close()

	info, err := src.Stat()
	if err != nil {
		return err
	}
	hdr, err := zip.FileInfoHeader(info)
	if err != nil {
		return err
	}
	hdr.Name = zipName
	hdr.Method = zip.Deflate
	hdr.Modified = info.ModTime().UTC()

	w, err := zw.CreateHeader(hdr)
	if err != nil {
		return err
	}
	_, err = io.Copy(w, src)
	return err
}

// ExtractBundleZip safely extracts a world bundle into serverDir.
// Before replacing existing worlds, it saves a rollback snapshot of the current world into .minehost-prev-backup/.
func ExtractBundleZip(zipPath, serverDir string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("open world bundle: %w", err)
	}
	defer zr.Close()

	// Validate every archive entry BEFORE touching the user's server folder.
	cleanBase := filepath.Clean(serverDir)
	for _, zf := range zr.File {
		target := filepath.Join(cleanBase, filepath.FromSlash(zf.Name))
		if target != cleanBase && !strings.HasPrefix(target, cleanBase+string(os.PathSeparator)) {
			return fmt.Errorf("unsafe archive entry blocked: %s", zf.Name)
		}
	}

	// Backup existing world folders inside .minehost-prev-backup/ before overwriting.
	// If extraction fails mid-way, automatically roll back from this backup.
	backupRoot := filepath.Join(serverDir, ".minehost-prev-backup")
	_ = os.RemoveAll(backupRoot)
	_ = os.MkdirAll(backupRoot, 0o755)
	var backedUp []string
	for _, d := range worldDirsForServer(serverDir) {
		src := filepath.Join(serverDir, d)
		if info, err := os.Stat(src); err == nil && info.IsDir() {
			if os.Rename(src, filepath.Join(backupRoot, d)) == nil {
				backedUp = append(backedUp, d)
			}
		}
	}
	rollback := func() {
		for _, d := range backedUp {
			dst := filepath.Join(serverDir, d)
			_ = os.RemoveAll(dst)
			_ = os.Rename(filepath.Join(backupRoot, d), dst)
		}
	}

	for _, zf := range zr.File {
		target := filepath.Join(cleanBase, filepath.FromSlash(zf.Name))
		if zf.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				rollback()
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			rollback()
			return err
		}
		rc, err := zf.Open()
		if err != nil {
			rollback()
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
		if err != nil {
			_ = rc.Close()
			rollback()
			return err
		}
		_, copyErr := io.Copy(out, rc)
		_ = rc.Close()
		closeErr := out.Close()
		if copyErr != nil {
			rollback()
			return copyErr
		}
		if closeErr != nil {
			rollback()
			return closeErr
		}
	}

	_ = os.WriteFile(filepath.Join(backupRoot, "BACKUP_TIME.txt"), []byte(time.Now().Format(time.RFC3339)+"\n"), 0o644)
	return nil
}
