$ErrorActionPreference = "Stop"

$RootDir = Split-Path -Parent $PSScriptRoot
$DistDir = Join-Path $RootDir "dist"

if (Test-Path $DistDir) {
    Remove-Item -Recurse -Force $DistDir
}
New-Item -ItemType Directory -Path $DistDir | Out-Null

Push-Location $RootDir
try {
    $env:CGO_ENABLED = "0"

    Write-Host "Building MineHost for Windows (amd64)..."
    $env:GOOS = "windows"; $env:GOARCH = "amd64"
    go build -trimpath -ldflags="-s -w" -o (Join-Path $DistDir "minehost-windows-amd64.exe") ./cmd/minehost

    Write-Host "Building MineHost for Windows (arm64)..."
    $env:GOOS = "windows"; $env:GOARCH = "arm64"
    go build -trimpath -ldflags="-s -w" -o (Join-Path $DistDir "minehost-windows-arm64.exe") ./cmd/minehost

    Write-Host "Building MineHost for Linux (amd64)..."
    $env:GOOS = "linux"; $env:GOARCH = "amd64"
    go build -trimpath -ldflags="-s -w" -o (Join-Path $DistDir "minehost-linux-amd64") ./cmd/minehost

    Write-Host "Building MineHost for Linux (arm64)..."
    $env:GOOS = "linux"; $env:GOARCH = "arm64"
    go build -trimpath -ldflags="-s -w" -o (Join-Path $DistDir "minehost-linux-arm64") ./cmd/minehost

    Get-ChildItem $DistDir | Format-Table Name, Length
}
finally {
    Pop-Location
}
