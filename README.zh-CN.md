# gemini-go

[![CI](https://github.com/laull9/gemini-go/actions/workflows/ci.yml/badge.svg)](https://github.com/laull9/gemini-go/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/laull9/gemini-go)](https://github.com/laull9/gemini-go/releases/latest)

[English](./README.md) | **简体中文**

**告别 Gemini Desktop 写代码时没完没了的弹窗审批。**  
`gemini-go` 是专为 **Gemini Desktop**（macOS / Windows）打造的极轻量 Go 单二进制 **本地 MCP 守护进程 + stdio 桥接器**，核心目标就是解决高频重复审批与沙箱报错问题，把本地开发体验拉满。

## 为什么做 `gemini-go`？

在 Gemini Desktop 里做真实项目开发时，最打断心流的就是**动辄弹窗审批**（读几个文件、改几处代码、跑一下测试都要反复点确认）以及 App Sandbox 导致的 `EPERM` 权限报错。`gemini-go` 从架构上解决这两个痛点，同时把安全控制权收回到本地：

- **大幅减少烦人的审批弹窗（双工具 CQRS + 高密度批量执行）**
  - 整个 MCP 严格只暴露 **2 个工具**：`local_read`（`readOnlyHint: true`）与 `local_write`（`destructiveHint: true`）。
  - 批量读 20 个文件、代码搜索、查 Git 状态、轮询后台构建日志全部走 **`local_read`**，不触发写操作审批。
  - 通过 **`local_write(action="apply_changes")`** 在**单次调用**内完成多文件 `create` / `edit` / `delete` / `rename` + 编译测试校验（`verify_cmds`），把原本十几次零碎确认压缩成一次原子提交。
- **全面优化本地开发体验**
  - **测试失败自动回滚**：开启 `rollback_on_verify_fail: true` 后，改坏代码跑测试不过会自动把所有文件恢复原状，并直接返回完整报错输出。
  - **异步后台长任务**：`task_start` 启动耗时编译或本地开发服务器，用只读的 `task_status` / `task_logs` 查看实时日志，`task_stop` 一键清理整棵进程树。
  - **工具链环境开箱即用**：通过 `extra_paths` / `extra_env` 注入 `cargo`、`nvm`、`pyenv`、`dotnet`、Godot CLI 等，告别沙箱找不到命令的折腾。
  - **极轻量零依赖**：纯 Go 标准库实现，单二进制文件，常驻内存仅约 5–15 MB。
- **无痛绕开 App Sandbox `EPERM` 报错**
  - `gemini-go daemon` 在沙箱外常驻监听 `127.0.0.1:18766` 并校验 `0600` 权限 Bearer Token；`gemini-go bridge` 运行在 Gemini Desktop 默认沙箱内，仅通过回环网卡转发 JSON-RPC。

## 架构概览

```mermaid
flowchart LR
    Host["Gemini Desktop（App Sandbox）"] -->|stdio JSON-RPC| Bridge["gemini-go bridge"]
    Bridge -->|127.0.0.1:18766 HTTP + Bearer Token| Daemon["gemini-go daemon"]
    Daemon --> Guard["PathGuard 与 CommandGuard"]
    Guard --> Workspace["allowed_roots 白名单工作区"]
```

## 一键部署（直接拉取 GitHub Releases 预编译包）

**无需安装 Go，也无需 `git clone`。** 一键脚本会自动识别 CPU 架构、从 [GitHub Releases](https://github.com/laull9/gemini-go/releases/latest) 拉取预编译单二进制、校验 SHA-256 并注册开机自启守护进程。

### macOS（Apple Silicon / Intel）

```bash
curl -fsSL https://raw.githubusercontent.com/laull9/gemini-go/main/scripts/install_macos.sh | bash
```

脚本会自动完成：
1. 自动下载 `gemini-go-darwin-arm64` 或 `gemini-go-darwin-amd64` 到 `~/.local/bin/gemini-go` 并校验 SHA-256；
2. 初始化 `~/.config/gemini-go/config.json` 与 `~/.local/share/gemini-go/token`；
3. 生成无参桥接入口 `~/.local/bin/gemini-go-bridge`；
4. 注册并启动 `~/Library/LaunchAgents/com.local.gemini-go.plist`。

### Windows（PowerShell，x64 / ARM64）

```powershell
irm https://raw.githubusercontent.com/laull9/gemini-go/main/scripts/install_windows.ps1 | iex
```

脚本会自动完成：
1. 自动下载 `gemini-go-windows-amd64.exe` 或 `gemini-go-windows-arm64.exe` 到 `%LOCALAPPDATA%\gemini-go\bin\gemini-go.exe` 并校验 SHA-256；
2. 初始化 `%APPDATA%\gemini-go\config.json` 与 `%LOCALAPPDATA%\gemini-go\token`；
3. 生成无参桥接入口 `%LOCALAPPDATA%\gemini-go\bin\gemini-go-bridge.cmd`；
4. 注册并启动登录自启的后台计划任务 `GeminiGoDaemon`。

> **指定版本或源码编译**：可通过 `GEMINI_GO_VERSION=v0.2.0` 指定安装版本；如果你在本地克隆了仓库并修改了源码，可执行 `./scripts/install_macos.sh --from-source`（macOS）或 `$env:GEMINI_GO_FROM_SOURCE="1"; .\scripts\install_windows.ps1`（Windows）从源码构建安装。

## 在 Gemini Desktop 中接入

打开 **More → Customize → Connectors → Custom → Local MCP**：

| 字段 | macOS | Windows |
| :--- | :--- | :--- |
| **Server Name** | `gemini-go` | `gemini-go` |
| **Description** | `Lightweight 2-tool local workspace MCP` | `Lightweight 2-tool local workspace MCP` |
| **Command** | `/Users/<你的用户名>/.local/bin/gemini-go-bridge` | `C:\Users\<你的用户名>\AppData\Local\gemini-go\bin\gemini-go-bridge.cmd` |
| **Sandbox settings** | `Default` | `Default` |

保存后新开对话，直接 `@gemini-go` 即可使用（例如 `@gemini-go 用 local_read 的 tree 查看 ~/Projects`）。

> **提示**：对于不需要外置守护进程的客户端（如 Gemini CLI 或 IDE 插件），可直接运行 `gemini-go stdio`。

## 推荐：在 Gemini 自定义指令中设为优先工具

如果你不想每次都手动 `@gemini-go`，强烈建议在 **Gemini Desktop → 设置 / 自定义指令（Custom Instructions / Saved Info）** 中添加下面这段规则：

```text
当 `gemini-go` MCP（`local_read` / `local_write`）可用时，所有本地项目文件读写、代码搜索、Git 检查和命令执行请优先使用 `gemini-go`，以获得更好的权限管理与本地开发体验。读取多个文件时优先用 `local_read(read_files)` 批量读取；多文件改动与编译测试尽量合并到单次 `local_write(apply_changes)` 中；长耗时构建或开发服务器使用 `task_start` 并通过只读 `local_read(task_logs)` 查看输出，尽量减少审批弹窗。
```

## 给 AI Agent 的自动安装指引

如果你把本仓库丢给 AI Agent，让它帮你自动安装和配置 MCP，Agent 可直接遵循仓库根目录的 [`AGENTS.md`](./AGENTS.md)：

1. 识别用户操作系统（macOS / Windows，普通安装**无需**安装 Go）。
2. 执行对应的一键 Release 安装命令：macOS 运行 `curl -fsSL https://raw.githubusercontent.com/laull9/gemini-go/main/scripts/install_macos.sh | bash`，Windows 运行 `irm https://raw.githubusercontent.com/laull9/gemini-go/main/scripts/install_windows.ps1 | iex`。
3. 运行 `gemini-go status` 验证守护进程状态，并按需把项目目录和工具链写入 `config.json`。
4. 向用户返回展开后的 `gemini-go-bridge` / `gemini-go-bridge.cmd` 绝对路径、Gemini Desktop Local MCP 填入项（`Sandbox: Default`）以及上方的「自定义指令」模板。

## 工具与动作清单

### `local_read`（`readOnlyHint: true`）

| 动作 | 说明 |
| :--- | :--- |
| `describe` | 返回所有读写动作的精确 JSON 参数文档 |
| `tree` | 列出目录结构（自动跳过 `.git`、`node_modules`、`target`、`.venv` 等） |
| `read_files` | 单次批量读取最多 20 个文件（带行号与 SHA-256 校验值） |
| `search` | 代码搜索（优先调用 `rg`，无 `rg` 时自动降级为纯 Go 扫描） |
| `git_status` | 查看仓库状态（`--short --branch`），可选附带工作区/暂存区 diff |
| `task_status` | 列出所有后台任务或查询指定 `task_id` 状态 |
| `task_logs` | 读取后台任务尾部 `stdout` / `stderr` 日志（只读，不触发写审批） |

### `local_write`（`destructiveHint: true`）

| 动作 | 说明 |
| :--- | :--- |
| `write_file` | 原子创建或覆盖单个文件 |
| `batch_edit` | 多文件原子搜索替换（失败 LIFO 回滚）+ 可选 `verify_cmds` |
| `apply_changes` | 统一原子事务，单次支持 `create`/`write`/`edit`/`delete`/`rename` + `verify_cmds` + 可选 `rollback_on_verify_fail`（校验失败自动全量回滚） |
| `shell_batch` | 顺序执行多条命令（macOS/Linux 走 `zsh`/`sh`，Windows 走 `pwsh`/`powershell`/`cmd`），支持超时与进程树清理 |
| `task_start` | 启动异步后台长任务（默认 600s 超时，有界日志缓冲） |
| `task_stop` | 终止运行中的后台任务及其整个子进程树 |

## 配置与安全模型

完整配置模板见 [`config.example.json`](./config.example.json)。

- **仅限回环监听**：强制拒绝非 `127.0.0.1` / `localhost` / `[::1]` 绑定地址。
- **本地高强度 Token**：256-bit 随机 Bearer Token（`0600` 权限），恒定时间比对。
- **目录白名单（`allowed_roots`）**：Fail-closed `PathGuard`，基于 `EvalSymlinks` 防止 `..` 路径穿越和符号链接逃逸（默认仅放行 `~/Projects`）。
- **高危命令拦截（`deny_command_patterns`）**：默认拦截 `rm -rf /|~|$HOME`、`rm -rf .git`、`git push --force`、`git reset --hard`、`sudo`、`mkfs`、`dd if=`、`shutdown`、`reboot` 及 Windows `format` / `rd /s /q`。
  > **安全说明**：命令正则黑名单属于防误伤护栏，而非操作系统级硬沙箱。请将 `allowed_roots` 限制在开发项目目录内，切勿将守护进程暴露到非回环网卡。
- **工具链环境注入（`extra_paths`、`extra_env`）**：在配置文件中声明自定义工具链路径与环境变量（如 `cargo`、`nvm`、`pyenv`、`dotnet`、Godot CLI）。
- **实时只读熔断**：无需重启即可一键冻结或恢复所有写操作。
- **脱敏审计日志**：自动记录每次调用的时间、工具、动作、放行/拒绝结论、耗时与错误到 `audit.jsonl`。

## 日常管理

```bash
# 查看守护进程状态（macOS / Linux）
~/.local/bin/gemini-go status

# 一键冻结 / 恢复写操作（不中断进程）
~/.local/bin/gemini-go readonly on
~/.local/bin/gemini-go readonly off

# 查看最近审计日志
tail -n 20 ~/.local/share/gemini-go/audit.jsonl

# 停止 / 卸载 macOS LaunchAgent
launchctl bootout gui/$(id -u) ~/Library/LaunchAgents/com.local.gemini-go.plist
```

```powershell
# 查看守护进程状态（Windows）
& "$env:LOCALAPPDATA\gemini-go\bin\gemini-go.exe" status

# 一键冻结 / 恢复写操作（Windows）
& "$env:LOCALAPPDATA\gemini-go\bin\gemini-go.exe" readonly on
& "$env:LOCALAPPDATA\gemini-go\bin\gemini-go.exe" readonly off

# 停止 / 移除 Windows 计划任务
Stop-ScheduledTask -TaskName "GeminiGoDaemon"
Unregister-ScheduledTask -TaskName "GeminiGoDaemon" -Confirm:$false
```

## 本地构建与测试

```bash
go vet ./...
go test -race -v ./...
go build -ldflags="-s -w" -o gemini-go ./src
```

## 开源协议

[MIT](./LICENSE)
