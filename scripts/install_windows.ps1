$ErrorActionPreference = "Stop"

$RepoDir = Split-Path -Parent $PSScriptRoot
$BinDir = Join-Path $env:LOCALAPPDATA "gemini-go\bin"
$BinPath = Join-Path $BinDir "gemini-go.exe"
$BridgeWrapper = Join-Path $BinDir "gemini-go-bridge.cmd"
$TaskName = "GeminiGoDaemon"

New-Item -ItemType Directory -Force -Path $BinDir | Out-Null

Write-Host "==> Building gemini-go.exe (static Go binary)..."
Push-Location $RepoDir
try {
    go build -ldflags="-s -w" -o $BinPath ./src
} finally {
    Pop-Location
}

Write-Host "==> Initializing config and auth token..."
& $BinPath init

# Zero-argument wrapper so Gemini Desktop Local MCP only needs a single Command path.
$WrapperContent = @"
@echo off
"%~dp0gemini-go.exe" bridge
"@
Set-Content -Path $BridgeWrapper -Value $WrapperContent -Encoding ASCII

Write-Host "==> Registering background Scheduled Task ($TaskName)..."
try {
    Stop-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue
    Unregister-ScheduledTask -TaskName $TaskName -Confirm:$false -ErrorAction SilentlyContinue
} catch {}

# Stop any stray daemon process before restarting.
Get-Process -Name "gemini-go" -ErrorAction SilentlyContinue | Stop-Process -Force -ErrorAction SilentlyContinue

$Action = New-ScheduledTaskAction -Execute $BinPath -Argument "daemon"
$Trigger = New-ScheduledTaskTrigger -AtLogOn -User $env:USERNAME
$Settings = New-ScheduledTaskSettingsSet `
    -AllowStartIfOnBatteries `
    -DontStopIfGoingOnBatteries `
    -ExecutionTimeLimit (New-TimeSpan -Days 0) `
    -RestartCount 3 `
    -RestartInterval (New-TimeSpan -Minutes 1)

Register-ScheduledTask `
    -TaskName $TaskName `
    -Action $Action `
    -Trigger $Trigger `
    -Settings $Settings `
    -Description "gemini-go local MCP loopback daemon" | Out-Null

Start-ScheduledTask -TaskName $TaskName
Start-Sleep -Seconds 1

Write-Host "==> Checking daemon health..."
& $BinPath status

Write-Host ""
Write-Host "Installed successfully!" -ForegroundColor Green
Write-Host "In Gemini Desktop -> More -> Customize -> Connectors -> Custom -> Local MCP:"
Write-Host "  Name:        gemini-go"
Write-Host "  Description: Lightweight 2-tool local workspace MCP"
Write-Host "  Command:     $BridgeWrapper"
Write-Host "  Sandbox:     Default"
