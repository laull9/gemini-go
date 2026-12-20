$ErrorActionPreference = "Stop"

$Repo = if ($env:GEMINI_GO_REPO) { $env:GEMINI_GO_REPO } else { "laull9/gemini-go" }
$Version = if ($env:GEMINI_GO_VERSION) { $env:GEMINI_GO_VERSION } else { "latest" }
$FromSource = ($env:GEMINI_GO_FROM_SOURCE -eq "1")

$BinDir = Join-Path $env:LOCALAPPDATA "gemini-go\bin"
$BinPath = Join-Path $BinDir "gemini-go.exe"
$BridgeWrapper = Join-Path $BinDir "gemini-go-bridge.cmd"
$TaskName = "GeminiGoDaemon"

New-Item -ItemType Directory -Force -Path $BinDir | Out-Null

# Stop any running daemon before replacing binary.
try { Stop-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue } catch {}
Get-Process -Name "gemini-go" -ErrorAction SilentlyContinue | Stop-Process -Force -ErrorAction SilentlyContinue

if ($FromSource) {
    $RepoDir = if ($PSScriptRoot) { Split-Path -Parent $PSScriptRoot } else { (Get-Location).Path }
    Write-Host "==> Building gemini-go.exe from source ($RepoDir)..."
    Push-Location $RepoDir
    try {
        go build -trimpath -ldflags="-s -w" -o $BinPath ./src
    } finally {
        Pop-Location
    }
} else {
    $Arch = "amd64"
    try {
        $osArch = [System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString()
        if ($osArch -eq "Arm64") { $Arch = "arm64" }
    } catch {
        if ($env:PROCESSOR_ARCHITECTURE -eq "ARM64") { $Arch = "arm64" }
    }

    $Asset = "gemini-go-windows-$Arch.exe"
    $BaseUrl = if ($Version -eq "latest") {
        "https://github.com/$Repo/releases/latest/download"
    } else {
        "https://github.com/$Repo/releases/download/$Version"
    }

    $TmpDir = Join-Path ([System.IO.Path]::GetTempPath()) ("gemini-go-install-" + [System.Guid]::NewGuid().ToString("N"))
    New-Item -ItemType Directory -Force -Path $TmpDir | Out-Null
    try {
        $TmpBin = Join-Path $TmpDir $Asset
        Write-Host "==> Downloading $Asset ($Version) from GitHub Releases..."
        Invoke-WebRequest -UseBasicParsing -Uri "$BaseUrl/$Asset" -OutFile $TmpBin

        $TmpSums = Join-Path $TmpDir "checksums.txt"
        try {
            Invoke-WebRequest -UseBasicParsing -Uri "$BaseUrl/checksums.txt" -OutFile $TmpSums
            $MatchLine = Get-Content $TmpSums | Where-Object { $_ -match "\s+$([regex]::Escape($Asset))$" } | Select-Object -First 1
            if ($MatchLine) {
                $Expected = ($MatchLine -split "\s+")[0].ToLowerInvariant()
                $Actual = (Get-FileHash -Algorithm SHA256 -Path $TmpBin).Hash.ToLowerInvariant()
                if ($Expected -ne $Actual) {
                    throw "Checksum mismatch for ${Asset}: expected $Expected, got $Actual"
                }
                Write-Host "==> SHA-256 checksum verified."
            }
        } catch {
            if ($_.Exception.Message -like "Checksum mismatch*") { throw }
        }

        Move-Item -Force -Path $TmpBin -Destination $BinPath
        Unblock-File -Path $BinPath -ErrorAction SilentlyContinue
    } finally {
        Remove-Item -Recurse -Force -Path $TmpDir -ErrorAction SilentlyContinue
    }
}

Write-Host "==> Initializing config and auth token..."
& $BinPath init

# Zero-argument wrapper so Gemini Desktop Local MCP only needs a single Command path.
$WrapperContent = @"
@echo off
"%~dp0gemini-go.exe" bridge
"@
Set-Content -Path $BridgeWrapper -Value $WrapperContent -Encoding ASCII

Write-Host "==> Registering silent background Scheduled Task ($TaskName)..."
try {
    Unregister-ScheduledTask -TaskName $TaskName -Confirm:$false -ErrorAction SilentlyContinue
} catch {}

# Launch via GUI-subsystem wscript.exe (SW_HIDE = 0) so no console window flashes or stays open.
$DaemonVbs = Join-Path $BinDir "gemini-go-daemon.vbs"
$VbsContent = @'
Set fso = CreateObject("Scripting.FileSystemObject")
dir = fso.GetParentFolderName(WScript.ScriptFullName)
cmd = """" & dir & "\gemini-go.exe"" daemon"
CreateObject("WScript.Shell").Run cmd, 0, True
'@
Set-Content -Path $DaemonVbs -Value $VbsContent -Encoding ASCII

$WScript = Join-Path $env:SystemRoot "System32\wscript.exe"
if (Test-Path $WScript) {
    $Action = New-ScheduledTaskAction -Execute $WScript -Argument "//B //Nologo `"$DaemonVbs`""
} else {
    $Action = New-ScheduledTaskAction -Execute "powershell.exe" -Argument "-NoProfile -WindowStyle Hidden -Command `"& '$BinPath' daemon`""
}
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
Start-Sleep -Seconds 2

Write-Host "==> Checking daemon health..."
& $BinPath status

Write-Host ""
Write-Host "Installed successfully! / 安装成功！" -ForegroundColor Green
Write-Host ""
Write-Host "[English] Connect in Gemini Desktop -> More -> Customize -> Connectors -> Custom -> Local MCP:"
Write-Host "  Server Name: gemini-go"
Write-Host "  Description: Lightweight 2-tool local workspace MCP"
Write-Host "  Command:     $BridgeWrapper"
Write-Host "  Sandbox:     Default"
Write-Host ""
Write-Host "[中文指引] 在 Gemini Desktop 中打开 More（更多）-> Customize（自定义）-> Connectors（连接器）-> Custom -> Local MCP："
Write-Host "  Server Name: gemini-go"
Write-Host "  Description: Lightweight 2-tool local workspace MCP"
Write-Host "  Command:     $BridgeWrapper"
Write-Host "  Sandbox:     Default（保持默认即可）"
Write-Host ""
Write-Host "Tip / 建议：在 Gemini 自定义指令（Custom Instructions）中添加「当 gemini-go 可用时优先使用它操作本地文件与命令」，详见 README.md / README.zh-CN.md。"
