package config

import (
	"os"
	"path/filepath"
	"runtime"
)

const AppVersion = "1.5.1"

// RepoOwner and RepoName point to the GitHub repository used for self-updates.
const (
	RepoOwner = "ashishpandey369"
	RepoName  = "trinetra"
)

// UserAgent is sent on outbound API requests (required by PaperMC Fill v3).
const UserAgent = "MineHost/" + AppVersion + " (https://github.com/ashishpandey369/trinetra)"

// Paths centralizes all MineHost storage directories.
type Paths struct {
	DataDir        string
	ServersDir     string
	JavaDir        string
	CacheDir       string
	StateFile      string
	AutoLaunchFile string
	WorldSyncFile  string
}

// DefaultDataDir returns the OS-appropriate default directory for MineHost data.
func DefaultDataDir() (string, error) {
	switch runtime.GOOS {
	case "windows":
		if appData := os.Getenv("APPDATA"); appData != "" {
			return filepath.Join(appData, "MineHost"), nil
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, "AppData", "Roaming", "MineHost"), nil
	case "darwin":
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, "Library", "Application Support", "MineHost"), nil
	default:
		if xdg := os.Getenv("XDG_DATA_HOME"); xdg != "" {
			return filepath.Join(xdg, "minehost"), nil
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, ".local", "share", "minehost"), nil
	}
}

// NewPaths initializes and ensures all required MineHost directories exist.
func NewPaths(dataDir string) (*Paths, error) {
	if dataDir == "" {
		var err error
		dataDir, err = DefaultDataDir()
		if err != nil {
			return nil, err
		}
	}
	absDir, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, err
	}
	p := &Paths{
		DataDir:        absDir,
		ServersDir:     filepath.Join(absDir, "servers"),
		JavaDir:        filepath.Join(absDir, "java"),
		CacheDir:       filepath.Join(absDir, "cache"),
		StateFile:      filepath.Join(absDir, "servers.json"),
		AutoLaunchFile: filepath.Join(absDir, "autolaunch.json"),
		WorldSyncFile:  filepath.Join(absDir, "worldsync.json"),
	}
	for _, dir := range []string{p.DataDir, p.ServersDir, p.JavaDir, p.CacheDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	return p, nil
}
