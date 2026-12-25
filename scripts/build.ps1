param(
    [string]$GoBin = "go"
)
$ErrorActionPreference = "Stop"

Write-Host "==> Building embedded Web UI..."
Push-Location web
if (!(Test-Path node_modules)) { npm install }
npm run build
Pop-Location

New-Item -ItemType Directory -Force -Path dist | Out-Null

Write-Host "==> Building Windows binary..."
$env:CGO_ENABLED = "0"
& $GoBin build -ldflags="-s -w" -o dist/dockpilot-windows-amd64.exe ./cmd/dockpilot

Write-Host "==> Cross-compiling Linux amd64 single binary..."
$env:GOOS = "linux"
$env:GOARCH = "amd64"
& $GoBin build -ldflags="-s -w" -o dist/dockpilot-linux-amd64 ./cmd/dockpilot

Remove-Item Env:GOOS, Env:GOARCH -ErrorAction SilentlyContinue
Write-Host "==> Build complete:"
Get-ChildItem dist | Format-Table Name, Length
