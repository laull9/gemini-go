# gemini-go

[![CI](https://github.com/laull9/gemini-go/actions/workflows/ci.yml/badge.svg)](https://github.com/laull9/gemini-go/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/laull9/gemini-go)](https://github.com/laull9/gemini-go/releases/latest)

**English** | [简体中文](./README.zh-CN.md)

**Stop clicking endless approval popups in Gemini Desktop.**  
`gemini-go` is an ultra-lightweight, zero-dependency Go single-binary **Local MCP daemon + stdio bridge** built to eliminate repetitive permission prompts and deliver a smooth, end-to-end local coding workflow on **macOS & Windows**.

## Why `gemini-go`?

Using Gemini Desktop for real local development often gets interrupted by constant confirmation dialogs (every file read, edit, and shell command triggers a prompt) and App Sandbox `EPERM` failures. `gemini-go` solves both while keeping safety under your local control:

- **Drastically fewer approval popups (2-Tool CQRS + High-Density Batching)**
  - Exposes strictly **2 MCP tools**: `local_read` (`readOnlyHint: true`) and `local_write` (`destructiveHint: true`).
  - Batch-read up to 20 files, search code, check Git status, and poll background build logs through **`local_read`** without triggering write prompts.
  - Combine multi-file `create` / `edit` / `delete` / `rename` + build/test verification (`verify_cmds`) into a **single `local_write(action="apply_changes")` call**—turning 10+ fragmented prompts into one atomic step.
- **Built for smooth local development**
  - **Auto-rollback on failed tests**: Set `rollback_on_verify_fail: true` so broken edits automatically revert while returning exact compiler/test errors.
  - **Async background tasks**: Start long builds or dev servers via `task_start`, inspect progress/logs via read-only `task_status` / `task_logs`, and cleanly kill process trees via `task_stop`.
  - **Custom toolchains out of the box**: Configure `extra_paths` and `extra_env` (`cargo`, `nvm`, `pyenv`, `dotnet`, Godot CLI, etc.) without fighting sandbox `PATH` issues.
  - **Zero overhead**: Pure Go standard library, zero third-party dependencies, ~5–15 MB resident memory.
- **No more App Sandbox `EPERM` errors**
  - `gemini-go daemon` runs outside the sandbox on `127.0.0.1:18766` behind a `0600` Bearer token; `gemini-go bridge` runs inside Gemini Desktop's default Local MCP sandbox and forwards JSON-RPC over loopback.

## Architecture

```mermaid
flowchart LR
    Host["Gemini Desktop (App Sandbox)"] -->|stdio JSON-RPC| Bridge["gemini-go bridge"]
    Bridge -->|HTTP + Bearer Token on 127.0.0.1:18766| Daemon["gemini-go daemon"]
    Daemon --> Guard["PathGuard & CommandGuard"]
    Guard --> Workspace["Allowed Local Projects"]
```

## Quick Start (One-Click Install from GitHub Releases)

**No Go toolchain or `git clone` required.** The install scripts automatically detect your CPU architecture, download the pre-built binary from [GitHub Releases](https://github.com/laull9/gemini-go/releases/latest), verify its SHA-256 checksum, and register the background daemon.

### macOS (Apple Silicon & Intel)

```bash
curl -fsSL https://raw.githubusercontent.com/laull9/gemini-go/main/scripts/install_macos.sh | bash
```

This script automatically:
1. Downloads `gemini-go-darwin-arm64` or `gemini-go-darwin-amd64` to `~/.local/bin/gemini-go` and verifies SHA-256
2. Initializes `~/.config/gemini-go/config.json` and `~/.local/share/gemini-go/token`
3. Creates a zero-argument bridge wrapper at `~/.local/bin/gemini-go-bridge`
4. Registers and starts the `~/Library/LaunchAgents/com.local.gemini-go.plist` LaunchAgent

### Windows (PowerShell, x64 & ARM64)

```powershell
irm https://raw.githubusercontent.com/laull9/gemini-go/main/scripts/install_windows.ps1 | iex
```

This script automatically:
1. Downloads `gemini-go-windows-amd64.exe` or `gemini-go-windows-arm64.exe` to `%LOCALAPPDATA%\gemini-go\bin\gemini-go.exe` and verifies SHA-256
2. Initializes `%APPDATA%\gemini-go\config.json` and `%LOCALAPPDATA%\gemini-go\token`
3. Creates a zero-argument bridge wrapper at `%LOCALAPPDATA%\gemini-go\bin\gemini-go-bridge.cmd`
4. Registers and starts a background Scheduled Task (`GeminiGoDaemon`) at logon

> **Pin a version or build from source:** Set `GEMINI_GO_VERSION=v0.2.0` to install a specific release tag. Developers working on a local clone can run `./scripts/install_macos.sh --from-source` (macOS) or `$env:GEMINI_GO_FROM_SOURCE="1"; .\scripts\install_windows.ps1` (Windows).

## Connect in Gemini Desktop

Open **More -> Customize -> Connectors -> Custom -> Local MCP**:

| Field | macOS | Windows |
| :--- | :--- | :--- |
| **Server Name** | `gemini-go` | `gemini-go` |
| **Description** | `Lightweight 2-tool local workspace MCP` | `Lightweight 2-tool local workspace MCP` |
| **Command** | `/Users/<your-username>/.local/bin/gemini-go-bridge` | `C:\Users\<your-username>\AppData\Local\gemini-go\bin\gemini-go-bridge.cmd` |
| **Sandbox settings** | `Default` | `Default` |

Save and start a new chat, then mention `@gemini-go` (e.g., `@gemini-go use local_read tree to inspect ~/Projects`).

> **Tip:** You can also run `gemini-go stdio` directly for MCP hosts that do not require an external loopback daemon (such as Gemini CLI or local IDE integrations).

## Recommended: Add to Gemini Custom Instructions

To let Gemini automatically prefer `gemini-go` without needing to type `@gemini-go` every time, add the following snippet to **Gemini Desktop → Settings / Saved Info / Custom Instructions**:

```text
If the `gemini-go` MCP (`local_read` / `local_write`) is available, always prefer it over built-in file or shell tools for local file reading, code search, Git inspection, editing, and running local commands, for better permission control and a smoother local development experience. Batch file reads with `local_read(read_files)`, combine multi-file edits and build/test verification into a single `local_write(apply_changes)` call, and use `task_start` + read-only `local_read(task_logs)` for long-running builds or dev servers.
```

## For AI Agents (Automated Setup)

If an AI agent is asked to install and set up this repository's MCP for a user, follow [`AGENTS.md`](./AGENTS.md):

1. Detect macOS vs Windows (no Go installation needed for end users).
2. Run the one-click release installer (`curl -fsSL https://raw.githubusercontent.com/laull9/gemini-go/main/scripts/install_macos.sh | bash` on macOS, or `irm https://raw.githubusercontent.com/laull9/gemini-go/main/scripts/install_windows.ps1 | iex` on Windows).
3. Verify daemon health with `gemini-go status`.
4. Return the expanded absolute path of `gemini-go-bridge` / `gemini-go-bridge.cmd`, the Gemini Desktop Local MCP fields (`Sandbox: Default`), and the Custom Instructions snippet above in the user's language.

## Tools & Actions

### `local_read` (`readOnlyHint: true`)

| Action | Purpose |
| :--- | :--- |
| `describe` | Return exact JSON parameter schemas for all read & write actions |
| `tree` | List directory structure (auto-skips `.git`, `node_modules`, `target`, `.venv`, etc.) |
| `read_files` | Batch-read up to 20 files with line numbers and SHA-256 hashes |
| `search` | Fast code search (uses `rg` when available, pure-Go fallback otherwise) |
| `git_status` | Repository status (`--short --branch`) with optional working/staged diff |
| `task_status` | List all background tasks or inspect a single `task_id` |
| `task_logs` | Read tail lines of `stdout` and `stderr` from a background task |

### `local_write` (`destructiveHint: true`)

| Action | Purpose |
| :--- | :--- |
| `write_file` | Atomically create or overwrite a single file |
| `batch_edit` | Atomic multi-file search/replace with LIFO rollback + optional `verify_cmds` |
| `apply_changes` | Unified atomic transaction supporting `create`, `write`, `edit`, `delete`, `rename` + `verify_cmds` + optional `rollback_on_verify_fail` |
| `shell_batch` | Run ordered shell commands (`zsh`/`sh` on macOS/Linux, `pwsh`/`powershell`/`cmd` on Windows) with timeout and process-tree cleanup |
| `task_start` | Launch a long-running async background task (default 600s timeout, bounded log buffers) |
| `task_stop` | Terminate a running background task and its child process tree |

## Configuration & Security Model

See [`config.example.json`](./config.example.json) for a full template.

- **Loopback-only binding**: Refuses to bind non-loopback addresses (`127.0.0.1`, `localhost`, `[::1]`).
- **Per-user auth token**: 256-bit random Bearer token stored with `0600` permissions, compared in constant time.
- **Directory allowlist (`allowed_roots`)**: Fail-closed `PathGuard` resolves symlinks via `EvalSymlinks` to block path traversal and symlink escapes (defaults to `~/Projects`).
- **Command guardrails (`deny_command_patterns`)**: Regex denylist blocks high-impact commands by default (`rm -rf /|~|$HOME`, `rm -rf .git`, `git push --force`, `git reset --hard`, `sudo`, `mkfs`, `dd if=`, `shutdown`, `reboot`, Windows `format` / `rd /s /q`).
  > **Security note:** Regex command filtering is a guardrail against accidental damage, not an OS-level security sandbox. Keep `allowed_roots` scoped to development directories and never expose the daemon beyond loopback.
- **Toolchain environment (`extra_paths`, `extra_env`)**: Inject custom toolchains (`cargo`, `nvm`, `pyenv`, `dotnet`, Godot CLI, etc.) into `shell_batch` and `task_start`.
- **Live read-only kill-switch**: Toggle write access immediately without restarting the daemon.
- **Audit logging**: Records timestamp, tool, action, allow/deny decision, duration, and errors to `audit.jsonl`.

## Daily Management

```bash
# Check daemon status (macOS/Linux)
~/.local/bin/gemini-go status

# Freeze / resume write operations live (no restart needed)
~/.local/bin/gemini-go readonly on
~/.local/bin/gemini-go readonly off

# Inspect recent audit events
tail -n 20 ~/.local/share/gemini-go/audit.jsonl

# Stop / uninstall LaunchAgent on macOS
launchctl bootout gui/$(id -u) ~/Library/LaunchAgents/com.local.gemini-go.plist
```

```powershell
# Check daemon status (Windows)
& "$env:LOCALAPPDATA\gemini-go\bin\gemini-go.exe" status

# Freeze / resume write operations live (Windows)
& "$env:LOCALAPPDATA\gemini-go\bin\gemini-go.exe" readonly on
& "$env:LOCALAPPDATA\gemini-go\bin\gemini-go.exe" readonly off

# Stop / remove Scheduled Task (Windows)
Stop-ScheduledTask -TaskName "GeminiGoDaemon"
Unregister-ScheduledTask -TaskName "GeminiGoDaemon" -Confirm:$false
```

## Development & Testing

```bash
go vet ./...
go test -race -v ./...
go build -ldflags="-s -w" -o gemini-go ./src
```

## License

[MIT](./LICENSE)
