# MineHost

[![Total Downloads](https://img.shields.io/github/downloads/ashishpandey369/trinetra/total?style=for-the-badge&color=40b878&label=Total%20Downloads)](https://github.com/ashishpandey369/trinetra/releases)
[![Latest Release](https://img.shields.io/github/v/release/ashishpandey369/trinetra?style=for-the-badge&color=2d6a4f&label=Latest%20Release)](https://github.com/ashishpandey369/trinetra/releases/latest)
[![Latest Release Downloads](https://img.shields.io/github/downloads/ashishpandey369/trinetra/latest/total?style=for-the-badge&color=4b9ce2&label=Latest%20Downloads)](https://github.com/ashishpandey369/trinetra/releases/latest)
[![Platforms](https://img.shields.io/badge/Platform-Windows%20%7C%20Linux-1b4332?style=for-the-badge)](https://github.com/ashishpandey369/trinetra/releases/latest)
[![Release Build](https://img.shields.io/github/actions/workflow/status/ashishpandey369/trinetra/release.yml?style=for-the-badge&label=Build)](https://github.com/ashishpandey369/trinetra/actions)

A single portable executable for **Windows** and **Linux** that lets anyone host their own **Minecraft: Java Edition** server in minutes — no manual Java installation or command-line setup required.

> **[Download Latest Release](https://github.com/ashishpandey369/trinetra/releases/latest)** · **[View Detailed Download Stats](https://somsubhra.github.io/github-release-stats/?username=ashishpandey369&repository=trinetra)**

When launched, MineHost starts a local web dashboard in standalone desktop app mode (`--app`) and runs quietly in the background system tray.

## Features

- **Single Portable Executable** — Embedded web dashboard (`//go:embed`), zero external dependencies or installers.
- **Vanilla, Paper, and Fabric** — Pulls official version lists and server JARs directly from:
  - Mojang Piston Meta (Vanilla, with SHA-1 verification)
  - PaperMC Fill v3 API (Paper, with SHA-256 verification)
  - Fabric Meta v2 API (Fabric server launcher)
- **Automatic Java Setup** — Reads the exact Java major version required by Mojang metadata (including Java 25 for Minecraft 26.x, Java 21 for 1.20.5–1.21.x, Java 17 for 1.18–1.20.4, Java 8 for older releases) and downloads the matching **Eclipse Temurin JRE** automatically if not installed.
- **Set Auto Launch** — Automatically start a server when you open a selected laptop app (e.g., TLauncher, WhatsApp, Discord — native Win32 process detection & `.lnk` resolver on Windows, `/proc` & `.desktop` on Linux) **or** when Minecraft connects to a configured world/server address, with OS & in-app notifications when online or on error.
- **Easy Internet Play** — Built-in **UPnP** auto port-forwarding and one-click **playit.gg** tunnel helper (for CGNAT), plus copyable Windows Firewall & Linux `ufw` commands.
- **Background System Tray & Native Icons** — Pure-Go Win32 tray icon on Windows and GTK/AppIndicator tray helper on Linux with embedded PNG/ICO icons so servers stay alive when you close the window.
- **One-Click Self-Updater** — Click the version indicator in **Settings** to check GitHub Releases, verify `SHA256SUMS.txt`, replace the executable, and relaunch automatically.
- **Desktop App Mode & Shortcuts** — Opens in a standalone app window (`--app` mode when Chrome/Edge/Chromium is available) with a one-click **Install App** shortcut button (`-install-shortcut`).
- **Live Stats & Online Players** — Real-time CPU %, RAM usage, uptime, Paper TPS, and connected player list with one-click OP, Kick, and Ban buttons.
- **Players & Verification** — Manage Whitelist, Admins (OPs), Bans, `online-mode`, `white-list`, and `enforce-secure-profile` with live console confirmation when running, direct JSON editing when stopped, and clear guidance for official vs. TLauncher/offline servers.
- **Live Console** — Real-time Server-Sent Events (SSE) log streaming, level color coding, search box, **Errors/Warn** filter, **Download Log**, quick commands (`list`, `save-all`, `time set day`, `weather clear`), and command input.
- **1-Click Go Online & Share Joining Details** — Red/green **`Go Online`** button right in the server header opens a one-click `playit.gg` tunnel popup with live join address, ready-to-paste friend join instructions, **`Copy All Details`**, and **`Go Offline`**.
- **Cloud World Sync, Koofr Setup & 1-Click Friend Invites** — Guided free 10 GB **Koofr WebDAV** (plus GitHub Release Slot & Shared Folder) with **`Click Here to Create Account`**, **`Check Cloud Connection`**, **live 1-second heartbeat** & online friends roster (**Admin / Co-Host / Player / Revoke**), optional PIN-encrypted **`MHINV1-`** invite codes, and eye show/hide toggles on every password/PIN/token field.
- **TLauncher / Local World Importer** — Automatically scans `.minecraft/saves`, TLauncher version folders, Prism, and MultiMC, reads `level.dat` metadata, and copies worlds safely (auto-splits Nether/End for Paper; originals untouched).
- **Power-Cut Safety & Snapshot Restore** — Automatic **1-minute `save-all`** world flush, full `fsync` atomic saves, configurable map-size-based cloud auto-backup frequency, live **0%–100% upload progress bar** + **`Close Anyway`** warning modal when exiting the game, **World Folder / Auto-Saves** links, and 1-click **Snapshot Restore / Delete**.
- **Server Icon, Daily Auto-Restart & Crash Diagnostics** — Upload any image (auto-resized to `64×64` `server-icon.png`), schedule optional daily auto-restarts with 5m/1m player warnings, and get plain-English crash hints.
- **Fresh-Install Feature Tour & What's New Walkthrough** — Guided step-by-step tour with **`OK`** and **`Skip`** buttons on fresh install, plus highlights-only walkthrough on updates.
- **Visual `server.properties` Editor** — Edit common server settings with toggles/dropdowns while preserving file comments and unknown keys.
- **LAN & Local Join Addresses** — Displays `localhost:<port>`, your LAN IP address with one-click copy buttons, and an on-demand public IP check.
- **Graceful Lifecycle & Full Delete** — Start, Stop (sends `stop` with 25s graceful timeout), Restart, Force Kill, clean shutdown on `Ctrl+C`, and full server + world/files deletion with disk size preview.

## Quick Start (End Users)

Download the latest prebuilt executable from the [Releases page](https://github.com/ashishpandey369/trinetra/releases/latest) (verify integrity with `SHA256SUMS.txt`).

### Windows
1. Download `minehost-windows-amd64.exe` (or `minehost-windows-arm64.exe` for ARM PCs).
2. Double-click `minehost-windows-amd64.exe`.
3. Your browser opens automatically at `http://127.0.0.1:8080`.
4. Click **New Server**, choose **Paper** / **Fabric** / **Vanilla**, pick a Minecraft version, accept the EULA, and click **Create & Download**.
5. Click **Start**, wait for the console to say `Done!`, and connect from Minecraft to `localhost:25565`.

> Server data is stored in `%APPDATA%\MineHost` on Windows.

### Linux
1. Download `minehost-linux-amd64` (or `minehost-linux-arm64` for ARM), make it executable, and run it:
   ```bash
   chmod +x minehost-linux-amd64
   ./minehost-linux-amd64
   ```
2. Open the dashboard URL printed in the terminal (auto-opens via `xdg-open` when a desktop session is available).

> Server data is stored in `~/.local/share/minehost` (or `$XDG_DATA_HOME/minehost`) on Linux.

## CLI Options

```text
-host string      Interface to bind the dashboard HTTP server to (default "127.0.0.1")
-port int         Preferred port for the dashboard (auto-picks another if busy) (default 8080)
-data-dir string  Custom directory to store servers, Java runtimes, and config
-no-browser       Do not automatically open the web dashboard in a browser
-version          Print version and exit
```

## Playing With Friends

- **Same Wi-Fi / LAN**: Share the **LAN** address shown on the server header (e.g., `192.168.1.42:25565`). Allow TCP port `25565` (or your custom port) through Windows Defender Firewall / `ufw`.
- **Over the Internet**: Forward TCP port `25565` on your router to your host machine's LAN IP, or use a tunneling service (such as playit.gg) if you are behind CGNAT.

## Build From Source

Requires Go 1.24+.

### Linux / macOS / WSL
```bash
chmod +x scripts/build.sh
./scripts/build.sh
```

### Windows (PowerShell)
```powershell
.\scripts\build.ps1
```

Both scripts produce standalone static binaries in `dist/`:
- `minehost-windows-amd64.exe`
- `minehost-windows-arm64.exe`
- `minehost-linux-amd64`
- `minehost-linux-arm64`

## Run Tests

```bash
go test ./...
```

## Project Layout

```text
cmd/minehost/main.go         # Entrypoint, flags, HTTP server, graceful shutdown
internal/config/paths.go     # Cross-platform data directories
internal/download/           # Streaming HTTP downloads with SHA-1/SHA-256 verification
internal/java/               # Java detection & Eclipse Temurin JRE auto-installer
internal/catalog/            # Mojang, PaperMC Fill v3, and Fabric Meta v2 API clients
internal/server/             # Server lifecycle, console ring buffer, properties editor
internal/web/                # REST API, SSE log streaming, embedded web dashboard
scripts/                     # Cross-compilation scripts for Windows & Linux
```
