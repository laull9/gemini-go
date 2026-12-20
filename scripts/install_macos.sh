#!/usr/bin/env bash
set -euo pipefail

export PATH="/opt/homebrew/bin:/usr/local/go/bin:/usr/local/bin:$PATH"

REPO_DIR="$(cd "$(dirname "$0")/.." && pwd)"
BIN_DIR="$HOME/.local/bin"
BIN_PATH="$BIN_DIR/gemini-go"
BRIDGE_WRAPPER="$BIN_DIR/gemini-go-bridge"
PLIST_DIR="$HOME/Library/LaunchAgents"
PLIST_PATH="$PLIST_DIR/com.local.gemini-go.plist"
LOG_DIR="$HOME/.local/share/gemini-go"

mkdir -p "$BIN_DIR" "$PLIST_DIR" "$LOG_DIR"

echo "==> Building gemini-go (static Go binary)..."
cd "$REPO_DIR"
go build -ldflags="-s -w" -o "$BIN_PATH" ./src
chmod 755 "$BIN_PATH"

echo "==> Initializing config and token..."
"$BIN_PATH" init

# Thin wrapper with zero arguments so Gemini Desktop Local MCP only needs a single Command path.
cat > "$BRIDGE_WRAPPER" <<EOF
#!/usr/bin/env bash
exec "$BIN_PATH" bridge
EOF
chmod 755 "$BRIDGE_WRAPPER"

echo "==> Installing LaunchAgent ($PLIST_PATH)..."
cat > "$PLIST_PATH" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>com.local.gemini-go</string>
  <key>ProgramArguments</key>
  <array>
    <string>$BIN_PATH</string>
    <string>daemon</string>
  </array>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <true/>
  <key>StandardOutPath</key>
  <string>$LOG_DIR/daemon.out.log</string>
  <key>StandardErrorPath</key>
  <string>$LOG_DIR/daemon.err.log</string>
</dict>
</plist>
EOF

launchctl bootout "gui/$(id -u)" "$PLIST_PATH" 2>/dev/null || true
launchctl bootstrap "gui/$(id -u)" "$PLIST_PATH"
sleep 1

echo "==> Checking daemon health..."
"$BIN_PATH" status

echo ""
echo "✅ Installed successfully! / 安装成功！"
echo ""
echo "[English] Connect in Gemini Desktop -> More -> Customize -> Connectors -> Custom -> Local MCP:"
echo "  Server Name: gemini-go"
echo "  Description: Lightweight 2-tool local workspace MCP"
echo "  Command:     $BRIDGE_WRAPPER"
echo "  Sandbox:     Default"
echo ""
echo "[中文指引] 在 Gemini Desktop 中打开 More（更多）-> Customize（自定义）-> Connectors（连接器）-> Custom -> Local MCP："
echo "  Server Name: gemini-go"
echo "  Description: Lightweight 2-tool local workspace MCP"
echo "  Command:     $BRIDGE_WRAPPER"
echo "  Sandbox:     Default（保持默认即可）"
echo ""
echo "Tip / 建议：在 Gemini 自定义指令（Custom Instructions）中添加「当 gemini-go 可用时优先使用它操作本地文件与命令」，详见 README.md / README.zh-CN.md。"
