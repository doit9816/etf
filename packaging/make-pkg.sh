#!/bin/sh
# 生成 macOS 双击安装包（.pkg）：装一个标准 .app 到「应用程序」，带图标、可双击启动
# 用法: sh packaging/make-pkg.sh <payload目录> <输出.pkg> [版本号]
#   payload 目录需含: etf etf-gui etfnet-core etfnet-cli
# 产物双击后用系统「安装器」装到 /Applications/etf 快传.app，
# 同时在 /usr/local/bin 建命令行快捷入口，自带 etf-uninstall 卸载入口。
set -eu

if [ "$#" -lt 2 ]; then
  echo "用法: $0 <payload目录> <输出.pkg> [版本号]" >&2
  exit 2
fi

PAYLOAD=$1
OUT=$2
VER=${3:-1.0.0}
IDENT="com.doit9816.etf"
APPNAME="etf 快传.app"
HERE=$(cd "$(dirname "$0")" && pwd)

if ! command -v pkgbuild >/dev/null 2>&1; then
  echo "错误: 找不到 pkgbuild（需 macOS + Xcode 命令行工具）" >&2
  exit 1
fi
for f in etf etf-gui etfnet-core etfnet-cli; do
  [ -f "$PAYLOAD/$f" ] || { echo "错误: payload 缺少 $f" >&2; exit 1; }
done
[ -f "$HERE/etf.icns" ] || { echo "错误: 缺少图标 $HERE/etf.icns" >&2; exit 1; }

WORK=$(mktemp -d "${TMPDIR:-/tmp}/etf-pkg.XXXXXX")
trap 'rm -rf "$WORK"' EXIT INT TERM

APP="$WORK/root/$APPNAME"
MACOS="$APP/Contents/MacOS"
RES="$APP/Contents/Resources"
mkdir -p "$MACOS" "$RES"

# 主程序、GUI、网络核心都放进 .app（findBundledBin 从可执行文件同目录找核心）
cp "$PAYLOAD/etf" "$PAYLOAD/etf-gui" "$PAYLOAD/etfnet-core" "$PAYLOAD/etfnet-cli" "$MACOS/"
chmod 755 "$MACOS/"*

# 图标
cp "$HERE/etf.icns" "$RES/etf.icns"

# Info.plist
cat > "$APP/Contents/Info.plist" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleName</key><string>etf 快传</string>
	<key>CFBundleDisplayName</key><string>etf 快传</string>
	<key>CFBundleExecutable</key><string>launch</string>
	<key>CFBundleIdentifier</key><string>$IDENT</string>
	<key>CFBundleIconFile</key><string>etf.icns</string>
	<key>CFBundlePackageType</key><string>APPL</string>
	<key>CFBundleVersion</key><string>$VER</string>
	<key>CFBundleShortVersionString</key><string>$VER</string>
	<key>LSMinimumSystemVersion</key><string>10.13</string>
	<key>NSHighResolutionCapable</key><true/>
</dict>
</plist>
EOF

# 启动器：
#  - 若网络核心已在运行（etfnet-cli node 能查到 VIP）→ 普通用户直接启动 GUI，
#    无需 root、不弹密码框（组网核心已常驻，GUI 只是复用）。
#  - 若核心未运行（冷启动/重启后首次）→ 才用系统授权弹窗提权启动 GUI，
#    由 GUI 首次组网创建虚拟网卡（这一步才需要管理员密码）。
#  - 已是 root 时直接启动。
cat > "$MACOS/launch" <<'LAUNCH'
#!/bin/sh
DIR="$(cd "$(dirname "$0")" && pwd)"
H="$HOME"

# 已是 root：直接跑
if [ "$(id -u)" -eq 0 ]; then
  exec "$DIR/etf-gui"
fi

# 关键：核心已在运行则普通用户直接启动，避免每次双击都弹密码框、且提权易失败退出
# etfnet-cli node 不需 root，能查到 "Virtual IP" 即视为核心可用
if "$DIR/etfnet-cli" node 2>/dev/null | grep -q "Virtual IP"; then
  exec env HOME="$H" "$DIR/etf-gui"
fi

# 冷启动：核心未运行，需要 root 创建虚拟网卡，弹一次系统授权。
# 注意：不能在此 shell 里用 nohup ... & 启动 GUI——osascript 的
# `do shell script ... with administrator privileges` 退出时会杀掉它创建的
# 整个进程组，nohup 报 "can't detach from console" 后子进程随即被杀，
# 表现为「输完密码程序就退出」。改用 launchctl submit 交给 launchd 托管，
# 进程脱离该进程组、可稳定常驻。
GUI="$DIR/etf-gui"
HELPER="$TMPDIR/etf-launch-helper.sh"
[ -n "$TMPDIR" ] || HELPER="/tmp/etf-launch-helper.sh"
# heredoc 不加引号：生成时展开 $H/$GUI，双引号会保留 → helper 里得到带引号的绝对路径
cat > "$HELPER" <<HELPER_EOF
#!/bin/sh
launchctl remove com.doit9816.etf.gui 2>/dev/null || true
launchctl submit -l com.doit9816.etf.gui -- env HOME="$H" "$GUI"
HELPER_EOF
chmod 755 "$HELPER"
osascript -e "do shell script \"$HELPER\" with administrator privileges" >/dev/null 2>&1
rm -f "$HELPER" 2>/dev/null || true
LAUNCH
chmod 755 "$MACOS/launch"

# ad-hoc 代码签名：macOS 15 要求 app 有有效代码身份，否则「屏幕录制」等
# TCC 权限请求会被系统静默忽略——不弹授权框、应用也不进系统设置列表。
# 无 Apple Developer 证书时 ad-hop(-s -) 是唯一选择，权限需用户手动授权一次。
if command -v codesign >/dev/null 2>&1; then
  codesign --force --deep --sign - "$APP" 2>/dev/null || echo "警告: ad-hoc 签名失败，权限弹窗可能不出现"
fi

# 安装后脚本：命令行入口 + 卸载脚本
mkdir -p "$WORK/scripts"
cat > "$WORK/scripts/postinstall" <<EOF
#!/bin/sh
set -e
APP="/Applications/$APPNAME"
M="\$APP/Contents/MacOS"
B=/usr/local/bin
chmod 755 "\$M/launch" "\$M/etf" "\$M/etf-gui" "\$M/etfnet-core" "\$M/etfnet-cli" 2>/dev/null || true
mkdir -p "\$B"
for f in etf etf-gui etfnet-core etfnet-cli; do
  rm -f "\$B/\$f"
  ln -sf "\$M/\$f" "\$B/\$f"
done
cat > "\$B/etf-uninstall" <<'UNINSTALL'
#!/bin/sh
rm -rf "/Applications/$APPNAME"
rm -f /usr/local/bin/etf /usr/local/bin/etf-gui /usr/local/bin/etfnet-core /usr/local/bin/etfnet-cli /usr/local/bin/etf-uninstall
/usr/sbin/pkgutil --forget $IDENT >/dev/null 2>&1 || true
echo "etf 快传已卸载"
UNINSTALL
chmod 755 "\$B/etf-uninstall"
echo "etf 快传安装完成：在「应用程序」里双击「etf 快传」图标即可启动"
exit 0
EOF
chmod 755 "$WORK/scripts/postinstall"

mkdir -p "$(dirname "$OUT")"
pkgbuild \
  --root "$WORK/root" \
  --identifier "$IDENT" \
  --version "$VER" \
  --install-location /Applications \
  --scripts "$WORK/scripts" \
  "$OUT"

ls -lh "$OUT"
echo "OK $OUT"
