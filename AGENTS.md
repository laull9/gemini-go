# AGENTS.md — Guide for AI Agents / 给 AI Agent 的操作指引

> **English** | [简体中文](#简体中文指引)

This file instructs AI agents (Gemini Desktop, Gemini CLI, Claude Code, Cursor, Codex, etc.) on how to **install, configure, verify, and operate** the `gemini-go` MCP server on behalf of a user.

---

## English Guide

### 1. When the User Asks You to Install `gemini-go` MCP

Follow these steps in order:

1. **Detect OS**:
   - Detect `macOS` vs `Windows`. End users do **not** need Go installed because the installer downloads pre-built binaries directly from GitHub Releases.
2. **Run the one-click release installer**:
   - **macOS**:
     ```bash
     curl -fsSL https://raw.githubusercontent.com/laull9/gemini-go/main/scripts/install_macos.sh | bash
     ```
   - **Windows (PowerShell)**:
     ```powershell
     irm https://raw.githubusercontent.com/laull9/gemini-go/main/scripts/install_windows.ps1 | iex
     ```
   - *(Only if modifying `gemini-go` source locally: use `./scripts/install_macos.sh --from-source` or `$env:GEMINI_GO_FROM_SOURCE="1"; .\scripts\install_windows.ps1`, which requires Go 1.24+.)*
3. **Verify the daemon is healthy**:
   - **macOS**: `~/.local/bin/gemini-go status`
   - **Windows**: `& "$env:LOCALAPPDATA\gemini-go\bin\gemini-go.exe" status`
   - Confirm JSON output shows `listen_addr: "127.0.0.1:18766"`, `readonly_mode: false`, and expected `allowed_roots`.
4. **Customize `config.json` if needed**:
   - Config path: `~/.config/gemini-go/config.json` (macOS) or `%APPDATA%\gemini-go\config.json` (Windows).
   - If the user's projects live outside `~/Projects`, add those directories to `allowed_roots` (never add `/` or the entire home directory unless explicitly requested).
   - If the user relies on toolchains like `cargo`, `nvm`, `pyenv`, `dotnet`, or Godot CLI, add them to `extra_paths` / `extra_env`.
   - Restart the daemon after editing `config.json`.
5. **Hand back exact setup steps to the user (in the user's language)**:
   - Tell the user to open **Gemini Desktop → More → Customize → Connectors → Custom → Local MCP** and fill in:
     - **Server Name**: `gemini-go`
     - **Description**: `Lightweight 2-tool local workspace MCP`
     - **Command**: the **expanded absolute path** printed by the install script (`~/.local/bin/gemini-go-bridge` on macOS; `%LOCALAPPDATA%\gemini-go\bin\gemini-go-bridge.cmd` on Windows — always expand `~` or `%LOCALAPPDATA%` to the real path!)
     - **Sandbox settings**: `Default`
   - Also provide the **Custom Instructions** snippet from `README.md` (or `README.zh-CN.md` for Chinese users) so Gemini automatically prefers `gemini-go` in future chats.

### 2. Best Practices When Using `gemini-go`

- **Read first via `local_read`** (`readOnlyHint: true`): use `tree`, `read_files` (up to 20 files per call), `search`, `git_status`, `task_status`, and `task_logs` to avoid write approval popups.
- **Batch writes into `local_write(action="apply_changes")`**: combine `create`, `write`, `edit`, `delete`, `rename`, and `verify_cmds` into a single atomic call. Enable `rollback_on_verify_fail: true` for risky refactors.
- **Use background tasks for long commands**: use `task_start` for long builds/dev servers, poll with `local_read(action="task_status" / "task_logs")`, and clean up with `task_stop`.
- **Never restart the running `gemini-go` daemon from inside `local_write`**: stopping the daemon terminates the active HTTP request mid-flight. Ask the user to run `./scripts/install_macos.sh` or `install_windows.ps1` in their terminal when upgrading the daemon binary.

---

## 简体中文指引

### 1. 当用户要求你安装 / 配置本仓库的 `gemini-go` MCP 时

请按以下顺序执行：

1. **识别操作系统**：
   - 判断 macOS 还是 Windows。普通用户**无需安装 Go**，安装脚本会直接从 GitHub Releases 拉取预编译二进制并校验 SHA-256。
2. **执行一键 Release 安装命令**：
   - **macOS**：
     ```bash
     curl -fsSL https://raw.githubusercontent.com/laull9/gemini-go/main/scripts/install_macos.sh | bash
     ```
   - **Windows（PowerShell）**：
     ```powershell
     irm https://raw.githubusercontent.com/laull9/gemini-go/main/scripts/install_windows.ps1 | iex
     ```
   - *（仅当需要从本地修改后的源码编译时，才加 `--from-source` 或 `$env:GEMINI_GO_FROM_SOURCE="1"`，此时需要 Go 1.24+。）*
3. **验证守护进程健康状态**：
   - **macOS**：`~/.local/bin/gemini-go status`
   - **Windows**：`& "$env:LOCALAPPDATA\gemini-go\bin\gemini-go.exe" status`
   - 确认返回 JSON 中包含 `listen_addr: "127.0.0.1:18766"`、`readonly_mode: false` 及预期的 `allowed_roots`。
4. **按需调整 `config.json`**：
   - 配置文件位置：macOS 为 `~/.config/gemini-go/config.json`，Windows 为 `%APPDATA%\gemini-go\config.json`。
   - 若用户项目不在 `~/Projects` 下，按需追加到 `allowed_roots`（除非用户明确要求，不要直接放行根目录 `/` 或整个用户主目录）。
   - 若涉及 `cargo`、`nvm`、`pyenv`、`dotnet`、Godot CLI 等工具链，补充到 `extra_paths` / `extra_env`，修改后重启守护进程。
5. **向用户输出清晰的中文接入指引**：
   - 引导用户打开 **Gemini Desktop → More（更多）→ Customize（自定义）→ Connectors（连接器）→ Custom（自定义）→ Local MCP**，并填入：
     - **Server Name**：`gemini-go`
     - **Description**：`Lightweight 2-tool local workspace MCP`
     - **Command**：填写安装脚本输出的**展开后的绝对路径**（macOS 为 `/Users/<用户名>/.local/bin/gemini-go-bridge`；Windows 为 `C:\Users\<用户名>\AppData\Local\gemini-go\bin\gemini-go-bridge.cmd`，注意不要保留 `~` 或 `%LOCALAPPDATA%` 变量）
     - **Sandbox settings**：保持 `Default`
   - 同时把 `README.zh-CN.md` 中的**「Gemini 自定义指令」**模板直接贴给用户，方便用户一次配置好长期优先使用 `gemini-go`。

### 2. 日常调用 `gemini-go` 的最佳实践

- **读操作一律走 `local_read`**：优先用 `read_files`（单次最多 20 个文件）、`tree`、`search`、`git_status`、`task_status`、`task_logs`，完全不触发写操作审批。
- **写操作尽量合并进单次 `local_write(action="apply_changes")`**：把多文件 `create`/`write`/`edit`/`delete`/`rename` 与 `verify_cmds` 打包成一次原子事务；高风险重构可开启 `rollback_on_verify_fail: true`。
- **长耗时构建与开发服务器走异步任务**：用 `task_start` 启动，用只读 `task_status`/`task_logs` 轮询日志，结束时用 `task_stop` 清理进程树。
- **切勿在 `local_write` 内部重启正在运行的 `gemini-go` 守护进程**：这会直接中断当前 MCP 请求响应；升级二进制后应提示用户在本地终端执行一键安装脚本完成热替换。
